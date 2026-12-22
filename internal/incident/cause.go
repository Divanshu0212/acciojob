package incident

import (
	"slices"
	"strings"
	"time"

	"github.com/Divanshu0212/acciojob/internal/agent/datewin"
	"github.com/Divanshu0212/acciojob/internal/agent/engine"
	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/tms"
	"github.com/Divanshu0212/acciojob/internal/writeback"
)

// Causes. Exactly one is given per report.
const (
	CauseNone          = "none"            // booked what the customer asked for and confirmed
	CauseNothingBooked = "nothing_booked"  // nobody confirmed anything
	CauseWaiting       = "waiting"         // confirmed, not settled in the TMS yet
	CauseNotWritten    = "not_written"     // confirmed, but the TMS did not take it
	CauseTMSDiffers    = "tms_differs"     // the TMS shows something else than we wrote
	CauseMisread       = "misread"         // the customer confirmed a day we misread
	CauseChangedMind   = "changed_mind"    // the customer changed their mind after the booking
	CauseChangedByOps  = "changed_by_ops"  // a console user booked something the customer did not ask for here
	CauseNotBookable   = "day_unavailable" // the day asked for cannot be booked; the customer took another
	CauseLostReply     = "lost_reply"      // right booking, but the TMS's answer was lost and read back
	CauseCannotTell    = "cannot_tell"     // the stored data allows more than one explanation
)

// Triggers of a misread, and of "cannot tell": what in the customer's words
// can be read in more than one way.
const (
	TriggerSeveralDays   = "several_days"   // the message names more than one day
	TriggerSeveralSlots  = "several_slots"  // ... more than one time of day
	TriggerDayAsLimit    = "day_as_limit"   // "after Thursday" read as Thursday
	TriggerAfterMidnight = "after_midnight" // "tomorrow" written between 00:00 and 04:00
	TriggerDisputed      = "disputed"       // the customer says it is wrong; nothing in their words points to another day
	TriggerLLMReading    = "llm_reading"    // the rules found no day; the language model's reading was used
)

// Triggers of the other causes that are not taken from the data directly.
const (
	TriggerDay        = "day"
	TriggerSlot       = "slot"
	TriggerDayAndSlot = "day_and_slot"
	TriggerToReturn   = "to_return"
	TriggerToDelivery = "to_delivery"
	TriggerAddress    = "address"
	TriggerApproval   = "approval"
	TriggerGuard      = "refused_by_ledger"
	TriggerNoAnswer   = "no_answer"
	TriggerOtherDay   = "other_day"
	TriggerMissing    = "missing"
	TriggerReturned   = "returned"
)

// Verdicts: where the shipment stands.
const (
	VerdictOK      = "ok"      // no mistake found, nothing open
	VerdictFixed   = "fixed"   // it went wrong and the right thing is booked now
	VerdictOpen    = "open"    // the TMS does not have what the customer wants
	VerdictCheck   = "check"   // somebody has to ask before it can be called right or wrong
	VerdictWaiting = "waiting" // not settled yet
)

// midnightUntil is the IST hour up to which "tomorrow" may still mean the day
// that has just begun.
const midnightUntil = 4

// Doubt is a reason why the customer's words could mean another day or time
// than the one the agent read.
type Doubt struct {
	Code  string
	Turn  *Turn
	Word  string   // the day as the customer wrote it
	Days  []string // other days the words name or could mean
	Limit string   // nlu.Limit* for day_as_limit
	Slots []string // other times of day the words name
}

// explains reports whether the doubt accounts for the customer wanting want
// although booked was booked. An empty want is "this is wrong", no more.
func (d Doubt) explains(booked, want Target) bool {
	if want.empty() {
		return true
	}
	if !want.delivery() {
		return false
	}
	switch d.Code {
	case TriggerSeveralSlots:
		return slices.Contains(d.Slots, want.Slot) && (want.Date == "" || want.Date == booked.Date)
	case TriggerDayAsLimit:
		switch d.Limit {
		case nlu.LimitAfter:
			return want.Date > booked.Date
		case nlu.LimitBefore:
			return want.Date != "" && want.Date < booked.Date
		}
		return want.Date != "" && want.Date != booked.Date
	}
	return slices.Contains(d.Days, want.Date)
}

// finding is the classifier's answer.
type finding struct {
	Cause, Trigger, Verdict string

	Booking *Booking // the booking the finding is about; nil when there is none
	Later   *Booking // the booking that replaced it
	Want    Target   // what the customer asked for after Booking
	WantIn  *Turn
	Dispute *Turn // the customer said the booking is wrong
	Doubt   *Doubt
}

// asks returns the messages the read-back b was built from: the one that gave
// the day and, when it is another one, the one that gave the time of day.
func (h *history) asks(p *Proposal) (day, slot *Turn) {
	if p == nil || p.Turn == nil {
		return nil, nil
	}
	i := slices.Index(h.turns, p.Turn)
	find := func(got func(*Turn) string, want string) *Turn {
		var any *Turn
		for k := i; k >= 0; k-- {
			switch v := got(h.turns[k]); {
			case v != "" && v == want:
				return h.turns[k]
			case v != "" && any == nil:
				any = h.turns[k]
			}
		}
		return any
	}
	if p.Asked.delivery() {
		day = find(func(t *Turn) string { return t.Day }, p.Asked.Date)
		slot = find(func(t *Turn) string { return t.Slot }, p.Asked.Slot)
	}
	if day == nil {
		day = p.Turn
	}
	return day, slot
}

// doubts re-reads the messages behind a confirmed delivery day. A doubt the
// booking has already settled is left out: "after Sunday" read as Sunday, but
// booked on Monday because Sundays cannot be booked.
func (h *history) doubts(b *Booking) []Doubt {
	if b.Proposal == nil || !b.Target.delivery() {
		return nil
	}
	var out []Doubt
	day, slot := h.asks(b.Proposal)
	if day != nil {
		read := b.Proposal.Asked.Date
		var others []string
		var midnight string
		for _, m := range nlu.DaysNamed(day.Masked) {
			d, err := datewin.Resolve(m.DateExpr, day.At)
			if err != nil {
				continue
			}
			switch iso := d.Format(time.DateOnly); {
			case m.Limit != "" && iso == read:
				out = append(out, Doubt{Code: TriggerDayAsLimit, Turn: day, Word: m.Raw, Limit: m.Limit})
			case m.Limit != "":
				// "after Thursday", read as a day it allows
			case iso != read:
				others = append(others, iso)
			case m.Offset != nil && *m.Offset > 0 && day.At.In(clock.IST).Hour() < midnightUntil:
				midnight = m.Raw
			}
		}
		if len(others) > 0 {
			out = append(out, Doubt{Code: TriggerSeveralDays, Turn: day, Days: others})
		}
		if midnight != "" {
			d, _ := time.ParseInLocation(time.DateOnly, read, clock.IST)
			out = append(out, Doubt{Code: TriggerAfterMidnight, Turn: day, Word: midnight,
				Days: []string{datewin.AddDays(d, -1).Format(time.DateOnly)}})
		}
	}
	if slot != nil {
		var others []string
		for _, s := range nlu.Parse(slot.Masked, nlu.Context{}).SlotMentions {
			if s != b.Proposal.Asked.Slot && tms.ValidSlot(s) {
				others = append(others, s)
			}
		}
		if len(others) > 0 {
			out = append(out, Doubt{Code: TriggerSeveralSlots, Turn: slot, Slots: others})
		}
	}
	read := b.Proposal.Asked
	return slices.DeleteFunc(out, func(d Doubt) bool { return read != b.Target && d.explains(read, b.Target) })
}

// deliveryIntents are the readings under which a day or time in a message is
// a request, also when a person has the conversation and the agent is silent.
var deliveryIntents = []string{string(nlu.IntentReschedule), string(nlu.IntentCashLater), string(nlu.IntentWantIt)}

// request is what a message after a booking asks for ("" action = nothing).
func (t *Turn) request(about string) Target {
	switch {
	case t.Proposal != nil && t.Proposal.Asked.Action == engine.ActionAddressUpdate:
		if about != engine.ActionAddressUpdate {
			return Target{}
		}
		return Target{Action: engine.ActionAddressUpdate, Ref: "another address"}
	case t.Proposal != nil && sameThing(t.Proposal.Asked.Action, about):
		return t.Proposal.Asked
	case topic(about) != engine.ActionReattempt:
		return Target{}
	case t.Handoff == "change_after_rto", (t.Day != "" || t.Slot != "") && slices.Contains(deliveryIntents, t.Intent):
		return Target{Action: engine.ActionReattempt, Date: t.Day, Slot: t.Slot}
	}
	return Target{}
}

// since looks at what the customer wrote after from (and before to): the last
// request from does not meet, and a message saying that the booking is wrong.
func (h *history) since(from, to *Booking) (want Target, in, dispute *Turn) {
	for _, t := range h.between(from, to) {
		if t.Declined {
			want, in = Target{}, nil
		}
		if r := t.request(from.Target.Action); !r.empty() {
			if want, in = r, t; from.Target.meets(r) {
				want, in = Target{}, nil
			}
		}
		if nlu.DisputesBooking(t.Masked) {
			dispute = t
		}
	}
	return want, in, dispute
}

// classify finds the one cause for the outcome on about's question. shown is
// the shipment as the TMS has it, nil when it was not read.
func classify(h *history, about string, shown *Shown) finding {
	all := h.about(about)
	if len(all) == 0 {
		return finding{Cause: CauseNothingBooked, Verdict: VerdictOK}
	}
	last := all[len(all)-1]
	f := finding{Booking: last}
	var landed []*Booking
	unsettled := false
	for _, b := range all {
		unsettled = unsettled || b.unsettled()
		if b.landed() {
			landed = append(landed, b)
		}
	}
	switch {
	case last.AwaitingApproval:
		f.Cause, f.Trigger, f.Verdict = CauseWaiting, TriggerApproval, VerdictWaiting
		return f
	case unsettled:
		f.Cause, f.Trigger, f.Verdict = CauseWaiting, TriggerNoAnswer, VerdictWaiting
		return f
	case !last.landed():
		f.Cause, f.Trigger, f.Verdict = CauseNotWritten, TriggerGuard, VerdictOpen
		if last.Write != nil {
			f.Trigger = failureCode(last.Write.LastError)
		}
		return f
	}
	if state := shown.against(last); state == TriggerOtherDay || state == TriggerMissing || state == TriggerReturned {
		f.Cause, f.Trigger, f.Verdict = CauseTMSDiffers, state, VerdictOpen
		return f
	}

	// The customer objected to, or asked for something else than, what is booked now.
	if f.Want, f.WantIn, f.Dispute = h.since(last, nil); !f.Want.empty() || f.Dispute != nil {
		h.explain(&f, VerdictOpen)
		return f
	}
	// What is booked now replaced another booking.
	if n := len(landed); n > 1 && landed[n-2].Target != last.Target {
		f.Booking, f.Later = landed[n-2], last
		f.Want, f.WantIn, f.Dispute = h.since(f.Booking, last)
		if !last.byOps() {
			f.Want = last.asked()
			if last.Proposal != nil {
				f.WantIn = last.Proposal.Turn
			}
			h.explain(&f, VerdictFixed)
			return f
		}
		if last.Target.meets(f.Want) && !f.Want.empty() {
			h.explain(&f, VerdictFixed)
			return f
		}
		// The desk picked a day the customer did not ask for in the chat,
		// unless it is the other day their first message could mean.
		if d := h.doubtFor(f.Booking, last.Target); d != nil {
			f.Cause, f.Trigger, f.Verdict, f.Doubt = CauseMisread, d.Code, VerdictFixed, d
			return f
		}
		if f.Dispute != nil && f.Want.empty() {
			f.Cause, f.Trigger, f.Verdict = CauseCannotTell, TriggerDisputed, VerdictFixed
			return f
		}
		f.Cause, f.Trigger, f.Verdict = CauseChangedByOps, last.By, VerdictCheck
		return f
	}
	if last.byOps() && !h.askedBefore(last) {
		f.Later = last
		f.Cause, f.Trigger, f.Verdict = CauseChangedByOps, last.By, VerdictCheck
		return f
	}

	// Nobody objected. The words may still leave room for doubt.
	if ds := h.doubts(last); len(ds) > 0 {
		f.Cause, f.Trigger, f.Verdict, f.Doubt = CauseCannotTell, ds[0].Code, VerdictCheck, &ds[0]
		return f
	}
	f.Verdict = VerdictOK
	switch {
	case last.Proposal != nil && last.Proposal.Shift != "" && last.Proposal.Asked != last.Target:
		f.Cause, f.Trigger = CauseNotBookable, last.Proposal.Shift
	case last.Lost != "":
		f.Cause, f.Trigger = CauseLostReply, last.Lost
	default:
		f.Cause = CauseNone
	}
	return f
}

// explain tells a misreading from a change of mind for a booking the customer
// did not want to keep. done is the verdict when it turns out to be our fault
// or unclear; a change of mind that is booked by now is no mistake at all.
func (h *history) explain(f *finding, done string) {
	f.Verdict = done
	if d := h.doubtFor(f.Booking, f.Want); d != nil {
		f.Cause, f.Trigger, f.Doubt = CauseMisread, d.Code, d
		return
	}
	if f.Dispute != nil {
		f.Cause, f.Trigger = CauseCannotTell, TriggerDisputed
		return
	}
	if day, _ := h.asks(f.Booking.Proposal); day != nil && day.ByLLM && f.Want.Date != "" && f.Want.Date != f.Booking.asked().Date {
		f.Cause, f.Trigger = CauseCannotTell, TriggerLLMReading
		return
	}
	f.Cause, f.Trigger = CauseChangedMind, changeOf(f.Booking.Target, f.Want)
	if done == VerdictFixed {
		f.Verdict = VerdictOK
	}
}

// failureCode is the code in front of a ledger error ("BAD_DATE: date must
// be ..."), or "FAILED" when it has none.
func failureCode(lastError string) string {
	code, _, ok := strings.Cut(lastError, ":")
	if !ok || code == "" || strings.ToUpper(code) != code || strings.Contains(code, " ") {
		return "FAILED"
	}
	return code
}

// doubtFor returns the doubt about b's words that accounts for want.
func (h *history) doubtFor(b *Booking, want Target) *Doubt {
	for _, d := range h.doubts(b) {
		if d.explains(b.Target, want) {
			return &d
		}
	}
	return nil
}

// askedBefore reports whether the customer had asked in the chat for what the
// desk booked.
func (h *history) askedBefore(b *Booking) bool {
	for _, t := range h.turns {
		if t.At.After(b.At) {
			break
		}
		if r := t.request(b.Target.Action); !r.empty() && b.Target.meets(r) {
			return true
		}
	}
	return false
}

func changeOf(from, to Target) string {
	switch {
	case to.Action == engine.ActionAddressUpdate:
		return TriggerAddress
	case to.Action == engine.ActionRTO:
		return TriggerToReturn
	case from.Action == engine.ActionRTO:
		return TriggerToDelivery
	}
	day, slot := to.Date != "" && to.Date != from.Date, to.Slot != "" && to.Slot != from.Slot
	switch {
	case day && slot:
		return TriggerDayAndSlot
	case slot:
		return TriggerSlot
	}
	return TriggerDay
}

// ---- the TMS side ---------------------------------------------------------------

// Shown is the shipment as the TMS showed it at ReadAt.
type Shown struct {
	ReadAt   time.Time
	Status   string
	Next     *tms.NextAttempt
	Timeline []tms.TimelineEvent
}

// ShownAs is the shipment sh as read at readAt.
func ShownAs(sh tms.Shipment, readAt time.Time) *Shown {
	return &Shown{ReadAt: readAt, Status: sh.Status, Next: sh.NextAttempt, Timeline: sh.Timeline}
}

// Results of comparing the TMS with a booking, besides TriggerOtherDay,
// TriggerMissing and TriggerReturned.
const (
	shownSame    = "same"
	shownMovedOn = "moved_on" // the courier tried again, or a status we do not know
	shownUnread  = "unread"
)

// against compares a landed delivery or return with the TMS.
func (s *Shown) against(b *Booking) string {
	if s == nil || b == nil || !b.landed() || topic(b.Target.Action) != engine.ActionReattempt || s.ReadAt.Before(b.At) {
		return shownUnread
	}
	for _, e := range s.after(b) {
		if e.Event == tms.EventDeliveryFailed {
			return shownMovedOn
		}
	}
	returned := s.Status == tms.StatusRTOConfirmed
	switch {
	case b.Target.Action == engine.ActionRTO:
		if returned {
			return shownSame
		}
		return TriggerMissing
	case returned:
		return TriggerReturned
	case s.Next != nil && s.Next.Date == b.Target.Date && s.Next.Slot == b.Target.Slot:
		return shownSame
	case s.Next != nil:
		return TriggerOtherDay
	case s.Status == tms.StatusNDR || s.Status == tms.StatusReattemptScheduled:
		return TriggerMissing
	}
	return shownMovedOn
}

// after returns the TMS history behind b's own entry, which carries our note
// tag. The order is the TMS's: its clock and ours differ by up to seconds, so
// times from the two are never compared. nil when the entry is not there.
func (s *Shown) after(b *Booking) []tms.TimelineEvent {
	for i, e := range s.Timeline {
		if b.Write.NoteTag != "" && strings.Contains(e.Detail, b.Write.NoteTag) {
			return s.Timeline[i+1:]
		}
	}
	return nil
}

// foreign returns the last booking in the TMS history that came after b and
// was not written by this system.
func (s *Shown) foreign(b *Booking) (e tms.TimelineEvent, ok bool) {
	for _, x := range s.after(b) {
		if (x.Event == tms.EventReattemptScheduled || x.Event == tms.EventRTOConfirmed) && !strings.Contains(x.Detail, writeback.NoteTagPrefix) {
			e, ok = x, true
		}
	}
	return e, ok
}
