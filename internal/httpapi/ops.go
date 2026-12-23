package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/Divanshu0212/acciojob/internal/agent/engine"
	"github.com/Divanshu0212/acciojob/internal/brands"
	"github.com/Divanshu0212/acciojob/internal/channels"
	"github.com/Divanshu0212/acciojob/internal/chaos"
	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/insights"
	"github.com/Divanshu0212/acciojob/internal/llm"
	"github.com/Divanshu0212/acciojob/internal/metrics"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tms"
	"github.com/Divanshu0212/acciojob/internal/writeback"
)

// OpsEngine is the slice of the conversation engine the console uses.
type OpsEngine interface {
	Takeover(ctx context.Context, convID, user string) (store.Conversation, error)
	Handback(ctx context.Context, convID, user string) (store.Conversation, error)
	OpsReply(ctx context.Context, convID, user, text string) (store.Message, error)
	OpsAction(ctx context.Context, convID, user string, in engine.OpsActionInput) (engine.OpsActionResult, error)
	Approve(ctx context.Context, convID, user string) (engine.OpsActionResult, error)
	HandoffSummary(ctx context.Context, convID string) (engine.Summary, error)
	View(ctx context.Context, convID string) (engine.View, error)
	DueSweep(ctx context.Context, now time.Time) (int, error)
	HandleReconciled(ctx context.Context, results []writeback.Result) error
}

var _ OpsEngine = (*engine.Engine)(nil)

// ShipmentReader reads a shipment from the TMS for a tenant (lane P2).
type ShipmentReader func(ctx context.Context, tenantID, awb string) (tms.Shipment, error)

// Reconciler settles open TMS writes on request (*writeback.Ledger).
type Reconciler interface {
	ReconcileNow(ctx context.Context, limit int) ([]writeback.Result, error)
}

var _ Reconciler = (*writeback.Ledger)(nil)

// LLMInfo is shown on the Settings page.
type LLMInfo struct {
	Mode     string `json:"mode"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
	// Prices are the paid list prices behind the cost meter, ₹ per million
	// tokens, for the models in use.
	Prices []llm.ModelPrice `json:"prices"`
}

// OpsModule mounts the ops console API (/api/ops/*): auth, queue,
// conversation detail and human controls, dashboards, brands, settings,
// privacy and the ops SSE stream.
type OpsModule struct {
	Auth       *Auth
	Engine     OpsEngine
	Store      *store.Store
	Brands     *brands.Service
	Realtime   *Realtime
	Metrics    *metrics.Service
	Resilience *metrics.ResilienceSource
	Insights   *insights.Service
	Chaos      *chaos.Controller // nil: chaos settings are stored but not applied
	Shipments  ShipmentReader    // nil: no live TMS timeline
	Calls      *CallRegistry
	Ledger     Reconciler // nil: no manual reconcile
	// Queue is the NDR intake (ingest.Ingestor): the waiting rows of the
	// queue and their start buttons. Nil = ingestion off, no waiting rows.
	Queue QueueStarter

	Secret        string
	PublicBaseURL string
	EvalHooks     bool
	LLM           LLMInfo
	// LLMKeys returns the pooled LLM key stats for the Resilience page
	// (llm.KeyStatsOf(provider)); nil = none. Fingerprints only.
	LLMKeys func() []llm.KeyStat
	// TelegramURL is the link that moves a conversation to Telegram; nil or
	// "" = no bot.
	TelegramURL   func(convID string) string
	ReminderDelay time.Duration
	HandoffDelay  time.Duration
	Clock         clock.Clock
	Logger        *slog.Logger

	// TMSTimelineTTL caches the live TMS timeline per conversation (30s);
	// TMSTimelineTimeout bounds one read (15s: a sweep can hold the budget).
	TMSTimelineTTL, TMSTimelineTimeout time.Duration

	once     sync.Once
	tmsMu    sync.Mutex
	tmsCache map[string]tmsCached
	hoMu     sync.Mutex
	hoCache  map[string]hoCached
}

type tmsCached struct {
	at       time.Time
	updated  time.Time // conversation updated_at when fetched
	shipment tms.Shipment
}

type hoCached struct {
	updated time.Time
	h       *Handoff
}

func (m *OpsModule) init() {
	m.once.Do(func() {
		if m.Logger == nil {
			m.Logger = slog.New(slog.DiscardHandler)
		}
		if m.Clock == nil {
			m.Clock = clock.Real{}
		}
		if m.Calls == nil {
			m.Calls = &CallRegistry{}
		}
		if m.TMSTimelineTTL == 0 {
			m.TMSTimelineTTL = 30 * time.Second
		}
		if m.TMSTimelineTimeout == 0 {
			m.TMSTimelineTimeout = 15 * time.Second
		}
		m.tmsCache = map[string]tmsCached{}
		m.hoCache = map[string]hoCached{}
		if m.Realtime != nil && m.Realtime.Summary == nil {
			m.Realtime.Summary = m.Summary
		}
		if m.Realtime != nil && m.Realtime.WaitingRows == nil {
			m.Realtime.WaitingRows = m.WaitingRows
		}
	})
}

// Mount implements Module. Paths are registered in full (the /api/ops
// prefix is shared with sse.go, see router.go).
func (m *OpsModule) Mount(r chi.Router) {
	m.init()
	r.Post("/api/ops/login", m.login)
	r.Post("/api/ops/logout", m.logout)
	r.Group(func(r chi.Router) {
		r.Use(m.Auth.RequireOps)
		r.Get("/api/ops/me", m.me)
		r.Get("/api/ops/conversations", m.list)
		r.Get("/api/ops/conversations/{id}", m.detail)
		r.Get("/api/ops/conversations/{id}/tms-timeline", m.tmsTimeline)
		r.Get("/api/ops/conversations/{id}/handoff", m.handoffCard)
		r.Get("/api/ops/conversations/{id}/incident", m.incident)
		r.Post("/api/ops/conversations/{id}/takeover", m.takeover)
		r.Post("/api/ops/conversations/{id}/handback", m.handback)
		r.Post("/api/ops/conversations/{id}/reply", m.reply)
		r.Post("/api/ops/conversations/{id}/actions/{kind}", m.action)
		r.Post("/api/ops/conversations/{id}/approve", m.approve)
		r.Post("/api/ops/conversations/{id}/call", m.call)
		r.Get("/api/ops/queue", m.queueStatus)
		r.Post("/api/ops/queue/{id}/start", m.queueStartOne)
		r.Get("/api/ops/metrics", m.metrics)
		r.Get("/api/ops/resilience", m.resilience)
		r.Get("/api/ops/insights", m.insights)
		r.Get("/api/ops/brands", m.listBrands)
		r.Get("/api/ops/brands/{brand}", m.getBrand)
		r.Get("/api/ops/settings", m.getSettings)
		r.Post("/api/ops/tick", m.tick)
		r.Post("/api/ops/reconcile", m.reconcile)
		if m.Realtime != nil {
			r.Get("/api/ops/stream", m.Realtime.ServeOps)
		}
		r.Group(func(r chi.Router) {
			r.Use(RequireLead)
			r.Put("/api/ops/brands/{brand}", m.putBrand)
			r.Post("/api/ops/settings/kill-switch", m.killSwitch)
			r.Post("/api/ops/settings/chaos", m.setChaos)
			r.Get("/api/ops/privacy/{id}", m.privacy)
			r.Post("/api/ops/queue/start", m.queueStart)
		})
	})
}

func user(r *http.Request) string {
	id, _ := IdentityFrom(r.Context())
	return id.Username
}

// audit records a console action; failures are logged, never fatal.
func (m *OpsModule) audit(r *http.Request, actor, action, target string, payload any) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 3*time.Second)
	defer cancel()
	if err := store.InsertAudit(ctx, m.Store.Pool, actor, action, target, payload, m.Clock.Now()); err != nil {
		m.Logger.Warn("audit log write failed", "action", action, "err", err)
	}
}

func (m *OpsModule) internal(w http.ResponseWriter, err error) {
	m.Logger.Error("ops request failed", "err", err)
	WriteError(w, http.StatusInternalServerError, "internal", "internal error")
}

// decodeOptional decodes a JSON object body; an empty body is allowed.
func decodeOptional(w http.ResponseWriter, r *http.Request, dst any) bool {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBodyBytes))
	if err != nil {
		WriteError(w, http.StatusBadRequest, "bad_request", "request body too large")
		return false
	}
	if strings.TrimSpace(string(b)) == "" {
		return true
	}
	if err := json.Unmarshal(b, dst); err != nil {
		WriteError(w, http.StatusBadRequest, "bad_request", describeDecodeError(err))
		return false
	}
	return true
}

// ---- summaries --------------------------------------------------------------

// ToSummary renders a queue row.
func (m *OpsModule) ToSummary(s store.ConvSummaryRow) ConversationSummary {
	out := ConversationSummary{
		ID: s.ID, NDREventID: s.NDREventID, View: s.View, AWB: s.AWB, Brand: s.Brand, ReasonCode: s.ReasonCode, CourierRemark: s.CourierRemark,
		Language: s.Language, State: s.State, Owner: s.Owner, Outcome: s.Outcome, CODAmount: s.CODAmount,
		AttemptNo: s.AttemptNo, Priority: round2(s.Priority), Flags: s.Flags, LastMessageAt: utcPtr(s.LastMessageAt),
		LastMessagePreview: s.LastMessagePreview, SLADueAt: utcPtr(s.SLADueAt), ResolvedAt: utcPtr(s.ResolvedAt),
		ChatURL: ChatURL(m.PublicBaseURL, m.Secret, s.ID),
	}
	if s.State != store.StateQueued {
		t := s.OpenedAt.UTC()
		out.OpenedAt = &t
		if m.TelegramURL != nil {
			out.TelegramURL = m.TelegramURL(s.ID)
		}
	}
	if s.AttemptedAt != nil {
		out.AttemptedAt = s.AttemptedAt.UTC()
	} else {
		out.AttemptedAt = s.OpenedAt.UTC()
	}
	if out.Flags == nil {
		out.Flags = []string{}
	}
	if f := store.ScorePriority(s.CODAmount, s.ReasonCode, s.AttemptNo); math.Abs(f.Score-s.Priority) < 0.02 {
		out.PriorityFactors = &f
	}
	return out
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

// Summary loads one conversation as a ConversationSummary.
func (m *OpsModule) Summary(ctx context.Context, id string) (ConversationSummary, error) {
	s, err := store.GetConversationSummary(ctx, m.Store.Pool, id)
	if err != nil {
		return ConversationSummary{}, err
	}
	return m.ToSummary(s), nil
}

func (m *OpsModule) summaryOrError(w http.ResponseWriter, r *http.Request, id string) {
	s, err := m.Summary(r.Context(), id)
	if err != nil {
		m.storeError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, s)
}

func (m *OpsModule) storeError(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrNotFound) {
		WriteError(w, http.StatusNotFound, "not_found", "unknown conversation")
		return
	}
	m.internal(w, err)
}

// ---- queue ------------------------------------------------------------------

type listResp struct {
	Items      []ConversationSummary `json:"items"`
	NextCursor *string               `json:"next_cursor"`
	Total      int                   `json:"total"`
}

func splitList(v string) []string {
	var out []string
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func encodeCursor(c *store.ConvCursor) *string {
	if c == nil {
		return nil
	}
	raw := strconv.FormatFloat(c.Key, 'g', -1, 64) + "|" + c.LastActivity.UTC().Format(time.RFC3339Nano) + "|" + c.ID
	s := base64.RawURLEncoding.EncodeToString([]byte(raw))
	return &s
}

func decodeCursor(s string) (*store.ConvCursor, error) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return nil, err
	}
	parts := strings.Split(string(b), "|")
	if len(parts) != 3 {
		return nil, errors.New("bad cursor")
	}
	p, err := strconv.ParseFloat(parts[0], 64)
	if err != nil {
		return nil, err
	}
	t, err := time.Parse(time.RFC3339Nano, parts[1])
	if err != nil {
		return nil, err
	}
	if len(parts[2]) != 36 {
		return nil, errors.New("bad cursor id")
	}
	return &store.ConvCursor{Key: p, LastActivity: t, ID: parts[2]}, nil
}

func (m *OpsModule) list(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := store.ConvFilter{
		Views: splitList(q.Get("view")), Sort: strings.TrimSpace(q.Get("sort")),
		States: splitList(q.Get("state")), Reasons: splitList(q.Get("reason")), Languages: splitList(q.Get("language")),
		Brands: splitList(q.Get("brand")), Flags: splitList(q.Get("flag")), Outcomes: splitList(q.Get("outcome")),
		AWBPrefix: strings.TrimSpace(q.Get("q")),
	}
	if !store.ValidSort(f.Sort) || slices.ContainsFunc(f.Views, func(v string) bool { return !store.ValidView(v) }) {
		WriteError(w, http.StatusBadRequest, "bad_request", "unknown view or sort")
		return
	}
	var err error
	if f.ResolvedFrom, err = parseWhen(q.Get("resolved_from"), false); err != nil {
		WriteError(w, http.StatusBadRequest, "bad_request", "resolved_from must be YYYY-MM-DD or RFC 3339")
		return
	}
	limit := 100
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 500 {
			WriteError(w, http.StatusBadRequest, "bad_request", "limit must be 1..500")
			return
		}
		limit = n
	}
	var cur *store.ConvCursor
	if v := q.Get("cursor"); v != "" {
		c, err := decodeCursor(v)
		if err != nil {
			WriteError(w, http.StatusBadRequest, "bad_request", "invalid cursor")
			return
		}
		cur = c
	}
	if f.Waiting, err = m.scope(r.Context()); err != nil {
		m.internal(w, err)
		return
	}
	rows, next, total, err := store.ListConversationSummaries(r.Context(), m.Store.Pool, f, cur, limit)
	if err != nil {
		m.internal(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, listResp{Items: m.summaries(rows, f.Waiting), NextCursor: encodeCursor(next), Total: total})
}

// ---- detail -----------------------------------------------------------------

func addressString(a tms.Address) string {
	parts := []string{}
	if s := strings.TrimSpace(a.Line1); s != "" {
		parts = append(parts, s)
	}
	if a.Landmark != nil && strings.TrimSpace(*a.Landmark) != "" {
		parts = append(parts, "near "+strings.TrimSpace(*a.Landmark))
	}
	cityPin := strings.TrimSpace(strings.TrimSpace(a.City) + " " + strings.TrimSpace(a.Pincode))
	if cityPin != "" {
		parts = append(parts, cityPin)
	}
	return strings.Join(parts, ", ")
}

func (m *OpsModule) detail(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	ctx := r.Context()
	s, err := store.GetConversationSummary(ctx, m.Store.Pool, id)
	if err != nil {
		m.storeError(w, err)
		return
	}
	v, err := m.Engine.View(ctx, id)
	if err != nil {
		if errors.Is(err, engine.ErrNotFound) {
			WriteError(w, http.StatusNotFound, "not_found", "unknown conversation")
			return
		}
		m.internal(w, err)
		return
	}
	names := make([]string, 0, len(s.Items))
	for _, it := range s.Items {
		if it.Qty > 1 {
			names = append(names, fmt.Sprintf("%s ×%d", it.Name, it.Qty))
		} else {
			names = append(names, it.Name)
		}
	}
	d := ConversationDetail{
		Conversation: ConversationDetailConv{ConversationSummary: m.ToSummary(s), CustomerName: s.CustomerName,
			PhoneMasked: MaskPhone(s.Phone), Address: addressString(s.Address), Items: strings.Join(names, ", ")},
		Messages: APIMessages(v.Messages, true),
		Timeline: []any{},
		Trace:    v.Trace,
	}
	for _, ev := range v.Timeline {
		if !hiddenTimelineType(ev.Type) {
			ev.At = ev.At.UTC()
			d.Timeline = append(d.Timeline, ev)
		}
	}
	if d.Trace == nil {
		d.Trace = []json.RawMessage{}
	}
	d.Writes, err = m.writes(ctx, s)
	if err != nil {
		m.internal(w, err)
		return
	}
	if a, ok := writtenAddress(d.Writes); ok {
		if now := addressString(a); now != d.Conversation.Address {
			d.Conversation.Address, d.Conversation.AddressOnOrder = now, d.Conversation.Address
		}
	}
	WriteJSON(w, http.StatusOK, d)
}

// writtenAddress is the last address the TMS accepted in this conversation.
func writtenAddress(writes []APIWrite) (tms.Address, bool) {
	for _, w := range slices.Backward(writes) {
		if w.Action != engine.ActionAddressUpdate || w.Status != store.WriteStatusSucceeded && w.Status != store.WriteStatusSucceededReconciled {
			continue
		}
		var a tms.Address
		if json.Unmarshal(w.Payload, &a) == nil && a.Line1 != "" {
			return a, true
		}
	}
	return tms.Address{}, false
}

func approvalWriteID(convID string) string { return "approval-" + convID }

func (m *OpsModule) writes(ctx context.Context, s store.ConvSummaryRow) ([]APIWrite, error) {
	rows, err := store.ListWritesByConversation(ctx, m.Store.Pool, s.ID)
	if err != nil {
		return nil, err
	}
	out := make([]APIWrite, 0, len(rows)+1)
	for _, w := range rows {
		out = append(out, APIWriteFrom(w))
	}
	var slots engine.Slots
	if len(s.Slots) > 0 {
		_ = json.Unmarshal(s.Slots, &slots)
	}
	if slots.AwaitingApproval && slots.Proposal != nil {
		p, _ := json.Marshal(slots.Proposal)
		out = append(out, APIWrite{ID: approvalWriteID(s.ID), Action: slots.Proposal.Action, Status: WriteStatusAwaitingApproval,
			CreatedAt: s.UpdatedAt.UTC(), UpdatedAt: s.UpdatedAt.UTC(), Payload: p})
	}
	return out, nil
}

// tmsTimeline serves the shipment's own history from the TMS. The copy is
// cached for 30s unless the conversation changed since (a write may have
// landed). When the TMS does not answer, the last copy is served as stale.
func (m *OpsModule) tmsTimeline(w http.ResponseWriter, r *http.Request) {
	s, err := store.GetConversationSummary(r.Context(), m.Store.Pool, chi.URLParam(r, "id"))
	if err != nil {
		m.storeError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, m.readTMSTimeline(r.Context(), s))
}

func (m *OpsModule) readTMSTimeline(ctx context.Context, s store.ConvSummaryRow) TMSTimeline {
	c, fresh := m.shipment(ctx, s, true)
	out := TMSTimeline{Entries: make([]TMSTimelineEntry, 0, len(c.shipment.Timeline)), Stale: !fresh}
	if !c.at.IsZero() {
		out.ReadAt = utcPtr(&c.at)
	}
	for _, e := range c.shipment.Timeline {
		out.Entries = append(out.Entries, TMSTimelineEntry{At: e.At.UTC(), Event: e.Event, Detail: e.Detail})
	}
	return out
}

// shipment is the conversation's shipment as the TMS has it: the cached copy
// while it is current, else a new read when wait is set. fresh is false when
// neither is there; c is then the last copy, or empty when there never was one.
func (m *OpsModule) shipment(ctx context.Context, s store.ConvSummaryRow, wait bool) (c tmsCached, fresh bool) {
	m.tmsMu.Lock()
	c, ok := m.tmsCache[s.ID]
	m.tmsMu.Unlock()
	if ok && m.Clock.Now().Sub(c.at) < m.TMSTimelineTTL && c.updated.Equal(s.UpdatedAt) {
		return c, true
	}
	if !wait || m.Shipments == nil {
		return c, false
	}
	tctx, cancel := context.WithTimeout(ctx, m.TMSTimelineTimeout)
	defer cancel()
	sh, err := m.Shipments(tctx, s.TenantID, s.AWB)
	if err != nil {
		if ctx.Err() == nil { // not just a closed tab
			m.Logger.Warn("tms shipment read failed", "conversation_id", s.ID, "err", err)
		}
		return c, false
	}
	c = tmsCached{at: m.Clock.Now(), updated: s.UpdatedAt, shipment: sh}
	m.tmsMu.Lock()
	if len(m.tmsCache) > 2000 {
		m.tmsCache = map[string]tmsCached{}
	}
	m.tmsCache[s.ID] = c
	m.tmsMu.Unlock()
	return c, true
}

func (m *OpsModule) invalidateTMS(id string) {
	m.tmsMu.Lock()
	delete(m.tmsCache, id)
	m.tmsMu.Unlock()
}

// ---- human controls -----------------------------------------------------------

func (m *OpsModule) engineError(w http.ResponseWriter, err error) {
	var ve *tms.ValidationError
	switch {
	case errors.Is(err, engine.ErrNotFound), errors.Is(err, store.ErrNotFound):
		WriteError(w, http.StatusNotFound, "not_found", "unknown conversation")
	case errors.Is(err, engine.ErrBadInput), errors.Is(err, engine.ErrBadAction), errors.Is(err, channels.ErrEmpty),
		errors.Is(err, writeback.ErrInvalidIntent):
		WriteError(w, http.StatusUnprocessableEntity, "invalid", err.Error())
	case errors.Is(err, engine.ErrNoApproval):
		WriteError(w, http.StatusConflict, "not_awaiting_approval", "nothing is awaiting approval")
	case errors.Is(err, channels.ErrOptedOut), errors.Is(err, writeback.ErrSuppressed):
		WriteError(w, http.StatusConflict, "opted_out", "the customer opted out")
	case errors.Is(err, channels.ErrPromise):
		WriteError(w, http.StatusUnprocessableEntity, "promise_guard", err.Error())
	case errors.Is(err, writeback.ErrTerminal), errors.Is(err, writeback.ErrAmendmentLimit),
		errors.Is(err, writeback.ErrActionNotAllowed), errors.Is(err, writeback.ErrInFlight),
		errors.Is(err, writeback.ErrNotConfirmed):
		WriteError(w, http.StatusConflict, "write_refused", err.Error())
	case errors.As(err, &ve):
		WriteError(w, http.StatusUnprocessableEntity, ve.Code, ve.Message)
	default:
		m.internal(w, err)
	}
}

func (m *OpsModule) takeover(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !decodeOptional(w, r, &struct{}{}) {
		return
	}
	if _, err := m.Engine.Takeover(r.Context(), id, user(r)); err != nil {
		m.engineError(w, err)
		return
	}
	m.audit(r, user(r), "takeover", id, nil)
	m.summaryOrError(w, r, id)
}

func (m *OpsModule) handback(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !decodeOptional(w, r, &struct{}{}) {
		return
	}
	if _, err := m.Engine.Handback(r.Context(), id, user(r)); err != nil {
		m.engineError(w, err)
		return
	}
	m.audit(r, user(r), "handback", id, nil)
	m.summaryOrError(w, r, id)
}

type replyReq struct {
	Text string `json:"text"`
}

func (m *OpsModule) reply(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req replyReq
	if !decodeLenient(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Text) == "" || len(req.Text) > 4000 {
		WriteError(w, http.StatusBadRequest, "bad_request", "text is required (max 4000 bytes)")
		return
	}
	msg, err := m.Engine.OpsReply(r.Context(), id, user(r), req.Text)
	if err != nil {
		m.engineError(w, err)
		return
	}
	m.audit(r, user(r), "reply", id, map[string]any{"message_id": msg.ID, "chars": len([]rune(req.Text))})
	WriteJSON(w, http.StatusOK, APIMessageFrom(msg))
}

type actionReq struct {
	Date     string `json:"date"`
	Slot     string `json:"slot"`
	Line1    string `json:"line1"`
	Landmark string `json:"landmark"`
	City     string `json:"city"`
	Pincode  string `json:"pincode"`
	Reason   string `json:"reason"`
	WriteID  string `json:"write_id"`
	// Override: re-attempt after an RTO we wrote (reattempt only; audited).
	Override bool `json:"override"`
}

type actionResp struct {
	Write        APIWrite            `json:"write"`
	Conversation ConversationSummary `json:"conversation"`
}

// auditPayload keeps the audit row PII-free (no address line).
func auditPayload(kind string, req actionReq) map[string]any {
	p := map[string]any{"action": kind}
	switch kind {
	case "reattempt":
		p["date"], p["slot"] = req.Date, req.Slot
	case "address":
		p["city"], p["pincode"], p["has_landmark"] = req.City, req.Pincode, req.Landmark != ""
	case "rto":
		p["reason"] = req.Reason
	}
	return p
}

func (m *OpsModule) action(w http.ResponseWriter, r *http.Request) {
	id, kind := chi.URLParam(r, "id"), chi.URLParam(r, "kind")
	var req actionReq
	if !decodeOptional(w, r, &req) {
		return
	}
	in := engine.OpsActionInput{Date: strings.TrimSpace(req.Date), Slot: strings.TrimSpace(req.Slot),
		Line1: strings.TrimSpace(req.Line1), Landmark: strings.TrimSpace(req.Landmark), City: strings.TrimSpace(req.City),
		Pincode: strings.TrimSpace(req.Pincode), Reason: strings.TrimSpace(req.Reason), Override: req.Override}
	switch kind {
	case "reattempt":
		in.Action = engine.ActionReattempt
	case "address":
		in.Action = engine.ActionAddressUpdate
	case "prepaid":
		in.Action = engine.ActionPrepaid
	case "rto":
		in.Action = engine.ActionRTO
	default:
		WriteError(w, http.StatusNotFound, "not_found", "unknown action "+kind)
		return
	}
	res, err := m.Engine.OpsAction(r.Context(), id, user(r), in)
	m.audit(r, user(r), "action."+kind, id, mergeMap(auditPayload(kind, req), map[string]any{
		"ok": err == nil, "status": string(res.Write.Status), "override": req.Override, "supersedes": res.Supersedes}))
	if err == nil && res.Supersedes != "" && !res.Write.Replayed {
		// A correction that replaced a landed write (or an RTO override).
		m.audit(r, user(r), "ops.override", id, mergeMap(auditPayload(kind, req), map[string]any{
			"supersedes": res.Supersedes, "override": req.Override, "status": string(res.Write.Status),
			"idempotency_key": res.Write.IdempotencyKey}))
	}
	if err != nil {
		m.engineError(w, err)
		return
	}
	m.invalidateTMS(id)
	m.writeActionResp(w, r, id, res, "")
}

func mergeMap(a, b map[string]any) map[string]any {
	for k, v := range b {
		a[k] = v
	}
	return a
}

func (m *OpsModule) writeActionResp(w http.ResponseWriter, r *http.Request, id string, res engine.OpsActionResult, asID string) {
	ctx := r.Context()
	var row store.TMSWrite
	var err error
	switch {
	case res.Write.WriteID != "":
		row, err = store.GetWrite(ctx, m.Store.Pool, res.Write.WriteID)
	case res.Write.IdempotencyKey != "":
		row, err = store.GetWriteByKey(ctx, m.Store.Pool, res.Write.IdempotencyKey)
	default:
		err = store.ErrNotFound
	}
	if err != nil {
		m.internal(w, fmt.Errorf("load write: %w", err))
		return
	}
	s, err := m.Summary(ctx, id)
	if err != nil {
		m.storeError(w, err)
		return
	}
	aw := APIWriteFrom(row)
	if asID != "" {
		aw.ID = asID
	}
	WriteJSON(w, http.StatusOK, actionResp{Write: aw, Conversation: s})
}

func (m *OpsModule) approve(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req actionReq
	if !decodeOptional(w, r, &req) {
		return
	}
	if req.WriteID != "" && req.WriteID != approvalWriteID(id) {
		WriteError(w, http.StatusConflict, "not_awaiting_approval", "that write is not awaiting approval")
		return
	}
	res, err := m.Engine.Approve(r.Context(), id, user(r))
	m.audit(r, user(r), "approve", id, map[string]any{"ok": err == nil, "status": string(res.Write.Status)})
	if err != nil {
		m.engineError(w, err)
		return
	}
	m.invalidateTMS(id)
	// The executed write is reported under the pending row's id, so the
	// console replaces the AWAITING_APPROVAL row in place.
	m.writeActionResp(w, r, id, res, approvalWriteID(id))
}

var callGreetings = map[string]string{
	"en":       "Hello! This is Dellivery calling about your %s order.",
	"hinglish": "Namaste! Dellivery se call kar rahe hain, aapke %s order ke baare mein.",
	"hi":       "नमस्ते! Dellivery से आपके %s ऑर्डर के बारे में कॉल कर रहे हैं।",
	"ta":       "வணக்கம்! உங்கள் %s ஆர்டர் பற்றி Dellivery இலிருந்து அழைக்கிறோம்.",
	"tanglish": "Vanakkam! Dellivery la irundhu unga %s order pathi call panrom.",
}

type callResp struct {
	CallID string `json:"call_id"`
}

func (m *OpsModule) call(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !decodeOptional(w, r, &struct{}{}) {
		return
	}
	ctx := r.Context()
	s, err := store.GetConversationSummary(ctx, m.Store.Pool, id)
	if err != nil {
		m.storeError(w, err)
		return
	}
	for _, f := range s.Flags {
		if f == store.FlagOptedOut {
			s.State = store.StateOptedOut
		}
	}
	if s.State == store.StateOptedOut || s.State == store.StateClosedAbuse {
		WriteError(w, http.StatusConflict, "suppressed", "the customer cannot be called")
		return
	}
	ms, err := store.ListMessages(ctx, m.Store.Pool, id)
	if err != nil {
		m.internal(w, err)
		return
	}
	g, ok := callGreetings[s.Language]
	if !ok {
		g = callGreetings["en"]
	}
	greeting := fmt.Sprintf(g, s.Brand)
	for i := len(ms) - 1; i >= 0; i-- {
		if ms[i].Direction == store.DirectionOut && ms[i].Status == store.MessageSent && ms[i].Sender != store.SenderSystem {
			if t := SpeakText(ms[i : i+1]); t != "" {
				greeting += " " + t
			}
			break
		}
	}
	callID := m.Calls.Start(id)
	actor := "ops:" + user(r)
	cid := s.ID
	at := m.Clock.Now()
	payload := map[string]any{"call_id": callID, "language": s.Language}
	evID, err := store.Append(ctx, m.Store.Pool, store.Event{ConversationID: &cid, AWB: s.AWB, At: at, Actor: actor,
		Type: "voice.call.started", Payload: payload, CorrelationID: callID})
	if err != nil {
		m.Logger.Warn("timeline append failed", "type", "voice.call.started", "err", err)
	} else if m.Realtime != nil && m.Realtime.Broker != nil {
		b, _ := json.Marshal(payload)
		m.Realtime.Broker.Publish(channels.Event{Type: channels.EventTimelineAppended, ConversationID: id, Brand: s.Brand, At: at,
			Data: channels.TimelineEvent{ConversationID: id, Event: channels.TimelineEntry{ID: evID, At: at, Actor: actor,
				Type: "voice.call.started", Payload: b, CorrelationID: callID}}})
	}
	if m.Realtime != nil {
		m.Realtime.PublishCall(id, CallEvent{CallID: callID, Language: s.Language, Greeting: greeting})
	}
	m.audit(r, user(r), "call", id, map[string]any{"call_id": callID})
	WriteJSON(w, http.StatusOK, callResp{CallID: callID})
}
