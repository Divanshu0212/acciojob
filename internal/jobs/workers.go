package jobs

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/riverqueue/river"

	"github.com/Divanshu0212/acciojob/internal/agent/engine"
	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/ingest"
	"github.com/Divanshu0212/acciojob/internal/safety"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tms"
	"github.com/Divanshu0212/acciojob/internal/writeback"
)

// Engine is the slice of *engine.Engine the workers drive.
type Engine interface {
	FireReminder(ctx context.Context, convID string, force bool) ([]store.Message, error)
	FireHandoff(ctx context.Context, convID string, force bool) ([]store.Message, error)
	DueSweep(ctx context.Context, now time.Time) (int, error)
	HandleReconciled(ctx context.Context, results []writeback.Result) error
}

// Reconciler is the slice of *writeback.Ledger the reconcile worker uses.
type Reconciler interface {
	ReconcilePending(ctx context.Context, limit int) ([]writeback.Result, error)
}

// DeliveryChecker is *outcomes.Checker.
type DeliveryChecker interface {
	Check(ctx context.Context) (found int, err error)
}

var (
	_ Engine     = (*engine.Engine)(nil)
	_ Reconciler = (*writeback.Ledger)(nil)
)

func masked(err error) string { return safety.LogMasker()(err.Error()) }

// ---- reminder / handoff ---------------------------------------------------------

// timerWorker fires a reminder or a handoff through the engine (force=false:
// the engine re-checks due time, reply, owner, opt-out, kill switch and
// quiet hours under the conversation lock), then re-reads the
// conversation: if the timer was moved into the future (quiet hours,
// another schedule) the job snoozes until then instead of finishing.
type timerWorker[T interface {
	river.JobArgs
	convID() string
}] struct {
	river.WorkerDefaults[T]
	st    *store.Store
	clock clock.Clock
	log   *slog.Logger
	fire  func(ctx context.Context, convID string, force bool) ([]store.Message, error)
	// pending returns the timer's due time if it has not fired yet.
	pending func(c store.Conversation) (time.Time, bool)
}

func (a ReminderArgs) convID() string { return a.ConversationID }
func (a HandoffArgs) convID() string  { return a.ConversationID }

// Timeout implements river.Worker (one engine call, bounded by its turn deadline).
func (w *timerWorker[T]) Timeout(*river.Job[T]) time.Duration { return 2 * time.Minute }

// Work implements river.Worker.
func (w *timerWorker[T]) Work(ctx context.Context, job *river.Job[T]) error {
	id := job.Args.convID()
	msgs, err := w.fire(ctx, id, false)
	if errors.Is(err, engine.ErrNotFound) || errors.Is(err, store.ErrNotFound) {
		return river.JobCancel(err)
	}
	if err != nil {
		w.log.Warn("timer failed", "kind", job.Kind, "conversation_id", id, "attempt", job.Attempt, "err", masked(err))
		return err
	}
	if len(msgs) > 0 {
		w.log.Info("timer fired", "kind", job.Kind, "conversation_id", id, "messages", len(msgs))
	}
	c, err := store.GetConversation(ctx, w.st.Pool, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if due, ok := w.pending(c); ok {
		if d := due.Sub(w.clock.Now()); d > 0 {
			return river.JobSnooze(d + 50*time.Millisecond)
		}
	}
	return nil
}

func newReminderWorker(st *store.Store, eng Engine, clk clock.Clock, log *slog.Logger) *timerWorker[ReminderArgs] {
	return &timerWorker[ReminderArgs]{st: st, clock: clk, log: log, fire: eng.FireReminder,
		pending: func(c store.Conversation) (time.Time, bool) {
			if c.ReminderSentAt == nil && c.ReminderAt != nil {
				return *c.ReminderAt, true
			}
			return time.Time{}, false
		}}
}

func newHandoffWorker(st *store.Store, eng Engine, clk clock.Clock, log *slog.Logger) *timerWorker[HandoffArgs] {
	return &timerWorker[HandoffArgs]{st: st, clock: clk, log: log, fire: eng.FireHandoff,
		pending: func(c store.Conversation) (time.Time, bool) {
			if c.HandedOffAt == nil && c.HandoffAt != nil {
				return *c.HandoffAt, true
			}
			return time.Time{}, false
		}}
}

// ---- periodic ---------------------------------------------------------------------

type dueSweepWorker struct {
	river.WorkerDefaults[DueSweepArgs]
	eng   Engine
	clock clock.Clock
	log   *slog.Logger
}

func (w *dueSweepWorker) Timeout(*river.Job[DueSweepArgs]) time.Duration { return 5 * time.Minute }

func (w *dueSweepWorker) Work(ctx context.Context, _ *river.Job[DueSweepArgs]) error {
	n, err := w.eng.DueSweep(ctx, w.clock.Now())
	if err != nil {
		w.log.Warn("due sweep", "timers", n, "err", masked(err))
	} else if n > 0 {
		w.log.Info("due sweep", "timers", n)
	}
	return nil
}

type reconcileWorker struct {
	river.WorkerDefaults[ReconcileArgs]
	eng    Engine
	ledger Reconciler
	batch  int
	log    *slog.Logger
}

func (w *reconcileWorker) Timeout(*river.Job[ReconcileArgs]) time.Duration { return 5 * time.Minute }

// Work settles pending writes and tells the engine about every one that
// reached a final status, so the customer gets the PENDING_TMS_DONE
// follow-up. Results are handed over even when some rows failed.
func (w *reconcileWorker) Work(ctx context.Context, _ *river.Job[ReconcileArgs]) error {
	done, err := w.ledger.ReconcilePending(ctx, w.batch)
	if err != nil {
		w.log.Warn("reconcile pending", "settled", len(done), "err", masked(err))
	}
	if len(done) == 0 {
		return nil
	}
	if herr := w.eng.HandleReconciled(ctx, done); herr != nil {
		w.log.Warn("handle reconciled", "settled", len(done), "err", masked(herr))
	}
	w.log.Info("reconciled writes", "settled", len(done))
	return nil
}

type deliveryWorker struct {
	river.WorkerDefaults[DeliveryCheckArgs]
	c   DeliveryChecker
	log *slog.Logger
}

func (w *deliveryWorker) Timeout(*river.Job[DeliveryCheckArgs]) time.Duration {
	return 10 * time.Minute
}

// Work looks up one batch; whatever failed is due again on the next run.
func (w *deliveryWorker) Work(ctx context.Context, _ *river.Job[DeliveryCheckArgs]) error {
	n, err := w.c.Check(ctx)
	if err != nil {
		w.log.Warn("delivery check", "found", n, "err", masked(err))
	} else if n > 0 {
		w.log.Info("delivery check", "found", n)
	}
	return nil
}

type ingestPollWorker struct {
	river.WorkerDefaults[IngestPollArgs]
	ing *ingest.Ingestor
}

func (w *ingestPollWorker) Timeout(*river.Job[IngestPollArgs]) time.Duration { return 15 * time.Minute }

// Work polls; a failure is logged by the ingestor and the next periodic
// run resumes from the persisted cursor.
func (w *ingestPollWorker) Work(ctx context.Context, _ *river.Job[IngestPollArgs]) error {
	_, _ = w.ing.Poll(ctx)
	return nil
}

type ingestDispatchWorker struct {
	river.WorkerDefaults[IngestDispatchArgs]
	ing *ingest.Ingestor
	log *slog.Logger
}

func (w *ingestDispatchWorker) Timeout(*river.Job[IngestDispatchArgs]) time.Duration {
	return 10 * time.Minute
}

func (w *ingestDispatchWorker) Work(ctx context.Context, _ *river.Job[IngestDispatchArgs]) error {
	rep, err := w.ing.Dispatch(ctx)
	if err != nil {
		w.log.Warn("ingest dispatch", "err", masked(err))
		return nil
	}
	if len(rep.Started) > 0 || rep.Failed > 0 {
		w.log.Info("ingest dispatch", "started", len(rep.Started), "failed", rep.Failed, "skipped", rep.Skipped,
			"deferred", rep.Deferred, "budget_left", rep.BudgetLeft)
	}
	return nil
}

type registerWebhookWorker struct {
	river.WorkerDefaults[RegisterWebhookArgs]
	ing *ingest.Ingestor
	url string // may carry the shared secret: never logged or stored in job args
	log *slog.Logger
}

func (w *registerWebhookWorker) Work(ctx context.Context, _ *river.Job[RegisterWebhookArgs]) error {
	if w.url == "" {
		return nil
	}
	err := w.ing.RegisterWebhook(ctx, w.url)
	var apiErr *tms.APIError
	if errors.As(err, &apiErr) && apiErr.Status >= 400 && apiErr.Status < 500 && apiErr.Status != 429 {
		w.log.Warn("webhook registration rejected", "status", apiErr.Status)
		return river.JobCancel(err)
	}
	if err != nil {
		w.log.Warn("webhook registration failed; will retry", "err", masked(err))
		return err
	}
	w.log.Info("webhook registered")
	return nil
}
