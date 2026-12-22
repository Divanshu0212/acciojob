package engine

import (
	"time"

	"github.com/Divanshu0212/acciojob/internal/agent/datewin"
	"github.com/Divanshu0212/acciojob/internal/agent/templates"
	"github.com/Divanshu0212/acciojob/internal/store"
)

// reply is one outbound bubble before rendering.
type reply struct {
	id    templates.ID
	vars  templates.Vars
	chips []store.Chip
	card  *store.Card
	// final: allowed in a closed state (closing line, one-time followup).
	final bool
	// echoes: the template repeats customer text (address read-back).
	echoes bool
	// free: LLM free text (promise-guarded); id is the template it replaces.
	free string
	// appendHint: a second-language line appended to the text (LANG_HINT).
	appendHint string
}

// chipText is the localized label of a fixed chip. Values are the label
// itself: each label parses back to the intended intent in internal/agent/nlu.
var chipText = map[string]map[string]string{
	"deliver": {"en": "Deliver it", "hinglish": "Deliver karo", "hi": "डिलीवर कर दीजिए", "ta": "டெலிவரி செய்யுங்கள்", "tanglish": "Deliver pannunga"},
	"return":  {"en": "Return it", "hinglish": "Wapas bhej do", "hi": "वापस भेज दीजिए", "ta": "திருப்பி அனுப்புங்கள்", "tanglish": "Return pannunga"},
	"online":  {"en": "Pay online", "hinglish": "Online pay karunga", "hi": "ऑनलाइन भुगतान करूँगा", "ta": "ஆன்லைனில் செலுத்துகிறேன்", "tanglish": "Online la pay panren"},
	"cash":    {"en": "Pay cash later", "hinglish": "Baad mein cash dunga", "hi": "बाद में नकद दूँगा", "ta": "பிறகு பணமாக தருகிறேன்", "tanglish": "Apram cash tharen"},
	"yes":     {"en": "Yes", "hinglish": "Haan", "hi": "हाँ", "ta": "ஆம்", "tanglish": "Aama"},
	"human":   {"en": "Talk to a human", "hinglish": "Insaan se baat karao", "hi": "किसी इंसान से बात कराइए", "ta": "மனிதரிடம் பேச வேண்டும்", "tanglish": "Yaaravadhu kitta pesanum"},
}

func chip(key, lang string) store.Chip {
	l, _ := templates.NormalizeLang(lang)
	s := chipText[key][l]
	if s == "" {
		s = chipText[key]["en"]
	}
	return store.Chip{Label: s, Value: s}
}

func chips(lang string, keys ...string) []store.Chip {
	out := make([]store.Chip, 0, len(keys))
	for _, k := range keys {
		out = append(out, chip(k, lang))
	}
	return out
}

// dayChips are the valid re-attempt days (window, no Sunday, today only
// while a slot is open), optionally only days where slot is bookable.
func dayChips(rules datewin.Rules, now time.Time, lang, slot string) ([]time.Time, []store.Chip) {
	var days []time.Time
	var out []store.Chip
	for _, o := range rules.ValidDays(now) {
		if slot != "" && !contains(o.Slots, slot) {
			continue
		}
		days = append(days, o.Date)
		l := templates.FormatDate(o.Date, lang)
		out = append(out, store.Chip{Label: l, Value: l})
	}
	return days, out
}

func optionDays(opts []datewin.Option) []time.Time {
	out := make([]time.Time, 0, len(opts))
	for _, o := range opts {
		out = append(out, o.Date)
	}
	return out
}

func dateChips(days []time.Time, lang string) []store.Chip {
	out := make([]store.Chip, 0, len(days))
	for _, d := range days {
		l := templates.FormatDate(d, lang)
		out = append(out, store.Chip{Label: l, Value: l})
	}
	return out
}

func slotChips(lang string, slots []string) []store.Chip {
	out := make([]store.Chip, 0, len(slots))
	for _, s := range slots {
		l := templates.SlotName(s, lang)
		out = append(out, store.Chip{Label: l, Value: l})
	}
	return out
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}
