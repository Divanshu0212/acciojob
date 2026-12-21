package llm

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
)

// AnthropicConfig configures the Anthropic provider.
type AnthropicConfig struct {
	APIKey     string // from config (ANTHROPIC_API_KEY); env is never read here
	Model      string // default ModelHaiku
	BaseURL    string // tests point this at an httptest server
	HTTPClient *http.Client
	Pricing    *Pricing // default DefaultAnthropicPricing()
	// MaxTokens per call kind. They include adaptive-thinking tokens, so
	// they are generous relative to the tiny JSON outputs.
	MaxTokensExtract int64 // default 1024
	MaxTokensReply   int64 // default 512
	MaxTokensSummary int64 // default 1024
}

// Anthropic is a Provider backed by the official Go SDK (Messages API).
//
// Request shape (verified against anthropic-sdk-go v1.84.0, message.go):
//   - System: one static TextBlockParam with CacheControl =
//     NewCacheControlEphemeralParam() (prompt-cache breakpoint; Haiku 5.5's
//     minimum cacheable prefix is 512 tokens, which the extraction prompt
//     exceeds).
//   - OutputConfig: Effort low, and for Extract/Summarize a JSON schema in
//     Format (structured outputs; output_config.format).
//   - No temperature/top_p/top_k (rejected on current models), no
//     assistant prefill, no forced tool_choice. Thinking is left at the
//     model default (adaptive), steered by effort.
//   - SDK retries are disabled (WithMaxRetries(0)); the Guard owns the one
//     retry so all providers share one policy and one deadline.
type Anthropic struct {
	client  anthropic.Client
	model   string
	pricing Pricing
	maxTok  [3]int64
}

// NewAnthropic builds the provider. It never reads ANTHROPIC_* environment
// variables (WithoutEnvironmentDefaults); the key comes from config.
func NewAnthropic(cfg AnthropicConfig) *Anthropic {
	opts := []option.RequestOption{
		option.WithoutEnvironmentDefaults(),
		option.WithAPIKey(cfg.APIKey),
		option.WithMaxRetries(0),
	}
	if cfg.BaseURL != "" {
		opts = append(opts, option.WithBaseURL(cfg.BaseURL))
	}
	if cfg.HTTPClient != nil {
		opts = append(opts, option.WithHTTPClient(cfg.HTTPClient))
	}
	p := &Anthropic{
		client:  anthropic.NewClient(opts...),
		model:   cfg.Model,
		pricing: DefaultAnthropicPricing(),
		maxTok:  [3]int64{cfg.MaxTokensExtract, cfg.MaxTokensReply, cfg.MaxTokensSummary},
	}
	if p.model == "" {
		p.model = ModelHaiku
	}
	if cfg.Pricing != nil {
		p.pricing = *cfg.Pricing
	}
	for i, d := range [3]int64{1024, 512, 1024} {
		if p.maxTok[i] <= 0 {
			p.maxTok[i] = d
		}
	}
	return p
}

// Name implements Provider.
func (p *Anthropic) Name() string { return "anthropic" }

// Model implements Provider.
func (p *Anthropic) Model() string { return p.model }

// Extract implements Provider.
func (p *Anthropic) Extract(ctx context.Context, req ExtractRequest) (ExtractResponse, error) {
	text, u, err := p.call(ctx, ExtractSystemPrompt, req.Prompt(), p.maxTok[0], ExtractionSchema())
	out := ExtractResponse{Provider: p.Name(), Model: p.model, Usage: u}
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
func (p *Anthropic) Reply(ctx context.Context, req ReplyRequest) (ReplyResponse, error) {
	text, u, err := p.call(ctx, ReplySystemPrompt, req.Prompt(), p.maxTok[1], nil)
	out := ReplyResponse{Provider: p.Name(), Model: p.model, Usage: u}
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
func (p *Anthropic) Summarize(ctx context.Context, req SummaryRequest) (SummaryResponse, error) {
	text, u, err := p.call(ctx, SummarySystemPrompt, req.Prompt(), p.maxTok[2], SummarySchema())
	if err != nil {
		return SummaryResponse{Provider: p.Name(), Model: p.model, Usage: u}, err
	}
	s, err := ParseSummary(text)
	s.Provider, s.Model, s.Usage = p.Name(), p.model, u
	return s, err
}

// call performs one Messages request and returns the concatenated text
// blocks. stop_reason is checked before content is read.
func (p *Anthropic) call(ctx context.Context, system, user string, maxTokens int64, schema map[string]any) (string, Usage, error) {
	params := anthropic.MessageNewParams{
		Model:     p.model,
		MaxTokens: maxTokens,
		System: []anthropic.TextBlockParam{{
			Text:         system,
			CacheControl: anthropic.NewCacheControlEphemeralParam(),
		}},
		Messages: []anthropic.MessageParam{
			anthropic.NewUserMessage(anthropic.NewTextBlock(user)),
		},
		OutputConfig: anthropic.OutputConfigParam{Effort: anthropic.OutputConfigEffortLow},
	}
	if schema != nil {
		params.OutputConfig.Format = anthropic.JSONOutputFormatParam{Schema: schema}
	}

	start := time.Now()
	msg, err := p.client.Messages.New(ctx, params)
	lat := time.Since(start)
	if err != nil {
		return "", Usage{Latency: lat}, p.mapError(ctx, err)
	}
	u := Usage{
		InputTokens:      msg.Usage.InputTokens,
		CachedTokens:     msg.Usage.CacheReadInputTokens,
		CacheWriteTokens: msg.Usage.CacheCreationInputTokens,
		OutputTokens:     msg.Usage.OutputTokens,
		Latency:          lat,
	}
	u.CostINR = p.pricing.CostINR(p.model, u)

	switch msg.StopReason {
	case anthropic.StopReasonRefusal:
		cat := string(msg.StopDetails.Category)
		if cat == "" {
			cat = "uncategorized"
		}
		return "", u, fmt.Errorf("%w (anthropic, category=%s)", ErrRefusal, cat)
	case anthropic.StopReasonMaxTokens, anthropic.StopReasonModelContextWindowExceeded:
		return "", u, fmt.Errorf("%w (anthropic, stop_reason=%s)", ErrTruncated, msg.StopReason)
	}

	var b strings.Builder
	for _, block := range msg.Content {
		if block.Type == "text" {
			b.WriteString(block.Text)
		}
	}
	return b.String(), u, nil
}

// mapError converts SDK errors into ProviderError. *anthropic.Error carries
// the HTTP status; 408/409/429/5xx (incl. 529 overloaded) are retryable.
func (p *Anthropic) mapError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("llm: anthropic: %w", ctx.Err())
	}
	var apierr *anthropic.Error
	if errors.As(err, &apierr) {
		pe := &ProviderError{
			Provider:   p.Name(),
			StatusCode: apierr.StatusCode,
			Retryable:  retryableStatus(apierr.StatusCode),
			Err:        fmt.Errorf("%s", apierr.Type()),
		}
		if apierr.Response != nil {
			pe.RetryAfter = parseRetryAfter(apierr.Response.Header.Get("Retry-After"))
		}
		if pe.Err.Error() == "" {
			pe.Err = errors.New(http.StatusText(apierr.StatusCode))
		}
		return pe
	}
	// Transport-level failure (connection reset, DNS, TLS): retryable.
	return &ProviderError{Provider: p.Name(), Retryable: true, Err: err}
}

var _ Provider = (*Anthropic)(nil)
