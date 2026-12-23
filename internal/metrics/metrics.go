// Package metrics computes the ops console dashboards: KPIs, breakdowns,
// funnel and time-to-resolve histogram (GET /api/ops/metrics, the
// metrics.tick SSE event) and the Resilience page (GET /api/ops/resilience,
// resilience.tick). Counting happens in SQL (internal/store/metrics.go);
// this package derives ratios and ₹ figures and caches results briefly so
// the SSE ticks stay cheap.
//
// Definitions (all ratios are fractions of contacted conversations):
//
//	contacted          conversations with ≥1 outbound message actually sent
//	replied            conversations where the customer wrote at least once
//	resolved           outcome written to the TMS (any action except opt_out)
//	rescued            outcome written with action reattempt | address_update | prepaid
//	rto_confirmed      outcome written with action rto
//	median/p90 TTR     resolved_at − first sent outbound message, over resolved conversations
//	takeover_pct       conversations a human took over
//	optout_pct         conversations that opted out
//	cost_total_inr     Σ llm_calls.cost_inr + sent outbound messages × MSG_COST_INR
//	llm_cost_inr       the llm_calls part of it, at paid list prices (llm.ListPricing)
//	cost_per_rescue    cost_total_inr ÷ rescued (null when no rescue)
//	rto_cost_avoided   rescued × RTO_COST_INR
//	reattempt_success  re-attempts we booked that were delivered ÷ those with a
//	                   known result (null when none is known, internal/outcomes)
//	llm_turn_share     inbound messages that triggered an LLM call ÷ inbound messages
package metrics

import (
	"context"
	"math"
	"sort"
	"sync"
	"time"

	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

// Kpis is the contract's Kpis.
type Kpis struct {
	Contacted         int64    `json:"contacted"`
	Replied           int64    `json:"replied"`
	ReplyRate         float64  `json:"reply_rate"`
	Resolved          int64    `json:"resolved"`
	Rescued           int64    `json:"rescued"`
	RescuedPct        float64  `json:"rescued_pct"`
	RTOConfirmed      int64    `json:"rto_confirmed"`
	MedianTTRS        *float64 `json:"median_ttr_s"`
	P90TTRS           *float64 `json:"p90_ttr_s"`
	TakeoverPct       float64  `json:"takeover_pct"`
	OptoutPct         float64  `json:"optout_pct"`
	CostTotalINR      float64  `json:"cost_total_inr"`
	LLMCostINR        float64  `json:"llm_cost_inr"`
	CostPerRescueINR  *float64 `json:"cost_per_rescue_inr"`
	RTOCostAvoidedINR float64  `json:"rto_cost_avoided_inr"`
	LLMTurnShare      float64  `json:"llm_turn_share"`
	ReattemptSuccess  *float64 `json:"reattempt_success"`
	ReattemptResults  int64    `json:"reattempt_results"`
	ReattemptsWaiting int64    `json:"reattempts_waiting"`
}

// Breakdown is the contract's Breakdown.
type Breakdown struct {
	Key        string  `json:"key"`
	Contacted  int64   `json:"contacted"`
	Resolved   int64   `json:"resolved"`
	Rescued    int64   `json:"rescued"`
	RescuedPct float64 `json:"rescued_pct"`
}

// FunnelStage is one funnel bar.
type FunnelStage struct {
	Stage string `json:"stage"`
	Count int64  `json:"count"`
}

// Bucket is one TTR histogram bar: count of resolutions taking ≤ BucketS
// seconds (and more than the previous bucket); the last bucket also holds
// everything slower.
type Bucket struct {
	BucketS int   `json:"bucket_s"`
	Count   int64 `json:"count"`
}

// Metrics is GET /api/ops/metrics.
type Metrics struct {
	Kpis         Kpis          `json:"kpis"`
	ByReason     []Breakdown   `json:"by_reason"`
	ByLanguage   []Breakdown   `json:"by_language"`
	ByBrand      []Breakdown   `json:"by_brand"`
	Funnel       []FunnelStage `json:"funnel"`
	TTRHistogram []Bucket      `json:"ttr_histogram"`
}

// Service computes and caches metrics.
type Service struct {
	St         *store.Store
	MsgCostINR float64
	RTOCostINR float64
	TTL        time.Duration // default 5s

	mu    sync.Mutex
	cache map[string]cached
}

type cached struct {
	at time.Time
	m  Metrics
}

func ratio(a, b int64) float64 {
	if b == 0 {
		return 0
	}
	return float64(a) / float64(b)
}

func round(x float64, places int) float64 {
	p := math.Pow(10, float64(places))
	return math.Round(x*p) / p
}

func cacheKey(f store.MetricsFilter) store.MetricsFilter {
	// Pointers would make every request a new key; normalise to values.
	k := store.MetricsFilter{Brand: f.Brand}
	if f.From != nil {
		t := f.From.UTC().Truncate(time.Second)
		k.From = &t
	}
	if f.To != nil {
		t := f.To.UTC().Truncate(time.Second)
		k.To = &t
	}
	return k
}

// Metrics returns the dashboard for f (cached for TTL).
func (s *Service) Metrics(ctx context.Context, f store.MetricsFilter) (Metrics, error) {
	ttl := s.TTL
	if ttl == 0 {
		ttl = 5 * time.Second
	}
	key := cacheKey(f)
	ks := keyString(key)
	s.mu.Lock()
	if c, ok := s.cache[ks]; ok && time.Since(c.at) < ttl {
		s.mu.Unlock()
		return c.m, nil
	}
	s.mu.Unlock()

	m, err := s.compute(ctx, key)
	if err != nil {
		return Metrics{}, err
	}
	s.mu.Lock()
	if s.cache == nil {
		s.cache = map[string]cached{}
	}
	for k, c := range s.cache {
		if time.Since(c.at) > time.Minute {
			delete(s.cache, k)
		}
	}
	s.cache[ks] = cached{at: time.Now(), m: m}
	s.mu.Unlock()
	return m, nil
}

func keyString(k store.MetricsFilter) string {
	s := k.Brand + "|"
	if k.From != nil {
		s += k.From.Format(time.RFC3339)
	}
	s += "|"
	if k.To != nil {
		s += k.To.Format(time.RFC3339)
	}
	return s
}

// Kpis returns the all-time KPIs (the metrics.tick payload).
func (s *Service) Kpis(ctx context.Context) (Kpis, error) {
	m, err := s.Metrics(ctx, store.MetricsFilter{})
	return m.Kpis, err
}

// Invalidate drops cached results (tests).
func (s *Service) Invalidate() {
	s.mu.Lock()
	s.cache = nil
	s.mu.Unlock()
}

func (s *Service) compute(ctx context.Context, f store.MetricsFilter) (Metrics, error) {
	groups, tot, err := store.QueryMetrics(ctx, s.St.Pool, f)
	if err != nil {
		return Metrics{}, err
	}
	var all store.MetricsGroup
	m := Metrics{ByReason: []Breakdown{}, ByLanguage: []Breakdown{}, ByBrand: []Breakdown{}}
	for _, g := range groups {
		b := Breakdown{Key: g.Key, Contacted: g.Contacted, Resolved: g.Resolved, Rescued: g.Rescued, RescuedPct: ratio(g.Rescued, g.Contacted)}
		switch g.Dim {
		case "":
			all = g
		case "reason":
			m.ByReason = append(m.ByReason, b)
		case "language":
			m.ByLanguage = append(m.ByLanguage, b)
		case "brand":
			m.ByBrand = append(m.ByBrand, b)
		}
	}
	for _, bs := range [][]Breakdown{m.ByReason, m.ByLanguage, m.ByBrand} {
		sort.Slice(bs, func(i, j int) bool {
			if bs[i].Contacted != bs[j].Contacted {
				return bs[i].Contacted > bs[j].Contacted
			}
			return bs[i].Key < bs[j].Key
		})
	}
	del, err := store.QueryDeliveryCounts(ctx, s.St.Pool, f)
	if err != nil {
		return Metrics{}, err
	}
	cost := tot.LLMCostINR + float64(all.OutboundMs)*s.MsgCostINR
	k := Kpis{
		Contacted: all.Contacted, Replied: all.Replied, ReplyRate: ratio(all.Replied, all.Contacted),
		Resolved: all.Resolved, Rescued: all.Rescued, RescuedPct: ratio(all.Rescued, all.Contacted),
		RTOConfirmed: all.RTO, TakeoverPct: ratio(all.TakenOver, all.Contacted), OptoutPct: ratio(all.OptedOut, all.Contacted),
		CostTotalINR: round(cost, 2), LLMCostINR: round(tot.LLMCostINR, 2), RTOCostAvoidedINR: round(float64(all.Rescued)*s.RTOCostINR, 2),
		LLMTurnShare:     ratio(tot.LLMTurns, tot.InboundTurns),
		ReattemptResults: del.Delivered + del.Failed + del.Returned, ReattemptsWaiting: del.Waiting,
	}
	if k.ReattemptResults > 0 {
		v := ratio(del.Delivered, k.ReattemptResults)
		k.ReattemptSuccess = &v
	}
	if tot.MedianTTR != nil {
		v := round(*tot.MedianTTR, 1)
		k.MedianTTRS = &v
	}
	if tot.P90TTR != nil {
		v := round(*tot.P90TTR, 1)
		k.P90TTRS = &v
	}
	if all.Rescued > 0 {
		v := round(cost/float64(all.Rescued), 2)
		k.CostPerRescueINR = &v
	}
	m.Kpis = k
	m.Funnel = []FunnelStage{
		{Stage: "ndr", Count: all.Total + tot.NDRsWithoutConversation},
		{Stage: "contacted", Count: all.Contacted},
		{Stage: "replied", Count: all.Replied},
		{Stage: "confirmed", Count: all.Confirmed},
		{Stage: "written", Count: all.Resolved},
	}
	m.TTRHistogram = make([]Bucket, 0, len(store.TTRBuckets))
	for _, b := range store.TTRBuckets {
		m.TTRHistogram = append(m.TTRHistogram, Bucket{BucketS: b, Count: tot.TTRHistogram[b]})
	}
	return m, nil
}

// ---- resilience ----

// LaneWaiting is the per-lane queue depth.
type LaneWaiting struct {
	P0 int `json:"p0"`
	P1 int `json:"p1"`
	P2 int `json:"p2"`
}

// ResilienceKey is one TMS key's limiter and breaker.
type ResilienceKey struct {
	KeyFP       string      `json:"key_fp"`
	Tokens      float64     `json:"tokens"` // requests we could send right now, at most Burst
	Burst       int         `json:"burst"`
	RPM         int         `json:"rpm"` // sustained rate we allow ourselves
	Waiting     LaneWaiting `json:"waiting"`
	PausedUntil *time.Time  `json:"paused_until"`
	Breaker     string      `json:"breaker"`
}

// Calls aggregates tms_calls.
type Calls struct {
	Total    int64            `json:"total"`
	ByStatus map[string]int64 `json:"by_status"`
	Retries  int64            `json:"retries"`
}

// Resilience is GET /api/ops/resilience.
type Resilience struct {
	Keys   []ResilienceKey       `json:"keys"`
	Calls  Calls                 `json:"calls"`
	Writes store.WriteCounters   `json:"writes"`
	Recent []store.RecentTMSCall `json:"recent"`
	Chaos  store.ChaosSettings   `json:"chaos"`
}

// ResilienceSource builds the Resilience payload.
type ResilienceSource struct {
	St *store.Store
	// Stats returns per-key client stats (tms.Registry.Stats). Nil = none.
	Stats func() map[string]tms.ClientStats
	// Chaos returns the live chaos configuration. Nil = off.
	Chaos func() store.ChaosSettings
	// Window for the tms_calls aggregates (default 24h).
	Window time.Duration
	// TTL caches the DB part (default 2s); key stats are always live.
	TTL time.Duration

	mu sync.Mutex
	at time.Time
	db Resilience
}

// Get returns the current Resilience payload.
func (r *ResilienceSource) Get(ctx context.Context) (Resilience, error) {
	ttl, win := r.TTL, r.Window
	if ttl == 0 {
		ttl = 2 * time.Second
	}
	if win == 0 {
		win = 24 * time.Hour
	}
	r.mu.Lock()
	cachedDB, fresh := r.db, !r.at.IsZero() && time.Since(r.at) < ttl
	r.mu.Unlock()
	if !fresh {
		agg, err := store.QueryTMSCallAgg(ctx, r.St.Pool, time.Now().Add(-win))
		if err != nil {
			return Resilience{}, err
		}
		wc, err := store.QueryWriteCounters(ctx, r.St.Pool)
		if err != nil {
			return Resilience{}, err
		}
		recent, err := store.ListRecentTMSCalls(ctx, r.St.Pool, 50)
		if err != nil {
			return Resilience{}, err
		}
		cachedDB = Resilience{Calls: Calls{Total: agg.Total, ByStatus: agg.ByStatus, Retries: agg.Retries}, Writes: wc, Recent: recent}
		r.mu.Lock()
		r.db, r.at = cachedDB, time.Now()
		r.mu.Unlock()
	}
	out := cachedDB
	out.Keys = []ResilienceKey{}
	if r.Stats != nil {
		for fp, st := range r.Stats() {
			k := ResilienceKey{KeyFP: fp, Tokens: round(st.Lanes.TokensAvailable, 2), Burst: st.Lanes.Burst, RPM: st.Lanes.RPM, Breaker: string(st.Breaker),
				Waiting: LaneWaiting{P0: st.Lanes.Waiting[0], P1: st.Lanes.Waiting[1], P2: st.Lanes.Waiting[2]}}
			if !st.Lanes.PausedUntil.IsZero() && st.Lanes.PausedUntil.After(time.Now()) {
				t := st.Lanes.PausedUntil.UTC()
				k.PausedUntil = &t
			}
			if k.Breaker == "" {
				k.Breaker = string(tms.BreakerClosed)
			}
			out.Keys = append(out.Keys, k)
		}
		sort.Slice(out.Keys, func(i, j int) bool { return out.Keys[i].KeyFP < out.Keys[j].KeyFP })
	}
	if r.Chaos != nil {
		out.Chaos = r.Chaos()
	}
	if out.Calls.ByStatus == nil {
		out.Calls.ByStatus = map[string]int64{}
	}
	return out, nil
}

// Invalidate drops the cached DB part.
func (r *ResilienceSource) Invalidate() {
	r.mu.Lock()
	r.at = time.Time{}
	r.mu.Unlock()
}
