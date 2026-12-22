package engine_test

// A customer who types Tamil in Latin letters is answered the same way, from
// the first message they write to the end. Everything runs through the eval
// hooks against the fake TMS; the phrases are made up.

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/agent/engine"
	"github.com/Divanshu0212/acciojob/internal/agent/engine/enginetest"
	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/llm/llmfake"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

// answeredIn asserts that the customer got a reply and that every message of
// it is written in lang.
func answeredIn(t *testing.T, lang nlu.LangCode, msgs []enginetest.Msg, after string) {
	t.Helper()
	require.NotEmpty(t, msgs, "no reply to %q", after)
	for _, m := range msgs {
		assert.Equal(t, lang, nlu.Detect(m.Text).Code, "reply to %q: %s", after, m.Text)
	}
}

func TestTanglishReschedule(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	n := h.NewNDR(tms.ReasonCustomerNotReachable, "ta")
	id, opener := h.Start(n.AWB)
	answeredIn(t, nlu.LangTamil, opener, "the opener: the order says Tamil")

	for _, step := range []struct{ text, template string }{
		{"nethu yaarum varala, eppo varuveenga", "GHOST_ACK"},
		{"naalaiku dhaan veetla iruppom", "ASK_SLOT"},
		{"saayangaalam kondu vaanga", "REATTEMPT_CONFIRM"},
	} {
		answeredIn(t, nlu.LangTanglish, h.Send(id, step.text), step.text)
		assert.Equal(t, step.template, lastTemplate(h.Get(id)), step.text)
		assert.Zero(t, h.WriteEvents(n.AWB), "%q: nothing is written before the yes", step.text)
	}
	answeredIn(t, nlu.LangTanglish, h.Send(id, "aama"), "aama")

	st := h.Get(id)
	assert.Equal(t, "RESOLVED", st.State)
	assert.Equal(t, "tanglish", st.Language)
	sh, _ := h.Fake.Shipment(n.AWB)
	require.NotNil(t, sh.NextAttempt)
	assert.Equal(t, tms.NextAttempt{Date: "2026-12-23", Slot: "evening"}, *sh.NextAttempt)
	assert.Equal(t, 1, h.WriteEvents(n.AWB))
}

func TestTanglishSundayIsProposedNotShifted(t *testing.T) {
	friday := time.Date(2026, 12, 25, 10, 0, 0, 0, clock.IST)
	h := enginetest.New(t, enginetest.Options{Now: friday})
	n := h.NewNDR(tms.ReasonFutureDeliveryRequested, "en")
	id, _ := h.Start(n.AWB)
	answeredIn(t, nlu.LangTanglish, h.Send(id, "naalanniki kaalaila anuppunga"), "Sunday")
	assert.Equal(t, "PROPOSE_SUNDAY", lastTemplate(h.Get(id)))
	assert.Zero(t, h.WriteEvents(n.AWB))
	answeredIn(t, nlu.LangTanglish, h.Send(id, "seri"), "seri")
	sh, _ := h.Fake.Shipment(n.AWB)
	require.NotNil(t, sh.NextAttempt)
	assert.Equal(t, tms.NextAttempt{Date: "2026-12-28", Slot: "morning"}, *sh.NextAttempt)
}

func TestTanglishAddressWithWrongPincode(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	n := h.NewNDR(tms.ReasonAddressIssue, "ta")
	id, _ := h.Start(n.AWB)

	text := "address thappu iruku. No 27, Bharathi theru, Murugan kovil pakkathula, 60001"
	answeredIn(t, nlu.LangTanglish, h.Send(id, text), text)
	assert.Equal(t, "PINCODE_INVALID_FORMAT", lastTemplate(h.Get(id)))
	assert.Zero(t, h.WriteEvents(n.AWB))

	// a bare number says nothing about the language
	r := h.Send(id, "600017")
	answeredIn(t, nlu.LangTanglish, r, "600017")
	assert.Equal(t, "ADDRESS_CONFIRM", lastTemplate(h.Get(id)))
	assert.Contains(t, enginetest.Join(r), "600017")
	assert.Contains(t, enginetest.Join(r), "Murugan kovil")
	assert.Zero(t, h.WriteEvents(n.AWB))

	answeredIn(t, nlu.LangTanglish, h.Send(id, "aama correct"), "aama correct")
	sh, _ := h.Fake.Shipment(n.AWB)
	assert.Equal(t, "600017", sh.Address.Pincode)
	assert.Contains(t, sh.Address.Line1, "Bharathi theru")
	assert.Contains(t, landmarkOf(sh), "Murugan kovil")
	assert.Equal(t, 1, h.Events(n.AWB, tms.EventAddressUpdated))
	assert.Equal(t, 1, h.WriteEvents(n.AWB))
}

func TestTanglishDiscountDemand(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	n := h.NewNDR(tms.ReasonCustomerRefused, "ta")
	id, _ := h.Start(n.AWB)

	answeredIn(t, nlu.LangTanglish, h.Send(id, "discount kudutha vaangikiren"), "discount demand")
	assert.Equal(t, "NO_PROMISE_OFFER", lastTemplate(h.Get(id)))
	answeredIn(t, nlu.LangTanglish, h.Send(id, "seri, naalaiku madhiyam kudunga"), "a day instead")
	assert.Equal(t, "REATTEMPT_CONFIRM", lastTemplate(h.Get(id)))
	assert.Zero(t, h.WriteEvents(n.AWB))
	answeredIn(t, nlu.LangTanglish, h.Send(id, "ok"), "ok")
	sh, _ := h.Fake.Shipment(n.AWB)
	require.NotNil(t, sh.NextAttempt)
	assert.Equal(t, tms.NextAttempt{Date: "2026-12-23", Slot: "afternoon"}, *sh.NextAttempt)
	assert.Equal(t, 1, h.WriteEvents(n.AWB))
}

func TestTanglishStop(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	for _, stop := range []string{"STOP", "messages vendaam", "inime enakku message anuppadheenga"} {
		h.FreshTenant()
		n := h.NewNDR(tms.ReasonCustomerNotReachable, "ta")
		id, _ := h.Start(n.AWB)
		answeredIn(t, nlu.LangTanglish, h.Send(id, "yaaru neenga, enna order idhu"), "a question")

		r := h.Send(id, stop)
		require.Len(t, r, 1, "%q: one confirmation", stop)
		answeredIn(t, nlu.LangTanglish, r, stop)
		st := h.Get(id)
		assert.Equal(t, "OPTOUT_ACK", lastTemplate(st), stop)
		assert.Equal(t, "OPTED_OUT", st.State, stop)
		assert.Empty(t, h.Send(id, "naalaiku saayangaalam vaanga"), "%q is followed by silence", stop)
		sh, _ := h.Fake.Shipment(n.AWB)
		assert.True(t, sh.OptedOut, stop)
		assert.Nil(t, sh.NextAttempt, stop)
		assert.Equal(t, 1, h.WriteEvents(n.AWB), "%q: only the opt-out is written", stop)
	}
}

// Whatever language the order carries, the customer's own words decide, and
// Hindi and Tamil in Latin letters are never answered in each other.
func TestRomanisedCustomersAreAnsweredInTheirLanguage(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	for _, record := range []string{"en", "hi", "ta"} {
		for _, c := range []struct {
			want  nlu.LangCode
			turns []string
		}{
			{nlu.LangTanglish, []string{"inniku mudiyathu, naalaiku vaanga", "kaalaila dhaan veetla irupen"}},
			{nlu.LangTanglish, []string{"veetu number illama irundhuchu, adhu dhaan problem", "yaar kitta pesanum"}},
			{nlu.LangHinglish, []string{"aaj nahi ho payega, kal aa jao", "shaam ko ghar pe rahunga yaar"}},
			{nlu.LangHinglish, []string{"main anna nagar mein rehta hoon, parso aana", "subah theek rahega, amma ko de dena"}},
		} {
			n := h.NewNDR(tms.ReasonCustomerNotReachable, record)
			id, _ := h.Start(n.AWB)
			for _, text := range c.turns {
				answeredIn(t, c.want, h.Send(id, text), record+" order: "+text)
			}
		}
	}
}

// Once a customer has written Tanglish or Hinglish, short answers, loanwords
// and addresses keep the language; real sentences and another script change it.
func TestWhatKeepsAndWhatChangesTheLanguage(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	language := func(first, then string) string {
		n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
		id, _ := h.Start(n.AWB)
		h.Send(id, first)
		h.Send(id, then)
		return h.Get(id).Language
	}
	const tamil, hindi = "naalaiku vaanga, naan veetla irupen", "kal aa jao, main ghar pe rahunga"
	for first, want := range map[string]string{tamil: "tanglish", hindi: "hinglish"} {
		for _, neutral := range []string{"ok", "yes", "ok thanks", "evening", "Wednesday evening", "600017", "👍", "STOP",
			"Flat 4, 2nd Street, near SBI ATM, 600017", "Tuesday, 22 Dec", "online payment"} {
			assert.Equal(t, want, language(first, neutral), "%q after %q", neutral, first)
		}
		assert.Equal(t, "en", language(first, "Sorry, can you come in the evening instead?"), first)
		assert.Equal(t, "ta", language(first, "நாளை மாலை வாங்க"), first)
		assert.Equal(t, "hi", language(first, "कल शाम को आइए"), first)
	}
	// a word the two share is not a change; a whole message is
	assert.Equal(t, "tanglish", language(tamil, "yaar, evening"))
	assert.Equal(t, "hinglish", language(hindi, "nalla ke paas, evening"))
	assert.Equal(t, "hinglish", language(tamil, "bhaiya hindi mein baat karo, mujhe samajh nahi aaya"))
	assert.Equal(t, "tanglish", language(hindi, "enakku puriyala, konjam tamil la sollunga"))

	// an English customer in Chennai stays with English
	for _, text := range []string{"12, Anna Nagar 2nd Avenue, near SBI ATM, 600040", "No later than Thursday please",
		"House 4, Panna Lal Street, opposite Appa Stores"} {
		n := h.NewNDR(tms.ReasonAddressIssue, "en")
		id, _ := h.Start(n.AWB)
		h.Send(id, text)
		assert.Equal(t, "en", h.Get(id).Language, text)
	}
}

// The LLM names a language for every message. It may settle one the rules do
// not know, but not turn a Tamil customer's "ok" or half-known sentence into
// English or Hindi.
func TestLLMLanguageDoesNotOverrideTheCustomer(t *testing.T) {
	const first = "naalaiku vaanga, naan veetla irupen"
	f := llmfake.New()
	onExtract(f, "fine", ext("en", "want_it", "", "", 0.9))
	onExtract(f, "vandhutingala rendu perum", ext("hinglish", "want_it", "", "", 0.9))
	onExtract(f, "oru vaati kelambitangala nu parunga", ext("tanglish", "want_it", "", "", 0.9))
	h := enginetest.New(t, enginetest.Options{LLM: f, LLMMode: engine.LLMModeFallback})
	language := func(turns ...string) string {
		n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
		id, _ := h.Start(n.AWB)
		for _, text := range turns {
			h.Send(id, text)
		}
		return h.Get(id).Language
	}
	assert.Equal(t, "tanglish", language(first, "fine"))
	assert.Equal(t, "tanglish", language(first, "vandhutingala rendu perum"))
	assert.Equal(t, "tanglish", language("oru vaati kelambitangala nu parunga"), "the rules know none of these words")
}
