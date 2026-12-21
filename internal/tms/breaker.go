package tms

import (
	"errors"
	"time"

	"github.com/sony/gobreaker/v2"
)

// BreakerSettings configure the per-key circuit breaker.
type BreakerSettings struct {
	ConsecutiveFailures uint32        // trips after this many; default 5
	OpenFor             time.Duration // default 30s
}

// BreakerState is the breaker state as a string: "closed", "half-open", "open".
type BreakerState string

const (
	BreakerClosed   BreakerState = "closed"
	BreakerHalfOpen BreakerState = "half-open"
	BreakerOpen     BreakerState = "open"
)

type breaker struct {
	cb *gobreaker.CircuitBreaker[*attemptResult]
}

func newBreaker(name string, s BreakerSettings, onChange func(from, to BreakerState)) *breaker {
	if s.ConsecutiveFailures == 0 {
		s.ConsecutiveFailures = 5
	}
	if s.OpenFor <= 0 {
		s.OpenFor = 30 * time.Second
	}
	st := gobreaker.Settings{
		Name:        name,
		MaxRequests: 1,
		Timeout:     s.OpenFor,
		ReadyToTrip: func(c gobreaker.Counts) bool { return c.ConsecutiveFailures >= s.ConsecutiveFailures },
		// Only transient failures count. Validation, 401/404/409 and 429 are
		// answers from a healthy TMS; a cancelled caller says nothing about it.
		IsSuccessful: func(err error) bool {
			var be breakerFailure
			return !errors.As(err, &be)
		},
	}
	if onChange != nil {
		st.OnStateChange = func(_ string, from, to gobreaker.State) { onChange(stateOf(from), stateOf(to)) }
	}
	return &breaker{cb: gobreaker.NewCircuitBreaker[*attemptResult](st)}
}

// breakerFailure marks an attempt error as counting towards tripping.
type breakerFailure struct{ error }

func (b breakerFailure) Unwrap() error { return b.error }

func stateOf(s gobreaker.State) BreakerState {
	switch s {
	case gobreaker.StateOpen:
		return BreakerOpen
	case gobreaker.StateHalfOpen:
		return BreakerHalfOpen
	}
	return BreakerClosed
}

func (b *breaker) state() BreakerState { return stateOf(b.cb.State()) }

func (b *breaker) counts() gobreaker.Counts { return b.cb.Counts() }

// execute runs fn through the breaker. If the breaker rejects the call it
// returns ErrCircuitOpen without running fn.
func (b *breaker) execute(fn func() (*attemptResult, error)) (*attemptResult, error) {
	r, err := b.cb.Execute(fn)
	if errors.Is(err, gobreaker.ErrOpenState) || errors.Is(err, gobreaker.ErrTooManyRequests) {
		return nil, ErrCircuitOpen
	}
	return r, err
}
