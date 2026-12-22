package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

// Fake keys: tests assert these strings never leak.
const (
	fakeKeyA = "AIzaFAKE-key-AAAAAAAAAAAAAAAA"
	fakeKeyB = "AIzaFAKE-key-BBBBBBBBBBBBBBBB"
	fakeKeyC = "AIzaFAKE-key-CCCCCCCCCCCCCCCC"
	fakeKeyQ = "gsk_FAKE-groq-key-QQQQQQQQQQQQ"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{t: time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func newTestPool(clk *fakeClock, cfg KeyPoolConfig) *KeyPool {
	if cfg.Provider == "" {
		cfg.Provider = "gemini"
	}
	cfg.Now = clk.Now
	if cfg.MaxWait == 0 {
		cfg.MaxWait = 50 * time.Millisecond
	}
	return NewKeyPool(cfg)
}

func mustAcquire(t *testing.T, p *KeyPool) *Lease {
	t.Helper()
	l, err := p.Acquire(context.Background())
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	return l
}

func err429(retryAfter time.Duration) error {
	return &ProviderError{Provider: "gemini", StatusCode: 429, Retryable: true, RetryAfter: retryAfter, Err: errors.New("quota")}
}

func statOf(t *testing.T, p *KeyPool, fp string) KeyStat {
	t.Helper()
	for _, s := range p.Stats() {
		if s.FP == fp {
			return s
		}
	}
	t.Fatalf("no stat for %s", fp)
	return KeyStat{}
}

func TestKeyPoolRoundRobin(t *testing.T) {
	clk := newFakeClock()
	p := newTestPool(clk, KeyPoolConfig{Keys: []string{fakeKeyA, fakeKeyB, fakeKeyC, fakeKeyA}})
	if p.Len() != 3 {
		t.Fatalf("duplicates must be dropped: %d", p.Len())
	}
	var got []string
	for range 7 {
		l := mustAcquire(t, p)
		got = append(got, l.FP())
		p.Release(l, nil)
	}
	a, b, c := KeyFingerprint(fakeKeyA), KeyFingerprint(fakeKeyB), KeyFingerprint(fakeKeyC)
	want := []string{a, b, c, a, b, c, a}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	if s := statOf(t, p, a); s.Requests1m != 3 || s.Requests24h != 3 || s.State != KeyReady {
		t.Fatalf("stat = %+v", s)
	}
}

func TestKeyPoolCoolingKeySkippedThenRestored(t *testing.T) {
	clk := newFakeClock()
	p := newTestPool(clk, KeyPoolConfig{Keys: []string{fakeKeyA, fakeKeyB}, Cooldown: 60 * time.Second})
	a, b := KeyFingerprint(fakeKeyA), KeyFingerprint(fakeKeyB)
	l := mustAcquire(t, p)
	if l.FP() != a {
		t.Fatalf("first = %s", l.FP())
	}
	p.Release(l, err429(5*time.Second)) // Retry-After shorter than the cooldown: cooldown wins
	st := statOf(t, p, a)
	if st.State != KeyCooling || st.CooldownUntil == nil || !st.CooldownUntil.Equal(clk.Now().Add(60*time.Second)) ||
		st.LastErrorCode != "429" || st.Errors != 1 {
		t.Fatalf("after 429: %+v", st)
	}
	for range 3 {
		l := mustAcquire(t, p)
		if l.FP() != b {
			t.Fatalf("cooling key handed out: %s", l.FP())
		}
		p.Release(l, nil)
	}
	clk.Advance(61 * time.Second)
	if st := statOf(t, p, a); st.State != KeyReady || st.CooldownUntil != nil {
		t.Fatalf("after cooldown: %+v", st)
	}
	seen := map[string]bool{}
	for range 2 {
		l := mustAcquire(t, p)
		seen[l.FP()] = true
		p.Release(l, nil)
	}
	if !seen[a] || !seen[b] {
		t.Fatalf("restored key not used again: %v", seen)
	}
}

func TestKeyPoolRetryAfterLongerThanCooldownWins(t *testing.T) {
	clk := newFakeClock()
	p := newTestPool(clk, KeyPoolConfig{Keys: []string{fakeKeyA}, Cooldown: 10 * time.Second})
	l := mustAcquire(t, p)
	p.Release(l, err429(90*time.Second))
	st := statOf(t, p, l.FP())
	if !st.CooldownUntil.Equal(clk.Now().Add(90 * time.Second)) {
		t.Fatalf("cooldown_until = %v", st.CooldownUntil)
	}
}

func TestKeyPoolAllCoolingFailsFast(t *testing.T) {
	clk := newFakeClock()
	p := newTestPool(clk, KeyPoolConfig{Keys: []string{fakeKeyA, fakeKeyB}, MaxWait: 2 * time.Second})
	for range 2 {
		l := mustAcquire(t, p)
		p.Release(l, err429(0))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	_, err := p.Acquire(ctx)
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("err = %v", err)
	}
	if el := time.Since(start); el > 200*time.Millisecond {
		t.Fatalf("waited %s for a cooldown that cannot end within the budget", el)
	}
	if !strings.Contains(err.Error(), "2 cooling") {
		t.Fatalf("err = %v", err)
	}
}

func TestKeyPoolWaitsOnlyWithinBudget(t *testing.T) {
	// Real clock: RPM 1 means the next slot is ~60s away > MaxWait.
	p := NewKeyPool(KeyPoolConfig{Provider: "groq", Keys: []string{fakeKeyQ}, RPM: 1, MaxWait: 100 * time.Millisecond})
	p.Release(mustAcquire(t, p), nil)
	start := time.Now()
	if _, err := p.Acquire(context.Background()); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > 150*time.Millisecond {
		t.Fatal("waited past MaxWait")
	}
	// A short server-error rest that fits in MaxWait is waited out.
	p2 := NewKeyPool(KeyPoolConfig{Provider: "groq", Keys: []string{fakeKeyQ}, ServerErrorCooldown: 30 * time.Millisecond, MaxWait: time.Second})
	p2.Release(mustAcquire(t, p2), &ProviderError{Provider: "groq", StatusCode: 503, Retryable: true})
	if _, err := p2.Acquire(context.Background()); err != nil {
		t.Fatalf("short rest should be waited out: %v", err)
	}
}

func TestKeyPoolPerMinuteBudget(t *testing.T) {
	clk := newFakeClock()
	p := newTestPool(clk, KeyPoolConfig{Keys: []string{fakeKeyA}, RPM: 2})
	p.Release(mustAcquire(t, p), nil)
	clk.Advance(10 * time.Second)
	p.Release(mustAcquire(t, p), nil)
	if _, err := p.Acquire(context.Background()); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("3rd request within a minute: %v", err)
	}
	st := statOf(t, p, KeyFingerprint(fakeKeyA))
	if st.State != KeyCooling || st.Requests1m != 2 || !st.CooldownUntil.Equal(clk.Now().Add(50*time.Second)) {
		t.Fatalf("stat = %+v", st)
	}
	clk.Advance(51 * time.Second)
	p.Release(mustAcquire(t, p), nil)
}

func TestKeyPoolDailyQuota(t *testing.T) {
	clk := newFakeClock()
	p := newTestPool(clk, KeyPoolConfig{Keys: []string{fakeKeyA}, RPD: 3})
	for range 3 {
		p.Release(mustAcquire(t, p), nil)
		clk.Advance(5 * time.Minute)
	}
	if _, err := p.Acquire(context.Background()); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("over RPD: %v", err)
	}
	st := statOf(t, p, KeyFingerprint(fakeKeyA))
	if st.State != KeyDailyExhausted || st.Requests24h != 3 || st.Requests1m != 0 || st.CooldownUntil == nil {
		t.Fatalf("stat = %+v", st)
	}
	clk.Advance(24*time.Hour - 14*time.Minute) // only the first request leaves the rolling window
	if st := statOf(t, p, KeyFingerprint(fakeKeyA)); st.State != KeyReady || st.Requests24h != 2 {
		t.Fatalf("after window: %+v", st)
	}
	p.Release(mustAcquire(t, p), nil)

	// A provider 429 naming a per-day quota marks the key daily_exhausted.
	p2 := newTestPool(clk, KeyPoolConfig{Keys: []string{fakeKeyB}, DailyQuotaCooldown: time.Hour})
	l := mustAcquire(t, p2)
	p2.Release(l, &ProviderError{Provider: "gemini", StatusCode: 429, Retryable: true, DailyQuota: true, RetryAfter: 30 * time.Second})
	if st := statOf(t, p2, l.FP()); st.State != KeyDailyExhausted || !st.CooldownUntil.Equal(clk.Now().Add(time.Hour)) {
		t.Fatalf("provider daily 429: %+v", st)
	}
}

func TestKeyPoolInvalidKeyDisabledAndWarnedOnce(t *testing.T) {
	clk := newFakeClock()
	var logs bytes.Buffer
	p := newTestPool(clk, KeyPoolConfig{Keys: []string{fakeKeyA, fakeKeyB},
		Logger: slog.New(slog.NewJSONHandler(&logs, nil))})
	l := mustAcquire(t, p)
	p.Release(l, &ProviderError{Provider: "gemini", StatusCode: 401, Err: errors.New("bad key")})
	// A second rejection of the same key (e.g. a concurrent request) does not warn again.
	p.Release(l, &ProviderError{Provider: "gemini", StatusCode: 403, Err: errors.New("bad key")})
	if n := strings.Count(logs.String(), "disabled"); n != 1 {
		t.Fatalf("warnings = %d: %s", n, logs.String())
	}
	if !strings.Contains(logs.String(), l.FP()) {
		t.Fatal("warning must name the fingerprint")
	}
	clk.Advance(48 * time.Hour)
	for range 3 {
		got := mustAcquire(t, p)
		if got.FP() == l.FP() {
			t.Fatal("disabled key handed out")
		}
		p.Release(got, nil)
	}
	if st := statOf(t, p, l.FP()); st.State != KeyDisabled || st.CooldownUntil != nil {
		t.Fatalf("stat = %+v", st)
	}
	// Gemini signals a bad key with 400 API_KEY_INVALID.
	other := mustAcquire(t, p)
	p.Release(other, &ProviderError{Provider: "gemini", StatusCode: 400, InvalidKey: true})
	if _, err := p.Acquire(context.Background()); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("every key disabled: %v", err)
	}
	for _, k := range []string{fakeKeyA, fakeKeyB} {
		if strings.Contains(logs.String(), k) {
			t.Fatal("key material in logs")
		}
	}
}

func TestKeyPoolConcurrentUse(t *testing.T) {
	p := NewKeyPool(KeyPoolConfig{Provider: "gemini", Keys: []string{fakeKeyA, fakeKeyB, fakeKeyC}})
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l, err := p.Acquire(context.Background())
			if err != nil {
				if !errors.Is(err, ErrRateLimited) { // all keys may be resting after 500s
					t.Error(err)
				}
				return
			}
			if i%7 == 0 {
				p.Release(l, &ProviderError{StatusCode: 500, Retryable: true})
			} else {
				p.Release(l, nil)
			}
			_ = p.Stats()
		}()
	}
	wg.Wait()
	total := 0
	for _, s := range p.Stats() {
		total += s.Requests1m
	}
	if total < 1 {
		t.Fatal("no requests counted")
	}
}

func TestLeaseAndStatsNeverExposeKeys(t *testing.T) {
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	p := NewKeyPool(KeyPoolConfig{Provider: "gemini", Keys: []string{fakeKeyA, fakeKeyB}, Logger: log})
	l := mustAcquire(t, p)
	log.Info("leased", "lease", l)
	out := fmt.Sprintf("%v %+v %#v %s", l, l, l, l)
	p.Release(l, &ProviderError{Provider: "gemini", StatusCode: 401, InvalidKey: true})
	js, _ := json.Marshal(p.Stats())
	jl, _ := json.Marshal(l) //nolint:staticcheck // SA9005: proving a Lease marshals to nothing is the point
	_, err := p.AcquireExcept(context.Background(), mustAcquire(t, p))
	for _, s := range []string{out, string(js), string(jl), logs.String(), fmt.Sprint(err)} {
		for _, k := range []string{fakeKeyA, fakeKeyB} {
			if strings.Contains(s, k) {
				t.Fatalf("key material leaked in %q", s)
			}
		}
	}
}

func TestHTTPErrorParsesRetryHints(t *testing.T) {
	gemini429 := `{"error":{"code":429,"message":"You exceeded your current quota.","status":"RESOURCE_EXHAUSTED","details":[
	 {"@type":"type.googleapis.com/google.rpc.QuotaFailure","violations":[{"quotaMetric":"generativelanguage.googleapis.com/generate_content_free_tier_requests","quotaId":"GenerateRequestsPerDayPerProjectPerModel-FreeTier"}]},
	 {"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"39s"}]}}`
	c := newCapture(t, reply{status: 429, body: gemini429})
	_, err := NewGemini(GeminiConfig{APIKey: fakeKeyA, BaseURL: c.srv.URL}).Extract(context.Background(), sampleExtractRequest())
	var pe *ProviderError
	if !errors.As(err, &pe) || pe.RetryAfter != 39*time.Second || !pe.DailyQuota || pe.InvalidKey {
		t.Fatalf("gemini 429: %#v", err)
	}

	geminiBadKey := `{"error":{"code":400,"message":"API key not valid. Please pass a valid API key.","status":"INVALID_ARGUMENT","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"API_KEY_INVALID"}]}}`
	c = newCapture(t, reply{status: 400, body: geminiBadKey})
	_, err = NewGemini(GeminiConfig{APIKey: fakeKeyA, BaseURL: c.srv.URL}).Extract(context.Background(), sampleExtractRequest())
	if !errors.As(err, &pe) || !pe.InvalidKey {
		t.Fatalf("gemini bad key: %#v", err)
	}

	groq429 := `{"error":{"message":"Rate limit reached for model ` + "`llama`" + ` in organization ` + "`org_x`" + ` on requests per minute (RPM): Limit 30, Used 30, Requested 1. Please try again in 1m2.5s. Visit https://console.groq.com","type":"requests","code":"rate_limit_exceeded"}}`
	c = newCapture(t, reply{status: 429, body: groq429})
	_, err = NewGroq(GroqConfig{APIKey: fakeKeyQ, BaseURL: c.srv.URL}).Extract(context.Background(), sampleExtractRequest())
	if !errors.As(err, &pe) || pe.RetryAfter != 62500*time.Millisecond || pe.DailyQuota {
		t.Fatalf("groq 429: %#v", err)
	}

	c = newCapture(t, reply{status: 429, body: `{"error":{"message":"Rate limit reached on tokens per day (TPD)","code":"rate_limit_exceeded"}}`,
		header: map[string]string{"x-ratelimit-remaining-requests": "0", "x-ratelimit-reset-requests": "2m59.56s"}})
	_, err = NewGroq(GroqConfig{APIKey: fakeKeyQ, BaseURL: c.srv.URL}).Extract(context.Background(), sampleExtractRequest())
	if !errors.As(err, &pe) || pe.RetryAfter != 2*time.Minute+59560*time.Millisecond || !pe.DailyQuota {
		t.Fatalf("groq reset header: %#v", err)
	}

	c = newCapture(t, reply{status: 401, body: `{"error":{"message":"Invalid API Key","type":"invalid_request_error","code":"invalid_api_key"}}`})
	_, err = NewGroq(GroqConfig{APIKey: fakeKeyQ, BaseURL: c.srv.URL}).Extract(context.Background(), sampleExtractRequest())
	if !errors.As(err, &pe) || !pe.InvalidKey {
		t.Fatalf("groq 401: %#v", err)
	}
}

func TestProviderErrorScrubsEchoedKey(t *testing.T) {
	c := newCapture(t, reply{status: 400, body: `{"error":{"message":"bad request for key ` + fakeKeyQ + `"}}`})
	_, err := NewGroq(GroqConfig{APIKey: fakeKeyQ, BaseURL: c.srv.URL}).Extract(context.Background(), sampleExtractRequest())
	if err == nil || strings.Contains(err.Error(), fakeKeyQ) || !strings.Contains(err.Error(), "[redacted]") {
		t.Fatalf("err = %v", err)
	}
}

func TestPooled429RetriesOnDifferentKey(t *testing.T) {
	c := newCapture(t,
		reply{status: 429, body: `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"quota"}}`},
		reply{status: 200, body: geminiBody(t, sampleExtractionJSON(t), "STOP")},
	)
	clk := newFakeClock()
	pool := newTestPool(clk, KeyPoolConfig{Keys: []string{fakeKeyA, fakeKeyB}})
	g := NewGemini(GeminiConfig{Pool: pool, BaseURL: c.srv.URL})
	resp, err := g.Extract(context.Background(), sampleExtractRequest())
	if err != nil || resp.Intent != "reschedule" {
		t.Fatalf("Extract: %+v %v", resp, err)
	}
	if c.calls() != 2 {
		t.Fatalf("calls = %d", c.calls())
	}
	k0, k1 := c.header(0).Get("x-goog-api-key"), c.header(1).Get("x-goog-api-key")
	if k0 == k1 || k0 == "" || k1 == "" {
		t.Fatalf("retry must use a different key (%s / %s)", KeyFingerprint(k0), KeyFingerprint(k1))
	}
	if st := statOf(t, pool, KeyFingerprint(k0)); st.State != KeyCooling {
		t.Fatalf("429 key: %+v", st)
	}

	// With a single key a 429 is not retried on the same key.
	c = newCapture(t, reply{status: 429, body: `{}`}, reply{status: 200, body: geminiBody(t, sampleExtractionJSON(t), "STOP")})
	g = NewGemini(GeminiConfig{Pool: newTestPool(clk, KeyPoolConfig{Keys: []string{fakeKeyC}}), BaseURL: c.srv.URL})
	_, err = g.Extract(context.Background(), sampleExtractRequest())
	var pe *ProviderError
	if !errors.As(err, &pe) || pe.StatusCode != 429 || c.calls() != 1 {
		t.Fatalf("single key: err=%v calls=%d", err, c.calls())
	}
	// Through the Guard: no second round either (the pool already retried),
	// and the next call fails fast without any HTTP request.
	gd := NewGuard(g, fastGuard())
	if _, err := gd.Extract(context.Background(), sampleExtractRequest()); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("cooling single key through guard: %v", err)
	}
	if c.calls() != 1 {
		t.Fatalf("calls = %d", c.calls())
	}
}

func TestPooledDisablesInvalidKeyAndUsesNext(t *testing.T) {
	c := newCapture(t,
		reply{status: 401, body: `{"error":{"message":"Invalid API Key","code":"invalid_api_key"}}`},
		reply{status: 200, body: groqBody(t, sampleExtractionJSON(t), "stop")},
	)
	clk := newFakeClock()
	pool := newTestPool(clk, KeyPoolConfig{Provider: "groq", Keys: []string{fakeKeyQ, fakeKeyB}, Logger: slog.New(slog.DiscardHandler)})
	g := NewGroq(GroqConfig{Pool: pool, BaseURL: c.srv.URL})
	if _, err := g.Extract(context.Background(), sampleExtractRequest()); err != nil {
		t.Fatal(err)
	}
	if st := statOf(t, pool, KeyFingerprint(fakeKeyQ)); st.State != KeyDisabled || st.LastErrorCode != "401" {
		t.Fatalf("stat = %+v", st)
	}
	if got := c.header(1).Get("Authorization"); got != "Bearer "+fakeKeyB {
		t.Fatal("second request must use the other key")
	}
	if ks := g.KeyStats(); len(ks) != 2 || ks[0].Provider != "groq" {
		t.Fatalf("KeyStats = %+v", ks)
	}
	if _, ok := any(NewGuard(g, GuardConfig{})).(StatsProvider); !ok {
		t.Fatal("Guard must expose KeyStats")
	}
}
