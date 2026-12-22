package nlu

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A phone number next to an address is not part of it: the address is read
// back and written to the TMS.
func TestAPhoneNumberIsNotPartOfTheAddress(t *testing.T) {
	for _, c := range []struct{ text, line1, landmark, pin string }{
		{"ghar 221 Test Road, number 9876500001, pincode 400050", "ghar 221 Test Road", "", "400050"},
		{"Flat 12, Green Residency, call me on 9876500001, 400050", "Flat 12, Green Residency", "", "400050"},
		{"my number is 98765 00001, flat 3B Rose Villa, Linking Road, 400050", "flat 3B Rose Villa, Linking Road", "", "400050"},
		{"House 12, Gandhi Nagar mobile no. 98765-00001 pin 400050", "House 12, Gandhi Nagar", "", "400050"},
		{"House 12, Gandhi Nagar, near the temple, +91 9876500001, 400050", "House 12, Gandhi Nagar", "temple", "400050"},
		{"House 12, Gandhi Nagar 400050 98765 00001", "House 12, Gandhi Nagar", "", "400050"},
		{"15, காமராஜர் தெரு, போன் 9876500001, 600017", "15, காமராஜர் தெரு", "", "600017"},
		{"मकान 12, गांधी नगर, मेरा नंबर 9876500001 है, 226010", "मकान 12, गांधी नगर", "", "226010"},
	} {
		r := Parse(c.text, Context{ReasonCode: ReasonAddressIssue, Expected: ExpectAddress})
		require.NotNil(t, r.Address, c.text)
		assert.Equal(t, c.line1, r.Address.Line1, "%q %v", c.text, r.Reasons)
		assert.Equal(t, c.landmark, r.Address.Landmark, c.text)
		assert.Equal(t, c.pin, r.Address.Pincode, c.text)
	}
	assert.Equal(t, "221 Test Road", WithoutPhone("221 Test Road, number 9876500001"))
	assert.Equal(t, "221 Test Road, Phase 2", WithoutPhone("221 Test Road, Phase 2"))
}
