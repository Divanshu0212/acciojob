// Package ridernote composes the short instruction the courier reads next
// to a re-attempt (or a return) in the TMS timeline:
//
//	Evening slot. Address updated. Landmark "SBI ATM". Customer says nobody
//	came last time, please call on arrival (pahunchkar call karein).
//
// It states facts only: every sentence comes from a field of Facts that the
// caller filled from the TMS or from what the customer said and confirmed.
// The wording is fixed English with a Roman Hindi gloss so any courier can
// read it. The landmark is the only customer text in it, so it is quoted and
// vetted (vet.go) and left out rather than leaked.
//
// The write ledger puts its tag in front ("ndr-agent:<id> | <instruction>"),
// stores the text with the write and sends the identical note on a retry.
package ridernote

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Divanshu0212/acciojob/internal/safety"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

// MaxLen is the longest instruction, in characters. The sandbox cuts a note
// at 200 without an error, so tag + separator + MaxLen must stay below that.
const MaxLen = 140

// Dispute is what the customer said about the last delivery attempt.
type Dispute string

// Disputes. A customer who only says "nobody called me" has not said that
// nobody came, so that case gets the neutral wording.
const (
	DisputeNone    Dispute = ""
	DisputeNoVisit Dispute = "no_visit" // "nobody came"
	DisputeOther   Dispute = "disputed" // disputed in some other way
)

// Facts is what is known when a re-attempt is written. Zero values are
// unknown and add nothing to the note.
type Facts struct {
	Slot string // tms.SlotMorning | SlotAfternoon | SlotEvening
	// AddressUpdated: an address update for this NDR landed on the TMS.
	AddressUpdated bool
	// Landmark the customer gave and confirmed.
	Landmark string
	Dispute  Dispute
	// PaymentMode is the shipment's payment_mode as the TMS reports it.
	PaymentMode string
	// PII seeds the leak check on the landmark: the customer's name and
	// phone and the address lines on record and as updated.
	PII []safety.Seed
}

// Note is a composed instruction.
type Note struct {
	Text string
	// Omitted lists facts left out and why ("landmark: personal data").
	// It never holds the omitted text.
	Omitted []string
}

// part is one sentence of the note, in the order it is read.
type part struct {
	plain string // English only
	full  string // with the Roman Hindi gloss
	// keep ranks parts when the note is too long (higher stays longer);
	// it also decides whose gloss is added first.
	keep int
	name string
}

var slotGloss = map[string]string{
	tms.SlotMorning: "subah", tms.SlotAfternoon: "dopahar", tms.SlotEvening: "shaam",
}

// The slot goes first when space runs out: the TMS prints it in front of the
// note anyway. The landmark and "address updated" are also in the address
// itself. What the courier can read nowhere else stays longest.
const (
	keepSlot = iota
	keepLandmark
	keepAddress
	keepDispute
	keepPayment
)

// Reattempt composes the note for a re-attempt.
func Reattempt(f Facts) Note {
	var n Note
	var parts []part
	if g, ok := slotGloss[f.Slot]; ok {
		s := strings.ToUpper(f.Slot[:1]) + f.Slot[1:] + " slot"
		parts = append(parts, part{plain: s + ".", full: s + " (" + g + ").", keep: keepSlot, name: "slot"})
	}
	if f.AddressUpdated {
		parts = append(parts, part{plain: "Address updated.", full: "Address updated (naya pata).", keep: keepAddress, name: "address"})
	}
	if f.Landmark != "" {
		lm, why := vetLandmark(f.Landmark, f.PII)
		if why == "" {
			if lm = truncate(lm, maxLandmark); lm == "" {
				why = "no space"
			}
		}
		if why != "" {
			n.Omitted = append(n.Omitted, "landmark: "+why)
		} else {
			parts = append(parts, landmarkPart(lm))
		}
	}
	switch f.Dispute {
	case DisputeNoVisit:
		parts = append(parts, disputePart("Customer says nobody came last time, please call on arrival"))
	case DisputeOther:
		parts = append(parts, disputePart("Customer disputes the last attempt, please call on arrival"))
	}
	switch payment(f.PaymentMode) {
	case paid:
		parts = append(parts, part{plain: "No cash, paid online.", full: "No cash, paid online (cash na lein).", keep: keepPayment, name: "payment"})
	case linkSent:
		parts = append(parts, part{plain: "Payment link sent, may pay online.", full: "Payment link sent, may pay online (link bheja hai).", keep: keepPayment, name: "payment"})
	}

	parts, dropped := fit(parts)
	for _, d := range dropped {
		n.Omitted = append(n.Omitted, d+": no space")
	}
	n.Text = render(parts)
	// The landmark was checked alone; check the whole text once more so a
	// match across its edges cannot slip through.
	if safety.ContainsPII(n.Text) {
		n.Omitted = append(n.Omitted, "landmark: personal data")
		n.Text = render(without(parts, "landmark"))
	}
	n.Text = Clamp(n.Text)
	return n
}

func disputePart(s string) part {
	return part{plain: s + ".", full: s + " (pahunchkar call karein).", keep: keepDispute, name: "dispute"}
}

func landmarkPart(lm string) part {
	s := `Landmark "` + lm + `".`
	return part{plain: s, full: s, keep: keepLandmark, name: "landmark"}
}

type paymentState int

const (
	cashOrUnknown paymentState = iota
	paid
	linkSent
)

// payment reads the TMS payment mode. Only the exact modes that mean "paid"
// count: a mode we do not know says nothing about cash.
func payment(mode string) paymentState {
	switch strings.ToUpper(strings.TrimSpace(mode)) {
	case "PREPAID", "PAID":
		return paid
	case tms.PaymentPrepaidPending:
		return linkSent
	}
	return cashOrUnknown
}

// RTO reasons the engine and the console send (compared in upper case).
var rtoText = map[string]string{
	"NOT_ORDERED":       "Customer says not ordered, return to sender (order nahi kiya, wapas bhejein).",
	"CUSTOMER_DECLINED": "Customer does not want it, return to sender (nahi chahiye, wapas bhejein).",
	"UNSERVICEABLE":     "Address not serviceable, return to sender (wapas bhejein).",
	"UNREACHABLE":       "Customer not reachable, return to sender (wapas bhejein).",
}

// RTO composes the note for a return. reason is the machine code; any other
// text is never repeated (it could hold anything), only who confirmed the
// return is stated.
func RTO(reason string, byOps bool) Note {
	if s, ok := rtoText[strings.ToUpper(strings.TrimSpace(reason))]; ok {
		return Note{Text: s}
	}
	if byOps {
		return Note{Text: "Return confirmed by the support team (wapas bhejein)."}
	}
	return Note{Text: "Customer confirmed the return to sender (wapas bhejein)."}
}

// ---- length ----------------------------------------------------------------

const (
	maxLandmark = 48
	minLandmark = 8 // shorter than this a cut landmark helps nobody
)

// fit drops or shortens the least important parts until the plain text fits
// MaxLen, then adds Hindi glosses, most important first, while there is room.
func fit(parts []part) (kept []part, dropped []string) {
	kept = append(kept, parts...)
	for length(kept) > MaxLen && len(kept) > 1 {
		low := 0
		for i := range kept {
			if kept[i].keep < kept[low].keep {
				low = i
			}
		}
		if kept[low].name == "landmark" {
			over := length(kept) - MaxLen
			lm := strings.TrimSuffix(strings.TrimPrefix(kept[low].plain, `Landmark "`), `".`)
			if room := utf8.RuneCountInString(lm) - over; room >= minLandmark {
				if s := truncate(lm, room); s != "" {
					kept[low] = landmarkPart(s)
					continue
				}
			}
		}
		dropped = append(dropped, kept[low].name)
		kept = append(kept[:low:low], kept[low+1:]...)
	}
	for want := keepPayment; want >= keepSlot; want-- {
		for i, p := range kept {
			if p.keep != want {
				continue
			}
			kept[i].plain = p.full
			if length(kept) > MaxLen {
				kept[i].plain = p.plain
			}
		}
	}
	return kept, dropped
}

func render(parts []part) string {
	s := make([]string, len(parts))
	for i, p := range parts {
		s[i] = p.plain
	}
	return strings.Join(s, " ")
}

func length(parts []part) int { return utf8.RuneCountInString(render(parts)) }

func without(parts []part, name string) []part {
	var out []part
	for _, p := range parts {
		if p.name != name {
			out = append(out, p)
		}
	}
	return out
}

// Clamp puts s on one line and cuts it to MaxLen characters at a word
// boundary. The ledger applies it to every note it stores.
func Clamp(s string) string {
	return truncate(strings.Join(strings.Fields(s), " "), MaxLen)
}

// truncate cuts s to at most n characters, at a word boundary, and marks the
// cut with "…". A first word that is itself too long gives "".
func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	cut, last := 0, 0
	for i, r := range s {
		if cut++; cut > n { // room for n-1 characters and the mark
			break
		}
		if unicode.IsSpace(r) {
			last = i
		}
	}
	s = strings.TrimRight(s[:last], " ,;:-(")
	if s == "" {
		return ""
	}
	return s + "…"
}
