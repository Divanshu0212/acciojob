package llm

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/Divanshu0212/acciojob/internal/config"
)

// DefaultFreeTierRPM is the legacy process-wide token-bucket rate for
// Gemini / Groq. Pooled providers enforce per-key budgets instead
// (LLM_KEY_RPM); the Guard bucket is only used when Options.RPM > 0.
const DefaultFreeTierRPM = 15

// Options are the non-env knobs for New.
type Options struct {
	HTTPClient *http.Client
	// BaseURL overrides the endpoint of every provider (tests, proxies);
	// BaseURLs overrides it per provider name and wins over BaseURL.
	BaseURL  string
	BaseURLs map[string]string
	// Pricing overrides the price table (default ListPricing() at the
	// configured USD_INR rate).
	Pricing *Pricing
	// Guard tunes timeouts / concurrency / retries. Guard.RPM is ignored;
	// use RPM below.
	Guard GuardConfig
	// RPM > 0 adds a process-wide token bucket in the Guard on top of the
	// per-key budgets; 0 or negative = none (per-key budgets only).
	RPM int
	// Sink receives every CallRecord (DB-backed later). Optional.
	Sink CallSink
	// RecorderSize is the in-memory ring size (default 256).
	RecorderSize int
	// Pool tunes the key pools beyond the config (MaxWait, cooldowns for
	// tests); Provider, Keys, RPM, RPD and Cooldown come from config.
	Pool KeyPoolConfig
	// Chain tunes the failover chain.
	Chain ChainConfig
	// Now is the pools' clock (tests). Default time.Now.
	Now func() time.Time
	// Logger receives the one-time "key disabled" warnings (fingerprints
	// only). Default slog.Default().
	Logger *slog.Logger
}

func (o Options) baseURL(provider string) string {
	if u, ok := o.BaseURLs[provider]; ok {
		return u
	}
	return o.BaseURL
}

// New builds the configured provider wrapped as Recorder(Guard(provider)),
// where provider is one backend or, for LLM_PROVIDER="gemini,groq", a
// failover Chain. Gemini and Groq rotate over all their keys
// (GEMINI_API_KEY(S) / GROQ_API_KEY(S)) through a KeyPool with per-key
// LLM_KEY_RPM / LLM_KEY_RPD budgets and LLM_COOLDOWN after a 429.
//
// It returns Noop (ErrDisabled on every call) when LLM_MODE=off, no
// provider is configured, or no provider in the chain has a key. The
// concrete type of a non-Noop result is *Recorder, so callers can read
// Records() for the Privacy page and KeyStats() for the Resilience page.
func New(cfg config.Config, opts Options) Provider {
	if !cfg.LLMEnabled() {
		return Noop{}
	}
	if opts.Pricing == nil {
		p := pricingFor(cfg)
		opts.Pricing = &p
	}
	var members []Provider
	for _, name := range cfg.LLMChain() {
		if p := newMember(cfg, opts, name); p != nil {
			members = append(members, p)
			if !opts.Pricing.Has(p.Model()) {
				logger := opts.Logger
				if logger == nil {
					logger = slog.Default()
				}
				logger.Warn("llm: no list price for this model, the cost meter counts its tokens as 0", "provider", name, "model", p.Model())
			}
		}
	}
	var base Provider
	switch len(members) {
	case 0:
		return Noop{}
	case 1:
		base = members[0]
	default:
		base = NewChain(opts.Chain, members...)
	}
	return Wrap(base, opts, 0)
}

// NewPool builds the key pool for one provider from config.
func NewPool(cfg config.Config, opts Options, provider string) *KeyPool {
	pc := opts.Pool
	pc.Provider = provider
	pc.Keys = cfg.KeysFor(provider)
	pc.RPM = cfg.KeyRPM(provider)
	pc.RPD = cfg.KeyRPD(provider)
	if pc.Cooldown <= 0 {
		pc.Cooldown = cfg.LLMCooldown
	}
	if pc.Now == nil {
		pc.Now = opts.Now
	}
	if pc.Logger == nil {
		pc.Logger = opts.Logger
	}
	return NewKeyPool(pc)
}

func newMember(cfg config.Config, opts Options, name string) Provider {
	keys := cfg.KeysFor(name)
	if len(keys) == 0 {
		return nil
	}
	switch name {
	case config.LLMProviderAnthropic:
		return NewAnthropic(AnthropicConfig{
			APIKey: keys[0], Model: cfg.ModelFor(name), BaseURL: opts.baseURL(name),
			HTTPClient: opts.HTTPClient, Pricing: opts.Pricing,
		})
	case config.LLMProviderGemini:
		return NewGemini(GeminiConfig{
			Pool: NewPool(cfg, opts, name), Model: cfg.ModelFor(name), BaseURL: opts.baseURL(name),
			HTTPClient: opts.HTTPClient, Pricing: opts.Pricing,
		})
	case config.LLMProviderGroq:
		return NewGroq(GroqConfig{
			Pool: NewPool(cfg, opts, name), Model: cfg.ModelFor(name), BaseURL: opts.baseURL(name),
			HTTPClient: opts.HTTPClient, Pricing: opts.Pricing,
		})
	}
	return nil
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
