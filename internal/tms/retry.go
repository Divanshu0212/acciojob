package tms

import (
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"sync"
	"syscall"
	"time"
)

// RetryPolicy controls retries. Backoff is exponential with full jitter:
// sleep = rand[0, min(Cap, Base·2^(attempt-1))), and never past the ctx
// deadline. A 429's Retry-After overrides the jitter.
type RetryPolicy struct {
	Base              time.Duration // default 500ms
	Cap               time.Duration // default 8s
	MaxAttempts       int           // total attempts including the first; default 5
	PerAttemptTimeout time.Duration // default 8s; bounded by the ctx deadline
}

// DefaultRetryPolicy is PLANNING §5.1: base 0.5s, cap 8s, 5 attempts.
func DefaultRetryPolicy() RetryPolicy {
	return RetryPolicy{Base: 500 * time.Millisecond, Cap: 8 * time.Second, MaxAttempts: 5, PerAttemptTimeout: 8 * time.Second}
}

func (p RetryPolicy) normalized() RetryPolicy {
	d := DefaultRetryPolicy()
	if p.Base <= 0 {
		p.Base = d.Base
	}
	if p.Cap <= 0 {
		p.Cap = d.Cap
	}
	if p.MaxAttempts <= 0 {
		p.MaxAttempts = d.MaxAttempts
	}
	if p.PerAttemptTimeout <= 0 {
		p.PerAttemptTimeout = d.PerAttemptTimeout
	}
	return p
}

// jitterSource is a concurrency-safe RNG for backoff.
type jitterSource struct {
	mu sync.Mutex
	r  *rand.Rand
}

func newJitterSource(seed uint64) *jitterSource {
	return &jitterSource{r: rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))} //nolint:gosec // backoff jitter, not security
}

func (j *jitterSource) int64n(n int64) int64 {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.r.Int64N(n)
}

// Backoff returns the full-jitter delay before attempt+1 (attempt is 1-based).
func (p RetryPolicy) backoff(attempt int, j *jitterSource) time.Duration {
	p = p.normalized()
	ceil := p.Base
	for i := 1; i < attempt && ceil < p.Cap; i++ {
		ceil *= 2
	}
	if ceil > p.Cap {
		ceil = p.Cap
	}
	if ceil <= 0 {
		return 0
	}
	return time.Duration(j.int64n(int64(ceil)))
}

// sleepCtx sleeps for d unless ctx ends first. It refuses (returns false
// immediately) when d would run past the ctx deadline, so a deadline-bound
// call gives up early instead of sleeping and then failing.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	if dl, ok := ctx.Deadline(); ok && time.Now().Add(d).After(dl) {
		return false
	}
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// outcome classifies one attempt.
type outcome int

const (
	outcomeOK          outcome = iota
	outcomeDefinitive          // 4xx: never retry, nothing applied
	outcomeRetrySafe           // provably not applied (429, dial failure): retry
	outcomeRetryUnsure         // maybe applied (5xx, timeout, reset, lost body): retry with same key
	outcomeFatal               // caller ctx ended / local problem: stop
)

func classifyStatus(status int) outcome {
	switch {
	case status >= 200 && status < 300:
		return outcomeOK
	case status == 429:
		return outcomeRetrySafe
	case status >= 500:
		return outcomeRetryUnsure
	default:
		return outcomeDefinitive
	}
}

// classifyNetErr classifies a transport error. Dial failures mean the
// request never left, everything else (timeout, reset, EOF mid-response)
// leaves the outcome of a write unknown.
func classifyNetErr(err error) outcome {
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "dial" {
		return outcomeRetrySafe
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return outcomeRetrySafe
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return outcomeRetrySafe
	}
	if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) || errors.Is(err, syscall.ECONNRESET) {
		return outcomeRetryUnsure
	}
	return outcomeRetryUnsure
}
