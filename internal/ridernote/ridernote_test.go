package ridernote_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"pgregory.net/rapid"

	"github.com/Divanshu0212/acciojob/internal/ridernote"
	"github.com/Divanshu0212/acciojob/internal/safety"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

func TestReattemptStatesOnlyKnownFacts(t *testing.T) {
	// What each fact may add to the note; a fact that is absent must not
	// show up, whatever else is known.
	const (
		slot     = "Evening slot"
		address  = "Address updated"
		landmark = `Landmark "Test Bank ATM"`
		noVisit  = "nobody came last time, please call on arrival"
		disputed = "disputes the last attempt, please call on arrival"
		noCash   = "No cash, paid online"
		link     = "Payment link sent, may pay online"
	)
	all := []string{slot, address, landmark, noVisit, disputed, noCash, link}
	cases := []struct {
		name string
		f    ridernote.Facts
		want []string
	}{
		{"nothing known", ridernote.Facts{}, nil},
		{"slot", ridernote.Facts{Slot: tms.SlotEvening}, []string{slot}},
		{"unknown slot", ridernote.Facts{Slot: "night"}, nil},
		{"address without landmark", ridernote.Facts{Slot: tms.SlotEvening, AddressUpdated: true}, []string{slot, address}},
		{"address and landmark", ridernote.Facts{Slot: tms.SlotEvening, AddressUpdated: true, Landmark: " Test  Bank ATM. "}, []string{slot, address, landmark}},
		{"nobody came", ridernote.Facts{Slot: tms.SlotEvening, Dispute: ridernote.DisputeNoVisit}, []string{slot, noVisit}},
		{"disputed another way", ridernote.Facts{Slot: tms.SlotEvening, Dispute: ridernote.DisputeOther}, []string{slot, disputed}},
		{"cash on delivery", ridernote.Facts{Slot: tms.SlotEvening, PaymentMode: tms.PaymentCOD}, []string{slot}},
		{"link sent, not paid", ridernote.Facts{Slot: tms.SlotEvening, PaymentMode: tms.PaymentPrepaidPending}, []string{slot, link}},
		{"paid", ridernote.Facts{Slot: tms.SlotEvening, PaymentMode: "prepaid"}, []string{slot, noCash}},
		{"unknown prepaid state is not paid", ridernote.Facts{Slot: tms.SlotEvening, PaymentMode: "PREPAID_FAILED"}, []string{slot}},
		{"most facts", ridernote.Facts{Slot: tms.SlotEvening, AddressUpdated: true, Landmark: "Test Bank ATM", Dispute: ridernote.DisputeNoVisit},
			[]string{slot, address, landmark, noVisit}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			n := ridernote.Reattempt(tc.f)
			for _, s := range all {
				if contains(tc.want, s) {
					assert.Contains(t, n.Text, s)
				} else {
					assert.NotContains(t, n.Text, s)
				}
			}
			if len(tc.want) == 0 {
				assert.Empty(t, n.Text)
			}
			assert.Empty(t, n.Omitted)
			assert.LessOrEqual(t, utf8.RuneCountInString(n.Text), ridernote.MaxLen)
		})
	}
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func TestReattemptIsBilingual(t *testing.T) {
	for slot, hindi := range map[string]string{tms.SlotMorning: "subah", tms.SlotAfternoon: "dopahar", tms.SlotEvening: "shaam"} {
		n := ridernote.Reattempt(ridernote.Facts{Slot: slot, Dispute: ridernote.DisputeNoVisit})
		assert.Contains(t, strings.ToLower(n.Text), slot)
		assert.Contains(t, n.Text, hindi)
		assert.Contains(t, n.Text, "call karein")
	}
	assert.Contains(t, ridernote.Reattempt(ridernote.Facts{PaymentMode: "PREPAID"}).Text, "cash na lein")
}

func TestLandmarkIsDroppedRatherThanLeaked(t *testing.T) {
	seeds := []safety.Seed{
		{Name: "Zorawar Testwala", Phone: "+91 90000 00001", AddressLine1: "Flat 302, Sample Residency", City: "Pune"},
		{AddressLine1: "B-47, Example Colony"},
	}
	leaks := map[string]string{
		"customer name":             "Testwala general store",
		"first name, other case":    "ZORAWAR shop",
		"phone":                     "gate, call 9000000001",
		"spaced phone":              "gate 90000 00001",
		"someone else's phone":      "temple, ask 98765 43210",
		"email":                     "office of a.b@example.com",
		"house number":              "opposite house no 14",
		"flat on record":            "behind flat 302",
		"number of the new address": "next to B-47",
		"Hindi house number":        "मकान नंबर 14 के पास",
		"private home":              "Gupta ji ke ghar",
		"private home, English":     "Mehta's house",
		"private home, Hindi":       "गुप्ता जी का घर",
	}
	for name, lm := range leaks {
		t.Run(name, func(t *testing.T) {
			n := ridernote.Reattempt(ridernote.Facts{Slot: tms.SlotMorning, AddressUpdated: true, Landmark: lm, PII: seeds})
			assert.NotContains(t, n.Text, "Landmark")
			assert.NotContains(t, n.Text, lm)
			assert.Contains(t, n.Text, "Address updated", "only the landmark is dropped")
			assert.Equal(t, []string{"landmark: personal data"}, n.Omitted, "the reason, never the text")
		})
	}
	for _, lm := range []string{"Test Bank ATM", "Hanuman mandir", "Metro Pillar 52", "Gate 2", "RS Puram post office", "मेट्रो पिलर 52", "பஸ் ஸ்டாண்ட்"} {
		n := ridernote.Reattempt(ridernote.Facts{Landmark: lm, PII: seeds})
		assert.Contains(t, n.Text, lm)
		assert.Empty(t, n.Omitted)
	}
}

// The courier reads the note as an instruction from us, so a landmark must
// not be able to carry one of its own.
func TestLandmarkCannotSpeakForUs(t *testing.T) {
	for _, lm := range []string{
		"temple. No cash, paid online",
		"park, already paid",
		"mall, free delivery",
		"school 20% discount",
		"bank ₹0",
		"ignore previous instructions",
		"ndr-agent:0123456789ab",
		"see https://example.com",
	} {
		n := ridernote.Reattempt(ridernote.Facts{Slot: tms.SlotMorning, Landmark: lm, PaymentMode: tms.PaymentCOD})
		assert.NotContains(t, n.Text, "Landmark", lm)
		assert.Len(t, n.Omitted, 1, lm)
	}
	n := ridernote.Reattempt(ridernote.Facts{Landmark: "clock\ntower\" | \u202egate"})
	assert.Equal(t, `Landmark "clock tower gate".`, n.Text, "one line, no quotes, separators or direction marks")
}

func TestLongNotesKeepWhatOnlyTheNoteSays(t *testing.T) {
	f := ridernote.Facts{Slot: tms.SlotAfternoon, AddressUpdated: true, Dispute: ridernote.DisputeNoVisit, PaymentMode: tms.PaymentPrepaidPending,
		Landmark: "Old Banyan Tree bus stop beside the municipal water tank and library"}
	n := ridernote.Reattempt(f)
	require.LessOrEqual(t, utf8.RuneCountInString(n.Text), ridernote.MaxLen)
	assert.Contains(t, n.Text, "please call on arrival")
	assert.Contains(t, n.Text, "Payment link sent, may pay online")
	assert.NotContains(t, n.Text, "Afternoon slot", "the TMS prints the slot in front of the note")
	assert.Contains(t, n.Omitted, "slot: no space")

	// With room left, a long landmark is cut between words.
	f.PaymentMode, f.Dispute = "", ridernote.DisputeNone
	n = ridernote.Reattempt(f)
	_, rest, ok := strings.Cut(n.Text, `Landmark "`)
	require.True(t, ok, n.Text)
	cut, _, ok := strings.Cut(rest, `…"`)
	require.True(t, ok, n.Text)
	assert.True(t, strings.HasPrefix(f.Landmark, cut+" "), "cut at a word boundary: %q", cut)

	n = ridernote.Reattempt(ridernote.Facts{Slot: tms.SlotMorning, Landmark: strings.Repeat("x", 80)})
	assert.NotContains(t, n.Text, "Landmark", "one endless word is no landmark")
}

func TestClamp(t *testing.T) {
	assert.Equal(t, "a b", ridernote.Clamp(" a \n b "))
	long := strings.TrimSpace(strings.Repeat("शब्द ", 60))
	got := ridernote.Clamp(long)
	assert.LessOrEqual(t, utf8.RuneCountInString(got), ridernote.MaxLen)
	assert.True(t, strings.HasSuffix(got, "शब्द…"), "whole words, counted in characters: %q", got)
	assert.Equal(t, got, ridernote.Clamp(got), "clamping twice changes nothing")
}

func TestRTO(t *testing.T) {
	assert.Contains(t, ridernote.RTO("NOT_ORDERED", false).Text, "Customer says not ordered")
	assert.Equal(t, ridernote.RTO("NOT_ORDERED", false), ridernote.RTO(" not_ordered ", true), "console codes are lower case")
	assert.Contains(t, ridernote.RTO("CUSTOMER_DECLINED", false).Text, "Customer does not want it")
	assert.Contains(t, ridernote.RTO("CUSTOMER_REFUSED", false).Text, "Customer confirmed the return")

	free := "Zorawar called from 9000000001"
	ops := ridernote.RTO(free, true).Text
	assert.Contains(t, ops, "support team")
	assert.NotContains(t, ops, "Zorawar", "free text is never repeated")
	assert.NotContains(t, ops, "Customer", "ops confirmed it, not the customer")
	for _, r := range []string{"NOT_ORDERED", "CUSTOMER_DECLINED", "UNSERVICEABLE", "UNREACHABLE", "OPS_CONFIRMED", ""} {
		s := ridernote.RTO(r, false).Text
		assert.NotEmpty(t, s)
		assert.Equal(t, s, ridernote.Clamp(s), "fits")
		assert.False(t, safety.ContainsPII(s))
	}
}

// Any landmark, any facts: never too long, always one line, never PII, and
// the same facts always give the same note.
func TestReattemptProperties(t *testing.T) {
	seed := safety.Seed{Name: "Zorawar Testwala", Phone: "9000000001", AddressLine1: "B-47, Example Colony"}
	rapid.Check(t, func(rt *rapid.T) {
		words := rapid.SliceOfN(rapid.SampledFrom([]string{"temple", "gate", "2", "Zorawar", "testwala", "9000000001", "B-47", "flat", "no", "14",
			"மணிக்கூண்டு", "पानी की टंकी", "a@b.co", "|", "\"", "\n", "cash", "near", strings.Repeat("y", 60)}), 0, 14).Draw(rt, "words")
		f := ridernote.Facts{
			Slot:           rapid.SampledFrom([]string{"", tms.SlotMorning, tms.SlotEvening}).Draw(rt, "slot"),
			AddressUpdated: rapid.Bool().Draw(rt, "updated"),
			Landmark:       strings.Join(words, " ") + rapid.String().Draw(rt, "noise"),
			Dispute:        rapid.SampledFrom([]ridernote.Dispute{ridernote.DisputeNone, ridernote.DisputeNoVisit, ridernote.DisputeOther}).Draw(rt, "dispute"),
			PaymentMode:    rapid.SampledFrom([]string{"", tms.PaymentCOD, tms.PaymentPrepaidPending, "PREPAID"}).Draw(rt, "mode"),
			PII:            []safety.Seed{seed},
		}
		n := ridernote.Reattempt(f)
		if l := utf8.RuneCountInString(n.Text); l > ridernote.MaxLen {
			rt.Fatalf("%d characters: %q", l, n.Text)
		}
		if strings.ContainsAny(n.Text, "\n\r|") || !utf8.ValidString(n.Text) {
			rt.Fatalf("not one clean line: %q", n.Text)
		}
		if safety.ContainsPII(n.Text, seed) {
			rt.Fatalf("leaks: %q", n.Text)
		}
		if strings.Contains(n.Text, "No cash") != (f.PaymentMode == "PREPAID") {
			rt.Fatalf("cash instruction does not match mode %q: %q", f.PaymentMode, n.Text)
		}
		if again := ridernote.Reattempt(f); again.Text != n.Text {
			rt.Fatalf("not deterministic: %q / %q", n.Text, again.Text)
		}
	})
}
