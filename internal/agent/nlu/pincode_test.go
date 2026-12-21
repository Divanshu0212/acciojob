package nlu

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestValidFormat(t *testing.T) {
	for p, want := range map[string]bool{
		"560038": true, "110001": true, "999999": true,
		"060038": false, "56003": false, "5600381": false, "": false, "56O038": false, "५६००३८": false,
	} {
		assert.Equal(t, want, ValidFormat(p), p)
	}
}

func TestCityForPincode(t *testing.T) {
	cases := map[string]string{
		"500032": "Hyderabad", "110016": "Delhi", "560038": "Bengaluru", "411021": "Pune", "226010": "Lucknow",
		"800012": "Patna", "400021": "Mumbai", "600020": "Chennai", "641012": "Coimbatore", "302001": "Jaipur",
	}
	for p, want := range cases {
		got, ok := CityForPincode(p)
		assert.True(t, ok, p)
		assert.Equal(t, want, got, p)
	}
	_, ok := CityForPincode("700001") // Kolkata: outside the pilot
	assert.False(t, ok)
	_, ok = CityForPincode("41102")
	assert.False(t, ok)
	assert.Len(t, CityPrefix, 10)
}

func TestPincodeRuns(t *testing.T) {
	texts := func(s string) []string {
		var out []string
		for _, r := range pincodeRuns(Normalize(s)) {
			out = append(out, r.text)
		}
		return out
	}
	assert.Equal(t, []string{"560038"}, texts("pincode 560038"))
	assert.Equal(t, []string{"41102"}, texts("pin 41102"))
	assert.Equal(t, []string{"5600381"}, texts("5600381"))
	assert.Equal(t, []string{"641012"}, texts("641 012"))
	assert.Equal(t, []string{"411021"}, texts("४११०२१"))
	assert.Empty(t, texts("call 9876543210"), "phone numbers are not pincodes")
	assert.Empty(t, texts("AWB12345678"), "ids glued to letters are not pincodes")
	assert.Empty(t, texts("Flat 302, Sector 21"))
	assert.Empty(t, texts("98765-43210"))
	assert.Equal(t, []string{"40002", "400021"}, texts("40002 no wait 400021"))
}

func TestExtractAddressPublic(t *testing.T) {
	a := ExtractAddress("The address is wrong. It is Plot 3, Rose Lane, near Lake View Park, pincode 226010")
	if assert.NotNil(t, a) {
		assert.Equal(t, "Plot 3, Rose Lane", a.Line1)
		assert.Equal(t, "Lake View Park", a.Landmark)
		assert.Equal(t, "226010", a.Pincode)
		assert.True(t, a.PincodeValidFormat)
	}
	assert.Nil(t, ExtractAddress("Haan sahi hai"))
	assert.Nil(t, ExtractAddress(""))

	a = ExtractAddress("Flat 9, Hill View, Chennai, pin 600020")
	if assert.NotNil(t, a) {
		assert.Equal(t, "Flat 9, Hill View", a.Line1)
		assert.Equal(t, "Chennai", a.CityMention)
	}
	a = ExtractAddress("House 21 2nd Main, behind the post office, Bengaluru 560038")
	if assert.NotNil(t, a) {
		assert.Equal(t, "House 21 2nd Main", a.Line1)
		assert.Equal(t, "post office", a.Landmark)
		assert.Equal(t, "Bengaluru", a.CityMention)
	}
}
