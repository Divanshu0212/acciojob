// Command server runs the NDR Rescue service: HTTP API + embedded SPA (and,
// later, River workers) in one process.
//
// Usage:
//
//	server              run the service
//	server healthcheck  GET /healthz on the local listener (for container healthchecks)
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata" // Asia/Kolkata on distroless images

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Divanshu0212/acciojob/internal/agent/engine"
	"github.com/Divanshu0212/acciojob/internal/brands"
	"github.com/Divanshu0212/acciojob/internal/channels"
	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/config"
	"github.com/Divanshu0212/acciojob/internal/db"
	"github.com/Divanshu0212/acciojob/internal/httpapi"
	"github.com/Divanshu0212/acciojob/internal/logging"
	"github.com/Divanshu0212/acciojob/internal/safety"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tenants"
	"github.com/Divanshu0212/acciojob/internal/tms"
	"github.com/Divanshu0212/acciojob/internal/writeback"
	"github.com/Divanshu0212/acciojob/web"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck())
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "fatal:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	log, err := logging.New(os.Stdout, cfg.LogLevel, safety.LogMasker())
	if err != nil {
		return err
	}
	slog.SetDefault(log)
	for _, w := range cfg.Warnings() {
		log.Warn("config", "note", w)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := db.NewPool(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	if err := db.Migrate(ctx, pool, log); err != nil {
		return err
	}

	// shutdownCtx is cancelled when graceful shutdown begins so long-lived
	// handlers (SSE) can end their streams.
	shutdownCtx, beginShutdown := context.WithCancel(context.Background())
	defer beginShutdown()

	// Feature wiring: store, TMS registry, ledger, gateway, engine, eval hooks.
	app, err := wire(ctx, cfg, pool, log)
	if err != nil {
		return err
	}
	defer app.close()
	go app.background(shutdownCtx)

	deps := httpapi.Deps{
		Logger:   log,
		DB:       pool,
		Static:   web.Dist(),
		Shutdown: shutdownCtx,
		Modules: []httpapi.Module{
			&httpapi.EvalModule{Enabled: cfg.EvalHooks, Engine: app.engine, Store: app.store, Logger: log},
		},
	}

	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           httpapi.NewRouter(deps),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		// WriteTimeout stays 0: SSE streams are long-lived and eval turns can
		// take TURN_DEADLINE (25s) plus rendering. Handlers bound their own work.
		WriteTimeout:   0,
		IdleTimeout:    120 * time.Second,
		MaxHeaderBytes: 1 << 20,
		ErrorLog:       slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("http listening", "addr", cfg.HTTPAddr, "eval_hooks", cfg.EvalHooks, "llm_mode", cfg.LLMMode)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		if err != nil {
			return fmt.Errorf("http server: %w", err)
		}
	case <-ctx.Done():
	}

	log.Info("shutting down")
	beginShutdown()
	shCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := srv.Shutdown(shCtx); err != nil {
		return fmt.Errorf("http shutdown: %w", err)
	}
	log.Info("stopped")
	return nil
}

// app holds the long-lived components.
type app struct {
	store    *store.Store
	registry *tms.Registry
	recorder *store.CallRecorder
	ledger   *writeback.Ledger
	broker   *channels.Broker
	engine   *engine.Engine
	brands   *brands.Service
	tenants  *tenants.Service
	log      *slog.Logger
}

func wire(ctx context.Context, cfg *config.Config, pool *pgxpool.Pool, log *slog.Logger) (*app, error) {
	clk := clock.Real{}
	st := store.New(pool)
	tenantSvc, err := tenants.New(st, cfg.AppSecret, clk)
	if err != nil {
		return nil, err
	}
	brandSvc, err := brands.NewService(st, clk)
	if err != nil {
		return nil, err
	}
	if n, err := brandSvc.Seed(ctx); err != nil {
		return nil, fmt.Errorf("seed brands: %w", err)
	} else if n > 0 {
		log.Info("brand configs seeded", "count", n)
	}
	recorder := store.NewCallRecorder(pool, "", "", store.CallRecorderConfig{Logger: log})
	registry := tms.NewRegistry(cfg.TMSBaseURL, tms.WithRPM(cfg.TMSRPM), tms.WithObserver(recorder))
	ledger := writeback.New(st, writeback.RegistryClients(registry), writeback.Config{
		Clock: clk, Logger: log, DefaultDeadline: cfg.TurnDeadline, KeyResolver: tenantSvc.APIKey,
	})
	broker := channels.NewBroker(0)
	gateway := channels.NewGateway(st, broker, clk, engine.KillFunc(st, brandSvc), log)
	eng, err := engine.New(engine.Config{
		Store:   st,
		Clients: func(apiKey string) engine.TMSClient { return registry.Get(apiKey) },
		Ledger:  ledger, Gateway: gateway, Broker: broker, Brands: brandSvc, Tenants: tenantSvc,
		Clock: clk, Logger: log, LLMMode: cfg.LLMMode, Secret: cfg.AppSecret,
		TurnDeadline: cfg.TurnDeadline, ReminderDelay: cfg.ReminderDelay, HandoffDelay: cfg.HandoffDelay,
		ContactWindow: cfg.ContactWindow,
		// Fallback: wired to internal/llm by the orchestrator; nil = rules only.
	})
	if err != nil {
		return nil, err
	}
	return &app{store: st, registry: registry, recorder: recorder, ledger: ledger, broker: broker, engine: eng,
		brands: brandSvc, tenants: tenantSvc, log: log}, nil
}

func (a *app) close() {
	a.registry.Close()
	a.recorder.Close()
}

// background drives timers and reconciliation until the jobs worker
// (River) replaces it: DueSweep every 30s, ReconcilePending every 60s.
func (a *app) background(ctx context.Context) {
	sweep := time.NewTicker(30 * time.Second)
	reconcile := time.NewTicker(60 * time.Second)
	defer sweep.Stop()
	defer reconcile.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-sweep.C:
			if n, err := a.engine.DueSweep(ctx, now); err != nil {
				a.log.Warn("due sweep", "timers", n, "err", err)
			}
		case <-reconcile.C:
			done, err := a.ledger.ReconcilePending(ctx, 50)
			if err != nil {
				a.log.Warn("reconcile pending", "err", err)
			}
			if len(done) > 0 {
				if err := a.engine.HandleReconciled(ctx, done); err != nil {
					a.log.Warn("handle reconciled", "err", err)
				}
			}
		}
	}
}

// healthcheck probes the local /healthz; used by the distroless image, which
// has no curl/wget.
func healthcheck() int {
	addr := os.Getenv("HTTP_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "healthcheck: bad HTTP_ADDR:", err)
		return 1
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	url := "http://" + net.JoinHostPort(host, port) + "/healthz"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil) //nolint:gosec // local probe of our own listener
	if err != nil {
		return 1
	}
	resp, err := http.DefaultClient.Do(req) //nolint:gosec // local probe of our own listener (G704 false positive)
	if err != nil {
		fmt.Fprintln(os.Stderr, "healthcheck:", err)
		return 1
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}
