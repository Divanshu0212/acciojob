package engine

import (
	"github.com/Divanshu0212/acciojob/internal/agent/datewin"
	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
	"github.com/Divanshu0212/acciojob/internal/agent/templates"
)

// The address before the day.
//
// When the courier could not find the address and the customer answers only
// with a day ("tomorrow after 6"), booking that day sends the courier back to
// the address they could not find. So the day is read back together with the
// question for the address, once per conversation:
//
//   - an address or landmark goes through the address read-back, and the day
//     that was given is offered again when the address is saved;
//   - YES says the address on the order is complete and books the day;
//   - anything else about the day (another slot, the same day again) goes on
//     without a second question.

// addressOpen is what a delivery still lacks: the address or landmark the
// opener asked for and nobody has given (ExpectNone when nothing is open).
func (t *turn) addressOpen() nlu.Expected {
	if t.slots.AddressAsked || !t.brand.Allows(ActionAddressUpdate) ||
		contains(t.slots.Written, ActionAddressUpdate) || contains(t.slots.Written, ActionReattempt) {
		return nlu.ExpectNone
	}
	switch exp := playbookFor(t.conv.ReasonCode).Expected(t.ndr); exp {
	case nlu.ExpectAddress, nlu.ExpectLandmark:
		return exp
	}
	return nlu.ExpectNone
}

// askAddressFirst asks for the open address before p is booked. It returns
// false when there is nothing to ask and p can go on.
func (t *turn) askAddressFirst(p Proposal) bool {
	if t.addressOpen() == nlu.ExpectNone {
		return false
	}
	t.slots.AddressAsked = true
	if t.slots.Line1 != "" && t.slots.Pincode != "" {
		// They sent the address and answered its read-back with a day.
		t.check("address_first", false, "the address they sent still needs a yes: read back again, the day is kept")
		t.slots.clearProposal()
		t.addressFlow(nlu.Result{})
		return true
	}
	t.check("address_first", false, "a day without the address the courier could not find: asking for it once")
	p.AddressFirst = true
	t.propose(p, t.addressFirstQuestion(p))
	return true
}

// addressFirstQuestion reads the day of p back and asks for the address, or
// only for a landmark when that is all the courier needs.
func (t *turn) addressFirstQuestion(p Proposal) reply {
	id := templates.AddressBeforeDelivery
	if t.landmarkOnly() {
		id = templates.LandmarkBeforeDelivery
	}
	return reply{id: id, vars: templates.Vars{Date: p.DateTime(), Slot: p.Slot}, chips: chips(t.lang(), "yes")}
}

func (t *turn) landmarkOnly() bool {
	return playbookFor(t.conv.ReasonCode).Expected(t.ndr) == nlu.ExpectLandmark
}

// addressFirstPending: the question of addressFirstQuestion is unanswered.
func (t *turn) addressFirstPending() bool {
	return t.slots.Proposal != nil && t.slots.Proposal.AddressFirst
}

// landmarkAsked: the pending question is the one for a landmark next to a day.
func (t *turn) landmarkAsked() bool { return t.addressFirstPending() && t.landmarkOnly() }

// noToAddressFirst: "no" means there is no landmark (go on with the day), or
// that the address on the order is not complete (ask for the whole address).
func (t *turn) noToAddressFirst() {
	if t.landmarkOnly() {
		t.dateFlow(nlu.Result{})
		return
	}
	t.say(reply{id: templates.AskAddress})
	t.collect(nlu.ExpectAddress, DecisionAsk)
}

// dayKept: the customer named a day or a time of day that can still be booked
// after another topic.
func (t *turn) dayKept() bool { return t.brand.Allows(ActionReattempt) && t.dateOrSlotKnown() }

// offerKeptDay follows a saved address with the day the customer had named
// before it. The address stays the written outcome, and the day is booked
// only on another yes: nothing is written that was not read back.
func (t *turn) offerKeptDay() {
	if !t.dayKept() {
		return
	}
	p := Proposal{Action: ActionReattempt, Date: t.slots.Date, Slot: t.slots.Slot}
	if day := p.DateTime(); p.Slot == "" || day.IsZero() || datewin.Validate(day, p.Slot, t.now, t.e.rules) != nil {
		t.say(t.missingDateSlot())
		return
	}
	t.readBack(p, reply{id: templates.ReattemptConfirm, vars: templates.Vars{Date: p.DateTime(), Slot: p.Slot}, chips: chips(t.lang(), "yes")})
}
