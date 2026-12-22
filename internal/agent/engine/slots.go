package engine

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/writeback"
)

// Outcome actions (api-contract OutcomeAction).
const (
	ActionReattempt     = "reattempt"
	ActionAddressUpdate = "address_update"
	ActionPrepaid       = "prepaid"
	ActionRTO           = "rto"
	ActionOptOut        = "opt_out"
	ActionNone          = "none"
)

// Outcome statuses.
const (
	OutcomeProposed   = "proposed"
	OutcomeConfirmed  = "confirmed"
	OutcomeWritten    = "written"
	OutcomePendingTMS = "pending_tms"
	OutcomeRejected   = "rejected"
)

// Decisions (TraceStep.decision).
const (
	DecisionAsk           = "ASK"
	DecisionConfirm       = "CONFIRM"
	DecisionWrite         = "WRITE"
	DecisionClose         = "CLOSE"
	DecisionRedirect      = "REDIRECT"
	DecisionRefusePromise = "REFUSE_PROMISE"
	DecisionHandoff       = "HANDOFF"
	DecisionNone          = "NONE"
)

// Proposal is an outcome read back to the customer, awaiting their yes.
type Proposal struct {
	Action   string `json:"action"`
	Date     string `json:"date,omitempty"` // YYYY-MM-DD (IST)
	Slot     string `json:"slot,omitempty"`
	Line1    string `json:"line1,omitempty"`
	Landmark string `json:"landmark,omitempty"`
	City     string `json:"city,omitempty"`
	Pincode  string `json:"pincode,omitempty"`
	Reason   string `json:"reason,omitempty"` // RTO machine code
	// Shift is set when Date/Slot are the agent's alternative to what the
	// customer asked for. It is not part of the ledger payload or its hash.
	Shift *DateShift `json:"shift,omitempty"`
	// AddressFirst: this delivery was read back together with the question for
	// the address the courier could not find.
	AddressFirst bool `json:"address_first,omitempty"`
}

// Payload is the ledger payload for p.
func (p Proposal) Payload() writeback.Payload {
	switch p.Action {
	case ActionReattempt:
		return writeback.ReattemptPayload{Date: p.Date, Slot: p.Slot}
	case ActionAddressUpdate:
		return writeback.AddressPayload{Line1: p.Line1, Landmark: p.Landmark, City: p.City, Pincode: p.Pincode}
	case ActionPrepaid:
		return writeback.PrepaidPayload{}
	case ActionRTO:
		return writeback.RTOPayload{Reason: p.Reason}
	case ActionOptOut:
		return writeback.OptOutPayload{}
	}
	return nil
}

// DateTime returns the proposal date at 00:00 IST (zero if unset/invalid).
func (p Proposal) DateTime() time.Time {
	t, err := time.ParseInLocation("2006-01-02", p.Date, clock.IST)
	if err != nil {
		return time.Time{}
	}
	return t
}

// Slots is the engine's per-conversation working memory (slots_json).
type Slots struct {
	// collected so far
	Date string `json:"date,omitempty"`
	Slot string `json:"slot,omitempty"`
	// Shift: Date (and maybe Slot) is the agent's alternative, not the
	// customer's own words.
	Shift       *DateShift `json:"shift,omitempty"`
	Line1       string     `json:"line1,omitempty"`
	Landmark    string     `json:"landmark,omitempty"`
	CityMention string     `json:"city_mention,omitempty"`
	Pincode     string     `json:"pincode,omitempty"`
	// PincodeOK is the last pincode the TMS confirmed valid+serviceable.
	PincodeOK string `json:"pincode_ok,omitempty"`

	// confirm-back
	Proposal    *Proposal `json:"proposal,omitempty"`
	ConfirmHash string    `json:"confirm_hash,omitempty"`
	Amending    bool      `json:"amending,omitempty"`

	// counters and one-shot markers
	OffTopicStreak int  `json:"off_topic_streak,omitempty"`
	FollowupSent   bool `json:"followup_sent,omitempty"`
	OptOutAckSent  bool `json:"optout_ack_sent,omitempty"`
	AddressAsked   bool `json:"address_asked,omitempty"` // asked for before booking a day (address_first.go)

	// write state
	AwaitingApproval bool     `json:"awaiting_approval,omitempty"`
	PendingWriteKey  string   `json:"pending_write_key,omitempty"`
	Written          []string `json:"written,omitempty"` // actions that landed, in order
}

func decodeSlots(raw json.RawMessage) Slots {
	var s Slots
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &s)
	}
	return s
}

func (s Slots) encode() json.RawMessage {
	b, err := json.Marshal(s)
	if err != nil {
		return json.RawMessage("{}")
	}
	return b
}

// lastWritten is the most recent landed action ("" if none).
func (s Slots) lastWritten() string {
	if len(s.Written) == 0 {
		return ""
	}
	return s.Written[len(s.Written)-1]
}

func (s *Slots) clearDate() { s.Date, s.Slot, s.Shift = "", "", nil }

func (s *Slots) clearAddress() {
	s.Line1, s.Landmark, s.Pincode, s.CityMention, s.PincodeOK = "", "", "", "", ""
}

func (s *Slots) clearProposal() { s.Proposal, s.ConfirmHash = nil, "" }

// Outcome is the contract's Outcome (outcome_json).
type Outcome struct {
	Action      string `json:"action"`
	Date        string `json:"date,omitempty"`
	Slot        string `json:"slot,omitempty"`
	Line1       string `json:"line1,omitempty"`
	Landmark    string `json:"landmark,omitempty"`
	City        string `json:"city,omitempty"`
	Pincode     string `json:"pincode,omitempty"`
	PaymentLink string `json:"payment_link,omitempty"`
	Status      string `json:"status"`
}

func outcomeOf(p Proposal, status string) Outcome {
	return Outcome{Action: p.Action, Date: p.Date, Slot: p.Slot, Line1: p.Line1, Landmark: p.Landmark, City: p.City,
		Pincode: p.Pincode, Status: status}
}

// ---- language -----------------------------------------------------------

// replyLang maps a stored/detected language to a supported one ("" if unknown).
func replyLang(l string) string {
	switch strings.ToLower(strings.TrimSpace(l)) {
	case "en", "english":
		return "en"
	case "hinglish":
		return "hinglish"
	case "hi", "hindi":
		return "hi"
	case "ta", "tamil":
		return "ta"
	case "tanglish":
		return "tanglish"
	}
	return ""
}

func scriptOf(lang string) string {
	switch lang {
	case "hi":
		return "devanagari"
	case "ta":
		return "tamil"
	}
	return "latin"
}

// langHintFor picks the native-script LANG_HINT for a null preferred
// language by pincode state (6xx Tamil Nadu → Tamil; 1xx/2xx/8xx → Hindi).
func langHintFor(pincode string) string {
	if pincode == "" {
		return ""
	}
	switch pincode[0] {
	case '6':
		return "ta"
	case '1', '2', '8':
		return "hi"
	}
	return ""
}

// followable reports whether a detected language should become the reply
// language: STOP, emoji, digits and lone yes/ok words never switch it.
func followable(in nlu.Result) (string, bool) {
	if in.Flags.Stop && in.Language.Code == nlu.LangEnglish {
		return "", false // a bare "STOP" says nothing about the language
	}
	switch in.Language.Code {
	case nlu.LangEnglish, nlu.LangHinglish, nlu.LangHindi, nlu.LangTamil, nlu.LangTanglish:
	default:
		return "", false
	}
	if in.Language.Confidence < 0.5 {
		return "", false
	}
	if in.Language.Script == nlu.ScriptLatin && latinWords(in.Text) < 2 && in.Top() == nlu.IntentConfirmYes {
		return "", false // "ok", "haan"-style one-word answers keep the language
	}
	if in.Top() == nlu.IntentConfirmYes && loanwordsOnly(in) {
		return "", false // "ok thanks", "yes please"
	}
	if in.Language.Script == nlu.ScriptMixed && in.Top() == nlu.IntentConfirmYes && len(strings.Fields(in.Text)) <= 4 {
		return "", false // "correct தான் 👍", "ok தான்": a mixed-script yes keeps the language
	}
	return string(in.Language.Code), true
}

// loanwordsOnly: the message reads as English only because of words people
// also use when they write Tamil or Hindi ("tomorrow evening", an address).
func loanwordsOnly(in nlu.Result) bool {
	return in.Language.Code == nlu.LangEnglish && in.Language.Confidence == nlu.LoanwordsOnly
}

// romanised: Hindi or Tamil in Latin letters.
func romanised(l string) bool {
	return l == string(nlu.LangHinglish) || l == string(nlu.LangTanglish)
}

// romanisedMajority is the share of evidence that moves a conversation
// between Hinglish and Tanglish: the two share words ("yaar", "na", "sari"),
// and a customer does not change from Tamil to Hindi halfway.
const romanisedMajority = 0.8

// keepLanguage reports whether a message that reads as next leaves a
// conversation in current. Only a language the customer has written
// (written; not just the one on the order) gets the benefit of the doubt.
func keepLanguage(current string, written bool, in nlu.Result, next string) bool {
	switch {
	case !written:
		return false
	case next == string(nlu.LangEnglish):
		return loanwordsOnly(in)
	case romanised(current) && romanised(next):
		return in.Language.Confidence < romanisedMajority
	}
	return false
}

func latinWords(s string) int {
	n := 0
	for _, f := range strings.Fields(s) {
		for _, r := range f {
			if r < 128 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
				n++
				break
			}
		}
	}
	return n
}

// remarkKind classifies an ADDRESS_ISSUE courier remark (a hint only).
func remarkKind(remark string) string {
	r := strings.ToLower(remark)
	switch {
	case strings.Contains(r, "pincode") || strings.Contains(r, "pin code"):
		return "pincode"
	case strings.Contains(r, "house") || strings.Contains(r, "flat") || strings.Contains(r, "number"):
		return "house"
	case strings.Contains(r, "landmark"):
		return "landmark"
	}
	return "generic"
}

func notOrderedRemark(remark string) bool {
	r := strings.ToLower(remark)
	return strings.Contains(r, "not ordered") || strings.Contains(r, "didn't order") || strings.Contains(r, "did not order")
}

func firstName(name string) string {
	f := strings.Fields(name)
	if len(f) == 0 {
		return ""
	}
	return f[0]
}
