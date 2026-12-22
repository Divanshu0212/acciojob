package incident_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/agent/engine"
	"github.com/Divanshu0212/acciojob/internal/agent/engine/enginetest"
	"github.com/Divanshu0212/acciojob/internal/brands"
	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/incident"
	"github.com/Divanshu0212/acciojob/internal/llm"
	"github.com/Divanshu0212/acciojob/internal/llm/llmfake"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tms"
	"github.com/Divanshu0212/acciojob/internal/tms/tmsfake"
)

// Every test talks to the real engine (rules, ledger, fake TMS) and reads the
// report from what that left in the database. The clock starts on Tuesday 22
// December 2026, 10:00 IST, and moves on a minute with every message.

// bench is one harness with a conversation helper.
type bench struct {
	*enginetest.Harness
	t *testing.T
}

func newBench(t *testing.T, o enginetest.Options) bench {
	return bench{Harness: enginetest.New(t, o), t: t}
}

func at(day, hour, minute int) time.Time {
	return time.Date(2026, 12, day, hour, minute, 0, 0, clock.IST)
}

func (b bench) start(reason string) (id, awb string) {
	b.t.Helper()
	n := b.NewNDR(reason, "en")
	id, _ = b.Start(n.AWB)
	return id, n.AWB
}

func (b bench) say(id string, texts ...string) {
	b.t.Helper()
	for _, x := range texts {
		b.Clock.Advance(time.Minute)
		b.Send(id, x)
	}
}

// talk opens a "not reachable" conversation and says texts.
func (b bench) talk(texts ...string) (id, awb string) {
	b.t.Helper()
	id, awb = b.start(tms.ReasonCustomerNotReachable)
	b.say(id, texts...)
	return id, awb
}

func (b bench) desk(id, user, date, slot string) {
	b.t.Helper()
	b.Clock.Advance(time.Minute)
	res, err := b.Engine.OpsAction(b.t.Context(), id, user, engine.OpsActionInput{Action: engine.ActionReattempt, Date: date, Slot: slot})
	require.NoError(b.t, err)
	require.True(b.t, res.Write.Status.Succeeded())
}

func (b bench) report(id string) incident.Report {
	b.t.Helper()
	return b.reportWith(id, incident.Options{})
}

func (b bench) reportWith(id string, o incident.Options) incident.Report {
	b.t.Helper()
	o.Now, o.CanRebook = b.Clock.Now(), true
	r, err := incident.Build(b.t.Context(), b.Pool, id, o)
	require.NoError(b.t, err)
	return r
}

// shown reads the shipment from the TMS now.
func (b bench) shown(awb string) *incident.Shown {
	b.t.Helper()
	b.Clock.Advance(time.Minute)
	sh, err := b.Registry.Get(b.Tenant.APIKey).GetShipment(b.t.Context(), tms.P1, awb)
	require.NoError(b.t, err)
	return incident.ShownAs(sh, b.Clock.Now())
}

func values(r incident.Report, kind string) []string {
	out := []string{}
	for _, s := range r.Steps {
		if s.Kind == kind {
			out = append(out, s.Value)
		}
	}
	return out
}

func quotes(r incident.Report, kind string) []string {
	out := []string{}
	for _, s := range r.Steps {
		if s.Kind == kind {
			out = append(out, s.Quote)
		}
	}
	return out
}

func assertCause(t *testing.T, r incident.Report, cause, trigger, verdict string) {
	t.Helper()
	assert.Equal(t, cause, r.Cause.Code, "cause")
	assert.Equal(t, trigger, r.Cause.Trigger, "trigger")
	assert.Equal(t, verdict, r.Verdict, "verdict")
}

func TestNothingWentWrong(t *testing.T) {
	b := newBench(t, enginetest.Options{})
	id, awb := b.talk("tomorrow evening", "yes please")
	r := b.reportWith(id, incident.Options{TMS: b.shown(awb)})
	assertCause(t, r, incident.CauseNone, "", incident.VerdictOK)
	assert.Nil(t, r.Mismatch)
	assert.Equal(t, []string{"tomorrow evening"}, quotes(r, incident.StepAsked))
	assert.Equal(t, []string{"yes please"}, quotes(r, incident.StepAnswered))
	for _, kind := range []string{incident.StepUnderstood, incident.StepReadBack, incident.StepWritten} {
		assert.Equal(t, []string{"Wed 23 Dec, evening"}, values(r, kind), kind)
	}
	for _, s := range r.Steps {
		assert.False(t, s.Wrong, "%s is marked wrong", s.Kind)
	}
	assert.Equal(t, "same", r.TMS.State)
	assert.Equal(t, incident.OthersNotNeeded, r.Others.State)
	assert.Equal(t, incident.NextNone, r.Next.Action)

	t.Run("the read-back is the message the customer got", func(t *testing.T) {
		var sent string
		for _, m := range b.Get(id).Messages {
			if m.TemplateID == "REATTEMPT_CONFIRM" {
				sent = m.Text
			}
		}
		assert.Equal(t, []string{sent}, quotes(r, incident.StepReadBack))
	})
	t.Run("the day and the time came in two messages", func(t *testing.T) {
		id, _ := b.talk("friday", "in the morning", "yes")
		r := b.report(id)
		assertCause(t, r, incident.CauseNone, "", incident.VerdictOK)
		assert.Equal(t, []string{"friday", "in the morning"}, quotes(r, incident.StepAsked))
	})
	t.Run("repeating the booked day is not an objection", func(t *testing.T) {
		id, _ := b.talk("tomorrow evening", "yes", "great, tomorrow evening then")
		assertCause(t, b.report(id), incident.CauseNone, "", incident.VerdictOK)
	})
	t.Run("the desk booked what the customer had asked for", func(t *testing.T) {
		id, _ := b.talk("friday morning")
		b.desk(id, "fatima", "2026-12-25", "morning")
		assertCause(t, b.report(id), incident.CauseNone, "", incident.VerdictOK)
	})
}

func TestNothingBooked(t *testing.T) {
	b := newBench(t, enginetest.Options{})
	silent, _ := b.talk()
	open, _ := b.talk("tomorrow evening")
	stopped, _ := b.talk("STOP")
	for name, id := range map[string]string{"no reply": silent, "read-back not answered": open, "opted out": stopped} {
		t.Run(name, func(t *testing.T) {
			r := b.report(id)
			assertCause(t, r, incident.CauseNothingBooked, "", incident.VerdictOK)
			assert.Equal(t, incident.OthersNotNeeded, r.Others.State)
			assert.NotEmpty(t, r.Summary)
		})
	}
	assert.False(t, b.report(stopped).Next.CanReschedule, "an opted-out customer cannot be booked again")
}

// The parser takes the last day a message names. Here that is the customer's
// second choice.
const twoDays = "day after tomorrow in the evening, or tomorrow if nothing else works"

// A day that only limits the choice. The parser asks for a day; a language
// model that takes the limit for the day is what the report has to explain.
const limitDay = "any day before thursday, in the evening"

func misreadingLLM() *llmfake.Provider {
	thursday, evening := 2, "evening"
	return llmfake.New().OnExtract(limitDay, llm.Extraction{Language: "en", Intent: "reschedule", YesNo: "none", Confidence: 0.95,
		Date: llm.ExtractedDate{Offset: &thursday}, Slot: &evening})
}

func TestMisreadDay(t *testing.T) {
	b := newBench(t, enginetest.Options{LLM: misreadingLLM()})
	check := func(t *testing.T, r incident.Report, trigger, verdict, confirmed string) {
		t.Helper()
		assertCause(t, r, incident.CauseMisread, trigger, verdict)
		require.NotNil(t, r.Mismatch, "a yes to the wrong read-back must stand out")
		assert.Equal(t, confirmed, r.Mismatch.Confirmed)
		assert.Contains(t, []string{r.Steps[1].Kind, r.Steps[2].Kind}, incident.StepReadBack)
		assert.True(t, r.Steps[1].Wrong && r.Steps[2].Wrong)
	}
	t.Run("the customer corrects it", func(t *testing.T) {
		id, awb := b.talk(twoDays, "yes", "no, I said day after tomorrow")
		r := b.report(id)
		check(t, r, incident.TriggerSeveralDays, incident.VerdictOpen, "Wed 23 Dec, evening")
		assert.Equal(t, "2026-12-24", r.Next.SuggestedDate)
		assert.Equal(t, incident.NextReschedule, r.Next.Action)

		b.say(id, "yes")
		sh, _ := b.Fake.Shipment(awb)
		require.Equal(t, "2026-12-24", sh.NextAttempt.Date)
		r = b.report(id)
		check(t, r, incident.TriggerSeveralDays, incident.VerdictFixed, "Wed 23 Dec, evening")
		assert.Equal(t, "Thu 24 Dec, evening", r.Mismatch.Asked)
		assert.Equal(t, []string{"Wed 23 Dec, evening", "Thu 24 Dec, evening"}, values(r, incident.StepWritten))
		assert.Equal(t, incident.NextNone, r.Next.Action)
	})
	t.Run("the customer only says that it is wrong", func(t *testing.T) {
		id, _ := b.talk(twoDays, "yes", "this is the wrong day")
		r := b.report(id)
		check(t, r, incident.TriggerSeveralDays, incident.VerdictOpen, "Wed 23 Dec, evening")
		assert.Equal(t, incident.NextAsk, r.Next.Action, "the right day has not been named")
		assert.Equal(t, []string{"this is the wrong day"}, quotes(r, incident.StepObjected))
	})
	t.Run("the desk books the other day of the message", func(t *testing.T) {
		id, _ := b.talk(twoDays, "yes")
		b.desk(id, "fatima", "2026-12-24", "evening")
		check(t, b.report(id), incident.TriggerSeveralDays, incident.VerdictFixed, "Wed 23 Dec, evening")
	})
	t.Run("a day named as a limit", func(t *testing.T) {
		id, _ := b.talk(limitDay, "yes", "tomorrow evening please")
		r := b.report(id)
		check(t, r, incident.TriggerDayAsLimit, incident.VerdictOpen, "Thu 24 Dec, evening")
		assert.Equal(t, "2026-12-23", r.Next.SuggestedDate)
	})
}

// "Tomorrow" at 00:40 may be the day that has just begun.
func TestTomorrowAfterMidnight(t *testing.T) {
	b := newBench(t, enginetest.Options{Now: at(23, 0, 38)})
	id, _ := b.talk("tomorrow evening", "yes")
	r := b.report(id)
	assertCause(t, r, incident.CauseCannotTell, incident.TriggerAfterMidnight, incident.VerdictCheck)
	require.NotNil(t, r.Mismatch)
	assert.Equal(t, "Thu 24 Dec or Wed 23 Dec", r.Mismatch.Asked)
	assert.Equal(t, incident.NextAsk, r.Next.Action)

	b.desk(id, "ritu", "2026-12-23", "evening")
	assertCause(t, b.report(id), incident.CauseMisread, incident.TriggerAfterMidnight, incident.VerdictFixed)

	named, _ := b.talk("friday evening", "yes")
	assertCause(t, b.report(named), incident.CauseNone, "", incident.VerdictOK)

	b.Clock.Set(at(23, 9, 0))
	day, _ := b.talk("tomorrow evening", "yes")
	assertCause(t, b.report(day), incident.CauseNone, "", incident.VerdictOK)
}

func TestCannotTell(t *testing.T) {
	b := newBench(t, enginetest.Options{})
	t.Run("two days, one yes, nobody objected", func(t *testing.T) {
		id, _ := b.talk(twoDays, "yes")
		assertCause(t, b.report(id), incident.CauseCannotTell, incident.TriggerSeveralDays, incident.VerdictCheck)
	})
	t.Run("the customer blames us, their words do not", func(t *testing.T) {
		id, _ := b.talk("tomorrow evening", "yes", "wrong, I said friday")
		r := b.report(id)
		assertCause(t, r, incident.CauseCannotTell, incident.TriggerDisputed, incident.VerdictOpen)
		assert.Equal(t, "2026-12-25", r.Next.SuggestedDate)
	})
	complaint := func(t *testing.T, id string, unanswered bool) {
		r := b.report(id)
		assertCause(t, r, incident.CauseCannotTell, incident.TriggerDisputed, incident.VerdictOpen)
		last := r.Steps[len(r.Steps)-1]
		assert.Equal(t, incident.StepObjected, last.Kind)
		assert.Equal(t, unanswered, last.Wrong)
	}
	t.Run("a complaint the agent answers with a question", func(t *testing.T) {
		id, _ := b.talk("tomorrow evening", "yes", "you booked the wrong day")
		require.Equal(t, "out", b.Get(id).Messages[len(b.Get(id).Messages)-1].Direction)
		complaint(t, id, false)
	})
	t.Run("a complaint nobody answered", func(t *testing.T) {
		id, _ := b.talk("tomorrow evening", "yes")
		_, err := b.Engine.Takeover(t.Context(), id, "fatima")
		require.NoError(t, err)
		b.say(id, "you booked the wrong day")
		require.Equal(t, "in", b.Get(id).Messages[len(b.Get(id).Messages)-1].Direction, "a person owns it: the agent stays silent")
		complaint(t, id, true)
	})
}

// The rules find no day in the words; the language model's reading is used.
func TestDayReadByTheLanguageModel(t *testing.T) {
	const words = "the day the schools close, evening"
	f := llmfake.New()
	off, slot := 2, "evening"
	f.Add(llmfake.Rule{Kind: llm.KindExtract, Match: "<customer_message>\n" + words + "\n</customer_message>",
		Extract: llm.Extraction{Language: "en", Intent: "reschedule", YesNo: "none", Confidence: 0.9, Reason: "test",
			Date: llm.ExtractedDate{Offset: &off}, Slot: &slot}})
	b := newBench(t, enginetest.Options{LLM: f, LLMMode: engine.LLMModeFallback})
	id, _ := b.talk(words, "yes")
	r := b.report(id)
	assertCause(t, r, incident.CauseNone, "", incident.VerdictOK)
	assert.Equal(t, []string{"Thu 24 Dec, evening"}, values(r, incident.StepUnderstood))

	b.say(id, "make it friday evening", "yes")
	assertCause(t, b.report(id), incident.CauseCannotTell, incident.TriggerLLMReading, incident.VerdictFixed)
}

func TestChangedMind(t *testing.T) {
	b := newBench(t, enginetest.Options{})
	t.Run("another day, booked", func(t *testing.T) {
		id, _ := b.talk("tomorrow morning", "yes", "Actually change it to friday morning", "yes")
		r := b.report(id)
		assertCause(t, r, incident.CauseChangedMind, incident.TriggerDay, incident.VerdictOK)
		assert.Nil(t, r.Mismatch)
		assert.Equal(t, []string{"Wed 23 Dec, morning", "Fri 25 Dec, morning"}, values(r, incident.StepWritten))
	})
	t.Run("one change too many goes to the desk", func(t *testing.T) {
		id, _ := b.talk("tomorrow morning", "yes", "Actually change it to friday morning", "yes", "sorry, make it friday evening")
		r := b.report(id)
		assertCause(t, r, incident.CauseChangedMind, incident.TriggerSlot, incident.VerdictOpen)
		assert.Equal(t, []string{"2026-12-25", "evening"}, []string{r.Next.SuggestedDate, r.Next.SuggestedSlot})
		assert.NotEmpty(t, r.Cause.Also)

		b.desk(id, "fatima", "2026-12-25", "evening")
		assertCause(t, b.report(id), incident.CauseChangedMind, incident.TriggerSlot, incident.VerdictOK)
	})
	t.Run("from a delivery to a return", func(t *testing.T) {
		id, _ := b.talk("tomorrow morning", "yes", "I don't want it any more, cancel the order", "yes")
		r := b.report(id)
		assertCause(t, r, incident.CauseChangedMind, incident.TriggerToReturn, incident.VerdictOK)
		assert.False(t, r.Next.CanReschedule, "the console does not book a delivery on top of a return")
	})
	t.Run("a customer who thinks aloud and stays is not one", func(t *testing.T) {
		id, _ := b.talk("tomorrow morning", "yes", "or friday morning?", "no")
		assertCause(t, b.report(id), incident.CauseNone, "", incident.VerdictOK)
	})
	t.Run("while a person has the conversation", func(t *testing.T) {
		id, _ := b.talk("tomorrow morning", "yes")
		_, err := b.Engine.Takeover(t.Context(), id, "fatima")
		require.NoError(t, err)
		b.say(id, "please come on friday morning")
		r := b.report(id)
		assertCause(t, r, incident.CauseChangedMind, incident.TriggerDay, incident.VerdictOpen)
		assert.Equal(t, "2026-12-25", r.Next.SuggestedDate)
	})
}

// Friday 25 December: the day after tomorrow is a Sunday.
func TestDayUnavailable(t *testing.T) {
	b := newBench(t, enginetest.Options{Now: at(25, 10, 0)})
	id, _ := b.talk("day after tomorrow evening", "yes")
	r := b.report(id)
	assertCause(t, r, incident.CauseNotBookable, "sunday", incident.VerdictOK)
	assert.Equal(t, []string{"Sun 27 Dec, evening"}, values(r, incident.StepUnderstood))
	assert.Equal(t, []string{"Mon 28 Dec, evening"}, values(r, incident.StepReadBack))
	require.NotNil(t, r.Mismatch, "a yes to another day than the one asked for must stand out")
	assert.Equal(t, "Sun 27 Dec, evening", r.Mismatch.Asked)
	for _, d := range r.Next.ValidDays {
		assert.NotEqual(t, "2026-12-27", d.Date)
	}
}

// "After tomorrow" names tomorrow, but the day booked is one it allows.
func TestABookingWithinTheLimitIsNoDoubt(t *testing.T) {
	b := newBench(t, enginetest.Options{})
	id, _ := b.talk("any time after tomorrow, in the evening", "yes")
	r := b.report(id)
	assertCause(t, r, incident.CauseNone, "", incident.VerdictOK)
	assert.Nil(t, r.Mismatch)
	assert.Equal(t, []string{"Thu 24 Dec, evening"}, values(r, incident.StepWritten))
}

func TestChangedByOps(t *testing.T) {
	b := newBench(t, enginetest.Options{})
	id, _ := b.talk("tomorrow evening", "yes")
	b.desk(id, "fatima", "2026-12-24", "morning")
	r := b.report(id)
	assertCause(t, r, incident.CauseChangedByOps, "ops:fatima", incident.VerdictCheck)
	assert.Contains(t, r.Summary, "fatima")
	assert.NotContains(t, r.ShareText, "fatima", "the brand is told that our desk did it, not who")

	alone, _ := b.talk()
	b.desk(alone, "fatima", "2026-12-24", "morning")
	assertCause(t, b.report(alone), incident.CauseChangedByOps, "ops:fatima", incident.VerdictCheck)
	assert.Equal(t, 1, b.report(id).Others.Count, "same user, same kind of change")

	other, _ := b.talk("tomorrow evening", "yes")
	b.desk(other, "ritu", "2026-12-24", "morning")
	assert.Equal(t, 1, b.report(id).Others.Count, "another user's change is another trigger")
}

func TestTMSShowsSomethingElse(t *testing.T) {
	b := newBench(t, enginetest.Options{})
	c := b.Registry.Get(b.Tenant.APIKey)
	id, awb := b.talk("tomorrow evening", "yes")
	assert.Equal(t, "not_read", b.report(id).TMS.State)
	assert.Equal(t, "no_answer", b.reportWith(id, incident.Options{TMSNoAnswer: true}).TMS.State)
	before := b.shown(awb)

	// The TMS's clock runs ahead of ours: the failed attempt that started the
	// conversation then looks younger than our booking. Only the order counts.
	skewed := *before
	skewed.Timeline = append([]tms.TimelineEvent(nil), before.Timeline...)
	for i := range skewed.Timeline {
		skewed.Timeline[i].At = b.Clock.Now().Add(time.Duration(i) * time.Second)
	}
	assert.Equal(t, "same", b.reportWith(id, incident.Options{TMS: &skewed}).TMS.State)
	skewed.Timeline = append(skewed.Timeline, tms.TimelineEvent{At: before.ReadAt, Event: tms.EventDeliveryFailed})
	assert.Equal(t, "moved_on", b.reportWith(id, incident.Options{TMS: &skewed}).TMS.State, "the courier has tried again")

	b.Clock.Advance(time.Minute)
	_, err := c.Reattempt(t.Context(), tms.P1, awb, tms.ReattemptReq{Date: "2026-12-25", Slot: "morning", Note: "changed by phone"}, "somebody-else")
	require.NoError(t, err)
	assertCause(t, b.reportWith(id, incident.Options{TMS: before}), incident.CauseNone, "", incident.VerdictOK)
	r := b.reportWith(id, incident.Options{TMS: b.shown(awb)})
	assertCause(t, r, incident.CauseTMSDiffers, incident.TriggerOtherDay, incident.VerdictOpen)
	assert.Equal(t, "differs", r.TMS.State)
	assert.Contains(t, r.TMS.Text, "Fri 25 Dec, morning")
	assert.Equal(t, incident.OthersNotPossible, r.Others.State, "one TMS request per shipment: not claimed from our own data")
	assert.Len(t, r.Cause.Evidence, 3, "the foreign entry in the TMS history is part of the evidence")

	_, err = c.ConfirmRTO(t.Context(), tms.P1, awb, tms.RTOReq{Reason: "hub"}, "somebody-else-2")
	require.NoError(t, err)
	r = b.reportWith(id, incident.Options{TMS: b.shown(awb)})
	assertCause(t, r, incident.CauseTMSDiffers, incident.TriggerReturned, incident.VerdictOpen)
	assert.False(t, r.Next.CanReschedule)
}

func TestLostReplyIsNotAnError(t *testing.T) {
	b := newBench(t, enginetest.Options{Faults: tmsfake.Faults{WritesOnly: true}})
	id, awb := b.start(tms.ReasonCustomerNotReachable)
	b.say(id, "tomorrow evening")
	b.Fake.Chaos().Enqueue(tmsfake.FaultLost)
	b.say(id, "yes")
	require.Equal(t, 1, b.Events(awb, tms.EventReattemptScheduled))
	r := b.reportWith(id, incident.Options{TMS: b.shown(awb)})
	assertCause(t, r, incident.CauseLostReply, "outcome_unknown", incident.VerdictOK)
	assert.Nil(t, r.Mismatch)

	// The same fault next to a real cause is only mentioned.
	b.Fake.Chaos().Enqueue(tmsfake.FaultLost)
	b.say(id, "Actually change it to friday evening", "yes")
	r = b.report(id)
	assertCause(t, r, incident.CauseChangedMind, incident.TriggerDay, incident.VerdictOK)
	assert.Len(t, r.Cause.Also, 2)
}

func TestNotWritten(t *testing.T) {
	b := newBench(t, enginetest.Options{})
	id, awb := b.start(tms.ReasonCustomerNotReachable)
	b.say(id, "tomorrow evening")
	_, err := b.Registry.Get(b.Tenant.APIKey).OptOut(t.Context(), tms.P1, awb, "opt-out-elsewhere")
	require.NoError(t, err)
	b.say(id, "yes")
	r := b.report(id)
	assertCause(t, r, incident.CauseNotWritten, tms.CodeOptedOut, incident.VerdictOpen)
	assert.False(t, r.Next.CanReschedule)
}

func TestWaiting(t *testing.T) {
	t.Run("for the TMS", func(t *testing.T) {
		b := newBench(t, enginetest.Options{TurnDeadline: 300 * time.Millisecond, Faults: tmsfake.Faults{WritesOnly: true}})
		id, _ := b.start(tms.ReasonCustomerNotReachable)
		b.say(id, "tomorrow evening")
		b.Fake.Chaos().Set(tmsfake.Faults{P500: 1, WritesOnly: true})
		b.say(id, "yes")
		require.Equal(t, "PENDING_TMS", b.Get(id).State)
		r := b.report(id)
		assertCause(t, r, incident.CauseWaiting, incident.TriggerNoAnswer, incident.VerdictWaiting)
		assert.Equal(t, incident.NextWait, r.Next.Action)
		assert.False(t, r.Next.CanReschedule)

		b.Fake.Chaos().Set(tmsfake.Faults{})
		done, err := b.Ledger.ReconcilePending(t.Context(), 10)
		require.NoError(t, err)
		require.NoError(t, b.Engine.HandleReconciled(t.Context(), done))
		r = b.report(id)
		assert.Equal(t, incident.CauseLostReply, r.Cause.Code)
		assert.Equal(t, incident.VerdictOK, r.Verdict)
	})
	t.Run("for approval", func(t *testing.T) {
		b := newBench(t, enginetest.Options{})
		n := b.NewNDR(tms.ReasonCustomerNotReachable, "en")
		c, err := b.Brands.Get(t.Context(), n.Brand)
		require.NoError(t, err)
		c.Autonomy = brands.AutonomyApproveWrites
		_, err = b.Brands.Put(t.Context(), c, "test")
		require.NoError(t, err)
		id, _ := b.Start(n.AWB)
		b.say(id, "tomorrow evening", "yes")
		r := b.report(id)
		assertCause(t, r, incident.CauseWaiting, incident.TriggerApproval, incident.VerdictWaiting)
		assert.Equal(t, incident.NextApprove, r.Next.Action)

		_, err = b.Engine.Approve(t.Context(), id, "ritu")
		require.NoError(t, err)
		assertCause(t, b.report(id), incident.CauseNone, "", incident.VerdictOK)
	})
}

// Same cause and same trigger, from the same classifier: a sibling with the
// same cause but another trigger, or the same trigger but another cause, is
// not counted.
func TestBlastRadius(t *testing.T) {
	b := newBench(t, enginetest.Options{Now: at(14, 10, 0), LLM: misreadingLLM()})
	old, _ := b.talk(twoDays, "yes", "no, I said day after tomorrow", "yes")

	b.Clock.Set(at(22, 10, 0))
	id, _ := b.talk(twoDays, "yes", "no, I said day after tomorrow", "yes")
	same, sameAWB := b.talk("friday evening, thursday I am out", "yes", "this is the wrong day")
	otherTrigger, _ := b.talk(limitDay, "yes", "tomorrow evening please")
	otherCause, _ := b.talk(twoDays, "yes")
	fine, _ := b.talk("tomorrow evening", "yes")
	unconfirmed, _ := b.talk(twoDays)

	r := b.report(id)
	assertCause(t, r, incident.CauseMisread, incident.TriggerSeveralDays, incident.VerdictFixed)
	o := r.Others
	assert.Equal(t, incident.OthersCompared, o.State)
	assert.Equal(t, 4, o.Checked, "all bookings of the last 7 days but this one")
	assert.Equal(t, 1, o.Count)
	assert.Equal(t, 1, o.Open)
	require.Len(t, o.Items, 1)
	assert.Equal(t, same, o.Items[0].ConversationID)
	assert.Equal(t, sameAWB, o.Items[0].AWB)
	assert.Equal(t, incident.VerdictOpen, o.Items[0].Verdict)
	require.Len(t, o.Related, 1)
	assert.Equal(t, otherCause, o.Related[0].ConversationID)
	assert.Equal(t, 7*24*time.Hour, o.To.Sub(o.From))
	for _, x := range []string{old, otherTrigger, fine, unconfirmed, id} {
		for _, it := range append(o.Items, o.Related...) {
			assert.NotEqual(t, x, it.ConversationID)
		}
	}
	assertCause(t, b.report(otherTrigger), incident.CauseMisread, incident.TriggerDayAsLimit, incident.VerdictOpen)

	t.Run("none among those checked", func(t *testing.T) {
		o := b.report(otherTrigger).Others
		assert.Equal(t, []int{4, 0, 0}, []int{o.Checked, o.Count, o.RelatedCount})
	})
	t.Run("the email names only shipments of the same brand", func(t *testing.T) {
		_, err := b.Pool.Exec(t.Context(), `UPDATE conversations SET brand = 'Some Other Brand' WHERE id = $1`, same)
		require.NoError(t, err)
		r := b.report(id)
		assert.Equal(t, 1, r.Others.Count)
		assert.Equal(t, "Some Other Brand", r.Others.Items[0].Brand)
		assert.NotContains(t, r.ShareText, "Some Other Brand")
		assert.NotContains(t, r.ShareText, sameAWB)
	})
}

// The report leaves the building: no name, phone or address in any field.
func TestReportHasNoPersonalData(t *testing.T) {
	b := newBench(t, enginetest.Options{})
	id, awb := b.start(tms.ReasonAddressIssue)
	// 7Q: the report also holds random hex ids, in which "7c" turns up by chance.
	b.say(id, "Flat 7Q, Palm Grove Residency, Lake View Road, near Durga Mandir, 600017", "yes",
		"Zorawar here, call 9876543210. Leave it at Durga Mandir tomorrow evening", "yes",
		"Zorawar Testwala again: wrong day, my pincode is 600017")
	r := b.reportWith(id, incident.Options{TMS: b.shown(awb)})
	assertCause(t, r, incident.CauseCannotTell, incident.TriggerDisputed, incident.VerdictOpen)
	raw, err := json.Marshal(r)
	require.NoError(t, err)
	sh, _ := b.Fake.Shipment(awb)
	ndr, err := store.GetConversation(t.Context(), b.Pool, id)
	require.NoError(t, err)
	var phone string
	require.NoError(t, b.Pool.QueryRow(t.Context(), `SELECT phone FROM ndr_events WHERE id = $1`, ndr.NDREventID).Scan(&phone))
	for _, secret := range []string{"Zorawar", "Testwala", "9876543210", phone[len(phone)-10:], sh.Address.Line1, "Palm Grove", "Lake View", "Durga",
		"600017", "7Q", "<NAME", "<PHONE"} {
		assert.NotContains(t, strings.ToLower(string(raw)), strings.ToLower(secret))
	}

	t.Run("a new address is only mentioned", func(t *testing.T) {
		id, _ := b.start(tms.ReasonAddressIssue)
		b.say(id, "Flat 7Q, Palm Grove Residency, Lake View Road, near Durga Mandir, 600017", "yes")
		r := b.report(id)
		assertCause(t, r, incident.CauseNone, "", incident.VerdictOK)
		assert.Nil(t, r.Mismatch)
		assert.Equal(t, []string{"a new delivery address"}, values(r, incident.StepWritten))
		assert.Equal(t, []string{""}, quotes(r, incident.StepReadBack))
		raw, _ := json.Marshal(r)
		for _, secret := range []string{"Palm", "Durga", "600017"} {
			assert.NotContains(t, string(raw), secret)
		}
	})
}

func TestUnknownConversation(t *testing.T) {
	b := newBench(t, enginetest.Options{})
	_, err := incident.Build(t.Context(), b.Pool, "00000000-0000-0000-0000-000000000000", incident.Options{Now: b.Clock.Now()})
	assert.ErrorIs(t, err, store.ErrNotFound)
}
