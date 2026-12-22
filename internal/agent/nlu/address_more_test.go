package nlu_test

// Address extraction gaps (landmark cues in four languages, house numbers
// with slashes/dashes/"no", spaced pincodes, label prefixes), the line1
// plausibility check, and "X not Y" corrections applied as substitutions.
// Phrasings and addresses are invented here.

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
)

func TestAddressExtractionMoreShapes(t *testing.T) {
	cases := []struct {
		text, line1, landmark, pin string
	}{
		{"Flat 3/14, Sunrise Residency, behind Big Bazaar, pin 500 081", "3/14, Sunrise Residency", "Big Bazaar", "500081"},
		{"H.No 2-3-45, Amberpet, opp. govt school, 500013", "2-3-45", "govt school", "500013"},
		{"door no 21, Anna salai, opposite to bus depot, 600 002", "door no 21, Anna salai", "bus depot", "600002"},
		{"plot 88, MG road, right next to SBI ATM, 560 001", "plot 88, MG road", "SBI ATM", "560001"},
		{"B-204 Lake View Towers, right behind the mall, 411 014", "B-204 Lake View Towers", "mall", "411014"},
		{"address: room 4, sai chawl, station ke peechhe, 400 078", "room 4, sai chawl", "station", "400078"},
		{"new address: shop 6, Gandhi market, Hanuman mandir ke saamne, 226 018", "shop 6, Gandhi market", "Hanuman mandir", "226018"},
		{"मकान नंबर 45, सेक्टर 9, पेट्रोल पंप के ठीक सामने, 302 017", "सेक्टर 9", "पेट्रोल पंप", "302017"},
		{"नया पता: फ्लैट 7, गंगा अपार्टमेंट, शिव मंदिर के पीछे, 226016", "फ्लैट 7, गंगा अपार्टमेंट", "शिव मंदिर", "226016"},
		{"வீட்டு எண் 9, பாரதி தெரு, கோயில் பின்னாடி, 641 004", "பாரதி தெரு", "கோயில்", "641004"},
		{"No 15, Nehru street, school எதிர்ல, 600040", "No 15, Nehru street", "school", "600040"},
		{"டோர் நம்பர் 3, காமராஜர் சாலை, பஸ் ஸ்டாப் பக்கத்துல, 600 017", "காமராஜர் சாலை", "பஸ் ஸ்டாப்", "600017"},
	}
	for _, c := range cases {
		r := nlu.Parse(c.text, adr)
		assert.Equal(t, nlu.IntentUpdateAddress, r.Top(), "%q: %v", c.text, r.Reasons)
		assert.NotEqual(t, nlu.No, r.YesNo, "%q: a house-number \"no\" is not a no", c.text)
		assert.False(t, r.Flags.Stop, "%q", c.text)
		if !assert.NotNil(t, r.Address, c.text) {
			continue
		}
		assert.Contains(t, r.Address.Line1, c.line1, c.text)
		assert.Contains(t, r.Address.Landmark, c.landmark, c.text)
		assert.Equal(t, c.pin, r.Address.Pincode, c.text)
		assert.True(t, r.Confident, "%q", c.text)
	}
}

func TestPlausibleLine1(t *testing.T) {
	for _, s := range []string{"Flat 9D, Lotus Heights", "No 8, Gandhi street", "गली 3, शास्त्री नगर", "47, காமராஜர் தெரு",
		"door no 5 main road", "H.No 2-3-45, Amberpet", "Room 4, Sai Chawl"} {
		assert.True(t, nlu.PlausibleLine1(s), s)
	}
	for _, s := range []string{"flat is 4C not 4B", "ha correct h", "सेक्टर 5 नहीं, सेक्टर 6", "18 இல்லை 81", "yes",
		"correct hai", "wrong flat 9D", "302", "haan bhai sahi", "tower B nahi tower C"} {
		assert.False(t, nlu.PlausibleLine1(s), s)
	}
}

func TestApplyCorrection(t *testing.T) {
	cases := []struct {
		text    string
		fields  []string
		field   int
		updated string
	}{
		{"No, it's 12C not 12B", []string{"Flat 12B, Rose Villa, MG Road", "", "560001"}, 0, "Flat 12C, Rose Villa, MG Road"},
		{"tower B nahi, tower C hai", []string{"Tower B, Flat 501, Prestige Park", "", "560076"}, 0, "tower C, Flat 501, Prestige Park"},
		{"सेक्टर 5 नहीं, सेक्टर 6", []string{"मकान 10, सेक्टर 5, विकास नगर", "", "226010"}, 0, "मकान 10, सेक्टर 6, विकास नगर"},
		{"18 இல்லை, 81", []string{"18, பாரதி தெரு", "", "600017"}, 0, "81, பாரதி தெரு"},
		{"not 3rd cross but 4th cross", []string{"No 6, 3rd cross, Indiranagar", "", "560038"}, 0, "No 6, 4th cross, Indiranagar"},
		{"B wing instead of A wing", []string{"A wing, flat 22, Silver Oak", "", "411014"}, 0, "B wing, flat 22, Silver Oak"},
		{"landmark is Axis bank not HDFC bank", []string{"Flat 2, Palm Court", "HDFC bank", "500081"}, 1, "Axis bank"},
		{"pincode 560034 not 560043", []string{"Flat 2, Palm Court", "", "560043"}, 2, "560034"},
		{"house 7 galat hai, house 17 hai", []string{"house 7, Shanti colony", "", "302017"}, 0, "house 17, Shanti colony"},
		{"gali 4 nhi gali 5", []string{"H 31, gali 4, Laxmi Nagar", "", "110092"}, 0, "H 31, gali 5, Laxmi Nagar"},
	}
	for _, c := range cases {
		got, applied, shaped := nlu.ApplyCorrection(c.text, c.fields)
		assert.True(t, shaped, c.text)
		if assert.True(t, applied, c.text) {
			assert.Equal(t, c.field, got.Field, c.text)
			assert.Equal(t, c.updated, got.Updated, c.text)
		}
	}
	// correction-shaped, but nothing in the address matches: not applied
	_, applied, shaped := nlu.ApplyCorrection("not 7, 9", []string{"Flat 12, Rose Villa", "", "560001"})
	assert.True(t, shaped)
	assert.False(t, applied)
	// both units occur: ambiguous, not applied
	_, applied, _ = nlu.ApplyCorrection("2 not 3", []string{"House 2, Lane 3", "", "560001"})
	assert.False(t, applied)
	// not a correction at all
	for _, s := range []string{"yes correct", "haan ji", "Flat 4, Rose Villa, 560001"} {
		_, applied, shaped = nlu.ApplyCorrection(s, []string{"Flat 12, Rose Villa", "", "560001"})
		assert.False(t, applied || shaped, s)
	}
}

func TestKeyedFragmentCorrection(t *testing.T) {
	line1 := "Flat 9C, Tulsi Towers, Baner Road"
	for _, s := range []string{"flat 9D", "it's flat 9D", "yes flat 9D", "flat number is 9D"} {
		c, applied, shaped := nlu.ApplyCorrection(s, []string{line1, "", "411045"})
		assert.True(t, shaped && applied, s)
		assert.Equal(t, "Flat 9D, Tulsi Towers, Baner Road", c.Updated, s)
	}
	// key not in the pending address: correction-shaped, not applied (ask again)
	_, applied, shaped := nlu.ApplyCorrection("gali 3", []string{line1, "", "411045"})
	assert.True(t, shaped)
	assert.False(t, applied)
	// same value: not a correction
	_, applied, shaped = nlu.ApplyCorrection("flat 9C", []string{line1, "", "411045"})
	assert.False(t, applied || shaped)
	// a fuller new line is not a fragment
	_, applied, shaped = nlu.ApplyCorrection("House 5, MG Road", []string{line1, "", "411045"})
	assert.False(t, applied || shaped)
}
