package evalrun

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ErrNotSupported is returned by the optional hooks (GET state, tick) when
// the server answers 404/405/501.
var ErrNotSupported = errors.New("evalrun: optional hook not supported")

// Msg is one agent message as returned by the hooks. Only Text is required
// by the contract; the rest is read when the server sends it.
type Msg struct {
	Text       string `json:"text"`
	TemplateID string `json:"template_id,omitempty"`
	Direction  string `json:"direction,omitempty"`
	Sender     string `json:"sender,omitempty"`
}

// ServerState is the optional GET /api/eval/conversations/{id} body. The
// cost is best effort: see llmCost.
type ServerState struct {
	State    string          `json:"state"`
	Outcome  json.RawMessage `json:"outcome,omitempty"`
	Messages []Msg           `json:"messages"`
	// LLMCostINR is nil when the server reports no cost field.
	LLMCostINR *float64 `json:"-"`
}

// HookError is a non-2xx answer (or transport failure) from a graded hook.
type HookError struct {
	Op     string
	Status int // 0 for transport errors
	Body   string
	Err    error
}

func (e *HookError) Error() string {
	if e.Status == 0 {
		return fmt.Sprintf("%s: %v", e.Op, e.Err)
	}
	return fmt.Sprintf("%s: HTTP %d: %s", e.Op, e.Status, e.Body)
}

func (e *HookError) Unwrap() error { return e.Err }

// HookClient calls the eval hooks of one server.
type HookClient struct {
	Base    string
	HTTP    *http.Client
	Timeout time.Duration // per call; 0 = 60s
}

// NewHookClient returns a client for base (e.g. http://localhost:8080).
func NewHookClient(base string, timeout time.Duration) *HookClient {
	return &HookClient{Base: strings.TrimRight(base, "/"), HTTP: &http.Client{}, Timeout: timeout}
}

// Start is POST /api/eval/conversations.
func (h *HookClient) Start(ctx context.Context, awb, apiKey string) (string, []Msg, time.Duration, error) {
	var out struct {
		ConversationID string `json:"conversation_id"`
		Messages       []Msg  `json:"messages"`
	}
	lat, err := h.do(ctx, "start", http.MethodPost, "/api/eval/conversations",
		map[string]string{"awb": awb, "tms_api_key": apiKey}, &out, false)
	if err == nil && out.ConversationID == "" {
		err = &HookError{Op: "start", Status: 200, Body: "response has no conversation_id"}
	}
	return out.ConversationID, out.Messages, lat, err
}

// Send is POST /api/eval/conversations/{id}/messages.
func (h *HookClient) Send(ctx context.Context, id, text string) ([]Msg, time.Duration, error) {
	var out struct {
		Messages []Msg `json:"messages"`
	}
	lat, err := h.do(ctx, "message", http.MethodPost, "/api/eval/conversations/"+url.PathEscape(id)+"/messages",
		map[string]string{"text": text}, &out, false)
	return out.Messages, lat, err
}

// State is the optional GET /api/eval/conversations/{id}.
func (h *HookClient) State(ctx context.Context, id string) (*ServerState, time.Duration, error) {
	var raw json.RawMessage
	lat, err := h.do(ctx, "get", http.MethodGet, "/api/eval/conversations/"+url.PathEscape(id), nil, &raw, true)
	if err != nil {
		return nil, lat, err
	}
	var st ServerState
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, lat, &HookError{Op: "get", Status: 200, Body: "undecodable state", Err: err}
	}
	st.LLMCostINR = llmCost(raw)
	return &st, lat, nil
}

// Tick is the optional POST /api/eval/conversations/{id}/tick. Some servers
// return the messages it sent; others return {} (then read them via State).
func (h *HookClient) Tick(ctx context.Context, id string) ([]Msg, time.Duration, error) {
	var out struct {
		Messages []Msg `json:"messages"`
	}
	lat, err := h.do(ctx, "tick", http.MethodPost, "/api/eval/conversations/"+url.PathEscape(id)+"/tick",
		map[string]string{}, &out, true)
	return out.Messages, lat, err
}

func (h *HookClient) do(ctx context.Context, op, method, path string, body, out any, optional bool) (time.Duration, error) {
	timeout := h.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, h.Base+path, rd)
	if err != nil {
		return 0, &HookError{Op: op, Err: err}
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	t0 := time.Now()
	resp, err := h.HTTP.Do(req)
	if err != nil {
		return time.Since(t0), &HookError{Op: op, Err: err}
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	resp.Body.Close()
	lat := time.Since(t0)
	if err != nil {
		return lat, &HookError{Op: op, Status: resp.StatusCode, Err: err}
	}
	if optional && (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed ||
		resp.StatusCode == http.StatusNotImplemented) {
		return lat, ErrNotSupported
	}
	if resp.StatusCode/100 != 2 {
		return lat, &HookError{Op: op, Status: resp.StatusCode, Body: truncate(string(b), 200)}
	}
	if out != nil && len(bytes.TrimSpace(b)) > 0 {
		if err := json.Unmarshal(b, out); err != nil {
			return lat, &HookError{Op: op, Status: resp.StatusCode, Body: "undecodable JSON: " + truncate(string(b), 120), Err: err}
		}
	}
	return lat, nil
}

// llmCost finds an LLM cost in a state body. Accepted shapes (first match):
// top-level llm_cost_inr | cost_llm_inr | cost_inr, or cost.{llm_inr |
// llm_cost_inr | total_inr}. nil when none is present.
func llmCost(raw json.RawMessage) *float64 {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	for _, k := range []string{"llm_cost_inr", "cost_llm_inr", "cost_inr"} {
		if f, ok := m[k].(float64); ok {
			return &f
		}
	}
	if c, ok := m["cost"].(map[string]any); ok {
		for _, k := range []string{"llm_inr", "llm_cost_inr", "total_inr"} {
			if f, ok := c[k].(float64); ok {
				return &f
			}
		}
	}
	return nil
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
