package engine

import (
	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
	"github.com/Divanshu0212/acciojob/internal/agent/templates"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

// Playbook is the reason-specific part of a conversation (§6): what the
// opener says and asks, and the machine code an RTO carries. Everything
// after the opener is driven by the customer's intent and the shared flows
// (date/slot, address, prepaid, return), so the engine never switches on
// reason codes.
type Playbook interface {
	Reason() string
	// Expected is what the opener asks for.
	Expected(ndr store.NDREvent) nlu.Expected
	// Opener renders the first message(s).
	Opener(t *turn) []reply
	// RTOReason is the machine reason sent with a return (no customer text).
	RTOReason(in nlu.Result) string
}

var playbooks = map[string]Playbook{
	tms.ReasonCustomerNotReachable:    rescheduleBook{reason: tms.ReasonCustomerNotReachable, opener: templates.OpenerNotReachable},
	tms.ReasonFutureDeliveryRequested: rescheduleBook{reason: tms.ReasonFutureDeliveryRequested, opener: templates.OpenerFutureDelivery},
	tms.ReasonAddressIssue:            addressBook{},
	tms.ReasonCODNotReady:             codBook{},
	tms.ReasonCustomerRefused:         refusedBook{},
}

// playbookFor returns the playbook for a reason; unknown reasons get the
// reschedule playbook (the safest generic ask).
func playbookFor(reason string) Playbook {
	if p, ok := playbooks[reason]; ok {
		return p
	}
	return rescheduleBook{reason: reason, opener: templates.OpenerNotReachable}
}

func rtoReason(in nlu.Result, fallback string) string {
	if in.Has(nlu.IntentRefuseNotOrdered) {
		return "NOT_ORDERED"
	}
	if in.Has(nlu.IntentRefuseDontWant) {
		return "CUSTOMER_DECLINED"
	}
	return fallback
}

// withHint appends the native-script LANG_HINT when the record has no
// preferred language (§5.4).
func withHint(t *turn, r reply) reply {
	if t.conv.PreferredLanguage == "" && t.lang() == "en" {
		r.appendHint = langHintFor(t.ndr.Address.Pincode)
	}
	return r
}

// ---- CUSTOMER_NOT_REACHABLE / FUTURE_DELIVERY_REQUESTED -------------------------

type rescheduleBook struct {
	reason string
	opener templates.ID
}

func (b rescheduleBook) Reason() string                       { return b.reason }
func (b rescheduleBook) Expected(store.NDREvent) nlu.Expected { return nlu.ExpectDateSlot }
func (b rescheduleBook) RTOReason(in nlu.Result) string       { return rtoReason(in, "CUSTOMER_DECLINED") }
func (b rescheduleBook) Opener(t *turn) []reply {
	days, cs := dayChips(t.e.rules, t.now, t.lang(), "")
	cs = append(cs, slotChips(t.lang(), t.e.rules.SlotsAvailable(t.today().AddDate(0, 0, 1), t.now))...)
	return []reply{withHint(t, reply{id: b.opener, vars: templates.Vars{Options: days}, chips: cs})}
}

// ---- ADDRESS_ISSUE ------------------------------------------------------------

type addressBook struct{}

func (addressBook) Reason() string                 { return tms.ReasonAddressIssue }
func (addressBook) RTOReason(in nlu.Result) string { return rtoReason(in, "CUSTOMER_DECLINED") }
func (addressBook) Expected(n store.NDREvent) nlu.Expected {
	if remarkKind(n.CourierRemark) == "landmark" {
		return nlu.ExpectLandmark
	}
	return nlu.ExpectAddress
}
func (addressBook) Opener(t *turn) []reply {
	id := templates.OpenerAddressGeneric
	switch remarkKind(t.ndr.CourierRemark) {
	case "pincode":
		id = templates.OpenerAddressPincode
	case "house":
		id = templates.OpenerAddressHouse
	case "landmark":
		id = templates.OpenerAddressLandmark
	}
	return []reply{withHint(t, reply{id: id})}
}

// ---- COD_NOT_READY --------------------------------------------------------------

type codBook struct{}

func (codBook) Reason() string                       { return tms.ReasonCODNotReady }
func (codBook) Expected(store.NDREvent) nlu.Expected { return nlu.ExpectPaymentChoice }
func (codBook) RTOReason(in nlu.Result) string       { return rtoReason(in, "CUSTOMER_DECLINED") }
func (codBook) Opener(t *turn) []reply {
	return []reply{withHint(t, reply{id: templates.OpenerCODNotReady, chips: chips(t.lang(), "online", "cash")})}
}

// ---- CUSTOMER_REFUSED -----------------------------------------------------------

type refusedBook struct{}

func (refusedBook) Reason() string                       { return tms.ReasonCustomerRefused }
func (refusedBook) Expected(store.NDREvent) nlu.Expected { return nlu.ExpectWantOrReturn }
func (refusedBook) RTOReason(in nlu.Result) string       { return rtoReason(in, "CUSTOMER_REFUSED") }
func (refusedBook) Opener(t *turn) []reply {
	id := templates.OpenerRefused
	if notOrderedRemark(t.ndr.CourierRemark) {
		id = templates.OpenerNotOrdered
	}
	return []reply{withHint(t, reply{id: id, chips: chips(t.lang(), "deliver", "return")})}
}
