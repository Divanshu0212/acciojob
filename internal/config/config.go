// Package config loads process configuration from environment variables
// (see docs/PLANNING.md §13). Load validates everything up front so the
// server fails fast at startup instead of at the first request.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"reflect"
	"strings"
	"time"

	"github.com/caarlos0/env/v11"
)

// LLM modes.
const (
	LLMModeOff      = "off"      // rules-only; the LLM is never called
	LLMModeFallback = "fallback" // LLM only when rules are not confident
	LLMModeAlways   = "always"   // LLM on every turn (A/B comparisons)
)

// LLM providers.
const (
	LLMProviderAnthropic = "anthropic"
	LLMProviderGemini    = "gemini"
	LLMProviderGroq      = "groq"
)

// Config is the full runtime configuration. Field docs name the env var.
type Config struct {
	// DATABASE_URL: pgx DSN, e.g. postgres://ndr:ndr@localhost:5432/ndr?sslmode=disable
	DatabaseURL string `env:"DATABASE_URL,required,notEmpty"`
	// HTTP_ADDR: listen address.
	HTTPAddr string `env:"HTTP_ADDR" envDefault:":8080"`
	// PUBLIC_BASE_URL: externally reachable base URL (webhook registration, chat links).
	// Empty on Render: RENDER_EXTERNAL_URL is used.
	PublicBaseURL string `env:"PUBLIC_BASE_URL"`
	// LOG_LEVEL: debug | info | warn | error.
	LogLevel string `env:"LOG_LEVEL" envDefault:"info"`

	// EVAL_HOOKS: enables /api/eval/* (404 otherwise).
	EvalHooks bool `env:"EVAL_HOOKS" envDefault:"false"`
	// TURN_DEADLINE: budget for one synchronous customer turn (TMS + LLM work).
	TurnDeadline time.Duration `env:"TURN_DEADLINE" envDefault:"25s"`

	// TMS_BASE_URL, TMS_API_KEY (own tenant, background poller/console), TMS_RPM (limiter).
	TMSBaseURL string `env:"TMS_BASE_URL" envDefault:"https://d2fx6o52qv8n2b.cloudfront.net"`
	TMSAPIKey  string `env:"TMS_API_KEY"`
	TMSRPM     int    `env:"TMS_RPM" envDefault:"24"`

	// LLM_PROVIDER: one provider (anthropic | gemini | groq) or an ordered
	// failover chain such as "gemini,groq"; "" (none) => rules-only. See
	// llm.go for the helpers (LLMChain, GeminiKeys, ModelFor, ...).
	LLMProvider string `env:"LLM_PROVIDER"`
	// LLM_MODEL: provider-specific model id, e.g. claude-haiku-5-5. Used
	// for every provider in the chain that has no GEMINI_MODEL / GROQ_MODEL.
	LLMModel string `env:"LLM_MODEL"`
	// LLM_MODE: off | fallback | always.
	LLMMode         string `env:"LLM_MODE" envDefault:"fallback"`
	AnthropicAPIKey string `env:"ANTHROPIC_API_KEY"`
	// GEMINI_API_KEY / GROQ_API_KEY: one key each (still supported).
	GeminiAPIKey string `env:"GEMINI_API_KEY"`
	GroqAPIKey   string `env:"GROQ_API_KEY"`
	// GEMINI_API_KEYS / GROQ_API_KEYS: comma-separated key lists, merged
	// with the single-key variables (duplicates dropped). Requests rotate
	// round-robin over the keys (llm.KeyPool).
	GeminiAPIKeys string `env:"GEMINI_API_KEYS"`
	GroqAPIKeys   string `env:"GROQ_API_KEYS"`
	// GEMINI_MODEL / GROQ_MODEL: per-provider model ids (fall back to LLM_MODEL).
	GeminiModel string `env:"GEMINI_MODEL"`
	GroqModel   string `env:"GROQ_MODEL"`
	// LLM_KEY_RPM: requests per minute per key, "N" for every provider or
	// "gemini=10,groq=25". Defaults gemini 10, groq 25; set them from the
	// provider dashboard (free-tier limits differ per model and change).
	LLMKeyRPM string `env:"LLM_KEY_RPM"`
	// LLM_KEY_RPD: requests per rolling 24h per key, same syntax; 0 or
	// unset = unlimited.
	LLMKeyRPD string `env:"LLM_KEY_RPD"`
	// LLM_COOLDOWN: minimum time a key rests after a 429 (default 60s).
	LLMCooldown time.Duration `env:"LLM_COOLDOWN" envDefault:"60s"`

	// REMINDER_DELAY / HANDOFF_DELAY: no-reply reminder and handoff timers.
	ReminderDelay time.Duration `env:"REMINDER_DELAY" envDefault:"2h"`
	HandoffDelay  time.Duration `env:"HANDOFF_DELAY" envDefault:"4h"`
	// CONTACT_WINDOW: "HH:MM-HH:MM" in IST; outbound messages only inside it.
	ContactWindow ContactWindow `env:"CONTACT_WINDOW" envDefault:"08:00-21:00"`

	// APP_SECRET: cookie signing + TMS key encryption. At least 32 chars.
	AppSecret string `env:"APP_SECRET,required,notEmpty"`
	// CHAOS: default state of the chaos proxy: off | on.
	Chaos string `env:"CHAOS" envDefault:"off"`
	// CHAOS_INCLUDE_EVAL: let chaos faults hit graded eval-channel
	// conversations too (default false: eval traffic is never faulted).
	ChaosIncludeEval bool `env:"CHAOS_INCLUDE_EVAL" envDefault:"false"`
	// OPTOUT_SCOPE: how far a STOP reaches within a tenant: phone (every
	// shipment of that phone) | shipment (that AWB only). Eval-channel
	// conversations always use shipment scope.
	OptOutScope string `env:"OPTOUT_SCOPE" envDefault:"phone"`

	// TELEGRAM_BOT_TOKEN: the bot customers can move their chat to (secret).
	// Empty = no Telegram.
	TelegramBotToken string `env:"TELEGRAM_BOT_TOKEN"`

	// OPS_USERS: console users, "user:role:password,..." with role ops|lead.
	// Empty = nobody can log in to the console.
	OpsUsers string `env:"OPS_USERS"`
	// MSG_COST_INR: modelled cost of one outbound customer message (Meta
	// utility template incl. GST), for the cost meter.
	MsgCostINR float64 `env:"MSG_COST_INR" envDefault:"0.136"`
	// USD_INR: rupees per US dollar, to price LLM tokens (list prices are in
	// dollars, internal/llm/pricing.go). Default: RBI reference rate, 23 Dec 2026.
	USDToINR float64 `env:"USD_INR" envDefault:"92.9"`
	// RTO_COST_INR: cost of one RTO, for "RTO cost avoided" (rescued × this).
	RTOCostINR float64 `env:"RTO_COST_INR" envDefault:"175"`

	// Jobs: ingestion + webhook settings (jobs.go).
	JobsConfig
}

// OpsUser is one console user from OPS_USERS. Password is a secret.
type OpsUser struct {
	Username string
	Role     string // ops | lead
	Password string
}

// ParseOpsUsers parses "user:role:password,...". The password is everything
// after the second colon (it may itself contain colons). Usernames are
// case-insensitive and stored lower-case. Errors never include passwords.
func ParseOpsUsers(raw string) ([]OpsUser, error) {
	var out []OpsUser
	seen := map[string]bool{}
	for i, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		fields := strings.SplitN(part, ":", 3)
		if len(fields) != 3 {
			return nil, fmt.Errorf("OPS_USERS entry %d: want user:role:password", i+1)
		}
		u := OpsUser{Username: strings.ToLower(strings.TrimSpace(fields[0])), Role: strings.TrimSpace(fields[1]), Password: fields[2]}
		switch {
		case u.Username == "":
			return nil, fmt.Errorf("OPS_USERS entry %d: empty username", i+1)
		case u.Role != "ops" && u.Role != "lead":
			return nil, fmt.Errorf("OPS_USERS entry %d (%s): role must be ops or lead", i+1, u.Username)
		case u.Password == "":
			return nil, fmt.Errorf("OPS_USERS entry %d (%s): empty password", i+1, u.Username)
		case seen[u.Username]:
			return nil, fmt.Errorf("OPS_USERS entry %d: duplicate user %s", i+1, u.Username)
		}
		seen[u.Username] = true
		out = append(out, u)
	}
	return out, nil
}

// Load reads the environment and validates the result.
func Load() (*Config, error) {
	return LoadFrom(nil)
}

// LoadFrom is Load with an explicit environment (nil means the process env).
// Tests use it to avoid mutating global state.
func LoadFrom(environ map[string]string) (*Config, error) {
	var cfg Config
	opts := env.Options{}
	if environ != nil {
		opts.Environment = environ
	}
	if err := env.ParseWithOptions(&cfg, opts); err != nil {
		return nil, fmt.Errorf("config: %w", describeEnvError(err))
	}
	if cfg.PublicBaseURL == "" { // Render sets this one on every web service
		cfg.PublicBaseURL = lookup(environ, "RENDER_EXTERNAL_URL")
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// lookup reads name from environ, or from the process env when it is nil.
func lookup(environ map[string]string, name string) string {
	if environ == nil {
		return os.Getenv(name)
	}
	return environ[name]
}

// Validate checks cross-field and range constraints. Errors never include
// secret values.
func (c *Config) Validate() error {
	var errs []error
	add := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }

	switch strings.ToLower(c.LogLevel) {
	case "debug", "info", "warn", "warning", "error":
	default:
		add("LOG_LEVEL must be debug|info|warn|error, got %q", c.LogLevel)
	}
	if c.HTTPAddr == "" {
		add("HTTP_ADDR must not be empty")
	}
	if c.TurnDeadline < time.Second || c.TurnDeadline > 5*time.Minute {
		add("TURN_DEADLINE must be between 1s and 5m, got %s", c.TurnDeadline)
	}
	if err := validateURL(c.TMSBaseURL, true); err != nil {
		add("TMS_BASE_URL: %v", err)
	}
	if c.PublicBaseURL != "" {
		if err := validateURL(c.PublicBaseURL, false); err != nil {
			add("PUBLIC_BASE_URL: %v", err)
		}
	}
	if c.TMSRPM < 1 || c.TMSRPM > 30 {
		add("TMS_RPM must be between 1 and 30 (sandbox limit is 30/min/key), got %d", c.TMSRPM)
	}
	switch c.LLMMode {
	case LLMModeOff, LLMModeFallback, LLMModeAlways:
	default:
		add("LLM_MODE must be off|fallback|always, got %q", c.LLMMode)
	}
	errs = append(errs, c.validateLLM()...)
	if c.ReminderDelay <= 0 {
		add("REMINDER_DELAY must be positive")
	}
	if c.HandoffDelay <= 0 {
		add("HANDOFF_DELAY must be positive")
	}
	if c.ReminderDelay > 0 && c.HandoffDelay > 0 && c.HandoffDelay <= c.ReminderDelay {
		add("HANDOFF_DELAY (%s) must be greater than REMINDER_DELAY (%s)", c.HandoffDelay, c.ReminderDelay)
	}
	if len(c.AppSecret) < 32 {
		add("APP_SECRET must be at least 32 characters")
	}
	switch c.Chaos {
	case "off", "on":
	default:
		add("CHAOS must be off|on, got %q", c.Chaos)
	}
	switch strings.ToLower(strings.TrimSpace(c.OptOutScope)) {
	case "phone", "shipment":
	default:
		add("OPTOUT_SCOPE must be phone|shipment, got %q", c.OptOutScope)
	}
	if _, err := ParseOpsUsers(c.OpsUsers); err != nil {
		add("%v", err)
	}
	if c.MsgCostINR < 0 || c.MsgCostINR > 100 {
		add("MSG_COST_INR must be between 0 and 100, got %v", c.MsgCostINR)
	}
	if c.USDToINR <= 0 || c.USDToINR > 1000 {
		add("USD_INR must be above 0 and at most 1000, got %v", c.USDToINR)
	}
	if c.RTOCostINR < 0 || c.RTOCostINR > 100000 {
		add("RTO_COST_INR must be between 0 and 100000, got %v", c.RTOCostINR)
	}
	errs = append(errs, c.validateJobs()...)
	if len(errs) > 0 {
		return fmt.Errorf("config: %w", errors.Join(errs...))
	}
	return nil
}

// LLMEnabled reports whether any LLM calls may be made.
func (c *Config) LLMEnabled() bool {
	return c.LLMMode != LLMModeOff && c.LLMProvider != ""
}

// Warnings returns non-fatal configuration notes worth logging at startup.
func (c *Config) Warnings() []string {
	var w []string
	if c.LLMMode != LLMModeOff && c.LLMProvider == "" {
		w = append(w, "LLM_MODE="+c.LLMMode+" but LLM_PROVIDER is empty: running rules-only")
	}
	w = append(w, c.llmWarnings()...)
	if c.TMSAPIKey == "" {
		w = append(w, "TMS_API_KEY is empty: background polling disabled (eval hooks still work with per-request keys)")
	}
	if c.EvalHooks {
		w = append(w, "EVAL_HOOKS=true: /api/eval/* is exposed")
	}
	if strings.TrimSpace(c.OpsUsers) == "" {
		w = append(w, "OPS_USERS is empty: nobody can log in to the ops console")
	}
	return w
}

// describeEnvError rewrites env parse errors to name the variable
// (TURN_DEADLINE) rather than the Go field (TurnDeadline).
func describeEnvError(err error) error {
	var agg env.AggregateError
	if !errors.As(err, &agg) {
		return err
	}
	out := make([]error, 0, len(agg.Errors))
	for _, e := range agg.Errors {
		var pe env.ParseError
		if errors.As(e, &pe) {
			if f, ok := reflect.TypeFor[Config]().FieldByName(pe.Name); ok {
				key, _, _ := strings.Cut(f.Tag.Get("env"), ",")
				out = append(out, fmt.Errorf("%s: %w", key, pe.Err))
				continue
			}
		}
		out = append(out, e)
	}
	return errors.Join(out...)
}

func validateURL(raw string, required bool) error {
	if raw == "" {
		if required {
			return errors.New("must not be empty")
		}
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("scheme must be http or https, got %q", u.Scheme)
	}
	if u.Host == "" {
		return errors.New("missing host")
	}
	return nil
}

// ContactWindow is a daily time-of-day window, e.g. 08:00-21:00. A window
// whose end is before its start wraps past midnight.
type ContactWindow struct {
	Start time.Duration // offset from midnight
	End   time.Duration // offset from midnight
}

// UnmarshalText parses "HH:MM-HH:MM".
func (w *ContactWindow) UnmarshalText(b []byte) error {
	startS, endS, ok := strings.Cut(strings.TrimSpace(string(b)), "-")
	if !ok {
		return fmt.Errorf("contact window %q: want HH:MM-HH:MM", b)
	}
	start, err := parseClock(startS)
	if err != nil {
		return fmt.Errorf("contact window start: %w", err)
	}
	end, err := parseClock(endS)
	if err != nil {
		return fmt.Errorf("contact window end: %w", err)
	}
	if start == end {
		return fmt.Errorf("contact window %q: start equals end", b)
	}
	w.Start, w.End = start, end
	return nil
}

// String renders the window back as "HH:MM-HH:MM".
func (w ContactWindow) String() string {
	f := func(d time.Duration) string {
		return fmt.Sprintf("%02d:%02d", int(d.Hours()), int(d.Minutes())%60)
	}
	return f(w.Start) + "-" + f(w.End)
}

// Contains reports whether t's wall-clock time (in t's own location; convert
// to clock.IST first) falls inside the window. Start is inclusive, end exclusive.
func (w ContactWindow) Contains(t time.Time) bool {
	tod := time.Duration(t.Hour())*time.Hour + time.Duration(t.Minute())*time.Minute +
		time.Duration(t.Second())*time.Second
	if w.Start < w.End {
		return tod >= w.Start && tod < w.End
	}
	return tod >= w.Start || tod < w.End
}

func parseClock(s string) (time.Duration, error) {
	t, err := time.Parse("15:04", strings.TrimSpace(s))
	if err != nil {
		return 0, fmt.Errorf("%q: want HH:MM", s)
	}
	return time.Duration(t.Hour())*time.Hour + time.Duration(t.Minute())*time.Minute, nil
}
