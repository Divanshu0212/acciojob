package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Message directions, senders and statuses.
const (
	DirectionIn  = "in"
	DirectionOut = "out"

	SenderAgent    = "agent"
	SenderCustomer = "customer"
	SenderSystem   = "system"

	MessageSent     = "sent"
	MessageDraft    = "draft"
	MessageReceived = "received"
)

// Chip is a quick reply; Value is sent back as the message text.
type Chip struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// Card is a rich attachment (only payment_link today).
type Card struct {
	Type      string `json:"type"`
	URL       string `json:"url"`
	AmountINR int64  `json:"amount_inr"`
}

// Message is one messages row, shaped like the contract's Message. Sender
// is "agent" | "customer" | "system" | "ops:<user>" in the database; JSON
// renders ops senders as "ops" with SenderName.
type Message struct {
	ID             string    `json:"id"`
	ConversationID string    `json:"conversation_id"`
	Seq            int64     `json:"-"`
	Direction      string    `json:"direction"`
	Sender         string    `json:"sender"`
	SenderName     string    `json:"sender_name,omitempty"`
	Text           string    `json:"text"`
	MaskedText     string    `json:"-"`
	Language       string    `json:"language,omitempty"`
	Channel        string    `json:"channel"`
	TemplateID     string    `json:"template_id,omitempty"`
	Chips          []Chip    `json:"chips,omitempty"`
	Card           *Card     `json:"card,omitempty"`
	ClientMsgID    string    `json:"-"`
	InReplyTo      string    `json:"-"`
	Status         string    `json:"status"`
	CreatedAt      time.Time `json:"created_at"`
}

const msgCols = `id, conversation_id, seq, direction, sender, coalesce(sender_name, ''), text, coalesce(masked_text, ''),
	coalesce(language, ''), channel, coalesce(template_id, ''), chips_json, card_json, coalesce(client_msg_id, ''),
	coalesce(in_reply_to::text, ''), status, created_at`

func scanMsg(row interface{ Scan(...any) error }) (Message, error) {
	var m Message
	var chips, card []byte
	err := row.Scan(&m.ID, &m.ConversationID, &m.Seq, &m.Direction, &m.Sender, &m.SenderName, &m.Text, &m.MaskedText,
		&m.Language, &m.Channel, &m.TemplateID, &chips, &card, &m.ClientMsgID, &m.InReplyTo, &m.Status, &m.CreatedAt)
	if err != nil {
		return Message{}, NotFound(err)
	}
	if len(chips) > 0 {
		_ = json.Unmarshal(chips, &m.Chips)
	}
	if len(card) > 0 && string(card) != "null" {
		var c Card
		if json.Unmarshal(card, &c) == nil {
			m.Card = &c
		}
	}
	return m, nil
}

func scanMsgs(rows interface {
	Next() bool
	Scan(...any) error
	Err() error
	Close()
}, err error) ([]Message, error) {
	if err != nil {
		return nil, fmt.Errorf("store: list messages: %w", err)
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		m, err := scanMsg(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func emptyNil(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// InsertMessage stores m. For an inbound message with a ClientMsgID that
// already exists in the conversation, the stored row is returned with
// created=false (dedupe).
func InsertMessage(ctx context.Context, q DBTX, m Message) (Message, bool, error) {
	if m.Status == "" {
		m.Status = MessageSent
	}
	var chips, card any
	if len(m.Chips) > 0 {
		b, _ := json.Marshal(m.Chips)
		chips = b
	}
	if m.Card != nil {
		b, _ := json.Marshal(m.Card)
		card = b
	}
	var at any
	if !m.CreatedAt.IsZero() {
		at = m.CreatedAt
	}
	out, err := scanMsg(q.QueryRow(ctx, `
		INSERT INTO messages (conversation_id, direction, channel, sender, sender_name, text, masked_text, template_id,
		                      language, client_msg_id, in_reply_to, chips_json, card_json, status, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11::uuid, $12, $13, $14, coalesce($15::timestamptz, now()))
		ON CONFLICT (conversation_id, client_msg_id) WHERE client_msg_id IS NOT NULL DO NOTHING
		RETURNING `+msgCols,
		m.ConversationID, m.Direction, m.Channel, m.Sender, emptyNil(m.SenderName), m.Text, emptyNil(m.MaskedText),
		emptyNil(m.TemplateID), emptyNil(m.Language), emptyNil(m.ClientMsgID), emptyNil(m.InReplyTo), chips, card,
		m.Status, at))
	if err == nil {
		return out, true, nil
	}
	if !errors.Is(err, ErrNotFound) || m.ClientMsgID == "" {
		return Message{}, false, fmt.Errorf("store: insert message: %w", err)
	}
	out, err = GetMessageByClientID(ctx, q, m.ConversationID, m.ClientMsgID)
	return out, false, err
}

// GetMessageByClientID finds a message by its channel/client id.
func GetMessageByClientID(ctx context.Context, q DBTX, convID, clientMsgID string) (Message, error) {
	return scanMsg(q.QueryRow(ctx, `SELECT `+msgCols+` FROM messages WHERE conversation_id = $1 AND client_msg_id = $2`,
		convID, clientMsgID))
}

// ListMessages returns a conversation's transcript in order (drafts included).
func ListMessages(ctx context.Context, q DBTX, convID string) ([]Message, error) {
	rows, err := q.Query(ctx, `SELECT `+msgCols+` FROM messages WHERE conversation_id = $1 ORDER BY seq`, convID)
	return scanMsgs(rows, err)
}

// ListReplies returns the outbound messages sent in reply to an inbound one.
func ListReplies(ctx context.Context, q DBTX, inboundID string) ([]Message, error) {
	rows, err := q.Query(ctx, `SELECT `+msgCols+` FROM messages WHERE in_reply_to = $1 AND direction = 'out' ORDER BY seq`, inboundID)
	return scanMsgs(rows, err)
}

// CountOutboundByTemplate counts sent outbound messages with a template id.
func CountOutboundByTemplate(ctx context.Context, q DBTX, convID, templateID string) (int, error) {
	var n int
	err := q.QueryRow(ctx, `SELECT count(*) FROM messages WHERE conversation_id = $1 AND direction = 'out'
		AND status = 'sent' AND template_id = $2`, convID, templateID).Scan(&n)
	return n, err
}

// GetIdempotentResponse returns a stored response for (scope, key).
func GetIdempotentResponse(ctx context.Context, q DBTX, scope, key string) (json.RawMessage, error) {
	var b []byte
	err := q.QueryRow(ctx, `SELECT response_json FROM api_idempotency WHERE scope = $1 AND key = $2 AND response_json IS NOT NULL`,
		scope, key).Scan(&b)
	if err != nil {
		return nil, NotFound(err)
	}
	return b, nil
}

// PutIdempotentResponse stores a response for (scope, key) (first writer wins).
func PutIdempotentResponse(ctx context.Context, q DBTX, scope, key, convID string, resp json.RawMessage) error {
	_, err := q.Exec(ctx, `INSERT INTO api_idempotency (scope, key, conversation_id, response_json) VALUES ($1, $2, $3::uuid, $4)
		ON CONFLICT (scope, key) DO NOTHING`, scope, key, emptyNil(convID), []byte(resp))
	if err != nil {
		return fmt.Errorf("store: put idempotent response: %w", err)
	}
	return nil
}
