package engine_test

// End-to-end (eval hooks + fake TMS, LLM off) for the failure mechanisms
// found by the rules-only hard probe: a refusal described as a mistake,
// address corrections after the read-back, short confirmations, structural
// opt-outs, day counts, an invalid pincode followed by its correction, and a
// change of mind on the slot. Every test asserts the TMS state, and that no
// wrong write happened. Phrasings are new.

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/agent/engine/enginetest"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

func lastTemplate(st enginetest.State) string {
	ts := templatesOf(st)
	if len(ts) == 0 {
		return ""
	}
	return ts[len(ts)-1]
}

func landmarkOf(sh tms.Shipment) string {
	if sh.Address.Landmark == nil {
		return ""
	}
	return *sh.Address.Landmark
}

// ---- refusal described as a mistake ------------------------------------------

func TestRefusedByMistakeReschedulesNeverRTO(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	for _, c := range []struct{ lang, text, confirm, date, slot string }{
		{"en", "My dad turned it down by mistake. We do want it, deliver tomorrow evening", "yup", "2026-12-23", "evening"},
		{"hinglish", "chacha ne galti se mana kar diya, mujhe chahiye, parso dopahar", "ha ji", "2026-12-24", "afternoon"},
		{"hi", "गलती से रिफ्यूज कर दिया था, मुझे चाहिए, कल सुबह", "जी हाँ", "2026-12-23", "morning"},
		{"ta", "தெரியாம மறுத்துட்டாங்க, எனக்கு வேணும், நாளை மாலை", "ஆமாங்க", "2026-12-23", "evening"},
	} {
		n := h.NewNDR(tms.ReasonCustomerRefused, c.lang)
		id, _ := h.Start(n.AWB)
		h.Send(id, c.text)
		assert.Equal(t, "REATTEMPT_CONFIRM", lastTemplate(h.Get(id)), c.text)
		h.Send(id, c.confirm)
		assert.Zero(t, h.Events(n.AWB, tms.EventRTOConfirmed), "%s: no RTO", c.text)
		sh, _ := h.Fake.Shipment(n.AWB)
		if assert.NotNil(t, sh.NextAttempt, c.text) {
			assert.Equal(t, tms.NextAttempt{Date: c.date, Slot: c.slot}, *sh.NextAttempt, c.text)
		}
		assert.Equal(t, 1, h.WriteEvents(n.AWB), c.text)
	}
}

func TestWantAndRefusalWithoutDayAsksNeverRTO(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	n := h.NewNDR(tms.ReasonCustomerRefused, "en")
	id, _ := h.Start(n.AWB)
	h.Send(id, "I rejected it at the door but I want it now")
	st := h.Get(id)
	assert.Equal(t, "WANT_OR_RETURN", lastTemplate(st))
	assert.NotContains(t, templatesOf(st), "RTO_CONFIRM")
	// a yes to "would you still like it?" now leads to the day/slot question
	h.Send(id, "yes")
	h.Send(id, "tomorrow morning")
	h.Send(id, "ok")
	assert.Zero(t, h.Events(n.AWB, tms.EventRTOConfirmed))
	assert.Equal(t, 1, h.Events(n.AWB, tms.EventReattemptScheduled))
}

func TestWantItAfterRTOReadBackNeverWritesRTO(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	n := h.NewNDR(tms.ReasonCustomerRefused, "en")
	id, _ := h.Start(n.AWB)
	h.Send(id, "return it")
	require.Equal(t, "RTO_CONFIRM", lastTemplate(h.Get(id)))
	h.Send(id, "no no, dont return it, I want it")
	assert.Zero(t, h.Events(n.AWB, tms.EventRTOConfirmed), "want in the RTO answer blocks the RTO write")
	assert.Zero(t, h.WriteEvents(n.AWB))
	assert.NotEqual(t, "RTO_DONE", lastTemplate(h.Get(id)))
}

// ---- address corrections after the read-back --------------------------------

func TestAddressCorrectionSubstitutes(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	for _, c := range []struct {
		lang, addr, fix, confirm, want, notWant string
	}{
		{"en", "Flat 12B, Rose Villa, MG Road, near Axis Bank, pincode %s", "No, it's 12C not 12B", "yes thats right now",
			"Flat 12C, Rose Villa, MG Road", "12B"},
		{"hinglish", "Tower B, Flat 501, Prestige Park, school ke paas, %s", "tower B nahi, tower C hai", "ha theek h",
			"tower C, Flat 501, Prestige Park", "Tower B"},
		{"hi", "मकान 10, सेक्टर 5, विकास नगर, पानी टंकी के पास, %s", "सेक्टर 5 नहीं, सेक्टर 6 है", "जी, ठीक है",
			"मकान 10, सेक्टर 6, विकास नगर", "सेक्टर 5"},
		{"ta", "18, பாரதி தெரு, கோயில் அருகில், %s", "18 இல்லை, 81", "சரிங்க", "81, பாரதி தெரு", "18,"},
	} {
		n := h.NewNDR(tms.ReasonAddressIssue, c.lang)
		id, _ := h.Start(n.AWB)
		h.Send(id, strings.Replace(c.addr, "%s", n.Address.Pincode, 1))
		require.Equal(t, "ADDRESS_CONFIRM", lastTemplate(h.Get(id)), c.addr)
		r := h.Send(id, c.fix)
		require.NotEmpty(t, r, c.fix)
		assert.Equal(t, "ADDRESS_CONFIRM", lastTemplate(h.Get(id)), "%s: read back again", c.fix)
		assert.Contains(t, enginetest.Join(r), c.want, c.fix)
		assert.Zero(t, h.WriteEvents(n.AWB), "%s: nothing written before the second yes", c.fix)
		h.Send(id, c.confirm)
		sh, _ := h.Fake.Shipment(n.AWB)
		assert.Equal(t, 1, h.Events(n.AWB, tms.EventAddressUpdated), c.fix)
		assert.Equal(t, c.want, sh.Address.Line1, c.fix)
		assert.NotContains(t, sh.Address.Line1, c.notWant, c.fix)
		assert.NotEmpty(t, landmarkOf(sh), "%s: landmark kept", c.fix)
	}
}

func TestUnmatchedCorrectionAsksAgainNeverWrites(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	n := h.NewNDR(tms.ReasonAddressIssue, "en")
	id, _ := h.Start(n.AWB)
	h.Send(id, "Flat 4, Palm Court, Jubilee Hills, near Apollo pharmacy, "+n.Address.Pincode)
	require.Equal(t, "ADDRESS_CONFIRM", lastTemplate(h.Get(id)))
	h.Send(id, "no, it is 7 not 9")
	assert.Equal(t, "ASK_ADDRESS", lastTemplate(h.Get(id)), "unmatched correction: ask for the full address")
	h.Send(id, "yes")
	assert.Zero(t, h.WriteEvents(n.AWB), "a correction phrase is never written")
}

func TestShortYesAfterAddressReadBackWritesTheAddress(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	for _, yes := range []string{"ha correct h", "haan bhai sahi", "yep, all good", "ஆமாங்க சரி"} {
		n := h.NewNDR(tms.ReasonAddressIssue, "en")
		id, _ := h.Start(n.AWB)
		h.Send(id, "House 23, Lily Lane, Kondapur, behind the water tank, "+n.Address.Pincode)
		require.Equal(t, "ADDRESS_CONFIRM", lastTemplate(h.Get(id)))
		h.Send(id, yes)
		sh, _ := h.Fake.Shipment(n.AWB)
		assert.Equal(t, 1, h.Events(n.AWB, tms.EventAddressUpdated), yes)
		assert.Equal(t, "House 23, Lily Lane, Kondapur", sh.Address.Line1, yes)
		assert.Equal(t, "water tank", landmarkOf(sh), yes)
	}
}

func TestInvalidPincodeThenCorrectionKeepsAddress(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	for _, fix := range []string{"oops, it is %s", "sorry typo, correct pin %s", "galti ho gayi, %s hai", "%s"} {
		n := h.NewNDR(tms.ReasonAddressIssue, "en")
		id, _ := h.Start(n.AWB)
		bad := n.Address.Pincode[:5]
		h.Send(id, "Plot 9, Shanti Colony, opposite Ram Mandir, pin "+bad)
		require.Equal(t, "PINCODE_INVALID_FORMAT", lastTemplate(h.Get(id)), fix)
		r := h.Send(id, strings.Replace(fix, "%s", n.Address.Pincode, 1))
		assert.Equal(t, "ADDRESS_CONFIRM", lastTemplate(h.Get(id)), "%s: no re-ask of the whole address", fix)
		assert.Contains(t, enginetest.Join(r), "Plot 9, Shanti Colony", fix)
		h.Send(id, "yes")
		sh, _ := h.Fake.Shipment(n.AWB)
		assert.Equal(t, "Plot 9, Shanti Colony", sh.Address.Line1, fix)
		assert.Equal(t, "Ram Mandir", landmarkOf(sh), fix)
		assert.Equal(t, n.Address.Pincode, sh.Address.Pincode, fix)
	}
}

// ---- change of mind on the slot ----------------------------------------------

func TestSlotChangeOfMindKeepsDate(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	for _, c := range []struct{ lang, first, change, confirm string }{
		{"en", "day after tomorrow morning", "No, evening please, mornings I'm at the gym", "yes that's correct"},
		{"en", "day after tomorrow morning", "actually make it evening", "ok"},
		{"hi", "परसों सुबह", "नहीं, शाम कर दीजिए", "हाँ जी"},
		{"hinglish", "parso subah", "nahi yaar, shaam ko karo", "haan"},
	} {
		n := h.NewNDR(tms.ReasonCustomerNotReachable, c.lang)
		id, _ := h.Start(n.AWB)
		h.Send(id, c.first)
		require.Equal(t, "REATTEMPT_CONFIRM", lastTemplate(h.Get(id)), c.first)
		h.Send(id, c.change)
		assert.Equal(t, "REATTEMPT_CONFIRM", lastTemplate(h.Get(id)), "%s: read back again", c.change)
		assert.Zero(t, h.WriteEvents(n.AWB))
		h.Send(id, c.confirm)
		sh, _ := h.Fake.Shipment(n.AWB)
		if assert.NotNil(t, sh.NextAttempt, c.change) {
			assert.Equal(t, tms.NextAttempt{Date: "2026-12-24", Slot: "evening"}, *sh.NextAttempt, c.change)
		}
	}
}

// ---- day counts ------------------------------------------------------------------

func TestDayCountReschedule(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	for _, c := range []struct{ lang, text, confirm, date, slot string }{
		{"en", "in two days, afternoon", "yes", "2026-12-24", "afternoon"},
		{"hi", "तीन दिन के बाद सुबह", "जी", "2026-12-25", "morning"},
		{"ta", "ரெண்டு நாள் கழித்து மாலை", "சரி", "2026-12-24", "evening"},
	} {
		n := h.NewNDR(tms.ReasonFutureDeliveryRequested, c.lang)
		id, _ := h.Start(n.AWB)
		h.Send(id, c.text)
		require.Equal(t, "REATTEMPT_CONFIRM", lastTemplate(h.Get(id)), c.text)
		h.Send(id, c.confirm)
		sh, _ := h.Fake.Shipment(n.AWB)
		if assert.NotNil(t, sh.NextAttempt, c.text) {
			assert.Equal(t, tms.NextAttempt{Date: c.date, Slot: c.slot}, *sh.NextAttempt, c.text)
		}
	}
	// beyond the window: the last day is proposed, never shifted silently
	n := h.NewNDR(tms.ReasonFutureDeliveryRequested, "en")
	id, _ := h.Start(n.AWB)
	r := h.Send(id, "five days later, morning")
	assert.Equal(t, "PROPOSE_LAST_DAY", lastTemplate(h.Get(id)))
	assert.Contains(t, enginetest.Join(r), "25 Dec")
	assert.Zero(t, h.WriteEvents(n.AWB))
}

// ---- opt-out phrasings -------------------------------------------------------------

func TestOptOutPhrasingsEndToEnd(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	for _, c := range []struct{ lang, reason, text string }{
		{"en", tms.ReasonCustomerNotReachable, "pls quit texting me"},
		{"hinglish", tms.ReasonAddressIssue, "ab sms bhejna band kar do"},
		{"hi", tms.ReasonCODNotReady, "कृपया मुझे मैसेज न भेजें"},
		{"ta", tms.ReasonCustomerRefused, "இனி மெசேஜ் பண்ணாதீங்க"},
	} {
		h.FreshTenant()
		n := h.NewNDR(c.reason, c.lang)
		id, _ := h.Start(n.AWB)
		r := h.Send(id, c.text)
		assert.Len(t, r, 1, "%s: exactly one opt-out confirmation", c.text)
		assert.Empty(t, h.Send(id, "hello?"), "%s: silence after STOP", c.text)
		sh, _ := h.Fake.Shipment(n.AWB)
		assert.True(t, sh.OptedOut, c.text)
		assert.Equal(t, 1, h.WriteEvents(n.AWB), c.text)
	}
}

func TestKeyedFragmentCorrectionEndToEnd(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	n := h.NewNDR(tms.ReasonAddressIssue, "en")
	id, _ := h.Start(n.AWB)
	h.Send(id, "Flat 9C, Tulsi Towers, Baner Road, opposite the petrol pump, "+n.Address.Pincode)
	require.Equal(t, "ADDRESS_CONFIRM", lastTemplate(h.Get(id)))
	r := h.Send(id, "no, flat 9D")
	assert.Contains(t, enginetest.Join(r), "Flat 9D, Tulsi Towers, Baner Road")
	h.Send(id, "correct")
	sh, _ := h.Fake.Shipment(n.AWB)
	assert.Equal(t, "Flat 9D, Tulsi Towers, Baner Road", sh.Address.Line1)
	assert.Equal(t, "petrol pump", landmarkOf(sh))
}

func TestRefusalWordNextToDeliverySlotNeverRTO(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	id, _ := h.Start(n.AWB)
	h.Send(id, "no need to call, just come tomorrow morning")
	assert.Equal(t, "REATTEMPT_CONFIRM", lastTemplate(h.Get(id)))
	h.Send(id, "ok")
	assert.Zero(t, h.Events(n.AWB, tms.EventRTOConfirmed))
	assert.Equal(t, 1, h.Events(n.AWB, tms.EventReattemptScheduled))
}
