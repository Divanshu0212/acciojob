package templates

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestFormatINR(t *testing.T) {
	cases := map[float64]string{
		0:          "₹0",
		5:          "₹5",
		399:        "₹399",
		1299:       "₹1,299",
		12345:      "₹12,345",
		123456:     "₹1,23,456",
		1234567:    "₹12,34,567",
		12345678.9: "₹1,23,45,678.90",
		1299.5:     "₹1,299.50",
		749.999:    "₹750",
		-1500:      "-₹1,500",
	}
	for in, want := range cases {
		assert.Equal(t, want, FormatINR(in), "%v", in)
	}
}

func TestFormatDate(t *testing.T) {
	d := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC) // a Tuesday
	assert.Equal(t, "Tue, 22 Dec", FormatDate(d, LangEN))
	assert.Equal(t, "Mangalvar, 22 Dec", FormatDate(d, LangHinglish))
	assert.Equal(t, "मंगलवार, 22 दिसंबर", FormatDate(d, LangHI))
	assert.Equal(t, "செவ்வாய், 22 டிசம்பர்", FormatDate(d, LangTA))
	assert.Equal(t, "Tuesday, 22 Dec", FormatDate(d, LangTanglish))
	assert.Equal(t, "Tue, 22 Dec", FormatDate(d, "fr"), "unknown language -> English")
	assert.Equal(t, "", FormatDate(time.Time{}, LangHI))

	// Rendered in IST: 20:00 UTC on the 21st is already the 22nd in India.
	late := time.Date(2026, 12, 21, 20, 0, 0, 0, time.UTC)
	assert.Equal(t, "Tue, 22 Dec", FormatDate(late, LangEN))

	assert.Equal(t, "रविवार, 1 फ़रवरी", FormatDate(time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC), LangHI))
	assert.Equal(t, "ஞாயிறு, 1 பிப்ரவரி", FormatDate(time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC), LangTA))
	assert.Equal(t, []string{"Tue, 22 Dec", "Wed, 23 Dec"}, FormatDates([]time.Time{d, d.AddDate(0, 0, 1), {}}, LangEN))
}

func TestWeekdayAndSlot(t *testing.T) {
	assert.Equal(t, "Tuesday", WeekdayName(time.Tuesday, LangEN))
	assert.Equal(t, "Shukravar", WeekdayName(time.Friday, LangHinglish))
	assert.Equal(t, "रविवार", WeekdayName(time.Sunday, LangHI))
	assert.Equal(t, "சனி", WeekdayName(time.Saturday, LangTA))
	assert.Equal(t, "Saturday", WeekdayName(time.Saturday, LangTanglish))

	want := map[string][3]string{
		LangEN:       {"morning", "afternoon", "evening"},
		LangHinglish: {"subah", "dopahar", "shaam"},
		LangHI:       {"सुबह", "दोपहर", "शाम"},
		LangTA:       {"காலை", "மதியம்", "மாலை"},
		LangTanglish: {"kaalaila", "madhiyam", "saayangaalam"},
	}
	for lang, w := range want {
		for i, slot := range []string{SlotMorning, SlotAfternoon, SlotEvening} {
			assert.Equal(t, w[i], SlotName(slot, lang))
		}
	}
	assert.Equal(t, "shaam", SlotName(" Evening ", LangHinglish))
	assert.Equal(t, "night", SlotName("night", LangHI), "unknown slot passes through")
}

func TestNormalizeLang(t *testing.T) {
	for in, want := range map[string]string{"en": LangEN, "EN": LangEN, "Hindi": LangHI, "hi": LangHI, "ta": LangTA, "tamil": LangTA, "hinglish": LangHinglish,
		"Tanglish": LangTanglish} {
		got, ok := NormalizeLang(in)
		assert.True(t, ok, in)
		assert.Equal(t, want, got, in)
	}
	got, ok := NormalizeLang("fr")
	assert.False(t, ok)
	assert.Equal(t, LangEN, got)
}

func TestViewWeekdayLocalized(t *testing.T) {
	w := makeView(Vars{Date: time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC), CODAmount: 1299}, LangTA)
	assert.Equal(t, "செவ்வாய்", w.Weekday)
	assert.Equal(t, "₹1,299", w.CODAmount)
	assert.Equal(t, "", makeView(Vars{}, LangEN).CODAmount, "zero amount renders empty so required-var checks catch it")
}

func TestSlotChoices(t *testing.T) {
	all := map[string]string{LangEN: "morning, afternoon or evening", LangHinglish: "subah, dopahar ya shaam",
		LangHI: "सुबह, दोपहर या शाम", LangTA: "காலை, மதியம் அல்லது மாலை",
		LangTanglish: "kaalaila, madhiyam or saayangaalam"}
	for l, want := range all {
		assert.Equal(t, want, SlotChoices(nil, l))
	}
	assert.Equal(t, "dopahar ya shaam", SlotChoices([]string{SlotAfternoon, SlotEvening}, LangHinglish))
	assert.Equal(t, "evening", SlotChoices([]string{SlotEvening}, LangEN))
	assert.Equal(t, "madhiyam or saayangaalam", SlotChoices([]string{SlotAfternoon, SlotEvening}, LangTanglish))
}
