package nlu_test

// "Mum refused it, she didn't know": a refusal by somebody who did not know
// about the order is no refusal by the customer.

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
)

func TestTheOneWhoRefusedDidNotKnow(t *testing.T) {
	for _, c := range []struct {
		text string
		off  int
		slot string
	}{
		{"mummy ne mana kar diya, unko pata nahi tha, order maine kiya hai. parso subah bhejna", 2, "morning"},
		{"पापा को पता नहीं था इसलिए मना किया, ऑर्डर मेरा है। कल शाम को भेजना", 1, "evening"},
		{"அம்மாவுக்கு தெரியாது, வேண்டாம்னு சொல்லிட்டாங்க, ஆர்டர் நான் தான் போட்டேன். நாளைக்கு காலைல அனுப்புங்க", 1, "morning"},
		{"amma ku theriyadhu, venaam nu sollitaanga, naan dhaan order panninen. naalai kaalai anupunga", 1, "morning"},
	} {
		r := nlu.Parse(c.text, ref)
		assert.Equal(t, nlu.IntentReschedule, r.Top(), "%q: %v", c.text, r.Reasons)
		assert.False(t, r.Has(nlu.IntentRefuseDontWant), "%q: %v", c.text, r.Reasons)
		if assert.NotNil(t, r.Date, c.text) && assert.NotNil(t, r.Date.Offset, c.text) {
			assert.Equal(t, c.off, *r.Date.Offset, c.text)
		}
		if assert.NotNil(t, r.Slot, c.text) {
			assert.Equal(t, c.slot, *r.Slot, c.text)
		}
	}
	// not knowing about the parcel does not undo a refusal said now
	for _, text := range []string{
		"mujhe pata nahi tha ye kya hai, nahi chahiye, wapas le jao", "पता नहीं था किसका है, हमें नहीं चाहिए",
		"இது என்னன்னு தெரியாது, எனக்கு வேண்டாம்", "my mom refused, tomorrow come and take it back",
	} {
		r := nlu.Parse(text, ref)
		assert.True(t, r.Has(nlu.IntentRefuseDontWant), "%q: %v", text, r.Reasons)
	}
	// the customer coming home is not a return
	r := nlu.Parse("I return from work at 7 pm tomorrow", nr)
	assert.False(t, r.Has(nlu.IntentRefuseDontWant), r.Reasons)
	r = nlu.Parse("return it from my home tomorrow", ref)
	assert.True(t, r.Has(nlu.IntentRefuseDontWant), r.Reasons)
}
