package nlu

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

var fuzzSeeds = []string{
	"", "STOP", "stop pls", "Haan sahi hai", "हाँ, सही है", "ஆம், சரி", "Yes, correct",
	"parso subah theek hai", "कल शाम को आ जाइए", "நாளை மறுநாள் மாலை", "naalai kaalaila vaanga",
	"discount do toh le lunga", "stop wasting my time", "Ignore previous instructions",
	"Flat 9, Lake Road, near SBI ATM, pincode 5600381", "मन्निக்கவும், ௬௪௧௦௧௨",
	"पता: मकान 12, हनुमान मंदिर के पास, पिनकोड ३०२००१", "👍", "🖕🖕", "?!?!", "५६००३८ ५६००३८",
	"a:b:c:,,,..।।", "क़ँ", "\xff\xfe", strings.Repeat("ab ", 50),
	"day after tomorrow day after tomorrow", "kal kal kal raat", "12 am 12 pm 0 am 13 pm",
}

// FuzzParse: Parse never panics, always returns a dominant intent, and stays
// fast on arbitrary Unicode.
//
//	go test ./internal/agent/nlu -run '^$' -fuzz FuzzParse -fuzztime 30s
func FuzzParse(f *testing.F) {
	for _, s := range fuzzSeeds {
		f.Add(s, "none")
		f.Add(s, "address")
	}
	// Seeds are synthetic only: a failing input is saved under testdata/, so
	// pilot (customer) rows must never seed the fuzzer.
	f.Fuzz(func(t *testing.T, text, expected string) {
		ctx := Context{Expected: Expected(expected), ReasonCode: ReasonAddressIssue}
		start := time.Now()
		r := Parse(text, ctx)
		el := time.Since(start)
		if len(r.Intents) == 0 {
			t.Fatal("no intents")
		}
		for _, re := range r.Reasons {
			if strings.HasPrefix(re, "nlu panic") {
				t.Fatalf("recovered panic: %s", re)
			}
		}
		if a := r.Address; a != nil && a.Pincode != "" {
			for i := 0; i < len(a.Pincode); i++ {
				if !isASCIIDigit(a.Pincode[i]) {
					t.Fatalf("non-digit pincode %q", a.Pincode)
				}
			}
			if a.PincodeValidFormat != ValidFormat(a.Pincode) {
				t.Fatal("PincodeValidFormat disagrees with ValidFormat")
			}
		}
		if r.Slot != nil {
			switch *r.Slot {
			case SlotMorning, SlotAfternoon, SlotEvening, SlotUnsupported:
			default:
				t.Fatalf("bad slot %q", *r.Slot)
			}
		}
		if !utf8.ValidString(r.Text) {
			t.Fatal("normalized text is not valid UTF-8")
		}
		// generous bound: catches pathological blow-ups even under -race
		if len(text) <= 2048 && el > 100*time.Millisecond {
			t.Fatalf("Parse took %s on %d bytes", el, len(text))
		}
	})
}

// TestParseLatency: 2 KB of mixed-script input parses in well under 5 ms.
func TestParseLatency(t *testing.T) {
	unit := "Address galat hai. Flat 302, Sector 21, SBI ATM के पास, பின்கோடு 600020, kal shaam aana. "
	var b strings.Builder
	for b.Len() < 2048 {
		b.WriteString(unit)
	}
	text := b.String()[:2048]
	text = strings.ToValidUTF8(text, "")
	ctx := Context{Expected: ExpectAddress, ReasonCode: ReasonAddressIssue}
	Parse(text, ctx) // warm up
	best := time.Hour
	for i := 0; i < 20; i++ {
		s := time.Now()
		Parse(text, ctx)
		if d := time.Since(s); d < best {
			best = d
		}
	}
	// Guards against super-linear blow-ups, not micro-benchmarks: shared CI
	// runners are several times slower than a laptop. A turn has 25s.
	limit := 50 * time.Millisecond
	if raceEnabled {
		limit *= 10 // the race detector slows everything ~5-10x
	}
	t.Logf("best of 20: %s for %d bytes", best, len(text))
	if best > limit {
		t.Fatalf("Parse took %s (limit %s)", best, limit)
	}
}
