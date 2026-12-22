package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// Queries behind the incident report (internal/incident): what happened in
// one conversation, and the same facts for the other recent bookings it is
// compared with. Only masked text is read here, never messages.text.

// IncidentConv is what the report needs from the conversation row.
type IncidentConv struct {
	ID    string
	AWB   string
	Brand string
	State string
	Owner string
	Flags []string
}

// IncidentRecord is everything stored about one conversation that the report
// reasons on.
type IncidentRecord struct {
	Conv   IncidentConv
	Events []StoredEvent // oldest first, incidentEventTypes only
	Writes []TMSWrite    // oldest first
}

// incidentEventTypes are the timeline events the report reads.
var incidentEventTypes = []string{
	"message.in", "turn.trace", "outcome.proposed", "outcome.confirmed", "outcome.rejected_by_customer", "outcome.withdrawn",
	"amendment.requested", "amendment.limit", "approval.requested", "approval.granted", "handoff.ops",
	"tms.write.intent", "tms.write.ambiguous", "tms.write.succeeded", "tms.write.reconciled",
}

// IncidentRecords loads the records of the given conversations, in the order
// of ids; unknown ids are left out.
func IncidentRecords(ctx context.Context, q DBTX, ids []string) ([]IncidentRecord, error) {
	recs := make(map[string]*IncidentRecord, len(ids))
	rows, err := q.Query(ctx, `SELECT id, awb, brand, state, owner, flags FROM conversations WHERE id = ANY($1::uuid[])`, ids)
	if err != nil {
		return nil, fmt.Errorf("store: incident conversations: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var c IncidentConv
		if err := rows.Scan(&c.ID, &c.AWB, &c.Brand, &c.State, &c.Owner, &c.Flags); err != nil {
			return nil, fmt.Errorf("store: scan incident conversation: %w", err)
		}
		recs[c.ID] = &IncidentRecord{Conv: c}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: incident conversations: %w", err)
	}

	// The big parts of a trace (TMS calls, checks, text) are not needed.
	rows, err = q.Query(ctx, `SELECT id, conversation_id, awb, at, actor, type,
			CASE WHEN type = 'turn.trace' THEN masked_payload_json - '{tms_calls,validation,masked_text}'::text[] ELSE masked_payload_json END,
			coalesce(correlation_id, '')
		FROM timeline_events WHERE conversation_id = ANY($1::uuid[]) AND type = ANY($2) ORDER BY at, id`, ids, incidentEventTypes)
	if err != nil {
		return nil, fmt.Errorf("store: incident events: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var e StoredEvent
		if err := rows.Scan(&e.ID, &e.ConversationID, &e.AWB, &e.At, &e.Actor, &e.Type, &e.Payload, &e.CorrelationID); err != nil {
			return nil, fmt.Errorf("store: scan incident event: %w", err)
		}
		if r := recs[*e.ConversationID]; r != nil {
			r.Events = append(r.Events, e)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: incident events: %w", err)
	}

	writes, err := scanWrites(q.Query(ctx, `SELECT `+writeCols+` FROM tms_writes
		WHERE conversation_id = ANY($1::uuid[]) ORDER BY created_at, id`, ids))
	if err != nil {
		return nil, fmt.Errorf("store: incident writes: %w", err)
	}
	for _, w := range writes {
		if r := recs[w.ConversationID]; r != nil {
			r.Writes = append(r.Writes, w)
		}
	}
	out := make([]IncidentRecord, 0, len(recs))
	for _, id := range ids {
		if r := recs[id]; r != nil {
			out = append(out, *r)
			delete(recs, id)
		}
	}
	return out, nil
}

// RecentBookings lists the conversations in which one of actions was confirmed
// in [from, to], newest first, without the conversation except.
// The newest maxEvents confirmations are read through timeline_type_at_idx,
// so the cost is bounded however busy the week was; more reports that older
// ones were left out.
func RecentBookings(ctx context.Context, q DBTX, from, to time.Time, actions []string, except string, maxEvents int) (ids []string, more bool, err error) {
	rows, err := q.Query(ctx, `SELECT conversation_id::text, coalesce(masked_payload_json->>'action', '') = ANY($4)
		FROM timeline_events WHERE type = 'outcome.confirmed' AND at >= $1 AND at <= $2
		ORDER BY at DESC, id DESC LIMIT $3`, from, to, maxEvents+1, actions)
	if err != nil {
		return nil, false, fmt.Errorf("store: recent bookings: %w", err)
	}
	defer rows.Close()
	seen := map[string]bool{except: true}
	n := 0
	for rows.Next() {
		var id *string
		var wanted bool
		if err := rows.Scan(&id, &wanted); err != nil {
			return nil, false, fmt.Errorf("store: scan recent booking: %w", err)
		}
		if n++; n > maxEvents {
			more = true
			continue
		}
		if id == nil || !wanted || seen[*id] {
			continue
		}
		seen[*id] = true
		ids = append(ids, *id)
	}
	return ids, more, rows.Err()
}

// IncidentMessage is one sent or received message, masked.
type IncidentMessage struct {
	ID         string
	InReplyTo  string // the customer message this answers; "" = none
	Direction  string
	Sender     string // agent | customer | system | ops:<user>
	MaskedText string
	TemplateID string
	Language   string
	At         time.Time
}

// IncidentMessages returns a conversation's messages in transcript order
// (drafts, which nobody received, are left out).
func IncidentMessages(ctx context.Context, q DBTX, conversationID string) ([]IncidentMessage, error) {
	rows, err := q.Query(ctx, `SELECT id, coalesce(in_reply_to::text, ''), direction, sender, coalesce(masked_text, ''),
			coalesce(template_id, ''), coalesce(language, ''), created_at
		FROM messages WHERE conversation_id = $1 AND status <> 'draft' ORDER BY seq`, conversationID)
	if err != nil {
		return nil, fmt.Errorf("store: incident messages: %w", err)
	}
	defer rows.Close()
	var out []IncidentMessage
	for rows.Next() {
		var m IncidentMessage
		if err := rows.Scan(&m.ID, &m.InReplyTo, &m.Direction, &m.Sender, &m.MaskedText, &m.TemplateID, &m.Language, &m.At); err != nil {
			return nil, fmt.Errorf("store: scan incident message: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ConversationPII returns the words that must never show up in a text that
// leaves the console: the customer's name and every address the conversation
// has seen (on the order, collected, written).
func ConversationPII(ctx context.Context, q DBTX, conversationID string) (name string, address []string, err error) {
	var addr, slots []byte
	err = q.QueryRow(ctx, `SELECT coalesce(n.customer_name, ''), n.address_json, c.slots_json
		FROM conversations c JOIN ndr_events n ON n.id = c.ndr_event_id WHERE c.id = $1`, conversationID).Scan(&name, &addr, &slots)
	if err != nil {
		return "", nil, NotFound(err)
	}
	type place struct {
		Line1    string `json:"line1"`
		Landmark string `json:"landmark"`
	}
	add := func(raw []byte) {
		var p struct {
			place
			Proposal place `json:"proposal"`
		}
		if len(raw) > 0 && json.Unmarshal(raw, &p) == nil {
			address = append(address, p.Line1, p.Landmark, p.Proposal.Line1, p.Proposal.Landmark)
		}
	}
	add(addr)
	add(slots)
	return name, address, nil
}
