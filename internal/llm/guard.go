package llm

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/time/rate"

	"github.com/Divanshu0212/acciojob/internal/safety"
)

// GuardConfig tunes the Guard. Zero values take the defaults noted.
type GuardConfig struct {
	// Timeout bounds one whole call including the retry (default 6s). The
	// caller's context deadline always wins if it is earlier.
	Timeout time.Duration
	// MaxConcurrent limits in-flight provider calls per process (default 4).
	MaxConcurrent int
	// RPM is the token-bucket rate for free tiers; 0 = unlimited.
	RPM int
	// Burst for the token bucket (default min(RPM, 3)).
	Burst int
	// RetryBackoff before the single retry (default 300ms). A Retry-After
	// header raises it up to MaxRetryWait (default 1.5s); if the wait would
	// not fit in the deadline, no retry is made.
	RetryBackoff time.Duration
	MaxRetryWait time.Duration
	// ReplyMaxRunes rejects longer replies (default 320 runes).
	ReplyMaxRunes int
}

func (c GuardConfig) withDefaults() GuardConfig {
	if c.Timeout <= 0 {
		c.Timeout = 6 * time.Second
	}
	if c.MaxConcurrent <= 0 {
		c.MaxConcurrent = 4
	}
	if c.Burst <= 0 {
		c.Burst = min(max(c.RPM, 1), 3)
	}
	if c.RetryBackoff <= 0 {
		c.RetryBackoff = 300 * time.Millisecond
	}
	if c.MaxRetryWait <= 0 {
		c.MaxRetryWait = 1500 * time.Millisecond
	}
	if c.ReplyMaxRunes <= 0 {
		c.ReplyMaxRunes = 320
	}
	return c
}

// Guard wraps a Provider with: outgoing-PII refusal, a total timeout, a
// concurrency limit, a free-tier token bucket, one retry on 429/5xx, and
// reply post-processing (promise guard, no links, length cap).
type Guard struct {
	next Provider
	cfg  GuardConfig
	sem  chan struct{}
	lim  *rate.Limiter // nil = unlimited
}

// NewGuard wraps next.
func NewGuard(next Provider, cfg GuardConfig) *Guard {
	cfg = cfg.withDefaults()
	g := &Guard{next: next, cfg: cfg, sem: make(chan struct{}, cfg.MaxConcurrent)}
	if cfg.RPM > 0 {
		g.lim = rate.NewLimiter(rate.Every(time.Minute/time.Duration(cfg.RPM)), cfg.Burst)
	}
	return g
}

// Name implements Provider.
func (g *Guard) Name() string { return g.next.Name() }

// Model implements Provider.
func (g *Guard) Model() string { return g.next.Model() }

// KeyStats implements StatsProvider (nil when the provider has no key pool).
func (g *Guard) KeyStats() []KeyStat { return KeyStatsOf(g.next) }

// selfRetrier is implemented by providers that retry internally (key
// rotation, provider failover).
type selfRetrier interface{ selfRetrying() bool }

// Extract implements Provider.
func (g *Guard) Extract(ctx context.Context, req ExtractRequest) (ExtractResponse, error) {
	return guarded(g, ctx, req.Prompt(), func(ctx context.Context) (ExtractResponse, error) {
		return g.next.Extract(ctx, req)
	})
}

// Reply implements Provider. A reply that fails the promise guard, contains
// a link or is too long is returned together with ErrUnsafeReply: never
// send it; use a template.
func (g *Guard) Reply(ctx context.Context, req ReplyRequest) (ReplyResponse, error) {
	resp, err := guarded(g, ctx, req.Prompt(), func(ctx context.Context) (ReplyResponse, error) {
		return g.next.Reply(ctx, req)
	})
	if err != nil {
		return resp, err
	}
	resp.Text = strings.Trim(strings.TrimSpace(resp.Text), "\"“”")
	if why := g.unsafeReply(resp.Text, string(req.Language)); why != "" {
		return resp, fmt.Errorf("%w: %s", ErrUnsafeReply, why)
	}
	return resp, nil
}

// Summarize implements Provider. An unsafe suggested reply is dropped
// (SuggestedReplyBlocked) rather than failing the whole summary.
func (g *Guard) Summarize(ctx context.Context, req SummaryRequest) (SummaryResponse, error) {
	resp, err := guarded(g, ctx, req.Prompt(), func(ctx context.Context) (SummaryResponse, error) {
		return g.next.Summarize(ctx, req)
	})
	if err != nil {
		return resp, err
	}
	if g.unsafeReply(resp.SuggestedReply, string(req.Language)) != "" {
		resp.SuggestedReply = ""
		resp.SuggestedReplyBlocked = true
	}
	return resp, nil
}

var linkRe = regexp.MustCompile(`(?i)\bhttps?://|\bwww\.|\b[a-z0-9-]+\.(?:com|in|net|org|io|ly|app|link)\b`)

// unsafeReply returns a reason when text must not be sent.
func (g *Guard) unsafeReply(text, lang string) string {
	if strings.TrimSpace(text) == "" {
		return "empty"
	}
	if v := safety.CheckOutgoing(safety.Outgoing{Text: text, Lang: lang}); v.Blocked {
		return "promise guard: " + strings.Join(v.Hits, ", ")
	}
	if linkRe.MatchString(text) {
		return "contains a link"
	}
	if n := utf8.RuneCountInString(text); n > g.cfg.ReplyMaxRunes {
		return fmt.Sprintf("too long (%d runes)", n)
	}
	if blockedPII(text) != nil {
		return "contains PII pattern"
	}
	return ""
}

// piiKinds are refused in outgoing prompts. Names and house numbers are
// the vault's job (they cannot be detected without the seed); these
// regex-detectable kinds must never reach a provider.
var piiKinds = map[safety.Kind]bool{
	safety.KindPhone: true, safety.KindEmail: true, safety.KindUPI: true, safety.KindID: true,
}

// blockedPII lists the PII kinds found in s (never the values).
func blockedPII(s string) []string {
	seen := map[string]bool{}
	for _, f := range safety.Detect(s) {
		if piiKinds[f.Kind] {
			seen[string(f.Kind)] = true
		}
	}
	if len(seen) == 0 {
		return nil
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// CheckPrompt returns ErrPIIInPrompt (naming kinds, not values) when the
// prompt contains phone / email / UPI / Aadhaar-PAN patterns.
func CheckPrompt(prompt string) error {
	if kinds := blockedPII(prompt); kinds != nil {
		return fmt.Errorf("%w: %s", ErrPIIInPrompt, strings.Join(kinds, ","))
	}
	return nil
}

// guarded runs fn under the guard's policies.
func guarded[T any](g *Guard, ctx context.Context, prompt string, fn func(context.Context) (T, error)) (T, error) {
	var zero T
	if err := CheckPrompt(prompt); err != nil {
		return zero, err
	}
	ctx, cancel := context.WithTimeout(ctx, g.cfg.Timeout)
	defer cancel()

	select {
	case g.sem <- struct{}{}:
		defer func() { <-g.sem }()
	case <-ctx.Done():
		return zero, fmt.Errorf("llm: waiting for a concurrency slot: %w", ctx.Err())
	}

	var (
		res T
		err error
	)
	attempts := 2
	if sr, ok := g.next.(selfRetrier); ok && sr.selfRetrying() {
		// Pooled providers / chains already retry on another key or
		// provider; a second round would only hit cooling keys.
		attempts = 1
	}
	for attempt := 0; attempt < attempts; attempt++ {
		if g.lim != nil {
			if werr := g.lim.Wait(ctx); werr != nil {
				if err != nil { // a retry could not get a token: report the original failure
					return res, err
				}
				return zero, fmt.Errorf("%w: %v", ErrRateLimited, werr)
			}
		}
		res, err = fn(ctx)
		if err == nil || attempt == attempts-1 || !IsRetryable(err) {
			return res, err
		}
		wait := g.cfg.RetryBackoff
		var pe *ProviderError
		if errors.As(err, &pe) && pe.RetryAfter > wait {
			wait = min(pe.RetryAfter, g.cfg.MaxRetryWait)
		}
		if dl, ok := ctx.Deadline(); ok && time.Until(dl) < wait+100*time.Millisecond {
			return res, err // no time left for a useful retry
		}
		t := time.NewTimer(wait)
		select {
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			return res, err
		}
	}
	return res, err
}

var _ Provider = (*Guard)(nil)
