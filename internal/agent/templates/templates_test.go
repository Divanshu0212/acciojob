package templates

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
	"testing/fstest"
	"text/template"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/safety"
)

func day(d int) time.Time { return time.Date(2026, 12, d, 0, 0, 0, 0, clock.IST) }

// Obviously fake fixture.
var fixture = Vars{
	FirstName:   "Test",
	Brand:       "Acme Wear",
	Item:        "Cotton Kurta",
	CODAmount:   1299,
	Date:        day(22),
	Slot:        SlotEvening,
	Options:     []time.Time{day(22), day(23), day(24)},
	Line1:       "Flat 12, Test Residency, Sector 9",
	Landmark:    "City Mall",
	Pincode:     "560038",
	City:        "Bengaluru",
	NewCity:     "Mysuru",
	PaymentLink: "https://pay.example.test/p/abc123",
	OpsContact:  "Dellivery support desk",
	MaxDay:      day(25),
}

// Sparse: optional values empty.
var sparse = Vars{Brand: "Acme Wear", Item: "Cotton Kurta", CODAmount: 499, Date: day(23), Slot: SlotMorning,
	Options: []time.Time{day(23)}, Line1: "B-17, Test Park", Pincode: "600020", City: "Chennai",
	PaymentLink: "https://pay.example.test/p/x", OpsContact: "support", MaxDay: day(25)}

// Length caps in runes: 320 for every message, except openers (brand,
// item, amount, three day chips and the STOP footer), which get 340, or 400
// in Hindi/Tamil where vowel signs are separate code points.
func lengthCap(id ID, lang string) int {
	if strings.HasPrefix(string(id), "OPENER_") || id == Reminder || id == VoiceGreeting {
		if lang == LangTA || lang == LangHI {
			return 400
		}
		return 340
	}
	return 320
}

func eachRendered(t *testing.T, v Vars, fn func(t *testing.T, id ID, lang, tone string, r Rendered)) {
	t.Helper()
	c := Default()
	for _, lang := range Languages {
		for _, id := range AllIDs {
			for _, tone := range c.Tones(id, lang) {
				r, err := c.RenderFull(id, lang, tone, v)
				if errors.Is(err, ErrMissingVar) && v.NewCity == "" && id == CityChangeCheck {
					continue // sparse fixture: NewCity is genuinely required here
				}
				require.NoError(t, err, "%s/%s/%s", lang, id, tone)
				require.False(t, r.LangFallback, "%s/%s", lang, id)
				require.False(t, r.ToneFallback)
				fn(t, id, lang, tone, r)
			}
		}
	}
}

func TestEveryIDInEveryLanguage(t *testing.T) {
	c := Default()
	assert.Len(t, AllIDs, 64)
	for _, lang := range Languages {
		for _, id := range AllIDs {
			assert.True(t, c.Has(id, lang), "%s missing %s", lang, id)
			assert.Contains(t, c.Tones(id, lang), "default")
		}
	}
}

func TestRenderAllFixture(t *testing.T) {
	guardAllow := map[ID]bool{NoPromiseOffer: true}
	n := 0
	eachRendered(t, fixture, func(t *testing.T, id ID, lang, tone string, r Rendered) {
		n++
		where := fmt.Sprintf("%s/%s/%s", lang, id, tone)
		assert.NotContains(t, r.Text, "<no value>", where)
		assert.NotContains(t, r.Text, "{{", where)
		assert.Equal(t, strings.TrimSpace(r.Text), r.Text)

		v := safety.CheckOutgoing(safety.Outgoing{TemplateID: string(id), Text: r.Text, Lang: lang})
		assert.False(t, v.Blocked, "%s blocked by promise guard: %v\n%s", where, v.Hits, r.Text)
		if !guardAllow[id] {
			raw := safety.Check(r.Text, lang)
			assert.False(t, raw.Blocked, "%s: %v", where, raw.Hits)
		}

		assert.LessOrEqual(t, utf8.RuneCountInString(r.Text), lengthCap(id, lang), "%s too long:\n%s", where, r.Text)

		// No PII patterns in our own copy beyond the fixture's address.
		assert.NotRegexp(t, `\b\d{1,2}\s*(?:am|pm)\b`, strings.ToLower(r.Text), where)
	})
	t.Logf("rendered %d messages", n)
	assert.GreaterOrEqual(t, n, len(AllIDs)*len(Languages))
}

func TestRenderSparseVars(t *testing.T) {
	bad := regexp.MustCompile(`\s[,.;:।]|,\s*,|\(\s*\)|  |Namaste ji|नमस्ते जी`)
	eachRendered(t, sparse, func(t *testing.T, id ID, lang, tone string, r Rendered) {
		assert.NotContains(t, r.Text, "<no value>")
		for _, line := range strings.Split(r.Text, "\n") {
			assert.NotRegexp(t, bad, line, "%s/%s/%s: %q", lang, id, tone, line)
		}
	})
}

func TestOpenersAndReminder(t *testing.T) {
	c := Default()
	for _, lang := range Languages {
		footer, err := c.Render(StopFooter, lang, "", fixture)
		require.NoError(t, err)
		assert.Contains(t, footer, "STOP", lang)
		for _, id := range AllIDs {
			if !strings.HasPrefix(string(id), "OPENER_") && id != Reminder {
				continue
			}
			for _, tone := range c.Tones(id, lang) {
				txt, err := c.Render(id, lang, tone, fixture)
				require.NoError(t, err)
				where := lang + "/" + string(id) + "/" + tone
				assert.True(t, strings.HasSuffix(txt, "\n"+footer), "%s must end with STOP footer", where)
				assert.Contains(t, txt, fixture.Brand, where)
				assert.Contains(t, txt, fixture.Item, where)
				assert.Contains(t, txt, "₹1,299", where)
			}
		}
	}
}

func TestConfirmBacksRestateDetails(t *testing.T) {
	c := Default()
	for _, lang := range Languages {
		for _, id := range []ID{ReattemptConfirm, ProposeSunday, ProposeLastDay, ProposeDayOver, ProposeSlotOver, ProposeOnlySlot,
			AddressBeforeDelivery, LandmarkBeforeDelivery} {
			for _, tone := range c.Tones(id, lang) {
				txt, err := c.Render(id, lang, tone, fixture)
				require.NoError(t, err)
				assert.Contains(t, txt, FormatDate(fixture.Date, lang), "%s/%s", lang, id)
				assert.Contains(t, txt, SlotName(fixture.Slot, lang), "%s/%s", lang, id)
				assert.Contains(t, txt, fixture.Brand, "%s/%s", lang, id)
			}
		}
		// a kept day with only the slot missing: the day, and just the open slots
		v := fixture
		v.Slot, v.SlotOptions = "", []string{SlotAfternoon, SlotEvening}
		for _, id := range []ID{AskSlot, AskSlotSunday, AskSlotLastDay, AskSlotDayOver, AskSlotTodayOver} {
			txt, err := c.Render(id, lang, "", v)
			require.NoError(t, err)
			assert.Contains(t, txt, FormatDate(v.Date, lang), "%s/%s", lang, id)
			assert.Contains(t, txt, SlotChoices(v.SlotOptions, lang), "%s/%s", lang, id)
			assert.NotContains(t, txt, SlotName(SlotMorning, lang), "%s/%s offers a closed slot", lang, id)
		}
		for _, tone := range c.Tones(AddressConfirm, lang) {
			txt, err := c.Render(AddressConfirm, lang, tone, fixture)
			require.NoError(t, err)
			for _, s := range []string{fixture.Line1, fixture.Landmark, fixture.City, fixture.Pincode} {
				assert.Contains(t, txt, s, lang)
			}
		}
		txt, err := c.Render(PrepaidConfirm, lang, "", fixture)
		require.NoError(t, err)
		assert.Contains(t, txt, "₹1,299")
		txt, err = c.Render(PrepaidDone, lang, "", fixture)
		require.NoError(t, err)
		assert.Contains(t, txt, fixture.PaymentLink)
		txt, err = c.Render(RTOConfirm, lang, "", fixture)
		require.NoError(t, err)
		assert.Contains(t, txt, "DELIVER")
		assert.Contains(t, txt, fixture.Brand)
		txt, err = c.Render(DateOutOfWindow, lang, "", fixture)
		require.NoError(t, err)
		assert.Contains(t, txt, FormatDate(fixture.MaxDay, lang))
	}
}

var urlRe = regexp.MustCompile(`https?://\S+`)

// Hindi and Tamil copy uses only its own script, except for fixture values
// (brand, item, names, address, ops contact), STOP/DELIVER/UPI and links.
func TestIndicScriptPurity(t *testing.T) {
	allowed := map[string]bool{"STOP": true, "DELIVER": true, "UPI": true, "Dellivery": true}
	for _, s := range []string{fixture.FirstName, fixture.Brand, fixture.Item, fixture.Line1, fixture.Landmark,
		fixture.City, fixture.NewCity, fixture.OpsContact} {
		for _, w := range words(s) {
			allowed[w] = true
		}
	}
	script := map[string]*unicode.RangeTable{LangHI: unicode.Devanagari, LangTA: unicode.Tamil}
	other := map[string]*unicode.RangeTable{LangHI: unicode.Tamil, LangTA: unicode.Devanagari}
	eachRendered(t, fixture, func(t *testing.T, id ID, lang, tone string, r Rendered) {
		if lang != LangHI && lang != LangTA {
			return
		}
		txt := urlRe.ReplaceAllString(r.Text, " ")
		native := 0
		for _, ch := range txt {
			if unicode.Is(script[lang], ch) {
				native++
			}
			assert.False(t, unicode.Is(other[lang], ch), "%s/%s mixes scripts", lang, id)
		}
		assert.Greater(t, native, 10, "%s/%s has too little %s script", lang, id, lang)
		for _, w := range words(txt) {
			if hasLatin(w) && !allowed[w] {
				t.Errorf("%s/%s/%s: Latin word %q", lang, id, tone, w)
			}
		}
	})
}

// English, Hinglish and Tanglish copy is Latin only, and the two Romanised
// languages never mix: the NLU, which decides the reply language, must read
// our Tanglish as Tanglish and our Hinglish as Hinglish.
func TestRomanisedCopyIsLatinAndNeverMixed(t *testing.T) {
	want := map[string]nlu.LangCode{LangHinglish: nlu.LangHinglish, LangTanglish: nlu.LangTanglish}
	other := map[string]nlu.LangCode{LangHinglish: nlu.LangTanglish, LangTanglish: nlu.LangHinglish}
	eachRendered(t, fixture, func(t *testing.T, id ID, lang, tone string, r Rendered) {
		if lang == LangHI || lang == LangTA {
			return
		}
		where := fmt.Sprintf("%s/%s/%s: %s", lang, id, tone, r.Text)
		for _, ch := range r.Text {
			assert.False(t, unicode.IsLetter(ch) && !unicode.Is(unicode.Latin, ch), "%q in %s", ch, where)
		}
		if lang == LangEN {
			return
		}
		got := nlu.Detect(r.Text)
		assert.NotEqual(t, other[lang], got.Code, where)
		if tone == "default" {
			assert.Equal(t, want[lang], got.Code, where)
		}
	})
}

// A template names the word to reply with in quotes, or as STOP / DELIVER.
// The NLU must read each of them as what the sentence says it means.
func TestRepliesTheTemplatesAskForAreUnderstood(t *testing.T) {
	quoted := regexp.MustCompile(`(?:^|[\s(])'([^']+)'`)
	n := map[string]int{}
	eachRendered(t, fixture, func(t *testing.T, id ID, lang, tone string, r Rendered) {
		where := fmt.Sprintf("%s/%s/%s", lang, id, tone)
		keep := strings.Index(r.Text, "DELIVER") // RTO_CONFIRM: words after it also mean "I want it"
		for _, m := range quoted.FindAllStringSubmatchIndex(r.Text, -1) {
			n[lang]++
			asked := r.Text[m[2]:m[3]]
			for _, word := range []string{asked, strings.ToUpper(asked), asked + "."} {
				res := nlu.Parse(word, nlu.Context{Expected: nlu.ExpectConfirm, ReasonCode: nlu.ReasonNotReachable})
				where := fmt.Sprintf("%s: %q %v", where, word, res.Reasons)
				switch {
				case id == AskLandmark: // "no landmark"
					assert.Equal(t, nlu.No, res.YesNo, where)
				case keep >= 0 && m[2] > keep:
					assert.Equal(t, nlu.IntentWantIt, res.Top(), where)
				default:
					assert.Equal(t, nlu.IntentConfirmYes, res.Top(), where)
					assert.True(t, res.Confident, where)
				}
			}
		}
		if strings.Contains(r.Text, "DELIVER") {
			res := nlu.Parse("DELIVER", nlu.Context{Expected: nlu.ExpectConfirm, ReasonCode: nlu.ReasonRefused})
			assert.Equal(t, nlu.IntentWantIt, res.Top(), where)
		}
	})
	assert.GreaterOrEqual(t, n[LangTanglish], 10, "the Tanglish templates name the word to reply with")
	assert.True(t, nlu.Parse("STOP", nlu.Context{}).Flags.Stop)

	// the day and slot words we offer
	for _, lang := range Languages {
		for _, slot := range []string{SlotMorning, SlotAfternoon, SlotEvening} {
			for d := 21; d < 28; d++ {
				text := FormatDate(day(d), lang) + " " + SlotName(slot, lang)
				res := nlu.Parse(text, nlu.Context{Expected: nlu.ExpectDateSlot, ReasonCode: nlu.ReasonNotReachable})
				if assert.NotNil(t, res.Date, text) && assert.NotNil(t, res.Date.Weekday, text) {
					assert.Equal(t, day(d).Weekday(), *res.Date.Weekday, text)
				}
				if assert.NotNil(t, res.Slot, text) {
					assert.Equal(t, slot, *res.Slot, text)
				}
				assert.True(t, res.Confident, "%s: %v", text, res.Reasons)
			}
		}
	}
}

func words(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return !(unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsDigit(r)) })
}

func hasLatin(w string) bool {
	for _, r := range w {
		if unicode.Is(unicode.Latin, r) {
			return true
		}
	}
	return false
}

func TestRenderFallbacks(t *testing.T) {
	r, err := RenderFull(ReattemptConfirm, "fr", "", fixture)
	require.NoError(t, err)
	assert.True(t, r.LangFallback)
	assert.Equal(t, LangEN, r.Lang)
	assert.Contains(t, r.Text, "Tue, 22 Dec")

	r, err = RenderFull(OpenerRefused, LangTA, ToneFormal, fixture)
	require.NoError(t, err)
	assert.True(t, r.ToneFallback)
	assert.False(t, r.LangFallback)
	assert.Equal(t, "default", r.Tone)

	r, err = RenderFull(ReattemptConfirm, LangEN, ToneCrisp, fixture)
	require.NoError(t, err)
	assert.False(t, r.ToneFallback)
	assert.Equal(t, ToneCrisp, r.Tone)
	warm, err := Render(ReattemptConfirm, LangEN, ToneWarm, fixture)
	require.NoError(t, err)
	assert.NotEqual(t, r.Text, warm)

	// Language missing an ID falls back to English.
	c, err := Load(fstest.MapFS{"en.yaml": embedded(t, LangEN), "hi.yaml": {Data: []byte(`STOP_FOOTER: "STOP लिखें"`)}})
	require.NoError(t, err)
	r, err = c.RenderFull(AskDate, LangHI, "", fixture)
	require.NoError(t, err)
	assert.True(t, r.LangFallback)
	assert.Equal(t, LangEN, r.Lang)

	_, err = Render(ID("NOPE"), LangEN, "", fixture)
	assert.ErrorIs(t, err, ErrUnknownID)
}

func TestRequiredVars(t *testing.T) {
	v := fixture
	v.NewCity = ""
	_, err := Render(CityChangeCheck, LangHI, "", v)
	assert.ErrorIs(t, err, ErrMissingVar)
	assert.ErrorContains(t, err, "NewCity")

	v = fixture
	v.Options = nil
	_, err = Render(AskDate, LangTA, "", v)
	assert.ErrorIs(t, err, ErrMissingVar)

	// Optional vars inside {{if}} are fine.
	v = fixture
	v.Landmark, v.FirstName = "", ""
	txt, err := Render(AddressConfirm, LangEN, "", v)
	require.NoError(t, err)
	assert.NotContains(t, txt, "near")
	txt, err = Render(OpenerNotReachable, LangHinglish, "", v)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(txt, "Namaste, Dellivery"), txt)
}

// embedded returns the embedded YAML file for lang.
func embedded(t *testing.T, lang string) *fstest.MapFile {
	t.Helper()
	raw, err := catalogFS.ReadFile(lang + ".yaml")
	require.NoError(t, err)
	return &fstest.MapFile{Data: raw}
}

func TestLoadValidation(t *testing.T) {
	en, err := catalogFS.ReadFile("en.yaml")
	require.NoError(t, err)
	cases := map[string]string{
		"unknown id":   "NOT_A_MESSAGE: \"x\"\n",
		"unknown tone": "STOP_FOOTER:\n  default: \"x\"\n  sarcastic: \"y\"\n",
		"no default":   "STOP_FOOTER:\n  crisp: \"x\"\n",
		"bad template": "STOP_FOOTER: \"{{.Nope\"\n",
		"wrong type":   "STOP_FOOTER: [1, 2]\n",
		"bad yaml":     "STOP_FOOTER: \"unterminated\n",
		"non-str tone": "STOP_FOOTER:\n  default: [1]\n",
	}
	for name, hi := range cases {
		_, err := Load(fstest.MapFS{"en.yaml": {Data: en}, "hi.yaml": {Data: []byte(hi)}})
		assert.Error(t, err, name)
	}
	_, err = Load(fstest.MapFS{"en.yaml": {Data: []byte(`STOP_FOOTER: "Reply STOP"`)}})
	assert.ErrorContains(t, err, "missing")
	_, err = Load(fstest.MapFS{})
	assert.Error(t, err)

	// An unknown field in Vars fails at render time, not silently.
	c, err := Load(fstest.MapFS{"en.yaml": {Data: en}})
	require.NoError(t, err)
	c.t[LangEN][AskDate]["default"] = mustParse(t, "{{.Nope}}")
	_, err = c.Render(AskDate, LangEN, "", fixture)
	assert.Error(t, err)
	c.t[LangEN][AskDate]["default"] = mustParse(t, "<no value>")
	_, err = c.Render(AskDate, LangEN, "", fixture)
	assert.ErrorIs(t, err, ErrNoValue)
}

func mustParse(t *testing.T, s string) *template.Template {
	t.Helper()
	tp, err := template.New("test").Funcs(funcs).Parse(s)
	require.NoError(t, err)
	return tp
}

// ---------------------------------------------------------------------------
// REVIEW.md

// TestReviewDocUpToDate keeps REVIEW.md in sync with the catalogs.
// Regenerate with: UPDATE_REVIEW=1 go test ./internal/agent/templates/ -run ReviewDoc
func TestReviewDocUpToDate(t *testing.T) {
	want := buildReview(t)
	if os.Getenv("UPDATE_REVIEW") == "1" {
		require.NoError(t, os.WriteFile("REVIEW.md", []byte(want), 0o644))
	}
	got, err := os.ReadFile("REVIEW.md")
	require.NoError(t, err, "run with UPDATE_REVIEW=1 to create REVIEW.md")
	assert.Equal(t, want, string(got), "REVIEW.md is stale; run with UPDATE_REVIEW=1")
}

func cell(s string) string {
	s = strings.ReplaceAll(s, "|", `\|`)
	return strings.ReplaceAll(s, "\n", "<br>")
}

func buildReview(t *testing.T) string {
	t.Helper()
	c := Default()
	render := func(id ID, lang, tone string) string {
		s, err := c.Render(id, lang, tone, fixture)
		require.NoError(t, err)
		return cell(s)
	}
	var b strings.Builder
	b.WriteString(`# Template review sheet

Generated from the YAML catalogs by ` + "`TestReviewDocUpToDate`" + ` (regenerate with
` + "`UPDATE_REVIEW=1 go test ./internal/agent/templates/ -run ReviewDoc`" + `). Do not edit by hand:
fix the YAML, then regenerate.

**Status:** Claude (an AI) compared every line with the English on 24 Dec 2026, and
the mistakes it found are fixed. A native speaker has not reviewed the sheet yet.

**For native-speaker review (Hindi, Hinglish, Tamil, Tanglish).** Please check that each
line is natural, polite and clear on a phone screen, that it promises nothing
(no refund, discount, free delivery, guarantee or exact time) and that it
never blames the customer. STOP and DELIVER stay as Latin keywords on purpose.
Mark issues inline or in a PR comment with the ID.

Rendered with fake sample values: name "Test", brand "Acme Wear", item
"Cotton Kurta", COD ₹1,299, date Tue 22 Dec 2026, slot evening, options
22-24 Dec, last valid day 25 Dec, address "Flat 12, Test Residency, Sector 9",
landmark "City Mall", pincode 560038, city Bengaluru (new city Mysuru).

## English / Hindi / Tamil (default tone)

| ID | English | Hindi | Tamil |
|---|---|---|---|
`)
	for _, id := range AllIDs {
		fmt.Fprintf(&b, "| `%s` | %s | %s | %s |\n", id, render(id, LangEN, ""), render(id, LangHI, ""), render(id, LangTA, ""))
	}
	b.WriteString("\n## English / Hinglish (default tone)\n\n| ID | English | Hinglish |\n|---|---|---|\n")
	for _, id := range AllIDs {
		fmt.Fprintf(&b, "| `%s` | %s | %s |\n", id, render(id, LangEN, ""), render(id, LangHinglish, ""))
	}
	b.WriteString("\n## English / Tamil / Tanglish (default tone)\n\n| ID | English | Tamil | Tanglish |\n|---|---|---|---|\n")
	for _, id := range AllIDs {
		fmt.Fprintf(&b, "| `%s` | %s | %s | %s |\n", id, render(id, LangEN, ""), render(id, LangTA, ""), render(id, LangTanglish, ""))
	}
	b.WriteString("\n## Tone variants (crisp / formal)\n\n| ID | Language | Tone | Text |\n|---|---|---|---|\n")
	for _, id := range AllIDs {
		for _, lang := range Languages {
			tones := c.Tones(id, lang)
			sort.Strings(tones)
			for _, tone := range tones {
				if tone == "default" {
					continue
				}
				fmt.Fprintf(&b, "| `%s` | %s | %s | %s |\n", id, lang, tone, render(id, lang, tone))
			}
		}
	}
	return b.String()
}
