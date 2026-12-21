package tmsfake

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strconv"
	"sync"
	"time"
)

// FaultKind is one injected fault.
type FaultKind int

const (
	// FaultNone passes the request through.
	FaultNone FaultKind = iota
	// Fault500 answers 500 BEFORE the request reaches the handler (nothing applied).
	Fault500
	// FaultLost runs the handler (the write IS applied) and then drops the
	// response: the connection is hijacked and closed, or a 504 is sent
	// (Faults.LostMode).
	FaultLost
	// Fault429 answers 429 with Retry-After (nothing applied).
	Fault429
)

func (k FaultKind) String() string {
	switch k {
	case FaultNone:
		return "none"
	case Fault500:
		return "500"
	case FaultLost:
		return "lost"
	case Fault429:
		return "429"
	}
	return fmt.Sprintf("FaultKind(%d)", int(k))
}

// LostMode selects how a lost response looks to the client.
type LostMode int

const (
	// LostHijack closes the TCP connection with no response (falls back to
	// 504 when the ResponseWriter cannot be hijacked, e.g. HTTP/2).
	LostHijack LostMode = iota
	// Lost504 answers 504 after applying.
	Lost504
)

// Faults is the probabilistic fault configuration. Probabilities are drawn
// from one uniform roll per eligible request: [0,P429) → 429,
// [P429,P429+P500) → 500, then PLostResponse → lost.
type Faults struct {
	P500          float64
	PLostResponse float64
	P429          float64
	LostMode      LostMode
	Latency       time.Duration // added before every eligible request
	RetryAfter    time.Duration // Retry-After on injected 429s (default 1s)
	WritesOnly    bool          // only POSTs are eligible
	// Seed, when non-zero, reseeds the RNG on Set for reproducible runs.
	Seed uint64
}

// ChaosStats counts what was injected.
type ChaosStats struct {
	Requests, Eligible, Injected500, InjectedLost, Injected429 uint64
}

// Chaos injects faults in front of any handler. Concurrency-safe; faults
// can be changed at runtime (the live Chaos switch).
type Chaos struct {
	mu     sync.Mutex
	faults Faults
	rng    *rand.Rand
	script []FaultKind
	stats  ChaosStats
	// Exempt requests are never faulted (default: tenant creation).
	Exempt func(*http.Request) bool
}

// NewChaos returns an injector with the given faults.
func NewChaos(f Faults) *Chaos {
	c := &Chaos{Exempt: func(r *http.Request) bool {
		return r.Method == http.MethodPost && r.URL.Path == "/v1/sandbox/tenants"
	}}
	c.Set(f)
	return c
}

// Set replaces the fault configuration.
func (c *Chaos) Set(f Faults) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rng == nil || f.Seed != 0 {
		seed := f.Seed
		if seed == 0 {
			seed = uint64(time.Now().UnixNano())
		}
		c.rng = rand.New(rand.NewPCG(seed, seed^0xda3e39cb94b95bdb)) //nolint:gosec // fault schedule, not security
	}
	c.faults = f
}

// Get returns the current fault configuration.
func (c *Chaos) Get() Faults {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.faults
}

// Enqueue scripts the next eligible requests' faults, in order, ahead of
// the probabilistic ones. FaultNone entries let a request through.
func (c *Chaos) Enqueue(kinds ...FaultKind) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.script = append(c.script, kinds...)
}

// ClearScript drops any scripted faults not yet consumed.
func (c *Chaos) ClearScript() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.script = nil
}

// Stats returns injection counters.
func (c *Chaos) Stats() ChaosStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats
}

func (c *Chaos) pick(r *http.Request) (FaultKind, Faults) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stats.Requests++
	f := c.faults
	if (c.Exempt != nil && c.Exempt(r)) || (f.WritesOnly && r.Method != http.MethodPost) {
		return FaultNone, Faults{}
	}
	c.stats.Eligible++
	k := FaultNone
	if len(c.script) > 0 {
		k, c.script = c.script[0], c.script[1:]
	} else if f.P429+f.P500+f.PLostResponse > 0 {
		x := c.rng.Float64()
		switch {
		case x < f.P429:
			k = Fault429
		case x < f.P429+f.P500:
			k = Fault500
		case x < f.P429+f.P500+f.PLostResponse:
			k = FaultLost
		}
	}
	switch k {
	case Fault500:
		c.stats.Injected500++
	case FaultLost:
		c.stats.InjectedLost++
	case Fault429:
		c.stats.Injected429++
	}
	return k, f
}

// Wrap returns h with fault injection in front of it.
func (c *Chaos) Wrap(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		kind, f := c.pick(r)
		if f.Latency > 0 {
			t := time.NewTimer(f.Latency)
			select {
			case <-t.C:
			case <-r.Context().Done():
				t.Stop()
				return
			}
		}
		switch kind {
		case Fault429:
			ra := f.RetryAfter
			if ra <= 0 {
				ra = time.Second
			}
			// The sandbox sends whole seconds; sub-second values (tests) are
			// sent as a decimal, which tms.Client also accepts.
			v := strconv.Itoa(int((ra + time.Second - 1) / time.Second))
			if ra < time.Second {
				v = strconv.FormatFloat(ra.Seconds(), 'f', -1, 64)
			}
			w.Header().Set("Retry-After", v)
			writeError(w, http.StatusTooManyRequests, "RATE_LIMITED", "Too many requests")
		case Fault500:
			writeError(w, http.StatusInternalServerError, "INTERNAL", "Injected failure")
		case FaultLost:
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, r) // applied
			if f.LostMode == LostHijack {
				if hj, ok := w.(http.Hijacker); ok {
					if conn, _, err := hj.Hijack(); err == nil {
						_ = conn.Close()
						return
					}
				}
			}
			writeError(w, http.StatusGatewayTimeout, "GATEWAY_TIMEOUT", "Upstream timed out")
		default:
			h.ServeHTTP(w, r)
		}
	})
}

// NewChaosProxy returns a reverse proxy to target (e.g. the real sandbox)
// with chaos in front of it. Requests are forwarded unchanged (including
// Authorization and Idempotency-Key); a lost response is applied upstream
// and then dropped.
func NewChaosProxy(target string, chaos *Chaos) (http.Handler, error) {
	u, err := url.Parse(target)
	if err != nil {
		return nil, err
	}
	if u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("tmsfake: proxy target %q must be absolute", target)
	}
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(u) // also sets the outbound Host
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			writeError(w, http.StatusBadGateway, "BAD_GATEWAY", "proxy: "+err.Error())
		},
	}
	return chaos.Wrap(rp), nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": msg}})
}
