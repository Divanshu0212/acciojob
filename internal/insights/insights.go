// Package insights builds the console's Insights page (docs/PLANNING.md
// §7.3 Ghost-Attempt Radar and §7.9 RTO prevention): attempt patterns by
// IST hour and pincode, address hotspots, and recommendation cards derived
// from the data with simple, explainable rules.
package insights

import (
	"context"
	"fmt"
	"math"
	"sort"
	"sync"
	"time"

	"github.com/Divanshu0212/acciojob/internal/store"
)

// Recommendation is one prevention card.
type Recommendation struct {
	Title  string `json:"title"`
	Detail string `json:"detail"`
	// ImpactINR is what the shipments counted in the card cost if they all go
	// back: Shipments × RTO_COST_INR. Not a forecast.
	ImpactINR *float64 `json:"impact_inr,omitempty"`
	Shipments int64    `json:"shipments,omitempty"`
}

// Ghost is the Ghost-Attempt Radar.
type Ghost struct {
	// Finding is one sentence on what the data shows so far (GhostFinding).
	Finding   string               `json:"finding"`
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
	NightCompareMin      = 20  // replies needed from both night and day attempts to compare them
	LandmarkMinNDRs      = 2   // landmark-needed NDRs in a pincode to suggest a checkout field
	PrepaidThresholdINR  = 1200
	PrepaidMinShare      = 0.05 // COD_NOT_READY share of NDRs worth a nudge
	maxCards             = 6
)

// atStake is a card's money figure ("" shipments = no figure).
func atStake(shipments int64, rtoCost float64) *float64 {
	if shipments <= 0 || rtoCost <= 0 {
		return nil
	}
	v := float64(shipments) * rtoCost
	return &v
}

// Night reports an hour of 22:00-06:00 IST.
func Night(hour int) bool { return hour >= 22 || hour < 6 }

func plural(n int64, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// GhostFinding says what the dispute data shows, and no more: nothing while
// nobody replied, no comparison on small samples, and "more often" only when
// the night and day rates differ by more than chance (two-proportion z-test,
// 95%).
func GhostFinding(hours []store.GhostHour) string {
	var nr, nd, dr, dd int64
	for _, h := range hours {
		if Night(h.Hour) {
			nr, nd = nr+h.Replied, nd+h.Disputed
		} else {
			dr, dd = dr+h.Replied, dd+h.Disputed
		}
	}
	replied, disputed := nr+dr, nd+dd
	if replied == 0 {
		return "No customer has replied yet, so there is nothing to say about disputed attempts."
	}
	if disputed == 0 {
		return fmt.Sprintf("No disputes yet: %s, and none said the courier never came or called.", plural(replied, "customer replied", "customers replied"))
	}
	base := fmt.Sprintf("%d of %s disputed the attempt.", disputed, plural(replied, "customer who replied", "customers who replied"))
	if nr < NightCompareMin || dr < NightCompareMin {
		return base + fmt.Sprintf(" Too few replies to compare night (22:00-06:00: %d) with day (%d) attempts.", nr, dr)
	}
	pn, pd := float64(nd)/float64(nr), float64(dd)/float64(dr)
	rates := fmt.Sprintf(" Night attempts (22:00-06:00): %.0f%% (%d of %d); day attempts: %.0f%% (%d of %d).", pn*100, nd, nr, pd*100, dd, dr)
	pool := float64(disputed) / float64(replied)
	se := math.Sqrt(pool * (1 - pool) * (1/float64(nr) + 1/float64(dr)))
	switch {
	case se > 0 && (pn-pd)/se >= 1.96:
		return "Night attempts are disputed more often." + rates
	case se > 0 && (pd-pn)/se >= 1.96:
		return "Night attempts are disputed less often." + rates
	}
	return base + rates + " The difference is within chance."
}

// Recommend turns data into cards, highest ₹ at stake first.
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
				said := "No customer there has replied yet, so nobody has confirmed or disputed them."
				if p.Replied > 0 {
					said = fmt.Sprintf("%d of %s there disputed the attempt.", p.Disputed, plural(p.Replied, "customer who replied", "customers who replied"))
				}
				out = append(out, Recommendation{
					Title: fmt.Sprintf("Check night attempts in %s (%s)", p.Pincode, orDash(p.City)),
					Detail: fmt.Sprintf("%.0f%% of %d attempts in this pincode were logged between 22:00 and 06:00 IST. %s Ask the courier partner how these attempts were made.",
						p.NightShare*100, p.NDRs, said),
					ImpactINR: atStake(p.Disputed, d.RTOCost), Shipments: p.Disputed,
				})
			}
		}
	}
	if disputed > 0 {
		out = append(out, Recommendation{
			Title:     "Raise disputed attempts with the courier",
			Detail:    fmt.Sprintf("%s the delivery attempt (nobody came, or no call).", plural(disputed, "customer disputed", "customers disputed")),
			ImpactINR: atStake(disputed, d.RTOCost), Shipments: disputed,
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
				Detail: fmt.Sprintf("Pincode %s has %d address-issue NDRs; in %d the courier could not locate the address. A landmark field at checkout would give the courier that detail before dispatch.",
					h.Pincode, h.AddressNDRs, h.LandmarkNeeded),
				ImpactINR: atStake(h.LandmarkNeeded, d.RTOCost), Shipments: h.LandmarkNeeded,
			})
		}
	}
	// 3. COD not ready: nudge prepaid above a threshold.
	if d.COD.NDRs > 0 && d.COD.CODNotReadyOver > 0 && float64(d.COD.CODNotReady)/float64(d.COD.NDRs) >= PrepaidMinShare {
		out = append(out, Recommendation{
			Title: fmt.Sprintf("Nudge prepaid for orders over ₹%d", d.PrepaidAt),
			Detail: fmt.Sprintf("%d NDRs were \"cash not ready\", %d of them over ₹%d (average ₹%.0f). Showing online payment first at checkout for these baskets would avoid the cash problem at the door.",
				d.COD.CODNotReady, d.COD.CODNotReadyOver, d.PrepaidAt, d.COD.AvgCODOver),
			ImpactINR: atStake(d.COD.CODNotReadyOver, d.RTOCost), Shipments: d.COD.CODNotReadyOver,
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
	g := Ghost{Finding: GhostFinding(hours), ByHour: hours, ByPincode: pins}
	v := Insights{Ghost: g, AddressHotspots: hot,
		Recommendations: Recommend(Data{Ghost: g, Hotspots: hot, COD: cod, RTOCost: s.RTOCost, PrepaidAt: PrepaidThresholdINR})}
	s.mu.Lock()
	s.v, s.at = v, time.Now()
	s.mu.Unlock()
	return v, nil
}
