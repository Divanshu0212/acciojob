// Package insights builds the console's Insights page (docs/PLANNING.md
// §7.3 Ghost-Attempt Radar and §7.9 RTO prevention): attempt patterns by
// IST hour and pincode, address hotspots, and recommendation cards derived
// from the data with simple, explainable rules.
package insights

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/Divanshu0212/acciojob/internal/store"
)

// Recommendation is one prevention card.
type Recommendation struct {
	Title     string   `json:"title"`
	Detail    string   `json:"detail"`
	ImpactINR *float64 `json:"impact_inr,omitempty"`
}

// Ghost is the Ghost-Attempt Radar.
type Ghost struct {
	ByHour    []store.GhostHour    `json:"by_hour"`
	ByPincode []store.GhostPincode `json:"by_pincode"`
}

// Insights is GET /api/ops/insights.
type Insights struct {
	Ghost           Ghost                  `json:"ghost"`
	AddressHotspots []store.AddressHotspot `json:"address_hotspots"`
	Recommendations []Recommendation       `json:"recommendations"`
}

// Data is everything the rules look at.
type Data struct {
	Ghost     Ghost
	Hotspots  []store.AddressHotspot
	COD       store.CODStats
	RTOCost   float64 // ₹ per RTO
	PrepaidAt int64   // COD threshold (₹) for the prepaid nudge
}

// Rule thresholds.
const (
	NightPincodeMinNDRs  = 3   // a pincode needs this many NDRs to be called out
	NightPincodeMinShare = 0.5 // … and at least this share of night attempts
	LandmarkMinNDRs      = 2   // landmark-needed NDRs in a pincode to suggest a checkout field
	PrepaidThresholdINR  = 1200
	PrepaidMinShare      = 0.05 // COD_NOT_READY share of NDRs worth a nudge
	maxCards             = 6
)

func inr(v float64) *float64 { return &v }

// Recommend turns data into cards, highest ₹ impact first.
func Recommend(d Data) []Recommendation {
	var out []Recommendation
	// 1. Ghost attempts: night-heavy pincodes and customer disputes.
	var disputed, nightPins int64
	for _, h := range d.Ghost.ByHour {
		disputed += h.Disputed
	}
	for _, p := range d.Ghost.ByPincode {
		if p.NDRs >= NightPincodeMinNDRs && p.NightShare >= NightPincodeMinShare {
			nightPins++
			if nightPins <= 2 {
				out = append(out, Recommendation{
					Title: fmt.Sprintf("Audit night attempts in %s (%s)", p.Pincode, orDash(p.City)),
					Detail: fmt.Sprintf("%.0f%% of %d attempts in this pincode were logged between 22:00 and 06:00 IST; %d customers said nobody came. Share the list with the courier partner and ask for GPS-stamped attempts.",
						p.NightShare*100, p.NDRs, p.Disputed),
					ImpactINR: inr(float64(max(p.Disputed, 1)) * d.RTOCost),
				})
			}
		}
	}
	if disputed > 0 {
		out = append(out, Recommendation{
			Title:     "Raise disputed attempts with the courier",
			Detail:    fmt.Sprintf("%d customers disputed the delivery attempt (\"nobody came / no call\"). Each one is a reattempt we pay for twice.", disputed),
			ImpactINR: inr(float64(disputed) * d.RTOCost),
		})
	}
	// 2. Address quality: landmark at checkout.
	for i, h := range d.Hotspots {
		if i >= 2 {
			break
		}
		if h.LandmarkNeeded >= LandmarkMinNDRs {
			out = append(out, Recommendation{
				Title: fmt.Sprintf("Ask for a landmark at checkout in %s", orDash(h.City)),
				Detail: fmt.Sprintf("Pincode %s had %d address-issue NDRs, %d where the courier could not locate the address. A required landmark field at checkout prevents these before dispatch.",
					h.Pincode, h.AddressNDRs, h.LandmarkNeeded),
				ImpactINR: inr(float64(h.LandmarkNeeded) * d.RTOCost),
			})
		}
	}
	// 3. COD not ready: nudge prepaid above a threshold.
	if d.COD.NDRs > 0 && d.COD.CODNotReadyOver > 0 && float64(d.COD.CODNotReady)/float64(d.COD.NDRs) >= PrepaidMinShare {
		out = append(out, Recommendation{
			Title: fmt.Sprintf("Nudge prepaid for orders over ₹%d", d.PrepaidAt),
			Detail: fmt.Sprintf("%d NDRs were \"cash not ready\", %d of them over ₹%d (average ₹%.0f). Offer a small prepaid incentive at checkout for these baskets.",
				d.COD.CODNotReady, d.COD.CODNotReadyOver, d.PrepaidAt, d.COD.AvgCODOver),
			ImpactINR: inr(float64(d.COD.CODNotReadyOver) * d.RTOCost),
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return val(out[i].ImpactINR) > val(out[j].ImpactINR) })
	if len(out) > maxCards {
		out = out[:maxCards]
	}
	if out == nil {
		out = []Recommendation{}
	}
	return out
}

func val(p *float64) float64 {
	if p == nil {
		return 0
	}
	return *p
}

func orDash(s string) string {
	if s == "" {
		return "unknown city"
	}
	return s
}

// Service loads and caches Insights.
type Service struct {
	St      *store.Store
	RTOCost float64
	TTL     time.Duration // default 60s

	mu sync.Mutex
	at time.Time
	v  Insights
}

// Get returns the Insights page payload.
func (s *Service) Get(ctx context.Context) (Insights, error) {
	ttl := s.TTL
	if ttl == 0 {
		ttl = time.Minute
	}
	s.mu.Lock()
	if !s.at.IsZero() && time.Since(s.at) < ttl {
		v := s.v
		s.mu.Unlock()
		return v, nil
	}
	s.mu.Unlock()
	hours, err := store.QueryGhostByHour(ctx, s.St.Pool)
	if err != nil {
		return Insights{}, err
	}
	pins, err := store.QueryGhostByPincode(ctx, s.St.Pool, 20)
	if err != nil {
		return Insights{}, err
	}
	hot, err := store.QueryAddressHotspots(ctx, s.St.Pool, 20)
	if err != nil {
		return Insights{}, err
	}
	cod, err := store.QueryCODStats(ctx, s.St.Pool, PrepaidThresholdINR)
	if err != nil {
		return Insights{}, err
	}
	g := Ghost{ByHour: hours, ByPincode: pins}
	v := Insights{Ghost: g, AddressHotspots: hot,
		Recommendations: Recommend(Data{Ghost: g, Hotspots: hot, COD: cod, RTOCost: s.RTOCost, PrepaidAt: PrepaidThresholdINR})}
	s.mu.Lock()
	s.v, s.at = v, time.Now()
	s.mu.Unlock()
	return v, nil
}
