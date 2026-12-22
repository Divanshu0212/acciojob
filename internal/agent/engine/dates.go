package engine

import (
	"fmt"
	"time"

	"github.com/Divanshu0212/acciojob/internal/agent/datewin"
	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
	"github.com/Divanshu0212/acciojob/internal/agent/templates"
	"github.com/Divanshu0212/acciojob/internal/store"
)

// DateShift records that the day or slot the customer asked for could not be
// booked and the agent offered another one. It stays with the proposal, so
// the timeline shows what was asked next to what was confirmed.
type DateShift struct {
	Reason        string `json:"reason"` // a datewin.ProblemKind, or ShiftOnlySlot
	RequestedDate string `json:"requested_date"`
	RequestedSlot string `json:"requested_slot,omitempty"`
}

// ShiftOnlySlot: the day asked for has a single open slot left and the
// customer named none.
const ShiftOnlySlot = "only_slot"

// shiftText is how a reply explains an unbookable day or slot: with the slot
// known it reads the alternative back, without it it asks for the slot only.
type shiftText struct{ propose, askSlot templates.ID }

var shiftTexts = map[datewin.ProblemKind]shiftText{
	datewin.ProblemSunday:       {templates.ProposeSunday, templates.AskSlotSunday},
	datewin.ProblemBeyondWindow: {templates.ProposeLastDay, templates.AskSlotLastDay},
	datewin.ProblemBeforeToday:  {templates.ProposeDayOver, templates.AskSlotDayOver},
	datewin.ProblemSlotPassed:   {templates.ProposeSlotOver, templates.AskSlotTodayOver},
}

func isoDate(d time.Time) string {
	if d.IsZero() {
		return ""
	}
	return d.Format("2006-01-02")
}

func (t *turn) resolveDate(d *nlu.DateExpr) (time.Time, bool) {
	if d == nil {
		return time.Time{}, false
	}
	if d.Latest {
		// "the latest you can do": the last valid day of the window. It is
		// read back in the confirm-back like any other day.
		valid := t.e.rules.ValidDays(t.now)
		if len(valid) == 0 {
			return time.Time{}, false
		}
		return valid[len(valid)-1].Date, true
	}
	v, err := datewin.Resolve(*d, t.now)
	if err != nil {
		return time.Time{}, false
	}
	return v, true
}

// takeDate keeps the day a message names. A day other than the one on the
// table ends an earlier shift, and the slot goes back to what the customer
// asked for: "today morning" → "evening today?" → "no, tomorrow" is tomorrow
// morning.
func (t *turn) takeDate(in nlu.Result) {
	d, ok := t.resolveDate(in.Date)
	if !ok || isoDate(d) == t.slots.Date {
		return
	}
	if s := t.slots.Shift; s != nil {
		t.slots.Slot, t.slots.Shift = s.RequestedSlot, nil
	}
	t.slots.Date = isoDate(d)
}

// takeSlot keeps the slot a message names.
func (t *turn) takeSlot(slot string) {
	t.slots.Slot = slot
	if s := t.slots.Shift; s != nil {
		t.slots.Shift = &DateShift{Reason: s.Reason, RequestedDate: s.RequestedDate, RequestedSlot: slot}
		if s.RequestedDate == t.slots.Date {
			t.slots.Shift = nil // the day asked for, in a slot they chose
		}
	}
}

// dateOrSlotKnown: the customer already gave a day or a slot for a delivery
// that is not booked yet.
func (t *turn) dateOrSlotKnown() bool {
	return !contains(t.slots.Written, ActionReattempt) && (t.slots.Date != "" || t.slots.Slot != "")
}

// resumeDelivery goes back to the delivery day and slot after another topic
// (a declined return or online payment): what is known stays, only the rest
// is asked.
func (t *turn) resumeDelivery() {
	if contains(t.slots.Written, ActionReattempt) { // the day and slot we hold are booked already
		t.askDateSlot()
		return
	}
	t.dateFlow(nlu.Result{})
}

// missingDateSlot asks for the day and slot, or for the one that is missing.
func (t *turn) missingDateSlot() reply {
	lang := t.lang()
	day := Proposal{Date: t.slots.Date}.DateTime()
	dayKnown := !day.IsZero() && datewin.Validate(day, "", t.now, t.e.rules) == nil
	switch {
	case dayKnown && t.slots.Slot == "":
		open := t.e.rules.SlotsAvailable(day, t.now)
		return reply{id: templates.AskSlot, vars: templates.Vars{Date: day, SlotOptions: open}, chips: slotChips(lang, open)}
	case !dayKnown && t.slots.Slot != "":
		if days, cs := dayChips(t.e.rules, t.now, lang, t.slots.Slot); len(days) > 0 {
			return reply{id: templates.AskDate, vars: templates.Vars{Options: days}, chips: cs}
		}
	}
	days, cs := dayChips(t.e.rules, t.now, lang, "")
	return reply{id: templates.AskDateSlot, vars: templates.Vars{Options: days}, chips: cs}
}

func (t *turn) askDateSlot() {
	t.say(t.missingDateSlot())
	t.collect(nlu.ExpectDateSlot, DecisionAsk)
}

// dateFlow collects and validates a re-attempt date + slot, then confirms.
// It never shifts a date silently: for an unbookable day or slot the one
// sensible alternative is read back, and only the customer's yes books it.
func (t *turn) dateFlow(in nlu.Result) {
	if !t.brand.Allows(ActionReattempt) {
		t.handoff("action_not_allowed", templates.HandoffHuman)
		return
	}
	t.takeDate(in)
	unsupported := in.Slot != nil && *in.Slot == nlu.SlotUnsupported
	switch {
	case unsupported:
		t.check("slot", false, "unsupported time of day")
		t.slots.Slot = ""
	case in.Slot != nil:
		t.takeSlot(*in.Slot)
	}
	var day time.Time
	var open []string
	if t.slots.Date != "" {
		day = Proposal{Date: t.slots.Date}.DateTime()
		if p := datewin.Validate(day, t.slots.Slot, t.now, t.e.rules); p != nil {
			t.check("date_window", false, fmt.Sprintf("%s %s %s", p.Kind, t.slots.Date, t.slots.Slot))
			t.dateProblem(p)
			return
		}
		t.check("date_window", true, t.slots.Date)
		open = t.e.rules.SlotsAvailable(day, t.now)
	}
	switch {
	case t.slots.Date != "" && t.slots.Slot != "":
		t.confirmDate(templates.ReattemptConfirm, chips(t.lang(), "yes"))
	case len(open) == 1:
		if t.slots.Shift == nil {
			t.slots.Shift = &DateShift{Reason: ShiftOnlySlot, RequestedDate: t.slots.Date}
		}
		t.slots.Slot = open[0]
		t.confirmDate(templates.ProposeOnlySlot, t.proposalChips())
	case unsupported:
		slots := open
		if len(slots) == 0 {
			slots = datewin.Slots
		}
		t.say(reply{id: templates.SlotUnsupported, vars: templates.Vars{Date: day, SlotOptions: slots}, chips: slotChips(t.lang(), slots)})
		t.collect(nlu.ExpectDateSlot, DecisionAsk)
	default:
		t.askDateSlot()
	}
}

// confirmDate reads the collected day and slot back with template id.
func (t *turn) confirmDate(id templates.ID, cs []store.Chip) {
	p := Proposal{Action: ActionReattempt, Date: t.slots.Date, Slot: t.slots.Slot, Shift: t.slots.Shift}
	t.traceShift()
	// An alternative ("not on Sunday, Monday?") is agreed first; the address
	// question then follows the yes (onConfirming).
	if id == templates.ReattemptConfirm && t.askAddressFirst(p) {
		return
	}
	t.propose(p, reply{id: id, vars: templates.Vars{Date: p.DateTime(), Slot: p.Slot}, chips: cs})
}

// dateProblem answers an unbookable day or slot with the one alternative
// (datewin.Rules.Propose). The options are listed instead when there is no
// such alternative, or when the customer insists on the same day and slot
// after the offer ("no, Sunday only").
func (t *turn) dateProblem(p *datewin.Problem) {
	c, ok := t.e.rules.Propose(p, t.now)
	insists := t.declined != nil && t.declined.RequestedDate == isoDate(p.Date) && t.declined.RequestedSlot == p.Slot
	if !ok || insists {
		t.listDays(p)
		return
	}
	t.slots.Shift = &DateShift{Reason: string(p.Kind), RequestedDate: isoDate(p.Date), RequestedSlot: p.Slot}
	t.slots.Date, t.slots.Slot = isoDate(c.Date), c.Slot
	open := t.e.rules.SlotsAvailable(c.Date, t.now)
	if c.Slot == "" && len(open) == 1 {
		t.slots.Slot = open[0]
	}
	if t.slots.Slot != "" {
		t.confirmDate(shiftTexts[p.Kind].propose, t.proposalChips())
		return
	}
	t.traceShift()
	t.say(reply{id: shiftTexts[p.Kind].askSlot, vars: templates.Vars{Date: c.Date, SlotOptions: open}, chips: slotChips(t.lang(), open)})
	t.collect(nlu.ExpectDateSlot, DecisionAsk)
}

// proposalChips: yes, then the alternatives to the proposed day and slot.
func (t *turn) proposalChips() []store.Chip {
	lang, s := t.lang(), t.slots.Shift
	out := chips(lang, "yes")
	if s.RequestedDate == t.slots.Date { // same day, another slot
		for _, slot := range t.e.rules.SlotsAvailable(Proposal{Date: t.slots.Date}.DateTime(), t.now) {
			if slot != t.slots.Slot {
				out = append(out, slotChips(lang, []string{slot})...)
			}
		}
	}
	days, cs := dayChips(t.e.rules, t.now, lang, s.RequestedSlot)
	for i, d := range days {
		if isoDate(d) != t.slots.Date {
			out = append(out, cs[i])
		}
	}
	if s.Reason == string(datewin.ProblemBeyondWindow) { // a later date needs the team
		out = append(out, chips(lang, "human")...)
	}
	return out
}

// traceShift records the requested and the offered day in the Decision Trace.
func (t *turn) traceShift() {
	s := t.slots.Shift
	if s == nil || t.trace == nil {
		return
	}
	t.trace.DateProposal = &TraceDateProposal{Reason: s.Reason, RequestedDate: s.RequestedDate, RequestedSlot: s.RequestedSlot,
		ProposedDate: t.slots.Date, ProposedSlot: t.slots.Slot}
	t.check("date_proposed", true, fmt.Sprintf("%s: asked %s %s, offered %s %s", s.Reason,
		orStr(s.RequestedDate, "-"), orStr(s.RequestedSlot, "(no slot)"), t.slots.Date, orStr(t.slots.Slot, "(slot asked)")))
}

// listDays says why the day or slot is not possible and lists the options.
func (t *turn) listDays(p *datewin.Problem) {
	lang := t.lang()
	opts := optionDays(p.Suggestions)
	cs := dateChips(opts, lang)
	switch p.Kind {
	case datewin.ProblemSunday:
		t.slots.Date, t.slots.Shift = "", nil
		t.say(reply{id: templates.DateSunday, vars: templates.Vars{Options: opts}, chips: cs})
	case datewin.ProblemSlotPassed:
		t.slots.clearDate()
		if p.Slot == "" {
			// today is over: the options are other days
			t.say(reply{id: templates.AskDate, vars: templates.Vars{Options: opts}, chips: cs})
		} else {
			t.say(reply{id: templates.SlotPassed, vars: templates.Vars{Slot: p.Slot, Options: opts}, chips: cs})
		}
	default: // before today / beyond the window
		t.slots.Date, t.slots.Shift = "", nil
		valid := t.e.rules.ValidDays(t.now)
		var maxDay time.Time
		if len(valid) > 0 {
			maxDay = valid[len(valid)-1].Date
		}
		days := optionDays(valid)
		t.say(reply{id: templates.DateOutOfWindow, vars: templates.Vars{MaxDay: maxDay, Options: days}, chips: dateChips(days, lang)})
	}
	t.collect(nlu.ExpectDateSlot, DecisionAsk)
}
