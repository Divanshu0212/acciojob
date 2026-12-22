package llm

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Gemini defaults. Free-tier model names and limits change often: verify
// the model id and its RPM/RPD on signup (https://ai.google.dev) and set
// LLM_MODEL accordingly. Free-tier inputs may be used to improve Google's
// products; we only ever send masked text.
const (
	GeminiDefaultModel   = "gemini-2.5-flash"
	GeminiDefaultBaseURL = "https://generativelanguage.googleapis.com"
)

// GeminiConfig configures the Gemini REST provider.
type GeminiConfig struct {
	// APIKey / Keys: the keys to rotate over (merged). Ignored when Pool is set.
	APIKey     string
	Keys       []string
	Pool       *KeyPool // shared pool (factory); default: unlimited pool of APIKey+Keys
	Model      string   // default GeminiDefaultModel
	BaseURL    string   // default GeminiDefaultBaseURL
	HTTPClient *http.Client
	Pricing    *Pricing // default FreeTierPricing() (cost 0)
	MaxTokens  int64    // maxOutputTokens, default 1024
}

// Gemini calls generateContent over plain REST (v1beta) with
// responseMimeType application/json + responseSchema for structured calls.
type Gemini struct {
	hc      *http.Client
	base    string
	pool    *KeyPool
	model   string
	pricing Pricing
	maxTok  int64
}

// NewGemini builds the provider.
func NewGemini(cfg GeminiConfig) *Gemini {
	g := &Gemini{
		hc:      defaultHTTPClient(cfg.HTTPClient),
		base:    strings.TrimRight(cfg.BaseURL, "/"),
		pool:    cfg.Pool,
		model:   cfg.Model,
		pricing: FreeTierPricing(),
		maxTok:  cfg.MaxTokens,
	}
	if g.pool == nil {
		g.pool = NewKeyPool(KeyPoolConfig{Provider: "gemini", Keys: append([]string{cfg.APIKey}, cfg.Keys...)})
	}
	if g.base == "" {
		g.base = GeminiDefaultBaseURL
	}
	if g.model == "" {
		g.model = GeminiDefaultModel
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
func (g *Gemini) Name() string { return "gemini" }

// Model implements Provider.
func (g *Gemini) Model() string { return g.model }

// KeyStats implements StatsProvider.
func (g *Gemini) KeyStats() []KeyStat { return g.pool.Stats() }

// selfRetrying: the pool already retries on another key (see Guard).
func (g *Gemini) selfRetrying() bool { return true }

type geminiPart struct {
	Text    string `json:"text,omitempty"`
	Thought bool   `json:"thought,omitempty"`
}

type geminiContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []geminiPart `json:"parts"`
}

type geminiThinking struct {
	ThinkingBudget int `json:"thinkingBudget"`
}

type geminiGenConfig struct {
	ResponseMimeType string          `json:"responseMimeType,omitempty"`
	ResponseSchema   map[string]any  `json:"responseSchema,omitempty"`
	MaxOutputTokens  int64           `json:"maxOutputTokens,omitempty"`
	ThinkingConfig   *geminiThinking `json:"thinkingConfig,omitempty"`
}

type geminiRequest struct {
	SystemInstruction geminiContent   `json:"systemInstruction"`
	Contents          []geminiContent `json:"contents"`
	GenerationConfig  geminiGenConfig `json:"generationConfig"`
}

type geminiResponse struct {
	Candidates []struct {
		Content      geminiContent `json:"content"`
		FinishReason string        `json:"finishReason"`
	} `json:"candidates"`
	PromptFeedback struct {
		BlockReason string `json:"blockReason"`
	} `json:"promptFeedback"`
	UsageMetadata struct {
		PromptTokenCount        int64 `json:"promptTokenCount"`
		CandidatesTokenCount    int64 `json:"candidatesTokenCount"`
		CachedContentTokenCount int64 `json:"cachedContentTokenCount"`
		ThoughtsTokenCount      int64 `json:"thoughtsTokenCount"`
	} `json:"usageMetadata"`
}

// Extract implements Provider.
func (g *Gemini) Extract(ctx context.Context, req ExtractRequest) (ExtractResponse, error) {
	text, u, err := g.call(ctx, ExtractSystemPrompt, req.Prompt(), extractionOrder, ExtractionSchema())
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
func (g *Gemini) Reply(ctx context.Context, req ReplyRequest) (ReplyResponse, error) {
	text, u, err := g.call(ctx, ReplySystemPrompt, req.Prompt(), nil, nil)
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
func (g *Gemini) Summarize(ctx context.Context, req SummaryRequest) (SummaryResponse, error) {
	text, u, err := g.call(ctx, SummarySystemPrompt, req.Prompt(),
		[]string{"reason", "customer_said", "blocked", "suggested_reply"}, SummarySchema())
	if err != nil {
		return SummaryResponse{Provider: g.Name(), Model: g.model, Usage: u}, err
	}
	s, err := ParseSummary(text)
	s.Provider, s.Model, s.Usage = g.Name(), g.model, u
	return s, err
}

func (g *Gemini) call(ctx context.Context, system, user string, order []string, schema map[string]any) (string, Usage, error) {
	body := geminiRequest{
		SystemInstruction: geminiContent{Parts: []geminiPart{{Text: system}}},
		Contents:          []geminiContent{{Role: "user", Parts: []geminiPart{{Text: user}}}},
		GenerationConfig:  geminiGenConfig{MaxOutputTokens: g.maxTok},
	}
	if schema != nil {
		body.GenerationConfig.ResponseMimeType = "application/json"
		body.GenerationConfig.ResponseSchema = toGeminiSchema(schema, order)
	}
	// 2.5 Flash thinks by default; a zero budget disables it for latency.
	// Other models (2.5 Pro, 3.x) reject or ignore a zero budget, so only
	// Flash variants get it.
	if strings.HasPrefix(g.model, "gemini-2.5-flash") {
		body.GenerationConfig.ThinkingConfig = &geminiThinking{ThinkingBudget: 0}
	}

	endpoint := fmt.Sprintf("%s/v1beta/models/%s:generateContent", g.base, url.PathEscape(g.model))
	return pooled(ctx, g.pool, func(key string) (string, Usage, error) {
		var resp geminiResponse
		start := time.Now()
		err := postJSON(ctx, g.hc, g.Name(), endpoint, map[string]string{"x-goog-api-key": key}, body, &resp)
		lat := time.Since(start)
		if err != nil {
			return "", Usage{Latency: lat}, err
		}
		return g.parse(resp, lat)
	})
}

func (g *Gemini) parse(resp geminiResponse, lat time.Duration) (string, Usage, error) {
	um := resp.UsageMetadata
	u := Usage{
		InputTokens:  max(um.PromptTokenCount-um.CachedContentTokenCount, 0),
		CachedTokens: um.CachedContentTokenCount,
		OutputTokens: um.CandidatesTokenCount + um.ThoughtsTokenCount,
		Latency:      lat,
	}
	u.CostINR = g.pricing.CostINR(g.model, u)

	if resp.PromptFeedback.BlockReason != "" {
		return "", u, fmt.Errorf("%w (gemini, blockReason=%s)", ErrRefusal, resp.PromptFeedback.BlockReason)
	}
	if len(resp.Candidates) == 0 {
		return "", u, fmt.Errorf("%w: gemini returned no candidates", ErrBadOutput)
	}
	c := resp.Candidates[0]
	switch c.FinishReason {
	case "", "STOP":
	case "MAX_TOKENS":
		return "", u, fmt.Errorf("%w (gemini, finishReason=MAX_TOKENS)", ErrTruncated)
	case "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "IMAGE_SAFETY":
		return "", u, fmt.Errorf("%w (gemini, finishReason=%s)", ErrRefusal, c.FinishReason)
	default:
		return "", u, fmt.Errorf("%w: gemini finishReason=%s", ErrBadOutput, c.FinishReason)
	}
	var b strings.Builder
	for _, part := range c.Content.Parts {
		if !part.Thought {
			b.WriteString(part.Text)
		}
	}
	return b.String(), u, nil
}

// toGeminiSchema converts our JSON schema to Gemini's OpenAPI-subset
// Schema: upper-case types, anyOf[X, null] -> X + nullable, no
// additionalProperties, propertyOrdering for deterministic field order.
func toGeminiSchema(s map[string]any, order []string) map[string]any {
	if variants, ok := s["anyOf"].([]any); ok {
		var inner map[string]any
		nullable := false
		for _, v := range variants {
			vm, _ := v.(map[string]any)
			if vm["type"] == "null" {
				nullable = true
				continue
			}
			inner = vm
		}
		out := toGeminiSchema(inner, nil)
		if nullable {
			out["nullable"] = true
		}
		if d, ok := s["description"].(string); ok && d != "" {
			out["description"] = d
		}
		return out
	}
	out := map[string]any{}
	if t, ok := s["type"].(string); ok {
		out["type"] = strings.ToUpper(t)
	}
	if d, ok := s["description"].(string); ok && d != "" {
		out["description"] = d
	}
	if e, ok := s["enum"]; ok {
		out["enum"] = e
	}
	if props, ok := s["properties"].(map[string]any); ok {
		gp := make(map[string]any, len(props))
		for k, v := range props {
			vm, _ := v.(map[string]any)
			gp[k] = toGeminiSchema(vm, nil)
		}
		out["properties"] = gp
		if r, ok := s["required"]; ok {
			out["required"] = r
			if order == nil {
				if ra, ok := r.([]any); ok {
					for _, x := range ra {
						if str, ok := x.(string); ok {
							order = append(order, str)
						}
					}
				}
			}
		}
		if order != nil {
			out["propertyOrdering"] = order
		}
	}
	return out
}

var _ Provider = (*Gemini)(nil)
