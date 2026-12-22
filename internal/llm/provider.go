// Package llm is the LLM fallback layer of the NDR agent (docs/PLANNING.md
// §0, §4, §5.3 step 5, §5.5, §7.7). The conversation engine is rules-first;
// a Provider is called only to
//
//  1. Extract structured slots when the rules parser is not confident,
//  2. Reply with a short free-text answer on off-topic / unusual turns (the
//     text is checked by the promise guard here AND by the caller), and
//  3. Summarize a conversation into a 3-line handoff card plus a suggested
//     reply for ops.
//
// Every request must already be masked by the caller (safety.Vault.Mask).
// The Guard refuses to send a prompt that still contains a phone number,
// email, UPI id or Aadhaar/PAN-like id. Placeholders such as <ADDR_NUM_1>
// come back verbatim in model output; the caller unmasks them
// (Vault.Unmask / Vault.UnmaskInto).
//
// Any error from this package means "use the rules result / a template".
// The LLM is never on the critical path for correctness.
package llm

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
	"github.com/Divanshu0212/acciojob/internal/safety"
)

// Provider is one LLM backend (or a decorator around one).
type Provider interface {
	Extract(ctx context.Context, req ExtractRequest) (ExtractResponse, error)
	Reply(ctx context.Context, req ReplyRequest) (ReplyResponse, error)
	Summarize(ctx context.Context, req SummaryRequest) (SummaryResponse, error)
	Name() string
	Model() string
}

// Kind names the three call types (recorded in CallRecord.Kind).
type Kind string

// Call kinds.
const (
	KindExtract Kind = "extract"
	KindReply   Kind = "reply"
	KindSummary Kind = "summary"
)

// Turn roles.
const (
	RoleCustomer = "customer"
	RoleAgent    = "agent"
)

// Turn is one masked message of conversation history.
type Turn struct {
	Role string `json:"role"` // RoleCustomer | RoleAgent
	Text string `json:"text"` // masked
}

// ExtractRequest asks for a structured reading of the latest customer
// message. All text fields must be masked.
type ExtractRequest struct {
	ConversationID string // recorded only; never sent to the provider
	ReasonCode     string // NDR reason code (nlu.Reason*)
	Expected       nlu.Expected
	LanguageHint   nlu.LangCode
	// Today is the IST date the model resolves relative days against,
	// formatted by the caller from its clock, e.g. "Tuesday 2026-12-22".
	Today string
	// RulesNote optionally says what the rules parser found and why it was
	// not confident (masked, short).
	RulesNote string
	History   []Turn // oldest first; only the last few are sent
	Text      string // the masked customer message to read
}

// ExtractResponse is a validated Extraction plus call metadata.
type ExtractResponse struct {
	Extraction
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Usage    Usage  `json:"usage"`
}

// ReplyRequest asks for a short free reply (off-topic / unusual turns only;
// transactional messages are always templates).
type ReplyRequest struct {
	ConversationID string // recorded only
	ReasonCode     string
	Language       nlu.LangCode // the customer's language; the reply uses its script
	// Steer is the delivery question to steer back to, e.g. the pending
	// template question rendered in the customer's language (masked).
	Steer     string
	BrandName string
	History   []Turn
	Text      string // the masked customer message
}

// ReplyResponse is the model's reply text (may contain placeholders).
type ReplyResponse struct {
	Text     string `json:"text"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Usage    Usage  `json:"usage"`
}

// SummaryRequest asks for a handoff card for ops.
type SummaryRequest struct {
	ConversationID string // recorded only
	ReasonCode     string
	Language       nlu.LangCode // language for the suggested reply
	State          string       // e.g. "COLLECTING, waiting for pincode"
	Blocker        string       // why a human is needed, e.g. "low confidence twice"
	History        []Turn
}

// SummaryResponse is a 3-line handoff card plus a suggested reply.
type SummaryResponse struct {
	Reason         string `json:"reason"`          // line 1
	CustomerSaid   string `json:"customer_said"`   // line 2
	Blocked        string `json:"blocked"`         // line 3
	SuggestedReply string `json:"suggested_reply"` // customer's language
	// SuggestedReplyBlocked is set when the promise guard rejected the
	// suggestion; SuggestedReply is then empty.
	SuggestedReplyBlocked bool   `json:"suggested_reply_blocked,omitempty"`
	Provider              string `json:"provider"`
	Model                 string `json:"model"`
	Usage                 Usage  `json:"usage"`
}

// Lines returns the three summary lines.
func (s SummaryResponse) Lines() [3]string {
	return [3]string{s.Reason, s.CustomerSaid, s.Blocked}
}

// Usage is the token accounting and cost of one call (§7.7 cost meter).
type Usage struct {
	InputTokens      int64         `json:"input_tokens"`       // uncached input
	CachedTokens     int64         `json:"cached_tokens"`      // cache reads
	CacheWriteTokens int64         `json:"cache_write_tokens"` // cache creation (Anthropic)
	OutputTokens     int64         `json:"output_tokens"`      // includes thinking tokens
	CostINR          float64       `json:"cost_inr"`
	Latency          time.Duration `json:"latency"`
}

// Add sums two usages (e.g. a retried call).
func (u Usage) Add(o Usage) Usage {
	return Usage{
		InputTokens:      u.InputTokens + o.InputTokens,
		CachedTokens:     u.CachedTokens + o.CachedTokens,
		CacheWriteTokens: u.CacheWriteTokens + o.CacheWriteTokens,
		OutputTokens:     u.OutputTokens + o.OutputTokens,
		CostINR:          u.CostINR + o.CostINR,
		Latency:          u.Latency + o.Latency,
	}
}

// Sentinel errors. Every one of them means "fall back to rules/templates".
var (
	// ErrDisabled: LLM_MODE=off or no provider configured.
	ErrDisabled = errors.New("llm: disabled")
	// ErrPIIInPrompt: the outgoing prompt still contains a phone, email, UPI
	// or national-id pattern. Nothing was sent. This is a caller bug.
	ErrPIIInPrompt = errors.New("llm: refusing to send prompt containing unmasked PII")
	// ErrRefusal: the model declined (stop_reason "refusal" or a provider
	// safety block).
	ErrRefusal = errors.New("llm: model refused")
	// ErrTruncated: output hit max tokens / context window; not parsed.
	ErrTruncated = errors.New("llm: output truncated")
	// ErrBadOutput: output was not valid JSON for the schema, or empty.
	ErrBadOutput = errors.New("llm: invalid model output")
	// ErrUnsafeReply: the reply failed the promise guard / link / length
	// checks. The ReplyResponse is still returned (for the trace) but must
	// not be sent; use a template.
	ErrUnsafeReply = errors.New("llm: unsafe reply")
	// ErrRateLimited: the local free-tier token bucket could not supply a
	// token, or no pooled API key was usable (all cooling down, over their
	// per-minute/daily budget or disabled) before the deadline. Nothing was
	// sent.
	ErrRateLimited = errors.New("llm: local rate limit")
)

// ProviderError is an HTTP/transport failure from a provider. Its message is
// PII-masked and never includes the request body.
type ProviderError struct {
	Provider   string
	StatusCode int // 0 for transport errors
	Retryable  bool
	RetryAfter time.Duration
	// DailyQuota: a 429 that names a per-day quota (Gemini quotaId
	// "...PerDay...", Groq "requests per day (RPD)").
	DailyQuota bool
	// InvalidKey: the provider rejected the API key (401/403, Gemini 400
	// API_KEY_INVALID, Groq invalid_api_key).
	InvalidKey bool
	Err        error
}

func (e *ProviderError) Error() string {
	msg := ""
	if e.Err != nil {
		msg = safety.LogMasker()(e.Err.Error())
	}
	if e.StatusCode != 0 {
		return fmt.Sprintf("llm: %s: HTTP %d: %s", e.Provider, e.StatusCode, msg)
	}
	return fmt.Sprintf("llm: %s: %s", e.Provider, msg)
}

func (e *ProviderError) Unwrap() error { return e.Err }

// IsRetryable reports whether err is worth one more attempt (429, 408, 5xx,
// transport errors).
func IsRetryable(err error) bool {
	var pe *ProviderError
	return errors.As(err, &pe) && pe.Retryable
}

func retryableStatus(code int) bool {
	return code == 408 || code == 409 || code == 429 || code >= 500
}

// Noop is the provider used when LLM_MODE=off or no provider is configured.
// Every call returns ErrDisabled.
type Noop struct{}

// Extract implements Provider.
func (Noop) Extract(context.Context, ExtractRequest) (ExtractResponse, error) {
	return ExtractResponse{}, ErrDisabled
}

// Reply implements Provider.
func (Noop) Reply(context.Context, ReplyRequest) (ReplyResponse, error) {
	return ReplyResponse{}, ErrDisabled
}

// Summarize implements Provider.
func (Noop) Summarize(context.Context, SummaryRequest) (SummaryResponse, error) {
	return SummaryResponse{}, ErrDisabled
}

// Name implements Provider.
func (Noop) Name() string { return "none" }

// Model implements Provider.
func (Noop) Model() string { return "" }

var _ Provider = Noop{}
