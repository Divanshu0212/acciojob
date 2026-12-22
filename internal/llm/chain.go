package llm

import (
	"context"
	"errors"
	"strings"
	"time"
)

// ChainConfig tunes a Chain.
type ChainConfig struct {
	// AttemptShare is the fraction of the remaining deadline that a
	// provider other than the last may use (default 0.6), so a provider that
	// times out still leaves time to fail over.
	AttemptShare float64
}

// Chain is a failover Provider: it tries its providers in order (e.g.
// gemini → groq). A provider that fails with ErrRateLimited (no usable
// key), a 429 / 5xx / transport error, a rejected key or a timeout passes
// the call to the next one. Any other error (bad JSON, refusal, truncation,
// PII refusal) is returned as is: another provider would not fix it.
//
// The response is the answering provider's own, so Provider / Model (and
// thus llm_calls rows and the Decision Trace) name the provider that
// actually answered. Usage sums every attempt (latency includes the
// failed ones).
type Chain struct {
	ps    []Provider
	share float64
}

// NewChain builds a chain over ps (at least one).
func NewChain(cfg ChainConfig, ps ...Provider) *Chain {
	if cfg.AttemptShare <= 0 || cfg.AttemptShare >= 1 {
		cfg.AttemptShare = 0.6
	}
	return &Chain{ps: ps, share: cfg.AttemptShare}
}

// Providers returns the chain members in order.
func (c *Chain) Providers() []Provider { return append([]Provider(nil), c.ps...) }

// Name implements Provider: the member names joined by commas
// ("gemini,groq"), as in LLM_PROVIDER.
func (c *Chain) Name() string {
	names := make([]string, len(c.ps))
	for i, p := range c.ps {
		names[i] = p.Name()
	}
	return strings.Join(names, ",")
}

// Model implements Provider: the first member's model.
func (c *Chain) Model() string {
	if len(c.ps) == 0 {
		return ""
	}
	return c.ps[0].Model()
}

// KeyStats implements StatsProvider: every member's keys, in chain order.
func (c *Chain) KeyStats() []KeyStat {
	var out []KeyStat
	for _, p := range c.ps {
		out = append(out, KeyStatsOf(p)...)
	}
	return out
}

func (c *Chain) selfRetrying() bool { return true }

// Extract implements Provider.
func (c *Chain) Extract(ctx context.Context, req ExtractRequest) (ExtractResponse, error) {
	return runChain(ctx, c, func(ctx context.Context, p Provider) (ExtractResponse, error) {
		return p.Extract(ctx, req)
	}, func(r *ExtractResponse) *Usage { return &r.Usage })
}

// Reply implements Provider.
func (c *Chain) Reply(ctx context.Context, req ReplyRequest) (ReplyResponse, error) {
	return runChain(ctx, c, func(ctx context.Context, p Provider) (ReplyResponse, error) {
		return p.Reply(ctx, req)
	}, func(r *ReplyResponse) *Usage { return &r.Usage })
}

// Summarize implements Provider.
func (c *Chain) Summarize(ctx context.Context, req SummaryRequest) (SummaryResponse, error) {
	return runChain(ctx, c, func(ctx context.Context, p Provider) (SummaryResponse, error) {
		return p.Summarize(ctx, req)
	}, func(r *SummaryResponse) *Usage { return &r.Usage })
}

func runChain[T any](ctx context.Context, c *Chain, fn func(context.Context, Provider) (T, error), usage func(*T) *Usage) (T, error) {
	var (
		res   T
		prior Usage
		errs  []providerAttempt
	)
	if len(c.ps) == 0 {
		return res, ErrDisabled
	}
	for i, p := range c.ps {
		last := i == len(c.ps)-1
		actx, cancel := c.attemptCtx(ctx, last)
		r, err := fn(actx, p)
		cancel()
		if err == nil || last || !shouldFailover(ctx, err) {
			u := usage(&r)
			*u = prior.Add(*u)
			if err != nil && len(errs) > 0 {
				err = &ChainError{Attempts: append(errs, providerAttempt{p.Name(), err})}
			}
			return r, err
		}
		prior = prior.Add(*usage(&r))
		errs = append(errs, providerAttempt{p.Name(), err})
	}
	return res, ErrDisabled // unreachable
}

// attemptCtx bounds a non-last attempt to a share of the remaining time.
func (c *Chain) attemptCtx(ctx context.Context, last bool) (context.Context, context.CancelFunc) {
	if dl, ok := ctx.Deadline(); ok && !last {
		if rem := time.Until(dl); rem > 0 {
			return context.WithTimeout(ctx, time.Duration(float64(rem)*c.share))
		}
	}
	return context.WithCancel(ctx)
}

// shouldFailover: the failure is about capacity/availability, not content,
// and the caller's own deadline has not passed.
func shouldFailover(parent context.Context, err error) bool {
	if parent.Err() != nil {
		return false
	}
	if errors.Is(err, ErrRateLimited) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var pe *ProviderError
	if errors.As(err, &pe) {
		return pe.Retryable || pe.InvalidKey || pe.StatusCode == 401 || pe.StatusCode == 403
	}
	return false
}

type providerAttempt struct {
	provider string
	err      error
}

// ChainError is returned when every provider of a Chain failed. Unwrap
// gives the most telling failure: the last error from a provider that was
// actually called (*ProviderError), else the last error.
type ChainError struct {
	Attempts []providerAttempt
}

func (e *ChainError) Error() string {
	parts := make([]string, len(e.Attempts))
	for i, a := range e.Attempts {
		parts[i] = a.provider + ": " + a.err.Error()
	}
	return "llm: every provider failed: " + strings.Join(parts, "; ")
}

func (e *ChainError) Unwrap() error {
	for i := len(e.Attempts) - 1; i >= 0; i-- {
		var pe *ProviderError
		if errors.As(e.Attempts[i].err, &pe) {
			return e.Attempts[i].err
		}
	}
	return e.Attempts[len(e.Attempts)-1].err
}

var (
	_ Provider      = (*Chain)(nil)
	_ StatsProvider = (*Chain)(nil)
)
