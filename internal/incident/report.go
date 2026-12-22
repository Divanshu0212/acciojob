package incident

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Divanshu0212/acciojob/internal/agent/datewin"
	"github.com/Divanshu0212/acciojob/internal/agent/engine"
	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
	"github.com/Divanshu0212/acciojob/internal/store"
)

// Report is GET /api/ops/conversations/{id}/incident. It holds no customer
// name, phone or address: the lead may forward it to the brand.
type Report struct {
	ConversationID string    `json:"conversation_id"`
	AWB            string    `json:"awb"`
	Brand          string    `json:"brand"`
	GeneratedAt    time.Time `json:"generated_at"`

	Verdict  string `json:"verdict"`  // Verdict*
	Headline string `json:"headline"` // what went wrong and whether it is fixed
	Summary  string `json:"summary"`

	Steps    []Step    `json:"steps"`    // oldest first
	Mismatch *Mismatch `json:"mismatch"` // the customer said yes to something else than they asked for

	Cause     Cause    `json:"cause"`
	Others    Others   `json:"others"`
	Next      Next     `json:"next"`
	TMS       TMSCheck `json:"tms"`
	ShareText string   `json:"share_text"` // the report as plain text for an email
}

// Step kinds.
const (
	StepAsked      = "asked"
	StepUnderstood = "understood"
	StepReadBack   = "read_back"
	StepAnswered   = "answered"
	StepWritten    = "written"
	StepObjected   = "objected"
)

// Step is one thing that was said or done.
type Step struct {
	Kind   string    `json:"kind"`
	At     time.Time `json:"at"`
	Who    string    `json:"who"` // Customer | Agent | <user> (Dellivery desk)
	Title  string    `json:"title"`
	Value  string    `json:"value,omitempty"`  // the outcome in plain English
	Quote  string    `json:"quote,omitempty"`  // exact words, personal data hidden
	Hidden string    `json:"hidden,omitempty"` // why there is no quote
	Note   string    `json:"note,omitempty"`
	Wrong  bool      `json:"wrong"` // where it departs from what the customer asked for
}

// Mismatch is a yes to a read-back that did not match the request.
type Mismatch struct {
	Asked     string `json:"asked"`
	Unclear   bool   `json:"unclear"` // Asked lists what the message could mean, not what is known
	Confirmed string `json:"confirmed"`
	Text      string `json:"text"`
}

// Evidence is one stored fact behind the cause.
type Evidence struct {
	At   *time.Time `json:"at"`
	Text string     `json:"text"`
}

// Cause is why it happened.
type Cause struct {
	Code     string     `json:"code"`    // Cause*
	Trigger  string     `json:"trigger"` // Trigger*, a TMS error code, a console user or ""
	Title    string     `json:"title"`
	Evidence []Evidence `json:"evidence"`
	Also     []string   `json:"also"` // true as well, but not the cause
}

// Day is a bookable delivery day.
type Day struct {
	Date  string   `json:"date"`
	Slots []string `json:"slots"`
}

// Next actions.
const (
	NextNone       = "none"
	NextReschedule = "reschedule" // take over and book SuggestedDate
	NextAsk        = "ask"        // ask the customer, then book
	NextApprove    = "approve"
	NextWait       = "wait"
	NextTMS        = "tms" // sort it out in the TMS first
)

// Next is what to do now.
type Next struct {
	Action        string `json:"action"`
	Text          string `json:"text"`
	CanReschedule bool   `json:"can_reschedule"` // the console can still book another day
	ValidDays     []Day  `json:"valid_days"`
	SuggestedDate string `json:"suggested_date,omitempty"`
	SuggestedSlot string `json:"suggested_slot,omitempty"`
	Engineering   string `json:"engineering"` // follow-up for the team that runs the agent
	open          string // what is still open, worded for the brand
	MessageID     string `json:"message_id,omitempty"`
}

// TMSCheck compares the current booking with the TMS.
type TMSCheck struct {
	State  string     `json:"state"` // same | differs | moved_on | not_read | no_answer | not_needed
	ReadAt *time.Time `json:"read_at"`
	Text   string     `json:"text"`
}

// input is everything one report is written from.
type input struct {
	h        *history
	f        finding
	messages []store.IncidentMessage
	redact   redactor
	opt      Options
	others   Others
}

func (in *input) booked() *Booking { // what holds now
	if in.f.Later != nil {
		return in.f.Later
	}
	return in.f.Booking
}

func write(in *input) Report {
	c := in.h.conv
	r := Report{ConversationID: c.ID, AWB: c.AWB, Brand: c.Brand, GeneratedAt: in.opt.Now.UTC(), Verdict: in.f.Verdict, Others: in.others}
	r.Headline, r.Summary = in.headline()
	r.Steps = in.steps()
	r.Mismatch = in.mismatch()
	r.Cause = Cause{Code: in.f.Cause, Trigger: in.f.Trigger, Title: in.title(), Evidence: in.evidence(), Also: in.also()}
	r.TMS = in.tms()
	r.Next = in.next()
	r.ShareText = share(r)
	return r
}

// ---- 1. what went wrong, is it fixed ---------------------------------------------

func (in *input) headline() (head, sum string) {
	f, b, now := in.f, in.f.Booking, in.booked()
	switch f.Cause {
	case CauseNothingBooked:
		return "Nothing went wrong with a booking: nothing is booked in this conversation.", in.whyNothing()
	case CauseWaiting:
		if f.Trigger == TriggerApproval {
			return "The booking is not in the TMS yet: it waits for our desk's approval.",
				fmt.Sprintf("The customer said yes to %s at %s.", b.Target, sayTime(b.At))
		}
		return "We do not know yet whether the booking reached the TMS.",
			fmt.Sprintf("%s was confirmed at %s, but %s. We keep checking the shipment until we know.", capital(b.Target.String()), sayTime(b.At), whyLost(b.Lost))
	case CauseNotWritten:
		s := fmt.Sprintf("%s was confirmed at %s, but %s.", capital(b.Target.String()), sayTime(b.At), whyRefused(f.Trigger))
		if p := in.standing(); p != nil {
			s += fmt.Sprintf(" The earlier booking, %s, still stands.", p.Target)
		}
		return "Not fixed yet: what was confirmed never got booked.", s
	case CauseTMSDiffers:
		return "Not fixed yet: the TMS does not show what we booked.",
			fmt.Sprintf("We booked %s, and the TMS accepted it. When we read the shipment at %s, it showed %s.", b.Target, sayClock(in.opt.TMS.ReadAt), in.shows())
	case CauseNone:
		if now.byOps() {
			return "Nothing went wrong, as far as our records show.", fmt.Sprintf("The customer asked for %s in the chat, and %s booked it.", now.Target, deskName(now.By))
		}
		return "Nothing went wrong, as far as our records show.",
			fmt.Sprintf("The customer asked for %s, said yes when we read it back, and that is what we wrote to the TMS.", b.asked())
	case CauseLostReply:
		return "Nothing went wrong with the booking: it is what the customer asked for.",
			fmt.Sprintf("%s after we sent %s. We read the shipment back before doing anything else and found our booking there.", capital(whyLost(f.Trigger)), b.Target)
	case CauseNotBookable:
		return "No mistake: the customer agreed to something else than they first asked for.",
			fmt.Sprintf("They asked for %s. Because %s, we offered %s, and they said yes.", b.asked(), shiftWhy[f.Trigger], b.Target)
	case CauseChangedByOps:
		if f.Later != f.Booking {
			return "Our desk changed the booking after the customer had confirmed it.",
				fmt.Sprintf("The customer confirmed %s. %s then booked %s. Nothing in the chat shows that the customer asked for that.", b.Target, deskName(now.By), now.Target)
		}
		return "Our desk made this booking. The customer did not confirm it in the chat.",
			fmt.Sprintf("%s booked %s at %s.", deskName(now.By), now.Target, sayTime(now.At))
	case CauseChangedMind:
		if f.Verdict == VerdictOK {
			return "No mistake: the customer changed their mind, and the new request is booked.",
				fmt.Sprintf("They first confirmed %s. Later they asked for %s. Booked now: %s.", b.Target, f.Want, now.Target)
		}
		return "Not fixed yet: the customer now wants something else than what is booked.",
			fmt.Sprintf("They confirmed %s, and that is booked. Later they asked for %s.", b.Target, f.Want)
	case CauseMisread:
		wrong := "the wrong day"
		if f.Trigger == TriggerSeveralSlots {
			wrong = "the wrong time of day"
		}
		said := fmt.Sprintf("We misread the customer's message, read %s back to them, and they said yes to it.", b.Target)
		if f.Verdict == VerdictFixed {
			return fmt.Sprintf("We booked %s. It is fixed: %s is booked now.", wrong, now.Target), said
		}
		if f.Want.empty() {
			return fmt.Sprintf("We probably booked %s, and it is not fixed yet.", wrong), said + " They have since told us that the booking is wrong."
		}
		return fmt.Sprintf("We booked %s, and it is not fixed yet.", wrong), said + fmt.Sprintf(" They want %s.", f.Want)
	}
	// cannot tell
	switch {
	case f.Verdict == VerdictFixed:
		return fmt.Sprintf("The booking was changed to %s. We cannot tell from our records who made the first mistake.", now.Target),
			fmt.Sprintf("The customer had said yes to %s.", b.Target)
	case f.Verdict == VerdictOpen && f.Want.empty():
		return "The customer says the booking is wrong, and it is not fixed yet. We cannot tell from our records who made the mistake.",
			fmt.Sprintf("They had said yes to %s. They have not said what they want instead.", b.Target)
	case f.Verdict == VerdictOpen:
		return fmt.Sprintf("The customer wants %s, and it is not booked yet. We cannot tell from our records who made the mistake.", f.Want),
			fmt.Sprintf("They had said yes to %s.", b.Target)
	}
	return "We cannot tell from our records whether the booking is what the customer meant.",
		fmt.Sprintf("Their message can be read in more than one way. We read back %s, they said yes, and nobody has objected in the chat since.", b.Target)
}

func (in *input) title() string {
	f := in.f
	switch {
	case f.Cause == CauseMisread && f.Want.empty() && f.Later == nil:
		return "We probably misread the customer's message" // they object, but have not named the right day
	case f.Cause == CauseCannotTell && f.Trigger == TriggerDisputed:
		return "The customer says it is wrong, but nothing in their message points to another day"
	case f.Cause == CauseCannotTell && f.Trigger == TriggerLLMReading:
		return "Only the language model could read the day in their message, so we cannot check the reading"
	}
	return causeTitles[f.Cause]
}

func (in *input) whyNothing() string {
	h := in.h
	switch {
	case h.optedOut():
		return "The customer opted out of messages before anything was confirmed."
	case len(h.turns) == 0:
		return "The customer has not replied."
	case h.turns[len(h.turns)-1].Proposal != nil:
		return fmt.Sprintf("We read back %s, and the customer has not answered yet.", h.turns[len(h.turns)-1].Proposal.Target)
	case h.handoff != "":
		return "The conversation was passed to our desk before anything was confirmed."
	}
	return "The customer has replied, but nothing was confirmed."
}

// standing is an earlier booking that still holds when the last one failed.
func (in *input) standing() *Booking {
	var out *Booking
	for _, b := range in.h.about(in.f.Booking.Target.Action) {
		if b.landed() {
			out = b
		}
	}
	return out
}

func capital(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// ---- 2. what was said and done -------------------------------------------------------

type stepList struct {
	in   *input
	out  []Step
	seen map[*Turn]bool
}

func (in *input) steps() []Step {
	l := &stepList{in: in, seen: map[*Turn]bool{}}
	f := in.f
	if f.Booking == nil {
		if n := len(in.h.turns); n > 0 {
			t := in.h.turns[n-1]
			if t.Proposal != nil {
				l.readBack(t.Proposal)
			} else {
				l.said(t, StepAsked, "The customer's last message", "")
			}
		}
		return l.done()
	}
	l.booking(f.Booking)
	if f.Dispute != nil {
		value := ""
		if f.WantIn == f.Dispute {
			value = "wants " + f.Want.String()
		}
		l.said(f.Dispute, StepObjected, "The customer said the booking is wrong", value)
		if in.unanswered(f.Dispute) {
			s := &l.out[len(l.out)-1]
			s.Note, s.Wrong = "Nobody has replied to this message.", true
		}
	}
	if f.WantIn != nil {
		l.said(f.WantIn, StepAsked, "The customer asked for a change", f.Want.String())
	}
	if f.Later != nil && f.Later != f.Booking {
		l.booking(f.Later)
	}
	return l.done()
}

func (l *stepList) done() []Step {
	if l.out == nil {
		return []Step{}
	}
	for i := range l.out {
		l.out[i].At = l.out[i].At.UTC()
	}
	// Steps are added in the order they happened; equal times keep it.
	slices.SortStableFunc(l.out, func(a, b Step) int { return a.At.Compare(b.At) })
	return l.out
}

// said adds a customer message once.
func (l *stepList) said(t *Turn, kind, title, value string) {
	if t == nil || l.seen[t] {
		return
	}
	l.seen[t] = true
	s := Step{Kind: kind, At: t.At, Who: "Customer", Title: title, Value: value}
	if t.HasAddress {
		s.Hidden = "The message contains the customer's address, so it is not shown here."
	} else {
		s.Quote = l.in.redact.quote(t.Masked)
	}
	l.out = append(l.out, s)
}

func (l *stepList) readBack(p *Proposal) {
	in, f := l.in, l.in.f
	misread := f.Cause == CauseMisread && f.Booking != nil && f.Booking.Proposal == p
	day, slot := in.h.asks(p)
	l.said(day, StepAsked, "The customer asked", "")
	l.said(slot, StepAsked, "The customer added", "")
	at := p.Turn.At
	msg := in.reply(p.Turn)
	if msg != nil {
		at = msg.At
	}
	u := Step{Kind: StepUnderstood, At: at, Who: "Agent", Title: "We understood", Value: p.Asked.String(), Wrong: misread}
	rb := Step{Kind: StepReadBack, At: at, Who: "Agent", Title: "We read back", Value: p.Target.String(), Wrong: misread || p.Asked != p.Target}
	if p.Shift != "" && p.Asked != p.Target {
		rb.Note = "Not what they asked for: " + shiftWhy[p.Shift] + "."
	}
	switch {
	case p.Target.Action == engine.ActionAddressUpdate:
		rb.Hidden = "The message repeats the customer's address, so it is not shown here."
	case msg != nil:
		rb.Quote = in.redact.quote(msg.MaskedText)
	}
	l.out = append(l.out, u, rb)
}

func (l *stepList) booking(b *Booking) {
	if b.Proposal != nil {
		l.readBack(b.Proposal)
	}
	if b.Yes != nil {
		l.said(b.Yes, StepAnswered, "The customer answered", "")
	}
	s := Step{Kind: StepWritten, At: b.At, Who: "Agent", Title: "We wrote to the TMS", Value: b.Target.String()}
	if b.byOps() {
		s.Who, s.Title = deskName(b.By), "The desk wrote to the TMS"
	}
	if b.ApprovedBy != "" {
		s.Note = "Approved by " + deskName(b.ApprovedBy) + ". "
	}
	switch {
	case b.AwaitingApproval:
		s.Title, s.Note = "Not written yet", "It waits for the desk's approval."
	case b.Write == nil:
		s.Title, s.Note, s.Wrong = "Nothing was written", capital(whyRefused(TriggerGuard))+".", true
	case b.landed():
		s.At = b.Write.CreatedAt
		s.Note += "The TMS accepted it."
		if b.Lost != "" {
			s.Note = capital(whyLost(b.Lost)) + ". We read the shipment back and found the booking there."
		}
	case b.unsettled():
		s.At = b.Write.CreatedAt
		s.Note += "No answer yet. We are checking the shipment."
	default:
		s.At, s.Wrong = b.Write.CreatedAt, true
		s.Note += "Not booked: " + whyRefused(failureCode(b.Write.LastError)) + "."
	}
	l.out = append(l.out, s)
}

// reply is the agent message that read the outcome back in turn t.
func (in *input) reply(t *Turn) *store.IncidentMessage {
	var out *store.IncidentMessage
	for i := range in.messages {
		if m := &in.messages[i]; m.InReplyTo == t.MessageID && m.Sender == store.SenderAgent {
			out = m // a refusal of a discount may come first; the read-back is last
		}
	}
	return out
}

// unanswered reports whether nothing was sent to the customer after t and
// before their next message.
func (in *input) unanswered(t *Turn) bool {
	found := false
	for _, m := range in.messages {
		switch {
		case m.ID == t.MessageID:
			found = true
		case found:
			return m.Direction == store.DirectionIn
		}
	}
	return found
}

func (in *input) mismatch() *Mismatch {
	f, b := in.f, in.f.Booking
	if b == nil || b.Proposal == nil {
		return nil
	}
	read, m := b.Proposal.Asked, &Mismatch{Confirmed: b.Target.String()}
	switch {
	case f.Cause == CauseMisread && !f.Want.empty():
		m.Asked = f.Want.String()
		m.Text = "The customer said yes to a read-back that did not match what they had asked for."
	case f.Cause == CauseMisread && f.Later != nil:
		m.Asked = f.Later.Target.String()
		m.Text = "The customer said yes to a read-back that did not match what they had asked for."
	case f.Doubt != nil:
		m.Asked, m.Unclear = f.Doubt.could(read), true
		m.Text = "The customer said yes to one of the ways their message can be read."
	case b.Proposal.Shift != "" && read != b.Target:
		m.Asked = read.String()
		m.Text = "The customer said yes to something else than they had asked for. The read-back told them why: " + shiftWhy[b.Proposal.Shift] + "."
	default:
		return nil
	}
	return m
}

// ---- 3. why ----------------------------------------------------------------------------

type evidenceList []Evidence

func (l *evidenceList) add(at time.Time, text string) {
	at = at.UTC()
	*l = append(*l, Evidence{At: &at, Text: text})
}

func (in *input) evidence() []Evidence {
	f, b, l := in.f, in.f.Booking, evidenceList{}
	if b == nil {
		return []Evidence{}
	}
	yes := func() {
		if b.Yes != nil {
			l.add(b.Yes.At, fmt.Sprintf("They said yes to %s.", b.Target))
		}
	}
	later := func() {
		if f.WantIn != nil && !f.Want.empty() {
			l.add(f.WantIn.At, fmt.Sprintf("They asked for %s.", f.Want))
		}
		if f.Dispute != nil && f.Dispute != f.WantIn {
			l.add(f.Dispute.At, "They told us that the booking is wrong.")
		}
		if f.Later != nil && f.Later != b {
			who := "The customer confirmed"
			if f.Later.byOps() {
				who = deskName(f.Later.By) + " booked"
			}
			l.add(f.Later.At, fmt.Sprintf("%s %s.", who, f.Later.Target))
		}
	}
	day, _ := in.h.asks(b.Proposal)
	switch f.Cause {
	case CauseNone, CauseNotBookable, CauseChangedMind:
		if day != nil {
			l.add(day.At, fmt.Sprintf("They asked for %s.%s", b.asked(), in.onlyDay(b, day)))
		}
		if f.Cause == CauseNotBookable && b.Proposal != nil && b.Proposal.Turn != nil {
			l.add(b.Proposal.Turn.At, fmt.Sprintf("%s, so the agent offered %s.", capital(shiftWhy[f.Trigger]), b.Target))
		}
		if f.Cause != CauseChangedMind {
			yes()
		}
		later()
	case CauseMisread, CauseCannotTell:
		switch {
		case f.Doubt != nil:
			l.add(f.Doubt.Turn.At, f.Doubt.says(b.asked()))
		case f.Trigger == TriggerLLMReading && day != nil:
			l.add(day.At, fmt.Sprintf("Our rules found no day in their message. The language model read it as %s.", b.asked()))
		case day != nil:
			l.add(day.At, fmt.Sprintf("We read their message as %s.%s", b.asked(), in.onlyDay(b, day)))
		}
		later()
	case CauseChangedByOps:
		yes()
		l.add(in.booked().At, fmt.Sprintf("%s booked %s. The console does not store a reason for such a change.", deskName(in.booked().By), in.booked().Target))
	case CauseLostReply:
		yes()
		l.add(b.LostAt, capital(whyLost(b.Lost))+".")
		if !b.SettledAt.IsZero() {
			l.add(b.SettledAt, "We found the booking in the TMS"+attempts(b.Write.Attempts)+".")
		}
	case CauseTMSDiffers:
		l.add(b.At, fmt.Sprintf("The TMS accepted %s.", b.Target))
		s := in.opt.TMS
		if e, foreign := s.foreign(b); foreign {
			l.add(e.At, "The TMS history has a later booking that does not carry our mark, so it was not written by this system.")
		}
		l.add(s.ReadAt, fmt.Sprintf("The TMS shows %s.", in.shows()))
	default:
		yes()
		if b.byOps() {
			l.add(b.At, fmt.Sprintf("%s confirmed %s.", deskName(b.By), b.Target))
		}
		if b.Write != nil && b.Write.LastError != "" && !b.landed() {
			l.add(b.Write.UpdatedAt, "Answer of the TMS: "+in.redact.quote(b.Write.LastError))
		}
	}
	return l
}

func attempts(n int) string {
	if n < 2 {
		return " without sending it again"
	}
	return fmt.Sprintf(" after sending it %d times with the same key, which books it once", n)
}

// onlyDay adds, when it is true, that the message leaves no choice of day.
func (in *input) onlyDay(b *Booking, t *Turn) string {
	if !b.asked().delivery() || t.HasAddress || len(nlu.DaysNamed(t.Masked)) != 1 || len(in.h.doubts(b)) > 0 {
		return ""
	}
	return " Their message names no other day."
}

// also lists what is true but not the cause.
func (in *input) also() []string {
	f, b, out := in.f, in.f.Booking, []string{}
	for i, x := range []*Booking{b, f.Later} {
		if x == nil || i == 1 && x == b {
			continue
		}
		if x.Lost != "" && x.landed() && f.Cause != CauseLostReply {
			out = append(out, fmt.Sprintf("%s after we sent %s. We read the shipment back and found the booking there.", capital(whyLost(x.Lost)), x.Target))
		}
		if p := x.Proposal; p != nil && p.Shift != "" && p.Asked != x.Target && f.Cause != CauseNotBookable {
			out = append(out, fmt.Sprintf("The customer first asked for %s. Because %s, we offered %s.", p.Asked, shiftWhy[p.Shift], x.Target))
		}
	}
	if f.WantIn != nil && f.WantIn.AtLimit && f.Verdict == VerdictOpen {
		out = append(out, "The agent did not book the change itself: the brand allows a customer only a limited number of changes, so it went to the desk.")
	}
	for _, x := range in.h.bookings {
		if b != nil && x.landed() && !sameThing(x.Target.Action, b.Target.Action) {
			out = append(out, fmt.Sprintf("In the same conversation we also wrote to the TMS: %s (%s).", x.Target, sayTime(x.At)))
		}
	}
	if b != nil {
		for _, t := range in.h.between(b, nil) {
			if t.Intent == string(nlu.IntentGhostDispute) {
				out = append(out, fmt.Sprintf("On %s the customer wrote that the delivery attempt did not take place: “%s”.", sayTime(t.At), in.redact.quote(t.Masked)))
				break
			}
		}
	}
	return out
}

// ---- the TMS ------------------------------------------------------------------------------

func (in *input) shows() string {
	s := in.opt.TMS
	switch {
	case s.Next != nil && s.Status != "RTO_CONFIRMED":
		return Target{Action: engine.ActionReattempt, Date: s.Next.Date, Slot: s.Next.Slot}.String()
	case s.Status == "RTO_CONFIRMED":
		return "a return to the brand"
	}
	return "no delivery booked"
}

func (in *input) tms() TMSCheck {
	b := in.booked()
	if b == nil || !b.landed() || topic(b.Target.Action) != engine.ActionReattempt {
		return TMSCheck{State: "not_needed", Text: "There is no delivery booking to compare with the TMS."}
	}
	s := in.opt.TMS
	switch st := s.against(b); st {
	case shownUnread:
		if in.opt.TMSNoAnswer {
			return TMSCheck{State: "no_answer", Text: "The TMS did not answer just now, so we could not check what it shows. It accepted our booking at " + sayTime(b.At) + "."}
		}
		return TMSCheck{State: "not_read", Text: "The TMS accepted our booking at " + sayTime(b.At) + ". What it shows now has not been checked yet."}
	case shownSame, shownMovedOn:
		at := s.ReadAt.UTC()
		c := TMSCheck{State: st, ReadAt: &at, Text: "The TMS shows our booking: " + in.shows() + "."}
		if st == shownMovedOn {
			c.Text = "The courier has worked on the shipment since our booking, so the TMS no longer shows it. That is expected."
		}
		return c
	default:
		at := s.ReadAt.UTC()
		return TMSCheck{State: "differs", ReadAt: &at, Text: "The TMS shows " + in.shows() + ", not " + b.Target.String() + "."}
	}
}

// ---- 5. what to do now ---------------------------------------------------------------------

func (in *input) next() Next {
	f, h, b := in.f, in.h, in.booked()
	n := Next{Action: NextNone, ValidDays: []Day{}, Engineering: engineering(f)}
	if f.Doubt != nil {
		n.MessageID = f.Doubt.Turn.MessageID
	} else if f.Dispute != nil {
		n.MessageID = f.Dispute.MessageID
	}
	for _, o := range datewin.DefaultRules().ValidDays(in.opt.Now) {
		n.ValidDays = append(n.ValidDays, Day{Date: o.Date.Format(time.DateOnly), Slots: o.Slots})
	}
	returned := b != nil && b.landed() && b.Target.Action == engine.ActionRTO
	n.CanReschedule = in.opt.CanRebook && !h.optedOut() && !returned && f.Cause != CauseWaiting && len(n.ValidDays) > 0

	const tell = " A booking from the console sends the customer no message, so tell them in the chat."
	rebook := func(want Target) {
		n.Action = NextAsk
		n.Text = "Ask the customer which day and time they want, then book it." + tell
		for _, d := range n.ValidDays {
			if d.Date == want.Date && (want.Slot == "" || slices.Contains(d.Slots, want.Slot)) {
				n.Action, n.SuggestedDate, n.SuggestedSlot = NextReschedule, want.Date, want.Slot
				n.Text = "Take over and book " + want.String() + ", the day the customer asked for." + tell
				if want.Slot == "" {
					n.Text = "Take over, ask for the time of day, and book " + want.String() + "." + tell
				}
				return
			}
		}
		if want.Date != "" {
			n.Text = sayDay(want.Date) + ", the day the customer asked for, cannot be booked now. " + n.Text
		}
	}
	switch {
	case h.optedOut() && f.Verdict != VerdictOK && f.Verdict != VerdictFixed:
		n.Text = "The customer opted out, so nobody can message them or book again from here. Settle it with the brand and the courier."
	case f.Cause == CauseWaiting && f.Trigger == TriggerApproval:
		n.Action, n.Text = NextApprove, "Open the conversation and approve the booking, or take over if it is wrong."
	case f.Cause == CauseWaiting:
		n.Action, n.Text = NextWait, "Wait for the check to finish; the conversation then updates by itself. A second booking is refused until then."
	case f.Cause == CauseTMSDiffers && f.Trigger == TriggerReturned:
		n.Action, n.Text, n.CanReschedule = NextTMS, "The shipment is on its way back to the brand. Call the courier to stop the return before promising the customer anything.", false
	case f.Cause == CauseTMSDiffers:
		n.Action, n.Text = NextTMS, fmt.Sprintf("Find out who changed the shipment in the TMS. If the customer still expects %s, take over and book it again.%s", b.Target, tell)
		if !b.Target.delivery() {
			n.Text, n.CanReschedule = "The return is not in the TMS any more. Check with the courier what happens to the parcel.", false
		}
	case returned && f.Verdict != VerdictOK:
		n.Action, n.Text = NextTMS, "The return is already booked. The console does not book a delivery on top of a return; call the courier to stop it first."
	case f.Verdict == VerdictOpen && f.Cause == CauseNotWritten:
		if b.Target.Action == engine.ActionReattempt {
			rebook(b.Target)
		} else {
			n.Action, n.Text = NextAsk, "Take over and settle it with the customer."
		}
	case f.Verdict == VerdictOpen && f.Want.Action == engine.ActionRTO:
		n.Action, n.Text = NextAsk, "Take over, check with the customer that they want to send it back, then confirm the return."
	case f.Verdict == VerdictOpen && f.Want.Action == engine.ActionAddressUpdate:
		n.Action, n.Text = NextAsk, "Take over and enter the new address from the chat."
	case f.Verdict == VerdictOpen:
		rebook(f.Want)
	case f.Cause == CauseChangedByOps:
		n.Action = NextAsk
		n.Text = fmt.Sprintf("Ask %s why. If the customer did not agree to it, take over and book the right day.%s", deskName(b.By), tell)
	case f.Verdict == VerdictCheck:
		n.Action = NextAsk
		n.Text = fmt.Sprintf("Ask the customer whether %s is right. If not, take over and book another day.%s", b.Target, tell)
	case f.Cause == CauseNothingBooked:
		n.Text = "Nothing to correct. Open the conversation if the customer needs help."
	default:
		n.Text = "Nothing to do for this shipment."
		switch {
		case n.CanReschedule && b != nil && b.Target.delivery():
			n.Text += " If the customer wants another day after all, it can still be changed."
		case h.optedOut():
			n.Text += " The customer has opted out, so it can no longer be changed from here."
		}
	}
	if f.Dispute != nil && in.unanswered(f.Dispute) {
		n.Text = "Nobody has answered the customer's complaint. " + n.Text
		if h.conv.Owner == store.OwnerAgent {
			n.Engineering += " The agent stayed silent after the complaint; it should pass such a message to the desk."
		}
	}
	switch {
	case f.Verdict == VerdictOK || f.Verdict == VerdictFixed:
		n.open = "Nothing is open for this shipment."
	case n.SuggestedDate != "":
		n.open = "Still open: the booking has to be changed to " + Target{Action: engine.ActionReattempt, Date: n.SuggestedDate, Slot: n.SuggestedSlot}.String() + "."
	case n.Action == NextWait || n.Action == NextApprove:
		n.open = "Still open: the booking is not confirmed in the TMS yet."
	case n.Action == NextTMS:
		n.open = "Still open: we are checking with the courier why the TMS shows something else."
	default:
		n.open = "Still open: our desk has to check with the customer."
	}
	if !n.CanReschedule {
		n.ValidDays, n.SuggestedDate, n.SuggestedSlot = []Day{}, "", ""
		if n.Action == NextReschedule {
			n.Action = NextAsk
		}
		if !in.opt.CanRebook && (f.Verdict == VerdictOpen || f.Verdict == VerdictCheck) {
			n.Text += " This brand does not allow new delivery bookings from the console."
		}
	}
	return n
}

// engineering is the follow-up for the people who run the agent.
func engineering(f finding) string {
	const regress = " Add this conversation to the test set."
	switch f.Cause {
	case CauseMisread, CauseCannotTell:
		switch f.Trigger {
		case TriggerSeveralDays:
			return "When a message names more than one day, ask which one with buttons instead of reading back the last one." + regress
		case TriggerSeveralSlots:
			return "When a message names more than one time of day, ask which one with buttons." + regress
		case TriggerDayAsLimit:
			return "Do not take a day that follows “after”, “before” or “except” as the delivery day; ask with buttons." + regress
		case TriggerAfterMidnight:
			return fmt.Sprintf("Between 00:00 and %02d:00, answer “tomorrow” with dated buttons instead of a single read-back.%s", midnightUntil, regress)
		case TriggerLLMReading:
			return "Teach the rules the words the language model had to read, so that the day can be checked." + regress
		}
		return "Read the quoted messages. If the first one was misread, add it to the test set."
	case CauseChangedByOps:
		return "No change to the agent. Store a reason with every booking from the console, so that this page can show it."
	case CauseTMSDiffers:
		return "Find out which system writes to this shipment besides ours."
	case CauseNotWritten:
		return "Check why the TMS refused a booking that our own checks had accepted (" + f.Trigger + ")."
	}
	return "Nothing to fix in the agent."
}
