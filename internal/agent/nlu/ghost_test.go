package nlu

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSaysNobodyCame(t *testing.T) {
	cases := map[string]bool{
		"Nobody came to my house yesterday":   true,
		"your app is lying, no one visited":   true,
		"kal koi nahi aaya, main ghar pe tha": true,
		"koi nhi aaya":                        true, // SMS spelling
		"कल कोई नहीं आया":                     true,
		"நேற்று யாரும் வரவில்லை":              true,
		"yaarum varala sir":                   true,

		"nobody called me":            false,
		"I was at home the whole day": false,
		"koi call nahi aaya":          false,
		"कोई कॉल नहीं आया":            false,
		"யாரும் அழைக்கவில்லை":         false,
		"tomorrow evening":            false,
		"":                            false,
	}
	for text, want := range cases {
		assert.Equal(t, want, SaysNobodyCame(text), text)
		if want {
			assert.True(t, Parse(text, Context{Expected: ExpectDateSlot}).Flags.Ghost, "also a dispute: %s", text)
		}
	}
}
