package store

import (
	"context"
	"fmt"
)

// Insights queries (docs/PLANNING.md §7.3 Ghost-attempt radar, §7.9 RTO
// prevention). Hours are IST; "night" is 22:00–06:00 IST.

// GhostHour is one IST hour of attempted_at. Only a customer who wrote back
// can dispute the attempt, so rates are Disputed ÷ Replied, never ÷ NDRs.
type GhostHour struct {
	Hour     int   `json:"hour"`
	NDRs     int64 `json:"ndrs"`
	Replied  int64 `json:"replied"`  // NDRs whose customer wrote back
	Disputed int64 `json:"disputed"` // ... and disputed the attempt (flag ghost_attempt)
}

// GhostPincode is one pincode's attempt pattern.
type GhostPincode struct {
	Pincode    string  `json:"pincode"`
	City       string  `json:"city"`
	NDRs       int64   `json:"ndrs"`
	NightShare float64 `json:"night_share"`
	Replied    int64   `json:"replied"`
	Disputed   int64   `json:"disputed"`
}

// AddressHotspot is one pincode's ADDRESS_ISSUE load.
type AddressHotspot struct {
	Pincode        string `json:"pincode"`
	City           string `json:"city"`
	AddressNDRs    int64  `json:"address_ndrs"`
	LandmarkNeeded int64  `json:"landmark_needed"`
}

// CODStats summarises COD_NOT_READY NDRs for the prepaid nudge.
type CODStats struct {
	NDRs            int64
	CODNotReady     int64
	CODNotReadyOver int64 // COD_NOT_READY with cod_amount > threshold
	AvgCODOver      float64
}

const disputedExpr = `EXISTS (SELECT 1 FROM conversations c WHERE c.ndr_event_id = n.id AND 'ghost_attempt' = ANY(c.flags))`

const repliedExpr = `EXISTS (SELECT 1 FROM conversations c WHERE c.ndr_event_id = n.id AND c.first_reply_at IS NOT NULL)`

const istHour = `extract(hour FROM n.attempted_at AT TIME ZONE 'Asia/Kolkata')::int`

// QueryGhostByHour returns 24 rows (hours with no NDRs are zero).
func QueryGhostByHour(ctx context.Context, q DBTX) ([]GhostHour, error) {
	rows, err := q.Query(ctx, `SELECT h, coalesce(x.ndrs, 0), coalesce(x.replied, 0), coalesce(x.disputed, 0)
		FROM generate_series(0, 23) h
		LEFT JOIN (SELECT `+istHour+` AS hour, count(*) AS ndrs, count(*) FILTER (WHERE `+repliedExpr+`) AS replied,
			count(*) FILTER (WHERE `+disputedExpr+`) AS disputed
			FROM ndr_events n WHERE n.attempted_at IS NOT NULL GROUP BY 1) x ON x.hour = h
		ORDER BY h`)
	if err != nil {
		return nil, fmt.Errorf("store: ghost by hour: %w", err)
	}
	defer rows.Close()
	out := make([]GhostHour, 0, 24)
	for rows.Next() {
		var g GhostHour
		if err := rows.Scan(&g.Hour, &g.NDRs, &g.Replied, &g.Disputed); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// QueryGhostByPincode returns the pincodes with the most suspicious
// attempts: disputed first, then night attempts, then volume.
func QueryGhostByPincode(ctx context.Context, q DBTX, limit int) ([]GhostPincode, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := q.Query(ctx, `SELECT coalesce(n.pincode, ''), coalesce(max(n.city), ''), count(*),
			(count(*) FILTER (WHERE `+istHour+` >= 22 OR `+istHour+` < 6))::float8 / count(*),
			count(*) FILTER (WHERE `+disputedExpr+`),
			count(*) FILTER (WHERE `+istHour+` >= 22 OR `+istHour+` < 6) AS night,
			count(*) FILTER (WHERE `+repliedExpr+`)
		FROM ndr_events n
		WHERE n.attempted_at IS NOT NULL AND coalesce(n.pincode, '') <> ''
		GROUP BY n.pincode
		HAVING count(*) FILTER (WHERE `+istHour+` >= 22 OR `+istHour+` < 6) > 0 OR count(*) FILTER (WHERE `+disputedExpr+`) > 0
		ORDER BY 5 DESC, night DESC, 3 DESC, 1
		LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("store: ghost by pincode: %w", err)
	}
	defer rows.Close()
	out := []GhostPincode{}
	for rows.Next() {
		var g GhostPincode
		var night int64
		if err := rows.Scan(&g.Pincode, &g.City, &g.NDRs, &g.NightShare, &g.Disputed, &night, &g.Replied); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// landmarkRemark matches courier remarks that say the address could not be
// located without more detail.
const landmarkRemark = `(n.courier_remark ILIKE ANY (ARRAY['%landmark%', '%locat%', '%not found%', '%incomplete%',
	'%unable to find%', '%could not find%', '%no such%', '%wrong address%']))`

// QueryAddressHotspots returns pincodes with the most ADDRESS_ISSUE NDRs.
func QueryAddressHotspots(ctx context.Context, q DBTX, limit int) ([]AddressHotspot, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := q.Query(ctx, `SELECT coalesce(n.pincode, ''), coalesce(max(n.city), ''), count(*),
			count(*) FILTER (WHERE `+landmarkRemark+`)
		FROM ndr_events n
		WHERE n.reason_code = 'ADDRESS_ISSUE' AND coalesce(n.pincode, '') <> ''
		GROUP BY n.pincode ORDER BY 3 DESC, 4 DESC, 1 LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("store: address hotspots: %w", err)
	}
	defer rows.Close()
	out := []AddressHotspot{}
	for rows.Next() {
		var a AddressHotspot
		if err := rows.Scan(&a.Pincode, &a.City, &a.AddressNDRs, &a.LandmarkNeeded); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// QueryCODStats summarises COD_NOT_READY NDRs above threshold (₹).
func QueryCODStats(ctx context.Context, q DBTX, threshold int64) (CODStats, error) {
	var s CODStats
	err := q.QueryRow(ctx, `SELECT count(*),
			count(*) FILTER (WHERE n.reason_code = 'COD_NOT_READY'),
			count(*) FILTER (WHERE n.reason_code = 'COD_NOT_READY' AND n.cod_amount > $1),
			coalesce(avg(n.cod_amount) FILTER (WHERE n.reason_code = 'COD_NOT_READY' AND n.cod_amount > $1), 0)::float8
		FROM ndr_events n`, threshold).Scan(&s.NDRs, &s.CODNotReady, &s.CODNotReadyOver, &s.AvgCODOver)
	if err != nil {
		return CODStats{}, fmt.Errorf("store: cod stats: %w", err)
	}
	return s, nil
}
