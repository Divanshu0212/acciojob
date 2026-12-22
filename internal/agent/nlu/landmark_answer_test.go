package nlu_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
)

// Asked for a landmark, people also answer that they have none, do not know,
// or ask back. None of that is a place.
func TestSentencesAreNotLandmarks(t *testing.T) {
	ctx := nlu.Context{Expected: nlu.ExpectLandmark, ReasonCode: nlu.ReasonAddressIssue}
	for _, text := range []string{
		"I don't know", "I don't have a landmark", "not sure", "nothing nearby", "which landmark", "let me check",
		"thanks", "same address only", "wait",
		"mujhe nahi maloom", "ruko thoda", "kaunsa landmark",
		"मुझे मालूम नहीं", "रुकिए", "पास में कुछ नहीं",
		"எனக்கு தெரியாது", "லேண்ட்மார்க் எதுவும் இல்லை",
		"enakku theriyadhu", "pakkathula onnum illa",
	} {
		r := nlu.Parse(text, ctx)
		if r.Address != nil {
			assert.Empty(t, r.Address.Landmark, "%q: %v", text, r.Reasons)
		}
	}
}

func TestBareLandmarksAreStillRead(t *testing.T) {
	ctx := nlu.Context{Expected: nlu.ExpectLandmark, ReasonCode: nlu.ReasonAddressIssue}
	for text, want := range map[string]string{
		"Gupta sweets":         "Gupta sweets",
		"the old water tank":   "the old water tank",
		"behind the bus depot": "bus depot",
		"शिव मंदिर":            "शिव मंदिर",
		"பிள்ளையார் கோயில்":              "பிள்ளையார் கோயில்",
		"Amman kovil pakkathula":         "Amman kovil",
		"near the same shop as petrol p": "same shop as petrol p",
	} {
		r := nlu.Parse(text, ctx)
		if assert.NotNil(t, r.Address, "%q: %v", text, r.Reasons) {
			assert.Equal(t, want, r.Address.Landmark, text)
			assert.Equal(t, nlu.IntentUpdateAddress, r.Top(), text)
		}
	}
}
