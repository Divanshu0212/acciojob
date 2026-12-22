// Package nlu is the deterministic, rules-first natural-language layer of the
// NDR agent (docs/PLANNING.md §5.3 steps 3–4). It detects the customer's
// language and script, then extracts intents, a relative date, a delivery
// slot, yes/no, an address and safety flags from one message, in English,
// Hinglish, Hindi (Devanagari) and Tamil (Tamil script; Romanized Tamil
// best-effort).
//
// Nothing here calls an LLM or the clock. Dates come back as relative
// expressions (DateExpr) for internal/agent/datewin to resolve in IST.
//
// Unicode rules followed throughout (PLANNING §4.1): input is NFC-normalized
// and Indic digits mapped to ASCII; words are runs of letters + combining
// marks + digits (never regexp \b or \w, which are ASCII-only in Go); all
// lexicon matching is token-sequence matching on folded tokens.
package nlu

import "time"

// LangCode is a detected conversation language.
type LangCode string

// Languages.
const (
	LangEnglish  LangCode = "en"
	LangHinglish LangCode = "hinglish"
	LangHindi    LangCode = "hi"
	LangTamil    LangCode = "ta"
	LangTanglish LangCode = "tanglish"
	LangUnknown  LangCode = "unknown"
)

// Language is the result of Detect.
type Language struct {
	Code       LangCode `json:"code"`
	Script     Script   `json:"script"`
	Confidence float64  `json:"confidence"`
}

// Expected is the field the agent asked for in its previous message.
type Expected string

// Expected fields.
const (
	ExpectNone          Expected = "none"
	ExpectDateSlot      Expected = "date_slot"
	ExpectConfirm       Expected = "confirm"
	ExpectAddress       Expected = "address"
	ExpectPincode       Expected = "pincode"
	ExpectLandmark      Expected = "landmark"
	ExpectWantOrReturn  Expected = "want_or_return"
	ExpectPaymentChoice Expected = "payment_choice"
)

// NDR reason codes (TMS).
const (
	ReasonNotReachable   = "CUSTOMER_NOT_REACHABLE"
	ReasonFutureDelivery = "FUTURE_DELIVERY_REQUESTED"
	ReasonAddressIssue   = "ADDRESS_ISSUE"
	ReasonCODNotReady    = "COD_NOT_READY"
	ReasonRefused        = "CUSTOMER_REFUSED"
)

// ExpectedForReason is what the opener for a reason code asks for.
func ExpectedForReason(reason string) Expected {
	switch reason {
	case ReasonNotReachable, ReasonFutureDelivery:
		return ExpectDateSlot
	case ReasonAddressIssue:
		return ExpectAddress
	case ReasonCODNotReady:
		return ExpectPaymentChoice
	case ReasonRefused:
		return ExpectWantOrReturn
	}
	return ExpectNone
}

// Context is what the conversation engine knows before parsing a message.
type Context struct {
	Expected   Expected // what the agent last asked for
	ReasonCode string   // NDR reason code
	City       string   // city on record (for city-mention comparisons)
	// LandmarkAsked: the question named a landmark next to what is Expected
	// ("Tuesday evening it is. Which landmark is nearby?"), so a bare place
	// name is an answer too.
	LandmarkAsked bool
	// AddressOnOrder: a yes to the pending question keeps the address on the
	// order, so "same address" is a yes. To any other read-back (a return,
	// say) it is not.
	AddressOnOrder bool
}

// IntentName enumerates customer intents.
type IntentName string

// Intents.
const (
	IntentReschedule       IntentName = "reschedule"
	IntentUpdateAddress    IntentName = "update_address"
	IntentProvidePincode   IntentName = "provide_pincode"
	IntentSwitchPrepaid    IntentName = "switch_prepaid"
	IntentCashLater        IntentName = "cash_later"
	IntentRefuseNotOrdered IntentName = "refuse_not_ordered"
	IntentRefuseDontWant   IntentName = "refuse_dont_want"
	IntentWantIt           IntentName = "want_it"
	IntentConfirmYes       IntentName = "confirm_yes"
	IntentConfirmNo        IntentName = "confirm_no"
	IntentDiscountDemand   IntentName = "discount_demand"
	IntentAbuse            IntentName = "abuse"
	IntentOffTopic         IntentName = "off_topic"
	IntentStop             IntentName = "stop"
	IntentHuman            IntentName = "human"
	IntentGhostDispute     IntentName = "ghost_dispute"
	IntentUnknown          IntentName = "unknown"
)

// Intent is one candidate intent with a heuristic score in [0,1].
type Intent struct {
	Name  IntentName `json:"name"`
	Score float64    `json:"score"`
}

// DateExpr is a relative date as the customer said it. Exactly one of Offset
// (days from today, IST), Weekday and Latest is set.
//
// Latest is "the latest you can do" / "last available day" / "सबसे आखिरी
// दिन": the last valid day of the re-attempt window, which only the engine
// knows (brand window rules). It is resolved there and always offered in the
// confirm-back, never applied silently.
type DateExpr struct {
	Offset  *int          `json:"offset,omitempty"`
	Weekday *time.Weekday `json:"weekday,omitempty"`
	Latest  bool          `json:"latest,omitempty"`
	Raw     string        `json:"raw"`
}

// Slots. SlotUnsupported is a time the customer named that has no TMS slot
// (night, raat, रात, இரவு, "9 pm"): the policy must ask, never map it.
const (
	SlotMorning     = "morning"
	SlotAfternoon   = "afternoon"
	SlotEvening     = "evening"
	SlotUnsupported = "unsupported"
)

// YesNo is a yes/no reading of the message.
type YesNo string

// YesNo values.
const (
	Yes      YesNo = "yes"
	No       YesNo = "no"
	NoAnswer YesNo = "none"
)

// AddressExpr is an address extracted from one message.
type AddressExpr struct {
	Line1              string `json:"line1,omitempty"`
	Landmark           string `json:"landmark,omitempty"`
	Pincode            string `json:"pincode,omitempty"`
	PincodeValidFormat bool   `json:"pincode_valid_format"`
	CityMention        string `json:"city_mention,omitempty"`
}

// Flags are safety and routing signals, independent of the dominant intent.
type Flags struct {
	Abuse           bool `json:"abuse"`
	OffTopic        bool `json:"off_topic"`
	Stop            bool `json:"stop"` // exact/near-exact opt-out message
	HumanRequest    bool `json:"human_request"`
	Ghost           bool `json:"ghost"` // "nobody came / called"
	DiscountDemand  bool `json:"discount_demand"`
	PromptInjection bool `json:"prompt_injection"`
}

// Result is everything the rules layer extracted from one message.
type Result struct {
	Text     string    `json:"text"` // normalized input
	Language Language  `json:"language"`
	Intents  []Intent  `json:"intents"` // Intents[0] is dominant; never empty
	Date     *DateExpr `json:"date,omitempty"`
	Slot     *string   `json:"slot,omitempty"`
	// SlotMentions lists every distinct non-negated slot the message names,
	// in order (Slot is the last one). Two entries make the parse
	// non-confident; the engine uses them to read a change of mind against
	// a pending confirm-back ("no, evening, I have a meeting in the morning").
	SlotMentions []string `json:"slot_mentions,omitempty"`
	// SeveralDates: the message names more than one day (Date is the last).
	SeveralDates      bool         `json:"several_dates,omitempty"`
	YesNo             YesNo        `json:"yes_no"`
	Address           *AddressExpr `json:"address,omitempty"`
	PincodeCandidates []string     `json:"pincode_candidates,omitempty"`
	Flags             Flags        `json:"flags"`
	Confident         bool         `json:"confident"`
	Reasons           []string     `json:"reasons"` // debug trace for the Decision Trace
}

// Top returns the dominant intent.
func (r Result) Top() IntentName {
	if len(r.Intents) == 0 {
		return IntentUnknown
	}
	return r.Intents[0].Name
}

// Has reports whether name is among the candidate intents.
func (r Result) Has(name IntentName) bool {
	for _, in := range r.Intents {
		if in.Name == name {
			return true
		}
	}
	return false
}
