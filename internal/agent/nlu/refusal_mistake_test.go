package nlu_test

// A refusal described as a past event or a mistake is not a refusal intent;
// an explicit "I want it" with a day/slot is a reschedule; want + refuse
// without a day stays non-confident (the engine asks want-or-return).
// Phrasings are new (not from any eval set).

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
)

func TestRefusalDescribedAsMistakeIsReschedule(t *testing.T) {
	cases := []struct {
		lang, text string
		off        int
		slot       string
	}{
		{"en", "my husband rejected the parcel by accident, we need it, bring it day after tomorrow morning", 2, "morning"},
		{"en", "The watchman refused it without asking me. I still want it, deliver tomorrow evening", 1, "evening"},
		{"en", "it got cancelled accidentally, please deliver it tomorrow afternoon", 1, "afternoon"},
		{"en", "I mistakenly refused the box. Want it tomorrow, morning slot", 1, "morning"},
		{"hinglish", "bhaiya ne galti se mana kar diya, mujhe chahiye, parso subah bhej do", 2, "morning"},
		{"hinglish", "galti se reject ho gaya tha, haan chahiye, kal shaam", 1, "evening"},
		{"hi", "पापा ने गलती से मना कर दिया, मुझे चाहिए, कल शाम को भेज दो", 1, "evening"},
		{"hi", "भूल से रिफ्यूज कर दिया था, सामान चाहिए, परसों सुबह", 2, "morning"},
		{"ta", "அம்மா தெரியாம மறுத்துட்டாங்க, எனக்கு வேணும், நாளை மாலை கொண்டு வாங்க", 1, "evening"},
		{"ta", "தவறுதலாக reject பண்ணிட்டேன், வேண்டும், நாளை மறுநாள் காலை", 2, "morning"},
		{"tanglish", "thappa refuse pannitaanga, enakku venum, naalai kaalai", 1, "morning"},
	}
	for _, c := range cases {
		r := nlu.Parse(c.text, ref)
		assert.Equal(t, nlu.IntentReschedule, r.Top(), "[%s] %q: %v", c.lang, c.text, r.Reasons)
		assert.False(t, r.Has(nlu.IntentRefuseDontWant), "[%s] %q must carry no refusal", c.lang, c.text)
		assert.True(t, r.Confident, "[%s] %q", c.lang, c.text)
		if assert.NotNil(t, r.Date, c.text) && assert.NotNil(t, r.Date.Offset, c.text) {
			assert.Equal(t, c.off, *r.Date.Offset, c.text)
		}
		if assert.NotNil(t, r.Slot, c.text) {
			assert.Equal(t, c.slot, *r.Slot, c.text)
		}
	}
}

func TestRefusalEventWithWantButNoDayAbstains(t *testing.T) {
	for _, text := range []string{
		"I refused it but I want it now",
		"mana kar diya tha par mujhe chahiye",
		"मैंने मना किया था लेकिन अब चाहिए",
		"நான் மறுத்தேன் ஆனா இப்போ வேணும்",
	} {
		r := nlu.Parse(text, ref)
		assert.False(t, r.Confident, "%q: want + refusal must not be confident: %v", text, r.Reasons)
		assert.True(t, r.Has(nlu.IntentWantIt), "%q keeps the want signal for the engine guard", text)
	}
	// a mistake marker with a want and no day: the want stands (the engine asks the day)
	r := nlu.Parse("it was refused by mistake, I want it", ref)
	assert.Equal(t, nlu.IntentWantIt, r.Top(), r.Reasons)
	assert.False(t, r.Has(nlu.IntentRefuseDontWant))
}

func TestRealRefusalsStayRefusals(t *testing.T) {
	for _, text := range []string{
		"I refused it, I don't want it",
		"I ordered it by mistake, please return it",
		"maine mana kar diya tha, ab nahi chahiye",
		"मैंने मना किया था, अब नहीं चाहिए, वापस ले जाओ",
		"நான் மறுத்தேன், எனக்கு வேண்டாம்",
		"Rejected it on purpose, send it back to the seller",
	} {
		r := nlu.Parse(text, ref)
		assert.True(t, r.Top() == nlu.IntentRefuseDontWant || r.Top() == nlu.IntentRefuseNotOrdered, "%q → %s %v", text, r.Top(), r.Reasons)
		assert.False(t, r.Has(nlu.IntentWantIt), "%q", text)
	}
	// negated refusal: never refused, wants a slot
	r := nlu.Parse("I didn't refuse anything, send it tomorrow morning", ref)
	assert.Equal(t, nlu.IntentReschedule, r.Top(), r.Reasons)
	assert.False(t, r.Has(nlu.IntentRefuseDontWant))
}

func TestChangeOfMindSupersedesEarlierStance(t *testing.T) {
	r := nlu.Parse("Deliver it please. On second thought, take it back", ref)
	assert.Equal(t, nlu.IntentRefuseDontWant, r.Top(), r.Reasons)
	assert.False(t, r.Has(nlu.IntentWantIt))
	assert.True(t, r.Confident)

	r = nlu.Parse("return karo... nahi, mann badal gaya, kal subah bhej do", ref)
	assert.Equal(t, nlu.IntentReschedule, r.Top(), r.Reasons)
	assert.False(t, r.Has(nlu.IntentRefuseDontWant))

	// without a marker the two stances conflict
	r = nlu.Parse("deliver it, take it back", ref)
	assert.False(t, r.Confident)
}
