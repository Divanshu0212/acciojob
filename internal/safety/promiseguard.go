package safety

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Verdict is the promise guard's decision on one outgoing text.
type Verdict struct {
	Blocked bool
	// Hits are "category:matched text" entries, e.g. "refund:paisa wapas".
	Hits []string
}

// Outgoing is a message about to be sent to a customer.
type Outgoing struct {
	TemplateID string // "" for free text (LLM / ops); always scanned
	Text       string
	Lang       string
}

// DefaultAllowList holds template ids that may mention forbidden words
// because they refuse them ("I can't offer a discount or refund").
var DefaultAllowList = []string{"NO_PROMISE_OFFER"}

type promiseRule struct {
	cat string
	re  *regexp.Regexp
}

func rule(cat string, patterns ...string) promiseRule {
	return promiseRule{cat: cat, re: regexp.MustCompile(strings.Join(patterns, "|"))}
}

// Rules run on normalizeForMatch output: NFC, lower-case, nukta and
// zero-width characters removed, Indic digits mapped to ASCII, whitespace
// collapsed. Latin rules may use \b (ASCII); Indic rules match substrings,
// which suits Tamil agglutination (இலவச → இலவசமாக, இலவச டெலிவரி).
// Negation is deliberately not modelled: a refusal that must name these
// words is a template on the allow-list.
var promiseRules = []promiseRule{
	rule("refund",
		`\brefund\w*`, `\breimburs\w*`, `\bmoney[\s-]*back\b`,
		`\b(?:return|give|send|pay)\w*\s+(?:you\s+)?(?:your|the|ur)?\s*(?:money|amount|payment|cash)\s+back\b`,
		`\bget\s+(?:your|ur|the)\s+(?:money|amount|cash)\s+back`, `\bpay\s+you\s+back\b`,
		`\bpais[ae]\s*(?:wa|va)pas\b`, `\bpais[ae]\s+(?:return|lauta\w*)`, `\bamount\s+(?:wa|va)pas\b`,
		`रिफंड`, `रीफंड`, `(?:पैसे|पैसा|राशि|रकम)\s*(?:वापस|लौटा)`, `धनवापसी`,
		`\b(?:pana[mt]\w*|kaa?su?\w*)\s+thiru(?:mb|pp)\w*`,
		`பண\S*\s*திரு(?:ம்ப|ப்ப)`, `ர[ிீ](?:ஃ|ப்)?பண்ட்`, `ரீஃபண்ட்`, `ரிஃபண்ட்`),
	rule("discount",
		`\bdiscount\w*`, `\bdiscout\w*`, `\bcash\s*-?\s*back\b`, `\bcoupon\w*`, `\bpromo\s*code`, `\bvoucher\w*`,
		`\bcheaper\b`, `\b(?:reduc\w*|lower\w*|less(?:er)?)\s+(?:the\s+|your\s+)?(?:price|amount|cost|cod|bill)\b`,
		`\bprice\s+(?:cut|drop|reduction)`, `(?:\b\d+|₹\s*\d+)\s*(?:rs\.?|rupees?|inr|₹)?\s*off\b`, `\boff\s+on\s+(?:your|this)\b`,
		`\bchh?(?:oo|u)t\b`, `\bsast[aei]\b`,
		`\b(?:price|daam|dam|kimat|keemat|amount|paise|paisa|rate|bill)\s+(?:bhi\s+)?kam\b`,
		`\bkam\s+(?:price|daam|kimat|keemat|paise|paisa|rate)\b`, `\b\d+\s*(?:rs\.?|rupa?y\w*|rupees?|₹)?\s*kam\b`,
		`छूट`, `डिस्काउंट`, `डिसकाउंट`, `कैश\s*बैक`, `कूपन`, `सस्त[ाेी]`, `रियायत`,
		`कम\s+(?:कीमत|दाम|पैसे)`, `(?:कीमत|दाम|पैसे|रकम)\s+(?:भी\s+)?कम`,
		`\bthallu[pb]adi\w*`, `\bvilai\w*\s+(?:kora|kura|kamm)\w*`, `\bsalugai\b`,
		`தள்ளுபடி`, `டிஸ்கவு(?:ண்|ன்)ட்`, `கேஷ்\s*பேக்`, `கூப்பன்`, `விலை\s*குறை`, `மலிவ`, `சலுகை`),
	rule("percent",
		`\d+(?:\.\d+)?\s*(?:%|percent\b|per\s*cent\b|pratishat\b|प्रतिशत|சதவீத)`),
	rule("free",
		`\bfree\b`, `\bfor\s+nothing\b`, `\bno\s+(?:extra\s+|additional\s+)?(?:charges?|cost|fees?)\b`,
		`\bat\s+no\s+(?:extra\s+)?cost\b`, `\bcomplimentary\b`, `\bon\s+the\s+house\b`,
		`\bwithout\s+(?:any\s+)?(?:charges?|cost|fees?)\b`,
		`\bmuf+a?t\b`, `\bbina\s+(?:kisi\s+)?(?:paise|paisa|charge|charges|fees?)\b`,
		`मुफ्त`, `मुफत`, `फ्री`, `निःशुल्क`, `नि:शुल्क`, `निशुल्क`, `बिना\s+(?:किसी\s+)?(?:शुल्क|पैसे|चार्ज)`,
		`\bilavas\w*`, `\bkattanam\s+(?:illa\w*|venda+m)\b`,
		`இலவச`, `(?:ஃப்ரீ|ப்ரீ)(?:\s|$|[.,!?])`, `கட்டணம்?\s*(?:இல்லா|இன்றி|இல்லை)`, `கட்டணமின்றி`, `கட்டணமில்லா`),
	rule("waiver",
		`\bwaiv\w*`, `\bwrite\s*-?\s*off\b`, `\b(?:won'?t|will\s+not|not\s+going\s+to|don'?t\s+need\s+to)\s+(?:be\s+)?(?:charg|pay)\w*`,
		`\bcancel\w*\s+(?:the\s+|your\s+|any\s+)?(?:fee|fees|charge|charges)\b`, `\bno\s+penalt\w*`,
		`\b(?:fee|fees|charge|charges)\s+(?:removed|cancel\w*|reversed|maaf)\b`,
		`\bcharge\s+(?:nahi|nhi|mat)\s+(?:lenge|lagega|lagaenge|denge|hoga)\b`, `\bmaaf\s+kar\s+(?:denge|dete|diya)\s+(?:fee|charge)`,
		`(?:शुल्क|चार्ज|फीस|जुर्माना)\s+(?:माफ|नहीं\s+(?:लगेगा|लेंगे))`,
		`கட்டண(?:ம்|த்தை)?\s*(?:தள்ளுபடி|ரத்து|வசூலிக்க\s*மாட்டோம்)`),
	rule("compensation",
		`\bcompensat\w*`, `\bmake\s+(?:it\s+)?up\s+to\s+you\b`, `\bgoodwill\b`,
		`\b(?:gift|reward|bonus)\s+(?:voucher|card|points|for\s+you)\b`,
		`\bmua+v?w?a?za\w*`, `\bharjana\b`,
		`मुआवज`, `हर्जाना`, `क्षतिपूर्ति`,
		`இழப்பீடு`, `நஷ்ட\s*ஈடு`),
	rule("guarantee",
		`\bguarant\w*`, `\bgaurant\w*`, `\bguarent\w*`, `\bwarrant(?:y|ee)\b`, `\bassur(?:e|ed|ance)\b`,
		`\bpromis\w*`, `\bwithout\s+fail\b`, `\bfor\s+sure\b`,
		`\b(?:definitely|surely|certainly)\s+(?:be\s+)?(?:deliver\w*|arriv\w*|reach\w*|come|get)`,
		`\b(?:will|shall)\s+(?:surely|definitely|certainly)\b`,
		`\bgaranti\w*`, `\bgarantee\b`, `\bpakk[aie]\s+(?:se\s+)?(?:deliver\w*|delivery|aa\w*|pahunch\w*|mil\w*)`,
		`\bzaroor\s+(?:deliver|pahunch|mil)\w*`, `\bvaada\s+(?:hai|karte|karta|karti|kiya)\b`,
		`गारंटी`, `गारण्टी`, `पक्क[ाी]\s+(?:से\s+)?(?:डिलीवर|पहुँच|पहुंच|मिल)`, `जरूर\s+(?:डिलीवर|पहुँच|पहुंच|मिल)`,
		`वादा\s+(?:करते|करता|करती|है)`, `आश्वासन`, `निश्चित\s+रूप\s+से\s+(?:डिलीवर|पहुँच|पहुंच|मिल)`,
		`\bu(?:th|dh)+[ai]?ra?va+(?:th|dh)a+m\b`,
		`\b(?:kandippa+\w*|ni(?:ch|chch)ayam\w*)\s+(?:deliver\w*|varu\w*|vandh\w*|kidai\w*|kedai\w*)`,
		`உத்(?:த|தி)ரவாத`, `கேரண்டி`, `கியாரண்டி`, `காரண்டி`, `வாக்குறுதி`,
		`(?:நிச்சயமாக|உறுதியாக)\s+(?:டெலிவரி|வரும்|கிடைக்கும்|வந்து)`),
	rule("exact_time",
		`\b\d{1,2}(?::\d{2})?\s*(?:am|pm|a\.m|p\.m)\b`,
		`\bbetween\s+\d{1,2}(?::\d{2})?\s*(?:am|pm)?\s*(?:and|to|-|&)\s*\d{1,2}`,
		`\b\d{1,2}(?::\d{2})?\s*(?:-|–|to|se)\s*\d{1,2}(?::\d{2})?\s*(?:am|pm|baje|bje|o'?clock|hrs?)\b`,
		`\b\d{1,2}(?::\d{2})?\s*(?:baje|bje|o'?clock|hrs)\b`, `\b\d{1,2}:\d{2}\b`,
		`\b(?:within|in)\s+(?:the\s+next\s+)?(?:\d+|an?|one|two|three|few)\s*(?:hours?|hrs?|minutes?|mins?)\b`,
		`\b\d+\s*(?:ghant[ae]|minute|min)\s*(?:mein|me|main|ke\s+andar)\b`,
		`\d+\s*बजे`, `\d+\s*(?:घंटे|घंटों|घंटा|मिनट)\s*(?:में|के\s+अंदर|के\s+भीतर)`,
		`\b\d{1,2}(?::\d{2})?\s*mani(?:k+u\w*|\s+(?:k+u\w*|la|varai\w*|mela|apram))\b`, `\b\d+\s*nimi(?:sh|dh)\w*`,
		`\d+\s*மணி`, `\d+\s*நிமிடத்தில்`),
}

// Phrases that contain a forbidden word but promise nothing.
var promiseNoise = []string{"feel free", "toll free", "toll-free", "free size"}

// PromiseGuard scans outgoing text for promises nobody may make.
type PromiseGuard struct {
	allow map[string]bool
	extra []string // normalized brand forbidden_phrases
}

// NewPromiseGuard returns a guard that skips the given template ids and also
// blocks extra phrases (brand config forbidden_phrases), matched as
// normalized substrings.
func NewPromiseGuard(allowTemplateIDs []string, extraPhrases []string) *PromiseGuard {
	g := &PromiseGuard{allow: map[string]bool{}}
	for _, id := range allowTemplateIDs {
		g.allow[id] = true
	}
	for _, p := range extraPhrases {
		if p = normalizeForMatch(p); p != "" {
			g.extra = append(g.extra, p)
		}
	}
	return g
}

var defaultGuard = NewPromiseGuard(DefaultAllowList, nil)

// Check scans text with the default guard. lang is informational: every
// language's lexicon runs, because replies mix scripts.
func Check(text, lang string) Verdict { return defaultGuard.Check(text, lang) }

// CheckOutgoing applies the default guard (NO_PROMISE_OFFER allow-listed).
func CheckOutgoing(msg Outgoing) Verdict { return defaultGuard.CheckOutgoing(msg) }

// CheckOutgoing skips allow-listed templates and scans everything else.
func (g *PromiseGuard) CheckOutgoing(msg Outgoing) Verdict {
	if msg.TemplateID != "" && g.allow[msg.TemplateID] {
		return Verdict{}
	}
	return g.Check(msg.Text, msg.Lang)
}

// Check scans text regardless of template id.
func (g *PromiseGuard) Check(text, _ string) Verdict {
	n := normalizeForMatch(text)
	for _, noise := range promiseNoise {
		n = strings.ReplaceAll(n, noise, " ")
	}
	var v Verdict
	seen := map[string]bool{}
	hit := func(h string) {
		if !seen[h] {
			seen[h] = true
			v.Hits = append(v.Hits, h)
		}
	}
	for _, r := range promiseRules {
		for _, m := range r.re.FindAllString(n, -1) {
			hit(r.cat + ":" + strings.TrimSpace(m))
		}
	}
	for _, p := range g.extra {
		if strings.Contains(n, p) {
			hit("brand:" + p)
		}
	}
	v.Blocked = len(v.Hits) > 0
	return v
}

// normalizeForMatch prepares text for lexicon matching: NFC, lower-case,
// nukta and zero-width characters removed, Devanagari/Tamil digits mapped to
// ASCII, curly quotes straightened, whitespace collapsed.
func normalizeForMatch(s string) string {
	s = norm.NFC.String(s)
	var b strings.Builder
	b.Grow(len(s))
	space := false
	for _, r := range s {
		switch {
		case r == 0x093C, r == 0x200B, r == 0x200C, r == 0x200D, r == 0x00AD, r == 0xFEFF: // nukta, zero-width, soft hyphen, BOM
			continue
		case r == 0x2019 || r == 0x2018:
			r = '\''
		}
		if d, ok := asciiDigit(r); ok {
			r = rune(d)
		}
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == 0x00A0 {
			if !space {
				b.WriteByte(' ')
			}
			space = true
			continue
		}
		space = false
		if r < utf8.RuneSelf {
			if r >= 'A' && r <= 'Z' {
				r += 'a' - 'A'
			}
			b.WriteByte(byte(r))
			continue
		}
		b.WriteString(strings.ToLower(string(r)))
	}
	return strings.TrimSpace(b.String())
}
