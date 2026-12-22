package nlu_test

// "In N days" with N as digits or a number word in four languages. The
// window check (> 3 days) belongs to datewin, so the parser reports the
// offset as said. Phrasings are new.

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
)

func TestRelativeDayCounts(t *testing.T) {
	cases := []struct {
		text string
		off  int
		slot string
	}{
		{"in two days, evening", 2, "evening"},
		{"after one day in the morning", 1, "morning"},
		{"2 days later afternoon", 2, "afternoon"},
		{"Two days from now? no - say two days later, afternoon", 2, "afternoon"},
		{"teen din ke baad shaam ko", 3, "evening"},
		{"ek din baad subah", 1, "morning"},
		{"do din me dopahar", 2, "afternoon"},
		{"दो दिन बाद दोपहर में", 2, "afternoon"},
		{"एक दिन बाद शाम", 1, "evening"},
		{"ரெண்டு நாள் கழித்து காலை", 2, "morning"},
		{"இரண்டு நாள்ல மதியம்", 2, "afternoon"},
		{"rendu naal kazhichu saayangalam", 2, "evening"},
		{"four days later morning", 4, "morning"},
	}
	for _, c := range cases {
		r := nlu.Parse(c.text, nr)
		if assert.NotNil(t, r.Date, "%q: %v", c.text, r.Reasons) && assert.NotNil(t, r.Date.Offset, c.text) {
			assert.Equal(t, c.off, *r.Date.Offset, c.text)
		}
		if assert.NotNil(t, r.Slot, c.text) {
			assert.Equal(t, c.slot, *r.Slot, c.text)
		}
	}
}

func TestDayCountsNeedADirectionWord(t *testing.T) {
	// a duration is not a delivery day
	r := nlu.Parse("I was out for 2 days, come tomorrow evening", nr)
	if assert.NotNil(t, r.Date) && assert.NotNil(t, r.Date.Offset) {
		assert.Equal(t, 1, *r.Date.Offset, r.Reasons)
	}
	r = nlu.Parse("2 din ke liye bahar hoon, parso shaam aana", nr)
	if assert.NotNil(t, r.Date) && assert.NotNil(t, r.Date.Offset) {
		assert.Equal(t, 2, *r.Date.Offset, r.Reasons)
	}
	// indirect clock phrasing is left to the LLM: the rules abstain
	r = nlu.Parse("after 7 when I'm back from office", nr)
	assert.False(t, r.Confident, r.Reasons)
	assert.Nil(t, r.Slot)
}
