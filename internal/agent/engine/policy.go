package engine

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Divanshu0212/acciojob/internal/agent/datewin"
	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
	"github.com/Divanshu0212/acciojob/internal/agent/templates"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tms"
	"github.com/Divanshu0212/acciojob/internal/writeback"
)

const (
	maxClarifications = 2 // the second failed clarification hands off
	maxOffTopic       = 3 // the third off-topic message in a row hands off
)

// decide is the policy step (§5.3 step 7): one decision per turn.
func (t *turn) decide(in nlu.Result) {
	top := in.Top()
	if top != nlu.IntentOffTopic {
		t.slots.OffTopicStreak = 0
	}
	switch {
	case top == nlu.IntentAbuse || (in.Flags.Abuse && in.Confident):
		t.closeAbuse()
		return
	case top == nlu.IntentHuman:
		t.handoff("customer_asked", templates.HandoffHuman)
		return
	}
	switch t.conv.State {
	case store.StateResolved, store.StatePendingTMS:
		t.afterResolved(in)
		return
	case store.StateConfirming:
		if t.slots.Proposal != nil {
			t.onConfirming(in)
			return
		}
	}
	t.route(in)
}

// route handles a turn that is not answering a confirm-back.
func (t *turn) route(in nlu.Result) {
	top := in.Top()
	exp := nlu.Expected(t.conv.Expected)
	hasDate := in.Date != nil || (in.Slot != nil)
	refuse := in.Has(nlu.IntentRefuseNotOrdered) || in.Has(nlu.IntentRefuseDontWant)
	switch {
	case top == nlu.IntentDiscountDemand || in.Flags.DiscountDemand:
		t.refusePromise(in, refuse)
	case top == nlu.IntentRefuseNotOrdered || top == nlu.IntentRefuseDontWant:
		t.proposeRTO(in)
	case top == nlu.IntentSwitchPrepaid:
		t.proposePrepaid()
	case top == nlu.IntentUpdateAddress || top == nlu.IntentProvidePincode:
		t.addressFlow(in)
	case (exp == nlu.ExpectAddress || exp == nlu.ExpectPincode || exp == nlu.ExpectLandmark) && in.Address != nil &&
		(in.Address.Line1 != "" || in.Address.Pincode != "" || in.Address.Landmark != ""):
		t.addressFlow(in)
	case top == nlu.IntentGhostDispute || (in.Flags.Ghost && in.Slot == nil && top == nlu.IntentReschedule):
		// "Nobody came today": the date names the failed attempt, not a
		// delivery request. Only a full date+slot continues straight on.
		if in.Date != nil && in.Slot != nil {
			t.dateFlow(in)
			return
		}
		days, cs := dayChips(t.e.rules, t.now, t.lang(), "")
		t.say(reply{id: templates.GhostAck, vars: templates.Vars{Options: days}, chips: cs})
		t.collect(nlu.ExpectDateSlot, DecisionAsk)
	case top == nlu.IntentCashLater && !hasDate:
		if t.prepaid() { // already on online payment: no "keep cash ready"
			t.askDateSlot()
			return
		}
		days, cs := dayChips(t.e.rules, t.now, t.lang(), "")
		t.say(reply{id: templates.CashLaterAskSlot, vars: templates.Vars{Options: days}, chips: cs})
		t.collect(nlu.ExpectDateSlot, DecisionAsk)
	case top == nlu.IntentReschedule || top == nlu.IntentCashLater || top == nlu.IntentWantIt:
		t.dateFlow(in)
	case top == nlu.IntentConfirmYes && exp == nlu.ExpectWantOrReturn:
		t.dateFlow(in) // "Would you still like it?" — "yes"
	case top == nlu.IntentConfirmYes && exp == nlu.ExpectPaymentChoice:
		t.proposePrepaid()
	case top == nlu.IntentOffTopic:
		t.redirect(in)
	default:
		t.clarify(templates.ClarifyGeneric)
	}
}

// onConfirming handles the answer to a confirm-back.
func (t *turn) onConfirming(in nlu.Result) {
	p := *t.slots.Proposal
	top := in.Top()
	switch {
	case top == nlu.IntentDiscountDemand || in.Flags.DiscountDemand:
		t.refusePromise(in, in.Has(nlu.IntentRefuseNotOrdered) || in.Has(nlu.IntentRefuseDontWant))
	case (top == nlu.IntentRefuseNotOrdered || top == nlu.IntentRefuseDontWant) && p.Action != ActionRTO:
		t.slots.clearProposal()
		t.proposeRTO(in)
	case top == nlu.IntentWantIt && p.Action == ActionRTO:
		// "DELIVER" after the return read-back: back to the date/slot flow.
		t.slots.clearProposal()
		t.event(store.ActorCustomer, "outcome.withdrawn", map[string]any{"action": ActionRTO, "reason": "customer wants delivery"}, "")
		t.dateFlow(in)
	case top == nlu.IntentSwitchPrepaid && p.Action != ActionPrepaid:
		t.slots.clearProposal()
		t.proposePrepaid()
	case t.correction(in, p):
		t.slots.clearProposal()
		if p.Action == ActionAddressUpdate || in.Address != nil && (in.Address.Line1 != "" || in.Address.Pincode != "") {
			t.addressFlow(in)
		} else {
			t.dateFlow(in)
		}
	case top == nlu.IntentConfirmYes || in.YesNo == nlu.Yes ||
		(p.Action == ActionRTO && (top == nlu.IntentRefuseDontWant || top == nlu.IntentRefuseNotOrdered)) ||
		(p.Action == ActionPrepaid && top == nlu.IntentSwitchPrepaid):
		t.conv.Clarifications = 0
		t.write(p)
	case top == nlu.IntentConfirmNo || in.YesNo == nlu.No:
		t.conv.Clarifications = 0
		t.slots.clearProposal()
		t.event(store.ActorCustomer, "outcome.rejected_by_customer", map[string]any{"action": p.Action}, "")
		switch p.Action {
		case ActionReattempt:
			t.slots.clearDate()
			t.askDateSlot()
		case ActionAddressUpdate:
			t.slots.clearAddress()
			t.say(reply{id: templates.AskAddress})
			t.collect(nlu.ExpectAddress, DecisionAsk)
		case ActionPrepaid:
			days, cs := dayChips(t.e.rules, t.now, t.lang(), "")
			t.say(reply{id: templates.CashLaterAskSlot, vars: templates.Vars{Options: days}, chips: cs})
			t.collect(nlu.ExpectDateSlot, DecisionAsk)
		default: // a "no" to the return read-back: they want it
			t.askDateSlot()
		}
	case top == nlu.IntentOffTopic:
		t.redirect(in)
	case top == nlu.IntentReschedule || top == nlu.IntentWantIt || top == nlu.IntentCashLater:
		t.slots.clearProposal()
		t.dateFlow(in)
	case top == nlu.IntentUpdateAddress || top == nlu.IntentProvidePincode:
		t.slots.clearProposal()
		t.addressFlow(in)
	default:
		t.clarify(templates.ClarifyYesNo)
	}
}

// correction reports whether the message carries slot values that differ
// from the proposal (the customer is changing it, not confirming it).
func (t *turn) correction(in nlu.Result, p Proposal) bool {
	switch p.Action {
	case ActionReattempt:
		if in.Date != nil {
			if d, ok := t.resolveDate(in.Date); !ok || d.Format("2006-01-02") != p.Date {
				return true
			}
		}
		if in.Slot != nil && *in.Slot != p.Slot {
			return true
		}
	case ActionAddressUpdate:
		if a := in.Address; a != nil {
			if (a.Pincode != "" && a.Pincode != p.Pincode) || (a.Line1 != "" && !strings.EqualFold(a.Line1, p.Line1)) ||
				(a.Landmark != "" && !strings.EqualFold(a.Landmark, p.Landmark)) {
				return true
			}
		}
	default:
		if in.Date != nil && in.Slot != nil {
			return true // a full date+slot while confirming a return/prepaid: they want a delivery slot
		}
	}
	return false
}

// afterResolved handles a message after an outcome landed (or while it is
// pending): one amendment of the same action with re-confirm, a different
// follow-up action normally, otherwise stay quiet.
func (t *turn) afterResolved(in nlu.Result) {
	if t.slots.Proposal != nil && t.conv.Expected == string(nlu.ExpectConfirm) && !t.slots.AwaitingApproval {
		t.onConfirming(in)
		return
	}
	next := intendedAction(in)
	last := t.slots.lastWritten()
	switch {
	case next == "":
		if in.Top() == nlu.IntentOffTopic {
			t.redirect(in)
			return
		}
		t.check("resolved", true, "nothing actionable after resolution: no reply")
		t.trace.Decision = DecisionNone
		return
	case t.conv.State == store.StatePendingTMS:
		t.say(reply{id: templates.PendingTMS})
		t.trace.Decision = DecisionNone
		return
	case last == ActionRTO:
		t.handoff("change_after_rto", templates.HandoffHuman)
		return
	case next == last:
		if t.conv.Amendments >= t.maxAmendments() {
			t.event(store.ActorSystem, "amendment.limit", map[string]any{"action": next, "amendments": t.conv.Amendments}, "")
			t.handoff("amendment_limit", templates.AmendmentLimit)
			return
		}
		t.slots.Amending = true
		t.event(store.ActorCustomer, "amendment.requested", map[string]any{"action": next, "revision": t.conv.Revision + 1}, "")
	}
	t.conv.State = store.StateCollecting
	t.route(in)
}

func (t *turn) maxAmendments() int {
	if t.brand.MaxAmendments > 0 {
		return t.brand.MaxAmendments
	}
	return writeback.DefaultMaxAmendments
}

// intendedAction maps a message to the outcome it asks for ("" = none).
func intendedAction(in nlu.Result) string {
	switch in.Top() {
	case nlu.IntentReschedule, nlu.IntentCashLater, nlu.IntentWantIt, nlu.IntentGhostDispute:
		if in.Date != nil || in.Slot != nil || in.Top() == nlu.IntentWantIt {
			return ActionReattempt
		}
	case nlu.IntentUpdateAddress, nlu.IntentProvidePincode:
		return ActionAddressUpdate
	case nlu.IntentSwitchPrepaid:
		return ActionPrepaid
	case nlu.IntentRefuseDontWant, nlu.IntentRefuseNotOrdered:
		return ActionRTO
	}
	return ""
}

// ---- flows ---------------------------------------------------------------------

func (t *turn) collect(exp nlu.Expected, decision string) {
	t.conv.State = store.StateCollecting
	t.conv.Expected = string(exp)
	if t.trace != nil {
		t.trace.Decision = decision
	}
}

func (t *turn) resolveDate(d *nlu.DateExpr) (time.Time, bool) {
	if d == nil {
		return time.Time{}, false
	}
	v, err := datewin.Resolve(*d, t.now)
	if err != nil {
		return time.Time{}, false
	}
	return v, true
}

func (t *turn) askDateSlot() {
	days, cs := dayChips(t.e.rules, t.now, t.lang(), "")
	t.say(reply{id: templates.AskDateSlot, vars: templates.Vars{Options: days}, chips: cs})
	t.collect(nlu.ExpectDateSlot, DecisionAsk)
}

// dateFlow collects and validates a re-attempt date + slot, then confirms.
// It never shifts a date silently: invalid days come back with options.
func (t *turn) dateFlow(in nlu.Result) {
	if !t.brand.Allows(ActionReattempt) {
		t.handoff("action_not_allowed", templates.HandoffHuman)
		return
	}
	lang := t.lang()
	if in.Date != nil {
		if d, ok := t.resolveDate(in.Date); ok {
			t.slots.Date = d.Format("2006-01-02")
		}
	}
	if in.Slot != nil {
		if *in.Slot == nlu.SlotUnsupported {
			t.check("slot", false, "unsupported time of day")
			var d time.Time
			if t.slots.Date != "" {
				d = Proposal{Date: t.slots.Date}.DateTime()
			}
			t.say(reply{id: templates.SlotUnsupported, vars: templates.Vars{Date: d}, chips: slotChips(lang, datewin.Slots)})
			t.collect(nlu.ExpectDateSlot, DecisionAsk)
			return
		}
		t.slots.Slot = *in.Slot
	}
	if t.slots.Date != "" {
		d := Proposal{Date: t.slots.Date}.DateTime()
		if p := datewin.Validate(d, t.slots.Slot, t.now, t.e.rules); p != nil {
			t.check("date_window", false, fmt.Sprintf("%s %s %s", p.Kind, t.slots.Date, t.slots.Slot))
			t.dateProblem(p)
			return
		}
		t.check("date_window", true, t.slots.Date)
	}
	switch {
	case t.slots.Date != "" && t.slots.Slot != "":
		p := Proposal{Action: ActionReattempt, Date: t.slots.Date, Slot: t.slots.Slot}
		t.propose(p, reply{id: templates.ReattemptConfirm, vars: templates.Vars{Date: p.DateTime(), Slot: p.Slot},
			chips: chips(lang, "yes")})
	case t.slots.Date != "":
		d := Proposal{Date: t.slots.Date}.DateTime()
		t.say(reply{id: templates.AskSlot, vars: templates.Vars{Date: d}, chips: slotChips(lang, t.e.rules.SlotsAvailable(d, t.now))})
		t.collect(nlu.ExpectDateSlot, DecisionAsk)
	case t.slots.Slot != "":
		days, cs := dayChips(t.e.rules, t.now, lang, t.slots.Slot)
		t.say(reply{id: templates.AskDate, vars: templates.Vars{Options: days}, chips: cs})
		t.collect(nlu.ExpectDateSlot, DecisionAsk)
	default:
		t.askDateSlot()
	}
}

func (t *turn) dateProblem(p *datewin.Problem) {
	lang := t.lang()
	opts := optionDays(p.Suggestions)
	cs := dateChips(opts, lang)
	switch p.Kind {
	case datewin.ProblemSunday:
		t.slots.Date = ""
		t.say(reply{id: templates.DateSunday, vars: templates.Vars{Options: opts}, chips: cs})
	case datewin.ProblemSlotPassed:
		slot := t.slots.Slot
		t.slots.clearDate()
		if slot == "" {
			// today is over: the options are other days
			t.say(reply{id: templates.AskDate, vars: templates.Vars{Options: opts}, chips: cs})
		} else {
			t.say(reply{id: templates.SlotPassed, vars: templates.Vars{Slot: slot, Options: opts}, chips: cs})
		}
	default: // before today / beyond the window
		t.slots.Date = ""
		valid := t.e.rules.ValidDays(t.now)
		var maxDay time.Time
		if len(valid) > 0 {
			maxDay = valid[len(valid)-1].Date
		}
		days := optionDays(valid)
		t.say(reply{id: templates.DateOutOfWindow, vars: templates.Vars{MaxDay: maxDay, Options: days}, chips: dateChips(days, lang)})
	}
	t.collect(nlu.ExpectDateSlot, DecisionAsk)
}

// addressFlow collects line1 + pincode (+ optional landmark), validates the
// pincode (format → TMS serviceability → city prefix) and confirms.
func (t *turn) addressFlow(in nlu.Result) {
	if !t.brand.Allows(ActionAddressUpdate) {
		t.handoff("action_not_allowed", templates.HandoffHuman)
		return
	}
	if a := in.Address; a != nil {
		if a.Line1 != "" {
			t.slots.Line1 = a.Line1
			t.slots.Landmark = a.Landmark
		} else if a.Landmark != "" {
			t.slots.Landmark = a.Landmark
		}
		if a.CityMention != "" {
			t.slots.CityMention = a.CityMention
		}
		if a.Pincode != "" {
			if !a.PincodeValidFormat {
				t.check("pincode_format", false, a.Pincode)
				t.slots.Pincode, t.slots.PincodeOK = "", ""
				t.say(reply{id: templates.PincodeInvalidFormat, vars: templates.Vars{Pincode: a.Pincode}, echoes: true})
				exp := nlu.ExpectPincode
				if t.slots.Line1 == "" {
					exp = nlu.ExpectAddress
				}
				t.collect(exp, DecisionAsk)
				return
			}
			t.slots.Pincode = a.Pincode
		}
	}
	// Landmark-only answer to a "landmark needed" NDR: the rest of the
	// address on record stands.
	if t.slots.Line1 == "" && t.slots.Landmark != "" && remarkKind(t.ndr.CourierRemark) == "landmark" {
		t.slots.Line1 = t.ndr.Address.Line1
		if t.slots.Pincode == "" {
			t.slots.Pincode = t.ndr.Address.Pincode
		}
	}
	switch {
	case t.slots.Line1 == "":
		t.say(reply{id: templates.AskAddress})
		t.collect(nlu.ExpectAddress, DecisionAsk)
		return
	case t.slots.Pincode == "":
		t.say(reply{id: templates.AskPincode})
		t.collect(nlu.ExpectPincode, DecisionAsk)
		return
	}
	t.check("pincode_format", true, t.slots.Pincode)
	if t.slots.PincodeOK != t.slots.Pincode {
		ok, done := t.checkPincode(t.slots.Pincode)
		if done {
			return
		}
		if ok {
			t.slots.PincodeOK = t.slots.Pincode
		}
	}
	city := t.ndr.City
	if c, ok := nlu.CityForPincode(t.slots.Pincode); ok {
		if !strings.EqualFold(c, t.ndr.City) {
			t.check("city_prefix", true, fmt.Sprintf("pincode prefix is %s (record: %s): city taken from the pincode and read back", c, t.ndr.City))
		} else {
			t.check("city_prefix", true, c)
		}
		city = c
	} else if t.slots.CityMention != "" {
		city = t.slots.CityMention
	}
	p := Proposal{Action: ActionAddressUpdate, Line1: t.slots.Line1, Landmark: t.slots.Landmark, City: city, Pincode: t.slots.Pincode}
	t.propose(p, reply{id: templates.AddressConfirm, vars: templates.Vars{Line1: p.Line1, Landmark: p.Landmark, City: p.City, Pincode: p.Pincode},
		echoes: true, chips: chips(t.lang(), "yes")})
}

// checkPincode asks the TMS (P0, cached per client). done=true means the
// turn has already replied (invalid / not serviceable). A TMS error skips
// the check: the ledger write will still be validated by the TMS.
func (t *turn) checkPincode(pin string) (ok, done bool) {
	c, err := t.client()
	if err != nil {
		t.check("pincode_tms", false, "skipped: "+err.Error())
		return false, false
	}
	ctx, cancel := context.WithTimeout(t.ctx, t.e.cfg.TurnDeadline/2)
	defer cancel()
	res, err := c.Pincode(ctx, tms.P0, pin)
	t.tmsCall("GET", "/v1/pincodes/"+pin, statusOf(err), 1, "")
	if err != nil {
		t.check("pincode_tms", false, "skipped (TMS error)")
		return false, false
	}
	switch {
	case !res.Valid:
		t.check("pincode_tms", false, "invalid")
		t.slots.Pincode = ""
		t.say(reply{id: templates.PincodeInvalidFormat, vars: templates.Vars{Pincode: pin}, echoes: true})
		t.collect(nlu.ExpectPincode, DecisionAsk)
		return false, true
	case !res.Serviceable:
		t.check("pincode_tms", false, "not serviceable")
		t.slots.Pincode = ""
		t.say(reply{id: templates.PincodeNotServiceable, vars: templates.Vars{Pincode: pin}, echoes: true,
			chips: chips(t.lang(), "return", "human")})
		t.collect(nlu.ExpectAddress, DecisionAsk)
		return false, true
	}
	t.check("pincode_tms", true, "valid, serviceable")
	return true, false
}

func (t *turn) proposePrepaid() {
	if !t.brand.Allows(ActionPrepaid) {
		t.handoff("action_not_allowed", templates.HandoffHuman)
		return
	}
	t.propose(Proposal{Action: ActionPrepaid}, reply{id: templates.PrepaidConfirm, chips: chips(t.lang(), "yes", "cash")})
}

func (t *turn) proposeRTO(in nlu.Result) {
	if lim := t.brand.EscalateIfCODAbove; lim != nil && t.ndr.CODAmount > int64(*lim) {
		t.conv.SetFlag(store.FlagHighValue)
		t.check("high_value", false, fmt.Sprintf("COD %d above brand limit %d: refusal goes to a human", t.ndr.CODAmount, *lim))
		t.handoff("high_value_refusal", templates.HandoffHuman)
		return
	}
	if !t.brand.Allows(ActionRTO) {
		t.handoff("action_not_allowed", templates.HandoffHuman)
		return
	}
	p := Proposal{Action: ActionRTO, Reason: playbookFor(t.conv.ReasonCode).RTOReason(in)}
	t.propose(p, reply{id: templates.RTOConfirm, chips: chips(t.lang(), "yes", "deliver")})
}

// propose stores a proposal with its confirm hash and reads it back.
func (t *turn) propose(p Proposal, r reply) {
	t.conv.Clarifications = 0
	t.slots.Proposal = &p
	t.slots.ConfirmHash = writeback.ConfirmHash(p.Payload())
	t.conv.State = store.StateConfirming
	t.conv.Expected = string(nlu.ExpectConfirm)
	if t.trace != nil {
		t.trace.Decision = DecisionConfirm
	}
	t.setOutcome(outcomeOf(p, OutcomeProposed))
	t.event(store.ActorAgent, "outcome.proposed", maskedProposal(p), "")
	t.say(r)
}

func maskedProposal(p Proposal) map[string]any {
	m := map[string]any{"action": p.Action}
	switch p.Action {
	case ActionReattempt:
		m["date"], m["slot"] = p.Date, p.Slot
	case ActionAddressUpdate:
		m["city"], m["pincode"], m["has_landmark"] = p.City, p.Pincode, p.Landmark != ""
	case ActionRTO:
		m["reason"] = p.Reason
	}
	return m
}

// refusePromise: never a discount or refund; offer re-delivery or return.
// A demand that also asks for a return goes straight to the return read-back.
func (t *turn) refusePromise(in nlu.Result, alsoReturn bool) {
	lang := t.lang()
	t.check("promise", false, "discount/refund demand refused (NO_PROMISE_OFFER)")
	if alsoReturn {
		t.say(reply{id: templates.NoPromiseOffer})
		t.proposeRTO(in)
		if t.trace != nil && t.trace.Decision == DecisionConfirm {
			t.trace.Decision = DecisionRefusePromise
		}
		return
	}
	t.slots.clearProposal()
	t.say(reply{id: templates.NoPromiseOffer, chips: chips(lang, "deliver", "return")})
	t.collect(nlu.ExpectWantOrReturn, DecisionRefusePromise)
}

func (t *turn) closeAbuse() {
	t.slots.clearProposal()
	t.conv.SetFlag(store.FlagAbuse)
	t.say(reply{id: templates.CloseAbuse, final: true})
	t.conv.State = store.StateClosedAbuse
	t.conv.Expected = string(nlu.ExpectNone)
	t.conv.ClosedReason = "abuse"
	t.trace.Decision = DecisionClose
	t.event(store.ActorSystem, "closed", map[string]any{"reason": "abuse"}, "")
}

// handoff asks a human to step in; the agent stays owner until a takeover.
func (t *turn) handoff(reason string, id templates.ID) {
	t.conv.SetFlag(store.FlagNeedsHuman)
	t.conv.State = store.StateHuman
	t.conv.Expected = string(nlu.ExpectNone)
	t.cancelTimers()
	t.say(reply{id: id})
	if t.trace != nil {
		t.trace.Decision = DecisionHandoff
	}
	t.event(store.ActorSystem, "handoff.ops", map[string]any{"reason": reason}, "")
}

func (t *turn) clarify(id templates.ID) {
	t.conv.Clarifications++
	if t.conv.Clarifications >= maxClarifications {
		t.handoff("low_confidence", templates.HandoffHuman)
		return
	}
	t.say(reply{id: id})
	if id != templates.ClarifyYesNo {
		t.sayPending()
	}
	if t.conv.State == store.StateOpened || t.conv.State == store.StateReminded {
		t.conv.State = store.StateCollecting
	}
	t.trace.Decision = DecisionAsk
}

// redirect steers an off-topic message back to the open question.
func (t *turn) redirect(in nlu.Result) {
	t.slots.OffTopicStreak++
	if t.slots.OffTopicStreak >= maxOffTopic {
		t.handoff("off_topic_x3", templates.HandoffHuman)
		return
	}
	if txt := t.llmRedirect(in); txt != "" {
		t.say(reply{id: templates.Redirect, free: txt})
	} else {
		t.say(reply{id: templates.Redirect})
	}
	t.sayPending()
	if t.conv.State == store.StateOpened || t.conv.State == store.StateReminded {
		t.conv.State = store.StateCollecting
	}
	t.trace.Decision = DecisionRedirect
}

// pendingReply re-renders the question the conversation is waiting on.
func (t *turn) pendingReply() (reply, bool) {
	lang := t.lang()
	if p := t.slots.Proposal; p != nil && t.conv.Expected == string(nlu.ExpectConfirm) {
		switch p.Action {
		case ActionReattempt:
			return reply{id: templates.ReattemptConfirm, vars: templates.Vars{Date: p.DateTime(), Slot: p.Slot}, chips: chips(lang, "yes")}, true
		case ActionAddressUpdate:
			return reply{id: templates.AddressConfirm, vars: templates.Vars{Line1: p.Line1, Landmark: p.Landmark, City: p.City, Pincode: p.Pincode},
				echoes: true, chips: chips(lang, "yes")}, true
		case ActionPrepaid:
			return reply{id: templates.PrepaidConfirm, chips: chips(lang, "yes", "cash")}, true
		case ActionRTO:
			return reply{id: templates.RTOConfirm, chips: chips(lang, "yes", "deliver")}, true
		}
	}
	switch nlu.Expected(t.conv.Expected) {
	case nlu.ExpectDateSlot:
		days, cs := dayChips(t.e.rules, t.now, lang, "")
		return reply{id: templates.AskDateSlot, vars: templates.Vars{Options: days}, chips: cs}, true
	case nlu.ExpectAddress:
		return reply{id: templates.AskAddress}, true
	case nlu.ExpectPincode:
		return reply{id: templates.AskPincode}, true
	case nlu.ExpectLandmark:
		return reply{id: templates.AskLandmark}, true
	case nlu.ExpectWantOrReturn:
		return reply{id: templates.WantOrReturn, chips: chips(lang, "deliver", "return")}, true
	case nlu.ExpectPaymentChoice:
		return reply{id: templates.PrepaidOffer, chips: chips(lang, "online", "cash")}, true
	}
	return reply{}, false
}

func (t *turn) sayPending() {
	if r, ok := t.pendingReply(); ok {
		t.say(r)
	}
}

func (t *turn) setOutcome(o Outcome) {
	t.conv.Outcome = mustJSON(o)
}
