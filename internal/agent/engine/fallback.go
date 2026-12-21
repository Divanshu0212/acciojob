package engine

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
	"github.com/Divanshu0212/acciojob/internal/safety"
)

// LLM modes (config.LLMMode*).
const (
	LLMModeOff      = "off"
	LLMModeFallback = "fallback"
	LLMModeAlways   = "always"
)

// Turn is one masked line of history for the LLM.
type Turn struct {
	Role string // "customer" | "agent"
	Text string // masked
}

// FallbackInput asks for a structured reading of a customer message. Every
// text field is already masked with the conversation's safety.Vault.
type FallbackInput struct {
	ConversationID string
	ReasonCode     string
	Expected       nlu.Expected
	LanguageHint   nlu.LangCode
	Today          string // e.g. "Tuesday 2026-12-22" (IST)
	RulesNote      string
	History        []Turn
	Text           string
	// Vault restores placeholders (<ADDR_NUM_1>) in extracted address
	// fields; never sent anywhere. The engine also unmasks after Extract.
	Vault *safety.Vault `json:"-"`
}

// ReplyInput asks for a short steer-back reply (off-topic turns only).
// Language is the customer's language as detected, including "tanglish":
// templates fall back to English for Tanglish, but the LLM reply prompt
// says "tanglish means Tamil in Roman letters", so free replies are written
// in Romanized Tamil.
type ReplyInput struct {
	ConversationID string
	ReasonCode     string
	Language       nlu.LangCode
	Steer          string // the pending question, rendered (masked)
	BrandName      string
	History        []Turn
	Text           string
}

// SummaryInput asks for a handoff card.
type SummaryInput struct {
	ConversationID string
	ReasonCode     string
	Language       nlu.LangCode
	State          string
	Blocker        string
	History        []Turn
}

// Summary is a 3-line handoff card plus a suggested reply.
type Summary struct {
	Reason         string `json:"reason"`
	CustomerSaid   string `json:"customer_said"`
	Blocked        string `json:"blocked"`
	SuggestedReply string `json:"suggested_reply"`
}

// Usage is the cost-meter record of one LLM call.
type Usage struct {
	Provider     string
	Model        string
	InputTokens  int64
	CachedTokens int64
	OutputTokens int64
	CostINR      float64
	Latency      time.Duration
	// Raw is the model's structured output as JSON (masked, placeholders
	// intact) for the Decision Trace; optional.
	Raw json.RawMessage
}

// selfRecording is implemented by fallbacks whose calls are already
// persisted to llm_calls (LLMFallback, via store.LLMCallSink); for any other
// Fallback the engine writes the cost-meter row itself.
type selfRecording interface {
	RecordsCalls() bool
}

// Fallback is the LLM layer as the engine sees it (the orchestrator adapts
// internal/llm to it). Any error means "use rules / a template". Address
// strings in Extract's result may contain vault placeholders; the engine
// unmasks them.
type Fallback interface {
	Extract(ctx context.Context, in FallbackInput) (nlu.Result, Usage, error)
	Reply(ctx context.Context, in ReplyInput) (string, Usage, error)
	Summarize(ctx context.Context, in SummaryInput) (Summary, Usage, error)
}

// ErrLLMDisabled is what NoopFallback returns.
var ErrLLMDisabled = errors.New("engine: llm disabled")

// NoopFallback never calls anything.
type NoopFallback struct{}

// Extract implements Fallback.
func (NoopFallback) Extract(context.Context, FallbackInput) (nlu.Result, Usage, error) {
	return nlu.Result{}, Usage{}, ErrLLMDisabled
}

// Reply implements Fallback.
func (NoopFallback) Reply(context.Context, ReplyInput) (string, Usage, error) {
	return "", Usage{}, ErrLLMDisabled
}

// Summarize implements Fallback.
func (NoopFallback) Summarize(context.Context, SummaryInput) (Summary, Usage, error) {
	return Summary{}, Usage{}, ErrLLMDisabled
}
