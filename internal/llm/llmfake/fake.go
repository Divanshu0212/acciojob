// Package llmfake is a scriptable llm.Provider for tests of other packages.
// Rules match a substring of the rendered (masked) prompt, first match
// wins; every call is captured. It applies no guard: wrap it with
// llm.NewGuard / llm.Wrap to test guard behaviour end to end.
package llmfake

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/Divanshu0212/acciojob/internal/llm"
)

// ErrNoRule is returned when no rule matches a call.
var ErrNoRule = errors.New("llmfake: no rule matches")

// Rule is one scripted response.
type Rule struct {
	Kind    llm.Kind // "" matches any kind
	Match   string   // substring of the rendered prompt; "" matches all
	Extract llm.Extraction
	Reply   string
	Summary llm.SummaryResponse
	Usage   llm.Usage
	Err     error
}

// Call is one captured call.
type Call struct {
	Kind           llm.Kind
	ConversationID string
	Prompt         string // rendered user message (what a provider would see)
}

// Provider is the fake.
type Provider struct {
	mu    sync.Mutex
	rules []Rule
	calls []Call
	name  string
	model string
}

// New returns an empty fake named "fake" / "fake-1".
func New() *Provider { return &Provider{name: "fake", model: "fake-1"} }

// Add appends a rule.
func (f *Provider) Add(r Rule) *Provider {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rules = append(f.rules, r)
	return f
}

// OnExtract scripts an extraction for prompts containing match.
func (f *Provider) OnExtract(match string, e llm.Extraction) *Provider {
	return f.Add(Rule{Kind: llm.KindExtract, Match: match, Extract: e})
}

// OnReply scripts a reply.
func (f *Provider) OnReply(match, text string) *Provider {
	return f.Add(Rule{Kind: llm.KindReply, Match: match, Reply: text})
}

// OnSummary scripts a summary.
func (f *Provider) OnSummary(match string, s llm.SummaryResponse) *Provider {
	return f.Add(Rule{Kind: llm.KindSummary, Match: match, Summary: s})
}

// OnError scripts an error for a kind ("" = any).
func (f *Provider) OnError(kind llm.Kind, match string, err error) *Provider {
	return f.Add(Rule{Kind: kind, Match: match, Err: err})
}

// Calls returns captured calls in order.
func (f *Provider) Calls() []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Call(nil), f.calls...)
}

// Reset clears captured calls (rules are kept).
func (f *Provider) Reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = nil
}

func (f *Provider) match(kind llm.Kind, convID, prompt string) (Rule, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, Call{Kind: kind, ConversationID: convID, Prompt: prompt})
	for _, r := range f.rules {
		if (r.Kind == "" || r.Kind == kind) && strings.Contains(prompt, r.Match) {
			return r, r.Err
		}
	}
	return Rule{}, ErrNoRule
}

// Extract implements llm.Provider. The scripted extraction is validated
// like real provider output.
func (f *Provider) Extract(_ context.Context, req llm.ExtractRequest) (llm.ExtractResponse, error) {
	out := llm.ExtractResponse{Provider: f.name, Model: f.model}
	r, err := f.match(llm.KindExtract, req.ConversationID, req.Prompt())
	if err != nil {
		return out, err
	}
	e := r.Extract
	if err := e.Validate(); err != nil {
		return out, err
	}
	out.Extraction, out.Usage = e, r.Usage
	return out, nil
}

// Reply implements llm.Provider.
func (f *Provider) Reply(_ context.Context, req llm.ReplyRequest) (llm.ReplyResponse, error) {
	out := llm.ReplyResponse{Provider: f.name, Model: f.model}
	r, err := f.match(llm.KindReply, req.ConversationID, req.Prompt())
	if err != nil {
		return out, err
	}
	out.Text, out.Usage = r.Reply, r.Usage
	return out, nil
}

// Summarize implements llm.Provider.
func (f *Provider) Summarize(_ context.Context, req llm.SummaryRequest) (llm.SummaryResponse, error) {
	r, err := f.match(llm.KindSummary, req.ConversationID, req.Prompt())
	if err != nil {
		return llm.SummaryResponse{Provider: f.name, Model: f.model}, err
	}
	s := r.Summary
	s.Provider, s.Model, s.Usage = f.name, f.model, r.Usage
	return s, nil
}

// Name implements llm.Provider.
func (f *Provider) Name() string { return f.name }

// Model implements llm.Provider.
func (f *Provider) Model() string { return f.model }

var _ llm.Provider = (*Provider)(nil)
