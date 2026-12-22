// Package chaos is the live Chaos switch (docs/PLANNING.md §7.1): an
// http.RoundTripper that sits between the TMS client and the network and
// injects faults with the same semantics as the test fake
// (internal/tms/tmsfake):
//
//	p429            answer 429 + Retry-After: 1 without sending (nothing applied)
//	p500            answer 500 without sending (nothing applied)
//	p_lost_response send the request (the TMS APPLIES it), discard the
//	                response and return a timeout-like transport error
//	latency_ms      added before every eligible request
//
// One uniform roll per request picks the fault: [0,p429) → 429,
// [p429,p429+p500) → 500, then p_lost_response → lost. Faults are changed
// at runtime from the ops console (POST /api/ops/settings/chaos) and
// persisted in app_settings; the transport is off by default.
//
// Graded eval traffic is never faulted by default: requests whose context
// carries the eval marker (WithEval, set by the eval hooks and the engine
// for eval-channel conversations) pass straight through unless
// CHAOS_INCLUDE_EVAL=true (Transport.SetIncludeEval).
package chaos

import (
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Divanshu0212/acciojob/internal/store"
)

// Faults is the runtime configuration (the contract's Chaos).
type Faults struct {
	Enabled       bool
	P500          float64
	PLostResponse float64
	P429          float64
	Latency       time.Duration
}

// FromSettings converts the persisted settings.
func FromSettings(c store.ChaosSettings) Faults {
	return Faults{Enabled: c.Enabled, P500: c.P500, PLostResponse: c.PLostResponse, P429: c.P429,
		Latency: time.Duration(c.LatencyMS) * time.Millisecond}
}

// Settings converts back to the persisted/contract shape.
func (f Faults) Settings() store.ChaosSettings {
	return store.ChaosSettings{Enabled: f.Enabled, P500: f.P500, PLostResponse: f.PLostResponse, P429: f.P429,
		LatencyMS: int(f.Latency / time.Millisecond)}
}

// Validate clamps nothing: it rejects out-of-range values.
func Validate(c store.ChaosSettings) error {
	for _, p := range []float64{c.P500, c.PLostResponse, c.P429} {
		if p < 0 || p > 1 || p != p { //nolint:gocritic // p != p is the NaN check
			return errors.New("probabilities must be between 0 and 1")
		}
	}
	if c.P500+c.PLostResponse+c.P429 > 1.0000001 {
		return errors.New("p500 + p_lost_response + p429 must not exceed 1")
	}
	if c.LatencyMS < 0 || c.LatencyMS > 10000 {
		return errors.New("latency_ms must be between 0 and 10000")
	}
	return nil
}

// Stats counts what the transport injected.
type Stats struct {
	Requests, Injected500, InjectedLost, Injected429 uint64
	// SkippedEval: requests passed through untouched because they served
	// an eval conversation (chaos enabled, CHAOS_INCLUDE_EVAL=false).
	SkippedEval uint64
}

// ErrLostResponse is returned (wrapped in a timeout net-style error) when a
// response was deliberately dropped after the request reached the TMS.
var ErrLostResponse = errors.New("chaos: response lost after the request was sent (injected)")

// lostError looks like a read timeout to callers (net.Error).
type lostError struct{}

func (lostError) Error() string   { return ErrLostResponse.Error() }
func (lostError) Timeout() bool   { return true }
func (lostError) Temporary() bool { return true }
func (lostError) Unwrap() error   { return ErrLostResponse }

type evalKey struct{}

// WithEval marks ctx as serving a graded eval conversation. The chaos
// transport skips such requests unless eval traffic is included.
func WithEval(ctx context.Context) context.Context {
	if IsEval(ctx) {
		return ctx
	}
	return context.WithValue(ctx, evalKey{}, true)
}

// IsEval reports whether ctx carries the eval marker.
func IsEval(ctx context.Context) bool {
	v, _ := ctx.Value(evalKey{}).(bool)
	return v
}

// Transport injects faults in front of Base. Safe for concurrent use.
type Transport struct {
	Base http.RoundTripper
	// Exempt requests are never faulted (default: sandbox tenant creation).
	Exempt func(*http.Request) bool

	mu          sync.Mutex
	faults      Faults
	includeEval bool
	rng         *rand.Rand

	requests, i500, iLost, i429, skippedEval atomic.Uint64
}

// SetIncludeEval lets faults hit eval-marked requests too
// (CHAOS_INCLUDE_EVAL=true). Default false: eval traffic is never faulted.
func (t *Transport) SetIncludeEval(on bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.includeEval = on
}

// New returns a disabled transport over base (nil = http.DefaultTransport).
func New(base http.RoundTripper) *Transport {
	if base == nil {
		base = http.DefaultTransport
	}
	seed := uint64(time.Now().UnixNano())
	return &Transport{
		Base: base,
		Exempt: func(r *http.Request) bool {
			return r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/v1/sandbox/tenants")
		},
		rng: rand.New(rand.NewPCG(seed, seed^0x5bd1e995)), //nolint:gosec // fault schedule, not security
	}
}

// Set replaces the fault configuration.
func (t *Transport) Set(f Faults) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.faults = f
}

// Get returns the current configuration.
func (t *Transport) Get() Faults {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.faults
}

// Seed makes the fault schedule reproducible (tests).
func (t *Transport) Seed(seed uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.rng = rand.New(rand.NewPCG(seed, seed^0x5bd1e995)) //nolint:gosec // fault schedule, not security
}

// Stats returns injection counters.
func (t *Transport) Stats() Stats {
	return Stats{Requests: t.requests.Load(), Injected500: t.i500.Load(), InjectedLost: t.iLost.Load(), Injected429: t.i429.Load(),
		SkippedEval: t.skippedEval.Load()}
}

type kind int

const (
	none kind = iota
	k500
	kLost
	k429
)

func (t *Transport) pick(r *http.Request) (kind, time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	f := t.faults
	if !f.Enabled || (t.Exempt != nil && t.Exempt(r)) {
		return none, 0
	}
	if !t.includeEval && IsEval(r.Context()) {
		t.skippedEval.Add(1)
		return none, 0
	}
	x := t.rng.Float64()
	switch {
	case x < f.P429:
		return k429, f.Latency
	case x < f.P429+f.P500:
		return k500, f.Latency
	case x < f.P429+f.P500+f.PLostResponse:
		return kLost, f.Latency
	}
	return none, f.Latency
}

// RoundTrip implements http.RoundTripper.
func (t *Transport) RoundTrip(r *http.Request) (*http.Response, error) {
	t.requests.Add(1)
	k, latency := t.pick(r)
	if latency > 0 {
		if err := sleep(r.Context(), latency); err != nil {
			closeBody(r)
			return nil, err
		}
	}
	switch k {
	case k429:
		t.i429.Add(1)
		closeBody(r)
		return synthetic(r, http.StatusTooManyRequests, "RATE_LIMITED", "Too many requests (injected)", "1"), nil
	case k500:
		t.i500.Add(1)
		closeBody(r)
		return synthetic(r, http.StatusInternalServerError, "INTERNAL", "Injected failure", ""), nil
	case kLost:
		t.iLost.Add(1)
		resp, err := t.Base.RoundTrip(r) // the TMS applies the request
		if err != nil {
			return nil, err
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		return nil, lostError{}
	}
	return t.Base.RoundTrip(r)
}

func sleep(ctx context.Context, d time.Duration) error {
	tm := time.NewTimer(d)
	defer tm.Stop()
	select {
	case <-tm.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func closeBody(r *http.Request) {
	if r.Body != nil {
		_ = r.Body.Close()
	}
}

func synthetic(r *http.Request, status int, code, msg, retryAfter string) *http.Response {
	body := `{"error":{"code":"` + code + `","message":"` + msg + `"}}`
	h := http.Header{"Content-Type": []string{"application/json"}}
	if retryAfter != "" {
		h.Set("Retry-After", retryAfter)
	}
	return &http.Response{
		Status: http.StatusText(status), StatusCode: status, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: h, Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body)), Request: r,
	}
}

// Controller applies and persists chaos settings.
type Controller struct {
	T  *Transport
	St *store.Store
}

// Load applies the persisted settings (call at startup). forceOn enables
// chaos (CHAOS=on); with no stored probabilities it uses a demo mix.
func (c *Controller) Load(ctx context.Context, forceOn bool) (store.ChaosSettings, error) {
	s, err := store.GetSettings(ctx, c.St.Pool)
	if err != nil {
		return store.ChaosSettings{}, err
	}
	cs := s.Chaos
	if forceOn {
		cs.Enabled = true
		if cs.P500+cs.PLostResponse+cs.P429 == 0 {
			cs.P500, cs.PLostResponse, cs.P429 = 0.1, 0.2, 0.05
		}
	}
	c.T.Set(FromSettings(cs))
	return cs, nil
}

// Apply validates, persists and applies new chaos settings.
func (c *Controller) Apply(ctx context.Context, cs store.ChaosSettings, by string, now time.Time) (store.Settings, error) {
	if err := Validate(cs); err != nil {
		return store.Settings{}, err
	}
	s, err := store.UpdateSettings(ctx, c.St, by, now, func(s *store.Settings) error {
		s.Chaos = cs
		return nil
	})
	if err != nil {
		return store.Settings{}, err
	}
	c.T.Set(FromSettings(cs))
	return s, nil
}
