// Package datewin turns the relative dates the NLU extracts ("kal",
// "நாளை மறுநாள்", "Monday") into IST calendar dates and checks them against the
// reattempt window: today..today+MaxDays, never Sunday, and not a slot that
// is already over today.
//
// All calendar arithmetic happens in IST (clock.IST) no matter what zone the
// caller's time.Time carries: 2026-12-21T19:00Z is already 22 Dec in India.
// Dates are represented as time.Time at 00:00 IST.
//
// Validation never shifts a date silently. A Sunday, an out-of-window day or
// a passed slot comes back as a Problem with up to three nearest valid
// options. Propose names the one alternative the policy reads back to the
// customer, who still has to say yes to it.
package datewin

import (
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
	"github.com/Divanshu0212/acciojob/internal/clock"
)

// Slots in display order.
var Slots = []string{nlu.SlotMorning, nlu.SlotAfternoon, nlu.SlotEvening}

// Rules configure the window.
//
// SlotCutoff is the time of day (offset from IST midnight) after which a slot
// can no longer be booked for today. These are internal scheduling cut-offs so
// the courier run can still be planned; they are NOT delivery hours and must
// never be quoted to customers (the TMS does not define slot hours).
type Rules struct {
	MaxDays    int                      // window is today..today+MaxDays inclusive
	SlotCutoff map[string]time.Duration // slot → cut-off since 00:00 IST
}

// DefaultRules: 3-day window; morning bookable today until 12:00 IST,
// afternoon until 16:00, evening until 20:00.
func DefaultRules() Rules {
	return Rules{
		MaxDays: 3,
		SlotCutoff: map[string]time.Duration{
			nlu.SlotMorning:   12 * time.Hour,
			nlu.SlotAfternoon: 16 * time.Hour,
			nlu.SlotEvening:   20 * time.Hour,
		},
	}
}

// ProblemKind says why a date/slot is not acceptable.
type ProblemKind string

// Problem kinds.
const (
	ProblemSunday          ProblemKind = "sunday"
	ProblemBeforeToday     ProblemKind = "before_today"
	ProblemBeyondWindow    ProblemKind = "beyond_window"
	ProblemSlotUnsupported ProblemKind = "slot_unsupported"
	ProblemSlotPassed      ProblemKind = "slot_passed"
)

// Option is a bookable day.
type Option struct {
	Date    time.Time    `json:"date"`   // 00:00 IST
	Offset  int          `json:"offset"` // days from today (IST)
	Weekday time.Weekday `json:"weekday"`
	Slots   []string     `json:"slots"` // slots still bookable that day
}

// Problem describes an invalid date/slot and what to offer instead.
type Problem struct {
	Kind        ProblemKind `json:"kind"`
	Date        time.Time   `json:"date"`
	Slot        string      `json:"slot,omitempty"`
	Suggestions []Option    `json:"suggestions"` // at most 3, nearest first, never Sunday, within window
}

func (p *Problem) Error() string {
	return fmt.Sprintf("datewin: %s (%s %s)", p.Kind, p.Date.Format("2006-01-02"), p.Slot)
}

// ErrNoDate is returned by Resolve when the expression has neither an offset
// nor a weekday.
var ErrNoDate = errors.New("datewin: date expression has no offset or weekday")

// Today returns 00:00 IST of now's IST calendar day.
func Today(now time.Time) time.Time {
	n := now.In(clock.IST)
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, clock.IST)
}

// dayOf returns 00:00 IST of t's IST calendar day.
func dayOf(t time.Time) time.Time { return Today(t) }

// AddDays returns day + n calendar days, at 00:00 IST.
func AddDays(day time.Time, n int) time.Time {
	d := day.In(clock.IST)
	return time.Date(d.Year(), d.Month(), d.Day()+n, 0, 0, 0, 0, clock.IST)
}

// DaysBetween returns the number of IST calendar days from a to b.
func DaysBetween(a, b time.Time) int {
	a, b = a.In(clock.IST), b.In(clock.IST)
	ua := time.Date(a.Year(), a.Month(), a.Day(), 12, 0, 0, 0, time.UTC)
	ub := time.Date(b.Year(), b.Month(), b.Day(), 12, 0, 0, 0, time.UTC)
	return int(ub.Sub(ua).Hours() / 24)
}

// Resolve converts a relative date to a calendar date (00:00 IST).
//
//   - Offset: today (IST) + offset. "kal" at 00:30 IST is the calendar day
//     after the current IST day.
//   - Weekday: the next occurrence counting today, i.e. "Monday" said on a
//     Monday is today (0–6 days ahead). We prefer the nearer reading because
//     it is inside the window; the confirm-back always shows the explicit
//     date ("Mon, 21 Dec"), so a customer who meant next week corrects it.
func Resolve(expr nlu.DateExpr, now time.Time) (time.Time, error) {
	today := Today(now)
	switch {
	case expr.Offset != nil:
		return AddDays(today, *expr.Offset), nil
	case expr.Weekday != nil:
		d := (int(*expr.Weekday) - int(today.Weekday()) + 7) % 7
		return AddDays(today, d), nil
	}
	return time.Time{}, ErrNoDate
}

// SlotsAvailable returns the slots still bookable on day: all three for a
// future day, those before their cut-off for today, none for a past day.
func (r Rules) SlotsAvailable(day, now time.Time) []string {
	off := DaysBetween(Today(now), day)
	if off < 0 {
		return nil
	}
	if off > 0 {
		return append([]string(nil), Slots...)
	}
	since := now.In(clock.IST).Sub(Today(now))
	var out []string
	for _, s := range Slots {
		if since < r.cutoff(s) {
			out = append(out, s)
		}
	}
	return out
}

func (r Rules) cutoff(slot string) time.Duration {
	if c, ok := r.SlotCutoff[slot]; ok {
		return c
	}
	return DefaultRules().SlotCutoff[slot]
}

// ValidDays lists bookable days in today..today+MaxDays: no Sundays, and today
// only while at least one slot is still open.
func (r Rules) ValidDays(now time.Time) []Option {
	today := Today(now)
	var out []Option
	for i := 0; i <= r.MaxDays; i++ {
		d := AddDays(today, i)
		if d.Weekday() == time.Sunday {
			continue
		}
		slots := r.SlotsAvailable(d, now)
		if len(slots) == 0 {
			continue
		}
		out = append(out, Option{Date: d, Offset: i, Weekday: d.Weekday(), Slots: slots})
	}
	return out
}

// ValidDays is DefaultRules with a window of n days (today..today+n): the
// options for day chips.
func ValidDays(now time.Time, n int) []Option {
	r := DefaultRules()
	r.MaxDays = n
	return r.ValidDays(now)
}

// Validate checks a resolved date and slot. slot may be "" to validate the
// day alone. It returns nil when the booking is acceptable.
//
// Checks, in order: before_today, beyond_window, sunday, slot_unsupported
// (anything but morning/afternoon/evening), slot_passed (today and the slot's
// cut-off is over; with slot "" today counts as passed when no slot is left).
func Validate(date time.Time, slot string, now time.Time, r Rules) *Problem {
	r = r.withDefaults()
	day := dayOf(date)
	off := DaysBetween(Today(now), day)
	p := &Problem{Date: day, Slot: slot}
	switch {
	case off < 0:
		p.Kind = ProblemBeforeToday
	case off > r.MaxDays:
		p.Kind = ProblemBeyondWindow
	case day.Weekday() == time.Sunday:
		p.Kind = ProblemSunday
	case slot != "" && !isSlot(slot):
		p.Kind = ProblemSlotUnsupported
	case off == 0 && slot != "" && !contains(r.SlotsAvailable(day, now), slot):
		p.Kind = ProblemSlotPassed
	case off == 0 && slot == "" && len(r.SlotsAvailable(day, now)) == 0:
		p.Kind = ProblemSlotPassed
	default:
		return nil
	}
	p.Suggestions = r.suggest(day, now)
	return p
}

func (r Rules) withDefaults() Rules {
	if r.MaxDays <= 0 {
		r.MaxDays = DefaultRules().MaxDays
	}
	return r
}

// Choice is a bookable day and slot. Slot is "" when the customer has not
// named one: the day stands and only the slot is left to ask.
type Choice struct {
	Date time.Time // 00:00 IST
	Slot string
}

// Propose returns the one sensible bookable alternative to a problem, for the
// policy to read back to the customer (never to apply silently):
//
//   - sunday: the next valid day in the window, else the nearest valid day
//     before it; same slot
//   - beyond_window: the last valid day; same slot
//   - before_today: the earliest valid day; same slot
//   - slot_passed: the next slot still open today, else the same slot on the
//     next valid day (with no slot named: the next valid day)
//
// ok is false when no such alternative exists (an unsupported slot, or no day
// in the window has the slot open): the policy lists what is left instead.
func (r Rules) Propose(p *Problem, now time.Time) (c Choice, ok bool) {
	r = r.withDefaults()
	if p.Kind == ProblemSlotPassed && p.Slot != "" {
		if s := laterSlot(r.SlotsAvailable(p.Date, now), p.Slot); s != "" {
			return Choice{Date: p.Date, Slot: s}, true
		}
	}
	var opts []Option
	for _, o := range r.ValidDays(now) {
		if p.Slot == "" || contains(o.Slots, p.Slot) {
			opts = append(opts, o)
		}
	}
	if len(opts) == 0 {
		return Choice{}, false
	}
	pick := opts[len(opts)-1]
	switch p.Kind {
	case ProblemBeyondWindow:
	case ProblemBeforeToday:
		pick = opts[0]
	case ProblemSunday, ProblemSlotPassed:
		req := DaysBetween(Today(now), p.Date)
		for _, o := range opts {
			if o.Offset > req {
				pick = o
				break
			}
		}
	default:
		return Choice{}, false
	}
	return Choice{Date: pick.Date, Slot: p.Slot}, true
}

// laterSlot is the first open slot after the asked one in the day ("" if none).
func laterSlot(open []string, asked string) string {
	after := false
	for _, s := range Slots {
		if after && contains(open, s) {
			return s
		}
		after = after || s == asked
	}
	return ""
}

// suggest returns up to three valid days nearest to the requested day
// (ties: earlier first).
func (r Rules) suggest(day, now time.Time) []Option {
	opts := r.ValidDays(now)
	req := DaysBetween(Today(now), day)
	sort.SliceStable(opts, func(i, j int) bool {
		di, dj := abs(opts[i].Offset-req), abs(opts[j].Offset-req)
		if di != dj {
			return di < dj
		}
		return opts[i].Offset < opts[j].Offset
	})
	if len(opts) > 3 {
		opts = opts[:3]
	}
	return opts
}

func isSlot(s string) bool { return contains(Slots, s) }

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
