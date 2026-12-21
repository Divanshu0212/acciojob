// Package jobstest wires a full engine (Postgres + fake TMS + ledger +
// gateway) with a caller-chosen Scheduler, for the jobs, ingest and webhook
// tests. Imported only by _test files.
package jobstest

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Divanshu0212/acciojob/internal/agent/engine"
	"github.com/Divanshu0212/acciojob/internal/brands"
	"github.com/Divanshu0212/acciojob/internal/channels"
	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/logging"
	"github.com/Divanshu0212/acciojob/internal/safety"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tenants"
	"github.com/Divanshu0212/acciojob/internal/testutil"
	"github.com/Divanshu0212/acciojob/internal/tms"
	"github.com/Divanshu0212/acciojob/internal/tms/tmsfake"
	"github.com/Divanshu0212/acciojob/internal/writeback"
)

// Tuesday 22 Dec 2026, 10:00 IST (inside the 08:00–21:00 window).
var Tuesday = time.Date(2026, 12, 22, 10, 0, 0, 0, clock.IST)

// Secret is the APP_SECRET used by the env.
const Secret = "jobstest-secret-jobstest-secret-jobstest-00"

// Options tune an Env.
type Options struct {
	Now                         time.Time // default Tuesday
	Scheduler                   engine.Scheduler
	NDRsPerTenant               int // default 12
	ReminderDelay, HandoffDelay time.Duration
	// Wrap wraps the fake TMS handler (request counting).
	Wrap func(http.Handler) http.Handler
}

// Env is a wired engine over a fresh database and a fake TMS.
type Env struct {
	T        testing.TB
	Pool     *pgxpool.Pool
	Store    *store.Store
	Clock    *clock.Fake
	Fake     *tmsfake.Fake
	TMS      *httptest.Server
	Registry *tms.Registry
	Ledger   *writeback.Ledger
	Gateway  *channels.Gateway
	Engine   *engine.Engine
	Tenants  *tenants.Service
	Brands   *brands.Service
	Tenant   tms.Tenant
	Logs     *SyncBuffer
	Log      *slog.Logger
}

// SyncBuffer is a goroutine-safe log sink.
type SyncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

// Write implements io.Writer.
func (s *SyncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

// String returns everything logged so far.
func (s *SyncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// New builds an Env.
func New(t testing.TB, o Options) *Env {
	t.Helper()
	pool, _ := testutil.NewPostgres(t)
	if o.Now.IsZero() {
		o.Now = Tuesday
	}
	if o.NDRsPerTenant == 0 {
		o.NDRsPerTenant = 12
	}
	if o.ReminderDelay == 0 {
		o.ReminderDelay = 60 * time.Second
	}
	if o.HandoffDelay == 0 {
		o.HandoffDelay = 180 * time.Second
	}
	fc := clock.NewFake(o.Now)
	logs := &SyncBuffer{}
	log := slog.New(logging.NewMaskingHandler(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}), safety.LogMasker()))

	fake := tmsfake.New(tmsfake.Config{Clock: fc, RPM: -1, NDRsPerTenant: o.NDRsPerTenant})
	var h http.Handler = fake
	if o.Wrap != nil {
		h = o.Wrap(h)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	st := store.New(pool)
	reg := tms.NewRegistry(srv.URL, tms.WithRPM(600000), tms.WithBurst(10000), tms.WithJitterSeed(1),
		tms.WithBreaker(tms.BreakerSettings{ConsecutiveFailures: 1000, OpenFor: 10 * time.Millisecond}),
		tms.WithRetryPolicy(tms.RetryPolicy{Base: time.Millisecond, Cap: 5 * time.Millisecond, MaxAttempts: 3, PerAttemptTimeout: 3 * time.Second}),
		tms.WithClock(fc))
	t.Cleanup(reg.Close)

	ten, err := tenants.New(st, Secret, fc)
	must(t, err)
	br, err := brands.NewService(st, fc)
	must(t, err)
	_, err = br.Seed(context.Background())
	must(t, err)

	ledger := writeback.New(st, writeback.RegistryClients(reg), writeback.Config{
		Clock: fc, Logger: log, KeyResolver: ten.APIKey, RetryPause: 3 * time.Millisecond,
		PollInterval: 3 * time.Millisecond, MinSendBudget: 5 * time.Millisecond, ReconcileMinAge: -1,
	})
	broker := channels.NewBroker(4096)
	gw := channels.NewGateway(st, broker, fc, engine.KillFunc(st, br), log)
	eng, err := engine.New(engine.Config{
		Store: st, Clients: func(k string) engine.TMSClient { return reg.Get(k) }, Ledger: ledger, Gateway: gw,
		Broker: broker, Brands: br, Tenants: ten, Clock: fc, Logger: log, LLMMode: engine.LLMModeOff,
		Scheduler: o.Scheduler, Secret: Secret, TurnDeadline: 10 * time.Second, ReminderDelay: o.ReminderDelay,
		HandoffDelay: o.HandoffDelay,
	})
	must(t, err)
	return &Env{T: t, Pool: pool, Store: st, Clock: fc, Fake: fake, TMS: srv, Registry: reg, Ledger: ledger,
		Gateway: gw, Engine: eng, Tenants: ten, Brands: br, Tenant: fake.NewTenant("jobstest"), Logs: logs, Log: log}
}

// Client is the registry client of the env tenant.
func (e *Env) Client() *tms.Client { return e.Registry.Get(e.Tenant.APIKey) }

// FeedNDRs returns every open NDR of the env tenant (as the TMS lists them).
func (e *Env) FeedNDRs() []tms.NDR {
	e.T.Helper()
	res, err := e.Client().Sweep(context.Background(), tms.P2, tms.SweepOptions{PerPage: 100})
	must(e.T, err)
	return res.NDRs
}

// CountRows counts rows of a query returning one integer.
func (e *Env) CountRows(sql string, args ...any) int {
	e.T.Helper()
	var n int
	must(e.T, e.Pool.QueryRow(context.Background(), sql, args...).Scan(&n))
	return n
}

// Outbound returns the template ids of a conversation's outbound messages.
func (e *Env) Outbound(convID string) []string {
	e.T.Helper()
	ms, err := store.ListMessages(context.Background(), e.Pool, convID)
	must(e.T, err)
	var out []string
	for _, m := range ms {
		if m.Direction == store.DirectionOut {
			out = append(out, m.TemplateID)
		}
	}
	return out
}

// NoPII fails if the logs contain the given strings (names, phones).
func (e *Env) NoPII(secrets ...string) {
	e.T.Helper()
	logs := e.Logs.String()
	for _, s := range secrets {
		if s != "" && strings.Contains(logs, s) {
			e.T.Fatalf("logs contain PII %q", s)
		}
	}
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
