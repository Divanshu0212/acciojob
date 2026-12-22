package nlu_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
)

// In an address conversation every message is searched for an address. The
// number of a clock time is no house number.
func TestATimeIsNotAnAddress(t *testing.T) {
	for _, exp := range []nlu.Expected{nlu.ExpectAddress, nlu.ExpectLandmark, nlu.ExpectConfirm, nlu.ExpectDateSlot} {
		ctx := nlu.Context{Expected: exp, ReasonCode: nlu.ReasonAddressIssue}
		for _, text := range []string{
			"come tomorrow after 5 pm", "tomorrow after 6", "come to my house tomorrow after 5 pm", "deliver tomorrow at 11 am",
			"Friday 4 pm works", "between 4 and 6 tomorrow", "free tomorrow post 6ish", "send it on 26th evening", "after 2 days in the evening",
			"kal 6 baje ke baad aana", "kal shaam 5 baje bhejo", "main kal 5 baje milunga",
			"कल शाम 6 बजे के बाद आइए", "परसों 11 बजे भेजिए",
			"நாளைக்கு 6 மணிக்கு மேல வாங்க", "naalaiku 6 mani ku mela vaanga",
		} {
			r := nlu.Parse(text, ctx)
			assert.Nil(t, r.Address, "%s: %q %v", exp, text, r.Reasons)
			assert.Equal(t, nlu.IntentReschedule, r.Top(), "%s: %q", exp, text)
			assert.False(t, nlu.PlausibleLine1(text), text)
		}
	}
}

func TestATimeNextToAnAddressIsLeftOutOfIt(t *testing.T) {
	ctx := nlu.Context{Expected: nlu.ExpectAddress, ReasonCode: nlu.ReasonAddressIssue}
	for text, want := range map[string]nlu.AddressExpr{
		"Flat 21, Orchid Apartments, 560034, come tomorrow after 5 pm": {Line1: "Flat 21, Orchid Apartments", Pincode: "560034", PincodeValidFormat: true},
		"Flat 21, Orchid Apartments, come after 5 pm, 560034":          {Line1: "Flat 21, Orchid Apartments", Pincode: "560034", PincodeValidFormat: true},
		"Makan 8, Subhash Nagar, 302001 kal 5 baje aana":               {Line1: "Makan 8, Subhash Nagar", Pincode: "302001", PincodeValidFormat: true},
		// names that hold a day or a time of day are names
		"14, Evening Colony, near Friday Mosque, 560034":       {Line1: "14, Evening Colony", Landmark: "Friday Mosque", Pincode: "560034", PincodeValidFormat: true},
		"9, Morning Glory, 26th Main Road, 560034":             {Line1: "9, Morning Glory, 26th Main Road", Pincode: "560034", PincodeValidFormat: true},
		"5th floor, Sunday Bazaar building, Sector 6, 560034":  {Line1: "5th floor, Sunday Bazaar building, Sector 6", Pincode: "560034", PincodeValidFormat: true},
		"House 6, 7th Cross, opposite Evening Bakery, 560034.": {Line1: "House 6, 7th Cross", Landmark: "Evening Bakery", Pincode: "560034", PincodeValidFormat: true},
	} {
		r := nlu.Parse(text, ctx)
		if assert.NotNil(t, r.Address, text) {
			assert.Equal(t, want, *r.Address, "%q %v", text, r.Reasons)
		}
	}
}
