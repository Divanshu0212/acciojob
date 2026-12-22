package channels

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/safety"
	"github.com/Divanshu0212/acciojob/internal/store"
)

// Send-gate errors (match with errors.Is). Each means nothing was sent.
var (
	ErrOptedOut      = errors.New("channels: customer opted out")
	ErrHumanOwned    = errors.New("channels: conversation is owned by a human")
	ErrClosed        = errors.New("channels: conversation is closed")
	ErrKilled        = errors.New("channels: agent kill switch is on")
	ErrPromise       = errors.New("channels: promise guard blocked the message")
	ErrEmpty         = errors.New("channels: empty message")
	ErrSuppressCheck = errors.New("channels: suppression check failed")
)

// OptOutAckTemplate is the one message an opted-out customer may still get
// (exactly once per conversation).
const OptOutAckTemplate = "OPTOUT_ACK"

// OutMessage is a message about to be sent.
type OutMessage struct {
	// Sender: "agent" | "system" | "ops:<user>".
	Sender     string
	SenderName string
	Text       string
	TemplateID string // "" = free text (always promise-guarded)
	Language   string
	Channel    string // default: the conversation's channel
	Chips      []store.Chip
	Card       *store.Card
	InReplyTo  string // inbound message id this answers
	// Draft stores the message without sending it (autonomy draft_only).
	Draft bool
	// Final allows an agent message in a closed state: the closing line
	// itself (CLOSE_ABUSE) or the one-time CLOSED_FOLLOWUP.
	Final bool
	// ForbiddenPhrases are brand extras for the promise guard (free text).
	ForbiddenPhrases []string
	// EchoesCustomerText marks a template that repeats customer-supplied
	// text (an address read-back): its variables are data, so the promise
	// guard is skipped for it ("Free School Street" is a street, not an
	// offer). Free text is always guarded.
	EchoesCustomerText bool
}

// Recipient identifies the customer for the suppression gate.
type Recipient struct {
	PhoneHash string        // safety.PhoneHash; "" = check by AWB only
	Vault     *safety.Vault // masks masked_text; nil = regex-only masking
}

// KillFunc reports whether the agent is switched off for a brand.
type KillFunc func(ctx context.Context, brand string) (bool, error)

// Gateway is the only path to a customer. Every send re-reads ownership and
// state (FOR SHARE, so a concurrent takeover waits for the send or blocks
// it), re-checks suppression and the kill switch, runs the promise guard,
// stores the message and timeline entry, and publishes events.
type Gateway struct {
	st      *store.Store
	broker  *Broker
	clock   clock.Clock
	killed  KillFunc
	log     *slog.Logger
	logMask func(string) string
	// optOutScope is OPTOUT_SCOPE for non-eval channels ("" = phone).
	optOutScope store.OptOutScope
}

// NewGateway builds a gateway. killed may be nil (never killed).
func NewGateway(st *store.Store, broker *Broker, clk clock.Clock, killed KillFunc, log *slog.Logger) *Gateway {
	if clk == nil {
		clk = clock.Real{}
	}
	if log == nil {
		log = slog.Default()
	}
	return &Gateway{st: st, broker: broker, clock: clk, killed: killed, log: log.With("component", "gateway"), logMask: safety.LogMasker()}
}

// SetOptOutScope sets the default opt-out scope (OPTOUT_SCOPE) for
// non-eval channels; call before use. Eval is always shipment-scoped.
func (g *Gateway) SetOptOutScope(s store.OptOutScope) { g.optOutScope = s }

// Broker returns the event broker.
func (g *Gateway) Broker() *Broker { return g.broker }

func isAgentSender(s string) bool {
	return s == store.SenderAgent || s == store.SenderSystem || s == ""
}

// Send delivers m on conv. It returns the stored message, or a send-gate
// error (nothing stored except a timeline note).
func (g *Gateway) Send(ctx context.Context, conv store.Conversation, rcpt Recipient, m OutMessage) (store.Message, error) {
	m.Text = strings.TrimSpace(m.Text)
	if m.Text == "" {
		return store.Message{}, ErrEmpty
	}
	if m.Sender == "" {
		m.Sender = store.SenderAgent
	}
	if m.Channel == "" {
		m.Channel = conv.Channel
	}
	agent := isAgentSender(m.Sender)

	if agent && g.killed != nil {
		k, err := g.killed(ctx, conv.Brand)
		if err != nil {
			return store.Message{}, fmt.Errorf("channels: kill switch check: %w", err)
		}
		if k {
			g.blocked(ctx, conv, m, "kill_switch")
			return store.Message{}, ErrKilled
		}
	}
	if m.TemplateID == "" || !m.EchoesCustomerText {
		var extra []string
		if m.TemplateID == "" {
			extra = m.ForbiddenPhrases
		}
		guard := safety.NewPromiseGuard(safety.DefaultAllowList, extra)
		if v := guard.CheckOutgoing(safety.Outgoing{TemplateID: m.TemplateID, Text: m.Text, Lang: m.Language}); v.Blocked {
			g.blocked(ctx, conv, m, "promise_guard:"+strings.Join(v.Hits, ","))
			return store.Message{}, fmt.Errorf("%w: %s", ErrPromise, strings.Join(v.Hits, ", "))
		}
	}

	masked := g.logMask(m.Text)
	if rcpt.Vault != nil {
		masked = rcpt.Vault.Mask(m.Text)
	}
	status := store.MessageSent
	if m.Draft {
		status = store.MessageDraft
	}
	now := g.clock.Now()
	var (
		msg     store.Message
		evID    int64
		gateErr error
	)
	err := g.st.WithTx(ctx, func(tx pgx.Tx) error {
		var owner, state string
		if err := tx.QueryRow(ctx, `SELECT owner, state FROM conversations WHERE id = $1 FOR SHARE`, conv.ID).Scan(&owner, &state); err != nil {
			return store.NotFound(err)
		}
		// The STOP acknowledgement is the one agent message allowed while a
		// human owns the conversation (legal: confirm the opt-out once).
		ack := m.TemplateID == OptOutAckTemplate
		if agent && owner == store.OwnerHuman && !ack {
			gateErr = ErrHumanOwned
			return nil
		}
		if agent && store.Closed(state) && !m.Final && !ack {
			gateErr = ErrClosed
			return nil
		}
		sup, err := g.suppressed(ctx, tx, conv, rcpt.PhoneHash)
		if err != nil {
			return err
		}
		if sup || state == store.StateOptedOut {
			if !ack || !agent {
				gateErr = ErrOptedOut
				return nil
			}
			n, err := store.CountOutboundByTemplate(ctx, tx, conv.ID, OptOutAckTemplate)
			if err != nil {
				return err
			}
			if n > 0 {
				gateErr = ErrOptedOut
				return nil
			}
		}
		msg, _, err = store.InsertMessage(ctx, tx, store.Message{
			ConversationID: conv.ID, Direction: store.DirectionOut, Channel: m.Channel, Sender: m.Sender,
			SenderName: m.SenderName, Text: m.Text, MaskedText: masked, TemplateID: m.TemplateID, Language: m.Language,
			InReplyTo: m.InReplyTo, Chips: m.Chips, Card: m.Card, Status: status, CreatedAt: now,
		})
		if err != nil {
			return err
		}
		typ := "message.out"
		if m.Draft {
			typ = "message.draft"
		}
		cid := conv.ID
		evID, err = store.Append(ctx, tx, store.Event{
			ConversationID: &cid, AWB: conv.AWB, At: now, Actor: actorOf(m.Sender), Type: typ,
			Payload:       map[string]any{"message_id": msg.ID, "template_id": m.TemplateID, "language": m.Language, "masked_text": masked, "channel": m.Channel},
			CorrelationID: msg.ID,
		})
		return err
	})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.Message{}, err
		}
		return store.Message{}, fmt.Errorf("%w: %w", ErrSuppressCheck, err)
	}
	if gateErr != nil {
		g.blocked(ctx, conv, m, gateReason(gateErr))
		return store.Message{}, gateErr
	}
	g.broker.Publish(Event{Type: EventMessageCreated, ConversationID: conv.ID, Brand: conv.Brand, At: now,
		Data: MessageEvent{ConversationID: conv.ID, Message: msg}})
	g.broker.Publish(Event{Type: EventTimelineAppended, ConversationID: conv.ID, Brand: conv.Brand, At: now,
		Data: TimelineEvent{ConversationID: conv.ID, Event: StoredToTimeline(store.StoredEvent{ID: evID, ConversationID: &conv.ID,
			AWB: conv.AWB, At: now, Actor: actorOf(m.Sender), Type: "message.out", CorrelationID: msg.ID,
			Payload: mustJSON(map[string]any{"message_id": msg.ID, "template_id": m.TemplateID, "language": m.Language})})}})
	return msg, nil
}

func (g *Gateway) suppressed(ctx context.Context, q store.DBTX, conv store.Conversation, phoneHash string) (bool, error) {
	scope := store.ScopeForChannel(conv.Channel, g.optOutScope)
	if phoneHash == "" {
		return store.IsSuppressed(ctx, q, conv.TenantID, "", conv.AWB, scope)
	}
	err := safety.CanSend(ctx, store.Suppressor{DB: q, TenantID: conv.TenantID, Scope: scope}, phoneHash, conv.AWB)
	switch {
	case err == nil:
		return false, nil
	case errors.Is(err, safety.ErrSuppressed):
		return true, nil
	}
	return false, err
}

// blocked records a refused send on the timeline (masked; never the text).
func (g *Gateway) blocked(ctx context.Context, conv store.Conversation, m OutMessage, reason string) {
	cid := conv.ID
	_, err := store.Append(context.WithoutCancel(ctx), g.st.Pool, store.Event{
		ConversationID: &cid, AWB: conv.AWB, At: g.clock.Now(), Actor: store.ActorSystem, Type: "message.blocked",
		Payload: map[string]any{"reason": reason, "template_id": m.TemplateID, "sender": senderKind(m.Sender)},
	})
	if err != nil {
		g.log.Warn("timeline append failed", "err", err)
	}
	g.log.Info("outbound message blocked", "conversation_id", conv.ID, "reason", reason, "template_id", m.TemplateID)
}

func gateReason(err error) string {
	switch {
	case errors.Is(err, ErrHumanOwned):
		return "human_owned"
	case errors.Is(err, ErrClosed):
		return "closed"
	case errors.Is(err, ErrOptedOut):
		return "opted_out"
	}
	return err.Error()
}

func actorOf(sender string) string {
	if strings.HasPrefix(sender, "ops:") {
		return sender
	}
	if sender == store.SenderSystem {
		return store.ActorSystem
	}
	return store.ActorAgent
}

func senderKind(sender string) string {
	if strings.HasPrefix(sender, "ops:") {
		return "ops"
	}
	return sender
}

// MessageEvent is message.created's data.
type MessageEvent struct {
	ConversationID string        `json:"conversation_id"`
	Message        store.Message `json:"message"`
}

// TimelineEvent is timeline.appended's data.
type TimelineEvent struct {
	ConversationID string        `json:"conversation_id"`
	Event          TimelineEntry `json:"event"`
}

// TimelineEntry is the contract's TimelineEvent.
type TimelineEntry struct {
	ID            int64           `json:"id"`
	At            time.Time       `json:"at"`
	Actor         string          `json:"actor"`
	Type          string          `json:"type"`
	Payload       json.RawMessage `json:"payload"`
	CorrelationID string          `json:"correlation_id,omitempty"`
}

// StoredToTimeline converts a stored event to the contract shape.
func StoredToTimeline(e store.StoredEvent) TimelineEntry {
	p := e.Payload
	if len(p) == 0 {
		p = json.RawMessage("{}")
	}
	return TimelineEntry{ID: e.ID, At: e.At, Actor: e.Actor, Type: e.Type, Payload: p, CorrelationID: e.CorrelationID}
}

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage("{}")
	}
	return b
}
