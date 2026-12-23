package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/Divanshu0212/acciojob/internal/brands"
	"github.com/Divanshu0212/acciojob/internal/chaos"
	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/llm"
	"github.com/Divanshu0212/acciojob/internal/safety"
	"github.com/Divanshu0212/acciojob/internal/store"
)

// ---- metrics / resilience / insights -----------------------------------------

// parseWhen accepts RFC 3339 or YYYY-MM-DD (IST midnight; with end=true the
// following midnight, so "to" is inclusive of that day).
func parseWhen(v string, end bool) (*time.Time, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil, nil
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return &t, nil
	}
	t, err := time.ParseInLocation("2006-01-02", v, clock.IST)
	if err != nil {
		return nil, err
	}
	if end {
		t = t.AddDate(0, 0, 1)
	}
	return &t, nil
}

func (m *OpsModule) metrics(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	from, err1 := parseWhen(q.Get("from"), false)
	to, err2 := parseWhen(q.Get("to"), true)
	if err1 != nil || err2 != nil {
		WriteError(w, http.StatusBadRequest, "bad_request", "from/to must be YYYY-MM-DD or RFC 3339")
		return
	}
	res, err := m.Metrics.Metrics(r.Context(), store.MetricsFilter{From: from, To: to, Brand: strings.TrimSpace(q.Get("brand"))})
	if err != nil {
		m.internal(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, res)
}

func (m *OpsModule) resilience(w http.ResponseWriter, r *http.Request) {
	res, err := m.ResiliencePayload(r.Context())
	if err != nil {
		m.internal(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, res)
}

// ResiliencePayload builds GET /api/ops/resilience; the server also feeds
// it to the resilience.tick SSE event.
func (m *OpsModule) ResiliencePayload(ctx context.Context) (ResiliencePayload, error) {
	res, err := m.Resilience.Get(ctx)
	if err != nil {
		return ResiliencePayload{}, err
	}
	return ResiliencePayload{Resilience: res, LLM: m.llmResilience()}, nil
}

func (m *OpsModule) llmResilience() LLMResilience {
	out := LLMResilience{Mode: m.LLM.Mode, Chain: []string{}, Keys: []llm.KeyStat{}}
	for _, p := range strings.Split(m.LLM.Provider, ",") {
		if p = strings.ToLower(strings.TrimSpace(p)); p != "" && !slices.Contains(out.Chain, p) {
			out.Chain = append(out.Chain, p)
		}
	}
	if m.LLMKeys != nil {
		if ks := m.LLMKeys(); ks != nil {
			out.Keys = ks
		}
	}
	return out
}

func (m *OpsModule) insights(w http.ResponseWriter, r *http.Request) {
	res, err := m.Insights.Get(r.Context())
	if err != nil {
		m.internal(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, res)
}

// ---- brands -------------------------------------------------------------------

func normBrand(c brands.Config) brands.Config {
	if c.Languages == nil {
		c.Languages = []string{}
	}
	if c.AllowedActions == nil {
		c.AllowedActions = []string{}
	}
	if c.ForbiddenPhrases == nil {
		c.ForbiddenPhrases = []string{}
	}
	return c
}

// listBrands returns the pilot brands (the "default" fallback profile is
// reachable at /api/ops/brands/default but not listed).
func (m *OpsModule) listBrands(w http.ResponseWriter, r *http.Request) {
	all, err := m.Brands.List(r.Context())
	if err != nil {
		m.internal(w, err)
		return
	}
	out := make([]brands.Config, 0, len(all))
	for _, c := range all {
		if c.Brand != brands.DefaultName {
			out = append(out, normBrand(c))
		}
	}
	WriteJSON(w, http.StatusOK, out)
}

func (m *OpsModule) getBrand(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "brand")
	if _, err := store.GetBrand(r.Context(), m.Store.Pool, name); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			WriteError(w, http.StatusNotFound, "not_found", "unknown brand")
			return
		}
		m.internal(w, err)
		return
	}
	c, err := m.Brands.Get(r.Context(), name)
	if err != nil {
		m.internal(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, normBrand(c))
}

func (m *OpsModule) putBrand(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "brand")
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBodyBytes))
	if err != nil {
		WriteError(w, http.StatusBadRequest, "bad_request", "request body too large")
		return
	}
	// Path wins over the body's brand name.
	var raw map[string]any
	if err := json.Unmarshal(b, &raw); err != nil {
		WriteError(w, http.StatusBadRequest, "bad_request", describeDecodeError(err))
		return
	}
	raw["brand"] = name
	b, _ = json.Marshal(raw)
	c, err := brands.DecodeJSON(b)
	if err != nil {
		WriteError(w, http.StatusUnprocessableEntity, "invalid_brand_config", err.Error())
		return
	}
	saved, err := m.Brands.Put(r.Context(), c, "ops:"+user(r))
	if err != nil {
		m.internal(w, err)
		return
	}
	m.audit(r, user(r), "brand.update", name, map[string]any{"autonomy": c.Autonomy, "agent_enabled": c.AgentEnabled,
		"languages": c.Languages, "allowed_actions": c.AllowedActions, "reminder_delay_s": c.ReminderDelayS,
		"handoff_delay_s": c.HandoffDelayS})
	WriteJSON(w, http.StatusOK, normBrand(saved))
}

// ---- settings -----------------------------------------------------------------

// SettingsResp is GET /api/ops/settings.
type SettingsResp struct {
	AgentEnabled   bool                `json:"agent_enabled"`
	KilledBrands   []string            `json:"killed_brands"`
	Chaos          store.ChaosSettings `json:"chaos"`
	EvalHooks      bool                `json:"eval_hooks"`
	LLM            LLMInfo             `json:"llm"`
	ReminderDelayS int                 `json:"reminder_delay_s"`
	HandoffDelayS  int                 `json:"handoff_delay_s"`
	// Unit costs behind the money figures (RTO_COST_INR, MSG_COST_INR).
	RTOCostINR float64 `json:"rto_cost_inr"`
	MsgCostINR float64 `json:"msg_cost_inr"`
}

func (m *OpsModule) settingsResp(r *http.Request, s store.Settings) (SettingsResp, error) {
	killed := append([]string{}, s.KilledBrands...)
	all, err := m.Brands.List(r.Context())
	if err != nil {
		return SettingsResp{}, err
	}
	for _, c := range all {
		if !c.AgentEnabled && c.Brand != brands.DefaultName && !slices.ContainsFunc(killed, func(k string) bool { return strings.EqualFold(k, c.Brand) }) {
			killed = append(killed, c.Brand)
		}
	}
	sort.Strings(killed)
	out := SettingsResp{AgentEnabled: s.AgentEnabled, KilledBrands: killed, Chaos: s.Chaos, EvalHooks: m.EvalHooks, LLM: m.LLM,
		ReminderDelayS: int(m.ReminderDelay / time.Second), HandoffDelayS: int(m.HandoffDelay / time.Second)}
	if m.Chaos != nil {
		out.Chaos = m.Chaos.T.Get().Settings()
	}
	if m.Metrics != nil {
		out.RTOCostINR, out.MsgCostINR = m.Metrics.RTOCostINR, m.Metrics.MsgCostINR
	}
	if s.ReminderDelayS > 0 {
		out.ReminderDelayS = s.ReminderDelayS
	}
	if s.HandoffDelayS > 0 {
		out.HandoffDelayS = s.HandoffDelayS
	}
	return out, nil
}

func (m *OpsModule) getSettings(w http.ResponseWriter, r *http.Request) {
	s, err := store.GetSettings(r.Context(), m.Store.Pool)
	if err != nil {
		m.internal(w, err)
		return
	}
	resp, err := m.settingsResp(r, s)
	if err != nil {
		m.internal(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, resp)
}

type killReq struct {
	Brand   string `json:"brand"`
	Enabled *bool  `json:"enabled"`
}

// killSwitch: enabled = whether the AGENT is enabled (false = kill). With a
// brand it toggles that brand (settings.killed_brands and the brand's
// agent_enabled together); without, the global switch.
func (m *OpsModule) killSwitch(w http.ResponseWriter, r *http.Request) {
	var req killReq
	if !decodeLenient(w, r, &req) {
		return
	}
	if req.Enabled == nil {
		WriteError(w, http.StatusBadRequest, "bad_request", "enabled is required")
		return
	}
	ctx := r.Context()
	enabled := *req.Enabled
	brand := strings.TrimSpace(req.Brand)
	by := "ops:" + user(r)
	if brand != "" {
		if _, err := store.GetBrand(ctx, m.Store.Pool, brand); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				WriteError(w, http.StatusNotFound, "not_found", "unknown brand")
				return
			}
			m.internal(w, err)
			return
		}
		c, err := m.Brands.Get(ctx, brand)
		if err != nil {
			m.internal(w, err)
			return
		}
		c.AgentEnabled = enabled
		if _, err := m.Brands.Put(ctx, c, by); err != nil {
			m.internal(w, err)
			return
		}
	}
	s, err := store.UpdateSettings(ctx, m.Store, by, m.Clock.Now(), func(s *store.Settings) error {
		if brand == "" {
			s.AgentEnabled = enabled
			return nil
		}
		s.KilledBrands = slices.DeleteFunc(s.KilledBrands, func(k string) bool { return strings.EqualFold(k, brand) })
		if !enabled {
			s.KilledBrands = append(s.KilledBrands, brand)
		}
		return nil
	})
	if err != nil {
		m.internal(w, err)
		return
	}
	m.audit(r, user(r), "kill_switch", brand, map[string]any{"brand": brand, "agent_enabled": enabled})
	m.Logger.Warn("kill switch changed", "by", user(r), "brand", brand, "agent_enabled", enabled)
	resp, err := m.settingsResp(r, s)
	if err != nil {
		m.internal(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, resp)
}

func (m *OpsModule) setChaos(w http.ResponseWriter, r *http.Request) {
	var req store.ChaosSettings
	if !decodeLenient(w, r, &req) {
		return
	}
	if err := chaos.Validate(req); err != nil {
		WriteError(w, http.StatusUnprocessableEntity, "invalid_chaos", err.Error())
		return
	}
	by := "ops:" + user(r)
	var s store.Settings
	var err error
	if m.Chaos != nil {
		s, err = m.Chaos.Apply(r.Context(), req, by, m.Clock.Now())
	} else {
		s, err = store.UpdateSettings(r.Context(), m.Store, by, m.Clock.Now(), func(s *store.Settings) error {
			s.Chaos = req
			return nil
		})
	}
	if err != nil {
		m.internal(w, err)
		return
	}
	if m.Resilience != nil {
		m.Resilience.Invalidate()
	}
	m.audit(r, user(r), "chaos", "", req)
	resp, err := m.settingsResp(r, s)
	if err != nil {
		m.internal(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, resp)
}

func (m *OpsModule) tick(w http.ResponseWriter, r *http.Request) {
	if !decodeOptional(w, r, &struct{}{}) {
		return
	}
	n, err := m.Engine.DueSweep(r.Context(), m.Clock.Now())
	m.audit(r, user(r), "tick", "", map[string]any{"fired": n})
	if err != nil && n == 0 {
		m.internal(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]int{"fired": n})
}

// A manual reconcile pass is bounded: at most reconcileBatch writes, and no
// new one is started after reconcileBudget. The periodic job does the rest.
const (
	reconcileBatch  = 20
	reconcileBudget = 20 * time.Second
)

// ReconcileResp is POST /api/ops/reconcile: what this pass settled, and how
// many writes are still open.
type ReconcileResp struct {
	Settled   int   `json:"settled"`
	Succeeded int   `json:"succeeded"`
	Failed    int   `json:"failed"` // rejected or given up: handed to the desk
	Open      int64 `json:"open"`
}

// reconcile runs one reconcile pass now. It takes the same path as the
// periodic job: read back first, resend with the same idempotency key only if
// the write is provably absent, then tell the customer.
func (m *OpsModule) reconcile(w http.ResponseWriter, r *http.Request) {
	if !decodeOptional(w, r, &struct{}{}) {
		return
	}
	if m.Ledger == nil {
		WriteError(w, http.StatusServiceUnavailable, "unavailable", "reconcile is not available on this server")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), reconcileBudget)
	defer cancel()
	done, err := m.Ledger.ReconcileNow(ctx, reconcileBatch)
	if err != nil {
		// Per-write failures: those writes stay open and are counted below.
		m.Logger.Warn("manual reconcile", "settled", len(done), "err", safety.LogMasker()(err.Error()))
	}
	// Settled writes are final in the ledger: finish their conversations even
	// if the browser has gone.
	if herr := m.Engine.HandleReconciled(context.WithoutCancel(r.Context()), done); herr != nil {
		m.Logger.Warn("manual reconcile: conversations", "err", safety.LogMasker()(herr.Error()))
	}
	out := ReconcileResp{Settled: len(done)}
	for _, d := range done {
		if d.Status.Succeeded() {
			out.Succeeded++
		} else {
			out.Failed++
		}
	}
	if out.Open, err = store.CountOpenWrites(r.Context(), m.Store.Pool); err != nil {
		m.internal(w, err)
		return
	}
	m.audit(r, user(r), "reconcile", "", map[string]any{"settled": out.Settled, "succeeded": out.Succeeded, "failed": out.Failed, "open": out.Open})
	WriteJSON(w, http.StatusOK, out)
}

// ---- privacy lens -------------------------------------------------------------

type privacyCall struct {
	At           time.Time       `json:"at"`
	MaskedPrompt string          `json:"masked_prompt"`
	ResponseJSON json.RawMessage `json:"response_json"`
	// Extensions.
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
	Purpose  string `json:"purpose,omitempty"`
}

type privacyResp struct {
	LLMCalls  []privacyCall `json:"llm_calls"`
	PIICanary string        `json:"pii_canary"`
}

func strField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

func jsonField(m map[string]any, keys ...string) json.RawMessage {
	for _, k := range keys {
		switch v := m[k].(type) {
		case map[string]any, []any:
			b, _ := json.Marshal(v)
			return b
		case string:
			if json.Valid([]byte(v)) && strings.HasPrefix(strings.TrimSpace(v), "{") {
				return json.RawMessage(v)
			}
		}
	}
	return nil
}

// privacy shows what the LLM saw for a conversation (lead only). Prompts
// are the masked text recorded with each call; when a call row has no
// stored prompt, the masked customer message that triggered it is shown.
// raw_prompt is not served: the page shows the raw transcript instead
// (resolved detail #5). The PII canary fails if any masked prompt still
// contains the customer's seeded name / phone / address line or any
// regex-layer PII.
func (m *OpsModule) privacy(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	ctx := r.Context()
	s, err := store.GetConversationSummary(ctx, m.Store.Pool, id)
	if err != nil {
		m.storeError(w, err)
		return
	}
	rows, err := store.ListLLMCallRows(ctx, m.Store.Pool, id)
	if err != nil {
		m.internal(w, err)
		return
	}
	v, err := m.Engine.View(ctx, id)
	if err != nil {
		m.engineError(w, err)
		return
	}
	masked := map[string]string{}
	for _, msg := range v.Messages {
		masked[msg.ID] = msg.MaskedText
	}
	traceLLM := map[string]json.RawMessage{}
	for _, raw := range v.Trace {
		var t struct {
			MessageID string `json:"message_id"`
			LLM       *struct {
				JSON json.RawMessage `json:"json"`
			} `json:"llm"`
		}
		if json.Unmarshal(raw, &t) == nil && t.LLM != nil && len(t.LLM.JSON) > 0 && string(t.LLM.JSON) != "null" {
			traceLLM[t.MessageID] = t.LLM.JSON
		}
	}
	seed := safety.Seed{Name: s.CustomerName, Phone: s.Phone, AddressLine1: s.Address.Line1, City: s.City}
	out := privacyResp{LLMCalls: []privacyCall{}, PIICanary: "pass"}
	for _, row := range rows {
		c := privacyCall{At: row.At.UTC(), Provider: strField(row.Row, "provider"), Model: strField(row.Row, "model"),
			Purpose: strField(row.Row, "purpose")}
		msgID := strField(row.Row, "message_id")
		c.MaskedPrompt = strField(row.Row, "masked_prompt", "prompt_masked", "masked_input")
		if c.MaskedPrompt == "" {
			if t, ok := masked[msgID]; ok && t != "" {
				c.MaskedPrompt = "customer: " + t
			} else if h := strField(row.Row, "masked_prompt_hash"); h != "" {
				c.MaskedPrompt = "(prompt not stored; sha256 " + h + ")"
			}
		}
		c.ResponseJSON = jsonField(row.Row, "response_json", "response", "output_json")
		if c.ResponseJSON == nil {
			c.ResponseJSON = traceLLM[msgID]
		}
		if c.ResponseJSON == nil {
			c.ResponseJSON = json.RawMessage("{}")
		}
		if safety.ContainsPII(c.MaskedPrompt, seed) {
			out.PIICanary = "fail"
		}
		out.LLMCalls = append(out.LLMCalls, c)
	}
	m.audit(r, user(r), "privacy.view", id, map[string]any{"llm_calls": len(out.LLMCalls), "pii_canary": out.PIICanary})
	WriteJSON(w, http.StatusOK, out)
}
