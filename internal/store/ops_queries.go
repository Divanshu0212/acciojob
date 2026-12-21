package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Divanshu0212/acciojob/internal/tms"
)

// Console queue queries (docs/api-contract.md, GET /api/ops/conversations).

// RescueActions are the outcome actions that count as "rescued" (the
// outcome=rescued filter alias and the metrics definition).
var RescueActions = []string{"reattempt", "address_update", "prepaid"}

// ConvFilter selects conversations for the console queue. Empty slices
// mean "any". Every list is OR-ed within itself and AND-ed with the rest.
type ConvFilter struct {
	States    []string
	Reasons   []string
	Languages []string
	Brands    []string
	Flags     []string // any of
	Outcomes  []string // outcome actions; "rescued" expands, "none" = no outcome
	AWBPrefix string   // case-insensitive prefix match on the AWB
}

// ConvCursor is the keyset position after the last row of a page:
// ORDER BY priority DESC, last_activity_at DESC, id ASC.
type ConvCursor struct {
	Priority     float64
	LastActivity time.Time
	ID           string
}

// ConvSummaryRow is one queue row (conversation + its NDR + last message).
// CustomerName, Phone and Address are PII: they are loaded for the detail
// view only and must never be logged.
type ConvSummaryRow struct {
	ID                 string
	TenantID           string
	NDREventID         string
	AWB                string
	Brand              string
	ReasonCode         string
	CourierRemark      string
	Language           string
	State              string
	Owner              string
	Outcome            json.RawMessage // nil when none
	CODAmount          int64
	AttemptNo          int
	Priority           float64
	Flags              []string
	AttemptedAt        *time.Time
	OpenedAt           time.Time
	LastMessageAt      *time.Time
	LastMessagePreview *string
	SLADueAt           *time.Time
	ResolvedAt         *time.Time
	LastActivityAt     time.Time
	UpdatedAt          time.Time
	Slots              json.RawMessage

	CustomerName string
	Phone        string
	City         string
	Pincode      string
	Address      tms.Address
	Items        []tms.Item
}

// PriorityExpr is the queue priority: the ingestor's ₹-at-risk score when
// set, else COD amount with a 1.5x boost from the second attempt on.
const PriorityExpr = `coalesce(n.priority_score, n.cod_amount::float8 * CASE WHEN n.attempt_no >= 2 THEN 1.5 ELSE 1 END)`

// SLAExpr is when the next human/agent action is due: none once the
// conversation is finished; 30 minutes after hand-off for conversations
// waiting on the desk; otherwise the next no-reply timer (reminder/handoff).
const SLAExpr = `CASE
	WHEN c.state IN ('RESOLVED', 'CLOSED', 'CLOSED_ABUSE', 'OPTED_OUT') THEN NULL
	WHEN c.owner = 'agent' AND (c.state IN ('HANDED_TO_OPS', 'QUEUED') OR 'needs_human' = ANY(c.flags))
		THEN coalesce(c.handed_off_at, c.updated_at) + interval '30 minutes'
	ELSE coalesce(c.reminder_at, c.handoff_at) END`

const summarySelect = `SELECT c.id, c.tenant_id, c.ndr_event_id, c.awb, c.brand, c.reason_code, coalesce(n.courier_remark, ''),
	c.language, c.state, c.owner, c.outcome_json, n.cod_amount, n.attempt_no, ` + PriorityExpr + ` AS priority, c.flags,
	n.attempted_at, c.opened_at, lm.created_at, left(lm.text, 120), ` + SLAExpr + `, c.resolved_at, c.last_activity_at,
	c.updated_at, c.slots_json, coalesce(n.customer_name, ''), coalesce(n.phone, ''), coalesce(n.city, ''),
	coalesce(n.pincode, ''), n.address_json, n.items_json
FROM conversations c
JOIN ndr_events n ON n.id = c.ndr_event_id
LEFT JOIN LATERAL (SELECT m.created_at, m.text FROM messages m
	WHERE m.conversation_id = c.id AND m.status <> 'draft' ORDER BY m.seq DESC LIMIT 1) lm ON true`

func scanSummary(row pgx.Row) (ConvSummaryRow, error) {
	var s ConvSummaryRow
	var outcome, addr, items []byte
	err := row.Scan(&s.ID, &s.TenantID, &s.NDREventID, &s.AWB, &s.Brand, &s.ReasonCode, &s.CourierRemark, &s.Language,
		&s.State, &s.Owner, &outcome, &s.CODAmount, &s.AttemptNo, &s.Priority, &s.Flags, &s.AttemptedAt, &s.OpenedAt,
		&s.LastMessageAt, &s.LastMessagePreview, &s.SLADueAt, &s.ResolvedAt, &s.LastActivityAt, &s.UpdatedAt, &s.Slots,
		&s.CustomerName, &s.Phone, &s.City, &s.Pincode, &addr, &items)
	if err != nil {
		return ConvSummaryRow{}, NotFound(err)
	}
	if len(outcome) > 0 && string(outcome) != "null" {
		s.Outcome = outcome
	}
	if s.Flags == nil {
		s.Flags = []string{}
	}
	_ = json.Unmarshal(addr, &s.Address)
	_ = json.Unmarshal(items, &s.Items)
	return s, nil
}

// escapeLike escapes LIKE metacharacters (backslash is the default escape).
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

func (f ConvFilter) where(args *[]any) []string {
	var w []string
	add := func(cond string, v any) {
		*args = append(*args, v)
		w = append(w, fmt.Sprintf(cond, len(*args)))
	}
	if len(f.States) > 0 {
		add("c.state = ANY($%d::text[])", f.States)
	}
	if len(f.Reasons) > 0 {
		add("c.reason_code = ANY($%d::text[])", f.Reasons)
	}
	if len(f.Languages) > 0 {
		add("c.language = ANY($%d::text[])", f.Languages)
	}
	if len(f.Brands) > 0 {
		add("c.brand = ANY($%d::text[])", f.Brands)
	}
	if len(f.Flags) > 0 {
		add("c.flags && $%d::text[]", f.Flags)
	}
	if len(f.Outcomes) > 0 {
		var acts []string
		for _, o := range f.Outcomes {
			if o == "rescued" {
				acts = append(acts, RescueActions...)
			} else {
				acts = append(acts, o)
			}
		}
		add("coalesce(c.outcome_json->>'action', 'none') = ANY($%d::text[])", acts)
	}
	if p := strings.TrimSpace(f.AWBPrefix); p != "" {
		add("c.awb ILIKE $%d", escapeLike(p)+"%")
	}
	return w
}

// ListConversationSummaries returns one page of the queue (limit rows after
// cursor, nil = first page), the cursor for the next page (nil when this is
// the last) and the total number of rows matching f.
func ListConversationSummaries(ctx context.Context, q DBTX, f ConvFilter, after *ConvCursor, limit int) ([]ConvSummaryRow, *ConvCursor, int, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	var args []any
	conds := f.where(&args)
	countSQL := `SELECT count(*) FROM conversations c JOIN ndr_events n ON n.id = c.ndr_event_id`
	if len(conds) > 0 {
		countSQL += " WHERE " + strings.Join(conds, " AND ")
	}
	var total int
	if err := q.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
		return nil, nil, 0, fmt.Errorf("store: count conversations: %w", err)
	}
	if after != nil {
		args = append(args, after.Priority, after.LastActivity, after.ID)
		n := len(args)
		conds = append(conds, fmt.Sprintf(`(%[1]s < $%[2]d OR (%[1]s = $%[2]d AND (c.last_activity_at < $%[3]d
			OR (c.last_activity_at = $%[3]d AND c.id > $%[4]d::uuid))))`, PriorityExpr, n-2, n-1, n))
	}
	sql := summarySelect
	if len(conds) > 0 {
		sql += " WHERE " + strings.Join(conds, " AND ")
	}
	args = append(args, limit+1)
	sql += fmt.Sprintf(" ORDER BY priority DESC, c.last_activity_at DESC, c.id LIMIT $%d", len(args))
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, nil, 0, fmt.Errorf("store: list conversations: %w", err)
	}
	defer rows.Close()
	out := make([]ConvSummaryRow, 0, limit)
	for rows.Next() {
		s, err := scanSummary(rows)
		if err != nil {
			return nil, nil, 0, err
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, 0, err
	}
	var next *ConvCursor
	if len(out) > limit {
		out = out[:limit]
		last := out[limit-1]
		next = &ConvCursor{Priority: last.Priority, LastActivity: last.LastActivityAt, ID: last.ID}
	}
	return out, next, total, nil
}

// GetConversationSummary loads one queue row (with detail columns).
func GetConversationSummary(ctx context.Context, q DBTX, id string) (ConvSummaryRow, error) {
	if !looksLikeUUID(id) {
		return ConvSummaryRow{}, ErrNotFound
	}
	return scanSummary(q.QueryRow(ctx, summarySelect+` WHERE c.id = $1`, id))
}

// LLMCallRow is one llm_calls row as JSON (to_jsonb), so columns added by
// later migrations (e.g. a masked prompt) show up without a code change.
type LLMCallRow struct {
	At  time.Time
	Row map[string]any
}

// ListLLMCallRows returns a conversation's LLM calls, oldest first.
func ListLLMCallRows(ctx context.Context, q DBTX, convID string) ([]LLMCallRow, error) {
	if !looksLikeUUID(convID) {
		return nil, nil
	}
	rows, err := q.Query(ctx, `SELECT l.at, to_jsonb(l) FROM llm_calls l WHERE l.conversation_id = $1 ORDER BY l.at, l.id`, convID)
	if err != nil {
		return nil, fmt.Errorf("store: list llm calls: %w", err)
	}
	defer rows.Close()
	var out []LLMCallRow
	for rows.Next() {
		var r LLMCallRow
		var raw []byte
		if err := rows.Scan(&r.At, &raw); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(raw, &r.Row)
		out = append(out, r)
	}
	return out, rows.Err()
}

// LockNSSettings serialises read-modify-write of app_settings.
const LockNSSettings int32 = 3

// UpdateSettings applies fn to the stored Settings and saves the result in
// one transaction, serialised against other updaters.
func UpdateSettings(ctx context.Context, s *Store, by string, now time.Time, fn func(*Settings) error) (Settings, error) {
	var out Settings
	err := s.WithTx(ctx, func(tx pgx.Tx) error {
		if err := lockXact(ctx, tx, LockNSSettings, SettingsKey); err != nil {
			return err
		}
		cur, err := GetSettings(ctx, tx)
		if err != nil {
			return err
		}
		if err := fn(&cur); err != nil {
			return err
		}
		if err := SetSettings(ctx, tx, cur, by, now); err != nil {
			return err
		}
		out = cur
		return nil
	})
	return out, err
}
