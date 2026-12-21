package engine

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
	"github.com/Divanshu0212/acciojob/internal/llm"
)

// LLMFallbackOptions tune NewLLMFallback.
type LLMFallbackOptions struct {
	// Mode is LLM_MODE; "off" makes NewLLMFallback return NoopFallback (the
	// engine also checks Config.LLMMode on every turn).
	Mode string
}

// LLMFallback adapts an llm.Provider (normally llm.New(cfg, llm.Options{Sink:
// store.NewLLMCallSink(pool, log)}), i.e. Recorder(Guard(provider))) to the
// engine's Fallback interface.
//
//   - Extract: llm.ExtractResponse → address placeholders restored with the
//     conversation's vault (Vault.UnmaskInto) → llm.ToNLU. The engine then
//     runs its normal validator and policy on the result, exactly as for
//     rules output; the raw (masked) extraction goes to the Decision Trace.
//   - Reply: the guarded free text. llm.ErrUnsafeReply (promise guard,
//     link, length, PII) or any other error returns "" plus the error, and
//     the engine sends the template instead.
//   - Summarize: the 3-line handoff card plus suggested reply.
//
// Calls are persisted by the provider's llm.CallSink (store.LLMCallSink),
// with the inbound message id taken from the context (store.WithLLMCallMeta),
// so the engine does not write its own llm_calls row for them.
type LLMFallback struct {
	p llm.Provider
}

var _ Fallback = (*LLMFallback)(nil)

// NewLLMFallback wraps p. It returns NoopFallback when p is nil, is llm.Noop
// (LLM_MODE=off or no provider/key configured) or opts.Mode is "off", so
// the engine never even builds a prompt.
func NewLLMFallback(p llm.Provider, opts LLMFallbackOptions) Fallback {
	if p == nil || opts.Mode == LLMModeOff {
		return NoopFallback{}
	}
	switch p.(type) {
	case llm.Noop, *llm.Noop:
		return NoopFallback{}
	}
	return &LLMFallback{p: p}
}

// RecordsCalls reports that the provider's CallSink persists every call.
func (f *LLMFallback) RecordsCalls() bool { return true }

// Provider returns the wrapped provider (e.g. *llm.Recorder for the
// Privacy page's in-memory records).
func (f *LLMFallback) Provider() llm.Provider { return f.p }

func llmTurns(h []Turn) []llm.Turn {
	out := make([]llm.Turn, 0, len(h))
	for _, t := range h {
		role := llm.RoleCustomer
		if t.Role == llm.RoleAgent {
			role = llm.RoleAgent
		}
		out = append(out, llm.Turn{Role: role, Text: t.Text})
	}
	return out
}

func usageOf(provider, model string, u llm.Usage) Usage {
	return Usage{
		Provider: provider, Model: model,
		InputTokens: u.InputTokens + u.CacheWriteTokens, CachedTokens: u.CachedTokens, OutputTokens: u.OutputTokens,
		CostINR: u.CostINR, Latency: u.Latency,
	}
}

// Extract implements Fallback.
func (f *LLMFallback) Extract(ctx context.Context, in FallbackInput) (nlu.Result, Usage, error) {
	resp, err := f.p.Extract(ctx, llm.ExtractRequest{
		ConversationID: in.ConversationID, ReasonCode: in.ReasonCode, Expected: in.Expected,
		LanguageHint: in.LanguageHint, Today: in.Today, RulesNote: in.RulesNote,
		History: llmTurns(in.History), Text: in.Text,
	})
	u := usageOf(orStr(resp.Provider, f.p.Name()), orStr(resp.Model, f.p.Model()), resp.Usage)
	if err != nil {
		return nlu.Result{}, u, err
	}
	// The trace shows what the model said: masked, placeholders intact.
	if b, mErr := json.Marshal(resp.Extraction); mErr == nil {
		u.Raw = b
	}
	if in.Vault != nil {
		if uErr := in.Vault.UnmaskInto(&resp.Extraction.Address); uErr != nil {
			return nlu.Result{}, u, uErr
		}
	}
	res := llm.ToNLU(resp)
	return res, u, nil
}

// Reply implements Fallback.
func (f *LLMFallback) Reply(ctx context.Context, in ReplyInput) (string, Usage, error) {
	resp, err := f.p.Reply(ctx, llm.ReplyRequest{
		ConversationID: in.ConversationID, ReasonCode: in.ReasonCode, Language: in.Language,
		Steer: in.Steer, BrandName: in.BrandName, History: llmTurns(in.History), Text: in.Text,
	})
	u := usageOf(orStr(resp.Provider, f.p.Name()), orStr(resp.Model, f.p.Model()), resp.Usage)
	if err != nil {
		// ErrUnsafeReply returns the text for the trace; it must never be sent.
		return "", u, err
	}
	if resp.Text == "" {
		return "", u, errors.New("engine: empty llm reply")
	}
	return resp.Text, u, nil
}

// Summarize implements Fallback.
func (f *LLMFallback) Summarize(ctx context.Context, in SummaryInput) (Summary, Usage, error) {
	resp, err := f.p.Summarize(ctx, llm.SummaryRequest{
		ConversationID: in.ConversationID, ReasonCode: in.ReasonCode, Language: in.Language,
		State: in.State, Blocker: in.Blocker, History: llmTurns(in.History),
	})
	u := usageOf(orStr(resp.Provider, f.p.Name()), orStr(resp.Model, f.p.Model()), resp.Usage)
	if err != nil {
		return Summary{}, u, err
	}
	return Summary{Reason: resp.Reason, CustomerSaid: resp.CustomerSaid, Blocked: resp.Blocked,
		SuggestedReply: resp.SuggestedReply}, u, nil
}
