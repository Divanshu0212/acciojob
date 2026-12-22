// Package ingest brings NDRs in from the TMS (poller + webhook), scores
// them (₹-at-risk priority, ghost-attempt radar) and decides when the
// first contact goes out (quiet hours, start budget). docs/PLANNING.md
// §5.1, §7.3, §7.5.
//
// One path for every source: Ingest upserts by (tenant, ndr_id), so the
// webhook and the poller dedupe against each other. Starting conversations
// is separate: automatic rounds (Dispatch / StartTop) never send anything
// outside the contact window, and starts a person asks for (start.go) only
// when that person says so.
package ingest

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Divanshu0212/acciojob/internal/agent/engine"
	"github.com/Divanshu0212/acciojob/internal/channels"
	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/config"
	"github.com/Divanshu0212/acciojob/internal/safety"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tenants"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

// Sources (ndr_events.source).
const (
	SourcePoll    = "poll"
	SourceWebhook = "webhook"
)

// MaxStartAttempts is how many failed automatic starts an NDR gets before
// it is skipped (start_failed) and left to ops.
const MaxStartAttempts = 3

// StartFunc opens a conversation (webchat) for an AWB and returns its id.
// EngineStarter adapts the conversation engine; tests and the ops API can
// pass anything with this shape.
type StartFunc func(ctx context.Context, apiKey, awb, source string) (conversationID string, err error)

// EngineStart is the slice of *engine.Engine EngineStarter needs.
type EngineStart interface {
	Start(ctx context.Context, in engine.StartInput) (engine.StartResult, error)
}

// EngineStarter adapts the engine to a StartFunc (channel webchat).
func EngineStarter(e EngineStart) StartFunc {
	return func(ctx context.Context, apiKey, awb, source string) (string, error) {
		r, err := e.Start(ctx, engine.StartInput{TenantAPIKey: apiKey, AWB: awb, Channel: "webchat", Source: source})
		return r.Conversation.ID, err
	}
}

// Config configures an Ingestor.
type Config struct {
	Store    *store.Store
	Registry *tms.Registry
	Tenants  *tenants.Service
	// APIKey is the tenant to ingest (TMS_API_KEY). Secret: never logged.
	APIKey string
	// Secret is APP_SECRET (phone hash for the suppression check).
	Secret string
	// OptOutScope is OPTOUT_SCOPE ("" = phone). Ingest starts webchat
	// conversations, so a phone-wide STOP skips the phone's other NDRs.
	OptOutScope store.OptOutScope
	// Window is CONTACT_WINDOW (IST).
	Window config.ContactWindow
	// Start opens conversations; nil = ingest and prioritise only.
	Start StartFunc
	// AutoStart lets Dispatch start conversations (INGEST_AUTOSTART).
	AutoStart bool
	// StartsPerMin is the first-contact budget (INGEST_STARTS_PER_MIN, default 6).
	StartsPerMin int
	// PerPage is the feed page size (default 50).
	PerPage int
	// MaxPagesPerPoll bounds one poll (default 20); the cursor carries on.
	MaxPagesPerPoll int
	// PagePause paces pages within a poll (default 500ms; negative = none),
	// on top of lane P2 yielding to live turns and write-back.
	PagePause time.Duration
	// Broker receives a QueueEvent when the waiting queue changes (nil = none).
	Broker *channels.Broker
	Clock  clock.Clock
	Logger *slog.Logger
}

// Ingestor ingests and prioritises NDRs for one tenant. Safe for concurrent use.
type Ingestor struct {
	cfg    Config
	st     *store.Store
	clock  clock.Clock
	log    *slog.Logger
	budget *Budget

	startMu sync.Mutex // one start at a time (no double starts)

	mu     sync.Mutex
	tenant tenants.Tenant

	req requests // starts asked for by a person, waiting for the budget (start.go)
}

// New builds an Ingestor.
func New(cfg Config) (*Ingestor, error) {
	if cfg.Store == nil || cfg.Registry == nil || cfg.Tenants == nil {
		return nil, errors.New("ingest: Store, Registry and Tenants are required")
	}
	if cfg.APIKey == "" {
		return nil, errors.New("ingest: APIKey (TMS_API_KEY) is required")
	}
	if cfg.Clock == nil {
		cfg.Clock = clock.Real{}
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Window.Start == cfg.Window.End {
		cfg.Window = config.ContactWindow{Start: 8 * time.Hour, End: 21 * time.Hour}
	}
	if cfg.PerPage <= 0 {
		cfg.PerPage = tms.DefaultPerPage
	}
	if cfg.MaxPagesPerPoll <= 0 {
		cfg.MaxPagesPerPoll = 20
	}
	if cfg.PagePause == 0 {
		cfg.PagePause = 500 * time.Millisecond
	}
	i := &Ingestor{
		cfg: cfg, st: cfg.Store, clock: cfg.Clock,
		log:    cfg.Logger.With("component", "ingest", "key_fp", tms.KeyFingerprint(cfg.APIKey)),
		budget: NewBudget(cfg.StartsPerMin, cfg.Clock),
	}
	i.req.init()
	return i, nil
}

// AutoStart reports whether Dispatch starts conversations.
func (i *Ingestor) AutoStart() bool { return i.cfg.AutoStart && i.cfg.Start != nil }

// Budget exposes the start budget (console).
func (i *Ingestor) Budget() *Budget { return i.budget }

func (i *Ingestor) resolve(ctx context.Context) (tenants.Tenant, *tms.Client, error) {
	i.mu.Lock()
	t := i.tenant
	i.mu.Unlock()
	if t.ID == "" {
		var err error
		t, err = i.cfg.Tenants.Upsert(ctx, i.cfg.APIKey)
		if err != nil {
			return tenants.Tenant{}, nil, fmt.Errorf("ingest: tenant: %w", err)
		}
		i.mu.Lock()
		i.tenant = t
		i.mu.Unlock()
	}
	return t, i.cfg.Registry.GetForTenant(t.APIKey, t.ID), nil
}

// TenantID returns the ingested tenant's id.
func (i *Ingestor) TenantID(ctx context.Context) (string, error) {
	t, _, err := i.resolve(ctx)
	return t.ID, err
}

// ---- Ingest -----------------------------------------------------------------

// IngestResult counts one Ingest call.
type IngestResult struct {
	Received int `json:"received"`
	New      int `json:"new"`
	Updated  int `json:"updated"`
	Invalid  int `json:"invalid"` // missing ndr_id/awb
}

func (r *IngestResult) add(o IngestResult) {
	r.Received += o.Received
	r.New += o.New
	r.Updated += o.Updated
	r.Invalid += o.Invalid
}

// Ingest upserts NDRs (idempotent by tenant + ndr_id) and stores their
// priority, ghost score and contactable_at, in one transaction.
func (i *Ingestor) Ingest(ctx context.Context, ndrs []tms.NDR, source string) (IngestResult, error) {
	res := IngestResult{Received: len(ndrs)}
	if len(ndrs) == 0 {
		return res, nil
	}
	ten, _, err := i.resolve(ctx)
	if err != nil {
		return res, err
	}
	now := i.clock.Now()
	contactable := ContactableAt(i.cfg.Window, now)
	seen := map[string]bool{}
	var added []string
	ids := make([]string, 0, len(ndrs))
	for _, n := range ndrs {
		ids = append(ids, n.NDRID)
	}
	err = i.st.WithTx(ctx, func(tx pgx.Tx) error {
		existing, err := store.ExistingNDRIDs(ctx, tx, ten.ID, ids)
		if err != nil {
			return err
		}
		for _, n := range ndrs {
			if n.NDRID == "" || n.AWB == "" {
				res.Invalid++
				continue
			}
			if seen[n.NDRID] {
				continue
			}
			seen[n.NDRID] = true
			if source == SourcePoll && n.Status == "" {
				n.Status = tms.NDRStatusOpen // the poller reads the open feed
			}
			ev, err := store.UpsertNDR(ctx, tx, ten.ID, n, source, now)
			if err != nil {
				return err
			}
			ghost, signals := Ghost(n)
			if err := store.SetNDRScores(ctx, tx, ev.ID, store.NDRScores{
				Priority: Priority(n.CODAmount, n.ReasonCode, max(n.AttemptNo, 1)), Ghost: ghost,
				GhostSignals: signals, ContactableAt: contactable,
			}); err != nil {
				return err
			}
			if existing[n.NDRID] {
				res.Updated++
			} else {
				res.New++
				added = append(added, ev.ID)
			}
		}
		return nil
	})
	if err != nil {
		return IngestResult{Received: len(ndrs)}, err
	}
	i.publish(QueueEvent{Added: added})
	return res, nil
}

// ---- Poll -------------------------------------------------------------------

// PollResult is one poll run.
type PollResult struct {
	IngestResult
	Pages    int  `json:"pages"`
	LastPage int  `json:"last_page"` // cursor after this run (0 = sweep complete)
	Total    int  `json:"total"`
	Done     bool `json:"done"`
}

// Poll runs one bounded sweep of the open NDR feed on lane P2, resuming
// from the persisted cursor (ingest_cursors): a page that fails is fetched
// again by the next poll, pages before it are not.
func (i *Ingestor) Poll(ctx context.Context) (PollResult, error) {
	var out PollResult
	_, client, err := i.resolve(ctx)
	if err != nil {
		return out, err
	}
	sr, err := client.Sweep(ctx, tms.P2, tms.SweepOptions{
		Status:   tms.NDRStatusOpen,
		PerPage:  i.cfg.PerPage,
		Cursor:   store.IngestCursor{DB: i.st.Pool, Now: i.clock.Now},
		MaxPages: i.cfg.MaxPagesPerPoll,
		OnPage: func(ctx context.Context, _ int, ndrs []tms.NDR) error {
			r, err := i.Ingest(ctx, ndrs, SourcePoll)
			if err != nil {
				return err
			}
			out.add(r)
			return sleepCtx(ctx, i.cfg.PagePause)
		},
	})
	out.Pages, out.LastPage, out.Total, out.Done = sr.Pages, sr.LastPage, sr.Total, sr.Done
	if err != nil {
		i.log.Warn("ingest poll failed; next poll resumes from the cursor", "pages", sr.Pages,
			"cursor", sr.LastPage, "err", safety.LogMasker()(err.Error()))
		return out, err
	}
	i.log.Info("ingest poll", "pages", out.Pages, "new", out.New, "updated", out.Updated, "total", out.Total,
		"cursor", out.LastPage, "done", out.Done)
	return out, nil
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// HandleWebhook ingests NDRs pushed by the TMS (ndr.created).
func (i *Ingestor) HandleWebhook(ctx context.Context, ndrs []tms.NDR) (IngestResult, error) {
	r, err := i.Ingest(ctx, ndrs, SourceWebhook)
	if err != nil {
		return r, err
	}
	i.log.Info("ingest webhook", "received", r.Received, "new", r.New, "updated", r.Updated, "invalid", r.Invalid)
	return r, nil
}

// RegisterWebhook registers hookURL for ndr.created events (lane P2).
func (i *Ingestor) RegisterWebhook(ctx context.Context, hookURL string) error {
	_, client, err := i.resolve(ctx)
	if err != nil {
		return err
	}
	return client.RegisterWebhook(ctx, tms.P2, hookURL)
}

// ---- Console ----------------------------------------------------------------

// Queue lists not-yet-started NDRs, highest priority first.
func (i *Ingestor) Queue(ctx context.Context, includeSkipped bool, limit int) ([]store.QueuedNDR, error) {
	ten, _, err := i.resolve(ctx)
	if err != nil {
		return nil, err
	}
	return store.ListQueue(ctx, i.st.Pool, ten.ID, includeSkipped, limit)
}

// Stats summarises the queue now.
func (i *Ingestor) Stats(ctx context.Context) (store.QueueStats, error) {
	ten, _, err := i.resolve(ctx)
	if err != nil {
		return store.QueueStats{}, err
	}
	return store.GetQueueStats(ctx, i.st.Pool, ten.ID, i.clock.Now())
}

// Scope selects the waiting NDRs of the ingested tenant for the console queue.
func (i *Ingestor) Scope(ctx context.Context) (store.WaitingScope, error) {
	ten, _, err := i.resolve(ctx)
	if err != nil {
		return store.WaitingScope{}, err
	}
	now := i.clock.Now()
	return store.WaitingScope{TenantID: ten.ID, Now: now, OpensAt: ContactableAt(i.cfg.Window, now)}, nil
}

// Window is the contact window first contacts are held to.
func (i *Ingestor) Window() config.ContactWindow { return i.cfg.Window }
