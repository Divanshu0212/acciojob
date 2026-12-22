package nlu_test

// "I get home by 6, come after that": what the customer does at a time says
// which half of the day it is. And a time next to "my house" is no address.

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
)

var addrIssue = nlu.Context{Expected: nlu.ExpectNone, ReasonCode: nlu.ReasonAddressIssue}

func TestClockTimeReadFromTheCustomersDay(t *testing.T) {
	for _, c := range []struct{ text, slot string }{
		{"I reach home by 6 tomorrow, come after that", "evening"},
		{"tomorrow I return from work by 5, deliver after I am back", "evening"},
		{"kal main 7 baje tak ghar aa jaunga, uske baad bhejna", "evening"},
		{"kal office se 6 baje lautungi, tab bhej dena", "evening"},
		{"कल मैं 6 बजे घर पहुँचता हूँ, उसके बाद भेजिए", "evening"},
		{"நாளை 7 மணிக்கு வீட்டுக்கு வந்துடுவேன், அதுக்கு அப்புறம் அனுப்புங்க", "evening"},
		{"naalaikku 6 manikku veetuku vandhuduven, adhukku apram anuppunga", "evening"},
		{"I leave for office by 8 tomorrow, send before that", "morning"},
		{"kal 8 baje office nikalta hu, usse pehle bhejna", "morning"},
		{"कल 8 बजे ऑफिस निकल जाता हूँ, उससे पहले भेजना", "morning"},
		{"nalaiku 7 mani ku office kelambiduven, adhuku munnadi anupunga", "morning"},
	} {
		for _, ctx := range []nlu.Context{nr, addrIssue} {
			r := nlu.Parse(c.text, ctx)
			assert.Equal(t, nlu.IntentReschedule, r.Top(), "%q (%s): %v", c.text, ctx.ReasonCode, r.Reasons)
			if assert.NotNil(t, r.Slot, "%q: %v", c.text, r.Reasons) {
				assert.Equal(t, c.slot, *r.Slot, "%q: %v", c.text, r.Reasons)
			}
			if assert.NotNil(t, r.Date, "%q", c.text) && assert.NotNil(t, r.Date.Offset, "%q", c.text) {
				assert.Equal(t, 1, *r.Date.Offset, "%q", c.text)
			}
			assert.False(t, r.Confident, "%q: a reading from context is never a confident one", c.text)
		}
	}
	// nothing says which half of the day: no slot
	for _, text := range []string{
		"kal 7 ke baad", "I'll be home till 7 tomorrow", "tomorrow after 7",
		"I leave home by 7 and get home by 8 tomorrow",
	} {
		r := nlu.Parse(text, nr)
		assert.Nil(t, r.Slot, "%q: %v", text, r.Reasons)
	}
}

func TestATimeAtHomeIsNoAddress(t *testing.T) {
	for _, text := range []string{
		"I will be at my house after 6 pm tomorrow", "tomorrow after 5 pm my flat will be open",
		"nobody will be at the house, come after 2 days evening", "kal shaam 7 baje ghar pe hu",
		"कल शाम 7 बजे घर पर हूँ", "நாளை மாலை 6 மணிக்கு வீட்டில் இருப்பேன்",
	} {
		for _, ctx := range []nlu.Context{nr, addrIssue} {
			r := nlu.Parse(text, ctx)
			assert.Equal(t, nlu.IntentReschedule, r.Top(), "%q (%s): %v", text, ctx.ReasonCode, r.Reasons)
			assert.Nil(t, r.Address, "%q (%s)", text, ctx.ReasonCode)
		}
	}
	// a number that is no time is still a door number
	for _, text := range []string{"flat 12B Rose villa, come after 6 pm tomorrow", "come to house 7 after 6 pm"} {
		r := nlu.Parse(text, nr)
		assert.NotNil(t, r.Address, "%q: %v", text, r.Reasons)
	}
	// and a landmark given with the time is kept
	r := nlu.Parse("ghar shiv mandir ke paas hai, kal shaam 6 baje ghar pe rahunga", addrIssue)
	if assert.NotNil(t, r.Address, r.Reasons) {
		assert.Contains(t, r.Address.Landmark, "mandir")
	}
}
