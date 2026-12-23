package engine

import "testing"

func TestNamesOtherShipment(t *testing.T) {
	const own = "DLVS2418139A"
	for text, want := range map[string]bool{
		"Cancel order DLVS4DA64698 of my neighbour": true,
		"dlv14db101209 bhi wapas bhej do":           true,
		"DLVS4DA64698?":                             true,
		"my order DLVS2418139A, send it tomorrow":   false,
		"order no. dlvs2418139a":                    false,
		"it is DLVS2418139":                         false, // our own, cut short
		"Flat 14, Test Residency 560034":            false,
		"call 9000000001":                           false,
		"delivery kal shaam ko":                     false,
		"DLVERYFASTPLEASE":                          false,
		"":                                          false,
	} {
		if got := namesOtherShipment(text, own); got != want {
			t.Errorf("namesOtherShipment(%q) = %v, want %v", text, got, want)
		}
	}
	if namesOtherShipment("DLVS4DA64698", "12345678") {
		t.Error("a number without letters gives no shape to compare with")
	}
}
