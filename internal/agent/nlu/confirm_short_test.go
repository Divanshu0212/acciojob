package nlu_test

// Short confirmations after a confirm-back: SMS spellings, "ji"/"bhai"
// fillers, Tamil politeness suffixes, emoji. In confirm context a short yes
// is confirm_yes and is never read as address text (even for an
// ADDRESS_ISSUE conversation, where every message is scanned for an
// address). Phrasings are new.

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
)

var cfAddr = nlu.Context{Expected: nlu.ExpectConfirm, ReasonCode: nlu.ReasonAddressIssue}

func TestShortConfirmationIsYes(t *testing.T) {
	for _, text := range []string{
		"haan ji theek hai", "ha bilkul", "ji haa sahi", "theek h", "sahi h bhai", "correct hai ji",
		"yup looks good", "yess", "okk done", "👍", "yes that is right", "ya its correct",
		"हाँ जी, ठीक है", "हा सही है", "जी बिल्कुल सही",
		"சரிங்க", "ஆமாங்க சரி", "இப்ப சரி", "seringa", "aamanga correct",
	} {
		for _, ctx := range []nlu.Context{cf, cfAddr} {
			r := nlu.Parse(text, ctx)
			assert.Equal(t, nlu.IntentConfirmYes, r.Top(), "%q (%s): %v", text, ctx.ReasonCode, r.Reasons)
			assert.True(t, r.Confident, "%q (%s)", text, ctx.ReasonCode)
			assert.Equal(t, nlu.Yes, r.YesNo, "%q", text)
			assert.Nil(t, r.Address, "%q (%s): a short yes is never address text", text, ctx.ReasonCode)
		}
	}
}

func TestShortConfirmationBoundaries(t *testing.T) {
	// a no is a no
	for _, text := range []string{"no not correct", "nahi sahi nahi hai", "இல்லை தவறு", "गलत है"} {
		r := nlu.Parse(text, cfAddr)
		assert.Equal(t, nlu.No, r.YesNo, "%q", text)
		assert.NotEqual(t, nlu.IntentConfirmYes, r.Top(), "%q", text)
	}
	// a yes with new information keeps the information
	r := nlu.Parse("haan but make it evening", cf)
	assert.NotNil(t, r.Slot, "slot kept")
	r = nlu.Parse("ok, flat 12 B Rose Villa", cfAddr)
	if assert.NotNil(t, r.Address) {
		assert.Contains(t, r.Address.Line1, "12")
	}
	// "No 8" is a door number, not a no
	r = nlu.Parse("No 8, Kamarajar street, near water tank, 600 045", nlu.Context{Expected: nlu.ExpectAddress, ReasonCode: nlu.ReasonAddressIssue})
	assert.Equal(t, nlu.NoAnswer, r.YesNo, r.Reasons)
	assert.Equal(t, nlu.IntentUpdateAddress, r.Top())
}
