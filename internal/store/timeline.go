package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// Timeline actors (timeline_events.actor CHECK; "ops:<user>" is also valid).
const (
	ActorAgent    = "agent"
	ActorCustomer = "customer"
	ActorSystem   = "system"
	ActorTMS      = "tms"
)

// Event is one append-only timeline entry (docs/PLANNING.md §5.6).
// Payload must already be masked: it is stored as masked_payload_json and
// shown in the console. Never put names, phones or full addresses in it.
type Event struct {
	ID             int64
	ConversationID *string // nil for pre-conversation events
	AWB            string
	At             time.Time // zero → DB now()
	Actor          string    // agent | customer | system | tms | ops:<user>
	Type           string    // e.g. tms.write.intent
	Payload        any       // marshalled to JSON; nil → {}
	CorrelationID  string    // e.g. the idempotency key
}

// StoredEvent is an Event read back, with the payload as raw JSON.
type StoredEvent struct {
	ID             int64
	ConversationID *string
	AWB            string
	At             time.Time
	Actor          string
	Type           string
	Payload        json.RawMessage
	CorrelationID  string
}

// Append inserts e and returns its id.
func Append(ctx context.Context, q DBTX, e Event) (int64, error) {
	payload := []byte("{}")
	if e.Payload != nil {
		switch p := e.Payload.(type) {
		case json.RawMessage:
			if len(p) > 0 {
				payload = p
			}
		default:
			b, err := json.Marshal(p)
			if err != nil {
				return 0, fmt.Errorf("store: timeline payload: %w", err)
			}
			payload = b
		}
	}
	if e.Actor == "" {
		e.Actor = ActorSystem
	}
	var at any
	if !e.At.IsZero() {
		at = e.At
	}
	var corr any
	if e.CorrelationID != "" {
		corr = e.CorrelationID
	}
	var id int64
	err := q.QueryRow(ctx, `
		INSERT INTO timeline_events (conversation_id, awb, at, actor, type, masked_payload_json, correlation_id)
		VALUES ($1, $2, coalesce($3::timestamptz, now()), $4, $5, $6, $7)
		RETURNING id`,
		e.ConversationID, e.AWB, at, e.Actor, e.Type, payload, corr).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("store: append timeline: %w", err)
	}
	return id, nil
}

const timelineCols = `id, conversation_id, awb, at, actor, type, masked_payload_json, coalesce(correlation_id, '')`

func listTimeline(ctx context.Context, q DBTX, where string, arg any, limit int) ([]StoredEvent, error) {
	if limit <= 0 {
		limit = 1000
	}
	rows, err := q.Query(ctx, `SELECT `+timelineCols+` FROM timeline_events WHERE `+where+
		` ORDER BY at, id LIMIT $2`, arg, limit)
	if err != nil {
		return nil, fmt.Errorf("store: list timeline: %w", err)
	}
	defer rows.Close()
	var out []StoredEvent
	for rows.Next() {
		var e StoredEvent
		if err := rows.Scan(&e.ID, &e.ConversationID, &e.AWB, &e.At, &e.Actor, &e.Type, &e.Payload, &e.CorrelationID); err != nil {
			return nil, fmt.Errorf("store: scan timeline: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ListByConversation returns a conversation's events ordered by (at, id).
// limit <= 0 means 1000.
func ListByConversation(ctx context.Context, q DBTX, conversationID string, limit int) ([]StoredEvent, error) {
	return listTimeline(ctx, q, "conversation_id = $1", conversationID, limit)
}

// ListByAWB returns every event for an AWB ordered by (at, id).
// limit <= 0 means 1000.
func ListByAWB(ctx context.Context, q DBTX, awb string, limit int) ([]StoredEvent, error) {
	return listTimeline(ctx, q, "awb = $1", awb, limit)
}

// ListByCorrelation returns every event with correlation_id = id, ordered by (at, id).
func ListByCorrelation(ctx context.Context, q DBTX, correlationID string, limit int) ([]StoredEvent, error) {
	return listTimeline(ctx, q, "correlation_id = $1", correlationID, limit)
}
