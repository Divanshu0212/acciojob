package store

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"
)

// ---- ₹-at-risk score (docs/PLANNING.md §7.5) ---------------------------------
//
//	score = cod_amount × P(rescue | reason) × attempt weight
//
// The ingestor stores the score with every NDR it sees. Conversations opened
// another way (eval hooks, manual start) have no stored score, so the queue
// computes the same formula in SQL: every row of the live queue is ordered on
// one scale. The formula is defined once, below, and rendered to SQL from the
// same table.
//
// The reason priors are hand-set from the pilot pack (sample_conversations
// gold actions per reason: FUTURE_DELIVERY almost always ends in a reattempt,
// REFUSED mostly in RTO) and are meant to be re-fit from outcomes.
//
// Attempt weight: 1st 1.0; 2nd 0.9 × 1.3 (slightly worse odds, but the last
// cheap chance before RTO); 3rd and later 0.8. So a ₹1,000 2nd-attempt
// FUTURE_DELIVERY scores 1000 × 0.75 × 0.9 × 1.3 = 877.5, and a ₹1,000
// 1st-attempt REFUSED 250.

// reasonPriors maps a reason family (substring of the upper-cased reason
// code, first match wins) to P(rescue).
var reasonPriors = []struct {
	match string
	p     float64
}{
	{"FUTURE", 0.75},
	{"ADDRESS", 0.60},
	{"COD", 0.60},
	{"REACH", 0.55}, // CUSTOMER_NOT_REACHABLE / NOT_REACHABLE
	{"REFUS", 0.25},
}

const (
	// UnknownReasonPrior is P(rescue) for a reason code we do not recognise.
	UnknownReasonPrior = 0.40
	// SecondAttemptBoost multiplies the priority of 2nd attempts.
	SecondAttemptBoost = 1.3

	secondAttemptFactor = 0.9
	laterAttemptFactor  = 0.8
)

// ReasonPrior returns P(rescue | reason).
func ReasonPrior(reason string) float64 {
	r := strings.ToUpper(reason)
	for _, x := range reasonPriors {
		if strings.Contains(r, x.match) {
			return x.p
		}
	}
	return UnknownReasonPrior
}

// AttemptFactor scales P(rescue) by attempt number.
func AttemptFactor(attemptNo int) float64 {
	switch {
	case attemptNo <= 1:
		return 1.0
	case attemptNo == 2:
		return secondAttemptFactor
	}
	return laterAttemptFactor
}

// PriorityFactors is why a row sits where it does in the queue: Score is
// the product of the other three (2 decimals).
type PriorityFactors struct {
	CODINR        int64   `json:"cod_inr"`
	RescueOdds    float64 `json:"rescue_odds"`
	AttemptWeight float64 `json:"attempt_weight"`
	Score         float64 `json:"-"`
}

// ScorePriority computes the ₹-at-risk score and its factors.
func ScorePriority(codAmount int64, reason string, attemptNo int) PriorityFactors {
	f := PriorityFactors{CODINR: max(codAmount, 0), RescueOdds: ReasonPrior(reason), AttemptWeight: AttemptFactor(attemptNo)}
	if attemptNo == 2 {
		f.AttemptWeight = math.Round(f.AttemptWeight*SecondAttemptBoost*1e4) / 1e4
	}
	f.Score = math.Round(float64(f.CODINR)*f.RescueOdds*f.AttemptWeight*100) / 100
	return f
}

// PriorityExpr is the queue priority of an ndr_events row aliased n: the
// stored score when there is one, else the same formula in SQL.
var PriorityExpr = func() string {
	var b strings.Builder
	b.WriteString("coalesce(n.priority_score, round((greatest(n.cod_amount, 0) * CASE")
	for _, x := range reasonPriors {
		fmt.Fprintf(&b, " WHEN upper(n.reason_code) LIKE '%%%s%%' THEN %g", x.match, x.p)
	}
	fmt.Fprintf(&b, " ELSE %g END", UnknownReasonPrior)
	fmt.Fprintf(&b, " * CASE WHEN n.attempt_no <= 1 THEN 1 WHEN n.attempt_no = 2 THEN %g ELSE %g END)::numeric, 2)::float8)",
		ScorePriority(1, "", 2).AttemptWeight, laterAttemptFactor)
	return b.String()
}()

// Reasons an NDR is not started automatically (ndr_events.contact_skipped).
const (
	SkipClosedInTMS = "closed_in_tms"
	SkipOptedOut    = "opted_out"
	SkipNotFound    = "not_found"
	SkipStartFailed = "start_failed"
)

// NDRScores are the ingest-time scores of an NDR (docs/PLANNING.md §7.3, §7.5).
type NDRScores struct {
	Priority      float64
	Ghost         float64
	GhostSignals  []string
	ContactableAt time.Time // kept from the first ingest (the SLA clock never restarts)
}

// SetNDRScores stores the scores of an ndr_events row. contactable_at is
// only set the first time.
func SetNDRScores(ctx context.Context, q DBTX, ndrEventID string, s NDRScores) error {
	if s.GhostSignals == nil {
		s.GhostSignals = []string{}
	}
	var at any
	if !s.ContactableAt.IsZero() {
		at = s.ContactableAt
	}
	_, err := q.Exec(ctx, `
		UPDATE ndr_events SET priority_score = $2, ghost_score = $3, ghost_signals = $4,
			contactable_at = coalesce(contactable_at, $5)
		WHERE id = $1`, ndrEventID, s.Priority, s.Ghost, s.GhostSignals, at)
	if err != nil {
		return fmt.Errorf("store: set ndr scores: %w", err)
	}
	return nil
}

// QueuedNDR is one entry of the priority queue: an NDR with no
// conversation yet. Phone is PII (suppression check only): never log or
// serialise it.
type QueuedNDR struct {
	ID                string     `json:"id"`
	TenantID          string     `json:"tenant_id"`
	NDRID             string     `json:"ndr_id"`
	AWB               string     `json:"awb"`
	Brand             string     `json:"brand"`
	ReasonCode        string     `json:"reason_code"`
	AttemptNo         int        `json:"attempt_no"`
	AttemptedAt       *time.Time `json:"attempted_at,omitempty"`
	CODAmount         int64      `json:"cod_amount"`
	PreferredLanguage string     `json:"preferred_language,omitempty"`
	TMSStatus         string     `json:"tms_status,omitempty"`
	Source            string     `json:"source"`
	Priority          float64    `json:"priority_score"`
	Ghost             float64    `json:"ghost_score"`
	GhostSignals      []string   `json:"ghost_signals"`
	ContactableAt     *time.Time `json:"contactable_at,omitempty"`
	ContactSkipped    string     `json:"contact_skipped,omitempty"`
	StartAttempts     int        `json:"start_attempts"`
	ReceivedAt        time.Time  `json:"received_at"`
	Phone             string     `json:"-"`
}

const queuedCols = `n.id, n.tenant_id, n.ndr_id, n.awb, n.brand, n.reason_code, n.attempt_no, n.attempted_at, n.cod_amount,
	coalesce(n.preferred_language, ''), coalesce(n.tms_status, ''), n.source, coalesce(n.priority_score, 0),
	coalesce(n.ghost_score, 0), n.ghost_signals, n.contactable_at, coalesce(n.contact_skipped, ''), n.start_attempts,
	n.received_at, coalesce(n.phone, '')`

func scanQueued(row interface{ Scan(...any) error }) (QueuedNDR, error) {
	var n QueuedNDR
	err := row.Scan(&n.ID, &n.TenantID, &n.NDRID, &n.AWB, &n.Brand, &n.ReasonCode, &n.AttemptNo, &n.AttemptedAt,
		&n.CODAmount, &n.PreferredLanguage, &n.TMSStatus, &n.Source, &n.Priority, &n.Ghost, &n.GhostSignals,
		&n.ContactableAt, &n.ContactSkipped, &n.StartAttempts, &n.ReceivedAt, &n.Phone)
	if err != nil {
		return QueuedNDR{}, NotFound(err)
	}
	if n.GhostSignals == nil {
		n.GhostSignals = []string{}
	}
	return n, nil
}

func queryQueued(ctx context.Context, q DBTX, sql string, args ...any) ([]QueuedNDR, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("store: priority queue: %w", err)
	}
	defer rows.Close()
	out := []QueuedNDR{}
	for rows.Next() {
		n, err := scanQueued(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// ListStartable returns the tenant's NDRs that may get a first contact at
// now, highest priority first: no conversation yet, not skipped, not
// closed in the TMS (as last seen) and contactable_at <= now.
func ListStartable(ctx context.Context, q DBTX, tenantID string, now time.Time, limit int) ([]QueuedNDR, error) {
	if limit <= 0 {
		limit = 50
	}
	return queryQueued(ctx, q, `
		SELECT `+queuedCols+` FROM ndr_events n
		WHERE n.tenant_id = $1 AND n.contact_skipped IS NULL
		  AND coalesce(n.tms_status, 'open') <> 'closed'
		  AND n.contactable_at IS NOT NULL AND n.contactable_at <= $2
		  AND NOT EXISTS (SELECT 1 FROM conversations c WHERE c.ndr_event_id = n.id)
		ORDER BY n.priority_score DESC NULLS LAST, n.received_at, n.id
		LIMIT $3`, tenantID, now, limit)
}

// ListQueue returns the tenant's not-yet-started NDRs (the console's QUEUED
// view), highest priority first, including ones waiting for the contact
// window. includeSkipped also returns skipped ones.
func ListQueue(ctx context.Context, q DBTX, tenantID string, includeSkipped bool, limit int) ([]QueuedNDR, error) {
	if limit <= 0 {
		limit = 100
	}
	return queryQueued(ctx, q, `
		SELECT `+queuedCols+` FROM ndr_events n
		WHERE n.tenant_id = $1 AND ($2 OR n.contact_skipped IS NULL)
		  AND NOT EXISTS (SELECT 1 FROM conversations c WHERE c.ndr_event_id = n.id)
		ORDER BY n.priority_score DESC NULLS LAST, n.received_at, n.id
		LIMIT $3`, tenantID, includeSkipped, limit)
}

// GetQueuedNDR loads one ndr_events row in queue shape.
func GetQueuedNDR(ctx context.Context, q DBTX, ndrEventID string) (QueuedNDR, error) {
	if !looksLikeUUID(ndrEventID) {
		return QueuedNDR{}, ErrNotFound
	}
	return scanQueued(q.QueryRow(ctx, `SELECT `+queuedCols+` FROM ndr_events n WHERE n.id = $1`, ndrEventID))
}

// HasConversation reports whether any conversation exists for the NDR.
func HasConversation(ctx context.Context, q DBTX, ndrEventID string) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM conversations WHERE ndr_event_id = $1)`, ndrEventID).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("store: has conversation: %w", err)
	}
	return ok, nil
}

// LatestConversationID is the newest conversation of an NDR (ErrNotFound if none).
func LatestConversationID(ctx context.Context, q DBTX, ndrEventID string) (string, error) {
	var id string
	err := q.QueryRow(ctx, `SELECT id FROM conversations WHERE ndr_event_id = $1 ORDER BY opened_at DESC, id LIMIT 1`, ndrEventID).Scan(&id)
	if err != nil {
		return "", NotFound(err)
	}
	return id, nil
}

// MarkNDRSkipped records why an NDR will not be started automatically.
// tmsStatus, when non-empty, also refreshes tms_status.
func MarkNDRSkipped(ctx context.Context, q DBTX, ndrEventID, reason, tmsStatus string, now time.Time) error {
	var st any
	if tmsStatus != "" {
		st = tmsStatus
	}
	_, err := q.Exec(ctx, `UPDATE ndr_events SET contact_skipped = $2, tms_status = coalesce($3, tms_status),
		updated_at = $4 WHERE id = $1`, ndrEventID, reason, st, now)
	if err != nil {
		return fmt.Errorf("store: mark ndr skipped: %w", err)
	}
	return nil
}

// NoteStartFailure counts a failed automatic start and returns the new total.
func NoteStartFailure(ctx context.Context, q DBTX, ndrEventID string) (int, error) {
	var n int
	err := q.QueryRow(ctx, `UPDATE ndr_events SET start_attempts = start_attempts + 1 WHERE id = $1
		RETURNING start_attempts`, ndrEventID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("store: note start failure: %w", NotFound(err))
	}
	return n, nil
}

// QueueStats summarises the priority queue of a tenant.
type QueueStats struct {
	Queued      int     `json:"queued"`       // no conversation, not skipped
	Contactable int     `json:"contactable"`  // ... and contactable_at <= now
	Skipped     int     `json:"skipped"`      // contact_skipped set
	RupeesQueue float64 `json:"rupees_queue"` // COD ₹ in the queued set
}

// GetQueueStats counts the tenant's queue at now.
func GetQueueStats(ctx context.Context, q DBTX, tenantID string, now time.Time) (QueueStats, error) {
	var s QueueStats
	err := q.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE n.contact_skipped IS NULL),
		       count(*) FILTER (WHERE n.contact_skipped IS NULL AND n.contactable_at <= $2),
		       count(*) FILTER (WHERE n.contact_skipped IS NOT NULL),
		       coalesce(sum(n.cod_amount) FILTER (WHERE n.contact_skipped IS NULL), 0)::float8
		FROM ndr_events n
		WHERE n.tenant_id = $1 AND NOT EXISTS (SELECT 1 FROM conversations c WHERE c.ndr_event_id = n.id)`,
		tenantID, now).Scan(&s.Queued, &s.Contactable, &s.Skipped, &s.RupeesQueue)
	if err != nil {
		return QueueStats{}, fmt.Errorf("store: queue stats: %w", err)
	}
	return s, nil
}
