package safety

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"pgregory.net/rapid"
)

// What a customer types about themselves is on no order, so only its shape
// can give it away. The client brief: no customer addresses in third-party
// AI logs.
func TestTypedAddressAndNameAreMasked(t *testing.T) {
	cases := []struct{ in, want string }{
		{"mera naam Fakir hai, ghar 221 Test Road, number 9876500001", "mera naam <NAME_1> hai, <ADDR_1>, number <PHONE_1>"},
		{"221B Fake Street, near the temple 560038", "<ADDR_1>, near the temple 560038"},
		{"flat 302, Fake Apartments, Sector 21", "<ADDR_1>, Sector 21"},
		{"i live at 12 Test Nagar 2nd Cross", "i live at <ADDR_1> 2nd Cross"},
		{"14, 2nd Cross Road, Testpuram", "<ADDR_1>, Testpuram"},
		{"7 Testanagar, 600020", "<ADDR_1>, 600020"},
		{"15 फेक रोड पर आना", "<ADDR_1> पर आना"},
		{"12 டெஸ்ட் தெரு", "<ADDR_1>"},
		{"मकान नंबर 18, फेक नगर, 226016", "<ADDR_1>, 226016"},
		{"kal subah ghar 221 aana", "kal subah <ADDR_NUM_1> aana"},
		{"gali 14B me", "<ADDR_NUM_1> me"},
		{"my name is Fakir Testwala, deliver tomorrow", "my name is <NAME_1>, deliver tomorrow"},
		{"मेरा नाम फकीर है", "मेरा नाम <NAME_1> है"},
		{"main Fakir bol raha hoon", "main <NAME_1> bol raha hoon"},
		{"en peyar Fakir", "en peyar <NAME_1>"},
		{"hand it to my brother Fakir please", "hand it to my brother <NAME_1> please"},
		{"watchman Fakir ko de dena", "watchman <NAME_1> ko de dena"},
	}
	for _, c := range cases {
		v := NewVault(Seed{})
		got := v.Mask(c.in)
		assert.Equal(t, c.want, got, "input %q", c.in)
		assert.Equal(t, c.in, v.Unmask(got), "round trip")
		assert.True(t, ContainsPII(c.in), "the canary sees it too: %q", c.in)
		assert.False(t, ContainsPII(got), "masked text is clean: %q -> %v", got, Detect(got))
	}
}

// A time, a date, a distance or a price next to a place is what the LLM is
// asked about: hiding it would make the answer wrong.
func TestTypedTimesAreNotMasked(t *testing.T) {
	for _, s := range []string{
		"ghar 6 baje aana", "ghar 5 ke baad aana", "ghar 25 ko aana", "ghar 5-6 baje", "ghar 45 min me pahunchunga",
		"after 6 MG Road", "6 baje MG Road pe", "kal 25 dec ko Gandhi Nagar aana", "5 min from Station Road", "100 m aage Ring Road",
		"dec 25 Gandhi Nagar", "come tomorrow after 5 pm", "room 2", "attempt 2 MG Road", "2 days baad Anna Nagar",
		"ghar 6 மணிக்கு", "शाम 6 बजे नेहरू नगर",
		"mera naam galat hai", "my name is not on the order", "naam hai wrong", "my brother will take it", "my wife is at home",
		"main ghar par nahi hoon", "main kal baat karunga", "main sach bol raha hoon", "मैं कल बात करूंगा", "this is wrong here", "guard ko de dena",
		"near Fake Mall, MG Road, 560038", "next to Mother Dairy booth", "गली 2 नहीं, गली 3 है",
	} {
		assert.Equal(t, s, NewVault(Seed{}).Mask(s))
	}
}

// Whatever stands around it, a typed address never survives masking and a
// masked text always restores to what the customer wrote.
func TestTypedAddressProperty(t *testing.T) {
	addr := rapid.Custom(func(t *rapid.T) string {
		return rapid.SampledFrom([]string{"", "ghar ", "flat ", "house no ", "H.No. "}).Draw(t, "cue") +
			rapid.StringMatching(`[1-9][0-9]{2}[A-F]?`).Draw(t, "num") + rapid.SampledFrom([]string{" ", ", "}).Draw(t, "sep") +
			rapid.SampledFrom([]string{"MG Road", "Test Street", "Gandhi Nagar", "Old Fort Lane", "Fakenagar"}).Draw(t, "street")
	})
	around := rapid.SampledFrom([]string{"", "kal shaam aana", "deliver at", "560038", "please come tomorrow", "near SBI ATM", "हाँ", "நாளை"})
	rapid.Check(t, func(t *rapid.T) {
		v := NewVault(Seed{})
		in := around.Draw(t, "before") + " " + addr.Draw(t, "addr") + ", " + around.Draw(t, "after")
		m := v.Mask(in)
		if ContainsPII(m) {
			t.Fatalf("%q -> %q still has %v", in, m, Detect(m))
		}
		if m == in {
			t.Fatalf("%q was not masked", in)
		}
		if got := v.Unmask(m); got != in {
			t.Fatalf("round trip %q -> %q", in, got)
		}
	})
}
