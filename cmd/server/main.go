// Command server runs the NDR Rescue service: HTTP API + embedded SPA +
// River workers in one process.
//
// Usage:
//
//	server              run the service
//	server healthcheck  GET /healthz on the local listener (for container healthchecks)
package main

import (
	"cmp"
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
	"github.com/Divanshu0212/acciojob/internal/chaos"
	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/config"
	"github.com/Divanshu0212/acciojob/internal/db"
	"github.com/Divanshu0212/acciojob/internal/httpapi"
	"github.com/Divanshu0212/acciojob/internal/ingest"
	"github.com/Divanshu0212/acciojob/internal/insights"
	"github.com/Divanshu0212/acciojob/internal/jobs"
	"github.com/Divanshu0212/acciojob/internal/llm"
	"github.com/Divanshu0212/acciojob/internal/logging"
	"github.com/Divanshu0212/acciojob/internal/metrics"
	"github.com/Divanshu0212/acciojob/internal/outcomes"
	"github.com/Divanshu0212/acciojob/internal/safety"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/telegram"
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

	dsn, rewritten := db.DirectDSN(cfg.DatabaseURL)
	if rewritten {
		log.Warn("DATABASE_URL is Neon's pooled address: using the direct one, which the job queue needs")
	}
	pool, err := db.NewPool(ctx, dsn)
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

	// Feature wiring: store, TMS registry (behind the chaos transport),
	// ledger, gateway, engine, console + chat + eval modules.
	app, err := wire(ctx, cfg, pool, log, shutdownCtx)
	if err != nil {
		return err
	}
	defer app.close()
	go app.realtime.Run(shutdownCtx)
	if app.telegram != nil {
		done := make(chan struct{})
		go func() { app.telegram.Run(shutdownCtx); close(done) }()
		defer func() { // before the database closes
			beginShutdown()
			select {
			case <-done:
			case <-time.After(20 * time.Second):
				log.Warn("stop telegram: still sending")
			}
		}()
	}

	// Background jobs (River): reminders/handoffs, reconciliation, NDR
	// polling + dispatch, webhook registration.
	hook := ""
	if app.ingestor != nil && cfg.PublicBaseURL != "" {
		hook = httpapi.WebhookURL(cfg.PublicBaseURL, cfg.WebhookSecret)
	}
	runner, err := jobs.Start(ctx, jobs.Deps{Pool: pool, Engine: app.engine, Ledger: app.ledger, Scheduler: app.sched,
		Ingestor: app.ingestor, WebhookURL: hook, Deliveries: app.outcomes, PollEvery: cfg.IngestPollInterval, Logger: log})
	if err != nil {
		return fmt.Errorf("start jobs: %w", err)
	}
	defer func() {
		sctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := runner.Stop(sctx); err != nil {
			log.Warn("stop jobs", "err", err)
		}
	}()

	deps := httpapi.Deps{
		Logger:   log,
		DB:       pool,
		Static:   web.Dist(),
		Shutdown: shutdownCtx,
		Modules: []httpapi.Module{
			&httpapi.EvalModule{Enabled: cfg.EvalHooks, Engine: app.engine, Store: app.store, Logger: log},
			app.ops,
			app.chat,
			httpapi.NewWebhookModule(app.ingestor, cfg.WebhookSecret, log),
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
	chaos    *chaos.Controller
	realtime *httpapi.Realtime
	ops      *httpapi.OpsModule
	chat     *httpapi.ChatModule
	sched    *jobs.Scheduler
	ingestor *ingest.Ingestor
	outcomes *outcomes.Checker
	telegram *telegram.Bridge // nil: no TELEGRAM_BOT_TOKEN
	log      *slog.Logger
}

func wire(ctx context.Context, cfg *config.Config, pool *pgxpool.Pool, log *slog.Logger, shutdown context.Context) (*app, error) {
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
	// Every TMS request goes through the chaos transport (off unless enabled
	// from the console or CHAOS=on), so the live demo injects faults
	// against the real sandbox.
	chaosT := chaos.New(http.DefaultTransport.(*http.Transport).Clone())
	chaosT.SetIncludeEval(cfg.ChaosIncludeEval)
	chaosCtl := &chaos.Controller{T: chaosT, St: st}
	if cs, err := chaosCtl.Load(ctx, cfg.Chaos == "on"); err != nil {
		return nil, fmt.Errorf("load chaos settings: %w", err)
	} else if cs.Enabled {
		log.Warn("chaos transport enabled", "p500", cs.P500, "p_lost_response", cs.PLostResponse, "p429", cs.P429, "latency_ms", cs.LatencyMS)
	}
	registry := tms.NewRegistry(cfg.TMSBaseURL, tms.WithRPM(cfg.TMSRPM), tms.WithObserver(recorder),
		tms.WithHTTPClient(&http.Client{Transport: chaosT}))
	ledger := writeback.New(st, writeback.RegistryClients(registry), writeback.Config{
		Clock: clk, Logger: log, DefaultDeadline: cfg.TurnDeadline, KeyResolver: tenantSvc.APIKey,
	})
	broker := channels.NewBroker(0)
	optOutScope, err := store.ParseOptOutScope(cfg.OptOutScope)
	if err != nil {
		return nil, err
	}
	gateway := channels.NewGateway(st, broker, clk, engine.KillFunc(st, brandSvc), log)
	gateway.SetOptOutScope(optOutScope)
	// LLM fallback: masked text only; every call (incl. the masked prompt the
	// Privacy page shows) is recorded in llm_calls by the sink.
	sink := store.NewLLMCallSink(pool, log)
	provider := llm.New(*cfg, llm.Options{Sink: sink, Logger: log})
	fb := engine.NewLLMFallback(provider, engine.LLMFallbackOptions{Mode: cfg.LLMMode})
	sched := jobs.NewScheduler(clk, log)
	eng, err := engine.New(engine.Config{
		Store:    st,
		Registry: registry, Fallback: fb, Scheduler: sched,
		Ledger: ledger, Gateway: gateway, Broker: broker, Brands: brandSvc, Tenants: tenantSvc,
		Clock: clk, Logger: log, LLMMode: cfg.LLMMode, Secret: cfg.AppSecret,
		TurnDeadline: cfg.TurnDeadline, ReminderDelay: cfg.ReminderDelay, HandoffDelay: cfg.HandoffDelay,
		ContactWindow: cfg.ContactWindow, OptOutScope: optOutScope,
	})
	if err != nil {
		return nil, err
	}

	// NDR ingestion (poll + webhook) for our own tenant, when enabled.
	var ing *ingest.Ingestor
	if cfg.IngestEnabled && cfg.TMSAPIKey != "" {
		ing, err = ingest.New(ingest.Config{Store: st, Registry: registry, Tenants: tenantSvc, APIKey: cfg.TMSAPIKey,
			Secret: cfg.AppSecret, OptOutScope: optOutScope, Window: cfg.ContactWindow, Start: ingest.EngineStarter(eng),
			AutoStart: cfg.IngestAutostart, StartsPerMin: cfg.IngestStartsPerMin, Broker: broker, Logger: log})
		if err != nil {
			return nil, fmt.Errorf("ingest: %w", err)
		}
	}

	// Ops console + customer chat + SSE.
	users, err := config.ParseOpsUsers(cfg.OpsUsers)
	if err != nil {
		return nil, err
	}
	rt := httpapi.NewRealtime(broker, shutdown, log)
	metricsSvc := &metrics.Service{St: st, MsgCostINR: cfg.MsgCostINR, RTOCostINR: cfg.RTOCostINR}
	resilience := &metrics.ResilienceSource{St: st, Stats: registry.Stats,
		Chaos: func() store.ChaosSettings { return chaosT.Get().Settings() }}
	rt.Kpis = func(ctx context.Context) (any, error) { return metricsSvc.Kpis(ctx) }
	calls := &httpapi.CallRegistry{}
	shipments := func(lane tms.Lane) func(context.Context, string, string) (tms.Shipment, error) {
		return func(ctx context.Context, tenantID, awb string) (tms.Shipment, error) {
			key, err := tenantSvc.APIKey(ctx, tenantID)
			if err != nil {
				return tms.Shipment{}, err
			}
			return registry.GetForTenant(key, tenantID).GetShipment(ctx, lane, awb)
		}
	}
	ops := &httpapi.OpsModule{
		Auth: httpapi.NewAuth(users, cfg.AppSecret, 0, nil), Engine: eng, Store: st, Brands: brandSvc, Realtime: rt,
		Metrics: metricsSvc, Resilience: resilience, Insights: &insights.Service{St: st, RTOCost: cfg.RTOCostINR},
		Chaos: chaosCtl, Calls: calls, Ledger: ledger, Secret: cfg.AppSecret, PublicBaseURL: cfg.PublicBaseURL, EvalHooks: cfg.EvalHooks,
		LLM:           httpapi.LLMInfo{Mode: cfg.LLMMode, Provider: cfg.LLMProvider, Model: cmp.Or(provider.Model(), cfg.LLMModel), Prices: llm.ConfiguredPrices(*cfg)},
		LLMKeys:       func() []llm.KeyStat { return llm.KeyStatsOf(provider) },
		ReminderDelay: cfg.ReminderDelay, HandoffDelay: cfg.HandoffDelay, Clock: clk, Logger: log,
		Shipments: shipments(tms.P1), // a person is looking at the page: before the NDR sweep
	}
	rt.Resilience = func(ctx context.Context) (any, error) { return ops.ResiliencePayload(ctx) }
	chat := &httpapi.ChatModule{Engine: eng, Store: st, Secret: cfg.AppSecret, Realtime: rt, Calls: calls, Logger: log}
	if ing != nil {
		ops.Queue = ing
	}
	var tg *telegram.Bridge
	if cfg.TelegramBotToken != "" {
		tg = telegram.New(telegram.Config{Token: cfg.TelegramBotToken, Engine: eng, Store: st, Broker: broker, Clock: clk, Logger: log,
			ValidToken: func(id, token string) bool { return httpapi.ValidChatToken(cfg.AppSecret, id, token) },
			ChatToken:  func(id string) string { return httpapi.ChatToken(cfg.AppSecret, id) }})
		ops.TelegramURL = tg.LinkURL
	}
	return &app{store: st, registry: registry, recorder: recorder, ledger: ledger, broker: broker, engine: eng,
		brands: brandSvc, tenants: tenantSvc, chaos: chaosCtl, realtime: rt, ops: ops, chat: chat, sched: sched,
		ingestor: ing, telegram: tg, log: log,
		outcomes: &outcomes.Checker{Store: st, Shipment: shipments(tms.P2), Clock: clk}}, nil
}

func (a *app) close() {
	if a.ingestor != nil {
		a.ingestor.Close()
	}
	a.registry.Close()
	a.recorder.Close()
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
