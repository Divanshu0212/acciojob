package store

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Divanshu0212/acciojob/internal/tms"
)

// Console queue queries (docs/api-contract.md, GET /api/ops/conversations).
//
// The live queue is one list of two kinds of row: conversations, and
// ingested NDRs that nobody has contacted yet ("waiting" rows, state QUEUED,
// ConvSummaryRow.Waiting set). Both are filtered, ordered and paged together
// in SQL, so the page never loads the whole queue.

// RescueActions are the outcome actions that count as "rescued" (the
// outcome=rescued filter alias and the metrics definition).
var RescueActions = []string{"reattempt", "address_update", "prepaid"}

// Queue views: every row is in exactly one, so the console's tab counts add
// up to the total.
const (
	ViewWaiting    = "waiting"     // not contacted; may be contacted now
	ViewScheduled  = "scheduled"   // not contacted; held until the contact window opens
	ViewInProgress = "in_progress" // conversation open, nobody is blocked on the desk
	ViewNeedsHuman = "needs_human" // open and blocked until a person picks it up
	ViewDone       = "done"        // resolved, closed or opted out
)

// Queue orders (ConvFilter.Sort). "" is SortPriority.
const (
	SortPriority = "priority" // ₹ at risk, highest first
	SortSLA      = "sla"      // due soonest first
	SortOldest   = "oldest"   // earliest delivery attempt first
	SortRecent   = "recent"   // latest activity first
)

// ValidSort reports a known ConvFilter.Sort.
func ValidSort(s string) bool {
	switch s {
	case "", SortPriority, SortSLA, SortOldest, SortRecent:
		return true
	}
	return false
}

// ValidView reports a known queue view.
func ValidView(v string) bool {
	switch v {
	case ViewWaiting, ViewScheduled, ViewInProgress, ViewNeedsHuman, ViewDone:
		return true
	}
	return false
}

// WaitingScope selects the not-yet-contacted NDRs that belong in the queue.
type WaitingScope struct {
	TenantID string // the ingested tenant; "" = no waiting rows (ingestion off)
	Now      time.Time
	// OpensAt is when the contact window next opens; Now while it is open.
	OpensAt time.Time
}

// ConvFilter selects rows for the console queue. Empty slices mean "any".
// Every list is OR-ed within itself and AND-ed with the rest.
type ConvFilter struct {
	Views     []string
	States    []string
	Reasons   []string
	Languages []string
	Brands    []string
	Flags     []string // any of
	Outcomes  []string // outcome actions; "rescued" expands, "none" = no outcome
	AWBPrefix string   // case-insensitive prefix match on the AWB
	// ResolvedFrom keeps conversations resolved at or after this time.
	ResolvedFrom *time.Time
	Sort         string // Sort*; "" = priority
	Waiting      WaitingScope
}

// ConvCursor is the keyset position after the last row of a page:
// ORDER BY key DESC, last_activity_at DESC, id ASC (key = the sort key).
type ConvCursor struct {
	Key          float64
	LastActivity time.Time
	ID           string
}

// WaitingInfo is set on rows that are NDRs without a conversation.
type WaitingInfo struct {
	Source        string
	ContactableAt time.Time // when the SLA clock started
	GhostSignals  []string
	StartFailed   bool // automatic starts gave up; a person can retry
	LanguageKnown bool // false: the NDR names no language we speak
}

// ConvSummaryRow is one queue row (conversation + its NDR + last message,
// or an NDR waiting for its first contact: then ID is the NDR event id).
// CustomerName, Phone and Address are PII: they are loaded for the detail
// view only and must never be logged.
type ConvSummaryRow struct {
	ID                 string
	Waiting            *WaitingInfo
	View               string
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

	sortKey float64
}

// SLAExpr is when the next human/agent action is due: none once the
// conversation is finished; 30 minutes after hand-off for conversations
// waiting on the desk; otherwise the next no-reply timer (reminder/handoff).
const SLAExpr = `CASE
	WHEN c.state IN ('RESOLVED', 'CLOSED', 'CLOSED_ABUSE', 'OPTED_OUT') THEN NULL
	WHEN c.owner = 'agent' AND (c.state IN ('HANDED_TO_OPS', 'QUEUED') OR 'needs_human' = ANY(c.flags))
		THEN coalesce(c.handed_off_at, c.updated_at) + interval '30 minutes'
	ELSE coalesce(c.reminder_at, c.handoff_at) END`

// waitingSLAExpr is the first-contact target of a waiting NDR (30 minutes
// from contactable_at, docs/discovery.md "Contact SLA").
const waitingSLAExpr = `(n.contactable_at + interval '30 minutes')`

// convViewExpr puts a conversation in one queue view. A conversation a
// person has taken over is in progress: nobody is waiting for the desk.
const convViewExpr = `CASE
	WHEN c.state IN ('RESOLVED', 'CLOSED', 'CLOSED_ABUSE', 'OPTED_OUT') THEN 'done'
	WHEN c.owner = 'agent' AND (c.state IN ('HANDED_TO_OPS', 'QUEUED')
		OR c.flags && ARRAY['needs_human', 'awaiting_approval']::text[]) THEN 'needs_human'
	ELSE 'in_progress' END`

// waitingLangExpr is the language the first message will use (the engine's
// replyLang: anything it does not know opens in English).
const waitingLangExpr = `CASE lower(btrim(coalesce(n.preferred_language, '')))
	WHEN 'hinglish' THEN 'hinglish' WHEN 'hi' THEN 'hi' WHEN 'hindi' THEN 'hi' WHEN 'ta' THEN 'ta' WHEN 'tamil' THEN 'ta'
	WHEN 'tanglish' THEN 'tanglish' ELSE 'en' END`

const waitingLangKnownExpr = `lower(btrim(coalesce(n.preferred_language, ''))) IN
	('en', 'english', 'hinglish', 'hi', 'hindi', 'ta', 'tamil', 'tanglish')`

// waitingCond is an NDR nobody has contacted: scored by the ingestor, still
// open in the TMS as last seen, no conversation, and not skipped for good.
// NDRs whose automatic start kept failing stay: a person can retry them.
const waitingCond = `n.contactable_at IS NOT NULL AND coalesce(n.tms_status, 'open') <> 'closed'
	AND (n.contact_skipped IS NULL OR n.contact_skipped = '` + SkipStartFailed + `')
	AND NOT EXISTS (SELECT 1 FROM conversations x WHERE x.ndr_event_id = n.id)`

var convSelect = `SELECT c.id AS id, false AS waiting, ` + convViewExpr + ` AS view, c.tenant_id, c.ndr_event_id, c.awb, c.brand,
	c.reason_code, coalesce(n.courier_remark, ''), c.language, c.state, c.owner, c.outcome_json, n.cod_amount, n.attempt_no,
	` + PriorityExpr + ` AS priority, c.flags, n.attempted_at, c.opened_at, lm.created_at, left(lm.text, 160),
	` + SLAExpr + `, c.resolved_at, c.last_activity_at AS la, c.updated_at, c.slots_json, coalesce(n.customer_name, ''),
	coalesce(n.phone, ''), coalesce(n.city, ''), coalesce(n.pincode, ''), n.address_json, n.items_json,
	n.source, n.contactable_at, n.ghost_signals, false, true`

const convFrom = ` JOIN ndr_events n ON n.id = c.ndr_event_id
LEFT JOIN LATERAL (SELECT m.created_at, m.text FROM messages m
	WHERE m.conversation_id = c.id AND m.status <> 'draft' ORDER BY m.seq DESC LIMIT 1) lm ON true`

// waitingSelect has the same columns as convSelect; view is an SQL expression.
func waitingSelect(view string) string {
	return `SELECT n.id AS id, true AS waiting, ` + view + ` AS view, n.tenant_id, n.id, n.awb, n.brand,
	n.reason_code, coalesce(n.courier_remark, ''), ` + waitingLangExpr + `, 'QUEUED', 'agent', NULL::jsonb, n.cod_amount, n.attempt_no,
	` + PriorityExpr + ` AS priority, '{}'::text[], n.attempted_at, n.received_at, NULL::timestamptz, NULL::text,
	` + waitingSLAExpr + `, NULL::timestamptz, n.received_at AS la, n.updated_at, NULL::jsonb, coalesce(n.customer_name, ''),
	coalesce(n.phone, ''), coalesce(n.city, ''), coalesce(n.pincode, ''), n.address_json, n.items_json,
	n.source, n.contactable_at, n.ghost_signals, coalesce(n.contact_skipped = '` + SkipStartFailed + `', false),
	` + waitingLangKnownExpr
}

func scanSummary(row pgx.Row) (ConvSummaryRow, error) {
	var s ConvSummaryRow
	var w WaitingInfo
	var waiting bool
	var contactable *time.Time
	var outcome, addr, items []byte
	err := row.Scan(&s.ID, &waiting, &s.View, &s.TenantID, &s.NDREventID, &s.AWB, &s.Brand, &s.ReasonCode, &s.CourierRemark,
		&s.Language, &s.State, &s.Owner, &outcome, &s.CODAmount, &s.AttemptNo, &s.Priority, &s.Flags, &s.AttemptedAt,
		&s.OpenedAt, &s.LastMessageAt, &s.LastMessagePreview, &s.SLADueAt, &s.ResolvedAt, &s.LastActivityAt, &s.UpdatedAt,
		&s.Slots, &s.CustomerName, &s.Phone, &s.City, &s.Pincode, &addr, &items,
		&w.Source, &contactable, &w.GhostSignals, &w.StartFailed, &w.LanguageKnown, &s.sortKey)
	if err != nil {
		return ConvSummaryRow{}, NotFound(err)
	}
	if waiting {
		if contactable != nil {
			w.ContactableAt = *contactable
		}
		if w.GhostSignals == nil {
			w.GhostSignals = []string{}
		}
		s.Waiting = &w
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

func querySummaries(ctx context.Context, q DBTX, sql string, args ...any) ([]ConvSummaryRow, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list queue: %w", err)
	}
	defer rows.Close()
	out := []ConvSummaryRow{}
	for rows.Next() {
		s, err := scanSummary(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// escapeLike escapes LIKE metacharacters (backslash is the default escape).
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// sqlArgs collects query arguments and hands out their placeholders.
type sqlArgs []any

func (a *sqlArgs) add(v any) string {
	*a = append(*a, v)
	return fmt.Sprintf("$%d", len(*a))
}

// shared are the conditions on NDR columns, the same for both kinds of row.
func (f ConvFilter) shared(a *sqlArgs) []string {
	var w []string
	if len(f.Reasons) > 0 {
		w = append(w, "n.reason_code = ANY("+a.add(f.Reasons)+"::text[])")
	}
	if len(f.Brands) > 0 {
		w = append(w, "n.brand = ANY("+a.add(f.Brands)+"::text[])")
	}
	if p := strings.TrimSpace(f.AWBPrefix); p != "" {
		w = append(w, "n.awb ILIKE "+a.add(escapeLike(p)+"%"))
	}
	return w
}

// convConds selects conversations; ok=false when f can only match waiting NDRs.
func (f ConvFilter) convConds(a *sqlArgs) (conds []string, ok bool) {
	views := slices.DeleteFunc(slices.Clone(f.Views), func(v string) bool { return v == ViewWaiting || v == ViewScheduled })
	if len(f.Views) > 0 && len(views) == 0 {
		return nil, false
	}
	conds = f.shared(a)
	if len(views) > 0 {
		conds = append(conds, "("+convViewExpr+") = ANY("+a.add(views)+"::text[])")
	}
	if len(f.States) > 0 {
		conds = append(conds, "c.state = ANY("+a.add(f.States)+"::text[])")
	}
	if len(f.Languages) > 0 {
		conds = append(conds, "c.language = ANY("+a.add(f.Languages)+"::text[])")
	}
	if len(f.Flags) > 0 {
		conds = append(conds, "c.flags && "+a.add(f.Flags)+"::text[]")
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
		conds = append(conds, "coalesce(c.outcome_json->>'action', 'none') = ANY("+a.add(acts)+"::text[])")
	}
	if f.ResolvedFrom != nil {
		conds = append(conds, "c.resolved_at >= "+a.add(*f.ResolvedFrom))
	}
	return conds, true
}

// viewExpr is the view of a waiting NDR: scheduled while its first contact
// has to wait for the contact window.
func (w WaitingScope) viewExpr(a *sqlArgs) string {
	if w.OpensAt.IsZero() {
		w.OpensAt = w.Now
	}
	return "CASE WHEN greatest(n.contactable_at, " + a.add(w.OpensAt) + "::timestamptz) <= " + a.add(w.Now) +
		"::timestamptz THEN 'waiting' ELSE 'scheduled' END"
}

// waitingConds selects waiting NDRs; ok=false when f cannot match any (they
// have no flags, no outcome and no resolution, and their state is QUEUED).
func (f ConvFilter) waitingConds(a *sqlArgs) (conds []string, ok bool) {
	var views []string
	for _, v := range f.Views {
		if v == ViewWaiting || v == ViewScheduled {
			views = append(views, v)
		}
	}
	switch {
	case f.Waiting.TenantID == "",
		len(f.Views) > 0 && len(views) == 0,
		len(f.States) > 0 && !slices.Contains(f.States, StateQueued),
		len(f.Outcomes) > 0 && !slices.Contains(f.Outcomes, "none"),
		len(f.Flags) > 0, f.ResolvedFrom != nil:
		return nil, false
	}
	conds = append([]string{"n.tenant_id = " + a.add(f.Waiting.TenantID), waitingCond}, f.shared(a)...)
	if len(f.Languages) > 0 {
		conds = append(conds, "("+waitingLangExpr+") = ANY("+a.add(f.Languages)+"::text[])")
	}
	if len(views) > 0 {
		conds = append(conds, "("+f.Waiting.viewExpr(a)+") = ANY("+a.add(views)+"::text[])")
	}
	return conds, true
}

// sortExprs are the sort keys of a conversation and of a waiting NDR; both
// are float8 and always ordered descending, so one cursor fits every order.
func (f ConvFilter) sortExprs() (conv, waiting string) {
	neg := func(ts string) string { return "coalesce(-extract(epoch FROM " + ts + ")::float8, -1e15)" }
	switch f.Sort {
	case SortSLA:
		return neg("(" + SLAExpr + ")"), neg(waitingSLAExpr)
	case SortOldest:
		return neg("coalesce(n.attempted_at, c.opened_at)"), neg("coalesce(n.attempted_at, n.received_at)")
	case SortRecent:
		return "extract(epoch FROM c.last_activity_at)::float8", "extract(epoch FROM n.received_at)::float8"
	}
	return PriorityExpr, PriorityExpr
}

func whereSQL(conds []string) string {
	if len(conds) == 0 {
		return ""
	}
	return " WHERE " + strings.Join(conds, " AND ")
}

// ListConversationSummaries returns one page of the queue (limit rows after
// cursor, nil = first page), the cursor for the next page (nil when this is
// the last) and the total number of rows matching f.
func ListConversationSummaries(ctx context.Context, q DBTX, f ConvFilter, after *ConvCursor, limit int) ([]ConvSummaryRow, *ConvCursor, int, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	var a sqlArgs
	convSort, waitingSort := f.sortExprs()
	var keys []string
	convs, okC := f.convConds(&a)
	if okC {
		keys = append(keys, `SELECT c.id, false AS waiting, (`+convSort+`)::float8 AS k, c.last_activity_at AS la
			FROM conversations c JOIN ndr_events n ON n.id = c.ndr_event_id`+whereSQL(convs))
	}
	ndrs, okN := f.waitingConds(&a)
	if okN {
		keys = append(keys, `SELECT n.id, true AS waiting, (`+waitingSort+`)::float8 AS k, n.received_at AS la
			FROM ndr_events n`+whereSQL(ndrs))
	}
	if len(keys) == 0 {
		return []ConvSummaryRow{}, nil, 0, nil
	}
	matching := "(" + strings.Join(keys, " UNION ALL ") + ") r"
	var total int
	if err := q.QueryRow(ctx, `SELECT count(*) FROM `+matching, a...).Scan(&total); err != nil {
		return nil, nil, 0, fmt.Errorf("store: count queue: %w", err)
	}

	var details []string
	if okC {
		details = append(details, convSelect+`, page.k AS k FROM page JOIN conversations c ON c.id = page.id AND NOT page.waiting`+convFrom)
	}
	if okN {
		details = append(details, waitingSelect(f.Waiting.viewExpr(&a))+
			`, page.k AS k FROM page JOIN ndr_events n ON n.id = page.id AND page.waiting`)
	}
	from := ""
	if after != nil {
		from = fmt.Sprintf(` WHERE r.k < %[1]s OR (r.k = %[1]s AND (r.la < %[2]s OR (r.la = %[2]s AND r.id > %[3]s::uuid)))`,
			a.add(after.Key), a.add(after.LastActivity), a.add(after.ID))
	}
	out, err := querySummaries(ctx, q, `WITH page AS MATERIALIZED (SELECT r.* FROM `+matching+from+
		` ORDER BY r.k DESC, r.la DESC, r.id LIMIT `+a.add(limit+1)+`) `+
		strings.Join(details, " UNION ALL ")+` ORDER BY k DESC, la DESC, id`, a...)
	if err != nil {
		return nil, nil, 0, err
	}
	var next *ConvCursor
	if len(out) > limit {
		out = out[:limit]
		last := out[limit-1]
		next = &ConvCursor{Key: last.sortKey, LastActivity: last.LastActivityAt, ID: last.ID}
	}
	return out, next, total, nil
}

// GetConversationSummary loads one queue row (with detail columns).
func GetConversationSummary(ctx context.Context, q DBTX, id string) (ConvSummaryRow, error) {
	if !looksLikeUUID(id) {
		return ConvSummaryRow{}, ErrNotFound
	}
	return scanSummary(q.QueryRow(ctx, convSelect+`, 0::float8 FROM conversations c`+convFrom+` WHERE c.id = $1`, id))
}

// ListWaitingByID loads the given NDR events that are (still) waiting for a
// first contact, highest priority first.
func ListWaitingByID(ctx context.Context, q DBTX, scope WaitingScope, ids []string) ([]ConvSummaryRow, error) {
	ids = slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return !looksLikeUUID(id) })
	if scope.TenantID == "" || len(ids) == 0 {
		return []ConvSummaryRow{}, nil
	}
	var a sqlArgs
	sql := waitingSelect(scope.viewExpr(&a)) + `, 0::float8 FROM ndr_events n WHERE n.tenant_id = ` + a.add(scope.TenantID) +
		` AND n.id = ANY(` + a.add(ids) + `::uuid[]) AND ` + waitingCond + ` ORDER BY priority DESC, la DESC, id`
	return querySummaries(ctx, q, sql, a...)
}

// QueueCounts is how many rows each queue view holds.
type QueueCounts struct {
	Waiting    int `json:"waiting"`
	Scheduled  int `json:"scheduled"`
	InProgress int `json:"in_progress"`
	NeedsHuman int `json:"needs_human"`
	Done       int `json:"done"`
	// NotContactedCODINR is the COD value of the waiting + scheduled rows.
	NotContactedCODINR int64 `json:"not_contacted_cod_inr"`
}

// CountQueueViews counts the rows matching f in every view (f.Views is ignored).
func CountQueueViews(ctx context.Context, q DBTX, f ConvFilter) (QueueCounts, error) {
	f.Views = nil
	var out QueueCounts
	var a sqlArgs
	var parts []string
	if conds, ok := f.convConds(&a); ok {
		parts = append(parts, `SELECT `+convViewExpr+` AS view, 0::bigint AS cod
			FROM conversations c JOIN ndr_events n ON n.id = c.ndr_event_id`+whereSQL(conds))
	}
	if conds, ok := f.waitingConds(&a); ok {
		parts = append(parts, `SELECT `+f.Waiting.viewExpr(&a)+` AS view, n.cod_amount AS cod FROM ndr_events n`+whereSQL(conds))
	}
	if len(parts) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, `SELECT view, count(*), coalesce(sum(cod), 0)::bigint FROM (`+strings.Join(parts, " UNION ALL ")+`) r GROUP BY view`, a...)
	if err != nil {
		return out, fmt.Errorf("store: count queue views: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var v string
		var n int
		var cod int64
		if err := rows.Scan(&v, &n, &cod); err != nil {
			return out, err
		}
		out.NotContactedCODINR += cod
		switch v {
		case ViewWaiting:
			out.Waiting = n
		case ViewScheduled:
			out.Scheduled = n
		case ViewInProgress:
			out.InProgress = n
		case ViewNeedsHuman:
			out.NeedsHuman = n
		case ViewDone:
			out.Done = n
		}
	}
	return out, rows.Err()
}

// CountSkippedNDRs counts the tenant's NDRs that left the queue without a
// conversation, by reason (closed_in_tms, opted_out, not_found).
func CountSkippedNDRs(ctx context.Context, q DBTX, tenantID string) (map[string]int, error) {
	out := map[string]int{}
	if tenantID == "" {
		return out, nil
	}
	rows, err := q.Query(ctx, `SELECT n.contact_skipped, count(*) FROM ndr_events n
		WHERE n.tenant_id = $1 AND n.contact_skipped IS NOT NULL AND n.contact_skipped <> $2
		  AND NOT EXISTS (SELECT 1 FROM conversations x WHERE x.ndr_event_id = n.id) GROUP BY 1`, tenantID, SkipStartFailed)
	if err != nil {
		return nil, fmt.Errorf("store: count skipped: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var r string
		var n int
		if err := rows.Scan(&r, &n); err != nil {
			return nil, err
		}
		out[r] = n
	}
	return out, rows.Err()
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
