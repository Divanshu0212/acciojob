package engine

import (
	"context"
	"fmt"
	"strings"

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
	promise := top == nlu.IntentDiscountDemand || in.Flags.DiscountDemand || in.Flags.PromptInjection
	switch {
	case promise && !refuse && t.validRequest(in) != "":
		// "tomorrow evening, and give me 20% off" / an injected instruction
		// next to a real request: refuse the promise and carry on with the
		// request in the same reply (the extracted slots are never dropped).
		t.noPromiseThen(in)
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
		// delivery request. A full date+slot continues straight on, and so
		// does "nobody came, send it tomorrow": tomorrow is always a request
		// (the parser drops "kal" from a past-tense clause), so only the slot
		// is missing.
		if in.Date != nil && (in.Slot != nil || in.Date.Offset != nil && *in.Date.Offset == 1) {
			t.dateFlow(in)
			return
		}
		days, cs := dayChips(t.e.rules, t.now, t.lang(), "")
		t.say(reply{id: templates.GhostAck, vars: templates.Vars{Options: days}, chips: cs})
		t.collect(nlu.ExpectDateSlot, DecisionAsk)
	case top == nlu.IntentCashLater && !hasDate:
		if t.prepaid() || t.dateOrSlotKnown() {
			// already on online payment (no "keep cash ready"), or the day or
			// slot was given before: ask only for what is missing
			t.resumeDelivery()
			return
		}
		days, cs := dayChips(t.e.rules, t.now, t.lang(), "")
		t.say(reply{id: templates.CashLaterAskSlot, vars: templates.Vars{Options: days}, chips: cs})
		t.collect(nlu.ExpectDateSlot, DecisionAsk)
	case top == nlu.IntentReschedule || top == nlu.IntentCashLater || top == nlu.IntentWantIt:
		t.dateFlow(in)
	case top == nlu.IntentConfirmYes && exp == nlu.ExpectWantOrReturn:
		// WANT_OR_RETURN asks "Would you still like it, or should we
		// return it?" (NO_PROMISE_OFFER: "another delivery ... or return")
		// in every language: the first option is delivery, so a plain yes
		// ("yes", "ji bilkul", "ஆமாங்க") is "deliver". A yes that also says
		// no ("haan... nahi") is asked again. A day/slot retained from an
		// earlier turn goes straight to the confirm-back.
		if in.YesNo != nlu.Yes {
			t.check("want_or_return", false, "yes and no in one answer: asking again")
			t.askWantOrReturn(in)
			return
		}
		t.check("want_or_return", true, "plain yes to deliver-or-return: deliver")
		t.dateFlow(in)
	case top == nlu.IntentConfirmYes && exp == nlu.ExpectPaymentChoice:
		t.proposePrepaid()
	case top == nlu.IntentConfirmNo && exp == nlu.ExpectLandmark:
		// ASK_LANDMARK: "if not, just reply NO and we'll go ahead"
		t.check("landmark", true, "no landmark to give: going on without one")
		t.slots.AddressAsked = true
		t.dateFlow(nlu.Result{})
	case top == nlu.IntentConfirmYes && exp == nlu.ExpectAddress && t.slots.AddressAsked && t.dateOrSlotKnown():
		// "it is correct", after the address was asked for next to a day
		t.dateFlow(nlu.Result{})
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
	refuse := in.Has(nlu.IntentRefuseNotOrdered) || in.Has(nlu.IntentRefuseDontWant)
	switch {
	case (top == nlu.IntentDiscountDemand || in.Flags.DiscountDemand || in.Flags.PromptInjection) && !refuse &&
		t.validRequest(in) != "" && (t.correction(in, p) || in.Has(nlu.IntentSwitchPrepaid) && p.Action != ActionPrepaid):
		// a new day/slot, address or online payment next to a discount
		// demand while confirming: refuse the promise, read back the change
		t.slots.clearProposal()
		t.noPromiseThen(in)
	case top == nlu.IntentDiscountDemand || in.Flags.DiscountDemand:
		t.refusePromise(in, refuse)
	case (top == nlu.IntentRefuseNotOrdered || top == nlu.IntentRefuseDontWant) && p.Action != ActionRTO:
		t.slots.clearProposal()
		t.proposeRTO(in)
	case p.Action == ActionRTO && (top == nlu.IntentWantIt || in.Has(nlu.IntentWantIt)):
		// "DELIVER" after the return read-back: back to the date/slot flow.
		// Any un-negated "I want it" in the same message ("no no, don't
		// return it, I want it") blocks the RTO write.
		t.slots.clearProposal()
		t.event(store.ActorCustomer, "outcome.withdrawn", map[string]any{"action": ActionRTO, "reason": "customer wants delivery"}, "")
		t.dateFlow(in)
	case top == nlu.IntentSwitchPrepaid && p.Action != ActionPrepaid:
		t.slots.clearProposal()
		t.proposePrepaid()
	case p.Action == ActionAddressUpdate && t.addressCorrection(in, p):
		// handled: substituted and read back, or asked for the address again
	case p.Action == ActionReattempt && t.slotChangeOfMind(&in, p):
		t.slots.clearProposal()
		t.dateFlow(in)
	case t.correction(in, p):
		t.slots.clearProposal()
		if in.YesNo != nlu.Yes {
			t.declined = p.Shift
		}
		if p.Action == ActionAddressUpdate || in.Address != nil && (in.Address.Line1 != "" || in.Address.Pincode != "") {
			t.addressFlow(in)
		} else {
			t.dateFlow(in)
		}
	case top == nlu.IntentConfirmYes || in.YesNo == nlu.Yes ||
		(p.Action == ActionRTO && (top == nlu.IntentRefuseDontWant || top == nlu.IntentRefuseNotOrdered)) ||
		(p.Action == ActionPrepaid && top == nlu.IntentSwitchPrepaid):
		t.conv.Clarifications = 0
		if p.Action == ActionReattempt && t.askAddressFirst(p) {
			return
		}
		t.write(p)
	case top == nlu.IntentConfirmNo || in.YesNo == nlu.No:
		t.conv.Clarifications = 0
		t.slots.clearProposal()
		t.event(store.ActorCustomer, "outcome.rejected_by_customer", map[string]any{"action": p.Action}, "")
		switch p.Action {
		case ActionReattempt:
			if p.AddressFirst {
				t.noToAddressFirst()
				return
			}
			resolved := t.conv.State == store.StateResolved
			t.slots.clearDate()
			t.askDateSlot()
			if resolved { // a no to the day offered after the address was saved: that stays done
				t.conv.State = store.StateResolved
			}
		case ActionAddressUpdate:
			t.slots.clearAddress()
			t.say(reply{id: templates.AskAddress})
			t.collect(nlu.ExpectAddress, DecisionAsk)
		case ActionPrepaid:
			if t.dateOrSlotKnown() {
				t.resumeDelivery()
				return
			}
			days, cs := dayChips(t.e.rules, t.now, t.lang(), "")
			t.say(reply{id: templates.CashLaterAskSlot, vars: templates.Vars{Options: days}, chips: cs})
			t.collect(nlu.ExpectDateSlot, DecisionAsk)
		default: // a "no" to the return read-back: they want it
			t.resumeDelivery()
		}
	case top == nlu.IntentOffTopic:
		t.redirect(in)
	case top == nlu.IntentReschedule || top == nlu.IntentWantIt || top == nlu.IntentCashLater:
		t.slots.clearProposal()
		t.dateFlow(in)
	case top == nlu.IntentUpdateAddress || top == nlu.IntentProvidePincode:
		t.slots.clearProposal()
		t.addressFlow(in)
	case p.AddressFirst: // more than a yes or a no was asked: ask it again
		t.clarify(templates.ClarifyGeneric)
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
			if (a.Pincode != "" && a.Pincode != p.Pincode) ||
				(a.Line1 != "" && nlu.PlausibleLine1(a.Line1) && !strings.EqualFold(a.Line1, p.Line1)) ||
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
	next := intendedAction(in)
	answers := in.YesNo != nlu.NoAnswer || in.Date != nil || in.Slot != nil || next != ""
	if t.slots.Proposal != nil && t.conv.Expected == string(nlu.ExpectConfirm) && !t.slots.AwaitingApproval && answers {
		t.onConfirming(in) // the kept day offered next to the saved address (offerKeptDay)
		return
	}
	last := t.slots.lastWritten()
	switch {
	case next == "":
		if in.Top() == nlu.IntentOffTopic {
			t.redirect(in)
			return
		}
		if in.YesNo == nlu.Yes && t.conv.Expected == string(nlu.ExpectDateSlot) && t.dayKept() {
			// "yes" to our own "what time on Thursday?" (offerKeptDay)
			t.say(t.missingDateSlot())
			t.trace.Decision = DecisionAsk
			return
		}
		if t.inbound != nil && nlu.CallsItWrong(t.inbound.Text) {
			t.bookingCalledWrong(last)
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
	t.slots.Shift = nil // what is written is settled; the change starts afresh
	t.conv.State = store.StateCollecting
	t.route(in)
}

// bookingCalledWrong: "wrong day" after the booking, without saying what is
// right. Silence would leave them with a delivery they do not want: ask for
// the day or the address again (their one amendment, read back like any
// other), and give anything else to a person.
func (t *turn) bookingCalledWrong(last string) {
	t.check("booking_wrong", false, "the customer calls the booking wrong and does not say what is right: asking")
	switch {
	case t.conv.State == store.StatePendingTMS:
		t.say(reply{id: templates.PendingTMS})
		t.trace.Decision = DecisionNone
	case last != ActionReattempt && last != ActionAddressUpdate:
		t.handoff("booking_wrong", templates.HandoffHuman)
	case t.conv.Amendments >= t.maxAmendments():
		t.event(store.ActorSystem, "amendment.limit", map[string]any{"action": last, "amendments": t.conv.Amendments}, "")
		t.handoff("amendment_limit", templates.AmendmentLimit)
	default:
		t.slots.Amending, t.slots.Shift = true, nil
		t.event(store.ActorCustomer, "amendment.requested", map[string]any{"action": last, "revision": t.conv.Revision + 1}, "")
		if last == ActionAddressUpdate {
			t.slots.clearAddress()
			t.say(reply{id: templates.AskAddress})
			t.collect(nlu.ExpectAddress, DecisionAsk)
			return
		}
		t.slots.clearDate()
		t.askDateSlot()
	}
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

// addressFlow collects line1 + pincode (+ optional landmark), validates the
// pincode (format → TMS serviceability → city prefix) and confirms.
func (t *turn) addressFlow(in nlu.Result) {
	if !t.brand.Allows(ActionAddressUpdate) {
		t.handoff("action_not_allowed", templates.HandoffHuman)
		return
	}
	if a := in.Address; a != nil {
		lineTaken := false
		if a.Line1 != "" {
			switch {
			case !nlu.PlausibleLine1(a.Line1):
				// "flat is 9D not 9C", "ha correct h": never an address line
				t.check("line1_plausible", false, "message text is not an address line: ignored")
			case nlu.Expected(t.conv.Expected) == nlu.ExpectPincode && t.slots.Line1 != "":
				// only the pincode was asked for (after an invalid one): the
				// address already collected stands
				t.check("slot_merge", true, "pincode re-asked: collected line1/landmark kept")
			default:
				t.slots.Line1 = a.Line1
				lineTaken = true
			}
		}
		switch {
		case a.Landmark != "":
			t.slots.Landmark = a.Landmark
		case lineTaken && a.Pincode != "":
			t.slots.Landmark = "" // a complete new address without a landmark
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
	// Defensive: never read back (or write) a line1 that is not an address.
	if t.slots.Line1 != "" && t.slots.Line1 != t.ndr.Address.Line1 && !nlu.PlausibleLine1(t.slots.Line1) {
		t.check("line1_plausible", false, "collected line1 is not an address: asking again")
		t.slots.Line1 = ""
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
	switch {
	case in.Has(nlu.IntentWantIt):
		// "refused by mistake, I want it" / "no deliver": never read back a
		// return while the same message also says the customer wants it.
		t.check("rto_guard", false, "refusal and want-it in one message: asking deliver-or-return")
		t.askWantOrReturn(in)
		return
	case in.Date != nil && in.Slot != nil && *in.Slot != nlu.SlotUnsupported:
		// a refusal word next to a delivery day and slot ("no need to sign,
		// come tomorrow evening"): the message is not a clean return request
		t.check("rto_guard", false, "refusal next to a delivery day and slot: asking deliver-or-return")
		t.askWantOrReturn(in)
		return
	}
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

// askWantOrReturn asks "would you still like it, or should we return it?"
// (a clarification: the second one in a row hands off). A day, slot or
// address the message named is kept for the answer: "yes" / "deliver" then
// goes straight to the confirm-back.
func (t *turn) askWantOrReturn(in nlu.Result) {
	t.retain(in)
	t.slots.clearProposal()
	t.conv.Clarifications++
	if t.conv.Clarifications >= maxClarifications {
		t.handoff("low_confidence", templates.HandoffHuman)
		return
	}
	t.say(reply{id: templates.WantOrReturn, chips: chips(t.lang(), "deliver", "return")})
	t.collect(nlu.ExpectWantOrReturn, DecisionAsk)
}

// addressCorrection handles a correction of a read-back address that is
// not a whole new address: "No, flat is 9D not 9C", "गली 2 नहीं, गली 3 है",
// "41 இல்ல, 47". The edit is applied as a substitution on the pending
// line1 / landmark / pincode and read back again; a correction-shaped
// message that cannot be applied, or a non-address line1, asks for the
// full address again. It returns false when the message is something else
// (a yes, a complete new address, another intent).
func (t *turn) addressCorrection(in nlu.Result, p Proposal) bool {
	if in.YesNo == nlu.Yes && in.Top() == nlu.IntentConfirmYes {
		return false
	}
	c, applied, shaped := nlu.ApplyCorrection(in.Text, []string{p.Line1, p.Landmark, p.Pincode})
	if applied {
		t.event(store.ActorCustomer, "address.corrected", map[string]any{"field": []string{"line1", "landmark", "pincode"}[c.Field]}, "")
		t.check("address_correction", true, "substitution applied to the pending "+[]string{"line1", "landmark", "pincode"}[c.Field])
		t.slots.clearProposal()
		t.slots.Line1, t.slots.Landmark, t.slots.Pincode = p.Line1, p.Landmark, p.Pincode
		switch c.Field {
		case 0:
			t.slots.Line1 = c.Updated
		case 1:
			t.slots.Landmark = c.Updated
		case 2:
			t.slots.Pincode, t.slots.PincodeOK = "", ""
			pin := strings.Join(strings.Fields(c.Updated), "")
			if !nlu.ValidFormat(pin) {
				t.check("pincode_format", false, pin)
				t.say(reply{id: templates.PincodeInvalidFormat, vars: templates.Vars{Pincode: pin}, echoes: true})
				t.collect(nlu.ExpectPincode, DecisionAsk)
				return true
			}
			t.slots.Pincode = pin
		}
		t.addressFlow(nlu.Result{})
		return true
	}
	a := in.Address
	newFull := a != nil && a.Line1 != "" && a.Pincode != "" && nlu.PlausibleLine1(a.Line1)
	if shaped && !newFull {
		t.check("address_correction", false, "correction could not be matched to the pending address: asking for the full address")
		t.reaskAddress()
		return true
	}
	if a != nil && a.Line1 != "" && in.YesNo != nlu.Yes && !strings.EqualFold(a.Line1, p.Line1) && !nlu.PlausibleLine1(a.Line1) {
		t.check("line1_plausible", false, "correction text is not an address: asking for the full address")
		t.reaskAddress()
		return true
	}
	return false
}

// reaskAddress drops the pending address read-back and asks for the whole
// address again (never confirms a guess).
func (t *turn) reaskAddress() {
	t.slots.clearProposal()
	t.slots.clearAddress()
	t.say(reply{id: templates.AskAddress})
	t.collect(nlu.ExpectAddress, DecisionAsk)
}

// slotChangeOfMind reads "No, make it evening, I have a meeting in the
// morning" against a pending re-attempt: the message names the proposed
// slot and exactly one other, and does not say yes, so the other one is the
// change. The date stays as proposed unless the message names one.
func (t *turn) slotChangeOfMind(in *nlu.Result, p Proposal) bool {
	if len(in.SlotMentions) < 2 || in.YesNo == nlu.Yes {
		return false
	}
	var others []string
	hasCurrent := false
	for _, s := range in.SlotMentions {
		if s == p.Slot {
			hasCurrent = true
		} else {
			others = append(others, s)
		}
	}
	if !hasCurrent || len(others) != 1 {
		return false
	}
	s := others[0]
	in.Slot = &s
	t.check("change_of_mind", true, fmt.Sprintf("slots %v named against proposed %s: %s", in.SlotMentions, p.Slot, s))
	return true
}

// propose stores a proposal with its confirm hash and reads it back.
func (t *turn) propose(p Proposal, r reply) {
	t.conv.State = store.StateConfirming
	if t.trace != nil {
		t.trace.Decision = DecisionConfirm
	}
	t.setOutcome(outcomeOf(p, OutcomeProposed))
	t.readBack(p, r)
}

// readBack asks for the customer's yes to p.
func (t *turn) readBack(p Proposal, r reply) {
	t.conv.Clarifications = 0
	t.slots.Proposal = &p
	t.slots.ConfirmHash = writeback.ConfirmHash(p.Payload())
	t.conv.Expected = string(nlu.ExpectConfirm)
	t.event(store.ActorAgent, "outcome.proposed", maskedProposal(p), "")
	t.say(r)
}

func maskedProposal(p Proposal) map[string]any {
	m := map[string]any{"action": p.Action}
	switch p.Action {
	case ActionReattempt:
		m["date"], m["slot"] = p.Date, p.Slot
		if s := p.Shift; s != nil { // what the customer asked for first
			m["requested_date"], m["requested_slot"], m["shift_reason"] = s.RequestedDate, s.RequestedSlot, s.Reason
		}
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
	t.retain(in)
	t.slots.clearProposal()
	t.say(reply{id: templates.NoPromiseOffer, chips: chips(lang, "deliver", "return")})
	t.collect(nlu.ExpectWantOrReturn, DecisionRefusePromise)
}

// validRequest names the transactional request a message makes besides a
// discount demand or an injected instruction: "prepaid", "address",
// "date" (a day or slot), or "".
func (t *turn) validRequest(in nlu.Result) string {
	switch {
	case in.Has(nlu.IntentSwitchPrepaid):
		return "prepaid"
	case (in.Has(nlu.IntentUpdateAddress) || in.Has(nlu.IntentProvidePincode)) && in.Address != nil &&
		(in.Address.Pincode != "" || in.Address.Line1 != "" && nlu.PlausibleLine1(in.Address.Line1)):
		return "address"
	case in.Has(nlu.IntentReschedule) && (in.Date != nil || in.Slot != nil):
		return "date"
	}
	return ""
}

// noPromiseThen sends the no-promise line (NO_PROMISE_OFFER, allow-listed
// by the promise guard) and continues the request in the same reply: the
// confirm-back of the online payment, the address, or the day/slot (or the
// question for whatever is still missing).
func (t *turn) noPromiseThen(in nlu.Result) {
	t.check("promise", false, "discount/refund demand or injected instruction refused; the request in the same message continues")
	t.say(reply{id: templates.NoPromiseOffer})
	switch t.validRequest(in) {
	case "prepaid":
		t.proposePrepaid()
	case "address":
		t.addressFlow(in)
	default:
		t.dateFlow(in)
	}
}

// retain keeps the day/slot and address parts a message named while the
// agent asks a clarifying question, so the answer to it ("yes", "deliver")
// needs no repeat. Nothing is proposed or written from them without a
// confirm-back.
func (t *turn) retain(in nlu.Result) {
	t.takeDate(in) // an unbookable day too: dateFlow then proposes the alternative
	if in.Slot != nil && *in.Slot != nlu.SlotUnsupported {
		t.takeSlot(*in.Slot)
	}
	if a := in.Address; a != nil {
		if a.Line1 != "" && nlu.PlausibleLine1(a.Line1) {
			t.slots.Line1 = a.Line1
			if a.Landmark != "" {
				t.slots.Landmark = a.Landmark
			}
		}
		if a.Pincode != "" && a.PincodeValidFormat {
			t.slots.Pincode = a.Pincode
		}
	}
	if t.slots.Date != "" || t.slots.Slot != "" {
		t.check("slots_retained", true, fmt.Sprintf("kept for the answer: date=%s slot=%s", t.slots.Date, t.slots.Slot))
	}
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

// personComing answers a customer who writes something unclear or off topic
// after we promised a person and before anyone took over: the promise is
// repeated. Asking them to say it again would take it back.
func (t *turn) personComing() bool {
	if t.conv.State != store.StateHuman {
		return false
	}
	t.say(reply{id: templates.HandedToOps})
	t.trace.Decision = DecisionHandoff
	return true
}

func (t *turn) clarify(id templates.ID) {
	if t.personComing() {
		return
	}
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
	if t.personComing() {
		return
	}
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
			if p.AddressFirst {
				return t.addressFirstQuestion(*p), true
			}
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
		return t.missingDateSlot(), true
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
