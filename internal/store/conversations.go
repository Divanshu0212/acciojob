package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// Conversation states (conversations.state CHECK, docs/api-contract.md ConvState).
const (
	StateQueued      = "QUEUED"
	StateOpened      = "OPENED"
	StateCollecting  = "COLLECTING"
	StateConfirming  = "CONFIRMING"
	StateWriting     = "WRITING"
	StatePendingTMS  = "PENDING_TMS"
	StateResolved    = "RESOLVED"
	StateReminded    = "REMINDED"
	StateHandedToOps = "HANDED_TO_OPS"
	StateHuman       = "HUMAN"
	StateClosedAbuse = "CLOSED_ABUSE"
	StateOptedOut    = "OPTED_OUT"
	StateClosed      = "CLOSED"
)

// Owners.
const (
	OwnerAgent = "agent"
	OwnerHuman = "human"
)

// Flags (api-contract Flag).
const (
	FlagNeedsHuman       = "needs_human"
	FlagTMSPending       = "tms_pending"
	FlagGhostAttempt     = "ghost_attempt"
	FlagOptedOut         = "opted_out"
	FlagAbuse            = "abuse"
	FlagHighValue        = "high_value"
	FlagAwaitingApproval = "awaiting_approval"
)

// Conversation is one conversations row.
type Conversation struct {
	ID                string          `json:"id"`
	TenantID          string          `json:"tenant_id"`
	NDREventID        string          `json:"ndr_event_id"`
	AWB               string          `json:"awb"`
	Brand             string          `json:"brand"`
	ReasonCode        string          `json:"reason_code"`
	Channel           string          `json:"channel"`
	Language          string          `json:"language"`
	Script            string          `json:"script"`
	State             string          `json:"state"`
	Owner             string          `json:"owner"`
	AssignedTo        string          `json:"assigned_to,omitempty"`
	Outcome           json.RawMessage `json:"outcome,omitempty"`
	Slots             json.RawMessage `json:"-"`
	Revision          int             `json:"revision"`
	Amendments        int             `json:"amendments"`
	Clarifications    int             `json:"clarifications"`
	Expected          string          `json:"expected"`
	PreferredLanguage string          `json:"preferred_language,omitempty"`
	LanguageLocked    bool            `json:"language_locked"`
	Baseline          json.RawMessage `json:"-"`
	OpenedAt          time.Time       `json:"opened_at"`
	FirstReplyAt      *time.Time      `json:"first_reply_at,omitempty"`
	LastInboundAt     *time.Time      `json:"last_inbound_at,omitempty"`
	ResolvedAt        *time.Time      `json:"resolved_at,omitempty"`
	ClosedReason      string          `json:"closed_reason,omitempty"`
	Flags             []string        `json:"flags"`
	ReminderAt        *time.Time      `json:"reminder_at,omitempty"`
	ReminderSentAt    *time.Time      `json:"reminder_sent_at,omitempty"`
	HandoffAt         *time.Time      `json:"handoff_at,omitempty"`
	HandedOffAt       *time.Time      `json:"handed_off_at,omitempty"`
	LastActivityAt    time.Time       `json:"last_activity_at"`
	CreatedAt         time.Time       `json:"created_at"`
	UpdatedAt         time.Time       `json:"updated_at"`
}

// HasFlag reports whether f is set.
func (c Conversation) HasFlag(f string) bool {
	for _, x := range c.Flags {
		if x == f {
			return true
		}
	}
	return false
}

// SetFlag adds f (no duplicates).
func (c *Conversation) SetFlag(f string) {
	if !c.HasFlag(f) {
		c.Flags = append(c.Flags, f)
	}
}

// ClearFlag removes f.
func (c *Conversation) ClearFlag(f string) {
	out := c.Flags[:0]
	for _, x := range c.Flags {
		if x != f {
			out = append(out, x)
		}
	}
	c.Flags = out
}

// Closed reports a state in which the agent never speaks again on its own.
func Closed(state string) bool {
	return state == StateClosedAbuse || state == StateOptedOut || state == StateClosed
}

const convCols = `id, tenant_id, ndr_event_id, awb, brand, reason_code, channel, language, script, state, owner,
	coalesce(assigned_to, ''), outcome_json, slots_json, revision, amendments, clarifications, expected,
	coalesce(preferred_language, ''), language_locked, baseline_json, opened_at, first_reply_at, last_inbound_at,
	resolved_at, coalesce(closed_reason, ''), flags, reminder_at, reminder_sent_at, handoff_at, handed_off_at,
	last_activity_at, created_at, updated_at`

func scanConv(row interface{ Scan(...any) error }) (Conversation, error) {
	var c Conversation
	var outcome, slots, base []byte
	err := row.Scan(&c.ID, &c.TenantID, &c.NDREventID, &c.AWB, &c.Brand, &c.ReasonCode, &c.Channel, &c.Language,
		&c.Script, &c.State, &c.Owner, &c.AssignedTo, &outcome, &slots, &c.Revision, &c.Amendments, &c.Clarifications,
		&c.Expected, &c.PreferredLanguage, &c.LanguageLocked, &base, &c.OpenedAt, &c.FirstReplyAt, &c.LastInboundAt,
		&c.ResolvedAt, &c.ClosedReason, &c.Flags, &c.ReminderAt, &c.ReminderSentAt, &c.HandoffAt, &c.HandedOffAt,
		&c.LastActivityAt, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return Conversation{}, NotFound(err)
	}
	if len(outcome) > 0 && string(outcome) != "null" {
		c.Outcome = outcome
	}
	c.Slots = slots
	if len(base) > 0 && string(base) != "null" {
		c.Baseline = base
	}
	if c.Flags == nil {
		c.Flags = []string{}
	}
	return c, nil
}

// NewConversation is the input to InsertConversation.
type NewConversation struct {
	TenantID          string
	NDREventID        string
	AWB               string
	Brand             string
	ReasonCode        string
	Channel           string
	Language          string
	Script            string
	State             string
	Expected          string
	PreferredLanguage string
	Baseline          json.RawMessage
	Flags             []string
	ClosedReason      string
	Now               time.Time
}

// InsertConversation creates a conversation row.
func InsertConversation(ctx context.Context, q DBTX, n NewConversation) (Conversation, error) {
	if n.Flags == nil {
		n.Flags = []string{}
	}
	if n.State == "" {
		n.State = StateOpened
	}
	if n.Expected == "" {
		n.Expected = "none"
	}
	var pref, closed any
	if n.PreferredLanguage != "" {
		pref = n.PreferredLanguage
	}
	if n.ClosedReason != "" {
		closed = n.ClosedReason
	}
	c, err := scanConv(q.QueryRow(ctx, `
		INSERT INTO conversations (tenant_id, ndr_event_id, awb, brand, reason_code, channel, language, script, state,
		                           expected, preferred_language, baseline_json, flags, closed_reason,
		                           opened_at, last_activity_at, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $15, $15, $15)
		RETURNING `+convCols,
		n.TenantID, n.NDREventID, n.AWB, n.Brand, n.ReasonCode, n.Channel, n.Language, n.Script, n.State,
		n.Expected, pref, nullJSON(n.Baseline), n.Flags, closed, n.Now))
	if err != nil {
		return Conversation{}, fmt.Errorf("store: insert conversation: %w", err)
	}
	return c, nil
}

// GetConversation loads a conversation by id. A malformed id is ErrNotFound.
func GetConversation(ctx context.Context, q DBTX, id string) (Conversation, error) {
	if !looksLikeUUID(id) {
		return Conversation{}, ErrNotFound
	}
	return scanConv(q.QueryRow(ctx, `SELECT `+convCols+` FROM conversations WHERE id = $1`, id))
}

// SaveConversation persists every engine-owned column of c. It never
// touches owner / assigned_to (takeover owns those), and while a human owns
// the conversation it keeps the stored state (HUMAN) unless c moves to
// OPTED_OUT, so an agent turn finishing after a takeover cannot undo it.
// The stored row after the update is returned.
func SaveConversation(ctx context.Context, q DBTX, c Conversation, now time.Time) (Conversation, error) {
	if c.Flags == nil {
		c.Flags = []string{}
	}
	var closed any
	if c.ClosedReason != "" {
		closed = c.ClosedReason
	}
	slots := c.Slots
	if len(slots) == 0 {
		slots = json.RawMessage("{}")
	}
	out, err := scanConv(q.QueryRow(ctx, `
		UPDATE conversations SET
			language = $2, script = $3,
			state = CASE WHEN owner = 'human' AND $4 <> 'OPTED_OUT' THEN state ELSE $4 END,
			outcome_json = $5, slots_json = $6, revision = $7, amendments = $8, clarifications = $9,
			expected = $10, language_locked = $11, first_reply_at = $12, last_inbound_at = $13,
			resolved_at = $14, closed_reason = $15, flags = $16, reminder_at = $17, reminder_sent_at = $18,
			handoff_at = $19, handed_off_at = $20, last_activity_at = $21, updated_at = $22
		WHERE id = $1
		RETURNING `+convCols,
		c.ID, c.Language, c.Script, c.State, nullJSON(c.Outcome), []byte(slots), c.Revision, c.Amendments,
		c.Clarifications, c.Expected, c.LanguageLocked, c.FirstReplyAt, c.LastInboundAt, c.ResolvedAt, closed,
		c.Flags, c.ReminderAt, c.ReminderSentAt, c.HandoffAt, c.HandedOffAt, c.LastActivityAt, now))
	if err != nil {
		return Conversation{}, fmt.Errorf("store: save conversation: %w", NotFound(err))
	}
	return out, nil
}

// SetOwner changes owner/assigned_to and, when state is non-empty, the
// state. It returns the updated row.
func SetOwner(ctx context.Context, q DBTX, id, owner, assignedTo, state string, now time.Time) (Conversation, error) {
	var asg any
	if assignedTo != "" {
		asg = assignedTo
	}
	c, err := scanConv(q.QueryRow(ctx, `
		UPDATE conversations SET owner = $2, assigned_to = $3,
			state = CASE WHEN $4 = '' THEN state ELSE $4 END, updated_at = $5
		WHERE id = $1 RETURNING `+convCols, id, owner, asg, state, now))
	if err != nil {
		return Conversation{}, fmt.Errorf("store: set owner: %w", NotFound(err))
	}
	return c, nil
}

// ListDueTimers returns ids of conversations whose reminder or handoff
// timer is due at now, oldest first.
func ListDueTimers(ctx context.Context, q DBTX, now time.Time, limit int) ([]string, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := q.Query(ctx, `
		SELECT id FROM conversations
		WHERE (reminder_at IS NOT NULL AND reminder_at <= $1 AND reminder_sent_at IS NULL)
		   OR (handoff_at IS NOT NULL AND handoff_at <= $1 AND handed_off_at IS NULL)
		ORDER BY least(coalesce(reminder_at, handoff_at), coalesce(handoff_at, reminder_at)), id
		LIMIT $2`, now, limit)
	if err != nil {
		return nil, fmt.Errorf("store: list due timers: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ListConversationsByAWB returns a tenant's conversations for an AWB, newest first.
func ListConversationsByAWB(ctx context.Context, q DBTX, tenantID, awb string) ([]Conversation, error) {
	rows, err := q.Query(ctx, `SELECT `+convCols+` FROM conversations WHERE tenant_id = $1 AND awb = $2
		ORDER BY created_at DESC, id`, tenantID, awb)
	if err != nil {
		return nil, fmt.Errorf("store: list conversations: %w", err)
	}
	defer rows.Close()
	var out []Conversation
	for rows.Next() {
		c, err := scanConv(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func looksLikeUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, r := range s {
		switch i {
		case 8, 13, 18, 23:
			if r != '-' {
				return false
			}
		default:
			hex := r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F'
			if !hex {
				return false
			}
		}
	}
	return true
}
