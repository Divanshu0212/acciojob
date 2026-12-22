package nlu_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
)

// Customers explain which day does not suit them. That day is not the one
// they ask for, wherever it stands in the message.
func TestADayAwayIsNotTheDayAskedFor(t *testing.T) {
	for text, want := range map[string]struct {
		day  int
		slot string // "" = still to be asked
	}{
		"day after tomorrow evening, I'm travelling tomorrow":     {2, "evening"},
		"tomorrow I won't be home, come day after in the morning": {2, "morning"},
		"parso subah bhej do, kal main bahar hoon":                {2, "morning"},
		"kal shaam ghar pe nahi rahunga, parso dopahar ko aana":   {2, "afternoon"},
		"kal shaam main bahar hu, parso bhej dena":                {2, ""},
		"परसों शाम को भेजिए, कल मैं घर पर नहीं रहूँगा":            {2, "evening"},
		"நாளை மறுநாள் காலை வாங்க, நாளைக்கு நான் ஊர்ல இல்ல":        {2, "morning"},
		"today I'm busy, tomorrow afternoon works":                {1, "afternoon"},
	} {
		r := nlu.Parse(text, nr)
		require.NotNil(t, r.Date, "%q: %v", text, r.Reasons)
		require.NotNil(t, r.Date.Offset, text)
		assert.Equal(t, want.day, *r.Date.Offset, "%q: %v", text, r.Reasons)
		if want.slot == "" {
			assert.Nil(t, r.Slot, "%q: %v", text, r.Reasons)
		} else if assert.NotNil(t, r.Slot, text) {
			assert.Equal(t, want.slot, *r.Slot, "%q: %v", text, r.Reasons)
		}
	}
	// Being away explains the failed attempt here; the only day is the request.
	for _, text := range []string{"I'm travelling now, bring it tomorrow evening", "im out of town bring it tomorrow evening", "busy hu, kal shaam ko bhej do"} {
		r := nlu.Parse(text, nr)
		require.NotNil(t, r.Date, "%q: %v", text, r.Reasons)
		assert.Equal(t, 1, *r.Date.Offset, text)
		assert.Equal(t, "evening", *r.Slot, text)
	}
}
