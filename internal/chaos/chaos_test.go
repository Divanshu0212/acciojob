package chaos_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/chaos"
	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/testutil"
	"github.com/Divanshu0212/acciojob/internal/tms"
	"github.com/Divanshu0212/acciojob/internal/tms/tmsfake"
	"github.com/Divanshu0212/acciojob/internal/writeback"
)

func counting(t *testing.T) (*httptest.Server, *atomic.Int64) {
	var n atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

func post(t *testing.T, tr http.RoundTripper, url string) (*http.Response, error) {
	req, err := http.NewRequest("POST", url, strings.NewReader(`{"a":1}`))
	require.NoError(t, err)
	return (&http.Client{Transport: tr}).Do(req)
}

func TestTransportFaultSemantics(t *testing.T) {
	srv, hits := counting(t)
	tr := chaos.New(nil)

	// disabled: pass-through
	resp, err := post(t, tr, srv.URL+"/v1/shipments/A/reattempt")
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, 200, resp.StatusCode)
	assert.EqualValues(t, 1, hits.Load())

	// 500: answered locally, never reaches the TMS
	tr.Set(chaos.Faults{Enabled: true, P500: 1})
	resp, err = post(t, tr, srv.URL+"/x")
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, 500, resp.StatusCode)
	assert.EqualValues(t, 1, hits.Load())

	// 429 with Retry-After, not sent
	tr.Set(chaos.Faults{Enabled: true, P429: 1})
	resp, err = post(t, tr, srv.URL+"/x")
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, 429, resp.StatusCode)
	assert.Equal(t, "1", resp.Header.Get("Retry-After"))
	assert.EqualValues(t, 1, hits.Load())

	// lost response: the TMS gets (applies) it, the caller sees a timeout
	tr.Set(chaos.Faults{Enabled: true, PLostResponse: 1})
	_, err = post(t, tr, srv.URL+"/x")
	require.Error(t, err)
	assert.True(t, errors.Is(err, chaos.ErrLostResponse))
	var ne interface{ Timeout() bool }
	require.True(t, errors.As(err, &ne))
	assert.True(t, ne.Timeout())
	assert.EqualValues(t, 2, hits.Load())

	// tenant creation is exempt
	resp, err = post(t, tr, srv.URL+"/v1/sandbox/tenants")
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, 200, resp.StatusCode)

	// latency honours the request context
	tr.Set(chaos.Faults{Enabled: true, Latency: time.Second})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/y", nil)
	_, err = (&http.Client{Transport: tr}).Do(req)
	require.Error(t, err)

	s := tr.Stats()
	assert.EqualValues(t, 1, s.Injected500)
	assert.EqualValues(t, 1, s.Injected429)
	assert.EqualValues(t, 1, s.InjectedLost)
}

func TestValidate(t *testing.T) {
	assert.NoError(t, chaos.Validate(store.ChaosSettings{Enabled: true, P500: 0.2, PLostResponse: 0.3, P429: 0.1, LatencyMS: 200}))
	assert.Error(t, chaos.Validate(store.ChaosSettings{P500: -0.1}))
	assert.Error(t, chaos.Validate(store.ChaosSettings{P500: 0.6, PLostResponse: 0.6}))
	assert.Error(t, chaos.Validate(store.ChaosSettings{LatencyMS: 20000}))
	f := chaos.FromSettings(store.ChaosSettings{Enabled: true, LatencyMS: 250, P429: 0.5})
	assert.Equal(t, 250*time.Millisecond, f.Latency)
	assert.Equal(t, store.ChaosSettings{Enabled: true, LatencyMS: 250, P429: 0.5}, f.Settings())
}

// The live Chaos switch in front of the TMS client: lost responses and 500s
// on every kind of request, and the write ledger still lands each confirmed
// reattempt exactly once; read-backs that find an applied write count as
// duplicates prevented.
func TestChaosLedgerExactlyOnce(t *testing.T) {
	pool, _ := testutil.NewPostgres(t)
	st := store.New(pool)
	ctx := context.Background()
	fc := clock.NewFake(time.Date(2026, 12, 22, 10, 0, 0, 0, clock.IST))
	fake := tmsfake.New(tmsfake.Config{Clock: fc, RPM: -1, NDRsPerTenant: 12})
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	ten := fake.NewTenant("chaos")

	tr := chaos.New(nil)
	tr.Seed(7)
	ctl := &chaos.Controller{T: tr, St: st}
	_, err := ctl.Apply(ctx, store.ChaosSettings{Enabled: true, P500: 0.2, PLostResponse: 0.4}, "ops:test", fc.Now())
	require.NoError(t, err)
	stg, err := store.GetSettings(ctx, pool)
	require.NoError(t, err)
	assert.True(t, stg.Chaos.Enabled, "persisted")

	client := tms.New(srv.URL, ten.APIKey, tms.WithHTTPClient(&http.Client{Transport: tr}),
		tms.WithRPM(600000), tms.WithBurst(10000), tms.WithJitterSeed(1),
		tms.WithBreaker(tms.BreakerSettings{ConsecutiveFailures: 1000, OpenFor: 10 * time.Millisecond}),
		tms.WithRetryPolicy(tms.RetryPolicy{Base: time.Millisecond, Cap: 3 * time.Millisecond, MaxAttempts: 4, PerAttemptTimeout: 2 * time.Second}))
	t.Cleanup(client.Close)

	var tenantID string
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO tenants (key_fp, key_enc) VALUES ($1, '\x00') RETURNING id`,
		tms.KeyFingerprint(ten.APIKey)).Scan(&tenantID))
	ledger := writeback.New(st, func(string) writeback.TMSClient { return client }, writeback.Config{
		Logger: slog.New(slog.DiscardHandler), RetryPause: 2 * time.Millisecond, PollInterval: 2 * time.Millisecond,
		MinSendBudget: 5 * time.Millisecond, MaxSendsPerRun: 20, ReconcileMinAge: -1,
		KeyResolver: func(context.Context, string) (string, error) { return ten.APIKey, nil },
	})

	awbs := fake.AWBs(ten.APIKey)
	for i, awb := range awbs[:10] {
		var ndrRow, conv string
		require.NoError(t, pool.QueryRow(ctx, `INSERT INTO ndr_events (tenant_id, ndr_id, awb, brand, reason_code, source)
			VALUES ($1, $2, $3, 'B', 'CUSTOMER_NOT_REACHABLE', 'eval') RETURNING id`, tenantID, "NDR-"+awb, awb).Scan(&ndrRow))
		require.NoError(t, pool.QueryRow(ctx, `INSERT INTO conversations (tenant_id, ndr_event_id, awb, brand, reason_code)
			VALUES ($1, $2, $3, 'B', 'CUSTOMER_NOT_REACHABLE') RETURNING id`, tenantID, ndrRow, awb).Scan(&conv))
		p := writeback.ReattemptPayload{Date: "2026-12-23", Slot: []string{"morning", "afternoon", "evening"}[i%3]}
		in := writeback.Intent{TenantID: tenantID, APIKey: ten.APIKey, ConversationID: conv, AWB: awb, NDRID: "NDR-" + awb,
			Action: p.Action(), Payload: p}
		opts := writeback.ExecOpts{Lane: tms.P1, Deadline: time.Now().Add(20 * time.Second), ConfirmedHash: writeback.ConfirmHash(p)}
		res, err := ledger.Execute(ctx, in, opts)
		require.NoError(t, err)
		for round := 0; res.Status == writeback.StatusPendingReconcile && round < 20; round++ {
			done, err := ledger.ReconcilePending(ctx, 50)
			require.NoError(t, err)
			for _, d := range done {
				if d.IdempotencyKey == res.IdempotencyKey {
					res = d
				}
			}
		}
		require.True(t, res.Status.Succeeded(), "awb %s: %s (%s)", awb, res.Status, res.LastError)
		// a replay of the same intent sends nothing new
		again, err := ledger.Execute(ctx, in, opts)
		require.NoError(t, err)
		assert.True(t, again.Replayed)
	}
	tr.Set(chaos.Faults{}) // stop injecting before checking the TMS state
	for _, awb := range awbs[:10] {
		assert.Equal(t, 1, fake.CountEvents(awb, tms.EventReattemptScheduled), "exactly one reattempt on %s", awb)
	}
	stats := tr.Stats()
	assert.Positive(t, stats.InjectedLost)
	assert.Positive(t, stats.Injected500)

	wc, err := store.QueryWriteCounters(ctx, pool)
	require.NoError(t, err)
	assert.EqualValues(t, 10, wc.Succeeded+wc.Reconciled)
	assert.Positive(t, wc.DuplicatesPrevented, "lost responses were found by read-back instead of re-sent")
	assert.LessOrEqual(t, wc.DuplicatesPrevented, wc.Reconciled)
	fmt.Fprintf(io.Discard, "%+v %+v\n", stats, wc)
}

// Graded eval traffic is never faulted unless CHAOS_INCLUDE_EVAL=true.
func TestTransportSkipsEvalTraffic(t *testing.T) {
	srv, hits := counting(t)
	tr := chaos.New(nil)
	tr.Set(chaos.Faults{Enabled: true, P500: 1, Latency: 50 * time.Millisecond})
	evalPost := func() (*http.Response, time.Duration) {
		req, err := http.NewRequestWithContext(chaos.WithEval(context.Background()), "POST", srv.URL+"/v1/shipments/A/reattempt", strings.NewReader(`{}`))
		require.NoError(t, err)
		start := time.Now()
		resp, err := (&http.Client{Transport: tr}).Do(req)
		require.NoError(t, err)
		resp.Body.Close()
		return resp, time.Since(start)
	}
	assert.False(t, chaos.IsEval(context.Background()))
	assert.True(t, chaos.IsEval(chaos.WithEval(context.Background())))

	resp, took := evalPost()
	assert.Equal(t, 200, resp.StatusCode, "eval request passes through")
	assert.Less(t, took, 50*time.Millisecond, "no injected latency either")
	assert.EqualValues(t, 1, hits.Load())
	assert.EqualValues(t, 1, tr.Stats().SkippedEval)

	resp, err := post(t, tr, srv.URL+"/v1/shipments/A/reattempt")
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, 500, resp.StatusCode, "non-eval traffic is still faulted")

	tr.SetIncludeEval(true)
	resp, _ = evalPost()
	assert.Equal(t, 500, resp.StatusCode, "CHAOS_INCLUDE_EVAL=true faults eval traffic")
	assert.EqualValues(t, 1, hits.Load())
}
