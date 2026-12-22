package llm

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/Divanshu0212/acciojob/internal/safety"
)

// CallRecord is one LLM call as the provider saw it (llm_calls row; the
// Privacy page's "what the LLM saw"; the PII canary's evidence).
type CallRecord struct {
	Seq            int64     `json:"seq"`
	At             time.Time `json:"at"`
	Kind           Kind      `json:"kind"`
	Provider       string    `json:"provider"`
	Model          string    `json:"model"`
	ConversationID string    `json:"conversation_id"`
	InputTokens    int64     `json:"input_tokens"`
	CachedTokens   int64     `json:"cached_tokens"`
	OutputTokens   int64     `json:"output_tokens"`
	CostINR        float64   `json:"cost_inr"`
	LatencyMS      int64     `json:"latency_ms"`
	// MaskedPrompt is the dynamic user message exactly as sent (the static
	// system prompt is identified by Kind). For a call refused for PII it
	// is re-masked with safety.LogMasker and Sent is false.
	MaskedPrompt string `json:"masked_prompt"`
	ResponseJSON string `json:"response_json"`
	Error        string `json:"error,omitempty"` // PII-masked
	// Sent is false when the call never left the process (PII refusal,
	// local rate limit, disabled).
	Sent bool `json:"sent"`
}

// CallSink persists records (the DB implementation lives elsewhere). It
// must not block for long; it is called synchronously after each call.
type CallSink interface {
	Record(ctx context.Context, rec CallRecord)
}

// Recorder is a Provider decorator that records every call into an
// in-memory ring buffer and an optional sink. Place it outermost
// (Recorder(Guard(provider))) so refused and failed calls are recorded too.
type Recorder struct {
	next Provider
	sink CallSink
	now  func() time.Time

	mu   sync.Mutex
	ring []CallRecord
	head int // next write position
	full bool
	seq  int64
}

// DefaultRecorderSize is the ring size when size <= 0.
const DefaultRecorderSize = 256

// NewRecorder wraps next. sink may be nil.
func NewRecorder(next Provider, size int, sink CallSink) *Recorder {
	if size <= 0 {
		size = DefaultRecorderSize
	}
	return &Recorder{next: next, sink: sink, now: time.Now, ring: make([]CallRecord, size)}
}

// WithClock replaces the timestamp source (tests / clock.Clock adapters).
func (r *Recorder) WithClock(now func() time.Time) *Recorder {
	r.now = now
	return r
}

// Name implements Provider.
func (r *Recorder) Name() string { return r.next.Name() }

// Model implements Provider.
func (r *Recorder) Model() string { return r.next.Model() }

// KeyStats implements StatsProvider (nil when the provider has no key pool).
func (r *Recorder) KeyStats() []KeyStat { return KeyStatsOf(r.next) }

// Extract implements Provider.
func (r *Recorder) Extract(ctx context.Context, req ExtractRequest) (ExtractResponse, error) {
	resp, err := r.next.Extract(ctx, req)
	var body any
	if err == nil {
		body = resp.Extraction
	}
	r.record(ctx, KindExtract, req.ConversationID, req.Prompt(), resp.Provider, resp.Model, resp.Usage, body, err)
	return resp, err
}

// Reply implements Provider.
func (r *Recorder) Reply(ctx context.Context, req ReplyRequest) (ReplyResponse, error) {
	resp, err := r.next.Reply(ctx, req)
	var body any
	if resp.Text != "" { // unsafe replies are recorded too, for the trace
		body = map[string]string{"text": resp.Text}
	}
	r.record(ctx, KindReply, req.ConversationID, req.Prompt(), resp.Provider, resp.Model, resp.Usage, body, err)
	return resp, err
}

// Summarize implements Provider.
func (r *Recorder) Summarize(ctx context.Context, req SummaryRequest) (SummaryResponse, error) {
	resp, err := r.next.Summarize(ctx, req)
	var body any
	if err == nil {
		body = map[string]any{
			"reason": resp.Reason, "customer_said": resp.CustomerSaid, "blocked": resp.Blocked,
			"suggested_reply": resp.SuggestedReply, "suggested_reply_blocked": resp.SuggestedReplyBlocked,
		}
	}
	r.record(ctx, KindSummary, req.ConversationID, req.Prompt(), resp.Provider, resp.Model, resp.Usage, body, err)
	return resp, err
}

func (r *Recorder) record(ctx context.Context, kind Kind, convID, prompt, provider, model string, u Usage, body any, err error) {
	if provider == "" {
		provider = r.next.Name()
	}
	if model == "" {
		model = r.next.Model()
	}
	rec := CallRecord{
		At:             r.now(),
		Kind:           kind,
		Provider:       provider,
		Model:          model,
		ConversationID: convID,
		InputTokens:    u.InputTokens + u.CacheWriteTokens,
		CachedTokens:   u.CachedTokens,
		OutputTokens:   u.OutputTokens,
		CostINR:        u.CostINR,
		LatencyMS:      u.Latency.Milliseconds(),
		MaskedPrompt:   prompt,
		Sent:           true,
	}
	if body != nil {
		if b, mErr := json.Marshal(body); mErr == nil {
			rec.ResponseJSON = string(b)
		}
	}
	if err != nil {
		rec.Error = safety.LogMasker()(err.Error())
		if errors.Is(err, ErrPIIInPrompt) || errors.Is(err, ErrRateLimited) || errors.Is(err, ErrDisabled) {
			rec.Sent = false
		}
		if errors.Is(err, ErrPIIInPrompt) {
			rec.MaskedPrompt = safety.LogMasker()(prompt)
		}
	}

	r.mu.Lock()
	r.seq++
	rec.Seq = r.seq
	r.ring[r.head] = rec
	r.head = (r.head + 1) % len(r.ring)
	if r.head == 0 {
		r.full = true
	}
	r.mu.Unlock()

	if r.sink != nil {
		r.sink.Record(context.WithoutCancel(ctx), rec)
	}
}

// Records returns the buffered records, oldest first.
func (r *Recorder) Records() []CallRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.full {
		return append([]CallRecord(nil), r.ring[:r.head]...)
	}
	out := make([]CallRecord, 0, len(r.ring))
	out = append(out, r.ring[r.head:]...)
	return append(out, r.ring[:r.head]...)
}

// ForConversation returns the buffered records of one conversation.
func (r *Recorder) ForConversation(id string) []CallRecord {
	var out []CallRecord
	for _, rec := range r.Records() {
		if rec.ConversationID == id {
			out = append(out, rec)
		}
	}
	return out
}

var _ Provider = (*Recorder)(nil)
