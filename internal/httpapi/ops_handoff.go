package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/Divanshu0212/acciojob/internal/agent/datewin"
	"github.com/Divanshu0212/acciojob/internal/agent/engine"
	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
	"github.com/Divanshu0212/acciojob/internal/agent/templates"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

// The handoff card: three lines on why the conversation is on the desk and a
// reply to start from. It is built from the record. With an LLM configured,
// the model retells why and what the customer said while something is open;
// what is open always comes from the record, because a model that is told to
// name a blocker invents one.

func needsHandoffCard(s store.ConvSummaryRow) bool {
	return s.View == store.ViewNeedsHuman || s.Owner == store.OwnerHuman
}

type handoffResp struct {
	Handoff *Handoff `json:"handoff"`
}

// handoffCard serves the card apart from the detail, because the summary
// may wait for the LLM.
func (m *OpsModule) handoffCard(w http.ResponseWriter, r *http.Request) {
	s, err := store.GetConversationSummary(r.Context(), m.Store.Pool, chi.URLParam(r, "id"))
	if err != nil {
		m.storeError(w, err)
		return
	}
	h, err := m.handoff(r.Context(), s)
	if err != nil {
		m.engineError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, handoffResp{Handoff: h})
}

// handoff is the cached card (rebuilt only when the conversation changed).
func (m *OpsModule) handoff(ctx context.Context, s store.ConvSummaryRow) (*Handoff, error) {
	if !needsHandoffCard(s) {
		return nil, nil
	}
	m.hoMu.Lock()
	c, ok := m.hoCache[s.ID]
	m.hoMu.Unlock()
	if ok && c.updated.Equal(s.UpdatedAt) {
		return c.h, nil
	}
	v, err := m.Engine.View(ctx, s.ID)
	if err != nil {
		return nil, err
	}
	var slots engine.Slots
	if len(s.Slots) > 0 {
		_ = json.Unmarshal(s.Slots, &slots)
	}
	h := recordHandoff(s, v, slots, m.Clock.Now())
	if m.LLM.Mode != engine.LLMModeOff && v.Conversation.FirstReplyAt != nil && !settled(v, slots) && deskCode(v) != reasonOtherOrder {
		if l := m.llmHandoff(ctx, s.ID, statusLine(v, slots)); l != nil {
			h = l
		}
	}
	m.hoMu.Lock()
	if len(m.hoCache) > 2000 {
		m.hoCache = map[string]hoCached{}
	}
	m.hoCache[s.ID] = hoCached{updated: s.UpdatedAt, h: h}
	m.hoMu.Unlock()
	return h, nil
}

// llmHandoff asks the engine for the model-written card; nil when the model
// did not answer (the engine's own rules summary has no suggested reply).
func (m *OpsModule) llmHandoff(ctx context.Context, id, status string) *Handoff {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	sum, err := m.Engine.HandoffSummary(ctx, id)
	if err != nil {
		m.Logger.Warn("handoff summary", "conversation_id", id, "err", err)
		return nil
	}
	if strings.TrimSpace(sum.SuggestedReply) == "" {
		return nil
	}
	var lines []string
	for _, l := range []struct{ k, v string }{{"Reason", sum.Reason}, {"Customer said", sum.CustomerSaid}} {
		if v := strings.Join(strings.Fields(l.v), " "); v != "" {
			lines = append(lines, l.k+": "+v)
		}
	}
	lines = append(lines, status)
	return &Handoff{Summary: strings.Join(lines, "\n"), SuggestedReply: strings.TrimSpace(sum.SuggestedReply), Source: "llm"}
}

var reasonLabels = map[string]string{
	tms.ReasonCustomerNotReachable:    "customer not reachable",
	tms.ReasonAddressIssue:            "address issue",
	tms.ReasonFutureDeliveryRequested: "later delivery requested",
	tms.ReasonCustomerRefused:         "customer refused",
	tms.ReasonCODNotReady:             "cash not ready",
}

// reasonOtherOrder: the customer named a shipment that is not theirs. The
// model takes such a message for a request about this order and suggests a
// reply that agrees to it, so this card is built from the record only.
const reasonOtherOrder = "other_order"

// handoffReasons explains the engine's handoff.ops reasons.
var handoffReasons = map[string]string{
	"kill_switch":        "the agent is switched off for this brand",
	"customer_asked":     "the customer asked for a person",
	"low_confidence":     "the agent could not understand the customer",
	"off_topic_x3":       "the customer kept writing about something else",
	"no_reply":           "the customer did not reply to the reminder",
	"high_value_refusal": "a high-value order was refused",
	"action_not_allowed": "this brand does not let the agent do what the customer asked",
	"amendment_limit":    "the order was already changed as often as the brand allows",
	reasonOtherOrder:     "the customer wrote about a different shipment number",
	"booking_wrong":      "the customer says that what was booked is wrong",
	"change_after_rto":   "the customer wants a change after the return was booked",
	"tms_rejected":       "the TMS rejected the update",
	"write_failed":       "the TMS update failed",
	"write_error":        "the TMS update failed",
	"ledger_guard":       "the write ledger refused the update",
	"reconcile_rejected": "the TMS rejected the update",
	"reconcile_failed":   "the TMS update failed",
}

func quote(s string, limit int) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > limit {
		r = append(r[:limit-1], '…')
	}
	return "“" + string(r) + "”"
}

func describeAction(action, date, slot string) string {
	switch action {
	case engine.ActionReattempt:
		out := "re-delivery"
		if d, err := time.Parse("2006-01-02", date); err == nil {
			out += " on " + d.Format("Mon, 2 Jan")
		}
		if slot != "" {
			out += " (" + slot + ")"
		}
		return out
	case engine.ActionAddressUpdate:
		return "the new address"
	case engine.ActionPrepaid:
		return "the switch to online payment"
	case engine.ActionRTO:
		return "the return to the brand"
	}
	return action
}

// deskCode is the engine's reason for passing the conversation on ("" = it
// did not, or a person already dealt with it).
func deskCode(v engine.View) string {
	for i := len(v.Timeline) - 1; i >= 0; i-- {
		switch v.Timeline[i].Type {
		case "takeover.ended": // handled once and given back to the agent
			return ""
		case "kill_switch":
			return "kill_switch"
		case "handoff.ops":
			var p struct {
				Reason string `json:"reason"`
			}
			_ = json.Unmarshal(v.Timeline[i].Payload, &p)
			return p.Reason
		}
	}
	return ""
}

// deskReason is deskCode in words.
func deskReason(v engine.View) string {
	code := deskCode(v)
	if t, ok := handoffReasons[code]; ok {
		return t
	}
	return strings.ReplaceAll(code, "_", " ")
}

// settled: the outcome is in the TMS, the customer asked for no change and
// the agent did not pass the conversation on.
func settled(v engine.View, slots engine.Slots) bool {
	return v.Outcome != nil && v.Outcome.Status == engine.OutcomeWritten &&
		!slots.Amending && slots.Proposal == nil && deskReason(v) == ""
}

// statusLine is the last line of the card: what is open, and why the agent
// passed the conversation on.
func statusLine(v engine.View, slots engine.Slots) string {
	if d := deskReason(v); d != "" {
		return "On the desk because " + d + "; " + openPoint(v, slots)
	}
	return "Open: " + openPoint(v, slots)
}

// openPoint is what is in the TMS and what the conversation is waiting for.
func openPoint(v engine.View, slots engine.Slots) string {
	if o := v.Outcome; o != nil {
		switch o.Status {
		case engine.OutcomeWritten:
			done := "already in the TMS: " + describeAction(o.Action, o.Date, o.Slot)
			if slots.Amending {
				return done + ", but the customer wants a change; " + waitingFor(v, slots)
			}
			return done
		case engine.OutcomePendingTMS:
			return "confirmed, but the TMS has not accepted it yet: " + describeAction(o.Action, o.Date, o.Slot)
		}
	}
	return waitingFor(v, slots)
}

func waitingFor(v engine.View, slots engine.Slots) string {
	if p := slots.Proposal; p != nil {
		if slots.AwaitingApproval {
			return "the customer said yes to " + describeAction(p.Action, p.Date, p.Slot) + "; it waits for your approval"
		}
		return "waiting for the customer's yes to " + describeAction(p.Action, p.Date, p.Slot)
	}
	switch nlu.Expected(v.Conversation.Expected) {
	case nlu.ExpectDateSlot:
		switch {
		case slots.Date != "" && slots.Slot == "":
			return "time of day still missing for " + describeAction(engine.ActionReattempt, slots.Date, "")
		case slots.Date == "" && slots.Slot != "":
			return "delivery day still missing (" + slots.Slot + ")"
		}
		return "delivery day and time still missing"
	case nlu.ExpectAddress:
		return "full address still missing"
	case nlu.ExpectPincode:
		return "6-digit pincode still missing"
	case nlu.ExpectLandmark:
		return "asked for a landmark"
	case nlu.ExpectWantOrReturn:
		return "deliver or return is still open"
	case nlu.ExpectPaymentChoice:
		return "online payment or cash is still open"
	}
	return "nothing agreed with the customer yet"
}

// recordHandoff builds the card from the record alone.
func recordHandoff(s store.ConvSummaryRow, v engine.View, slots engine.Slots, now time.Time) *Handoff {
	reason := reasonLabels[s.ReasonCode]
	if reason == "" {
		reason = strings.ToLower(strings.ReplaceAll(s.ReasonCode, "_", " "))
	}
	why := fmt.Sprintf("Shipment: %s, attempt %d, %s COD", reason, s.AttemptNo, templates.FormatINR(float64(s.CODAmount)))
	if s.CourierRemark != "" {
		why += "; the courier noted " + quote(s.CourierRemark, 80)
	}
	said := "Customer: has not replied"
	for i := len(v.Messages) - 1; i >= 0; i-- {
		if v.Messages[i].Direction == store.DirectionIn {
			said = "Customer said: " + quote(v.Messages[i].Text, 140)
			break
		}
	}
	return &Handoff{Summary: strings.Join([]string{why, said, statusLine(v, slots)}, "\n"), SuggestedReply: suggestReply(s, v, slots, now), Source: "record"}
}

// openQuestion is the reviewed template that asks for what is still open;
// when the agent was not waiting for anything, the reason code decides.
func openQuestion(s store.ConvSummaryRow, expected string) templates.ID {
	switch nlu.Expected(expected) {
	case nlu.ExpectDateSlot:
		return templates.AskDateSlot
	case nlu.ExpectAddress:
		return templates.AskAddress
	case nlu.ExpectPincode:
		return templates.AskPincode
	case nlu.ExpectLandmark:
		return templates.AskLandmark
	case nlu.ExpectWantOrReturn:
		return templates.WantOrReturn
	case nlu.ExpectPaymentChoice:
		return templates.PrepaidOffer
	}
	switch s.ReasonCode {
	case tms.ReasonAddressIssue:
		return templates.AskAddress
	case tms.ReasonCODNotReady:
		return templates.PrepaidOffer
	case tms.ReasonCustomerRefused:
		return templates.WantOrReturn
	}
	return templates.AskDateSlot
}

// suggestReply is the next message a person could send, in the customer's
// language, from the same reviewed templates the agent uses.
func suggestReply(s store.ConvSummaryRow, v engine.View, slots engine.Slots, now time.Time) string {
	items := make([]string, 0, len(s.Items))
	for _, it := range s.Items {
		items = append(items, it.Name)
	}
	vars := templates.Vars{Brand: s.Brand, Item: strings.Join(items, ", "), CODAmount: float64(s.CODAmount)}
	for _, o := range datewin.DefaultRules().ValidDays(now) {
		vars.Options = append(vars.Options, o.Date)
	}
	id := openQuestion(s, v.Conversation.Expected)
	o := v.Outcome
	if slots.Amending { // "Done, it is booked" is no answer to "wrong day"
		o = nil
	}
	switch {
	case o != nil && o.Status == engine.OutcomeWritten && o.Action == engine.ActionReattempt:
		id, vars.Date, vars.Slot = templates.ReattemptDone, engine.Proposal{Date: o.Date}.DateTime(), o.Slot
		if slices.Contains(slots.Written, engine.ActionPrepaid) {
			id = templates.ReattemptDonePrepaid // no "keep the cash ready"
		}
	case o != nil && o.Status == engine.OutcomeWritten && o.Action == engine.ActionAddressUpdate:
		id, vars.Line1, vars.Landmark, vars.City, vars.Pincode = templates.AddressDone, o.Line1, o.Landmark, o.City, o.Pincode
	case o != nil && o.Status == engine.OutcomeWritten && o.Action == engine.ActionRTO:
		if v.Conversation.FirstReplyAt == nil {
			return "" // the reviewed text thanks the customer for an answer they never gave
		}
		id = templates.RTODone
	case slots.Proposal != nil && slots.Proposal.Action == engine.ActionReattempt:
		id, vars.Date, vars.Slot = templates.ReattemptConfirm, slots.Proposal.DateTime(), slots.Proposal.Slot
	case slots.Proposal != nil && slots.Proposal.Action == engine.ActionAddressUpdate:
		p := slots.Proposal
		id, vars.Line1, vars.Landmark, vars.City, vars.Pincode = templates.AddressConfirm, p.Line1, p.Landmark, p.City, p.Pincode
	}
	text, err := templates.Render(id, s.Language, "", vars)
	if err != nil { // a variable this record does not have: fall back to the open question
		text, _ = templates.Render(openQuestion(s, v.Conversation.Expected), s.Language, "", vars)
	}
	if deskCode(v) == reasonOtherOrder { // first say whose order this chat is about
		if own, err := templates.Render(templates.Redirect, s.Language, "", vars); err == nil {
			text = strings.TrimSpace(own + " " + text)
		}
	}
	return text
}
