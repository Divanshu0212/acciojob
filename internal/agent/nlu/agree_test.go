package nlu_test

// A read-back is answered in many more ways than "yes". Agreement counts only
// as the whole message, and only as the answer to a read-back.

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
)

func TestAgreementIsAYesToAReadBack(t *testing.T) {
	for _, text := range []string{
		"that works for me", "great, thanks", "suits me", "good", "that will do", "no problem", "no issues", "please do",
		"book it", "agreed", "right", "Y", "sounds great", "yeah lets do that", "awesome bro",
		"badhiya", "koi dikkat nahi", "chal jayega bhai", "haan ji manzoor hai", "accha hai, book kar do",
		"बढ़िया", "कोई दिक्कत नहीं", "जी, बहुत अच्छा", "मंज़ूर है", "मंजूर है",
		"நல்லது", "பரவாயில்லை", "அப்படியே பண்ணுங்க", "எனக்கு பிரச்சனை இல்லை",
		"super", "paravailla", "adhu nalla irukkum", "apdiye pannunga",
	} {
		for _, ctx := range []nlu.Context{cf, cfAddr} {
			r := nlu.Parse(text, ctx)
			assert.Equal(t, nlu.IntentConfirmYes, r.Top(), "%q (%s): %v", text, ctx.ReasonCode, r.Reasons)
			assert.True(t, r.Confident, "%q (%s)", text, ctx.ReasonCode)
			assert.Equal(t, nlu.Yes, r.YesNo, "%q", text)
			assert.Nil(t, r.Address, "%q (%s)", text, ctx.ReasonCode)
		}
	}
}

func TestAgreementWordsBesideAnythingElseAreNoYes(t *testing.T) {
	for _, text := range []string{
		"does not work for me", "that won't work", "not good", "no good", "great, still not delivered", "is that good", "works?",
		"will that do", "very good service, still no parcel", "nothing works with you people", "cool, but make it morning",
		"works only in the morning", "good morning", "good, who is this", "thanks", "accha",
		"badhiya nahi hai", "accha nahi laga", "मंज़ूर नहीं", "अच्छा नहीं है", "நல்லா இல்லை", "nalla illa",
	} {
		r := nlu.Parse(text, cf)
		assert.NotEqual(t, nlu.IntentConfirmYes, r.Top(), "%q: %v", text, r.Reasons)
		assert.NotEqual(t, nlu.Yes, r.YesNo, "%q: %v", text, r.Reasons)
	}
}

func TestAgreementIsOnlyReadAfterAReadBack(t *testing.T) {
	for _, text := range []string{"great", "works for me", "no issues", "good", "badhiya"} {
		r := nlu.Parse(text, nr)
		assert.NotEqual(t, nlu.Yes, r.YesNo, "%q: %v", text, r.Reasons)
	}
}
