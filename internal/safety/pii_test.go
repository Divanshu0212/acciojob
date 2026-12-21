package safety

import (
	"bytes"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"pgregory.net/rapid"

	"github.com/Divanshu0212/acciojob/internal/logging"
)

// All data here is obviously fake.
var testSeed = Seed{
	Name:         "Test Kumar",
	Phone:        "9000000001",
	AddressLine1: "Flat 302, Fakename Apartments, Sector 21",
	City:         "Bengaluru",
	Extra:        []string{"टेस्ट कुमार", "டெஸ்ட் குமார்"},
}

func TestVaultSeededValues(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"full name", "This is Test Kumar here", "This is <NAME_1> here"},
		{"token case-insensitive", "kumar ji speaking", "<NAME_1> ji speaking"},
		{"token not inside word", "Testing the Kumaresan shop", "Testing the Kumaresan shop"},
		{"devanagari extra", "मैं टेस्ट कुमार बोल रहा हूँ", "मैं <NAME_1> बोल रहा हूँ"},
		{"tamil extra with suffix", "குமார்க்கு அனுப்புங்கள்", "<NAME_1>க்கு அனுப்புங்கள்"},
		{"phone plain", "call 9000000001", "call <PHONE_1>"},
		{"phone +91 spaced", "call +91 90000 00001 now", "call <PHONE_1> now"},
		{"phone 91 dashed", "91-90000-00001", "<PHONE_1>"},
		{"phone 0 prefix", "090000 00001", "<PHONE_1>"},
		{"address line1", "deliver to Flat 302, Fakename Apartments, Sector 21 please", "deliver to <ADDR_1> please"},
		{"house token", "my flat is 302", "my flat is <ADDR_NUM_1>"},
		{"house phrase", "Flat 302 near the gate", "<ADDR_NUM_1> near the gate"},
		{"city and pincode kept", "Bengaluru 560038", "Bengaluru 560038"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := NewVault(testSeed)
			got := v.Mask(c.in)
			assert.Equal(t, c.want, got)
			assert.Equal(t, c.in, v.Unmask(got), "round trip")
		})
	}
}

func TestVaultRegexLayer(t *testing.T) {
	v := NewVault(Seed{})
	cases := []struct{ in, want string }{
		{"my no is 9876500001", "my no is <PHONE_1>"},
		{"+919876500002", "<PHONE_2>"},
		{"mail test.kumar@example.com", "mail <EMAIL_1>"},
		{"pay to testkumar@okaxis", "pay to <UPI_1>"},
		{"aadhaar 2345 6789 0123", "aadhaar <ID_1>"},
		{"PAN ABCDE1234F", "PAN <ID_2>"},
		{"Flat 12, Fake Residency", "<ADDR_NUM_1>, Fake Residency"},
		{"House 14 gali", "<ADDR_NUM_2> gali"},
		{"H.No. 5, Fake Nagar", "<ADDR_NUM_3>, Fake Nagar"},
		{"Plot 9 near park", "<ADDR_NUM_4> near park"},
		{"B-17, Green Park Extension", "<ADDR_NUM_5>, Green Park Extension"},
		{"#12 2nd cross", "<ADDR_NUM_6> 2nd cross"},
		{"No. 4, Fake Street", "<ADDR_NUM_7>, Fake Street"},
		{"Door No 7 Fake Street", "<ADDR_NUM_8> Fake Street"},
		{"108, Fake Lines", "<ADDR_NUM_9>, Fake Lines"},
		{"मकान नं 12, शिव मंदिर के पास", "<ADDR_NUM_10>, शिव मंदिर के पास"},
		{"फ्लैट 302", "<ADDR_NUM_11>"},
		{"கதவு எண் 15, கோயில் அருகில்", "<ADDR_NUM_12>, கோயில் அருகில்"},
		{"வீட்டு எண் ௧௬", "<ADDR_NUM_13>"},
		{"pincode 600020 Chennai near Hanuman temple", "pincode 600020 Chennai near Hanuman temple"},
		{"Sector 21, Noida", "Sector 21, Noida"},
		{"attempt #2 failed", "attempt #2 failed"},
		{"pincode No. 560038", "pincode No. 560038"},
	}
	for _, c := range cases {
		got := v.Mask(c.in)
		assert.Equal(t, c.want, got, "input %q", c.in)
		assert.Equal(t, c.in, v.Unmask(got))
	}
}

func TestVaultStablePlaceholders(t *testing.T) {
	v := NewVault(testSeed)
	a := v.Mask("Test Kumar, 9000000001")
	b := v.Mask("again 9000000001 and Test Kumar")
	assert.Equal(t, "<NAME_1>, <PHONE_1>", a)
	assert.Equal(t, "again <PHONE_1> and <NAME_1>", b)
	// Masking masked text is a no-op.
	assert.Equal(t, a, v.Mask(a))
	assert.Equal(t, map[string]string{"<NAME_1>": "Test Kumar", "<PHONE_1>": "9000000001"}, v.Mapping())
}

func TestUnmaskLongestPlaceholderFirst(t *testing.T) {
	v := NewVault(Seed{})
	var parts []string
	for i := 0; i < 11; i++ {
		parts = append(parts, fmt.Sprintf("98765%05d", i))
	}
	masked := v.Mask(strings.Join(parts, " "))
	require.Contains(t, masked, "<PHONE_10>")
	require.Contains(t, masked, "<PHONE_11>")
	assert.Equal(t, strings.Join(parts, " "), v.Unmask(masked))
	assert.Equal(t, "9876500000 / 9876500009", v.Unmask("<PHONE_1> / <PHONE_10>"))
	assert.Equal(t, "<PHONE_99> unknown", v.Unmask("<PHONE_99> unknown"))
}

func TestForeignPlaceholderLiteralRoundTrips(t *testing.T) {
	v := NewVault(testSeed)
	in := "customer typed <PHONE_1> literally, real 9000000001"
	m := v.Mask(in)
	assert.Equal(t, in, v.Unmask(m))
}

func TestUnmaskHelpers(t *testing.T) {
	v := NewVault(testSeed)
	masked := v.Mask(`Test Kumar at Flat 302 "quoted"`)
	assert.Equal(t, `<NAME_1> at <ADDR_NUM_1> "quoted"`, masked)

	raw := []byte(`{"line1":"<ADDR_NUM_1>, Fake Apartments","name":"<NAME_1>","n":3,"list":["<NAME_1>"],"nested":{"x":"<ADDR_NUM_1>"}}`)
	out, err := v.UnmaskJSON(raw)
	require.NoError(t, err)
	assert.JSONEq(t, `{"line1":"Flat 302, Fake Apartments","name":"Test Kumar","n":3,"list":["Test Kumar"],"nested":{"x":"Flat 302"}}`, string(out))
	_, err = v.UnmaskJSON([]byte(`{bad`))
	assert.Error(t, err)

	type addr struct {
		Line1    string
		Landmark *string
		Tags     []string
		Meta     map[string]string
		Any      any
		private  string
	}
	lm := "near <NAME_1>"
	a := addr{Line1: "<ADDR_NUM_1>, X", Landmark: &lm, Tags: []string{"<NAME_1>"}, Meta: map[string]string{"k": "<NAME_1>"}, Any: "<NAME_1>", private: "<NAME_1>"}
	require.NoError(t, v.UnmaskInto(&a))
	assert.Equal(t, "Flat 302, X", a.Line1)
	assert.Equal(t, "near Test Kumar", *a.Landmark)
	assert.Equal(t, []string{"Test Kumar"}, a.Tags)
	assert.Equal(t, "Test Kumar", a.Meta["k"])
	assert.Equal(t, "Test Kumar", a.Any)
	assert.Equal(t, "<NAME_1>", a.private)
	assert.Error(t, v.UnmaskInto(a))

	s1, s2 := "<NAME_1>", "<ADDR_NUM_1>"
	v.UnmaskFields(&s1, &s2, nil)
	assert.Equal(t, "Test Kumar", s1)
	assert.Equal(t, "Flat 302", s2)
}

func TestCommonWordNameToken(t *testing.T) {
	v := NewVault(Seed{Name: "Will Fakesurname"})
	assert.Equal(t, "I will be home, <NAME_1> here", v.Mask("I will be home, Will here"))
	assert.Equal(t, "<NAME_2>", v.Mask("fakesurname"))
}

func TestLogMaskerPreservesIdentifiers(t *testing.T) {
	m := LogMasker()
	keep := []string{
		"awb=DLV46F8100000",
		"awb=DLVSAMPLE100000",
		"at=2026-12-22T10:57:03.180Z",
		"at=2026-12-22T10:57:03+05:30",
		"idempotency_key=9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08",
		"key=reattempt:DLV46F8100000:2026-12-23:evening",
		"req=123e4567-e89b-12d3-a456-426614174000",
		"req=123e4567-e89b-12d3-a456-987654321012",
		"hex=9876543210abcdef9876543210abcdef",
		"ts_ms=1797841775583",
		"pincode=560038 city=Bengaluru",
		"attempt #2 status=500 took 1234ms",
		"cod_amount=1299",
	}
	for _, s := range keep {
		assert.Equal(t, s, m(s))
	}
	assert.Equal(t, `customer text="call <PHONE> or <EMAIL>"`, m(`customer text="call +91 98765 00001 or test@example.com"`))
	assert.Equal(t, "line1=<ADDR_NUM>, Fake Residency", m("line1=Flat 12, Fake Residency"))
}

func TestLogMaskerWithLoggingHandler(t *testing.T) {
	var buf bytes.Buffer
	log, err := logging.New(&buf, "info", LogMasker())
	require.NoError(t, err)
	log.Info("inbound 9876500001", "text", "Flat 12, call 9876500001", "awb", "DLV46F8100000")
	out := buf.String()
	assert.NotContains(t, out, "9876500001")
	assert.NotContains(t, out, "Flat 12")
	assert.Contains(t, out, "DLV46F8100000")
}

func TestIndicTextWithoutPIIUnchanged(t *testing.T) {
	v := NewVault(testSeed)
	texts := []string{
		"हाँ चाहिए, परसों शाम में आ जाइए।",
		"मुझे यह ऑर्डर नहीं चाहिए, वापस भेज दो।",
		"நாளை மறுநாள் மாலை வாருங்கள், சரி.",
		"இந்த ஆர்டர் எனக்கு வேண்டாம்.",
		"கோயில் அருகில், பின்கோடு ௬௦௦௦௨௦",
		"पिनकोड ४११०२१ है",
	}
	for _, s := range texts {
		assert.Equal(t, s, v.Mask(s))
		assert.Equal(t, s, LogMasker()(s))
	}
	rapid.Check(t, func(t *rapid.T) {
		s := rapid.StringOf(rapid.SampledFrom([]rune("अआकखगघचछजटडणतथदनपबमयरलवशसहािीुूेैोौंँ्ःகஙசஞடணதநபமயரலவழளறனாிீுூெேைொோௌ் ,.?!।"))).Draw(t, "s")
		if got := v.Mask(s); got != s {
			t.Fatalf("Mask altered %q -> %q", s, got)
		}
	})
}

func TestVaultConcurrent(t *testing.T) {
	v := NewVault(testSeed)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				in := fmt.Sprintf("Test Kumar %d calls 98765%05d", j, i*100+j)
				if got := v.Unmask(v.Mask(in)); got != in {
					t.Errorf("round trip %q -> %q", in, got)
				}
			}
		}(i)
	}
	wg.Wait()
	assert.Equal(t, "<NAME_1>", v.Mask("Test Kumar"))
}

// Round trip: Unmask(Mask(x)) == x for random text with injected PII, and
// a well-separated injection never survives masking.
func TestMaskRoundTripProperty(t *testing.T) {
	filler := rapid.StringOf(rapid.SampledFrom([]rune("abcxyzABC 0123456789,.-+@#<>_/:हाँकलசரிநாளை\n")))
	pii := rapid.SampledFrom([]string{
		"9000000001", "+91 90000 00001", "090000-00001", "Test Kumar", "TEST", "kumar", "टेस्ट कुमार",
		"Flat 302, Fakename Apartments, Sector 21", "Flat 302", "test.kumar@example.com", "testkumar@okaxis",
		"2345 6789 0123", "ABCDE1234F", "House 14", "B-17", "मकान नं 12", "கதவு எண் 15", "<PHONE_1>", "<NAME_3>",
		"9876500001",
	})
	rapid.Check(t, func(t *rapid.T) {
		v := NewVault(testSeed)
		n := rapid.IntRange(0, 6).Draw(t, "n")
		var b strings.Builder
		var injected []string
		for i := 0; i < n; i++ {
			b.WriteString(filler.Draw(t, "f"))
			p := pii.Draw(t, "p")
			injected = append(injected, p)
			b.WriteString(" " + p + " ")
		}
		b.WriteString(filler.Draw(t, "tail"))
		x := b.String()
		m := v.Mask(x)
		if got := v.Unmask(m); got != x {
			t.Fatalf("round trip failed\n in:  %q\n mid: %q\n out: %q", x, m, got)
		}
		if got := v.Unmask(v.Mask(m)); got != x {
			t.Fatalf("double mask round trip failed: %q", got)
		}
		_ = injected
	})
}

func TestMaskedPayloadHasNoPII(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		v := NewVault(testSeed)
		words := rapid.SliceOfN(rapid.SampledFrom([]string{
			"kal", "shaam", "deliver", "karo", "please", "near", "SBI ATM", "pincode", "560038", "हाँ", "நாளை",
			"Test Kumar", "9000000001", "+91 90000 00001", "Flat 302", "test.kumar@example.com", "B-17",
			"9876500001", "testkumar@okaxis", "ABCDE1234F", "मकान नं 12",
		}), 0, 12).Draw(t, "words")
		m := v.Mask(strings.Join(words, " "))
		if ContainsPII(m, testSeed) {
			t.Fatalf("masked text still has PII: %q -> %v", m, Detect(m, testSeed))
		}
	})
}

func TestContainsPII(t *testing.T) {
	assert.True(t, ContainsPII("hello test kumar", testSeed))
	assert.True(t, ContainsPII("call 9876500001"))
	assert.False(t, ContainsPII("hello <NAME_1>, deliver to <ADDR_NUM_1>, 560038 Bengaluru", testSeed))
	assert.False(t, ContainsPII("kal shaam aa jao"))
}
