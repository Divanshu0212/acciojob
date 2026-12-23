package httpapi

import (
	"encoding/json"
	"math"
	"strings"
	"time"

	"github.com/Divanshu0212/acciojob/internal/llm"
	"github.com/Divanshu0212/acciojob/internal/metrics"
	"github.com/Divanshu0212/acciojob/internal/store"
)

// LLMResilience is the resilience payload's `llm` block: the LLM mode, the
// provider failover chain and every pooled API key (fingerprint only).
type LLMResilience struct {
	Mode  string        `json:"mode"`
	Chain []string      `json:"chain"`
	Keys  []llm.KeyStat `json:"keys"`
}

// ResiliencePayload is GET /api/ops/resilience (and resilience.tick): the
// TMS resilience data plus the LLM key pool.
type ResiliencePayload struct {
	metrics.Resilience
	LLM LLMResilience `json:"llm"`
}

// Wire types of docs/api-contract.md (mirrored by web/src/api/types.ts).

// APIMessage is the contract's Message. Status is an extension: "draft"
// for an agent draft awaiting a human (autonomy draft_only), omitted for
// sent/received messages; drafts never reach the customer chat.
type APIMessage struct {
	ID         string       `json:"id"`
	Direction  string       `json:"direction"`
	Sender     string       `json:"sender"` // agent | customer | ops | system
	SenderName string       `json:"sender_name,omitempty"`
	Text       string       `json:"text"`
	Language   string       `json:"language,omitempty"`
	Channel    string       `json:"channel"`
	TemplateID string       `json:"template_id,omitempty"`
	Chips      []store.Chip `json:"chips,omitempty"`
	Card       *store.Card  `json:"card,omitempty"`
	CreatedAt  time.Time    `json:"created_at"`
	Status     string       `json:"status,omitempty"`
}

// APIMessageFrom converts a stored message ("ops:<user>" → sender "ops").
func APIMessageFrom(m store.Message) APIMessage {
	out := APIMessage{ID: m.ID, Direction: m.Direction, Sender: m.Sender, SenderName: m.SenderName, Text: m.Text,
		Language: m.Language, Channel: m.Channel, TemplateID: m.TemplateID, Chips: m.Chips, Card: m.Card,
		CreatedAt: m.CreatedAt.UTC()}
	if u, ok := strings.CutPrefix(m.Sender, "ops:"); ok {
		out.Sender = "ops"
		if out.SenderName == "" {
			out.SenderName = u
		}
	}
	if m.Status == store.MessageDraft {
		out.Status = store.MessageDraft
	}
	return out
}

// APIMessages converts a list; drafts are dropped when includeDrafts is false.
func APIMessages(ms []store.Message, includeDrafts bool) []APIMessage {
	out := make([]APIMessage, 0, len(ms))
	for _, m := range ms {
		if !includeDrafts && m.Status == store.MessageDraft {
			continue
		}
		out = append(out, APIMessageFrom(m))
	}
	return out
}

// ConversationSummary is one row of the live queue: a conversation, or (with
// Queue set) an NDR nobody has contacted yet, whose id is its NDR event id.
type ConversationSummary struct {
	ID            string          `json:"id"`
	NDREventID    string          `json:"ndr_event_id"`
	View          string          `json:"view"` // waiting | scheduled | in_progress | needs_human | done
	AWB           string          `json:"awb"`
	Brand         string          `json:"brand"`
	ReasonCode    string          `json:"reason_code"`
	CourierRemark string          `json:"courier_remark"`
	Language      string          `json:"language"`
	State         string          `json:"state"`
	Owner         string          `json:"owner"`
	Outcome       json.RawMessage `json:"outcome"`
	CODAmount     int64           `json:"cod_amount"`
	AttemptNo     int             `json:"attempt_no"`
	Priority      float64         `json:"priority"` // ₹ at risk
	// PriorityFactors explain Priority (absent if it was scored differently).
	PriorityFactors    *store.PriorityFactors `json:"priority_factors,omitempty"`
	Flags              []string               `json:"flags"`
	AttemptedAt        time.Time              `json:"attempted_at"`
	OpenedAt           *time.Time             `json:"opened_at"`
	LastMessageAt      *time.Time             `json:"last_message_at"`
	LastMessagePreview *string                `json:"last_message_preview"`
	SLADueAt           *time.Time             `json:"sla_due_at"`
	ResolvedAt         *time.Time             `json:"resolved_at"`
	ChatURL            string                 `json:"chat_url"` // "" until a conversation exists
	TelegramURL        string                 `json:"telegram_url,omitempty"`
	Queue              *QueueRow              `json:"queue,omitempty"`
}

// ConversationDetailConv is the detail view's conversation block.
type ConversationDetailConv struct {
	ConversationSummary
	CustomerName string `json:"customer_name"`
	PhoneMasked  string `json:"phone_masked"`
	Address      string `json:"address"` // where the courier goes now
	// AddressOnOrder is the address the order came with, once a new one has
	// been written to the TMS.
	AddressOnOrder string `json:"address_on_order,omitempty"`
	Items          string `json:"items"`
}

// APIWrite is the contract's Write.
type APIWrite struct {
	ID             string          `json:"id"`
	Action         string          `json:"action"`
	IdempotencyKey string          `json:"idempotency_key"`
	Status         string          `json:"status"`
	Attempts       int             `json:"attempts"`
	LastError      string          `json:"last_error,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
	Payload        json.RawMessage `json:"payload"`
	// CourierNote is the instruction the courier reads with this write
	// (reattempt and RTO only; no PII).
	CourierNote string `json:"courier_note,omitempty"`
}

// WriteStatusAwaitingApproval is the pseudo status of a write a customer
// confirmed while the brand is in approve_writes mode (resolved detail #2).
const WriteStatusAwaitingApproval = "AWAITING_APPROVAL"

// APIWriteFrom converts a ledger row.
func APIWriteFrom(w store.TMSWrite) APIWrite {
	p := w.PayloadJSON
	if len(p) == 0 {
		p = json.RawMessage("{}")
	}
	return APIWrite{ID: w.ID, Action: w.Action, IdempotencyKey: w.IdempotencyKey, Status: w.Status, Attempts: w.Attempts,
		LastError: w.LastError, CreatedAt: w.CreatedAt.UTC(), UpdatedAt: w.UpdatedAt.UTC(), Payload: p,
		CourierNote: w.CourierNote}
}

// TMSTimelineEntry is one entry of the TMS's own shipment timeline.
type TMSTimelineEntry struct {
	At     time.Time `json:"at"`
	Event  string    `json:"event"`
	Detail string    `json:"detail"`
}

// TMSTimeline is GET /api/ops/conversations/{id}/tms-timeline: the
// shipment's own history as the TMS has it.
type TMSTimeline struct {
	Entries []TMSTimelineEntry `json:"entries"`
	// ReadAt is when the TMS last answered; null = never for this shipment.
	ReadAt *time.Time `json:"read_at"`
	// Stale: the TMS did not answer now; Entries are from ReadAt (or empty).
	Stale bool `json:"stale"`
}

// Handoff is the handoff card.
type Handoff struct {
	Summary        string `json:"summary"` // three lines
	SuggestedReply string `json:"suggested_reply"`
	Source         string `json:"source"` // record (built from our data) | llm
}

// ConversationDetail is GET /api/ops/conversations/{id}: everything we hold
// ourselves. The TMS timeline and the handoff card depend on other systems
// and have their own endpoints, so the page never waits for them.
type ConversationDetail struct {
	Conversation ConversationDetailConv `json:"conversation"`
	Messages     []APIMessage           `json:"messages"`
	Timeline     []any                  `json:"timeline"`
	Writes       []APIWrite             `json:"writes"`
	Trace        []json.RawMessage      `json:"trace"`
}

// CallEvent is the chat stream's `call` event.
type CallEvent struct {
	CallID   string `json:"call_id"`
	Language string `json:"language"`
	Greeting string `json:"greeting"`
}

// MaskPhone keeps the first two and last two digits of the national
// number: 9876543201 → 98XXXXXX01. Short or empty input → "XXXXXXXXXX"/"".
func MaskPhone(phone string) string {
	var d []byte
	for i := 0; i < len(phone); i++ {
		if phone[i] >= '0' && phone[i] <= '9' {
			d = append(d, phone[i])
		}
	}
	if len(d) == 0 {
		return ""
	}
	if len(d) > 10 {
		d = d[len(d)-10:]
	}
	if len(d) < 6 {
		return strings.Repeat("X", len(d))
	}
	return string(d[:2]) + strings.Repeat("X", len(d)-4) + string(d[len(d)-2:])
}

func round2(x float64) float64 { return math.Round(x*100) / 100 }
