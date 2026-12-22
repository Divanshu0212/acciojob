package config

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/caarlos0/env/v11"
)

// Default per-key request budgets for the free tiers. They are only a
// starting point: free-tier limits differ per model and change often, so
// set LLM_KEY_RPM / LLM_KEY_RPD from the provider dashboard.
const (
	DefaultGeminiKeyRPM = 10
	DefaultGroqKeyRPM   = 25
)

// LLMChain returns LLM_PROVIDER as an ordered failover chain, e.g.
// "gemini, groq" → [gemini groq]. Names are trimmed and lower-cased;
// duplicates are dropped. Empty when no provider is configured.
func (c *Config) LLMChain() []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range strings.Split(c.LLMProvider, ",") {
		p = strings.ToLower(strings.TrimSpace(p))
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

// GeminiKeys merges GEMINI_API_KEY and GEMINI_API_KEYS (order kept,
// duplicates dropped). The values are secrets: never log them.
func (c *Config) GeminiKeys() []string { return mergeKeys(c.GeminiAPIKey, c.GeminiAPIKeys) }

// GroqKeys merges GROQ_API_KEY and GROQ_API_KEYS.
func (c *Config) GroqKeys() []string { return mergeKeys(c.GroqAPIKey, c.GroqAPIKeys) }

// KeysFor returns the API keys configured for provider.
func (c *Config) KeysFor(provider string) []string {
	switch provider {
	case LLMProviderGemini:
		return c.GeminiKeys()
	case LLMProviderGroq:
		return c.GroqKeys()
	case LLMProviderAnthropic:
		return mergeKeys(c.AnthropicAPIKey, "")
	}
	return nil
}

// ModelFor returns the model id for provider: GEMINI_MODEL / GROQ_MODEL,
// else LLM_MODEL. "" lets the provider pick its default.
func (c *Config) ModelFor(provider string) string {
	var m string
	switch provider {
	case LLMProviderGemini:
		m = c.GeminiModel
	case LLMProviderGroq:
		m = c.GroqModel
	}
	if m = strings.TrimSpace(m); m != "" {
		return m
	}
	return strings.TrimSpace(c.LLMModel)
}

// KeyRPM is the per-key requests/minute budget for provider (LLM_KEY_RPM;
// defaults gemini 10, groq 25, anthropic unlimited). 0 = unlimited.
func (c *Config) KeyRPM(provider string) int {
	all, per, err := parseProviderInts(c.LLMKeyRPM)
	if err == nil {
		if v, ok := per[provider]; ok {
			return v
		}
		if all != nil {
			return *all
		}
	}
	switch provider {
	case LLMProviderGemini:
		return DefaultGeminiKeyRPM
	case LLMProviderGroq:
		return DefaultGroqKeyRPM
	}
	return 0
}

// KeyRPD is the per-key requests per rolling 24h for provider
// (LLM_KEY_RPD). 0 = unlimited (the default).
func (c *Config) KeyRPD(provider string) int {
	all, per, err := parseProviderInts(c.LLMKeyRPD)
	if err != nil {
		return 0
	}
	if v, ok := per[provider]; ok {
		return v
	}
	if all != nil {
		return *all
	}
	return 0
}

func mergeKeys(single, list string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(k string) {
		k = strings.TrimSpace(k)
		if k == "" || seen[k] {
			return
		}
		seen[k] = true
		out = append(out, k)
	}
	add(single)
	for _, k := range strings.FieldsFunc(list, func(r rune) bool { return r == ',' || r == ';' || r == '\n' || r == ' ' || r == '\t' }) {
		add(k)
	}
	return out
}

func validProvider(p string) bool {
	return p == LLMProviderAnthropic || p == LLMProviderGemini || p == LLMProviderGroq
}

// parseProviderInts parses "N" or "gemini=10,groq=25" (":" also accepted).
func parseProviderInts(raw string) (all *int, per map[string]int, err error) {
	per = map[string]int{}
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		name, val, ok := strings.Cut(part, "=")
		if !ok {
			name, val, ok = strings.Cut(part, ":")
		}
		if !ok {
			n, convErr := strconv.Atoi(part)
			if convErr != nil || n < 0 {
				return nil, nil, fmt.Errorf("%q is not a non-negative integer", part)
			}
			all = &n
			continue
		}
		name = strings.ToLower(strings.TrimSpace(name))
		if !validProvider(name) {
			return nil, nil, fmt.Errorf("unknown provider %q", name)
		}
		n, convErr := strconv.Atoi(strings.TrimSpace(val))
		if convErr != nil || n < 0 {
			return nil, nil, fmt.Errorf("%s: %q is not a non-negative integer", name, strings.TrimSpace(val))
		}
		per[name] = n
	}
	return all, per, nil
}

// validateLLM checks the LLM_* variables. Errors never include key values.
func (c *Config) validateLLM() []error {
	var errs []error
	add := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	chain := c.LLMChain()
	if strings.TrimSpace(c.LLMProvider) != "" && len(chain) == 0 {
		add("LLM_PROVIDER must be anthropic|gemini|groq or a chain like gemini,groq, got %q", c.LLMProvider)
	}
	viaLLMModel := 0
	for _, p := range chain {
		if !validProvider(p) {
			add("LLM_PROVIDER must be anthropic|gemini|groq or a chain like gemini,groq, got %q", c.LLMProvider)
			continue
		}
		if len(c.KeysFor(p)) == 0 {
			switch p {
			case LLMProviderAnthropic:
				add("LLM_PROVIDER=%s requires ANTHROPIC_API_KEY", c.LLMProvider)
			case LLMProviderGemini:
				add("LLM_PROVIDER=%s requires GEMINI_API_KEY or GEMINI_API_KEYS", c.LLMProvider)
			case LLMProviderGroq:
				add("LLM_PROVIDER=%s requires GROQ_API_KEY or GROQ_API_KEYS", c.LLMProvider)
			}
		}
		switch {
		case c.ModelFor(p) == "":
			switch p {
			case LLMProviderGemini:
				add("LLM_MODEL (or GEMINI_MODEL) is required for gemini")
			case LLMProviderGroq:
				add("LLM_MODEL (or GROQ_MODEL) is required for groq")
			default:
				add("LLM_MODEL is required when LLM_PROVIDER is set")
			}
		case p == LLMProviderAnthropic ||
			(p == LLMProviderGemini && strings.TrimSpace(c.GeminiModel) == "") ||
			(p == LLMProviderGroq && strings.TrimSpace(c.GroqModel) == ""):
			viaLLMModel++
		}
	}
	if viaLLMModel > 1 {
		add("LLM_PROVIDER=%s: LLM_MODEL can name the model of only one provider in the chain; set GEMINI_MODEL / GROQ_MODEL", c.LLMProvider)
	}
	if _, _, err := parseProviderInts(c.LLMKeyRPM); err != nil {
		add("LLM_KEY_RPM: %v (want N or gemini=10,groq=25)", err)
	}
	if _, _, err := parseProviderInts(c.LLMKeyRPD); err != nil {
		add("LLM_KEY_RPD: %v (want N or gemini=250,groq=1000)", err)
	}
	if c.LLMCooldown < time.Second || c.LLMCooldown > time.Hour {
		add("LLM_COOLDOWN must be between 1s and 1h, got %s", c.LLMCooldown)
	}
	return errs
}

func (c *Config) llmWarnings() []string {
	var w []string
	if c.LLMMode == LLMModeOff {
		return nil
	}
	for _, p := range c.LLMChain() {
		if (p == LLMProviderGemini || p == LLMProviderGroq) && strings.TrimSpace(c.LLMKeyRPM) == "" {
			w = append(w, fmt.Sprintf("LLM_KEY_RPM is unset: using defaults (gemini %d/min, groq %d/min per key); set it from the provider dashboard",
				DefaultGeminiKeyRPM, DefaultGroqKeyRPM))
			break
		}
	}
	return w
}

// LoadLLMFrom reads only the LLM settings from environ (nil = the process
// environment), for tools such as cmd/llmcheck that do not need a database
// or APP_SECRET. It uses the same parser and LLM validation as Load.
func LoadLLMFrom(environ map[string]string) (*Config, error) {
	e := map[string]string{}
	if environ == nil {
		for _, kv := range os.Environ() {
			if k, v, ok := strings.Cut(kv, "="); ok {
				e[k] = v
			}
		}
	} else {
		maps.Copy(e, environ)
	}
	// Server-only required variables get placeholders; they are never used.
	if e["DATABASE_URL"] == "" {
		e["DATABASE_URL"] = "postgres://unused"
	}
	if e["APP_SECRET"] == "" {
		e["APP_SECRET"] = strings.Repeat("x", 32)
	}
	var cfg Config
	if err := env.ParseWithOptions(&cfg, env.Options{Environment: e}); err != nil {
		return nil, fmt.Errorf("config: %w", describeEnvError(err))
	}
	if errs := cfg.validateLLM(); len(errs) > 0 {
		return nil, fmt.Errorf("config: %w", errors.Join(errs...))
	}
	return &cfg, nil
}
