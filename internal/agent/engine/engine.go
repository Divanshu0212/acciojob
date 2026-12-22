// Package engine is the conversation engine (docs/PLANNING.md §5.3, §6):
// it opens a conversation for an NDR, runs every customer turn through the
// pipeline (lock → dedupe → pre-intercepts → language → rules NLU → LLM
// fallback → validation → playbook decision → confirm-back → ledger write →
// templated reply → timeline + Decision Trace), and drives reminders and
// handoffs. It is correct without the LLM; the LLM only fills gaps.
//
// Public API (used by the eval hooks, the ops API and the jobs worker):
//
//	Start, HandleTurn                      customer side
//	Takeover, Handback, OpsReply,
//	OpsAction, Approve, HandoffSummary     ops side
//	FireReminder, FireHandoff, Tick,
//	DueSweep, HandleReconciled             timers and reconciliation
//	View                                   transcript + timeline
package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/Divanshu0212/acciojob/internal/agent/datewin"
	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
	"github.com/Divanshu0212/acciojob/internal/agent/templates"
	"github.com/Divanshu0212/acciojob/internal/brands"
	"github.com/Divanshu0212/acciojob/internal/channels"
	"github.com/Divanshu0212/acciojob/internal/chaos"
	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/config"
	"github.com/Divanshu0212/acciojob/internal/safety"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tenants"
	"github.com/Divanshu0212/acciojob/internal/tms"
	"github.com/Divanshu0212/acciojob/internal/writeback"
)

// TMSClient is what the engine reads from the TMS (writes go through the ledger).
type TMSClient interface {
	GetNDRByAWB(ctx context.Context, lane tms.Lane, awb string) (tms.NDR, error)
	GetShipment(ctx context.Context, lane tms.Lane, awb string) (tms.Shipment, error)
	Pincode(ctx context.Context, lane tms.Lane, pincode string) (tms.PincodeResult, error)
}

var _ TMSClient = (*tms.Client)(nil)

// ClientFunc returns the TMS client for an API key.
type ClientFunc func(apiKey string) TMSClient

// client returns the TMS client for a tenant's key: Registry.GetForTenant
// when a Registry is wired (tms_calls rows then carry tenant_id + key_fp),
// else Clients.
func (e *Engine) client(apiKey, tenantID string) TMSClient {
	if e.cfg.Registry != nil {
		return e.cfg.Registry.GetForTenant(apiKey, tenantID)
	}
	return e.cfg.Clients(apiKey)
}

// Ledger is the subset of *writeback.Ledger the engine uses.
type Ledger interface {
	Execute(ctx context.Context, in writeback.Intent, opts writeback.ExecOpts) (writeback.Result, error)
}

var _ Ledger = (*writeback.Ledger)(nil)

// Errors returned by the public API.
var (
	ErrNotFound       = errors.New("engine: conversation not found")
	ErrBadInput       = errors.New("engine: invalid input")
	ErrTMSAuth        = errors.New("engine: the TMS rejected the API key")
	ErrNDRNotFound    = errors.New("engine: the TMS has no NDR for this AWB")
	ErrTMSUnavailable = errors.New("engine: the TMS is unavailable")
	ErrNoApproval     = errors.New("engine: nothing is awaiting approval")
	ErrBadAction      = errors.New("engine: unknown or invalid ops action")
)

// Config wires the engine. Store, Registry (or Clients), Ledger, Gateway,
// Brands and Tenants are required.
type Config struct {
	Store *store.Store
	// Registry hands out per-key TMS clients stamped with our tenant id
	// (Registry.GetForTenant). Preferred over Clients, which is kept for
	// tests and callers without a registry.
	Registry *tms.Registry
	Clients  ClientFunc
	Ledger   Ledger
	Gateway  *channels.Gateway
	Broker   *channels.Broker
	Brands   *brands.Service
	Tenants  *tenants.Service
	Clock    clock.Clock
	Logger   *slog.Logger
	// Fallback is the LLM layer (NewLLMFallback(llm.New(...), ...)); nil →
	// NoopFallback (rules only).
	Fallback Fallback
	// LLMMode is LLM_MODE: off (never call) | fallback (call when the rules
	// are not confident) | always (call every customer turn; confident
	// rules still win, both readings are traced).
	LLMMode string
	// LLM budget per call: min(LLMTimeout, turn time left − LLMTMSReserve);
	// skipped below LLMMinBudget. Defaults 6s / 8s / 2s.
	LLMTimeout, LLMTMSReserve, LLMMinBudget time.Duration
	Scheduler                               Scheduler // nil → NoopScheduler
	// Secret keys phone hashes (APP_SECRET).
	Secret string
	// TurnDeadline bounds TMS work in one synchronous turn (25s).
	TurnDeadline time.Duration
	// ReminderDelay / HandoffDelay are the global defaults (env), overridden
	// by brand config and then by app_settings.
	ReminderDelay time.Duration
	HandoffDelay  time.Duration
	// ContactWindow is the default contact window (IST); brand quiet hours win.
	ContactWindow config.ContactWindow
	// QuietHoursExemptChannels never wait for the contact window (default:
	// "eval": grader-driven synthetic conversations).
	QuietHoursExemptChannels []string
	// DateRules is the reattempt window (default datewin.DefaultRules()).
	DateRules *datewin.Rules
	// OptOutScope is OPTOUT_SCOPE for non-eval channels ("" = phone): how
	// far a STOP reaches within the tenant. Eval is always shipment-scoped.
	OptOutScope store.OptOutScope
}

// Engine is the conversation engine. Safe for concurrent use.
type Engine struct {
	cfg   Config
	st    *store.Store
	clock clock.Clock
	log   *slog.Logger
	locks *convLock
	rules datewin.Rules
	tpl   *templates.Catalog
	llm   Fallback
	sched Scheduler
}

// New builds an engine.
func New(cfg Config) (*Engine, error) {
	if cfg.Store == nil || (cfg.Clients == nil && cfg.Registry == nil) || cfg.Ledger == nil || cfg.Gateway == nil ||
		cfg.Brands == nil || cfg.Tenants == nil {
		return nil, errors.New("engine: Store, Registry (or Clients), Ledger, Gateway, Brands and Tenants are required")
	}
	if cfg.Clock == nil {
		cfg.Clock = clock.Real{}
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Fallback == nil {
		cfg.Fallback = NoopFallback{}
	}
	if cfg.LLMMode == "" {
		cfg.LLMMode = LLMModeFallback
	}
	if cfg.LLMTimeout <= 0 {
		cfg.LLMTimeout = DefaultLLMTimeout
	}
	if cfg.LLMTMSReserve <= 0 {
		cfg.LLMTMSReserve = DefaultLLMTMSReserve
	}
	if cfg.LLMMinBudget <= 0 {
		cfg.LLMMinBudget = DefaultLLMMinBudget
	}
	if cfg.Scheduler == nil {
		cfg.Scheduler = NoopScheduler{}
	}
	if cfg.TurnDeadline <= 0 {
		cfg.TurnDeadline = 25 * time.Second
	}
	if cfg.ReminderDelay <= 0 {
		cfg.ReminderDelay = 2 * time.Hour
	}
	if cfg.HandoffDelay <= cfg.ReminderDelay {
		cfg.HandoffDelay = 2 * cfg.ReminderDelay
	}
	if cfg.ContactWindow.Start == cfg.ContactWindow.End {
		cfg.ContactWindow = config.ContactWindow{Start: 8 * time.Hour, End: 21 * time.Hour}
	}
	if cfg.QuietHoursExemptChannels == nil {
		cfg.QuietHoursExemptChannels = []string{"eval"}
	}
	if cfg.Broker == nil {
		cfg.Broker = cfg.Gateway.Broker()
	}
	rules := datewin.DefaultRules()
	if cfg.DateRules != nil {
		rules = *cfg.DateRules
	}
	return &Engine{
		cfg: cfg, st: cfg.Store, clock: cfg.Clock, log: cfg.Logger.With("component", "engine"),
		locks: newConvLock(cfg.Store.Pool), rules: rules, tpl: templates.Default(),
		llm: cfg.Fallback, sched: cfg.Scheduler,
	}, nil
}

// ---- Start ------------------------------------------------------------------

// StartInput opens a conversation for an AWB.
type StartInput struct {
	TenantAPIKey string
	AWB          string
	Channel      string // eval | webchat | voice | telegram (default webchat)
	Source       string // ndr_events.source: eval | poll | webhook | manual (default by channel)
}

// StartResult is the new conversation and the messages sent to open it.
type StartResult struct {
	Conversation store.Conversation
	Messages     []store.Message
}

// startRetryPause separates the rounds of readNDR.
const startRetryPause = 500 * time.Millisecond

// readNDR reads the shipment's NDR and outlasts a TMS outage for as long as
// ctx allows: without the NDR there is no conversation at all, so one more
// round of retries is always worth more than an error.
func (e *Engine) readNDR(ctx context.Context, c TMSClient, awb string) (tms.NDR, error) {
	for {
		n, err := c.GetNDRByAWB(ctx, tms.P0, awb)
		if !errors.Is(err, tms.ErrTransient) && !errors.Is(err, tms.ErrRateLimited) {
			return n, err
		}
		select {
		case <-ctx.Done():
			return n, err
		case <-time.After(startRetryPause):
		}
	}
}

// Start fetches the NDR (lane P0), records it, opens a NEW conversation
// and sends the opener. A shipment that is already RTO or opted out gets
// no customer message.
func (e *Engine) Start(ctx context.Context, in StartInput) (StartResult, error) {
	if in.AWB == "" || in.TenantAPIKey == "" {
		return StartResult{}, fmt.Errorf("%w: awb and tms_api_key are required", ErrBadInput)
	}
	if in.Channel == "" {
		in.Channel = "webchat"
	}
	if in.Channel == store.ChannelEval {
		ctx = chaos.WithEval(ctx) // graded traffic: no chaos unless CHAOS_INCLUDE_EVAL
	}
	switch in.Channel {
	case "eval", "webchat", "voice", "telegram", "whatsapp":
	default:
		return StartResult{}, fmt.Errorf("%w: unknown channel %q", ErrBadInput, in.Channel)
	}
	if in.Source == "" {
		in.Source = "manual"
		if in.Channel == "eval" {
			in.Source = "eval"
		}
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), e.cfg.TurnDeadline+10*time.Second)
	defer cancel()

	ten, err := e.cfg.Tenants.Upsert(ctx, in.TenantAPIKey)
	if err != nil {
		return StartResult{}, err
	}
	client := e.client(ten.APIKey, ten.ID)
	tctx, tcancel := context.WithTimeout(ctx, e.cfg.TurnDeadline)
	defer tcancel()
	n, err := e.readNDR(tctx, client, in.AWB)
	if err != nil {
		switch {
		case errors.Is(err, tms.ErrUnauthorized):
			return StartResult{}, ErrTMSAuth
		case errors.Is(err, tms.ErrNotFound):
			return StartResult{}, ErrNDRNotFound
		}
		return StartResult{}, fmt.Errorf("%w: %s", ErrTMSUnavailable, safety.LogMasker()(err.Error()))
	}
	now := e.clock.Now()
	ev, err := store.UpsertNDR(ctx, e.st.Pool, ten.ID, n, in.Source, now)
	if err != nil {
		return StartResult{}, err
	}
	var baseline json.RawMessage
	sh, shErr := client.GetShipment(tctx, tms.P0, in.AWB)
	if shErr == nil {
		baseline, _ = json.Marshal(sh)
	} else {
		e.log.Warn("baseline shipment read failed", "awb", in.AWB, "err", shErr)
	}
	brand, err := e.cfg.Brands.Get(ctx, ev.Brand)
	if err != nil {
		return StartResult{}, err
	}
	settings, err := store.GetSettings(ctx, e.st.Pool)
	if err != nil {
		return StartResult{}, err
	}
	pref := replyLang(ev.PreferredLanguage)
	lang := pref
	if lang == "" {
		lang = "en"
	}
	phoneHash := ""
	if ev.Phone != "" {
		phoneHash = safety.PhoneHash(ev.Phone, e.cfg.Secret)
	}
	suppressed, err := store.IsSuppressed(ctx, e.st.Pool, ten.ID, phoneHash, in.AWB, store.ScopeForChannel(in.Channel, e.cfg.OptOutScope))
	if err != nil {
		return StartResult{}, err
	}
	pb := playbookFor(ev.ReasonCode)

	nc := store.NewConversation{
		TenantID: ten.ID, NDREventID: ev.ID, AWB: ev.AWB, Brand: ev.Brand, ReasonCode: ev.ReasonCode,
		Channel: in.Channel, Language: lang, Script: scriptOf(lang), State: store.StateOpened,
		Expected: string(pb.Expected(ev)), PreferredLanguage: pref, Baseline: baseline, Now: now,
	}
	closedKind := ""
	switch {
	case suppressed || (shErr == nil && sh.OptedOut):
		nc.State, nc.Expected, nc.ClosedReason = store.StateOptedOut, string(nlu.ExpectNone), "opted_out"
		nc.Flags = []string{store.FlagOptedOut}
		closedKind = "opted_out"
	case shErr == nil && sh.Status == tms.StatusRTOConfirmed:
		nc.State, nc.Expected, nc.ClosedReason = store.StateClosed, string(nlu.ExpectNone), "rto_confirmed"
		closedKind = "rto"
	case settings.BrandKilled(ev.Brand) || !brand.AgentEnabled:
		nc.State, nc.Expected = store.StateQueued, string(nlu.ExpectNone)
		nc.Flags = []string{store.FlagNeedsHuman}
		closedKind = "killed"
	}
	conv, err := store.InsertConversation(ctx, e.st.Pool, nc)
	if err != nil {
		return StartResult{}, err
	}
	t := e.newTurn(ctx, conv, ev, brand, ten.APIKey)
	t.event(store.ActorSystem, "ndr.received", map[string]any{
		"ndr_id": ev.NDRID, "reason_code": ev.ReasonCode, "attempt_no": ev.AttemptNo, "cod_amount": ev.CODAmount,
		"brand": ev.Brand, "source": in.Source, "night_attempt": nightAttempt(ev.AttemptedAt),
	}, ev.NDRID)
	t.event(store.ActorSystem, "conversation.started", map[string]any{
		"channel": in.Channel, "language": lang, "preferred_language": pref, "state": conv.State,
		"autonomy": brand.Autonomy, "closed": closedKind,
	}, "")

	switch closedKind {
	case "opted_out":
		t.event(store.ActorSystem, "closed", map[string]any{"reason": "opted_out_before_start"}, "")
	case "rto":
		t.slots.FollowupSent = true
		t.say(reply{id: templates.ClosedFollowup, final: true})
		t.event(store.ActorSystem, "closed", map[string]any{"reason": "rto_confirmed_before_start"}, "")
	case "killed":
		t.event(store.ActorSystem, "kill_switch", map[string]any{"queued_for": "ops"}, "")
	default:
		t.sayAll(pb.Opener(t))
		at := e.nextContact(conv, brand, now.Add(e.reminderDelay(brand, settings)))
		t.conv.ReminderAt = &at
		if err := e.sched.ScheduleReminder(ctx, conv.ID, at); err != nil {
			e.log.Warn("schedule reminder", "conversation_id", conv.ID, "err", err)
		}
	}
	if err := t.persist(); err != nil {
		return StartResult{}, err
	}
	e.log.Info("conversation started", "conversation_id", conv.ID, "awb", conv.AWB, "reason", conv.ReasonCode,
		"language", lang, "state", t.conv.State, "messages", len(t.out))
	return StartResult{Conversation: t.conv, Messages: t.sent()}, nil
}

// ---- HandleTurn ---------------------------------------------------------------

// InboundMessage is one customer message.
type InboundMessage struct {
	Text        string
	ClientMsgID string // channel message id / Idempotency-Key ("" = no dedupe)
	Channel     string // default: the conversation's channel
}

// TurnResult is what the customer gets back for one message.
type TurnResult struct {
	Conversation store.Conversation
	Messages     []store.Message // sent this turn (drafts excluded)
	Replayed     bool            // duplicate delivery: stored replies returned
}

// HandleTurn runs one customer turn synchronously, including any TMS
// write-back, and returns the replies sent.
func (e *Engine) HandleTurn(ctx context.Context, convID string, in InboundMessage) (TurnResult, error) {
	if len([]rune(in.Text)) > 4000 {
		in.Text = string([]rune(in.Text)[:4000])
	}
	// The turn finishes even if the caller goes away: a half-done turn is
	// worse than a late one (the ledger already detaches its bookkeeping).
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), e.cfg.TurnDeadline+15*time.Second)
	defer cancel()
	unlock, err := e.locks.lock(ctx, convID)
	if err != nil {
		return TurnResult{}, err
	}
	defer unlock()

	t, err := e.load(ctx, convID)
	if err != nil {
		return TurnResult{}, err
	}
	return t.handle(in)
}

// load builds a turn for an existing conversation.
func (e *Engine) load(ctx context.Context, convID string) (*turn, error) {
	conv, err := store.GetConversation(ctx, e.st.Pool, convID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	ev, err := store.GetNDREvent(ctx, e.st.Pool, conv.NDREventID)
	if err != nil {
		return nil, err
	}
	brand, err := e.cfg.Brands.Get(ctx, conv.Brand)
	if err != nil {
		return nil, err
	}
	return e.newTurn(ctx, conv, ev, brand, ""), nil
}

func (e *Engine) newTurn(ctx context.Context, conv store.Conversation, ev store.NDREvent, brand brands.Config, apiKey string) *turn {
	if conv.Channel == store.ChannelEval {
		ctx = chaos.WithEval(ctx) // graded traffic: no chaos unless CHAOS_INCLUDE_EVAL
	}
	t := &turn{
		e: e, ctx: ctx, conv: conv, ndr: ev, brand: brand, slots: decodeSlots(conv.Slots), apiKey: apiKey,
		now: e.clock.Now(),
		vault: safety.NewVault(safety.Seed{Name: ev.CustomerName, Phone: ev.Phone, AddressLine1: ev.Address.Line1,
			City: ev.City}),
	}
	if ev.Phone != "" {
		t.phoneHash = safety.PhoneHash(ev.Phone, e.cfg.Secret)
	}
	t.startState = conv.State
	t.deadline = time.Now().Add(e.cfg.TurnDeadline)
	return t
}

func nightAttempt(at *time.Time) bool {
	if at == nil {
		return false
	}
	h := at.In(clock.IST).Hour()
	return h >= 22 || h < 6
}

// reminderDelay: app_settings override > brand > env.
func (e *Engine) reminderDelay(b brands.Config, s store.Settings) time.Duration {
	switch {
	case s.ReminderDelayS > 0:
		return time.Duration(s.ReminderDelayS) * time.Second
	case b.ReminderDelayS > 0:
		return time.Duration(b.ReminderDelayS) * time.Second
	}
	return e.cfg.ReminderDelay
}

// handoffDelay is the total no-reply time before handoff (from the opener).
func (e *Engine) handoffDelay(b brands.Config, s store.Settings) time.Duration {
	d := e.cfg.HandoffDelay
	switch {
	case s.HandoffDelayS > 0:
		d = time.Duration(s.HandoffDelayS) * time.Second
	case b.HandoffDelayS > 0:
		d = time.Duration(b.HandoffDelayS) * time.Second
	}
	if r := e.reminderDelay(b, s); d <= r {
		d = 2 * r
	}
	return d
}

// window returns the IST contact window for a brand.
func (e *Engine) window(b brands.Config) config.ContactWindow {
	if s, en, ok := b.ContactWindow(); ok {
		return config.ContactWindow{Start: s, End: en}
	}
	return e.cfg.ContactWindow
}

func (e *Engine) quietExempt(conv store.Conversation) bool {
	return contains(e.cfg.QuietHoursExemptChannels, conv.Channel)
}

// nextContact moves t into the contact window (IST) unless the channel is
// exempt.
func (e *Engine) nextContact(conv store.Conversation, b brands.Config, t time.Time) time.Time {
	if e.quietExempt(conv) {
		return t
	}
	w := e.window(b)
	if w.Contains(t.In(clock.IST)) {
		return t
	}
	ist := t.In(clock.IST)
	start := time.Date(ist.Year(), ist.Month(), ist.Day(), 0, 0, 0, 0, clock.IST).Add(w.Start)
	if !start.After(ist) {
		start = start.AddDate(0, 0, 1)
	}
	return start
}

func (e *Engine) inContactWindow(conv store.Conversation, b brands.Config, t time.Time) bool {
	return e.quietExempt(conv) || e.window(b).Contains(t.In(clock.IST))
}

func (e *Engine) killed(ctx context.Context, brand brands.Config) (bool, error) {
	s, err := store.GetSettings(ctx, e.st.Pool)
	if err != nil {
		return false, err
	}
	return s.BrandKilled(brand.Brand) || !brand.AgentEnabled, nil
}

// KillFunc adapts the engine's kill-switch rule for the gateway.
func KillFunc(st *store.Store, b *brands.Service) channels.KillFunc {
	return func(ctx context.Context, brand string) (bool, error) {
		s, err := store.GetSettings(ctx, st.Pool)
		if err != nil {
			return false, err
		}
		if s.BrandKilled(brand) {
			return true, nil
		}
		c, err := b.Get(ctx, brand)
		if err != nil {
			return false, err
		}
		return !c.AgentEnabled, nil
	}
}
