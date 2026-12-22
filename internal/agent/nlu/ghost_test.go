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

// On an address NDR a complaint that names the house must not become the
// address; the address in the same message still counts.
func TestAttemptDisputeIsNotAnAddress(t *testing.T) {
	ctx := Context{Expected: ExpectAddress, ReasonCode: ReasonAddressIssue, City: "Pune"}
	for _, text := range []string{
		"Nobody came to my house yesterday",
		"I was at home, no one came to my flat",
		"no one called or visited, nobody came to the building",
		"koi nhi aaya mere flat pe",
		"मेरे मकान पर कोई नहीं आया",
	} {
		r := Parse(text, ctx)
		assert.Equal(t, IntentGhostDispute, r.Top(), text)
		if r.Address != nil {
			assert.Empty(t, r.Address.Line1, text)
		}
	}

	r := Parse("Nobody came to my house, the address is 47 Lake View Road, near Durga mandir, 560034", ctx)
	assert.Equal(t, IntentUpdateAddress, r.Top())
	assert.True(t, r.Flags.Ghost)
	if assert.NotNil(t, r.Address) {
		assert.Equal(t, "47 Lake View Road", r.Address.Line1)
		assert.Equal(t, "Durga mandir", r.Address.Landmark)
		assert.Equal(t, "560034", r.Address.Pincode)
	}
}
