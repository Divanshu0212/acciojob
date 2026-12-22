package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
)

// Groq defaults. Free-tier models and limits change: verify on signup
// (https://console.groq.com) and set LLM_MODEL. gpt-oss models support
// strict json_schema; others fall back to json_object automatically.
const (
	GroqDefaultModel   = "openai/gpt-oss-20b"
	GroqDefaultBaseURL = "https://api.groq.com/openai/v1"
)

// GroqConfig configures the Groq provider (OpenAI-compatible REST).
type GroqConfig struct {
	// APIKey / Keys: the keys to rotate over (merged). Ignored when Pool is set.
	APIKey     string
	Keys       []string
	Pool       *KeyPool // shared pool (factory); default: unlimited pool of APIKey+Keys
	Model      string   // default GroqDefaultModel
	BaseURL    string   // default GroqDefaultBaseURL (…/chat/completions is appended)
	HTTPClient *http.Client
	Pricing    *Pricing // default FreeTierPricing() (cost 0)
	MaxTokens  int64    // max_completion_tokens, default 1024
}

// Groq calls /chat/completions with response_format json_schema (strict),
// falling back to json_object when the model rejects json_schema.
type Groq struct {
	hc      *http.Client
	base    string
	pool    *KeyPool
	model   string
	pricing Pricing
	maxTok  int64
	// noSchema is set once the model rejected json_schema; later calls go
	// straight to json_object mode.
	noSchema atomic.Bool
}

// NewGroq builds the provider.
func NewGroq(cfg GroqConfig) *Groq {
	g := &Groq{
		hc:      defaultHTTPClient(cfg.HTTPClient),
		base:    strings.TrimRight(cfg.BaseURL, "/"),
		pool:    cfg.Pool,
		model:   cfg.Model,
		pricing: FreeTierPricing(),
		maxTok:  cfg.MaxTokens,
	}
	if g.pool == nil {
		g.pool = NewKeyPool(KeyPoolConfig{Provider: "groq", Keys: append([]string{cfg.APIKey}, cfg.Keys...)})
	}
	if g.base == "" {
		g.base = GroqDefaultBaseURL
	}
	if g.model == "" {
		g.model = GroqDefaultModel
	}
	if cfg.Pricing != nil {
		g.pricing = *cfg.Pricing
	}
	if g.maxTok <= 0 {
		g.maxTok = 1024
	}
	return g
}

// Name implements Provider.
func (g *Groq) Name() string { return "groq" }

// Model implements Provider.
func (g *Groq) Model() string { return g.model }

// KeyStats implements StatsProvider.
func (g *Groq) KeyStats() []KeyStat { return g.pool.Stats() }

// SchemaFallback reports whether the model rejected json_schema and calls
// now use json_object mode (cmd/llmcheck reports it).
func (g *Groq) SchemaFallback() bool { return g.noSchema.Load() }

// selfRetrying: the pool already retries on another key (see Guard).
func (g *Groq) selfRetrying() bool { return true }

type groqMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type groqJSONSchema struct {
	Name   string         `json:"name"`
	Strict bool           `json:"strict"`
	Schema map[string]any `json:"schema"`
}

type groqResponseFormat struct {
	Type       string          `json:"type"`
	JSONSchema *groqJSONSchema `json:"json_schema,omitempty"`
}

type groqRequest struct {
	Model               string              `json:"model"`
	Messages            []groqMessage       `json:"messages"`
	MaxCompletionTokens int64               `json:"max_completion_tokens"`
	ResponseFormat      *groqResponseFormat `json:"response_format,omitempty"`
	ReasoningEffort     string              `json:"reasoning_effort,omitempty"`
}

type groqResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
			Refusal string `json:"refusal"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens        int64 `json:"prompt_tokens"`
		CompletionTokens    int64 `json:"completion_tokens"`
		PromptTokensDetails struct {
			CachedTokens int64 `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
	} `json:"usage"`
}

// Extract implements Provider.
func (g *Groq) Extract(ctx context.Context, req ExtractRequest) (ExtractResponse, error) {
	text, u, err := g.structured(ctx, ExtractSystemPrompt, req.Prompt(), "ndr_extraction", ExtractionSchema())
	out := ExtractResponse{Provider: g.Name(), Model: g.model, Usage: u}
	if err != nil {
		return out, err
	}
	e, err := ParseExtraction(text)
	if err != nil {
		return out, err
	}
	out.Extraction = e
	return out, nil
}

// Reply implements Provider.
func (g *Groq) Reply(ctx context.Context, req ReplyRequest) (ReplyResponse, error) {
	text, u, err := g.call(ctx, ReplySystemPrompt, req.Prompt(), nil)
	out := ReplyResponse{Provider: g.Name(), Model: g.model, Usage: u}
	if err != nil {
		return out, err
	}
	out.Text = strings.TrimSpace(text)
	if out.Text == "" {
		return out, fmt.Errorf("%w: empty reply", ErrBadOutput)
	}
	return out, nil
}

// Summarize implements Provider.
func (g *Groq) Summarize(ctx context.Context, req SummaryRequest) (SummaryResponse, error) {
	text, u, err := g.structured(ctx, SummarySystemPrompt, req.Prompt(), "ndr_handoff_summary", SummarySchema())
	if err != nil {
		return SummaryResponse{Provider: g.Name(), Model: g.model, Usage: u}, err
	}
	s, err := ParseSummary(text)
	s.Provider, s.Model, s.Usage = g.Name(), g.model, u
	return s, err
}

// structured tries json_schema (strict), then json_object with the schema
// embedded in the system prompt if the model rejects json_schema.
func (g *Groq) structured(ctx context.Context, system, user, name string, schema map[string]any) (string, Usage, error) {
	if !g.noSchema.Load() {
		rf := &groqResponseFormat{Type: "json_schema", JSONSchema: &groqJSONSchema{Name: name, Strict: true, Schema: schema}}
		text, u, err := g.call(ctx, system, user, rf)
		if err == nil || !schemaUnsupported(err) {
			return text, u, err
		}
		g.noSchema.Store(true)
		text2, u2, err2 := g.jsonObject(ctx, system, user, schema)
		return text2, u.Add(u2), err2
	}
	return g.jsonObject(ctx, system, user, schema)
}

func (g *Groq) jsonObject(ctx context.Context, system, user string, schema map[string]any) (string, Usage, error) {
	sb, _ := json.Marshal(schema)
	sys := system + "\n\nReturn a single JSON object that matches this JSON schema exactly (all keys present, null where unknown):\n" + string(sb)
	return g.call(ctx, sys, user, &groqResponseFormat{Type: "json_object"})
}

// schemaUnsupported recognizes a 400 complaining about response_format /
// json_schema support.
func schemaUnsupported(err error) bool {
	var pe *ProviderError
	if !errors.As(err, &pe) || pe.StatusCode != http.StatusBadRequest || pe.Err == nil {
		return false
	}
	m := strings.ToLower(pe.Err.Error())
	return strings.Contains(m, "json_schema") || strings.Contains(m, "response_format")
}

func (g *Groq) call(ctx context.Context, system, user string, rf *groqResponseFormat) (string, Usage, error) {
	body := groqRequest{
		Model: g.model,
		Messages: []groqMessage{
			{Role: "system", Content: system},
			{Role: "user", Content: user},
		},
		MaxCompletionTokens: g.maxTok,
		ResponseFormat:      rf,
	}
	if strings.HasPrefix(g.model, "openai/gpt-oss") {
		body.ReasoningEffort = "low"
	}
	return pooled(ctx, g.pool, func(key string) (string, Usage, error) {
		var resp groqResponse
		start := time.Now()
		err := postJSON(ctx, g.hc, g.Name(), g.base+"/chat/completions",
			map[string]string{"Authorization": "Bearer " + key}, body, &resp)
		lat := time.Since(start)
		if err != nil {
			return "", Usage{Latency: lat}, err
		}
		return g.parse(resp, lat)
	})
}

func (g *Groq) parse(resp groqResponse, lat time.Duration) (string, Usage, error) {
	cached := resp.Usage.PromptTokensDetails.CachedTokens
	u := Usage{
		InputTokens:  max(resp.Usage.PromptTokens-cached, 0),
		CachedTokens: cached,
		OutputTokens: resp.Usage.CompletionTokens,
		Latency:      lat,
	}
	u.CostINR = g.pricing.CostINR(g.model, u)
	if len(resp.Choices) == 0 {
		return "", u, fmt.Errorf("%w: groq returned no choices", ErrBadOutput)
	}
	c := resp.Choices[0]
	if c.Message.Refusal != "" {
		return "", u, fmt.Errorf("%w (groq)", ErrRefusal)
	}
	switch c.FinishReason {
	case "", "stop":
	case "length":
		return "", u, fmt.Errorf("%w (groq, finish_reason=length)", ErrTruncated)
	case "content_filter":
		return "", u, fmt.Errorf("%w (groq, finish_reason=content_filter)", ErrRefusal)
	default:
		return "", u, fmt.Errorf("%w: groq finish_reason=%s", ErrBadOutput, c.FinishReason)
	}
	return c.Message.Content, u, nil
}

var _ Provider = (*Groq)(nil)
