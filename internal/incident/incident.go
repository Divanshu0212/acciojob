package incident

import (
	"context"
	"fmt"
	"time"

	"github.com/Divanshu0212/acciojob/internal/agent/engine"
	"github.com/Divanshu0212/acciojob/internal/store"
)

const (
	// Window is how far back other conversations are compared.
	Window = 7 * 24 * time.Hour
	// maxConfirmations bounds the comparison: the newest confirmations in the
	// window that are looked at.
	maxConfirmations = 2000
	maxListed        = 20
)

// Options are the facts that do not come from the conversation's own record.
type Options struct {
	Now time.Time
	// TMS is the shipment as last read from the TMS; nil when it was not read.
	TMS *Shown
	// TMSNoAnswer: the TMS was asked and did not answer.
	TMSNoAnswer bool
	// CanRebook: the brand lets the console book a delivery.
	CanRebook bool
}

// States of the comparison with other conversations.
const (
	OthersCompared    = "compared"
	OthersNotNeeded   = "not_needed"   // nothing went wrong, so there is nothing to look for
	OthersNotPossible = "not_possible" // the stored data cannot answer it
)

// Others is the blast radius: which other recent conversations went the same way.
type Others struct {
	State   string    `json:"state"`
	Text    string    `json:"text"`    // exactly what was compared and counted
	Checked int       `json:"checked"` // conversations compared
	Count   int       `json:"count"`   // same cause and same trigger
	Open    int       `json:"open"`    // ... of which not put right yet
	Items   []Other   `json:"items"`   // newest first, at most 20
	From    time.Time `json:"from"`
	To      time.Time `json:"to"`
	// Capped: the window held more bookings than one report compares; the
	// oldest were left out.
	Capped bool `json:"capped"`
	// The same trigger with another cause: the customer's words had the same
	// problem, but it ended differently.
	RelatedText  string  `json:"related_text"`
	RelatedCount int     `json:"related_count"`
	Related      []Other `json:"related"`
}

// Other is one of those conversations.
type Other struct {
	ConversationID string    `json:"conversation_id"`
	AWB            string    `json:"awb"`
	Brand          string    `json:"brand"`
	At             time.Time `json:"at"` // when the outcome was confirmed
	Verdict        string    `json:"verdict"`
	Text           string    `json:"text"`
}

// Build writes the report for one conversation. store.ErrNotFound when it
// does not exist.
func Build(ctx context.Context, q store.DBTX, conversationID string, opt Options) (Report, error) {
	recs, err := store.IncidentRecords(ctx, q, []string{conversationID})
	if err != nil {
		return Report{}, err
	}
	if len(recs) == 0 {
		return Report{}, store.ErrNotFound
	}
	in := &input{h: replay(recs[0]), opt: opt}
	if in.messages, err = store.IncidentMessages(ctx, q, conversationID); err != nil {
		return Report{}, err
	}
	name, places, err := store.ConversationPII(ctx, q, conversationID)
	if err != nil {
		return Report{}, err
	}
	in.redact = newRedactor(name, append(places, writtenPlaces(recs[0].Writes)...))
	about := in.h.subject()
	in.f = classify(in.h, about, opt.TMS)
	if in.others, err = compare(ctx, q, in.f, about, conversationID, opt.Now); err != nil {
		return Report{}, err
	}
	return write(in), nil
}

// subject is the question the report is about: the delivery (or return) when
// one was confirmed, else whatever was confirmed last.
func (h *history) subject() string {
	if len(h.about(engine.ActionReattempt)) == 0 && len(h.bookings) > 0 {
		return h.bookings[len(h.bookings)-1].Target.Action
	}
	return engine.ActionReattempt
}

// compare runs the same classifier over the other recent bookings.
func compare(ctx context.Context, q store.DBTX, f finding, about, except string, now time.Time) (Others, error) {
	o := Others{From: now.Add(-Window).UTC(), To: now.UTC(), Items: []Other{}, Related: []Other{}}
	switch f.Cause {
	case CauseNone, CauseNothingBooked:
		o.State, o.Text = OthersNotNeeded, "Nothing went wrong here, so there is no pattern to look for in other shipments."
		return o, nil
	case CauseTMSDiffers:
		o.State = OthersNotPossible
		o.Text = "We cannot tell from our own records whether other shipments differ in the TMS too: that takes one TMS request per shipment, and the TMS allows 30 a minute."
		return o, nil
	}
	o.State = OthersCompared
	actions := []string{about}
	if topic(about) == engine.ActionReattempt {
		actions = []string{engine.ActionReattempt, engine.ActionRTO}
	}
	ids, more, err := store.RecentBookings(ctx, q, o.From, o.To, actions, except, maxConfirmations)
	if err != nil {
		return o, err
	}
	recs, err := store.IncidentRecords(ctx, q, ids)
	if err != nil {
		return o, err
	}
	o.Checked, o.Capped = len(recs), more
	for _, r := range recs {
		h := replay(r)
		g := classify(h, about, nil)
		if g.Trigger != f.Trigger || g.Booking == nil {
			continue
		}
		it := Other{ConversationID: r.Conv.ID, AWB: r.Conv.AWB, Brand: r.Conv.Brand, At: g.Booking.At.UTC(), Verdict: g.Verdict, Text: otherText(g)}
		if g.Cause != f.Cause {
			if o.RelatedCount++; len(o.Related) < maxListed {
				o.Related = append(o.Related, it)
			}
			continue
		}
		o.Count++
		if g.Verdict == VerdictOpen || g.Verdict == VerdictCheck || g.Verdict == VerdictWaiting {
			o.Open++
		}
		if len(o.Items) < maxListed {
			o.Items = append(o.Items, it)
		}
	}
	o.Text = comparedText(o, f, about)
	if o.RelatedCount > 0 {
		o.RelatedText = fmt.Sprintf("In %d more, %s, but it ended differently.", o.RelatedCount, triggerSays(f.Cause, f.Trigger))
	}
	return o, nil
}

func comparedText(o Others, f finding, about string) string {
	what := "a delivery or a return was"
	if topic(about) != engine.ActionReattempt {
		what = Target{Action: about}.String() + " was"
	}
	newest := ""
	if o.Capped {
		newest = "newest "
	}
	s := fmt.Sprintf("We compared the %s%s in which %s confirmed in the last 7 days (%s to %s).",
		newest, plural(o.Checked, "other conversation", "other conversations"), what, sayTime(o.From), sayTime(o.To))
	if o.Capped {
		s += fmt.Sprintf(" The week had more than the %d confirmations we look at, so the oldest were left out.", maxConfirmations)
	}
	return s + " Counted: those in which " + triggerSays(f.Cause, f.Trigger) + outcomeSays(f.Cause, f.Trigger) + "."
}

// otherText is one line about another conversation: what was booked, and
// what became of it.
func otherText(f finding) string {
	b := f.Booking
	switch {
	case f.Later != nil && f.Later != b:
		return fmt.Sprintf("Booked %s, later changed to %s", b.Target, f.Later.Target)
	case !f.Want.empty():
		return fmt.Sprintf("Booked %s, customer wants %s", b.Target, f.Want)
	case b.Proposal != nil && b.Proposal.Asked != b.Target:
		return fmt.Sprintf("Asked for %s, booked %s", b.Proposal.Asked, b.Target)
	}
	return "Booked " + b.Target.String()
}

func writtenPlaces(ws []store.TMSWrite) []string {
	var out []string
	for _, w := range ws {
		if w.Action == engine.ActionAddressUpdate {
			out = append(out, placesIn(w.PayloadJSON)...)
		}
	}
	return out
}
