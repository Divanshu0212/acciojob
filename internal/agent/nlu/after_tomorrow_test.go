package nlu_test

// "After tomorrow" is never tomorrow: the first day it can mean is the day
// after. "Tomorrow after 5" and "tomorrow after lunch" are still tomorrow.

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
)

func TestAfterTomorrowIsNotTomorrow(t *testing.T) {
	for text, want := range map[string]int{
		"after tomorrow evening":                   2,
		"can you come after tmrw, morning is fine": 2,
		"kal ke baad shaam ko aana":                2,
		"kal ke baad dopahar me bhejna":            2,
		"कल के बाद सुबह भेज देना":                  2,
		"நாளைக்கு அப்புறம் காலையில வாங்க":    2,
		"நாளைக்கு பிறகு மாலை அனுப்புங்க":     2,
		"naalaikku apram kaalaila anuppunga": 2,
		"naalaiku piragu saayangaalam":       2,
		"day after tomorrow evening":         2,
		"tomorrow after 5 pm":                1,
		"tomorrow after lunch":               1,
		"kal lunch ke baad":                  1,
		"kal shaam office ke baad":           1,
		"कल शाम 6 बजे के बाद":                1,
		"நாளைக்கு மதியத்துக்கு அப்புறம்": 1,
	} {
		r := nlu.Parse(text, nr)
		require.NotNil(t, r.Date, text)
		require.NotNil(t, r.Date.Offset, text)
		assert.Equal(t, want, *r.Date.Offset, "%q: %v", text, r.Reasons)
	}
}

func TestDaysThatOnlyLimit(t *testing.T) {
	for text, want := range map[string]time.Weekday{
		"after thursday evening": time.Friday,
		"शुक्रवार के बाद शाम को": time.Saturday,
		"budhwar ke baad subah":          time.Thursday,
		"I'm home after monday, evening": time.Tuesday,
	} {
		r := nlu.Parse(text, nr)
		require.NotNil(t, r.Date, "%q: %v", text, r.Reasons)
		require.NotNil(t, r.Date.Weekday, text)
		assert.Equal(t, want, *r.Date.Weekday, "%q: %v", text, r.Reasons)
	}
	for _, text := range []string{"before thursday in the evening", "any day except friday, evening", "shukravar ke alawa kabhi bhi shaam ko", "வியாழனுக்கு முன்னாடி மாலை"} {
		r := nlu.Parse(text, nr)
		assert.Nil(t, r.Date, "%q: %v", text, r.Reasons)
		require.NotNil(t, r.Slot, text)
		assert.False(t, r.Confident, text)
	}
	r := nlu.Parse("I finish late, so come after, tomorrow is ok evening", nr)
	require.NotNil(t, r.Date)
	assert.Equal(t, 1, *r.Date.Offset, "a comma ends the limit: %v", r.Reasons)
}

// "kal" is also yesterday: "nobody came after yesterday" names no delivery day.
func TestSinceYesterdayIsNotADeliveryDay(t *testing.T) {
	for _, text := range []string{"kal ke baad koi nahi aaya", "कल के बाद कोई नहीं आया"} {
		r := nlu.Parse(text, nr)
		assert.Nil(t, r.Date, "%q: %v", text, r.Reasons)
	}
}
