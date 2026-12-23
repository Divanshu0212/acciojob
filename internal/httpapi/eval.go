package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"github.com/go-chi/chi/v5"

	"github.com/Divanshu0212/acciojob/internal/agent/engine"
	"github.com/Divanshu0212/acciojob/internal/chaos"
	"github.com/Divanshu0212/acciojob/internal/store"
)

// EvalEngine is the slice of the conversation engine the eval hooks use.
type EvalEngine interface {
	Start(ctx context.Context, in engine.StartInput) (engine.StartResult, error)
	HandleTurn(ctx context.Context, convID string, in engine.InboundMessage) (engine.TurnResult, error)
	View(ctx context.Context, convID string) (engine.View, error)
	Tick(ctx context.Context, convID string) ([]store.Message, error)
}

// EvalModule mounts the graded test hooks (docs/PLANNING.md §5.8) under
// /api/eval. Disabled → nothing is mounted (the JSON 404 handler answers).
type EvalModule struct {
	Enabled bool
	Engine  EvalEngine
	Store   *store.Store // Idempotency-Key replay for start
	Logger  *slog.Logger

	once  sync.Once
	locks *keyLocks
}

// Mount implements Module.
func (m *EvalModule) Mount(r chi.Router) {
	if !m.Enabled || m.Engine == nil {
		return
	}
	m.once.Do(func() { m.locks = &keyLocks{m: map[string]*sync.Mutex{}, refs: map[string]int{}} })
	if m.Logger == nil {
		m.Logger = slog.New(slog.DiscardHandler)
	}
	r.Route("/api/eval", func(r chi.Router) {
		// Graded traffic: the chaos transport leaves it alone unless
		// CHAOS_INCLUDE_EVAL=true (the engine marks eval turns too).
		r.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				next.ServeHTTP(w, r.WithContext(chaos.WithEval(r.Context())))
			})
		})
		r.Post("/conversations", m.start)
		r.Post("/conversations/{id}/messages", m.message)
		r.Get("/conversations/{id}", m.get)
		r.Post("/conversations/{id}/tick", m.tick)
	})
}

// EvalMessage is the only message shape the hooks return.
type EvalMessage struct {
	Text string `json:"text"`
}

type evalStartReq struct {
	AWB       string `json:"awb"`
	TMSAPIKey string `json:"tms_api_key"`
}

type evalStartResp struct {
	ConversationID string        `json:"conversation_id"`
	Messages       []EvalMessage `json:"messages"`
}

type evalMessageReq struct {
	Text *string `json:"text"`
}

type evalMessagesResp struct {
	Messages []EvalMessage `json:"messages"`
}

// decodeLenient reads one JSON object, ignoring unknown fields (graders may
// send extras), with the usual size cap.
func decodeLenient(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, MaxBodyBytes))
	if err := dec.Decode(dst); err != nil {
		WriteError(w, http.StatusBadRequest, "bad_request", describeDecodeError(err))
		return false
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		WriteError(w, http.StatusBadRequest, "bad_request", "body must contain a single JSON object")
		return false
	}
	return true
}

func (m *EvalModule) start(w http.ResponseWriter, r *http.Request) {
	var req evalStartReq
	if !decodeLenient(w, r, &req) {
		return
	}
	req.AWB, req.TMSAPIKey = strings.TrimSpace(req.AWB), strings.TrimSpace(req.TMSAPIKey)
	switch {
	case req.AWB == "":
		WriteError(w, http.StatusBadRequest, "bad_request", "awb is required")
		return
	case req.TMSAPIKey == "":
		WriteError(w, http.StatusBadRequest, "bad_request", "tms_api_key is required")
		return
	}
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if key != "" && m.Store != nil {
		scope := "eval.start"
		unlock := m.locks.lock(scope + "|" + key)
		defer unlock()
		if raw, err := store.GetIdempotentResponse(r.Context(), m.Store.Pool, scope, key); err == nil {
			w.Header().Set("Idempotent-Replayed", "true")
			WriteJSON(w, http.StatusOK, raw)
			return
		}
	}
	res, err := m.Engine.Start(r.Context(), engine.StartInput{TenantAPIKey: req.TMSAPIKey, AWB: req.AWB, Channel: "eval"})
	if err != nil {
		m.writeEngineError(w, err)
		return
	}
	resp := evalStartResp{ConversationID: res.Conversation.ID, Messages: EvalMessages(res.Messages)}
	if key != "" && m.Store != nil {
		b, _ := json.Marshal(resp)
		if err := store.PutIdempotentResponse(context.WithoutCancel(r.Context()), m.Store.Pool, "eval.start", key, res.Conversation.ID, b); err != nil {
			m.Logger.Warn("store idempotent response", "err", err)
		}
	}
	WriteJSON(w, http.StatusOK, resp)
}

func (m *EvalModule) message(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req evalMessageReq
	if !decodeLenient(w, r, &req) {
		return
	}
	if req.Text == nil || strings.TrimSpace(*req.Text) == "" {
		WriteError(w, http.StatusBadRequest, "bad_request", "text is required")
		return
	}
	res, err := m.Engine.HandleTurn(r.Context(), id, engine.InboundMessage{
		Text: *req.Text, ClientMsgID: strings.TrimSpace(r.Header.Get("Idempotency-Key")), Channel: "eval",
	})
	if err != nil {
		m.writeEngineError(w, err)
		return
	}
	if res.Replayed {
		w.Header().Set("Idempotent-Replayed", "true")
	}
	WriteJSON(w, http.StatusOK, evalMessagesResp{Messages: EvalMessages(res.Messages)})
}

type evalGetResp struct {
	ConversationID string          `json:"conversation_id"`
	AWB            string          `json:"awb"`
	State          string          `json:"state"`
	Owner          string          `json:"owner"`
	Language       string          `json:"language"`
	Flags          []string        `json:"flags"`
	Outcome        *engine.Outcome `json:"outcome"`
	Messages       []store.Message `json:"messages"`
	Timeline       any             `json:"timeline"`
	ReminderAt     any             `json:"reminder_at"`
	HandoffAt      any             `json:"handoff_at"`
	// LLMCostINR: tokens of this conversation at paid list prices.
	LLMCostINR float64 `json:"llm_cost_inr"`
}

func (m *EvalModule) get(w http.ResponseWriter, r *http.Request) {
	v, err := m.Engine.View(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		m.writeEngineError(w, err)
		return
	}
	msgs := make([]store.Message, 0, len(v.Messages))
	for _, msg := range v.Messages {
		if msg.Status != store.MessageDraft {
			msgs = append(msgs, msg)
		}
	}
	c := v.Conversation
	var cost float64
	if m.Store != nil {
		if cost, err = store.LLMCostINR(r.Context(), m.Store.Pool, c.ID); err != nil {
			m.writeEngineError(w, err)
			return
		}
	}
	WriteJSON(w, http.StatusOK, evalGetResp{
		ConversationID: c.ID, AWB: c.AWB, State: c.State, Owner: c.Owner, Language: c.Language, Flags: c.Flags,
		Outcome: v.Outcome, Messages: msgs, Timeline: v.Timeline, ReminderAt: c.ReminderAt, HandoffAt: c.HandoffAt,
		LLMCostINR: cost,
	})
}

func (m *EvalModule) tick(w http.ResponseWriter, r *http.Request) {
	msgs, err := m.Engine.Tick(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		m.writeEngineError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"fired": len(msgs) > 0, "messages": EvalMessages(msgs)})
}

func (m *EvalModule) writeEngineError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, engine.ErrNotFound):
		WriteError(w, http.StatusNotFound, "not_found", "unknown conversation")
	case errors.Is(err, engine.ErrBadInput):
		WriteError(w, http.StatusBadRequest, "bad_request", err.Error())
	case errors.Is(err, engine.ErrTMSAuth):
		WriteError(w, http.StatusBadGateway, "tms_unauthorized", "the TMS rejected tms_api_key")
	case errors.Is(err, engine.ErrNDRNotFound):
		WriteError(w, http.StatusBadGateway, "tms_awb_not_found", "the TMS has no NDR for this awb")
	case errors.Is(err, engine.ErrTMSUnavailable):
		WriteError(w, http.StatusBadGateway, "tms_unavailable", "the TMS did not answer in time; retry")
	default:
		m.Logger.Error("eval hook failed", "err", err)
		WriteError(w, http.StatusInternalServerError, "internal", "internal error")
	}
}

// EvalMessages flattens messages to {text}: chips become one "Options:"
// line (unless the text already lists them) and a payment link card's URL
// is guaranteed to appear in the text.
func EvalMessages(ms []store.Message) []EvalMessage {
	out := make([]EvalMessage, 0, len(ms))
	for _, m := range ms {
		out = append(out, EvalMessage{Text: EvalText(m)})
	}
	return out
}

// EvalText is one message as plain text.
func EvalText(m store.Message) string {
	text := m.Text
	if len(m.Chips) > 0 && !strings.Contains(strings.ToLower(text), strings.ToLower(m.Chips[0].Label)) {
		labels := make([]string, 0, len(m.Chips))
		for _, c := range m.Chips {
			labels = append(labels, c.Label)
		}
		text += "\nOptions: " + strings.Join(labels, " · ")
	}
	if m.Card != nil && m.Card.URL != "" && !strings.Contains(text, m.Card.URL) {
		text += "\n" + m.Card.URL
	}
	return text
}

// keyLocks serialises requests that share an Idempotency-Key.
type keyLocks struct {
	mu   sync.Mutex
	m    map[string]*sync.Mutex
	refs map[string]int
}

func (k *keyLocks) lock(key string) func() {
	k.mu.Lock()
	l, ok := k.m[key]
	if !ok {
		l = &sync.Mutex{}
		k.m[key] = l
	}
	k.refs[key]++
	k.mu.Unlock()
	l.Lock()
	return func() {
		l.Unlock()
		k.mu.Lock()
		k.refs[key]--
		if k.refs[key] == 0 {
			delete(k.m, key)
			delete(k.refs, key)
		}
		k.mu.Unlock()
	}
}
