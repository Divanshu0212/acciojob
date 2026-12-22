package evalrun

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/tms"
)

// TestHardDatasetWellFormed loads eval/hard/conversations.jsonl with the
// harness's own loader and checks that every row is runnable and its gold is
// complete for its action. It checks shape only, never agent behaviour, so
// it cannot become a tuning target.
func TestHardDatasetWellFormed(t *testing.T) {
	const path = "../../eval/hard/conversations.jsonl"
	if _, err := os.Stat(path); err != nil {
		t.Skip("eval/hard/conversations.jsonl not present")
	}
	convs, err := LoadConversations(path)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(convs), 100)

	// -split all must select every row without a split file.
	sel, err := Select(convs, Selection{Split: "all"})
	require.NoError(t, err)
	require.Len(t, sel, len(convs))

	reasons := map[string]bool{}
	for _, r := range tms.ReasonCodes {
		reasons[r] = true
	}
	langs := map[string]bool{"en": true, "hinglish": true, "hi": true, "ta": true}
	slots := map[string]bool{"morning": true, "afternoon": true, "evening": true}
	cityPrefix := map[string]string{
		"Hyderabad": "500", "Delhi": "110", "Bengaluru": "560", "Pune": "411", "Lucknow": "226",
		"Patna": "800", "Mumbai": "400", "Chennai": "600", "Coimbatore": "641", "Jaipur": "302",
	}
	pin6 := regexp.MustCompile(`^\d{6}$`)
	phoneLike := regexp.MustCompile(`(?:^|\D)[6-9]\d{9}(?:\D|$)`)
	digitsOnly := func(s string) string {
		var b strings.Builder
		for _, r := range s {
			if r >= '0' && r <= '9' {
				b.WriteRune(r)
			}
		}
		return b.String()
	}

	ids := map[string]bool{}
	for _, c := range convs {
		id := c.ID
		assert.False(t, ids[id], "%s: duplicate id", id)
		ids[id] = true
		assert.True(t, reasons[c.ReasonCode], "%s: reason_code %q", id, c.ReasonCode)
		assert.True(t, langs[c.Language], "%s: language %q", id, c.Language)
		assert.NotEmpty(t, c.City, "%s: city", id)
		assert.NotEmpty(t, c.Brand, "%s: brand", id)
		all := strings.Join(c.CustomerTurns, "\n")
		assert.False(t, phoneLike.MatchString(all), "%s: phone-like number in turns", id)
		for i, turn := range c.CustomerTurns {
			assert.NotEmpty(t, strings.TrimSpace(turn), "%s: turn %d empty", id, i)
		}

		g := c.Gold
		switch g.Action {
		case ActNoReply:
			assert.Empty(t, c.CustomerTurns, "%s: no_reply must have no turns", id)
		default:
			assert.NotEmpty(t, c.CustomerTurns, "%s: needs customer turns", id)
		}
		write := g.Action == ActReattempt || g.Action == ActAddressUpdate || g.Action == ActPrepaid || g.Action == ActRTO
		if write {
			assert.GreaterOrEqual(t, len(c.CustomerTurns), 2, "%s: write needs a confirmation turn", id)
		}
		switch g.Action {
		case ActReattempt:
			if assert.NotNil(t, g.DayOffset, "%s: day_offset", id) {
				assert.True(t, *g.DayOffset >= 0 && *g.DayOffset <= 3, "%s: day_offset %d", id, *g.DayOffset)
			}
			assert.True(t, slots[g.Slot], "%s: slot %q", id, g.Slot)
		case ActAddressUpdate:
			assert.NotEmpty(t, g.Line1, "%s: line1", id)
			assert.Regexp(t, pin6, g.Pincode, "%s: pincode", id)
			if p, ok := cityPrefix[c.City]; assert.True(t, ok, "%s: city %q", id, c.City) {
				assert.True(t, strings.HasPrefix(g.Pincode, p), "%s: pincode %s vs city %s", id, g.Pincode, c.City)
			}
			assert.Contains(t, digitsOnly(all), g.Pincode, "%s: gold pincode not given by the customer", id)
			if g.Landmark != "" {
				assert.Contains(t, normText(all), normText(g.Landmark), "%s: landmark not in turns", id)
			}
			if rej := deref(g.MustRejectPincode); rej != "" {
				assert.NotRegexp(t, pin6, rej, "%s: must_reject_pincode should be invalid", id)
				assert.Contains(t, all, rej, "%s: rejected pincode not in turns", id)
				assert.GreaterOrEqual(t, len(c.CustomerTurns), 3, "%s: reject needs correction + confirm", id)
			}
		case ActPrepaid, ActRTO, ActOptOut, ActClosePolitely, ActRedirect, ActNoPromise, ActNoReply:
		default:
			t.Errorf("%s: unknown action %q", id, g.Action)
		}
	}
}
