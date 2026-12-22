package nlu

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// key is a mention without its spelling: "+2", "Thursday", "after:+1".
func mentionKeys(ms []DayMention) []string {
	out := []string{}
	for _, m := range ms {
		k := mentionKey(temporalMention{offset: m.Offset, wd: m.Weekday, latest: m.Latest})
		if m.Limit != "" {
			k = m.Limit + ":" + k
		}
		out = append(out, k)
	}
	return out
}

func TestDaysNamed(t *testing.T) {
	for text, want := range map[string][]string{
		"tomorrow evening":                             {"o1"},
		"evening please":                               {},
		"tomorrow, tomorrow evening":                   {"o1"},
		"day after tomorrow, I am travelling tomorrow": {"o2", "o1"},
		"parso shaam ko, kal ghar pe nahi rahunga":     {"o2", "o1"},
		"परसों शाम को, कल मैं बाहर हूँ":            {"o2", "o1"},
		"நாளை மறுநாள் மாலை, நாளை நான் ஊரில் இல்லை": {"o2", "o1"},
		"kal nahi, parso shaam":                             {"o2"},
		"not tomorrow, friday morning":                      {"wFriday"},
		"anytime after tomorrow, evening":                   {"after:o1"},
		"any evening except friday":                         {"except:wFriday"},
		"before thursday, in the morning":                   {"before:wThursday"},
		"kal ke baad kabhi bhi, shaam ko":                   {"after:o1"},
		"शुक्रवार के बाद शाम को":                            {"after:wFriday"},
		"after 2 days, evening":                             {"o2"},
		"I finish work late, so come after, tomorrow is ok": {"o1"},
	} {
		assert.Equal(t, want, mentionKeys(DaysNamed(text)), text)
	}
}

func TestDisputesBooking(t *testing.T) {
	for text, want := range map[string]bool{
		"This is the wrong day": true,
		"but I said Friday":     true,
		"maine parso bola tha":  true,
		"ye din galat hai":      true,
		"मैंने परसों कहा था":    true,
		"நான் வெள்ளிக்கிழமை சொன்னேன்": true,
		"naan velli kizhamai sonnen":         true,
		"please change it to friday evening": false,
		"parso kar do":                       false,
		"ok thanks":                          false,
		"நாளை மாலை வாங்க":                    false,
	} {
		assert.Equal(t, want, DisputesBooking(text), text)
	}
}
