package engine_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/agent/engine/enginetest"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

// The courier could not find the address and the customer only names a day:
// the address is asked for once before anything is booked.

func startAddress(h *enginetest.Harness, lang string) (tms.NDR, string) {
	n := h.NewNDR(tms.ReasonAddressIssue, lang)
	id, _ := h.Start(n.AWB)
	return n, id
}

// needsLandmark turns the NDR into one whose courier only lacks a landmark.
func needsLandmark(t *testing.T, h *enginetest.Harness, awb string) {
	t.Helper()
	tag, err := h.Pool.Exec(t.Context(), `UPDATE ndr_events SET courier_remark = 'Landmark needed' WHERE awb = $1`, awb)
	require.NoError(t, err)
	require.EqualValues(t, 1, tag.RowsAffected())
}

func TestAddressIsAskedForBeforeADayIsBooked(t *testing.T) {
	h := onFriday(t)
	for _, c := range []struct{ lang, day, address, line1, yes string }{
		{"en", "come tomorrow after 5 pm", "Flat 7C, Nandini Heights, Baner Road, near the post office, %s", "Flat 7C, Nandini Heights, Baner Road", "yes"},
		{"hinglish", "kal shaam ko bhej dena", "Makan 22, Shivaji Colony, hanuman mandir ke paas, %s", "Makan 22, Shivaji Colony", "haan sahi hai"},
		{"hi", "कल शाम को भेजिए", "मकान 22, शिवाजी कॉलोनी, हनुमान मंदिर के पास, %s", "मकान 22, शिवाजी कॉलोनी", "हाँ"},
		{"ta", "நாளைக்கு சாயங்காலம் வாங்க", "15, காமராஜர் தெரு, பள்ளி அருகில், %s", "15, காமராஜர் தெரு", "ஆமாம்"},
		{"ta", "naalaiku saayangaalam vaanga", "No 15, Kamarajar theru, school pakkathula, %s", "No 15, Kamarajar theru", "aama"},
	} {
		n, id := startAddress(h, c.lang)
		r := h.Send(id, c.day)
		assert.Equal(t, "ADDRESS_BEFORE_DELIVERY", lastTemplate(h.Get(id)), c.day)
		assert.Len(t, r, 1, c.day)
		assert.Zero(t, h.WriteEvents(n.AWB), c.day)

		h.Send(id, strings.Replace(c.address, "%s", n.Address.Pincode, 1))
		require.Equal(t, "ADDRESS_CONFIRM", lastTemplate(h.Get(id)), c.address)
		assert.Zero(t, h.WriteEvents(n.AWB), c.address)

		// the address is written, and the day they gave is offered, not lost
		h.Send(id, c.yes)
		st := h.Get(id)
		ts := templatesOf(st)
		assert.Equal(t, []string{"ADDRESS_DONE", "REATTEMPT_CONFIRM"}, ts[len(ts)-2:], c.yes)
		done := st.Messages[len(st.Messages)-2]
		assert.Empty(t, done.Chips, "one day is offered, not all of them")
		assert.NotContains(t, done.Text, addressDayQuestion[c.lang], "the next message asks about the day they gave")
		assert.Equal(t, "RESOLVED", st.State, "the saved address stands, whatever they answer now")
		require.NotNil(t, st.Outcome)
		assert.Equal(t, "address_update", st.Outcome.Action)
		assert.Equal(t, "written", st.Outcome.Status)
		sh, _ := h.Fake.Shipment(n.AWB)
		assert.Equal(t, c.line1, sh.Address.Line1)
		assert.Nil(t, sh.NextAttempt, "no day is booked without its own yes")
		assert.Equal(t, 1, h.WriteEvents(n.AWB))

		h.Send(id, c.yes)
		sh, _ = h.Fake.Shipment(n.AWB)
		if assert.NotNil(t, sh.NextAttempt, c.day) {
			assert.Equal(t, tms.NextAttempt{Date: "2026-12-26", Slot: "evening"}, *sh.NextAttempt, c.day)
		}
		assert.Equal(t, 2, h.WriteEvents(n.AWB), c.day)
	}
}

// The question reads the day back, so a yes to it books that day at once.
func TestYesToTheAddressQuestionBooksTheDay(t *testing.T) {
	h := onFriday(t)
	for _, c := range []struct{ lang, day, yes string }{
		{"en", "tomorrow morning please", "the address is correct"},
		{"hinglish", "kal subah aa jao", "address sahi hai"},
		{"hi", "कल सुबह", "पता सही है"},
		{"ta", "நாளை காலை", "முகவரி சரியா இருக்கு"},
		{"en", "tomorrow morning please", "YES"},
		{"en", "tomorrow at 11 am", "same address only"},
		{"hinglish", "kal 11 baje aa jao", "wahi address hai"},
		{"hi", "कल सुबह 11 बजे", "वही पता है"},
		{"ta", "நாளை காலை 11 மணிக்கு", "அதே முகவரி தான்"},
	} {
		n, id := startAddress(h, c.lang)
		h.Send(id, c.day)
		require.Equal(t, "ADDRESS_BEFORE_DELIVERY", lastTemplate(h.Get(id)), c.day)
		require.Zero(t, h.WriteEvents(n.AWB))
		h.Send(id, c.yes)
		assertBooked(t, h, n.AWB, "2026-12-26", "morning")
	}
}

// However the customer goes on, the question comes once and nobody is sent to
// a person for not answering it.
func TestAddressIsAskedForOnlyOnce(t *testing.T) {
	h := onFriday(t)
	for name, turns := range map[string][]string{
		"the same day again": {"tomorrow evening", "tomorrow evening"},
		"another slot":       {"tomorrow evening", "make it the morning"},
		"another day":        {"tomorrow evening", "no, Monday morning"},
		"no, then the day":   {"tomorrow evening", "no", "just come tomorrow evening"},
		"no, then it is ok":  {"tomorrow evening", "no", "the address is correct"},
		"day, then slot":     {"tomorrow", "evening", "evening"},
	} {
		n, id := startAddress(h, "en")
		for _, text := range turns {
			h.Send(id, text)
		}
		st := h.Get(id)
		asked := 0
		for _, tpl := range templatesOf(st) {
			if tpl == "ADDRESS_BEFORE_DELIVERY" {
				asked++
			}
		}
		assert.Equal(t, 1, asked, name)
		assert.Equal(t, "REATTEMPT_CONFIRM", lastTemplate(st), name)
		assert.Equal(t, "agent", st.Owner, name)
		require.Zero(t, h.WriteEvents(n.AWB), name)
		h.Send(id, "yes")
		assert.Equal(t, 1, h.Events(n.AWB, tms.EventReattemptScheduled), name)
		assert.Equal(t, 1, h.WriteEvents(n.AWB), name)
	}
}

func TestLandmarkIsAskedForBeforeADayIsBooked(t *testing.T) {
	h := onFriday(t)
	start := func() (tms.NDR, string) {
		n, id := startAddress(h, "en")
		needsLandmark(t, h, n.AWB)
		h.Send(id, "tomorrow evening")
		require.Equal(t, "LANDMARK_BEFORE_DELIVERY", lastTemplate(h.Get(id)))
		require.Zero(t, h.WriteEvents(n.AWB))
		return n, id
	}
	for text, want := range map[string]string{"near the old clock tower": "old clock tower", "Bismillah tailors": "Bismillah tailors"} {
		n, id := start()
		h.Send(id, text)
		require.Equal(t, "ADDRESS_CONFIRM", lastTemplate(h.Get(id)), text)
		h.Send(id, "yes")
		sh, _ := h.Fake.Shipment(n.AWB)
		assert.Equal(t, want, landmarkOf(sh), text)
		assert.Equal(t, n.Address.Line1, sh.Address.Line1, "the rest of the address stays")
		h.Send(id, "yes")
		assert.Equal(t, 1, h.Events(n.AWB, tms.EventReattemptScheduled), text)
	}
	n, id := start()
	h.Send(id, "yes")
	assertBooked(t, h, n.AWB, "2026-12-26", "evening")

	n, id = start()
	h.Send(id, "no landmark here") // the day is read back, nobody insists
	assert.Equal(t, "REATTEMPT_CONFIRM", lastTemplate(h.Get(id)))
	h.Send(id, "yes")
	assertBooked(t, h, n.AWB, "2026-12-26", "evening")

	// not knowing one is not a landmark called "I don't know"
	n, id = start()
	h.Send(id, "I don't know")
	assert.Equal(t, "LANDMARK_BEFORE_DELIVERY", lastTemplate(h.Get(id)))
	assert.Zero(t, h.WriteEvents(n.AWB))
}

// ASK_LANDMARK says "reply NO and we'll go ahead": so a no goes ahead.
func TestNoLandmarkGoesOnToTheDay(t *testing.T) {
	h := onFriday(t)
	for _, no := range []string{"no", "there is no landmark"} {
		n := h.NewNDR(tms.ReasonAddressIssue, "en")
		id, _ := h.Start(n.AWB)
		needsLandmark(t, h, n.AWB)
		_, err := h.Pool.Exec(t.Context(), `UPDATE conversations SET expected = 'landmark' WHERE id = $1`, id)
		require.NoError(t, err)
		h.Send(id, no)
		assert.Equal(t, "ASK_DATE_SLOT", lastTemplate(h.Get(id)), no)
		h.Send(id, "tomorrow evening")
		assert.Equal(t, "REATTEMPT_CONFIRM", lastTemplate(h.Get(id)), "%s: not asked again", no)
		h.Send(id, "yes")
		assertBooked(t, h, n.AWB, "2026-12-26", "evening")
	}
}

// An unbookable day is settled first; the address question follows the yes.
func TestAddressQuestionFollowsAnAgreedAlternative(t *testing.T) {
	h := onFriday(t)
	n, id := startAddress(h, "en")
	h.Send(id, "Sunday evening")
	require.Equal(t, "PROPOSE_SUNDAY", lastTemplate(h.Get(id)))
	r := h.Send(id, "yes")
	assert.Equal(t, "ADDRESS_BEFORE_DELIVERY", lastTemplate(h.Get(id)))
	assert.Contains(t, enginetest.Join(r), "28 Dec", "with the day they agreed to")
	assert.Zero(t, h.WriteEvents(n.AWB))
	h.Send(id, "yes")
	assertBooked(t, h, n.AWB, "2026-12-28", "evening")
}

// "Tomorrow evening" as the answer to the address read-back is no yes to the
// address, and no reason to drop it either.
func TestDayInsteadOfAYesKeepsTheAddress(t *testing.T) {
	h := onFriday(t)
	n, id := startAddress(h, "en")
	h.Send(id, "House 61, Teachers Colony, near the town hall, "+n.Address.Pincode)
	r := h.Send(id, "tomorrow evening")
	assert.Equal(t, "ADDRESS_CONFIRM", lastTemplate(h.Get(id)))
	assert.Contains(t, enginetest.Join(r), "House 61, Teachers Colony")
	assert.Zero(t, h.WriteEvents(n.AWB))
	h.Send(id, "yes")
	assert.Equal(t, 1, h.Events(n.AWB, tms.EventAddressUpdated))
	h.Send(id, "yes")
	assert.Equal(t, 1, h.Events(n.AWB, tms.EventReattemptScheduled))
	assert.Equal(t, 2, h.WriteEvents(n.AWB))
}

// After the address is saved the day is an offer: small talk leaves it, and a
// no keeps the saved address as the outcome.
func TestOfferedDayAfterTheAddressIsOptional(t *testing.T) {
	h := onFriday(t)
	saved := func() (tms.NDR, string) {
		n, id := startAddress(h, "en")
		h.Send(id, "tomorrow evening")
		h.Send(id, "Plot 14, Lotus Enclave, opposite the library, "+n.Address.Pincode)
		h.Send(id, "yes")
		require.Equal(t, "REATTEMPT_CONFIRM", lastTemplate(h.Get(id)))
		return n, id
	}
	n, id := saved()
	assert.Empty(t, h.Send(id, "thank you"))
	assert.Empty(t, h.Send(id, "thanks"))
	assert.Equal(t, "RESOLVED", h.Get(id).State)
	h.Send(id, "yes")
	assert.Equal(t, 1, h.Events(n.AWB, tms.EventReattemptScheduled), "still open to a yes")

	n, id = saved()
	h.Send(id, "no")
	st := h.Get(id)
	assert.Equal(t, "ASK_DATE_SLOT", lastTemplate(st))
	assert.Equal(t, "RESOLVED", st.State)
	require.NotNil(t, st.Outcome)
	assert.Equal(t, "address_update", st.Outcome.Action)
	assert.Equal(t, 1, h.WriteEvents(n.AWB))
	h.Send(id, "Monday morning")
	h.Send(id, "yes")
	sh, _ := h.Fake.Shipment(n.AWB)
	if assert.NotNil(t, sh.NextAttempt) {
		assert.Equal(t, tms.NextAttempt{Date: "2026-12-28", Slot: "morning"}, *sh.NextAttempt)
	}
}

// Only the day was given before the address: the time of day is asked for
// after it, and a yes to that question is not met with silence.
func TestKeptDayWithoutATimeIsAskedFor(t *testing.T) {
	h := onFriday(t)
	n, id := startAddress(h, "en")
	h.Send(id, "tomorrow")
	require.Equal(t, "ASK_SLOT", lastTemplate(h.Get(id)))
	h.Send(id, "Shop 3, Gandhi Chowk, near the bus stand, "+n.Address.Pincode)
	h.Send(id, "yes")
	assert.Equal(t, "ASK_SLOT", lastTemplate(h.Get(id)))
	assert.Len(t, h.Send(id, "yes"), 1, "asked again")
	assert.Equal(t, "RESOLVED", h.Get(id).State)
	h.Send(id, "evening")
	require.Equal(t, "REATTEMPT_CONFIRM", lastTemplate(h.Get(id)))
	h.Send(id, "yes")
	sh, _ := h.Fake.Shipment(n.AWB)
	if assert.NotNil(t, sh.NextAttempt) {
		assert.Equal(t, tms.NextAttempt{Date: "2026-12-26", Slot: "evening"}, *sh.NextAttempt)
	}
	assert.Equal(t, 2, h.WriteEvents(n.AWB))
}

// The other reasons book a day as before, and STOP wins over the question.
func TestAddressQuestionOnlyWhereItBelongs(t *testing.T) {
	h := onFriday(t)
	for _, reason := range []string{tms.ReasonCustomerNotReachable, tms.ReasonFutureDeliveryRequested, tms.ReasonCODNotReady, tms.ReasonCustomerRefused} {
		_, id := startConv(h, reason)
		h.Send(id, "deliver it tomorrow evening")
		assert.Equal(t, "REATTEMPT_CONFIRM", lastTemplate(h.Get(id)), reason)
	}
	n, id := startAddress(h, "en")
	h.Send(id, "tomorrow evening")
	h.Send(id, "STOP")
	assert.Equal(t, "OPTED_OUT", h.Get(id).State)
	assert.Zero(t, h.Events(n.AWB, tms.EventReattemptScheduled))
}

// addressDayQuestion is a piece of the sentence that says what the days under
// an updated address are for.
var addressDayQuestion = map[string]string{"en": "particular day", "hinglish": "khaas din", "hi": "खास दिन", "ta": "எந்த நாள்"}

// The days under an updated address come with the question they answer.
func TestUpdatedAddressSaysWhatTheDaysAreFor(t *testing.T) {
	h := onFriday(t)
	for lang, c := range map[string]struct{ address, yes string }{
		"en":       {"Flat 7C, Nandini Heights, Baner Road, near the post office, ", "yes"},
		"hinglish": {"Makan 22, Shivaji Colony, hanuman mandir ke paas, ", "haan sahi hai"},
		"hi":       {"मकान 22, शिवाजी कॉलोनी, हनुमान मंदिर के पास, ", "हाँ"},
		"ta":       {"15, காமராஜர் தெரு, பள்ளி அருகில், ", "ஆமாம்"},
	} {
		n, id := startAddress(h, lang)
		h.Send(id, c.address+n.Address.Pincode)
		h.Send(id, c.yes)
		st := h.Get(id)
		require.Equal(t, "ADDRESS_DONE", lastTemplate(st), lang)
		last := st.Messages[len(st.Messages)-1]
		assert.NotEmpty(t, last.Chips, lang)
		assert.Contains(t, last.Text, addressDayQuestion[lang], lang)
	}
}
