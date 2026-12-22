package templates

import (
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/Divanshu0212/acciojob/internal/clock"
)

// Supported reply languages (PLANNING.md §5.4).
const (
	LangEN       = "en"
	LangHinglish = "hinglish"
	LangHI       = "hi"
	LangTA       = "ta"
	LangTanglish = "tanglish" // Tamil in Latin letters
)

// Languages lists the catalog languages in review order.
var Languages = []string{LangEN, LangHinglish, LangHI, LangTA, LangTanglish}

// Canonical slot codes (the TMS enum).
const (
	SlotMorning   = "morning"
	SlotAfternoon = "afternoon"
	SlotEvening   = "evening"
)

// NormalizeLang maps a language code to a supported one. ok is false when
// the code is unknown (e.g. "fr") and English is used instead.
func NormalizeLang(lang string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case LangEN, "english":
		return LangEN, true
	case LangHinglish:
		return LangHinglish, true
	case LangHI, "hindi":
		return LangHI, true
	case LangTA, "tamil":
		return LangTA, true
	case LangTanglish:
		return LangTanglish, true
	}
	return LangEN, false
}

// Indexed by time.Weekday (Sunday = 0).
var weekdayNames = map[string][7]string{
	LangEN:       {"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"},
	LangHinglish: {"Ravivar", "Somvar", "Mangalvar", "Budhvar", "Guruvar", "Shukravar", "Shanivar"},
	LangHI:       {"रविवार", "सोमवार", "मंगलवार", "बुधवार", "गुरुवार", "शुक्रवार", "शनिवार"},
	LangTA:       {"ஞாயிறு", "திங்கள்", "செவ்வாய்", "புதன்", "வியாழன்", "வெள்ளி", "சனி"},
	// Tamil speakers type weekdays and months in English ("Tuesday ku").
	// Full names: the Tamil ones have too many spellings (viyazhan, vyazhan).
	LangTanglish: {"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"},
}

var weekdayShortEN = [7]string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}

// Indexed by time.Month - 1.
var monthNames = map[string][12]string{
	LangEN:       {"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"},
	LangHinglish: {"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"},
	LangHI:       {"जनवरी", "फ़रवरी", "मार्च", "अप्रैल", "मई", "जून", "जुलाई", "अगस्त", "सितंबर", "अक्टूबर", "नवंबर", "दिसंबर"},
	LangTA:       {"ஜனவரி", "பிப்ரவரி", "மார்ச்", "ஏப்ரல்", "மே", "ஜூன்", "ஜூலை", "ஆகஸ்ட்", "செப்டம்பர்", "அக்டோபர்", "நவம்பர்", "டிசம்பர்"},
	LangTanglish: {"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"},
}

var slotNames = map[string]map[string]string{
	LangEN:       {SlotMorning: "morning", SlotAfternoon: "afternoon", SlotEvening: "evening"},
	LangHinglish: {SlotMorning: "subah", SlotAfternoon: "dopahar", SlotEvening: "shaam"},
	LangHI:       {SlotMorning: "सुबह", SlotAfternoon: "दोपहर", SlotEvening: "शाम"},
	LangTA:       {SlotMorning: "காலை", SlotAfternoon: "மதியம்", SlotEvening: "மாலை"},
	// "kaalaila" (in the morning) is how the slot is typed as an answer.
	LangTanglish: {SlotMorning: "kaalaila", SlotAfternoon: "madhiyam", SlotEvening: "saayangaalam"},
}

func lang(l string) string { n, _ := NormalizeLang(l); return n }

// WeekdayName is the full localized weekday ("Tuesday", "Mangalvar",
// "मंगलवार", "செவ்வாய்").
func WeekdayName(d time.Weekday, l string) string {
	return weekdayNames[lang(l)][d%7]
}

// FormatDate renders a delivery date in IST, localized: "Tue, 22 Dec",
// "Mangalvar, 22 Dec", "मंगलवार, 22 दिसंबर", "செவ்வாய், 22 டிசம்பர்",
// "Tuesday, 22 Dec" (Tanglish).
// The zero time renders as "".
func FormatDate(t time.Time, l string) string {
	if t.IsZero() {
		return ""
	}
	t = t.In(clock.IST)
	l = lang(l)
	day := weekdayNames[l][t.Weekday()]
	if l == LangEN {
		day = weekdayShortEN[t.Weekday()]
	}
	return day + ", " + strconv.Itoa(t.Day()) + " " + monthNames[l][t.Month()-1]
}

// FormatDates localizes a list of dates (day chips).
func FormatDates(ts []time.Time, l string) []string {
	out := make([]string, 0, len(ts))
	for _, t := range ts {
		if s := FormatDate(t, l); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// SlotName localizes a slot code; unknown codes are returned unchanged.
func SlotName(slot, l string) string {
	if s, ok := slotNames[lang(l)][strings.ToLower(strings.TrimSpace(slot))]; ok {
		return s
	}
	return slot
}

// Tanglish uses "or": Tamil "illa" also means "not", so "madhiyam illa
// saayangaalam" could be read as "not in the afternoon, in the evening".
var orWord = map[string]string{LangEN: "or", LangHinglish: "ya", LangHI: "या", LangTA: "அல்லது", LangTanglish: "or"}

// SlotChoices names the slots a customer can choose from: "morning,
// afternoon or evening", "dopahar ya shaam". No slots means all three.
func SlotChoices(slots []string, l string) string {
	if len(slots) == 0 {
		slots = []string{SlotMorning, SlotAfternoon, SlotEvening}
	}
	names := make([]string, len(slots))
	for i, s := range slots {
		names[i] = SlotName(s, l)
	}
	last := names[len(names)-1]
	if len(names) == 1 {
		return last
	}
	return strings.Join(names[:len(names)-1], ", ") + " " + orWord[lang(l)] + " " + last
}

// FormatINR renders rupees with Indian digit grouping: 1299 -> "₹1,299",
// 123456 -> "₹1,23,456", 1299.5 -> "₹1,299.50". Paise appear only when
// non-zero.
func FormatINR(amount float64) string {
	p := int64(math.Round(math.Abs(amount) * 100))
	rupees, paise := p/100, p%100
	s := groupIndian(strconv.FormatInt(rupees, 10))
	if paise != 0 {
		s += "." + strconv.FormatInt(100+paise, 10)[1:]
	}
	if amount < 0 && p != 0 {
		return "-₹" + s
	}
	return "₹" + s
}

func groupIndian(d string) string {
	if len(d) <= 3 {
		return d
	}
	head, tail := d[:len(d)-3], d[len(d)-3:]
	var parts []string
	for len(head) > 2 {
		parts = append([]string{head[len(head)-2:]}, parts...)
		head = head[:len(head)-2]
	}
	if head != "" {
		parts = append([]string{head}, parts...)
	}
	return strings.Join(parts, ",") + "," + tail
}
