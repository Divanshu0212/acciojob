package llm

import (
	"net/http"

	"github.com/Divanshu0212/acciojob/internal/config"
)

// DefaultFreeTierRPM is the token-bucket rate for Gemini / Groq free tiers.
const DefaultFreeTierRPM = 15

// Options are the non-env knobs for New.
type Options struct {
	HTTPClient *http.Client
	// BaseURL overrides the provider endpoint (tests, proxies).
	BaseURL string
	// Pricing overrides the provider's default price table.
	Pricing *Pricing
	// Guard tunes timeouts / concurrency / retries. Guard.RPM is ignored;
	// use RPM below.
	Guard GuardConfig
	// RPM: 0 = provider default (15/min for gemini and groq, unlimited for
	// anthropic); negative = unlimited.
	RPM int
	// Sink receives every CallRecord (DB-backed later). Optional.
	Sink CallSink
	// RecorderSize is the in-memory ring size (default 256).
	RecorderSize int
}

// New builds the configured provider wrapped as Recorder(Guard(provider)).
// It returns Noop (ErrDisabled on every call) when LLM_MODE=off, no
// provider is configured, or the provider's API key is missing. The
// concrete type of a non-Noop result is *Recorder, so callers can read
// Records() for the Privacy page.
func New(cfg config.Config, opts Options) Provider {
	if !cfg.LLMEnabled() {
		return Noop{}
	}
	var (
		base       Provider
		defaultRPM int
	)
	switch cfg.LLMProvider {
	case config.LLMProviderAnthropic:
		if cfg.AnthropicAPIKey == "" {
			return Noop{}
		}
		base = NewAnthropic(AnthropicConfig{
			APIKey: cfg.AnthropicAPIKey, Model: cfg.LLMModel, BaseURL: opts.BaseURL,
			HTTPClient: opts.HTTPClient, Pricing: opts.Pricing,
		})
	case config.LLMProviderGemini:
		if cfg.GeminiAPIKey == "" {
			return Noop{}
		}
		base = NewGemini(GeminiConfig{
			APIKey: cfg.GeminiAPIKey, Model: cfg.LLMModel, BaseURL: opts.BaseURL,
			HTTPClient: opts.HTTPClient, Pricing: opts.Pricing,
		})
		defaultRPM = DefaultFreeTierRPM
	case config.LLMProviderGroq:
		if cfg.GroqAPIKey == "" {
			return Noop{}
		}
		base = NewGroq(GroqConfig{
			APIKey: cfg.GroqAPIKey, Model: cfg.LLMModel, BaseURL: opts.BaseURL,
			HTTPClient: opts.HTTPClient, Pricing: opts.Pricing,
		})
		defaultRPM = DefaultFreeTierRPM
	default:
		return Noop{}
	}
	return Wrap(base, opts, defaultRPM)
}

// Wrap applies the standard decorators to any provider (e.g. a Sonnet
// escalation provider built with NewAnthropic).
func Wrap(p Provider, opts Options, defaultRPM int) *Recorder {
	gc := opts.Guard
	switch {
	case opts.RPM > 0:
		gc.RPM = opts.RPM
	case opts.RPM < 0:
		gc.RPM = 0
	default:
		gc.RPM = defaultRPM
	}
	return NewRecorder(NewGuard(p, gc), opts.RecorderSize, opts.Sink)
}
