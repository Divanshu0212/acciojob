package store

import (
	"context"
	"fmt"
	"time"
)

// Console metrics queries (docs/api-contract.md GET /api/ops/metrics and
// /api/ops/resilience). Definitions (per conversation, within the window on
// conversations.opened_at, optionally one brand):
//
//	contacted     at least one outbound message actually sent (not a draft)
//	replied       the customer wrote at least once (first_reply_at set)
//	resolved      outcome written to the TMS (any action but opt_out)
//	rescued       outcome written and action ∈ {reattempt, address_update, prepaid}
//	rto_confirmed outcome written and action = rto
//	taken_over    a human took the conversation over (takeover.started) or owns it
//	opted_out     state OPTED_OUT or flag opted_out
//	confirmed     an outcome other than opt-out was confirmed (outcome.confirmed
//	              event, or status confirmed / pending_tms / written)
//	TTR           resolved_at − first sent outbound message (opened_at if none)

// MetricsFilter is the metrics window. Nil bounds are open.
type MetricsFilter struct {
	From  *time.Time
	To    *time.Time
	Brand string
}

// MetricsGroup is one aggregate row: Dim "" = total, else reason | language | brand.
type MetricsGroup struct {
	Dim        string
	Key        string
	Total      int64
	Contacted  int64
	Replied    int64
	Resolved   int64
	Rescued    int64
	RTO        int64
	TakenOver  int64
	OptedOut   int64
	Confirmed  int64
	OutboundMs int64 // sent outbound messages (cost meter)
}

// MetricsTotals are the window-wide extras.
type MetricsTotals struct {
	NDRsWithoutConversation int64
	LLMCostINR              float64
	InboundTurns            int64
	LLMTurns                int64 // inbound messages that triggered at least one LLM call
	MedianTTR, P90TTR       *float64
	TTRHistogram            map[int]int64 // bucket upper bound (s) → count
}

const metricsConvCTE = `WITH conv AS (
	SELECT c.id, c.reason_code, c.language, c.brand, c.state, c.owner, c.flags, c.opened_at, c.resolved_at,
		c.first_reply_at, coalesce(c.outcome_json->>'action', 'none') AS action,
		coalesce(c.outcome_json->>'status', '') AS ostatus, fo.first_out, coalesce(fo.n_out, 0) AS n_out
	FROM conversations c
	LEFT JOIN LATERAL (SELECT min(m.created_at) AS first_out, count(*) AS n_out FROM messages m
		WHERE m.conversation_id = c.id AND m.direction = 'out' AND m.status = 'sent') fo ON true
	WHERE ($1::timestamptz IS NULL OR c.opened_at >= $1) AND ($2::timestamptz IS NULL OR c.opened_at < $2)
	  AND ($3 = '' OR c.brand = $3)
), f AS (
	SELECT conv.*,
		n_out > 0 AS contacted,
		first_reply_at IS NOT NULL AS replied,
		(ostatus = 'written' AND action NOT IN ('opt_out', 'none')) AS resolved,
		(ostatus = 'written' AND action IN ('reattempt', 'address_update', 'prepaid')) AS rescued,
		(ostatus = 'written' AND action = 'rto') AS rto,
		(owner = 'human' OR EXISTS (SELECT 1 FROM timeline_events t WHERE t.conversation_id = conv.id
			AND t.type = 'takeover.started')) AS taken_over,
		(state = 'OPTED_OUT' OR 'opted_out' = ANY(flags)) AS opted_out,
		((ostatus IN ('confirmed', 'pending_tms', 'written') AND action NOT IN ('opt_out', 'none')) OR EXISTS (SELECT 1 FROM timeline_events t
			WHERE t.conversation_id = conv.id AND t.type = 'outcome.confirmed')) AS confirmed
	FROM conv
)`

// TTRBuckets are the histogram upper bounds in seconds; slower resolutions
// land in the last bucket.
var TTRBuckets = []int{60, 300, 900, 1800, 3600, 7200, 14400, 28800, 86400}

// QueryMetrics computes the grouped counters and the window totals.
func QueryMetrics(ctx context.Context, q DBTX, f MetricsFilter) ([]MetricsGroup, MetricsTotals, error) {
	args := []any{f.From, f.To, f.Brand}
	rows, err := q.Query(ctx, metricsConvCTE+`
	SELECT CASE WHEN grouping(reason_code) = 0 THEN 'reason' WHEN grouping(language) = 0 THEN 'language'
	            WHEN grouping(brand) = 0 THEN 'brand' ELSE '' END,
		coalesce(CASE WHEN grouping(reason_code) = 0 THEN reason_code WHEN grouping(language) = 0 THEN language
		              WHEN grouping(brand) = 0 THEN brand END, ''),
		count(*), count(*) FILTER (WHERE contacted), count(*) FILTER (WHERE replied), count(*) FILTER (WHERE resolved),
		count(*) FILTER (WHERE rescued), count(*) FILTER (WHERE rto), count(*) FILTER (WHERE taken_over),
		count(*) FILTER (WHERE opted_out), count(*) FILTER (WHERE confirmed), coalesce(sum(n_out), 0)::bigint
	FROM f GROUP BY GROUPING SETS ((), (reason_code), (language), (brand))`, args...)
	if err != nil {
		return nil, MetricsTotals{}, fmt.Errorf("store: metrics: %w", err)
	}
	var groups []MetricsGroup
	for rows.Next() {
		var g MetricsGroup
		if err := rows.Scan(&g.Dim, &g.Key, &g.Total, &g.Contacted, &g.Replied, &g.Resolved, &g.Rescued, &g.RTO,
			&g.TakenOver, &g.OptedOut, &g.Confirmed, &g.OutboundMs); err != nil {
			rows.Close()
			return nil, MetricsTotals{}, err
		}
		groups = append(groups, g)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, MetricsTotals{}, err
	}

	var t MetricsTotals
	err = q.QueryRow(ctx, metricsConvCTE+`, ttr AS (
		SELECT extract(epoch FROM (resolved_at - coalesce(first_out, opened_at)))::float8 AS s
		FROM f WHERE resolved AND resolved_at IS NOT NULL
	)
	SELECT
		(SELECT count(*) FROM ndr_events n WHERE NOT EXISTS (SELECT 1 FROM conversations c WHERE c.ndr_event_id = n.id)
			AND ($1::timestamptz IS NULL OR n.received_at >= $1) AND ($2::timestamptz IS NULL OR n.received_at < $2)
			AND ($3 = '' OR n.brand = $3)),
		(SELECT coalesce(sum(l.cost_inr), 0)::float8 FROM llm_calls l WHERE l.conversation_id IN (SELECT id FROM conv)),
		(SELECT count(*) FROM messages m WHERE m.direction = 'in' AND m.conversation_id IN (SELECT id FROM conv)),
		(SELECT count(DISTINCT l.message_id) FROM llm_calls l JOIN messages m ON m.id = l.message_id
			WHERE m.direction = 'in' AND l.conversation_id IN (SELECT id FROM conv)),
		(SELECT percentile_cont(0.5) WITHIN GROUP (ORDER BY greatest(s, 0)) FROM ttr),
		(SELECT percentile_cont(0.9) WITHIN GROUP (ORDER BY greatest(s, 0)) FROM ttr)`, args...).
		Scan(&t.NDRsWithoutConversation, &t.LLMCostINR, &t.InboundTurns, &t.LLMTurns, &t.MedianTTR, &t.P90TTR)
	if err != nil {
		return nil, MetricsTotals{}, fmt.Errorf("store: metrics totals: %w", err)
	}

	edges := make([]int32, len(TTRBuckets))
	for i, b := range TTRBuckets {
		edges[i] = int32(b)
	}
	hrows, err := q.Query(ctx, metricsConvCTE+`, ttr AS (
		SELECT extract(epoch FROM (resolved_at - coalesce(first_out, opened_at)))::float8 AS s
		FROM f WHERE resolved AND resolved_at IS NOT NULL
	)
	SELECT coalesce((SELECT min(e) FROM unnest($4::int[]) e WHERE e >= ttr.s), $5::int) AS b, count(*)
	FROM ttr GROUP BY b`, append(args, edges, edges[len(edges)-1])...)
	if err != nil {
		return nil, MetricsTotals{}, fmt.Errorf("store: ttr histogram: %w", err)
	}
	defer hrows.Close()
	t.TTRHistogram = map[int]int64{}
	for hrows.Next() {
		var b int
		var n int64
		if err := hrows.Scan(&b, &n); err != nil {
			return nil, MetricsTotals{}, err
		}
		t.TTRHistogram[b] = n
	}
	return groups, t, hrows.Err()
}

// ---- resilience ----

// TMSCallAgg aggregates tms_calls since a point in time.
type TMSCallAgg struct {
	Total    int64
	ByStatus map[string]int64 // "200", "429", "500"…, "error" for no response
	Retries  int64            // attempts beyond the first
}

// QueryTMSCallAgg aggregates tms_calls at or after since.
func QueryTMSCallAgg(ctx context.Context, q DBTX, since time.Time) (TMSCallAgg, error) {
	rows, err := q.Query(ctx, `SELECT coalesce(status::text, 'error'), count(*), count(*) FILTER (WHERE attempt > 1)
		FROM tms_calls WHERE at >= $1 GROUP BY 1`, since)
	if err != nil {
		return TMSCallAgg{}, fmt.Errorf("store: tms call agg: %w", err)
	}
	defer rows.Close()
	a := TMSCallAgg{ByStatus: map[string]int64{}}
	for rows.Next() {
		var st string
		var n, r int64
		if err := rows.Scan(&st, &n, &r); err != nil {
			return TMSCallAgg{}, err
		}
		a.ByStatus[st] = n
		a.Total += n
		a.Retries += r
	}
	return a, rows.Err()
}

// RecentTMSCall is one row of the Resilience page's live call log.
type RecentTMSCall struct {
	At        time.Time `json:"at"`
	Method    string    `json:"method"`
	Path      string    `json:"path"`
	Status    int       `json:"status"` // 0 = no response
	Attempt   int       `json:"attempt"`
	LatencyMS int       `json:"latency_ms"`
}

// ListRecentTMSCalls returns the newest calls first.
func ListRecentTMSCalls(ctx context.Context, q DBTX, limit int) ([]RecentTMSCall, error) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	rows, err := q.Query(ctx, `SELECT at, method, path, coalesce(status, 0), attempt, latency_ms FROM tms_calls
		ORDER BY at DESC, id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("store: recent tms calls: %w", err)
	}
	defer rows.Close()
	out := []RecentTMSCall{}
	for rows.Next() {
		var c RecentTMSCall
		if err := rows.Scan(&c.At, &c.Method, &c.Path, &c.Status, &c.Attempt, &c.LatencyMS); err != nil {
			return nil, err
		}
		c.At = c.At.UTC()
		out = append(out, c)
	}
	return out, rows.Err()
}

// WriteCounters are the ledger counters on the Resilience page.
//
// DuplicatesPrevented counts writes whose outcome was unknown (timeout,
// 5xx, lost response, mismatched cached body) and that read-back then found
// ALREADY APPLIED on the TMS (timeline events tms.write.reconciled with
// evidence note_tag / state / baseline). Each one is a write that a naive
// "retry on error" client would have sent a second time. Writes settled by
// a later same-key response (evidence "response") are not counted, nor are
// writes read back as not-landed and then re-sent.
type WriteCounters struct {
	Succeeded           int64 `json:"succeeded"`
	Reconciled          int64 `json:"reconciled"`
	Pending             int64 `json:"pending"`
	Rejected            int64 `json:"rejected"`
	Failed              int64 `json:"failed"`
	DuplicatesPrevented int64 `json:"duplicates_prevented"`
}

// QueryWriteCounters reads the ledger counters (all time).
func QueryWriteCounters(ctx context.Context, q DBTX) (WriteCounters, error) {
	var w WriteCounters
	err := q.QueryRow(ctx, `SELECT
		count(*) FILTER (WHERE status = 'SUCCEEDED'),
		count(*) FILTER (WHERE status = 'SUCCEEDED_RECONCILED'),
		count(*) FILTER (WHERE status IN ('PENDING', 'SENT', 'AMBIGUOUS', 'PENDING_RECONCILE')),
		count(*) FILTER (WHERE status = 'REJECTED'),
		count(*) FILTER (WHERE status = 'FAILED'),
		(SELECT count(*) FROM timeline_events t WHERE t.type = 'tms.write.reconciled'
			AND coalesce(t.masked_payload_json->>'evidence', '') NOT IN ('', 'response'))
		FROM tms_writes`).Scan(&w.Succeeded, &w.Reconciled, &w.Pending, &w.Rejected, &w.Failed, &w.DuplicatesPrevented)
	if err != nil {
		return WriteCounters{}, fmt.Errorf("store: write counters: %w", err)
	}
	return w, nil
}
