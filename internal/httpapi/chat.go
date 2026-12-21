package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/time/rate"

	"github.com/Divanshu0212/acciojob/internal/agent/engine"
	"github.com/Divanshu0212/acciojob/internal/store"
)

// Customer web chat (docs/api-contract.md "Customer web chat"). Every
// request carries ?t=<token>, where token = HMAC-SHA256(APP_SECRET-derived
// key, conversation id): a link cannot be guessed from another one.

// ChatToken returns the chat link token for a conversation.
func ChatToken(secret, convID string) string {
	k := hmac.New(sha256.New, []byte(secret))
	k.Write([]byte("ndr-chat-token-v1"))
	mac := hmac.New(sha256.New, k.Sum(nil))
	mac.Write([]byte(convID))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)[:18])
}

// ValidChatToken checks a token in constant time.
func ValidChatToken(secret, convID, token string) bool {
	return token != "" && hmac.Equal([]byte(token), []byte(ChatToken(secret, convID)))
}

// ChatURL is the customer link: PUBLIC_BASE_URL + /c/{id}?t=… (relative
// when base is empty).
func ChatURL(base, secret, convID string) string {
	return strings.TrimRight(base, "/") + "/c/" + url.PathEscape(convID) + "?t=" + ChatToken(secret, convID)
}

// CallRegistry remembers browser voice calls started from the console.
type CallRegistry struct {
	TTL time.Duration // default 30m

	mu sync.Mutex
	m  map[string]callEntry
}

type callEntry struct {
	convID string
	exp    time.Time
}

// Start registers a new call for convID and returns its id.
func (c *CallRegistry) Start(convID string) string {
	ttl := c.TTL
	if ttl == 0 {
		ttl = 30 * time.Minute
	}
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	id := "call-" + hex.EncodeToString(b)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]callEntry{}
	}
	now := time.Now()
	for k, e := range c.m {
		if now.After(e.exp) {
			delete(c.m, k)
		}
	}
	c.m[id] = callEntry{convID: convID, exp: now.Add(ttl)}
	return id
}

// Valid reports whether callID is a live call on convID.
func (c *CallRegistry) Valid(callID, convID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[callID]
	return ok && e.convID == convID && time.Now().Before(e.exp)
}

// End forgets a call.
func (c *CallRegistry) End(callID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.m, callID)
}

// ChatEngine is the slice of the engine the chat uses.
type ChatEngine interface {
	HandleTurn(ctx context.Context, convID string, in engine.InboundMessage) (engine.TurnResult, error)
}

// ChatModule mounts /api/chat.
type ChatModule struct {
	Engine   ChatEngine
	Store    *store.Store
	Secret   string
	Realtime *Realtime
	Calls    *CallRegistry
	Logger   *slog.Logger

	once sync.Once
	lim  *keyLimiter
}

// Mount implements Module.
func (m *ChatModule) Mount(r chi.Router) {
	m.once.Do(func() {
		if m.Logger == nil {
			m.Logger = slog.New(slog.DiscardHandler)
		}
		if m.Calls == nil {
			m.Calls = &CallRegistry{}
		}
		m.lim = &keyLimiter{every: 3 * time.Second, burst: 20}
	})
	r.Route("/api/chat/conversations/{id}", func(r chi.Router) {
		r.Use(m.requireToken)
		r.Get("/", m.get)
		r.Post("/messages", m.post)
		r.Get("/stream", m.stream)
		r.Post("/call/{call_id}/turn", m.callTurn)
	})
}

func (m *ChatModule) requireToken(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !ValidChatToken(m.Secret, chi.URLParam(r, "id"), r.URL.Query().Get("t")) {
			WriteError(w, http.StatusForbidden, "bad_token", "invalid chat link")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// ChatConversation is the customer view of a conversation.
type ChatConversation struct {
	ID        string `json:"id"`
	Brand     string `json:"brand"`
	Item      string `json:"item"`
	CODAmount int64  `json:"cod_amount"`
	Language  string `json:"language"`
	State     string `json:"state"`
}

type chatGetResp struct {
	Conversation ChatConversation `json:"conversation"`
	Messages     []APIMessage     `json:"messages"`
}

func (m *ChatModule) get(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	s, err := store.GetConversationSummary(r.Context(), m.Store.Pool, id)
	if errors.Is(err, store.ErrNotFound) {
		WriteError(w, http.StatusNotFound, "not_found", "unknown conversation")
		return
	}
	if err != nil {
		m.internal(w, err)
		return
	}
	ms, err := store.ListMessages(r.Context(), m.Store.Pool, id)
	if err != nil {
		m.internal(w, err)
		return
	}
	names := make([]string, 0, len(s.Items))
	for _, it := range s.Items {
		names = append(names, it.Name)
	}
	WriteJSON(w, http.StatusOK, chatGetResp{
		Conversation: ChatConversation{ID: s.ID, Brand: s.Brand, Item: strings.Join(names, ", "), CODAmount: s.CODAmount,
			Language: s.Language, State: s.State},
		Messages: APIMessages(ms, false),
	})
}

type chatPostReq struct {
	Text        string `json:"text"`
	ClientMsgID string `json:"client_msg_id"`
}

type messagesResp struct {
	Messages []APIMessage `json:"messages"`
}

func (m *ChatModule) post(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req chatPostReq
	if !decodeLenient(w, r, &req) {
		return
	}
	req.Text = strings.TrimSpace(req.Text)
	switch {
	case req.Text == "":
		WriteError(w, http.StatusBadRequest, "bad_request", "text is required")
		return
	case len(req.Text) > 4000:
		WriteError(w, http.StatusBadRequest, "bad_request", "text is too long")
		return
	case len(req.ClientMsgID) > 100:
		WriteError(w, http.StatusBadRequest, "bad_request", "client_msg_id is too long")
		return
	}
	if !m.lim.allow(id) {
		WriteError(w, http.StatusTooManyRequests, "rate_limited", "too many messages; slow down")
		return
	}
	res, err := m.Engine.HandleTurn(r.Context(), id, engine.InboundMessage{
		Text: req.Text, ClientMsgID: strings.TrimSpace(req.ClientMsgID), Channel: "webchat",
	})
	if err != nil {
		m.engineError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, messagesResp{Messages: APIMessages(res.Messages, false)})
}

func (m *ChatModule) stream(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if _, err := store.GetConversation(r.Context(), m.Store.Pool, id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			WriteError(w, http.StatusNotFound, "not_found", "unknown conversation")
			return
		}
		m.internal(w, err)
		return
	}
	m.Realtime.ServeChat(w, r, id)
}

type callTurnReq struct {
	Transcript string `json:"transcript"`
	Language   string `json:"language"`
}

type callTurnResp struct {
	Messages []APIMessage `json:"messages"`
	Speak    string       `json:"speak"`
	End      bool         `json:"end"`
}

// callEnds: states after which the voice call hangs up.
func callEnds(state string) bool {
	switch state {
	case store.StateResolved, store.StateClosed, store.StateClosedAbuse, store.StateOptedOut,
		store.StateHandedToOps, store.StateHuman:
		return true
	}
	return false
}

// SpeakText joins agent replies for TTS: text only (no chips, no links).
func SpeakText(ms []store.Message) string {
	parts := make([]string, 0, len(ms))
	for _, msg := range ms {
		t := strings.TrimSpace(msg.Text)
		if msg.Card != nil && msg.Card.URL != "" {
			t = strings.TrimSpace(strings.ReplaceAll(t, msg.Card.URL, ""))
		}
		if t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, " ")
}

func (m *ChatModule) callTurn(w http.ResponseWriter, r *http.Request) {
	id, callID := chi.URLParam(r, "id"), chi.URLParam(r, "call_id")
	if !m.Calls.Valid(callID, id) {
		WriteError(w, http.StatusNotFound, "no_call", "unknown or expired call")
		return
	}
	var req callTurnReq
	if !decodeLenient(w, r, &req) {
		return
	}
	req.Transcript = strings.TrimSpace(req.Transcript)
	if req.Transcript == "" {
		// Silence: repeat the last thing we said.
		ms, err := store.ListMessages(r.Context(), m.Store.Pool, id)
		if err != nil {
			m.internal(w, err)
			return
		}
		last := ""
		for i := len(ms) - 1; i >= 0; i-- {
			if ms[i].Direction == store.DirectionOut && ms[i].Status == store.MessageSent {
				last = SpeakText(ms[i : i+1])
				break
			}
		}
		WriteJSON(w, http.StatusOK, callTurnResp{Messages: []APIMessage{}, Speak: last})
		return
	}
	if len(req.Transcript) > 4000 || !m.lim.allow(id) {
		WriteError(w, http.StatusTooManyRequests, "rate_limited", "too many turns; slow down")
		return
	}
	res, err := m.Engine.HandleTurn(r.Context(), id, engine.InboundMessage{Text: req.Transcript, Channel: "voice"})
	if err != nil {
		m.engineError(w, err)
		return
	}
	end := callEnds(res.Conversation.State)
	if end {
		m.Calls.End(callID)
	}
	WriteJSON(w, http.StatusOK, callTurnResp{Messages: APIMessages(res.Messages, false), Speak: SpeakText(res.Messages), End: end})
}

func (m *ChatModule) engineError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, engine.ErrNotFound):
		WriteError(w, http.StatusNotFound, "not_found", "unknown conversation")
	case errors.Is(err, engine.ErrBadInput):
		WriteError(w, http.StatusBadRequest, "bad_request", "invalid message")
	default:
		m.internal(w, err)
	}
}

func (m *ChatModule) internal(w http.ResponseWriter, err error) {
	m.Logger.Error("chat request failed", "err", err)
	WriteError(w, http.StatusInternalServerError, "internal", "internal error")
}

// keyLimiter is a per-key token bucket (bounded map).
type keyLimiter struct {
	every time.Duration
	burst int

	mu sync.Mutex
	m  map[string]*rate.Limiter
}

func (k *keyLimiter) allow(key string) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.m == nil || len(k.m) > 10000 {
		k.m = map[string]*rate.Limiter{}
	}
	l, ok := k.m[key]
	if !ok {
		l = rate.NewLimiter(rate.Every(k.every), k.burst)
		k.m[key] = l
	}
	return l.Allow()
}
