package llm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

// KeyFingerprint is the first 8 hex chars of sha256(key): the only form of
// an LLM API key that may be logged, stored or shown (same scheme as
// tms.KeyFingerprint).
func KeyFingerprint(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])[:8]
}

// KeyState is a pooled key's state on the Resilience page.
type KeyState string

// Key states.
const (
	KeyReady          KeyState = "ready"           // can take a request now
	KeyCooling        KeyState = "cooling"         // resting after a 429 / 5xx, or its per-minute budget is used up
	KeyDisabled       KeyState = "disabled"        // 401/403/invalid key: unused until restart
	KeyDailyExhausted KeyState = "daily_exhausted" // per-day budget used up (local LLM_KEY_RPD or provider per-day 429)
)

// KeyStat is one pooled key's live state. It never carries key material:
// FP is the sha256 fingerprint.
type KeyStat struct {
	FP            string     `json:"fp"`
	Provider      string     `json:"provider"`
	State         KeyState   `json:"state"`
	CooldownUntil *time.Time `json:"cooldown_until"`
	Requests1m    int        `json:"requests_1m"`
	Requests24h   int        `json:"requests_24h"`
	RPMLimit      int        `json:"rpm_limit"` // 0 = unlimited
	RPDLimit      int        `json:"rpd_limit"` // 0 = unlimited
	Errors        int64      `json:"errors"`
	// LastErrorCode is the last failure: an HTTP status ("429", "503"),
	// "transport", or "" when the key never failed.
	LastErrorCode string `json:"last_error_code"`
}

// StatsProvider is implemented by providers (and decorators) that rotate
// over pooled API keys.
type StatsProvider interface {
	KeyStats() []KeyStat
}

// KeyStatsOf returns p's key stats, or nil when p has no key pool.
func KeyStatsOf(p Provider) []KeyStat {
	if sp, ok := p.(StatsProvider); ok {
		return sp.KeyStats()
	}
	return nil
}

// KeyPoolConfig configures a KeyPool. Zero durations take the defaults.
type KeyPoolConfig struct {
	Provider string   // "gemini" | "groq" (stats and errors only)
	Keys     []string // secrets; never logged
	// RPM is the per-key requests per sliding minute; 0 = unlimited.
	RPM int
	// RPD is the per-key requests per rolling 24h (minute buckets; not the
	// provider's calendar day); 0 = unlimited.
	RPD int
	// Cooldown is the minimum rest after a 429 (default 60s, LLM_COOLDOWN);
	// a longer Retry-After / retryDelay wins.
	Cooldown time.Duration
	// ServerErrorCooldown is the rest after a 5xx / transport failure
	// (default 2s).
	ServerErrorCooldown time.Duration
	// DailyQuotaCooldown is the minimum rest after a 429 that names a
	// per-day quota (default 1h); a longer retry hint wins.
	DailyQuotaCooldown time.Duration
	// MaxWait bounds how long Acquire waits for a key to free up (default
	// 1s; the context deadline wins if earlier). Longer waits return
	// ErrRateLimited at once so the engine falls back to rules/templates
	// (or a Chain fails over) instead of stalling the turn.
	MaxWait time.Duration
	Now     func() time.Time // default time.Now (tests use a fake clock)
	Logger  *slog.Logger     // default slog.Default()
}

const dayMinutes = 24 * 60

type minuteBucket struct {
	minute int64 // unix minute
	n      int32
}

type poolKey struct {
	secret string
	fp     string

	recent   []time.Time // requests in the last minute
	day      [dayMinutes]minuteBucket
	until    time.Time // cooldown end
	daily    bool      // the cooldown comes from a per-day quota
	disabled bool
	warned   bool
	errors   int64
	lastErr  string
}

// KeyPool rotates requests over several API keys of one provider:
// round-robin starting after the last used key, skipping keys that are
// cooling down, disabled, over their per-minute budget or over their daily
// budget. It is safe for concurrent use.
type KeyPool struct {
	cfg  KeyPoolConfig
	now  func() time.Time
	log  *slog.Logger
	mu   sync.Mutex
	keys []*poolKey
	next int
}

// NewKeyPool builds a pool. Empty and duplicate keys are dropped.
func NewKeyPool(cfg KeyPoolConfig) *KeyPool {
	if cfg.Cooldown <= 0 {
		cfg.Cooldown = 60 * time.Second
	}
	if cfg.ServerErrorCooldown <= 0 {
		cfg.ServerErrorCooldown = 2 * time.Second
	}
	if cfg.DailyQuotaCooldown <= 0 {
		cfg.DailyQuotaCooldown = time.Hour
	}
	if cfg.MaxWait <= 0 {
		cfg.MaxWait = time.Second
	}
	if cfg.RPM < 0 {
		cfg.RPM = 0
	}
	if cfg.RPD < 0 {
		cfg.RPD = 0
	}
	p := &KeyPool{cfg: cfg, now: cfg.Now, log: cfg.Logger}
	if p.now == nil {
		p.now = time.Now
	}
	if p.log == nil {
		p.log = slog.Default()
	}
	seen := map[string]bool{}
	for _, k := range cfg.Keys {
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		p.keys = append(p.keys, &poolKey{secret: k, fp: KeyFingerprint(k)})
	}
	p.cfg.Keys = nil // the pool keeps its own copy only
	return p
}

// Len is the number of keys.
func (p *KeyPool) Len() int { return len(p.keys) }

// Provider is the provider name the pool was built for.
func (p *KeyPool) Provider() string { return p.cfg.Provider }

// Lease is one key handed out for one request. Return it with Release.
// Its String / LogValue show only the fingerprint.
type Lease struct {
	pool *KeyPool
	idx  int
	key  string
	fp   string
}

// FP is the key's fingerprint.
func (l *Lease) FP() string { return l.fp }

// String implements fmt.Stringer without exposing the key.
func (l *Lease) String() string { return "llm key " + l.fp }

// GoString keeps %#v from printing the key.
func (l *Lease) GoString() string { return l.String() }

// LogValue implements slog.LogValuer without exposing the key.
func (l *Lease) LogValue() slog.Value { return slog.StringValue(l.fp) }

// Acquire leases the next usable key. When none is usable now it waits for
// the earliest one only if that fits in min(MaxWait, ctx deadline);
// otherwise it returns ErrRateLimited immediately (nothing is sent).
func (p *KeyPool) Acquire(ctx context.Context) (*Lease, error) {
	return p.AcquireExcept(ctx)
}

// AcquireExcept is Acquire skipping the keys of the given leases (retry on
// a different key after a 429).
func (p *KeyPool) AcquireExcept(ctx context.Context, avoid ...*Lease) (*Lease, error) {
	if len(p.keys) == 0 {
		return nil, fmt.Errorf("%w: %s: no API keys configured", ErrRateLimited, p.cfg.Provider)
	}
	exclude := map[int]bool{}
	for _, l := range avoid {
		if l != nil && l.pool == p {
			exclude[l.idx] = true
		}
	}
	budgetEnd := time.Now().Add(p.cfg.MaxWait)
	if dl, ok := ctx.Deadline(); ok && dl.Before(budgetEnd) {
		budgetEnd = dl
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("%w: %s: %v", ErrRateLimited, p.cfg.Provider, err)
		}
		p.mu.Lock()
		now := p.now()
		idx, wait, why := p.pickLocked(now, exclude)
		if idx >= 0 {
			k := p.keys[idx]
			p.recordLocked(k, now)
			l := &Lease{pool: p, idx: idx, key: k.secret, fp: k.fp}
			p.mu.Unlock()
			return l, nil
		}
		p.mu.Unlock()
		remaining := time.Until(budgetEnd)
		if wait < 0 || wait > remaining {
			return nil, fmt.Errorf("%w: %s: no API key available (%s)", ErrRateLimited, p.cfg.Provider, why)
		}
		t := time.NewTimer(max(wait, time.Millisecond))
		select {
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			return nil, fmt.Errorf("%w: %s: %v", ErrRateLimited, p.cfg.Provider, ctx.Err())
		}
	}
}

// pickLocked returns the next usable key index (round-robin from p.next),
// or -1 with the shortest wait until one frees up (-1 = never: every
// candidate is disabled or excluded) and a summary of why.
func (p *KeyPool) pickLocked(now time.Time, exclude map[int]bool) (int, time.Duration, string) {
	n := len(p.keys)
	wait := time.Duration(-1)
	var cooling, disabled, daily, busy, excluded int
	for i := range n {
		idx := (p.next + i) % n
		if exclude[idx] {
			excluded++
			continue
		}
		k := p.keys[idx]
		at, state := p.availableLocked(k, now)
		if state == KeyDisabled {
			disabled++
			continue
		}
		if !at.After(now) {
			p.next = (idx + 1) % n
			return idx, 0, ""
		}
		switch {
		case state == KeyDailyExhausted:
			daily++
		case now.Before(k.until):
			cooling++
		default:
			busy++
		}
		if d := at.Sub(now); wait < 0 || d < wait {
			wait = d
		}
	}
	why := fmt.Sprintf("%d keys: %d cooling, %d at per-minute limit, %d daily exhausted, %d disabled", n, cooling, busy, daily, disabled)
	if excluded > 0 {
		why += fmt.Sprintf(", %d already tried", excluded)
	}
	return -1, wait, why
}

// availableLocked returns when k can take a request and its state.
func (p *KeyPool) availableLocked(k *poolKey, now time.Time) (time.Time, KeyState) {
	if k.disabled {
		return time.Time{}, KeyDisabled
	}
	at, state := now, KeyReady
	if now.Before(k.until) {
		at, state = k.until, KeyCooling
		if k.daily {
			state = KeyDailyExhausted
		}
	}
	if p.cfg.RPM > 0 {
		k.recent = pruneMinute(k.recent, now)
		if len(k.recent) >= p.cfg.RPM {
			free := k.recent[len(k.recent)-p.cfg.RPM].Add(time.Minute)
			if free.After(at) {
				at = free
			}
			if state == KeyReady {
				state = KeyCooling
			}
		}
	}
	if p.cfg.RPD > 0 {
		if cnt, oldest := dayCount(k, now); cnt >= p.cfg.RPD {
			free := time.Unix((oldest+dayMinutes)*60, 0)
			if free.After(at) {
				at = free
			}
			state = KeyDailyExhausted
		}
	}
	return at, state
}

func pruneMinute(ts []time.Time, now time.Time) []time.Time {
	cut := now.Add(-time.Minute)
	i := 0
	for i < len(ts) && !ts[i].After(cut) {
		i++
	}
	if i == 0 {
		return ts
	}
	return append(ts[:0], ts[i:]...)
}

// dayCount sums the last 24h of minute buckets and returns the oldest
// non-empty minute in the window.
func dayCount(k *poolKey, now time.Time) (int, int64) {
	cur := now.Unix() / 60
	total, oldest := 0, cur
	for _, b := range k.day {
		if b.n > 0 && b.minute > cur-dayMinutes && b.minute <= cur {
			total += int(b.n)
			if b.minute < oldest {
				oldest = b.minute
			}
		}
	}
	return total, oldest
}

func (p *KeyPool) recordLocked(k *poolKey, now time.Time) {
	k.recent = append(pruneMinute(k.recent, now), now)
	m := now.Unix() / 60
	b := &k.day[m%dayMinutes]
	if b.minute != m {
		b.minute, b.n = m, 0
	}
	b.n++
}

// Release reports the outcome of the request made with l:
//
//   - 429: the key rests max(retry hint, Cooldown) — or, when the error
//     names a per-day quota, max(retry hint, DailyQuotaCooldown) as
//     daily_exhausted.
//   - 401 / 403 / invalid-key 400: the key is disabled until restart and a
//     warning with its fingerprint is logged once.
//   - 5xx / 408 / transport failure: a short rest (ServerErrorCooldown).
//   - anything else (success, parse/safety errors, caller cancellation):
//     no state change.
func (p *KeyPool) Release(l *Lease, err error) {
	if l == nil || l.pool != p {
		return
	}
	var pe *ProviderError
	if err == nil || !errors.As(err, &pe) {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	k := p.keys[l.idx]
	now := p.now()
	k.errors++
	if pe.StatusCode == 0 {
		k.lastErr = "transport"
	} else {
		k.lastErr = fmt.Sprint(pe.StatusCode)
	}
	rest := func(d time.Duration, daily bool) {
		if until := now.Add(d); until.After(k.until) {
			k.until, k.daily = until, daily
		}
	}
	switch {
	case pe.InvalidKey || pe.StatusCode == http.StatusUnauthorized || pe.StatusCode == http.StatusForbidden:
		k.disabled = true
		if !k.warned {
			k.warned = true
			p.log.Warn("llm api key disabled until restart (rejected by provider)",
				"provider", p.cfg.Provider, "key_fp", k.fp, "status", pe.StatusCode)
		}
	case pe.StatusCode == http.StatusTooManyRequests:
		if pe.DailyQuota {
			rest(max(pe.RetryAfter, p.cfg.DailyQuotaCooldown), true)
		} else {
			rest(max(pe.RetryAfter, p.cfg.Cooldown), false)
		}
	case pe.StatusCode == 0 || pe.StatusCode == http.StatusRequestTimeout || pe.StatusCode >= 500:
		rest(max(pe.RetryAfter, p.cfg.ServerErrorCooldown), false)
	}
}

// Stats returns every key's state, in configuration order.
func (p *KeyPool) Stats() []KeyStat {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	out := make([]KeyStat, 0, len(p.keys))
	for _, k := range p.keys {
		at, state := p.availableLocked(k, now)
		st := KeyStat{
			FP: k.fp, Provider: p.cfg.Provider, State: state,
			Requests1m: len(pruneMinute(k.recent, now)), RPMLimit: p.cfg.RPM, RPDLimit: p.cfg.RPD,
			Errors: k.errors, LastErrorCode: k.lastErr,
		}
		st.Requests24h, _ = dayCount(k, now)
		if state != KeyDisabled && at.After(now) {
			t := at.UTC()
			st.CooldownUntil = &t
		}
		out = append(out, st)
	}
	return out
}

// pooled runs one provider request with a leased key. After a 429, an
// invalid key, a 5xx or a transport failure it retries once on a
// DIFFERENT key (never the same one); if no other key is free in time, the
// original failure is returned. Usage of both attempts is summed.
func pooled[T any](ctx context.Context, pool *KeyPool, do func(key string) (T, Usage, error)) (T, Usage, error) {
	var (
		zero    T
		total   Usage
		lastErr error
		tried   []*Lease
	)
	for range 2 {
		lease, err := pool.AcquireExcept(ctx, tried...)
		if err != nil {
			if lastErr != nil {
				return zero, total, lastErr
			}
			return zero, total, err
		}
		res, u, err := do(lease.key)
		pool.Release(lease, err)
		total = total.Add(u)
		if err == nil || !rotatable(err) || ctx.Err() != nil {
			return res, total, err
		}
		lastErr = err
		tried = append(tried, lease)
	}
	return zero, total, lastErr
}

// rotatable: worth retrying on another key.
func rotatable(err error) bool {
	var pe *ProviderError
	if !errors.As(err, &pe) {
		return false
	}
	return pe.Retryable || pe.InvalidKey || pe.StatusCode == http.StatusUnauthorized || pe.StatusCode == http.StatusForbidden
}
