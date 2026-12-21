package writeback

import (
	"strings"

	"github.com/Divanshu0212/acciojob/internal/tms"
)

// Matches reports whether a 2xx write response is OUR write: same AWB and
// the payload reflected. The sandbox returns the first cached body for a
// reused key (even for another AWB or body), so a mismatch means "not our
// write" and must be reconciled, never reported as success.
func Matches(in Intent, wr tms.WriteResult) bool {
	in = in.normalized()
	if wr.AWB != in.AWB {
		return false
	}
	switch p := in.Payload.(type) {
	case ReattemptPayload:
		return wr.NextAttempt != nil && wr.NextAttempt.Date == p.Date && strings.EqualFold(wr.NextAttempt.Slot, p.Slot)
	case AddressPayload:
		return addressEqual(p, wr.Address)
	case PrepaidPayload:
		return isPrepaid(wr.PaymentMode)
	case RTOPayload:
		return wr.Status == tms.StatusRTOConfirmed
	case OptOutPayload:
		return wr.OptedOut
	}
	return false
}

// Baseline is the shipment's shape before our first send, used only as a
// fallback when the TMS drops our note tag from the timeline.
type Baseline struct {
	TimelineLen    int `json:"timeline_len"`
	ReattemptCount int `json:"reattempt_count"`
	RTOCount       int `json:"rto_count"`
}

// BaselineOf captures a Baseline from a shipment read.
func BaselineOf(s tms.Shipment) Baseline {
	return Baseline{TimelineLen: len(s.Timeline), ReattemptCount: s.CountEvents(tms.EventReattemptScheduled),
		RTOCount: s.CountEvents(tms.EventRTOConfirmed)}
}

// Evidence says how read-back found a write.
type Evidence string

// Evidence kinds.
const (
	EvidenceNone     Evidence = ""
	EvidenceNoteTag  Evidence = "note_tag" // a timeline entry carries our tag
	EvidenceState    Evidence = "state"    // shipment state equals the intent
	EvidenceBaseline Evidence = "baseline" // untagged new event + state equal (TMS dropped the note)
)

// FoundInShipment reports whether the intent's write is visible in a
// shipment read (reconciliation, no baseline).
func FoundInShipment(in Intent, s tms.Shipment) bool {
	ev := foundIn(in.normalized(), in.NoteTag(), s, nil)
	return ev != EvidenceNone
}

// foundIn is the read-back decision:
//   - reattempt: a REATTEMPT_SCHEDULED entry whose detail has our tag.
//     Fallback (only with a baseline, and only when no new reattempt entry
//     carries any agent tag, i.e. the TMS strips notes): more reattempt
//     events than before AND next_attempt equals the payload.
//   - rto: RTO_CONFIRMED with our tag; else status RTO_CONFIRMED (a second
//     RTO is harmless and RTO is a state).
//   - address / prepaid / opt_out: state equality.
func foundIn(in Intent, tag string, s tms.Shipment, base *Baseline) Evidence {
	if s.AWB != "" && s.AWB != in.AWB {
		return EvidenceNone
	}
	switch p := in.Payload.(type) {
	case ReattemptPayload:
		if _, ok := s.FindEvent(tms.EventReattemptScheduled, tag); ok {
			return EvidenceNoteTag
		}
		if base == nil || s.CountEvents(tms.EventReattemptScheduled) <= base.ReattemptCount {
			return EvidenceNone
		}
		if s.NextAttempt == nil || s.NextAttempt.Date != p.Date || !strings.EqualFold(s.NextAttempt.Slot, p.Slot) {
			return EvidenceNone
		}
		from := min(max(base.TimelineLen, 0), len(s.Timeline))
		for _, e := range s.Timeline[from:] {
			if e.Event == tms.EventReattemptScheduled && strings.Contains(e.Detail, NoteTagPrefix) {
				return EvidenceNone // tags work, and this new event is someone else's
			}
		}
		return EvidenceBaseline
	case RTOPayload:
		if _, ok := s.FindEvent(tms.EventRTOConfirmed, tag); ok {
			return EvidenceNoteTag
		}
		if s.Status == tms.StatusRTOConfirmed {
			return EvidenceState
		}
	case AddressPayload:
		if addressEqual(p, s.Address) {
			return EvidenceState
		}
	case PrepaidPayload:
		if isPrepaid(s.PaymentMode) {
			return EvidenceState
		}
	case OptOutPayload:
		if s.OptedOut {
			return EvidenceState
		}
	}
	return EvidenceNone
}

func isPrepaid(mode string) bool { return strings.HasPrefix(strings.ToUpper(mode), "PREPAID") }

func addressEqual(p AddressPayload, a tms.Address) bool {
	if !textEqual(p.Line1, a.Line1) || !textEqual(p.City, a.City) || strings.TrimSpace(a.Pincode) != p.Pincode {
		return false
	}
	if p.Landmark != "" {
		return a.Landmark != nil && textEqual(p.Landmark, *a.Landmark)
	}
	return true
}

func textEqual(a, b string) bool { return strings.EqualFold(clean(a), clean(b)) }

// shipmentResult summarises a shipment read as a WriteResult (stored as
// the response of a write settled by read-back).
func shipmentResult(s tms.Shipment) tms.WriteResult {
	return tms.WriteResult{AWB: s.AWB, Status: s.Status, PaymentMode: s.PaymentMode, Address: s.Address,
		NextAttempt: s.NextAttempt, OptedOut: s.OptedOut, PaymentLink: s.PaymentLink}
}
