package jobs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"

	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/ingest"
	"github.com/Divanshu0212/acciojob/internal/store"
)

// Default intervals.
const (
	DefaultDueSweepEvery  = 60 * time.Second
	DefaultReconcileEvery = 30 * time.Second
	DefaultPollEvery      = 2 * time.Minute
	DefaultDispatchEvery  = 15 * time.Second
	DefaultDeliveryEvery  = time.Hour
)

// Deps wires the runner.
type Deps struct {
	Pool   *pgxpool.Pool
	Engine Engine
	Ledger Reconciler
	// Scheduler is the one given to engine.Config.Scheduler; Start binds it.
	// Nil: a new one is created (timers then only fire through DueSweep
	// unless the engine was built with Runner.Scheduler()).
	Scheduler *Scheduler
	// Ingestor enables NDR polling + automatic dispatch (nil = off).
	Ingestor *ingest.Ingestor
	// Deliveries learns the results of booked re-attempts (nil = off).
	Deliveries DeliveryChecker
	// WebhookURL, when set with an Ingestor, is registered once for
	// ndr.created (PUBLIC_BASE_URL + "/webhooks/tms" [+ "?token=" + secret]).
	WebhookURL string
	Clock      clock.Clock // engine clock (default real)
	Logger     *slog.Logger

	DueSweepEvery  time.Duration // default 60s
	ReconcileEvery time.Duration // default 30s
	PollEvery      time.Duration // default 2m (INGEST_POLL_INTERVAL)
	DispatchEvery  time.Duration // default 15s
	ReconcileBatch int           // default 50

	// Test knobs.
	FetchPollInterval time.Duration // River's fallback poll (default 1s)
	TestOnly          bool          // river.Config.TestOnly
	DisablePeriodic   bool          // no periodic jobs (tests drive workers directly)
}

// Runner owns the River client.
type Runner struct {
	client *river.Client[pgx.Tx]
	sched  *Scheduler
	log    *slog.Logger
}

// Migrate creates/updates River's tables (idempotent).
func Migrate(ctx context.Context, pool *pgxpool.Pool, log *slog.Logger) error {
	m, err := rivermigrate.New(riverpgxv5.New(pool), &rivermigrate.Config{Logger: log})
	if err != nil {
		return fmt.Errorf("jobs: migrator: %w", err)
	}
	res, err := m.Migrate(ctx, rivermigrate.DirectionUp, nil)
	if err != nil {
		return fmt.Errorf("jobs: river migrate: %w", err)
	}
	if log != nil {
		for _, v := range res.Versions {
			log.Info("river migration applied", "version", v.Version, "name", v.Name)
		}
	}
	return nil
}

// Start migrates River's schema, starts the client (queues default,
// reminders, reconcile, ingest), registers the periodic jobs and binds the
// scheduler. Stop it with Runner.Stop.
func Start(ctx context.Context, d Deps) (*Runner, error) {
	if d.Pool == nil || d.Engine == nil || d.Ledger == nil {
		return nil, errors.New("jobs: Pool, Engine and Ledger are required")
	}
	if d.Clock == nil {
		d.Clock = clock.Real{}
	}
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	log := d.Logger.With("component", "jobs")
	if d.Scheduler == nil {
		d.Scheduler = NewScheduler(d.Clock, d.Logger)
	}
	d.DueSweepEvery = cmpOr(d.DueSweepEvery, DefaultDueSweepEvery)
	d.ReconcileEvery = cmpOr(d.ReconcileEvery, DefaultReconcileEvery)
	d.PollEvery = cmpOr(d.PollEvery, DefaultPollEvery)
	d.DispatchEvery = cmpOr(d.DispatchEvery, DefaultDispatchEvery)
	if d.ReconcileBatch <= 0 {
		d.ReconcileBatch = 50
	}

	if err := Migrate(ctx, d.Pool, log); err != nil {
		return nil, err
	}

	st := store.New(d.Pool)
	workers := river.NewWorkers()
	river.AddWorker(workers, newReminderWorker(st, d.Engine, d.Clock, log))
	river.AddWorker(workers, newHandoffWorker(st, d.Engine, d.Clock, log))
	river.AddWorker(workers, &dueSweepWorker{eng: d.Engine, clock: d.Clock, log: log})
	river.AddWorker(workers, &reconcileWorker{eng: d.Engine, ledger: d.Ledger, batch: d.ReconcileBatch, log: log})

	periodic := []*river.PeriodicJob{
		river.NewPeriodicJob(river.PeriodicInterval(d.DueSweepEvery),
			func() (river.JobArgs, *river.InsertOpts) { return DueSweepArgs{}, nil },
			&river.PeriodicJobOpts{ID: KindDueSweep, RunOnStart: true}),
		river.NewPeriodicJob(river.PeriodicInterval(d.ReconcileEvery),
			func() (river.JobArgs, *river.InsertOpts) { return ReconcileArgs{}, nil },
			&river.PeriodicJobOpts{ID: KindReconcile, RunOnStart: true}),
	}
	if d.Ingestor != nil {
		river.AddWorker(workers, &ingestPollWorker{ing: d.Ingestor})
		river.AddWorker(workers, &ingestDispatchWorker{ing: d.Ingestor, log: log})
		river.AddWorker(workers, &registerWebhookWorker{ing: d.Ingestor, url: d.WebhookURL, log: log})
		periodic = append(periodic,
			river.NewPeriodicJob(river.PeriodicInterval(d.PollEvery),
				func() (river.JobArgs, *river.InsertOpts) { return IngestPollArgs{}, nil },
				&river.PeriodicJobOpts{ID: KindIngestPoll, RunOnStart: true}),
			river.NewPeriodicJob(river.PeriodicInterval(d.DispatchEvery),
				func() (river.JobArgs, *river.InsertOpts) { return IngestDispatchArgs{}, nil },
				&river.PeriodicJobOpts{ID: KindIngestDispatch, RunOnStart: true}),
		)
	}
	if d.Deliveries != nil {
		river.AddWorker(workers, &deliveryWorker{c: d.Deliveries, log: log})
		periodic = append(periodic, river.NewPeriodicJob(river.PeriodicInterval(DefaultDeliveryEvery),
			func() (river.JobArgs, *river.InsertOpts) { return DeliveryCheckArgs{}, nil },
			&river.PeriodicJobOpts{ID: KindDeliveryCheck, RunOnStart: true}))
	}
	if d.DisablePeriodic {
		periodic = nil
	}

	client, err := river.NewClient(riverpgxv5.New(d.Pool), &river.Config{
		Queues: map[string]river.QueueConfig{
			QueueDefault:   {MaxWorkers: 4},
			QueueReminders: {MaxWorkers: 10},
			QueueReconcile: {MaxWorkers: 1},
			QueueIngest:    {MaxWorkers: 2},
		},
		Workers:           workers,
		PeriodicJobs:      periodic,
		Logger:            d.Logger.With("component", "river"),
		SoftStopTimeout:   15 * time.Second,
		FetchPollInterval: d.FetchPollInterval,
		TestOnly:          d.TestOnly,
	})
	if err != nil {
		return nil, fmt.Errorf("jobs: river client: %w", err)
	}
	// Jobs outlive the request/signal context; Stop ends them.
	if err := client.Start(context.WithoutCancel(ctx)); err != nil {
		return nil, fmt.Errorf("jobs: river start: %w", err)
	}
	d.Scheduler.bind(client)
	r := &Runner{client: client, sched: d.Scheduler, log: log}

	if d.Ingestor != nil && d.WebhookURL != "" {
		sum := sha256.Sum256([]byte(d.WebhookURL))
		if _, err := client.Insert(ctx, RegisterWebhookArgs{URLHash: hex.EncodeToString(sum[:8])}, nil); err != nil {
			log.Warn("queue webhook registration", "err", masked(err))
		}
	}
	log.Info("jobs started", "ingest", d.Ingestor != nil, "autostart", d.Ingestor != nil && d.Ingestor.AutoStart(),
		"due_sweep_every", d.DueSweepEvery.String(), "reconcile_every", d.ReconcileEvery.String(),
		"poll_every", d.PollEvery.String())
	return r, nil
}

func cmpOr(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

// Scheduler is the bound engine.Scheduler.
func (r *Runner) Scheduler() *Scheduler { return r.sched }

// Client exposes the River client (ops tooling, tests).
func (r *Runner) Client() *river.Client[pgx.Tx] { return r.client }

// Stop stops fetching jobs and waits for running ones (up to 15s soft
// stop, then their contexts are cancelled); if ctx ends first, running
// jobs are cancelled immediately. Safe on a nil Runner.
func (r *Runner) Stop(ctx context.Context) error {
	if r == nil || r.client == nil {
		return nil
	}
	r.sched.bind(nil)
	err := r.client.Stop(ctx)
	if err != nil && ctx.Err() != nil {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		err = r.client.StopAndCancel(cctx)
	}
	if err != nil {
		return fmt.Errorf("jobs: stop: %w", err)
	}
	r.log.Info("jobs stopped")
	return nil
}
