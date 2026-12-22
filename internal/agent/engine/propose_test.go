package engine_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/agent/engine"
	"github.com/Divanshu0212/acciojob/internal/agent/engine/enginetest"
	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/llm/llmfake"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

func istAt(day, hour, minute int) time.Time {
	return time.Date(2026, 12, day, hour, minute, 0, 0, clock.IST)
}

// Friday 25 Dec 2026, 10:30 IST: day after tomorrow is Sunday 27 Dec, and
// the last day of the window is Monday 28 Dec.
func onFriday(t *testing.T) *enginetest.Harness {
	return enginetest.New(t, enginetest.Options{Now: istAt(25, 10, 30)})
}

func startConv(h *enginetest.Harness, reason string) (awb, id string) {
	n := h.NewNDR(reason, "en")
	id, _ = h.Start(n.AWB)
	return n.AWB, id
}

func lastChips(st enginetest.State) []string {
	var out []string
	for _, c := range st.Messages[len(st.Messages)-1].Chips {
		out = append(out, c.Label)
	}
	return out
}

// assertBooked checks the one re-attempt the TMS holds.
func assertBooked(t *testing.T, h *enginetest.Harness, awb, date, slot string) {
	t.Helper()
	sh, _ := h.Fake.Shipment(awb)
	if assert.NotNil(t, sh.NextAttempt) {
		assert.Equal(t, tms.NextAttempt{Date: date, Slot: slot}, *sh.NextAttempt)
	}
	assert.Equal(t, 1, h.Events(awb, tms.EventReattemptScheduled))
	assert.Equal(t, 1, h.WriteEvents(awb))
}

// eventPayload returns the payload of the last timeline event of a type.
func eventPayload(t *testing.T, h *enginetest.Harness, id, typ string) map[string]any {
	t.Helper()
	v, err := h.Engine.View(t.Context(), id)
	require.NoError(t, err)
	var out map[string]any
	for _, e := range v.Timeline {
		if e.Type == typ {
			out = nil
			require.NoError(t, json.Unmarshal(e.Payload, &out))
		}
	}
	require.NotNil(t, out, "no %s event", typ)
	return out
}

func TestSundayIsProposedNotShifted(t *testing.T) {
	h := onFriday(t)
	awb, id := startConv(h, tms.ReasonCustomerNotReachable)
	r := h.Send(id, "day after tomorrow evening")
	require.Len(t, r, 1)
	st := h.Get(id)
	assert.Equal(t, "CONFIRMING", st.State)
	assert.Equal(t, "PROPOSE_SUNDAY", lastTemplate(st))
	assert.Contains(t, r[0].Text, "Sundays")
	assert.Contains(t, r[0].Text, "Mon, 28 Dec, in the evening")
	assert.Equal(t, []string{"Yes", "Fri, 25 Dec", "Sat, 26 Dec"}, lastChips(st), "the other valid days stay one tap away")
	assert.Zero(t, h.WriteEvents(awb), "nothing is written before the yes")

	want := &engine.TraceDateProposal{Reason: "sunday", RequestedDate: "2026-12-27", RequestedSlot: "evening",
		ProposedDate: "2026-12-28", ProposedSlot: "evening"}
	tr := lastTrace(t, h, id)
	assert.Equal(t, want, tr.DateProposal)
	assert.Equal(t, "CONFIRM", tr.Decision)
	assert.True(t, hasCheck(tr, "date_proposed", true))

	h.Send(id, "yes")
	assertBooked(t, h, awb, "2026-12-28", "evening")
	for _, typ := range []string{"outcome.proposed", "outcome.confirmed"} {
		p := eventPayload(t, h, id, typ)
		assert.Equal(t, "2026-12-27", p["requested_date"], typ)
		assert.Equal(t, "2026-12-28", p["date"], typ)
	}
}

func TestProposalDeclined(t *testing.T) {
	h := onFriday(t)
	t.Run("no", func(t *testing.T) {
		awb, id := startConv(h, tms.ReasonCustomerNotReachable)
		h.Send(id, "day after tomorrow evening")
		h.Send(id, "no")
		st := h.Get(id)
		assert.Equal(t, "COLLECTING", st.State)
		assert.Equal(t, "ASK_DATE_SLOT", lastTemplate(st))
		assert.Zero(t, h.WriteEvents(awb))
		h.Send(id, "yes") // answers no question: still nothing to write
		assert.Zero(t, h.WriteEvents(awb))
		h.Send(id, "tomorrow morning")
		assert.Nil(t, lastTrace(t, h, id).DateProposal, "their own day: nothing was proposed")
		h.Send(id, "yes")
		assertBooked(t, h, awb, "2026-12-26", "morning")
	})
	t.Run("another day keeps the slot", func(t *testing.T) {
		awb, id := startConv(h, tms.ReasonCustomerNotReachable)
		h.Send(id, "day after tomorrow evening")
		r := h.Send(id, "no, make it tomorrow")
		assert.Equal(t, "REATTEMPT_CONFIRM", lastTemplate(h.Get(id)))
		assert.Contains(t, enginetest.Join(r), "Sat, 26 Dec, in the evening")
		assert.Zero(t, h.WriteEvents(awb))
		h.Send(id, "yes")
		assertBooked(t, h, awb, "2026-12-26", "evening")
	})
	t.Run("another slot keeps the proposed day", func(t *testing.T) {
		awb, id := startConv(h, tms.ReasonCustomerNotReachable)
		h.Send(id, "day after tomorrow evening")
		h.Send(id, "morning is better")
		h.Send(id, "yes")
		assertBooked(t, h, awb, "2026-12-28", "morning")
	})
	t.Run("a day tapped from the chips", func(t *testing.T) {
		awb, id := startConv(h, tms.ReasonCustomerNotReachable)
		h.Send(id, "day after tomorrow evening")
		h.Send(id, lastChips(h.Get(id))[1])
		h.Send(id, "yes")
		assertBooked(t, h, awb, "2026-12-25", "evening")
	})
	t.Run("insisting on Sunday gets the options", func(t *testing.T) {
		awb, id := startConv(h, tms.ReasonCustomerNotReachable)
		h.Send(id, "day after tomorrow evening")
		h.Send(id, "no, sunday only")
		assert.Equal(t, "DATE_SUNDAY", lastTemplate(h.Get(id)), "not the same offer again")
		h.Send(id, "yes")
		assert.Zero(t, h.WriteEvents(awb))
	})
	t.Run("a yes that repeats the Sunday is not a yes to Monday", func(t *testing.T) {
		awb, id := startConv(h, tms.ReasonCustomerNotReachable)
		h.Send(id, "day after tomorrow evening")
		h.Send(id, "yes, day after tomorrow evening")
		assert.Zero(t, h.WriteEvents(awb))
		assert.Equal(t, "PROPOSE_SUNDAY", lastTemplate(h.Get(id)))
		h.Send(id, "yes")
		assertBooked(t, h, awb, "2026-12-28", "evening")
	})
}

func TestStopRightAfterAProposal(t *testing.T) {
	h := onFriday(t)
	awb, id := startConv(h, tms.ReasonCustomerNotReachable)
	h.Send(id, "day after tomorrow evening")
	require.Equal(t, "PROPOSE_SUNDAY", lastTemplate(h.Get(id)))
	assert.Len(t, h.Send(id, "STOP"), 1)
	assert.Equal(t, "OPTED_OUT", h.Get(id).State)
	assert.Empty(t, h.Send(id, "yes"), "silence after STOP")
	assert.Empty(t, h.Tick(id))
	sh, _ := h.Fake.Shipment(awb)
	assert.True(t, sh.OptedOut)
	assert.Nil(t, sh.NextAttempt)
	assert.Equal(t, 1, h.WriteEvents(awb), "only the opt-out")
}

func TestBeyondTheWindowProposesTheLastDay(t *testing.T) {
	h := onFriday(t)
	awb, id := startConv(h, tms.ReasonFutureDeliveryRequested)
	r := h.Send(id, "next week, in the morning")
	assert.Equal(t, "PROPOSE_LAST_DAY", lastTemplate(h.Get(id)))
	assert.Contains(t, r[0].Text, "Mon, 28 Dec")
	assert.Contains(t, lastChips(h.Get(id)), "Talk to a human", "a later date needs the team")
	h.Send(id, "yes")
	assertBooked(t, h, awb, "2026-12-28", "morning")
}

// The day is unbookable and no slot was named: the resolved day is kept and
// only the slot is asked, also when the question has to be repeated.
func TestOnlyTheSlotIsAsked(t *testing.T) {
	h := onFriday(t)
	awb, id := startConv(h, tms.ReasonCustomerNotReachable)
	r := h.Send(id, "day after tomorrow")
	require.Len(t, r, 1)
	assert.Equal(t, "ASK_SLOT_SUNDAY", lastTemplate(h.Get(id)))
	assert.Contains(t, r[0].Text, "Mon, 28 Dec")
	assert.Equal(t, []string{"morning", "afternoon", "evening"}, lastChips(h.Get(id)))
	tr := lastTrace(t, h, id)
	require.NotNil(t, tr.DateProposal)
	assert.Empty(t, tr.DateProposal.ProposedSlot)

	h.Send(id, "who won the cricket match?")
	assert.Equal(t, "ASK_SLOT", lastTemplate(h.Get(id)), "the open question is still only the slot")
	r = h.Send(id, "evening")
	assert.Equal(t, "REATTEMPT_CONFIRM", lastTemplate(h.Get(id)))
	assert.Contains(t, r[0].Text, "Mon, 28 Dec, in the evening")
	assert.Equal(t, &engine.TraceDateProposal{Reason: "sunday", RequestedDate: "2026-12-27", RequestedSlot: "evening",
		ProposedDate: "2026-12-28", ProposedSlot: "evening"}, lastTrace(t, h, id).DateProposal)
	assert.Zero(t, h.WriteEvents(awb))
	h.Send(id, "yes")
	assertBooked(t, h, awb, "2026-12-28", "evening")
}

func TestOnlyTheDayIsAsked(t *testing.T) {
	h := onFriday(t)
	awb, id := startConv(h, tms.ReasonCustomerNotReachable)
	h.Send(id, "evening please")
	assert.Equal(t, "ASK_DATE", lastTemplate(h.Get(id)))
	h.Send(id, "who won the cricket match?")
	assert.Equal(t, "ASK_DATE", lastTemplate(h.Get(id)), "the open question is still only the day")
	h.Send(id, "tomorrow")
	h.Send(id, "yes")
	assertBooked(t, h, awb, "2026-12-26", "evening")

	// The slot survives a detour through the return question.
	awb, id = startConv(h, tms.ReasonCustomerNotReachable)
	h.Send(id, "evening please")
	h.Send(id, "I don't want it, return it")
	require.Equal(t, "RTO_CONFIRM", lastTemplate(h.Get(id)))
	h.Send(id, "no")
	assert.Equal(t, "ASK_DATE", lastTemplate(h.Get(id)))
	h.Send(id, "tomorrow")
	h.Send(id, "yes")
	assertBooked(t, h, awb, "2026-12-26", "evening")

	// "Nobody came" next to a delivery day: the day is kept.
	awb, id = startConv(h, tms.ReasonCustomerNotReachable)
	h.Send(id, "nobody came. send it tomorrow")
	assert.Equal(t, "ASK_SLOT", lastTemplate(h.Get(id)))
	h.Send(id, "morning")
	h.Send(id, "yes")
	assertBooked(t, h, awb, "2026-12-26", "morning")
}

// A Sunday named next to a refusal is kept through "deliver or return?".
func TestUnbookableDaySurvivesAClarification(t *testing.T) {
	h := onFriday(t)
	awb, id := startConv(h, tms.ReasonCustomerRefused)
	h.Send(id, "my neighbour refused it at the door. send it day after tomorrow evening")
	require.Equal(t, "WANT_OR_RETURN", lastTemplate(h.Get(id)))
	h.Send(id, "deliver it")
	assert.Equal(t, "PROPOSE_SUNDAY", lastTemplate(h.Get(id)))
	assert.Zero(t, h.WriteEvents(awb))
	h.Send(id, "yes")
	assertBooked(t, h, awb, "2026-12-28", "evening")
}

func TestPassedSlotProposals(t *testing.T) {
	at := func(hour, minute int) *enginetest.Harness {
		return enginetest.New(t, enginetest.Options{Now: istAt(22, hour, minute)}) // a Tuesday
	}
	t.Run("the next open slot today", func(t *testing.T) {
		h := at(13, 0)
		awb, id := startConv(h, tms.ReasonCustomerNotReachable)
		h.Send(id, "today morning")
		st := h.Get(id)
		assert.Equal(t, "PROPOSE_SLOT_OVER", lastTemplate(st))
		assert.Equal(t, []string{"Yes", "evening", "Wed, 23 Dec", "Thu, 24 Dec", "Fri, 25 Dec"}, lastChips(st))
		h.Send(id, "yes")
		assertBooked(t, h, awb, "2026-12-22", "afternoon")
	})
	t.Run("another day goes back to the slot they asked for", func(t *testing.T) {
		h := at(13, 0)
		awb, id := startConv(h, tms.ReasonCustomerNotReachable)
		h.Send(id, "today morning")
		h.Send(id, "no, tomorrow then")
		h.Send(id, "yes")
		assertBooked(t, h, awb, "2026-12-23", "morning")
	})
	t.Run("today is over", func(t *testing.T) {
		h := at(21, 30)
		awb, id := startConv(h, tms.ReasonCustomerNotReachable)
		r := h.Send(id, "tonight")
		assert.Equal(t, "ASK_SLOT_TODAY_OVER", lastTemplate(h.Get(id)))
		assert.Contains(t, r[0].Text, "Wed, 23 Dec")
		h.Send(id, "evening")
		h.Send(id, "yes")
		assertBooked(t, h, awb, "2026-12-23", "evening")
	})
	t.Run("only the open slots are offered", func(t *testing.T) {
		h := at(13, 0)
		_, id := startConv(h, tms.ReasonCustomerNotReachable)
		r := h.Send(id, "today")
		assert.Equal(t, "ASK_SLOT", lastTemplate(h.Get(id)))
		assert.Contains(t, r[0].Text, "afternoon or evening")
		assert.NotContains(t, r[0].Text, "morning")
	})
	t.Run("one slot left today", func(t *testing.T) {
		h := at(17, 0)
		for _, text := range []string{"today", "tonight"} {
			awb, id := startConv(h, tms.ReasonCustomerNotReachable)
			r := h.Send(id, text)
			assert.Equal(t, "PROPOSE_ONLY_SLOT", lastTemplate(h.Get(id)), text)
			assert.Contains(t, r[0].Text, "evening", text)
			assert.Zero(t, h.WriteEvents(awb), text)
			h.Send(id, "yes")
			assertBooked(t, h, awb, "2026-12-22", "evening")
		}
		_, id := startConv(h, tms.ReasonCustomerNotReachable)
		h.Send(id, "today")
		h.Send(id, "no, tomorrow")
		assert.Equal(t, "ASK_SLOT", lastTemplate(h.Get(id)), "evening was the agent's idea, not theirs")
	})
	t.Run("the slot closes between the read-back and the yes", func(t *testing.T) {
		h := at(19, 50)
		awb, id := startConv(h, tms.ReasonCustomerNotReachable)
		h.Send(id, "today evening")
		require.Equal(t, "REATTEMPT_CONFIRM", lastTemplate(h.Get(id)))
		h.Clock.Advance(20 * time.Minute)
		h.Send(id, "yes")
		assert.Zero(t, h.WriteEvents(awb), "a yes to today is not a yes to tomorrow")
		assert.Equal(t, "PROPOSE_SLOT_OVER", lastTemplate(h.Get(id)))
		h.Send(id, "yes")
		assertBooked(t, h, awb, "2026-12-23", "evening")
	})
	t.Run("the day passes before the slot is named", func(t *testing.T) {
		h := at(10, 0)
		awb, id := startConv(h, tms.ReasonCustomerNotReachable)
		h.Send(id, "tomorrow")
		h.Clock.Advance(48 * time.Hour)
		h.Send(id, "evening")
		assert.Equal(t, "PROPOSE_DAY_OVER", lastTemplate(h.Get(id)))
		h.Send(id, "yes")
		assertBooked(t, h, awb, "2026-12-24", "evening")
	})
}

// Changing a booked delivery to a Sunday uses the same proposal and still
// counts as the one allowed amendment.
func TestAmendmentToSundayIsProposed(t *testing.T) {
	h := onFriday(t)
	awb, id := startConv(h, tms.ReasonCustomerNotReachable)
	h.Send(id, "tomorrow morning")
	h.Send(id, "yes")
	assertBooked(t, h, awb, "2026-12-26", "morning")
	h.Send(id, "please change it to sunday evening")
	assert.Equal(t, "PROPOSE_SUNDAY", lastTemplate(h.Get(id)))
	assert.Equal(t, 1, h.WriteEvents(awb))
	h.Send(id, "yes")
	sh, _ := h.Fake.Shipment(awb)
	assert.Equal(t, tms.NextAttempt{Date: "2026-12-28", Slot: "evening"}, *sh.NextAttempt)
	h.Send(id, "sorry, make it sunday morning")
	assert.Equal(t, "AMENDMENT_LIMIT", lastTemplate(h.Get(id)))
	assert.Equal(t, 2, h.WriteEvents(awb))
}

// A day only the LLM understood goes through the same proposal, and when the
// two readings differ on the slot alone, the agreed Sunday does too.
func TestLLMReadingsUseTheSameProposal(t *testing.T) {
	f := llmfake.New()
	onExtract(f, "same time as my gym on the last day of the weekend", ext("en", "reschedule", "sunday", "evening", 0.9))
	onExtract(f, "sundy evng", ext("en", "reschedule", "sunday", "morning", 0.9)) // rules: evening
	h := enginetest.New(t, enginetest.Options{Now: istAt(25, 10, 30), LLM: f, LLMMode: engine.LLMModeFallback})

	awb, id := startConv(h, tms.ReasonCustomerNotReachable)
	h.Send(id, "same time as my gym on the last day of the weekend")
	tr := lastTrace(t, h, id)
	require.NotNil(t, tr.LLM)
	assert.True(t, tr.LLM.Used)
	assert.Equal(t, "PROPOSE_SUNDAY", lastTemplate(h.Get(id)))
	require.NotNil(t, tr.DateProposal)
	assert.Equal(t, "2026-12-27", tr.DateProposal.RequestedDate)
	assert.Zero(t, h.WriteEvents(awb))
	h.Send(id, "yes")
	assertBooked(t, h, awb, "2026-12-28", "evening")

	awb, id = startConv(h, tms.ReasonCustomerNotReachable)
	h.Send(id, "sundy evng")
	assert.True(t, hasCheck(lastTrace(t, h, id), "rules_vs_llm", false))
	assert.Equal(t, "ASK_SLOT_SUNDAY", lastTemplate(h.Get(id)))
	h.Send(id, "morning")
	h.Send(id, "yes")
	assertBooked(t, h, awb, "2026-12-28", "morning")
}
