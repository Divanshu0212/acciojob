package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/Divanshu0212/acciojob/internal/agent/engine"
	"github.com/Divanshu0212/acciojob/internal/clock"
)

// Scheduler is the River-backed engine.Scheduler. Create it before the
// engine (engine.Config.Scheduler) and hand it to Start, which binds it to
// the River client; until then (and if Start is never called) it is a
// no-op and DueSweep alone drives the timers.
//
// At most one live job exists per (conversation, kind): River's unique
// insert (by conversation_id, states available/pending/running/scheduled/
// retryable) makes a second ScheduleReminder a no-op, except that a
// pending job scheduled later than the new time is replaced, so a timer
// never fires late. A job that fires early snoozes until the
// conversation's reminder_at / handoff_at (the source of truth).
type Scheduler struct {
	clock  clock.Clock
	log    *slog.Logger
	client atomic.Pointer[river.Client[pgx.Tx]]
}

var _ engine.Scheduler = (*Scheduler)(nil)

// NewScheduler returns an unbound scheduler. clk must be the engine's clock:
// timer times are translated from it to wall-clock time for River.
func NewScheduler(clk clock.Clock, log *slog.Logger) *Scheduler {
	if clk == nil {
		clk = clock.Real{}
	}
	if log == nil {
		log = slog.Default()
	}
	return &Scheduler{clock: clk, log: log.With("component", "jobs.scheduler")}
}

func (s *Scheduler) bind(c *river.Client[pgx.Tx]) { s.client.Store(c) }

// riverTime maps an engine-clock instant to River's (wall-clock) time line.
// Zero means "now" (River's default).
func (s *Scheduler) riverTime(at time.Time) time.Time {
	d := at.Sub(s.clock.Now())
	if d <= 0 {
		return time.Time{}
	}
	return time.Now().Add(d)
}

// ScheduleReminder implements engine.Scheduler.
func (s *Scheduler) ScheduleReminder(ctx context.Context, convID string, at time.Time) error {
	return s.schedule(ctx, ReminderArgs{ConversationID: convID}, at)
}

// ScheduleHandoff implements engine.Scheduler.
func (s *Scheduler) ScheduleHandoff(ctx context.Context, convID string, at time.Time) error {
	return s.schedule(ctx, HandoffArgs{ConversationID: convID}, at)
}

func (s *Scheduler) schedule(ctx context.Context, args river.JobArgs, at time.Time) error {
	c := s.client.Load()
	if c == nil {
		return nil // unbound: DueSweep covers it
	}
	ctx = context.WithoutCancel(ctx)
	opts := &river.InsertOpts{ScheduledAt: s.riverTime(at)}
	res, err := c.Insert(ctx, args, opts)
	if err != nil {
		return fmt.Errorf("jobs: schedule %s: %w", args.Kind(), err)
	}
	if !res.UniqueSkippedAsDuplicate {
		return nil
	}
	// A live job already exists. If it is waiting and would fire later than
	// this timer, replace it; otherwise keep it (an early job snoozes, a
	// running one re-reads the conversation when it finishes).
	j := res.Job
	want := opts.ScheduledAt
	if want.IsZero() {
		want = time.Now()
	}
	waiting := j.State == rivertype.JobStateScheduled || j.State == rivertype.JobStateRetryable ||
		j.State == rivertype.JobStateAvailable
	if !waiting || !j.ScheduledAt.After(want.Add(time.Second)) {
		return nil
	}
	if _, err := c.JobCancel(ctx, j.ID); err != nil && !errors.Is(err, river.ErrNotFound) {
		return fmt.Errorf("jobs: replace %s: %w", args.Kind(), err)
	}
	if _, err := c.Insert(ctx, args, opts); err != nil {
		return fmt.Errorf("jobs: schedule %s: %w", args.Kind(), err)
	}
	return nil
}

// Cancel implements engine.Scheduler: cancels the conversation's waiting
// reminder/handoff jobs. A running one is left alone (the engine re-checks
// the conversation state inside it).
func (s *Scheduler) Cancel(ctx context.Context, convID string) error {
	c := s.client.Load()
	if c == nil {
		return nil
	}
	ctx = context.WithoutCancel(ctx)
	ids, err := s.pendingJobs(ctx, c, convID)
	if err != nil {
		return err
	}
	var errs []error
	for _, id := range ids {
		if _, err := c.JobCancel(ctx, id); err != nil && !errors.Is(err, river.ErrNotFound) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (s *Scheduler) pendingJobs(ctx context.Context, c *river.Client[pgx.Tx], convID string) ([]int64, error) {
	params := river.NewJobListParams().
		Kinds(KindReminder, KindHandoff).
		States(rivertype.JobStateAvailable, rivertype.JobStateScheduled, rivertype.JobStateRetryable,
			rivertype.JobStatePending).
		Where("args->>'conversation_id' = @conversation_id", river.NamedArgs{"conversation_id": convID}).
		First(20)
	res, err := c.JobList(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("jobs: list timers: %w", err)
	}
	ids := make([]int64, 0, len(res.Jobs))
	for _, j := range res.Jobs {
		ids = append(ids, j.ID)
	}
	return ids, nil
}

// TimerJob is a live reminder/handoff job (tests, console).
type TimerJob struct {
	ID          int64
	Kind        string
	State       rivertype.JobState
	ScheduledAt time.Time
}

// Timers lists a conversation's live reminder/handoff jobs.
func (s *Scheduler) Timers(ctx context.Context, convID string) ([]TimerJob, error) {
	c := s.client.Load()
	if c == nil {
		return nil, nil
	}
	params := river.NewJobListParams().
		Kinds(KindReminder, KindHandoff).
		States(timerStates...).
		Where("args->>'conversation_id' = @conversation_id", river.NamedArgs{"conversation_id": convID}).
		First(20)
	res, err := c.JobList(ctx, params)
	if err != nil {
		return nil, err
	}
	out := make([]TimerJob, 0, len(res.Jobs))
	for _, j := range res.Jobs {
		out = append(out, TimerJob{ID: j.ID, Kind: j.Kind, State: j.State, ScheduledAt: j.ScheduledAt})
	}
	return out, nil
}
