package writeback_test

import (
	"context"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/testutil"
	"github.com/Divanshu0212/acciojob/internal/tms"
	"github.com/Divanshu0212/acciojob/internal/tms/tmsfake"
	"github.com/Divanshu0212/acciojob/internal/writeback"
)

// Tuesday 22 Dec 2026, 10:00 IST: reattempt window is 22..25 Dec.
var tuesday = time.Date(2026, 12, 22, 10, 0, 0, 0, clock.IST)

const goodDate = "2026-12-23"

type world struct {
	pool  *pgxpool.Pool
	st    *store.Store
	fake  *tmsfake.Fake
	srv   *httptest.Server
	clock *clock.Fake
}

type tenantEnv struct {
	w        *world
	tenant   tms.Tenant
	tenantID string
	client   *tms.Client
	ledger   *writeback.Ledger
}

func newWorld(t testing.TB) *world {
	t.Helper()
	pool, _ := testutil.NewPostgres(t)
	fc := clock.NewFake(tuesday)
	f := tmsfake.New(tmsfake.Config{Clock: fc, RPM: -1, NDRsPerTenant: 8})
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return &world{pool: pool, st: store.New(pool), fake: f, srv: srv, clock: fc}
}

type envOpt struct {
	maxAttempts int
	breaker     tms.BreakerSettings
	cfg         writeback.Config
	wrap        func(writeback.TMSClient) writeback.TMSClient
}

func (w *world) newTenant(t testing.TB, o envOpt) *tenantEnv {
	t.Helper()
	ten := w.fake.NewTenant("test")
	if o.maxAttempts == 0 {
		o.maxAttempts = 2
	}
	if o.breaker.ConsecutiveFailures == 0 {
		o.breaker = tms.BreakerSettings{ConsecutiveFailures: 1000, OpenFor: 10 * time.Millisecond}
	}
	c := tms.New(w.srv.URL, ten.APIKey,
		tms.WithRPM(600000), tms.WithBurst(10000), tms.WithJitterSeed(1), tms.WithBreaker(o.breaker),
		tms.WithRetryPolicy(tms.RetryPolicy{Base: time.Millisecond, Cap: 3 * time.Millisecond, MaxAttempts: o.maxAttempts, PerAttemptTimeout: 2 * time.Second}))
	t.Cleanup(c.Close)

	var tenantID string
	require.NoError(t, w.pool.QueryRow(context.Background(),
		`INSERT INTO tenants (key_fp, key_enc) VALUES ($1, '\x00') RETURNING id`, tms.KeyFingerprint(ten.APIKey)).Scan(&tenantID))

	cfg := o.cfg
	if cfg.RetryPause == 0 {
		cfg.RetryPause = 3 * time.Millisecond
	}
	if cfg.PollInterval == 0 {
		cfg.PollInterval = 3 * time.Millisecond
	}
	if cfg.ReconcileMinAge == 0 {
		cfg.ReconcileMinAge = -1
	}
	if cfg.MinSendBudget == 0 {
		cfg.MinSendBudget = 5 * time.Millisecond
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	cfg.KeyResolver = func(_ context.Context, id string) (string, error) {
		if id != tenantID {
			return "", fmt.Errorf("unknown tenant")
		}
		return ten.APIKey, nil
	}
	var lc writeback.TMSClient = c
	if o.wrap != nil {
		lc = o.wrap(c)
	}
	l := writeback.New(w.st, func(string) writeback.TMSClient { return lc }, cfg)
	return &tenantEnv{w: w, tenant: ten, tenantID: tenantID, client: c, ledger: l}
}

func (e *tenantEnv) awb(i int) string { return e.w.fake.AWBs(e.tenant.APIKey)[i] }

// conversation creates ndr_events + conversations rows for AWB i.
func (e *tenantEnv) conversation(t testing.TB, i int) (convID, awb, ndrID string) {
	t.Helper()
	awb = e.awb(i)
	ndrID = "NDR-" + awb
	ctx := context.Background()
	var ndrRow string
	require.NoError(t, e.w.pool.QueryRow(ctx, `INSERT INTO ndr_events (tenant_id, ndr_id, awb, brand, reason_code, source)
		VALUES ($1, $2, $3, 'BrandX', 'CUSTOMER_NOT_REACHABLE', 'eval')
		ON CONFLICT (tenant_id, ndr_id) DO UPDATE SET awb = excluded.awb RETURNING id`, e.tenantID, ndrID, awb).Scan(&ndrRow))
	require.NoError(t, e.w.pool.QueryRow(ctx, `INSERT INTO conversations (tenant_id, ndr_event_id, awb, brand, reason_code)
		VALUES ($1, $2, $3, 'BrandX', 'CUSTOMER_NOT_REACHABLE') RETURNING id`, e.tenantID, ndrRow, awb).Scan(&convID))
	return convID, awb, ndrID
}

func (e *tenantEnv) intent(t testing.TB, i int, p writeback.Payload) writeback.Intent {
	conv, awb, ndr := e.conversation(t, i)
	return writeback.Intent{TenantID: e.tenantID, APIKey: e.tenant.APIKey, ConversationID: conv, AWB: awb, NDRID: ndr,
		Action: p.Action(), Payload: p}
}

func confirmed(in writeback.Intent, d time.Duration) writeback.ExecOpts {
	return writeback.ExecOpts{Lane: tms.P0, Deadline: time.Now().Add(d), ConfirmedHash: writeback.ConfirmHash(in.Payload)}
}

func reattempt(date, slot string) writeback.ReattemptPayload {
	return writeback.ReattemptPayload{Date: date, Slot: slot}
}

// taggedReattempts counts REATTEMPT_SCHEDULED entries carrying tag.
func (w *world) taggedReattempts(awb, tag string) int {
	n := 0
	for _, ev := range w.fake.Timeline(awb) {
		if ev.Event == tms.EventReattemptScheduled && strings.Contains(ev.Detail, tag) {
			n++
		}
	}
	return n
}

func (w *world) timelineTypes(t testing.TB, key string) []string {
	t.Helper()
	evs, err := store.ListByCorrelation(context.Background(), w.pool, key, 0)
	require.NoError(t, err)
	out := make([]string, len(evs))
	for i, e := range evs {
		out[i] = e.Type
	}
	return out
}
