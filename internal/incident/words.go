package incident

import (
	"fmt"
	"strings"
	"time"

	"github.com/Divanshu0212/acciojob/internal/agent/datewin"
	"github.com/Divanshu0212/acciojob/internal/agent/engine"
	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

// The wording of the report. Every sentence states a stored fact or the rule
// that was applied to it; nothing here decides anything.

func sayDay(iso string) string {
	d, err := time.Parse(time.DateOnly, iso)
	if err != nil {
		return iso
	}
	return d.Format("Mon 2 Jan")
}

func sayDays(isos []string) string {
	out := make([]string, len(isos))
	for i, d := range isos {
		out[i] = sayDay(d)
	}
	return joinAnd(out)
}

func sayTime(t time.Time) string { return t.In(clock.IST).Format("Mon 2 Jan, 15:04") }

func sayClock(t time.Time) string { return t.In(clock.IST).Format("15:04") }

func joinAnd(xs []string) string {
	if len(xs) < 2 {
		return strings.Join(xs, "")
	}
	return strings.Join(xs[:len(xs)-1], ", ") + " and " + xs[len(xs)-1]
}

// String is the outcome in words, without any part of an address.
func (t Target) String() string {
	switch t.Action {
	case engine.ActionReattempt:
		switch {
		case t.Date != "" && t.Slot != "":
			return sayDay(t.Date) + ", " + t.Slot
		case t.Date != "":
			return sayDay(t.Date)
		case t.Slot != "":
			return "delivery in the " + t.Slot
		}
		return "delivery"
	case engine.ActionRTO:
		return "a return to the brand"
	case engine.ActionAddressUpdate:
		return "a new delivery address"
	case engine.ActionPrepaid:
		return "online payment instead of cash"
	case engine.ActionOptOut:
		return "no more messages"
	}
	return "nothing"
}

// deskName is a console user as the report names them.
func deskName(by string) string { return strings.TrimPrefix(by, "ops:") + " (Dellivery desk)" }

// shiftWhy says why the day or time asked for could not be booked.
var shiftWhy = map[string]string{
	string(datewin.ProblemSunday):       "we do not deliver on Sundays",
	string(datewin.ProblemBeyondWindow): "the TMS takes bookings only for today and the next three days",
	string(datewin.ProblemBeforeToday):  "that day had already passed",
	string(datewin.ProblemSlotPassed):   "that time of day was already over",
	engine.ShiftOnlySlot:                "only one time of day was still open on that day",
}

// changeWhat names what a customer changed after the booking.
var changeWhat = map[string]string{
	TriggerDay: "the day", TriggerSlot: "the time of day", TriggerDayAndSlot: "the day and the time",
	TriggerToReturn: "from a delivery to a return", TriggerToDelivery: "from a return to a delivery", TriggerAddress: "the address",
}

var lostWhy = map[string]string{
	"outcome_unknown":   "the TMS did not answer our request in time",
	"response_mismatch": "the TMS answered with the reply to a different request",
	"unknown_error":     "the TMS's answer could not be read",
}

func whyLost(reason string) string {
	if w, ok := lostWhy[reason]; ok {
		return w
	}
	return "the TMS's answer did not reach us"
}

// refusalWhy explains the TMS's and the ledger's refusal codes.
var refusalWhy = map[string]string{
	tms.CodeBadDate:        "the TMS did not accept the day",
	tms.CodeBadSlot:        "the TMS did not accept the time of day",
	tms.CodeBadPincode:     "the TMS did not accept the pincode",
	tms.CodeNotServiceable: "we do not deliver to that pincode",
	tms.CodeOptedOut:       "the customer has opted out in the TMS",
	"TERMINAL":             "the shipment is already going back to the brand",
	"RECONCILE_EXPIRED":    "the TMS never showed the booking, and we stopped looking after 24 hours",
	TriggerGuard:           "our own safety checks stopped it",
}

func whyRefused(code string) string {
	if w, ok := refusalWhy[code]; ok {
		return w
	}
	return "the TMS refused it (" + code + ")"
}

// says is the doubt as a sentence about the customer's message.
func (d Doubt) says(read Target) string {
	switch d.Code {
	case TriggerSeveralDays:
		return fmt.Sprintf("Their message names more than one day: %s, and also %s. We took %s.", sayDay(read.Date), sayDays(d.Days), sayDay(read.Date))
	case TriggerSeveralSlots:
		return fmt.Sprintf("Their message names more than one time of day: %s, and also %s. We took %s.", read.Slot, joinAnd(d.Slots), read.Slot)
	case TriggerDayAsLimit:
		return fmt.Sprintf("Their message says %s. We took %s itself.", d.limitSays(read.Date), sayDay(read.Date))
	case TriggerAfterMidnight:
		return fmt.Sprintf("They wrote “%s” at %s. So soon after midnight that can mean %s or %s. We took %s.", d.Word, sayClock(d.Turn.At),
			sayDays(d.Days), sayDay(read.Date), sayDay(read.Date))
	}
	return ""
}

func (d Doubt) limitSays(iso string) string {
	switch d.Limit {
	case nlu.LimitAfter, nlu.LimitBefore:
		return d.Limit + " " + sayDay(iso)
	}
	return "any day except " + sayDay(iso)
}

// could is the doubt as the set of outcomes the words allow.
func (d Doubt) could(read Target) string {
	switch d.Code {
	case TriggerDayAsLimit:
		return d.limitSays(read.Date)
	case TriggerSeveralSlots:
		return sayDay(read.Date) + ", " + strings.Join(append([]string{read.Slot}, d.Slots...), " or ")
	}
	days := []string{sayDay(read.Date)}
	for _, x := range d.Days {
		days = append(days, sayDay(x))
	}
	return strings.Join(days, " or ")
}

// causeTitles is the cause in a few words.
var causeTitles = map[string]string{
	CauseNone:          "Booked as asked",
	CauseNothingBooked: "Nothing was booked",
	CauseWaiting:       "Not settled in the TMS yet",
	CauseNotWritten:    "The booking never reached the TMS",
	CauseTMSDiffers:    "The TMS shows something else than we booked",
	CauseMisread:       "We misread the customer's message",
	CauseChangedMind:   "The customer changed their mind after the booking",
	CauseChangedByOps:  "Booked by our desk, not by the customer's yes",
	CauseNotBookable:   "The day or time asked for could not be booked",
	CauseLostReply:     "Right booking, but the TMS's answer was lost",
	CauseCannotTell:    "The customer's message can be read in more than one way",
}

// triggerSays completes "Counted: conversations in which ...".
func triggerSays(cause, trigger string) string {
	switch cause {
	case CauseMisread, CauseCannotTell:
		s := map[string]string{
			TriggerSeveralDays:   "the customer's message named more than one day",
			TriggerSeveralSlots:  "the customer's message named more than one time of day",
			TriggerDayAsLimit:    "the customer named a day only as a limit (“after”, “before” or “except” that day)",
			TriggerAfterMidnight: fmt.Sprintf("the customer wrote a word like “tomorrow” between 00:00 and %02d:00", midnightUntil),
			TriggerDisputed:      "the customer said that the booking was wrong, although nothing in their own message points to another day",
			TriggerLLMReading:    "the day was read by the language model because our rules found none",
		}[trigger]
		return s
	case CauseChangedMind:
		return "the customer changed " + changeWhat[trigger] + " after the booking"
	case CauseNotBookable:
		return "the customer asked for something else and took our proposal because " + orText(shiftWhy[trigger], trigger)
	case CauseChangedByOps:
		return deskName(trigger) + " booked something the customer had not asked for in the chat"
	case CauseLostReply:
		return whyLost(trigger) + " and the booking was found by reading the shipment back"
	case CauseNotWritten:
		return "a confirmed booking did not reach the TMS because " + whyRefused(trigger)
	case CauseWaiting:
		if trigger == TriggerApproval {
			return "a confirmed booking is waiting for the desk's approval"
		}
		return "a confirmed booking is waiting for an answer from the TMS"
	}
	return ""
}

// outcomeSays adds what separates the cause from other conversations with the
// same trigger.
func outcomeSays(cause, trigger string) string {
	switch {
	case cause == CauseMisread:
		return ", and the day we took was later corrected or disputed"
	case cause == CauseCannotTell && trigger != TriggerDisputed && trigger != TriggerLLMReading:
		return ", they said yes to the day we took, and nobody has objected"
	}
	return ""
}

func orText(s, or string) string {
	if s == "" {
		return or
	}
	return s
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
