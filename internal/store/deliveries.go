package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Delivery results (delivery_results.result, migration 0009).
const (
	DeliveryDelivered = "delivered"
	DeliveryFailed    = "failed"
	DeliveryReturned  = "returned"
)

// lastBookingCTE is the booking that counts per conversation: the newest
// re-attempt that is in the TMS, unless a return was booked after it.
const lastBookingCTE = `last AS (
	SELECT DISTINCT ON (w.conversation_id) w.id, w.conversation_id, w.tenant_id, w.awb, w.action,
		coalesce(w.note_tag, '') AS note_tag, coalesce(w.payload_json->>'date', '') AS day
	FROM tms_writes w
	WHERE w.action IN ('reattempt', 'rto') AND w.status IN ('SUCCEEDED', 'SUCCEEDED_RECONCILED')
	ORDER BY w.conversation_id, w.created_at DESC, w.revision DESC
)`

// DueDelivery is a booked re-attempt whose day is over and whose result is
// still unknown.
type DueDelivery struct {
	WriteID, ConversationID, TenantID, AWB, NoteTag string
	Day                                             string // YYYY-MM-DD (IST)
}

// ListDueDeliveries returns bookings for days in [fromDay, beforeDay) without
// a result that were not looked up since checkedBefore, never-checked first.
// Eval conversations are left out: their TMS key is not ours to spend.
func ListDueDeliveries(ctx context.Context, q DBTX, fromDay, beforeDay string, checkedBefore time.Time, limit int) ([]DueDelivery, error) {
	rows, err := q.Query(ctx, `WITH `+lastBookingCTE+`
		SELECT l.id::text, l.conversation_id::text, l.tenant_id::text, l.awb, l.note_tag, l.day
		FROM last l JOIN conversations c ON c.id = l.conversation_id
		LEFT JOIN delivery_results d ON d.write_id = l.id
		WHERE l.action = 'reattempt' AND c.channel <> 'eval' AND l.day >= $1 AND l.day < $2
		  AND d.result IS NULL AND (d.checked_at IS NULL OR d.checked_at < $3)
		ORDER BY d.checked_at NULLS FIRST, l.day, l.id LIMIT $4`, fromDay, beforeDay, checkedBefore, limit)
	if err != nil {
		return nil, fmt.Errorf("store: due deliveries: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[DueDelivery])
	if err != nil {
		return nil, fmt.Errorf("store: due deliveries: %w", err)
	}
	return out, nil
}

// SaveDeliveryResult records one look-up; result "" means nothing reported
// yet. A result, once known, is never changed: changed is true only for the
// look-up that found it.
func SaveDeliveryResult(ctx context.Context, q DBTX, writeID, result string, resultAt, now time.Time) (changed bool, err error) {
	var res, at any
	if result != "" {
		res, at = result, resultAt
	}
	err = q.QueryRow(ctx, `INSERT INTO delivery_results AS d (write_id, result, result_at, checked_at) VALUES ($1::uuid, $2, $3, $4)
		ON CONFLICT (write_id) DO UPDATE SET result = excluded.result, result_at = excluded.result_at,
			checks = d.checks + 1, checked_at = excluded.checked_at
		WHERE d.result IS NULL
		RETURNING d.result IS NOT NULL`, writeID, res, at, now).Scan(&changed)
	if errors.Is(err, pgx.ErrNoRows) { // somebody else recorded it first
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("store: delivery result: %w", err)
	}
	return changed, nil
}

// DeliveryCounts are the results of the bookings of a metrics window.
type DeliveryCounts struct {
	Delivered, Failed, Returned int64
	Waiting                     int64 // booked, no result known
}

// QueryDeliveryCounts counts them, without eval conversations: those are never
// looked up (ListDueDeliveries), so they would wait forever.
func QueryDeliveryCounts(ctx context.Context, q DBTX, f MetricsFilter) (DeliveryCounts, error) {
	var c DeliveryCounts
	err := q.QueryRow(ctx, `WITH `+lastBookingCTE+`
		SELECT count(*) FILTER (WHERE d.result = 'delivered'), count(*) FILTER (WHERE d.result = 'failed'),
			count(*) FILTER (WHERE d.result = 'returned'), count(*) FILTER (WHERE d.result IS NULL)
		FROM last l JOIN conversations c ON c.id = l.conversation_id
		LEFT JOIN delivery_results d ON d.write_id = l.id
		WHERE l.action = 'reattempt' AND c.channel <> 'eval'
		  AND ($1::timestamptz IS NULL OR c.opened_at >= $1) AND ($2::timestamptz IS NULL OR c.opened_at < $2)
		  AND ($3 = '' OR c.brand = $3)`, f.From, f.To, f.Brand).Scan(&c.Delivered, &c.Failed, &c.Returned, &c.Waiting)
	if err != nil {
		return DeliveryCounts{}, fmt.Errorf("store: delivery counts: %w", err)
	}
	return c, nil
}
