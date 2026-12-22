// Package incident explains one conversation to someone who was not there:
// what the customer asked, what the agent understood, read back and booked,
// why the result differs from the request if it does, and which other recent
// conversations went the same way.
//
// Everything is derived by rules from stored facts (timeline, write ledger,
// masked messages); no LLM is involved. The same classifier runs on the
// conversation in question and on the ones it is compared with, so "same
// cause and same trigger" means exactly that.
package incident

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/Divanshu0212/acciojob/internal/agent/datewin"
	"github.com/Divanshu0212/acciojob/internal/agent/engine"
	"github.com/Divanshu0212/acciojob/internal/llm"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tms"
	"github.com/Divanshu0212/acciojob/internal/writeback"
)

// Target is an outcome for the shipment: what was asked, read back or booked.
type Target struct {
	Action string // engine.Action*
	Date   string // YYYY-MM-DD, deliveries only
	Slot   string // "" = not named
	Ref    string // address updates only: tells two addresses apart without showing them
}

func (t Target) empty() bool { return t.Action == "" }

func (t Target) delivery() bool { return t.Action == engine.ActionReattempt }

// meets reports whether a booking of t gives the customer what want asks for;
// parts want does not name are free.
func (t Target) meets(want Target) bool {
	return t.Action == want.Action && (want.Date == "" || t.Date == want.Date) && (want.Slot == "" || t.Slot == want.Slot) &&
		(want.Ref == "" || t.Ref == want.Ref)
}

// sameThing: a delivery and a return are two answers to one question; an
// address or a payment change is a question of its own.
func sameThing(a, b string) bool { return topic(a) == topic(b) }

func topic(action string) string {
	if action == engine.ActionRTO {
		return engine.ActionReattempt
	}
	return action
}

// Turn is one customer message and what the agent made of it.
type Turn struct {
	MessageID string
	At        time.Time
	Masked    string

	Intent string // dominant intent of the rules
	Day    string // the day acted on, YYYY-MM-DD
	Slot   string // the time of day acted on
	ByLLM  bool   // the day came from the language model; the rules had none
	// HasAddress: the message carries (part of) an address.
	HasAddress bool

	Proposal *Proposal // read back in this turn
	Declined bool      // answered a read-back with no
	Amends   bool      // asked for a change after a booking
	AtLimit  bool      // ... which the brand's limit refused
	Handoff  string    // engine handoff reason
}

// Proposal is an outcome the agent read back.
type Proposal struct {
	Target Target
	Asked  Target // what the customer had asked for; differs from Target when Shift is set
	Shift  string // why another day or time was offered (engine.DateShift reasons)
	Turn   *Turn
}

// Booking is one confirmed outcome and what became of it in the TMS.
type Booking struct {
	Target   Target
	By       string // "customer" or "ops:<user>"
	At       time.Time
	Proposal *Proposal // the read-back a customer said yes to
	Yes      *Turn     // the message that said yes
	Write    *store.TMSWrite

	AwaitingApproval bool
	ApprovedBy       string
	Lost             string // first reason the TMS's answer was unknown; "" = never
	LostAt           time.Time
	SettledAt        time.Time
}

func (b *Booking) byOps() bool { return writeback.IsOpsActor(b.By) }

func (b *Booking) landed() bool {
	return b.Write != nil && writeback.Status(b.Write.Status).Succeeded()
}

func (b *Booking) unsettled() bool { return b.Write != nil && !store.WriteStatusFinal(b.Write.Status) }

// asked is what the customer had asked for when b was read back.
func (b *Booking) asked() Target {
	if b.Proposal != nil {
		return b.Proposal.Asked
	}
	return Target{}
}

// history is a conversation in the order it happened.
type history struct {
	conv     store.IncidentConv
	turns    []*Turn
	bookings []*Booking
	handoff  string // last reason the conversation went to the desk
}

func (h *history) optedOut() bool {
	return h.conv.State == store.StateOptedOut || slices.Contains(h.conv.Flags, store.FlagOptedOut)
}

// about returns the bookings on the same question as action.
func (h *history) about(action string) []*Booking {
	var out []*Booking
	for _, b := range h.bookings {
		if sameThing(b.Target.Action, action) {
			out = append(out, b)
		}
	}
	return out
}

// between returns the customer turns after from and before to (nil = open).
func (h *history) between(from, to *Booking) []*Turn {
	var out []*Turn
	for _, t := range h.turns {
		if from.Yes != nil && !after(h.turns, t, from.Yes) || from.Yes == nil && !t.At.After(from.At) {
			continue
		}
		if to != nil && (to.Yes != nil && !after(h.turns, to.Yes, t) || to.Yes == nil && t.At.After(to.At)) {
			continue
		}
		out = append(out, t)
	}
	return out
}

func after(turns []*Turn, a, b *Turn) bool { return slices.Index(turns, a) > slices.Index(turns, b) }

type outcomePayload struct {
	Action        string `json:"action"`
	Date          string `json:"date"`
	Slot          string `json:"slot"`
	City          string `json:"city"`
	Pincode       string `json:"pincode"`
	RequestedDate string `json:"requested_date"`
	RequestedSlot string `json:"requested_slot"`
	ShiftReason   string `json:"shift_reason"`
	Reason        string `json:"reason"`
}

func (p outcomePayload) target() Target {
	t := Target{Action: p.Action, Date: p.Date, Slot: p.Slot}
	if p.Action == engine.ActionAddressUpdate {
		t.Ref = p.City + " " + p.Pincode
	}
	return t
}

func (p outcomePayload) asked() Target {
	t := p.target()
	if p.ShiftReason != "" {
		t.Date, t.Slot = p.RequestedDate, p.RequestedSlot
	}
	return t
}

// replay rebuilds a conversation from its record.
func replay(r store.IncidentRecord) *history {
	h := &history{conv: r.Conv}
	writes := map[string]*store.TMSWrite{}
	for i := range r.Writes {
		writes[r.Writes[i].IdempotencyKey] = &r.Writes[i]
	}
	var cur *Turn      // the customer turn being handled
	var last *Proposal // the last read-back
	var open *Booking  // the last confirmed outcome, until its write is known
	byKey := map[string]*Booking{}
	for _, e := range r.Events {
		var p outcomePayload
		_ = json.Unmarshal(e.Payload, &p)
		switch e.Type {
		case "message.in":
			var m struct {
				MessageID string `json:"message_id"`
				Text      string `json:"masked_text"`
			}
			_ = json.Unmarshal(e.Payload, &m)
			cur = &Turn{MessageID: m.MessageID, At: e.At, Masked: m.Text}
			h.turns = append(h.turns, cur)
		case "turn.trace":
			if cur != nil {
				readTrace(cur, e.Payload)
			}
			cur = nil // the trace closes the turn
		case "outcome.proposed":
			last = &Proposal{Target: p.target(), Asked: p.asked(), Shift: p.ShiftReason, Turn: cur}
			if cur != nil {
				cur.Proposal = last
			}
		case "outcome.rejected_by_customer", "outcome.withdrawn":
			if cur != nil {
				cur.Declined = true
			}
		case "amendment.requested", "amendment.limit":
			if cur != nil {
				cur.Amends, cur.AtLimit = true, cur.AtLimit || e.Type == "amendment.limit"
			}
		case "handoff.ops":
			h.handoff = p.Reason
			if cur != nil {
				cur.Handoff = p.Reason
			}
		case "outcome.confirmed":
			open = &Booking{Target: p.target(), By: e.Actor, At: e.At}
			if e.Actor == store.ActorCustomer {
				open.Yes = cur
				if last != nil && last.Target == open.Target {
					open.Proposal = last
				}
			}
			h.bookings = append(h.bookings, open)
		case "approval.requested":
			if open != nil {
				open.AwaitingApproval = true
			}
		case "approval.granted":
			if open != nil {
				open.AwaitingApproval, open.ApprovedBy = false, e.Actor
			}
		case "tms.write.intent":
			if open != nil && open.Write == nil && open.Target.Action == p.Action {
				open.Write = writes[e.CorrelationID]
				byKey[e.CorrelationID] = open
			}
		case "tms.write.ambiguous":
			// Later rounds of the same write repeat the event; the first says why.
			if b := byKey[e.CorrelationID]; b != nil && b.Lost == "" {
				b.Lost, b.LostAt = p.Reason, e.At
				if b.Lost == "" {
					b.Lost = "no_answer"
				}
			}
		case "tms.write.succeeded", "tms.write.reconciled":
			if b := byKey[e.CorrelationID]; b != nil {
				b.SettledAt = e.At
			}
		}
	}
	for _, b := range h.bookings {
		b.finish(r.Writes)
	}
	return h
}

// finish links a repeated booking to the write it replayed (the ledger sends
// the same confirmed outcome only once) and takes the address apart by its
// full text.
func (b *Booking) finish(writes []store.TMSWrite) {
	if b.Write == nil && !b.AwaitingApproval {
		for i := range writes {
			w := &writes[i]
			var p outcomePayload
			_ = json.Unmarshal(w.PayloadJSON, &p)
			if w.Action == b.Target.Action && p.Date == b.Target.Date && p.Slot == b.Target.Slot && !w.CreatedAt.After(b.At) {
				b.Write = w
			}
		}
	}
	if b.Write != nil && b.Target.Action == engine.ActionAddressUpdate {
		b.Target.Ref = strings.ToLower(string(b.Write.PayloadJSON))
	}
}

// readTrace takes the reading the agent acted on from the Decision Trace.
func readTrace(t *Turn, raw json.RawMessage) {
	var tr struct {
		Rules engine.TraceRules `json:"rules"`
		LLM   *struct {
			Used bool           `json:"used"`
			JSON llm.Extraction `json:"json"`
		} `json:"llm"`
	}
	if json.Unmarshal(raw, &tr) != nil {
		return
	}
	if len(tr.Rules.Intents) > 0 {
		t.Intent = tr.Rules.Intents[0]
	}
	if _, err := time.Parse(time.DateOnly, tr.Rules.Date); err == nil {
		t.Day = tr.Rules.Date
	}
	if tms.ValidSlot(tr.Rules.Slot) {
		t.Slot = tr.Rules.Slot
	}
	for _, v := range tr.Rules.Address {
		t.HasAddress = t.HasAddress || v != ""
	}
	if tr.LLM == nil || !tr.LLM.Used {
		return
	}
	read := llm.ToNLU(llm.ExtractResponse{Extraction: tr.LLM.JSON})
	t.HasAddress = t.HasAddress || read.Address != nil
	if read.Date != nil {
		if day, err := datewin.Resolve(*read.Date, t.At); err == nil {
			t.ByLLM = t.Day == ""
			t.Day = day.Format(time.DateOnly)
		}
	}
	if read.Slot != nil && t.Slot == "" && tms.ValidSlot(*read.Slot) {
		t.Slot = *read.Slot
	}
}
