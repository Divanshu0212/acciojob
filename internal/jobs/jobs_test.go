package jobs

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/agent/engine"
	"github.com/Divanshu0212/acciojob/internal/agent/templates"
	"github.com/Divanshu0212/acciojob/internal/ingest"
	"github.com/Divanshu0212/acciojob/internal/jobs/jobstest"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/testutil"
	"github.com/Divanshu0212/acciojob/internal/tms"
	"github.com/Divanshu0212/acciojob/internal/writeback"
)

// setup builds an env whose engine uses a River scheduler, and starts the
// runner (periodic jobs off unless periodic).
func setup(t *testing.T, o jobstest.Options, periodic bool) (*jobstest.Env, *Runner) {
	t.Helper()
	sched := NewScheduler(nil, nil) // clock set below, once the env exists
	o.Scheduler = sched
	env := jobstest.New(t, o)
	sched.clock = env.Clock
	sched.log = env.Log
	r, err := Start(context.Background(), Deps{
		Pool: env.Pool, Engine: env.Engine, Ledger: env.Ledger, Scheduler: sched, Clock: env.Clock, Logger: env.Log,
		FetchPollInterval: 100 * time.Millisecond, TestOnly: true, DisablePeriodic: !periodic,
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		require.NoError(t, r.Stop(ctx))
	})
	return env, r
}

func startConv(t *testing.T, env *jobstest.Env, reason string) store.Conversation {
	t.Helper()
	n, err := env.Client().CreateSandboxNDR(context.Background(), tms.P2, tms.SandboxNDRReq{ReasonCode: reason, Language: "en"})
	require.NoError(t, err)
	res, err := env.Engine.Start(context.Background(), engine.StartInput{TenantAPIKey: env.Tenant.APIKey, AWB: n.AWB, Channel: "webchat"})
	require.NoError(t, err)
	return res.Conversation
}

func waitFor(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestMigrateIsIdempotent(t *testing.T) {
	pool, _ := testutil.NewPostgres(t)
	require.NoError(t, Migrate(context.Background(), pool, nil))
	require.NoError(t, Migrate(context.Background(), pool, nil))
}

func TestSchedulerAtMostOneJobPerConversationAndKind(t *testing.T) {
	env, r := setup(t, jobstest.Options{}, false)
	ctx := context.Background()
	s := r.Scheduler()
	conv := "7a0c3b9e-1f2d-4c5b-8a6e-0d1c2b3a4f5e"
	now := env.Clock.Now()

	require.NoError(t, s.ScheduleReminder(ctx, conv, now.Add(time.Hour)))
	require.NoError(t, s.ScheduleReminder(ctx, conv, now.Add(time.Hour)))
	timers, err := s.Timers(ctx, conv)
	require.NoError(t, err)
	require.Len(t, timers, 1, "two ScheduleReminder calls → one job")
	first := timers[0]

	// Later time: the earlier job is kept (it snoozes if it fires early).
	require.NoError(t, s.ScheduleReminder(ctx, conv, now.Add(2*time.Hour)))
	timers, _ = s.Timers(ctx, conv)
	require.Len(t, timers, 1)
	assert.Equal(t, first.ID, timers[0].ID)

	// Earlier time: the pending job is replaced so the timer is never late.
	require.NoError(t, s.ScheduleReminder(ctx, conv, now.Add(10*time.Minute)))
	timers, _ = s.Timers(ctx, conv)
	require.Len(t, timers, 1)
	assert.NotEqual(t, first.ID, timers[0].ID)
	assert.WithinDuration(t, time.Now().Add(10*time.Minute), timers[0].ScheduledAt, 30*time.Second)

	// A handoff is a different kind: one of each.
	require.NoError(t, s.ScheduleHandoff(ctx, conv, now.Add(3*time.Hour)))
	require.NoError(t, s.ScheduleHandoff(ctx, conv, now.Add(3*time.Hour)))
	timers, _ = s.Timers(ctx, conv)
	require.Len(t, timers, 2)

	// Another conversation is independent.
	other := "0b1c2d3e-4f50-4a6b-9c7d-8e9fa0b1c2d3"
	require.NoError(t, s.ScheduleReminder(ctx, other, now.Add(time.Hour)))
	ot, _ := s.Timers(ctx, other)
	require.Len(t, ot, 1)

	require.NoError(t, s.Cancel(ctx, conv))
	timers, _ = s.Timers(ctx, conv)
	assert.Empty(t, timers, "Cancel removes pending reminder and handoff")
	ot, _ = s.Timers(ctx, other)
	assert.Len(t, ot, 1)
	// the replaced reminder + the reminder and handoff cancelled here
	assert.Equal(t, 3, env.CountRows(`SELECT count(*) FROM river_job WHERE state = 'cancelled' AND args->>'conversation_id' = $1`, conv))
}

func TestUnboundSchedulerIsNoop(t *testing.T) {
	s := NewScheduler(nil, nil)
	require.NoError(t, s.ScheduleReminder(context.Background(), "x", time.Now()))
	require.NoError(t, s.Cancel(context.Background(), "x"))
}

func TestReminderWorkerIsNoopAfterReply(t *testing.T) {
	env, r := setup(t, jobstest.Options{}, false)
	ctx := context.Background()
	conv := startConv(t, env, tms.ReasonFutureDeliveryRequested)
	timers, err := r.Scheduler().Timers(ctx, conv.ID)
	require.NoError(t, err)
	require.Len(t, timers, 1, "Start schedules the reminder job")
	assert.Equal(t, KindReminder, timers[0].Kind)

	_, err = env.Engine.HandleTurn(ctx, conv.ID, engine.InboundMessage{Text: "kal shaam ko aa jao"})
	require.NoError(t, err)
	timers, _ = r.Scheduler().Timers(ctx, conv.ID)
	assert.Empty(t, timers, "the reply cancels the pending job")

	// Even if the job had already been picked up, the worker re-checks
	// through the engine: nothing is sent.
	before := env.Outbound(conv.ID)
	env.Clock.Advance(10 * time.Minute)
	w := newReminderWorker(env.Store, env.Engine, env.Clock, env.Log)
	err = w.Work(ctx, &river.Job[ReminderArgs]{JobRow: &rivertype.JobRow{ID: 1, Kind: KindReminder, Attempt: 1}, Args: ReminderArgs{ConversationID: conv.ID}})
	require.NoError(t, err)
	assert.Equal(t, before, env.Outbound(conv.ID))
	assert.NotContains(t, env.Outbound(conv.ID), string(templates.Reminder))

	// Unknown conversation → cancelled, not retried.
	err = w.Work(ctx, &river.Job[ReminderArgs]{JobRow: &rivertype.JobRow{ID: 2, Kind: KindReminder, Attempt: 1}, Args: ReminderArgs{ConversationID: "00000000-0000-4000-8000-000000000000"}})
	var ce *rivertype.JobCancelError
	assert.ErrorAs(t, err, &ce)
}

func TestReminderWorkerSnoozesUntilDue(t *testing.T) {
	env, _ := setup(t, jobstest.Options{}, false)
	conv := startConv(t, env, tms.ReasonCODNotReady)
	w := newReminderWorker(env.Store, env.Engine, env.Clock, env.Log)
	err := w.Work(context.Background(), &river.Job[ReminderArgs]{JobRow: &rivertype.JobRow{ID: 1, Kind: KindReminder, Attempt: 1}, Args: ReminderArgs{ConversationID: conv.ID}})
	var se *rivertype.JobSnoozeError
	require.ErrorAs(t, err, &se, "an early job snoozes until reminder_at")
	assert.InDelta(t, 60, se.Duration.Seconds(), 1)
	assert.NotContains(t, env.Outbound(conv.ID), string(templates.Reminder))
}

func TestReminderThenHandoffThroughRiver(t *testing.T) {
	env, _ := setup(t, jobstest.Options{ReminderDelay: time.Second, HandoffDelay: 2 * time.Second}, false)
	ctx := context.Background()
	conv := startConv(t, env, tms.ReasonCustomerNotReachable)
	env.Clock.Advance(1100 * time.Millisecond)

	state := func() string {
		c, err := store.GetConversation(ctx, env.Pool, conv.ID)
		require.NoError(t, err)
		return c.State
	}
	waitFor(t, 30*time.Second, "REMINDED", func() bool { return state() == store.StateReminded })
	assert.Equal(t, 1, countTemplate(env.Outbound(conv.ID), string(templates.Reminder)))

	env.Clock.Advance(1100 * time.Millisecond)
	waitFor(t, 30*time.Second, "HANDED_TO_OPS", func() bool { return state() == store.StateHandedToOps })
	c, err := store.GetConversation(ctx, env.Pool, conv.ID)
	require.NoError(t, err)
	assert.True(t, c.HasFlag(store.FlagNeedsHuman))
	out := env.Outbound(conv.ID)
	assert.Equal(t, 1, countTemplate(out, string(templates.Reminder)), "reminder exactly once")
	assert.Equal(t, 1, countTemplate(out, string(templates.HandedToOps)))
	waitFor(t, 10*time.Second, "timer jobs finished", func() bool {
		return env.CountRows(`SELECT count(*) FROM river_job WHERE kind IN ('reminder','handoff')
			AND state NOT IN ('completed','cancelled')`) == 0
	})
}

func countTemplate(ids []string, id string) int {
	n := 0
	for _, x := range ids {
		if x == id {
			n++
		}
	}
	return n
}

// ---- reconcile -------------------------------------------------------------------

type fakeEngine struct {
	mu         sync.Mutex
	reconciled []writeback.Result
	sweeps     int
}

func (f *fakeEngine) FireReminder(context.Context, string, bool) ([]store.Message, error) {
	return nil, nil
}
func (f *fakeEngine) FireHandoff(context.Context, string, bool) ([]store.Message, error) {
	return nil, nil
}
func (f *fakeEngine) DueSweep(context.Context, time.Time) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sweeps++
	return 0, nil
}
func (f *fakeEngine) HandleReconciled(_ context.Context, rs []writeback.Result) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reconciled = append(f.reconciled, rs...)
	return nil
}
func (f *fakeEngine) snapshot() ([]writeback.Result, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.reconciled), f.sweeps
}

type fakeLedger struct {
	mu    sync.Mutex
	calls int
	out   []writeback.Result
	err   error
}

func (f *fakeLedger) ReconcilePending(_ context.Context, limit int) ([]writeback.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	out := f.out
	f.out = nil
	return out, f.err
}

func TestReconcileWorkerHandsFinalResultsToEngine(t *testing.T) {
	eng := &fakeEngine{}
	led := &fakeLedger{
		out: []writeback.Result{{ConversationID: "c1", IdempotencyKey: "ndr-1", Status: writeback.StatusSucceededReconciled}},
		err: errors.New("one row failed"),
	}
	w := &reconcileWorker{eng: eng, ledger: led, batch: 50, log: jobstestLog()}
	require.NoError(t, w.Work(context.Background(), &river.Job[ReconcileArgs]{JobRow: &rivertype.JobRow{}}))
	got, _ := eng.snapshot()
	require.Len(t, got, 1, "results are handed over even when another row failed")
	assert.Equal(t, "ndr-1", got[0].IdempotencyKey)

	// Nothing settled → HandleReconciled not called.
	require.NoError(t, w.Work(context.Background(), &river.Job[ReconcileArgs]{JobRow: &rivertype.JobRow{}}))
	got, _ = eng.snapshot()
	assert.Len(t, got, 1)
}

func TestPeriodicReconcileAndSweepRunThroughRiver(t *testing.T) {
	pool, _ := testutil.NewPostgres(t)
	eng := &fakeEngine{}
	led := &fakeLedger{out: []writeback.Result{{ConversationID: "c9", IdempotencyKey: "ndr-9", Status: writeback.StatusSucceeded}}}
	r, err := Start(context.Background(), Deps{Pool: pool, Engine: eng, Ledger: led, Logger: jobstestLog(),
		FetchPollInterval: 100 * time.Millisecond, TestOnly: true})
	require.NoError(t, err)
	defer func() { require.NoError(t, r.Stop(context.Background())) }()
	waitFor(t, 30*time.Second, "reconcile + due sweep on start", func() bool {
		got, sweeps := eng.snapshot()
		return len(got) == 1 && sweeps >= 1
	})
}

func jobstestLog() *slog.Logger { return slog.New(slog.DiscardHandler) }

func TestRunnerPollsAndRegistersWebhookOnStart(t *testing.T) {
	sched := NewScheduler(nil, nil)
	env := jobstest.New(t, jobstest.Options{Scheduler: sched, NDRsPerTenant: 7})
	sched.clock = env.Clock
	ing, err := ingest.New(ingest.Config{Store: env.Store, Registry: env.Registry, Tenants: env.Tenants,
		APIKey: env.Tenant.APIKey, Secret: jobstest.Secret, Start: ingest.EngineStarter(env.Engine), AutoStart: true,
		PagePause: -1, Clock: env.Clock, Logger: env.Log})
	require.NoError(t, err)
	hook := "https://ndr.example.test/webhooks/tms?token=0123456789abcdef"
	r, err := Start(context.Background(), Deps{Pool: env.Pool, Engine: env.Engine, Ledger: env.Ledger, Scheduler: sched,
		Ingestor: ing, WebhookURL: hook, Clock: env.Clock, Logger: env.Log,
		FetchPollInterval: 100 * time.Millisecond, TestOnly: true})
	require.NoError(t, err)
	defer func() { require.NoError(t, r.Stop(context.Background())) }()

	waitFor(t, 30*time.Second, "poll + dispatch on start", func() bool {
		return env.CountRows(`SELECT count(*) FROM ndr_events`) == 7 &&
			env.CountRows(`SELECT count(*) FROM conversations`) == 6 // INGEST_STARTS_PER_MIN default 6
	})
	waitFor(t, 30*time.Second, "webhook registered", func() bool {
		return slices.Contains(env.Fake.Webhooks(env.Tenant.APIKey), hook)
	})
	assert.Zero(t, env.CountRows(`SELECT count(*) FROM river_job WHERE args::text LIKE '%0123456789abcdef%'`),
		"the webhook secret is not stored in job args")
	assert.NotContains(t, env.Logs.String(), "0123456789abcdef")
	// Each opened conversation with a reminder got its reminder job (brands
	// with the agent off open as QUEUED, without one).
	withReminder := env.CountRows(`SELECT count(*) FROM conversations WHERE reminder_at IS NOT NULL`)
	assert.Positive(t, withReminder)
	assert.Equal(t, withReminder, env.CountRows(`SELECT count(*) FROM river_job WHERE kind = 'reminder' AND state = 'scheduled'`))
}
