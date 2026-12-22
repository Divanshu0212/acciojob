package engine_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/agent/engine/enginetest"
	"github.com/Divanshu0212/acciojob/internal/tms"
	"github.com/Divanshu0212/acciojob/internal/tms/tmsfake"
)

// "Wrong day" after a booking, and nothing else: the customer gets a
// question, not silence, and the correction replaces the booking.
func TestWrongDayAfterTheBookingIsAnswered(t *testing.T) {
	h := onFriday(t)
	for _, c := range []struct{ lang, day, yes, wrong, right string }{
		{"en", "tomorrow evening", "yes", "wrong day", "monday morning"},
		{"en", "tomorrow evening", "yes", "that's not right", "monday morning"},
		{"hinglish", "kal shaam ko", "haan", "galat din hai", "somvar subah"},
		{"hi", "कल शाम को", "हाँ", "दिन गलत है", "सोमवार सुबह"},
		{"ta", "நாளை மாலை", "ஆமாம்", "நாள் தப்பு", "திங்கள் காலை"},
		{"ta", "naalaiku saayangaalam", "aama", "naal thappu", "thingal kaalaila"},
	} {
		n := h.NewNDR(tms.ReasonCustomerNotReachable, c.lang)
		id, _ := h.Start(n.AWB)
		h.Send(id, c.day)
		h.Send(id, c.yes)
		require.Equal(t, "REATTEMPT_DONE", lastTemplate(h.Get(id)), c.day)

		require.Len(t, h.Send(id, c.wrong), 1, c.wrong)
		assert.Equal(t, "ASK_DATE_SLOT", lastTemplate(h.Get(id)), c.wrong)
		assert.Equal(t, 1, h.Events(n.AWB, tms.EventReattemptScheduled), "nothing changes before a new yes")

		h.Send(id, c.right)
		require.Equal(t, "REATTEMPT_CONFIRM", lastTemplate(h.Get(id)), c.right)
		h.Send(id, c.yes)
		assert.Equal(t, 2, h.Events(n.AWB, tms.EventReattemptScheduled), c.right)

		// the brand allows one amendment: after that a person takes over
		h.Send(id, c.wrong)
		assert.Equal(t, "HUMAN", h.Get(id).State, c.wrong)
	}
}

func TestWrongAfterOtherOutcomes(t *testing.T) {
	h := onFriday(t)
	n, id := startAddress(h, "en")
	h.Send(id, "Flat 7C, Nandini Heights, Baner Road, near the post office, "+n.Address.Pincode)
	h.Send(id, "yes")
	require.Equal(t, "ADDRESS_DONE", lastTemplate(h.Get(id)))
	h.Send(id, "that is incorrect")
	assert.Equal(t, "ASK_ADDRESS", lastTemplate(h.Get(id)))

	n = h.NewNDR(tms.ReasonCustomerRefused, "en")
	id, _ = h.Start(n.AWB)
	h.Send(id, "I never ordered this")
	h.Send(id, "yes")
	require.Equal(t, 1, h.WriteEvents(n.AWB))
	h.Send(id, "this is wrong")
	assert.Equal(t, "HUMAN", h.Get(id).State, "a return cannot be asked away: a person looks at it")
	assert.Equal(t, 1, h.WriteEvents(n.AWB))
}

// Small talk after a booking still gets no reply.
func TestThanksAfterTheBookingStaysQuiet(t *testing.T) {
	h := onFriday(t)
	n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	id, _ := h.Start(n.AWB)
	h.Send(id, "tomorrow evening")
	h.Send(id, "yes")
	for _, s := range []string{"thanks", "ok thank you", "great, I told my wife", "👍"} {
		assert.Empty(t, h.Send(id, s), s)
	}
	assert.Equal(t, "RESOLVED", h.Get(id).State)
}

// The TMS booked it but the answer never came: the trace says so instead of
// showing a 200 nobody received.
func TestTraceShowsALostAnswer(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	id, _ := h.Start(n.AWB)
	h.Send(id, "tomorrow evening")
	h.Fake.Chaos().Set(tmsfake.Faults{PLostResponse: 1, WritesOnly: true})
	h.Send(id, "yes")
	h.Fake.Chaos().Set(tmsfake.Faults{})
	require.Equal(t, 1, h.Events(n.AWB, tms.EventReattemptScheduled))
	require.Equal(t, "RESOLVED", h.Get(id).State)
	trs := traces(t, h, id)
	last := trs[len(trs)-1]
	var write int
	for _, c := range last.TMSCalls {
		if c.Method == "POST" {
			write = c.Status
		}
	}
	assert.Zero(t, write, "0 reads as \"lost\" in the console")
	var checks []string
	for _, c := range last.Validation {
		checks = append(checks, c.Check)
	}
	assert.Contains(t, checks, "read_back")
}
