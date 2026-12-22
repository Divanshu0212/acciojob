package nlu

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// ExtractAddress pulls line1, landmark and pincode out of one free-text
// message, e.g. "The address is wrong. It is Flat 302, Shanti Apartments,
// Sector 21, near SBI ATM, pincode 560038" or the mixed-script
// "முகவரி தவறு. B-17, Green Park Extension, Hanuman temple அருகில், பின்கோடு 600020".
// It returns nil when nothing address-like is present.
func ExtractAddress(text string) *AddressExpr {
	n := Normalize(text)
	var reasons []string
	raw := Tokenize(n)
	toks, _, _ := defaultLexicon.normalizeTokens(raw)
	a, _ := defaultLexicon.extractAddress(n, raw, defaultLexicon.whenOf(toks), &reasons)
	return a
}

const addrTrim = " \t\n.,;:-–—।|/\\\"'()[]{}!?"

type addrBuilder struct {
	lx       *lexicon
	when     whenTokens
	parts    []addrPart
	landmark string
	city     string
}

type addrPart struct {
	text    string
	content bool // has a digit or an address word
}

// extractAddress implements ExtractAddress on a normalized string.
//
//  1. Pincode: digit runs of 5–7 (6 valid, 5/7 reported invalid). The run
//     after a pincode cue (pincode/pin/पिनकोड/பின்கோடு) wins, else the last run.
//  2. If any sentence has a digit, sentences without digits or landmark cues
//     are dropped ("The address is wrong.", "पता गलत है।").
//  3. Remaining text is cut into comma segments. Leading prefixes ("It is",
//     "Full address:"), apologies and filler are stripped; the pincode and its
//     cue are cut out; a landmark cue (near X / landmark X / X ke paas /
//     X के पास / X அருகில்) yields the landmark; a bare city name becomes
//     CityMention.
//     Segments that only say when ("come tomorrow after 5 pm") are dropped.
//  4. line1 = remaining segments in order, starting at the first one with a
//     digit or an address word (flat, house, plot, sector, lane, nagar...).
func (lx *lexicon) extractAddress(s string, toks []Token, when whenTokens, reasons *[]string) (*AddressExpr, []string) {
	s = blankPhones(s)
	runs := pincodeRuns(s)
	var cands []string
	for _, r := range runs {
		cands = append(cands, r.text)
	}
	var pin *digitRun
	for k := range runs {
		if lx.pinCueBefore(s, toks, runs[k].start) {
			pin = &runs[k]
			break
		}
	}
	if pin == nil && len(runs) > 0 {
		pin = &runs[len(runs)-1]
	}

	b := &addrBuilder{lx: lx, when: when}
	sents := splitSentences(s)
	anyDigit := false
	for _, sp := range sents {
		if hasASCIIDigit(s[sp[0]:sp[1]]) {
			anyDigit = true
			break
		}
	}
	for _, sp := range sents {
		sent := s[sp[0]:sp[1]]
		if anyDigit && !hasASCIIDigit(sent) && !lx.hasLandmarkCue(sent) {
			continue
		}
		for _, seg := range splitSegments(s, sp[0], sp[1]) {
			if lx.isAttemptDispute(s[seg[0]:seg[1]]) {
				continue // "nobody came to my house" is a complaint, not an address
			}
			b.segment(s, seg[0], seg[1], pin)
		}
	}

	if landmarkPronouns[Normalize(strings.ToLower(b.landmark))] || lx.namesNoPlace(b.landmark) {
		b.landmark = ""
	}
	a := &AddressExpr{Landmark: b.landmark, CityMention: b.city}
	first := -1
	for i, p := range b.parts {
		if p.content {
			first = i
			break
		}
	}
	if first >= 0 {
		texts := make([]string, 0, len(b.parts)-first)
		for _, p := range b.parts[first:] {
			texts = append(texts, p.text)
		}
		a.Line1 = strings.Join(texts, ", ")
	}
	if pin != nil {
		a.Pincode = pin.text
		a.PincodeValidFormat = ValidFormat(pin.text)
	}
	if a.Line1 == "" && a.Landmark == "" && a.Pincode == "" && a.CityMention == "" {
		return nil, cands
	}
	*reasons = append(*reasons, fmt.Sprintf("address: line1=%q landmark=%q pincode=%q valid=%v city=%q",
		a.Line1, a.Landmark, a.Pincode, a.PincodeValidFormat, a.CityMention))
	return a, cands
}

// landmarkPronouns: "adhuku munnadi", "uske pehle" (before that) say when, and
// point at no place.
var landmarkPronouns = setOf("that", "this", "it", "uske", "usse", "iske", "isse", "उसके", "उससे", "इसके", "इससे",
	"adhuku", "adhukku", "athuku", "athukku", "idhuku", "idhukku", "அதுக்கு", "அதற்கு", "இதுக்கு", "இதற்கு")

// notPlace reports whether t belongs to a sentence about a place rather than
// to the name of one: a negator, or a word such as "know" or "same".
func (lx *lexicon) notPlace(t *Token) bool {
	return lx.inSet(tsNotPlace, t) || lx.inSet(tsNegPre, t) || lx.inSet(tsNegPost, t)
}

// namesNoPlace: every word next to the landmark cue is such a word ("nothing
// nearby", "லேண்ட்மார்க் எதுவும் இல்லை").
func (lx *lexicon) namesNoPlace(landmark string) bool {
	toks := Tokenize(landmark)
	for i := range toks {
		if !lx.notPlace(&toks[i]) {
			return false
		}
	}
	return len(toks) > 0
}

// bareLandmark: the whole message can be the landmark that was asked for
// ("Ration shop"). A question or a sentence ("I don't know", "same address")
// is not one.
func (lx *lexicon) bareLandmark(n string, toks []Token) bool {
	if len(toks) == 0 || len(toks) > maxBareLandmarkTokens || hasASCIIDigit(n) || lx.isQuestion(n, toks) {
		return false
	}
	for i := range toks {
		if lx.notPlace(&toks[i]) {
			return false
		}
	}
	return true
}

// maxBareLandmarkTokens bounds a message taken whole as the landmark.
const maxBareLandmarkTokens = 8

// pinCueBefore reports whether a pincode cue word precedes byte offset at,
// skipping filler such as "is", "hai", ":".
func (lx *lexicon) pinCueBefore(s string, toks []Token, at int) bool {
	k := -1
	for i := range toks {
		if toks[i].End <= at {
			k = i
		}
	}
	for steps := 0; k >= 0 && steps < 3; k, steps = k-1, steps+1 {
		if lx.inSet(tsPinWord, &toks[k]) {
			return true
		}
		if !lx.inSet(tsNoise, &toks[k]) {
			return false
		}
	}
	return false
}

func (lx *lexicon) hasLandmarkCue(text string) bool {
	return landmarkCueIn(lx, Tokenize(text))
}

func landmarkCueIn(lx *lexicon, toks []Token) bool {
	for _, m := range lx.scan(toks, setOf(catLandmarkPre, catLandmarkPost, catLandmarkEnd)) {
		if m.cat != catLandmarkEnd || m.end == len(toks) {
			return true
		}
	}
	return false
}

// segment processes one comma segment s[a:b].
func (b *addrBuilder) segment(s string, a, e int, pin *digitRun) {
	text := s[a:e]
	forcedLandmark := false
	if i := strings.LastIndex(text, ":"); i >= 0 {
		before := strings.Trim(text[:i], addrTrim)
		btoks := Tokenize(before)
		if covered(b.lx.scan(btoks, setOf(catLandmarkPre)), len(btoks)) && len(btoks) > 0 {
			forcedLandmark = true
		}
		// "Full address:", "Pincode:", "पता:" – the label is dropped.
		a += i + 1
		text = s[a:e]
	}
	if pin != nil && pin.start >= a && pin.end <= e {
		// cut "pincode 560038" out; keep what is left on either side
		left := s[a:pin.start]
		ltoks := Tokenize(left)
		cut := len(left)
		for k := len(ltoks) - 1; k >= 0; k-- {
			if b.lx.inSet(tsPinWord, &ltoks[k]) || b.lx.inSet(tsNoise, &ltoks[k]) {
				cut = ltoks[k].Start
				continue
			}
			break
		}
		if !b.lx.saysWhen(b.when, a, a+cut) {
			b.piece(left[:cut], forcedLandmark)
		}
		if !b.lx.saysWhen(b.when, pin.end, e) {
			b.piece(s[pin.end:e], false)
		}
		return
	}
	if !b.lx.saysWhen(b.when, a, e) {
		b.piece(text, forcedLandmark)
	}
}

// piece handles a fragment with no pincode in it.
func (b *addrBuilder) piece(text string, forcedLandmark bool) {
	text = strings.Trim(text, addrTrim)
	if text == "" {
		return
	}
	toks := Tokenize(text)
	// strip leading prefixes/apologies/filler/yes-no: "It is", "Full address",
	// "Sorry", "माफ़ कीजिए", "yes", "haan" (but "No 8" is a door number)
	for len(toks) > 0 {
		ms := b.lx.scan(toks, setOf(catAddressPrefix, catApology, catAddressFiller, catYes, catNo))
		if len(ms) == 0 || ms[0].start != 0 {
			break
		}
		if yn := ms[0].cat == catYes || ms[0].cat == catNo; yn && (numberAbbrev(toks, 0) || utf8.RuneCountInString(toks[0].Text) < 2) {
			break // "No 8" is a door number; "K Block" is a block letter
		}
		end := ms[0].end
		if end >= len(toks) {
			return
		}
		text = strings.Trim(text[toks[end].Start:], addrTrim)
		toks = Tokenize(text)
	}
	if len(toks) == 0 || b.allNoise(toks) {
		return
	}
	if forcedLandmark {
		b.setLandmark(text)
		return
	}
	cues := b.lx.scan(toks, setOf(catLandmarkPre, catLandmarkPost, catLandmarkEnd))
	// A cue that closes the fragment names what is before it, in English
	// and Tanglish word order too: "Thiru Vi Ka park opposite", "temple
	// behind", "school side la", "mandir ke paas".
	for _, c := range cues {
		if c.cat != catLandmarkEnd {
			if c.end < len(toks) || c.start == 0 {
				break // "near X ..." / "X ke paas": the cue before decides
			}
			continue
		}
		if c.end == len(toks) && c.start > 0 {
			b.setLandmark(text[:toks[c.start].Start])
			return
		}
	}
	for _, c := range cues {
		switch c.cat {
		case catLandmarkEnd:
			continue // only a cue at the end of a fragment
		case catLandmarkPre:
			lm := text[endByte(toks, c.end):]
			// "near Thiru Vi Ka park opposite": drop a closing cue
			for _, e := range cues {
				if e.cat == catLandmarkEnd && e.start >= c.end && e.end == len(toks) {
					lm = text[endByte(toks, c.end):toks[e.start].Start]
					break
				}
			}
			b.setLandmark(lm)
			b.line(text[:toks[c.start].Start])
		default:
			b.setLandmark(text[:toks[c.start].Start])
		}
		return
	}
	b.line(text)
}

func endByte(toks []Token, end int) int {
	return toks[end-1].End
}

func (b *addrBuilder) setLandmark(text string) {
	text = strings.Trim(text, addrTrim)
	toks := Tokenize(text)
	if len(toks) > 0 && (toks[0].Norm == "the" || toks[0].Norm == "a") && len(toks) > 1 {
		text = strings.Trim(text[toks[1].Start:], addrTrim)
	}
	if text == "" || b.landmark != "" || b.allNoise(Tokenize(text)) {
		return
	}
	b.landmark = text
}

func (b *addrBuilder) line(text string) {
	text = strings.Trim(text, addrTrim)
	if text == "" {
		return
	}
	toks := Tokenize(text)
	if len(toks) == 0 || b.allNoise(toks) {
		return
	}
	if ms := b.lx.scan(toks, setOf(catCity)); len(ms) == 1 && ms[0].start == 0 && ms[0].end == len(toks) {
		if b.city == "" {
			b.city = ms[0].value
		}
		return
	}
	content := false
	for i := range toks {
		// house/plot numbers ("302", "12B", "2nd"); long digit runs are phone
		// numbers or ids, not address content
		if n := countASCIIDigits(toks[i].Text); (n > 0 && n <= 5) || b.lx.inSet(tsAddressWord, &toks[i]) {
			content = true
			break
		}
	}
	b.parts = append(b.parts, addrPart{text: text, content: content})
}

func (b *addrBuilder) allNoise(toks []Token) bool {
	covered := make([]bool, len(toks))
	for _, m := range b.lx.scan(toks, setOf(catAddressFiller, catApology, catAddressPrefix, catYes, catNo)) {
		for k := m.start; k < m.end; k++ {
			covered[k] = true
		}
	}
	for i := range toks {
		if !covered[i] && !b.lx.inSet(tsNoise, &toks[i]) && !b.lx.inSet(tsPinWord, &toks[i]) {
			return false
		}
	}
	return true
}

func covered(ms []match, n int) bool {
	c := 0
	for _, m := range ms {
		c += m.end - m.start
	}
	return c == n
}

func countASCIIDigits(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		if isASCIIDigit(s[i]) {
			n++
		}
	}
	return n
}

func hasASCIIDigit(s string) bool {
	for i := 0; i < len(s); i++ {
		if isASCIIDigit(s[i]) {
			return true
		}
	}
	return false
}

// splitSentences returns byte spans of sentences in s.
func splitSentences(s string) [][2]int {
	var out [][2]int
	start := 0
	for i := 0; i < len(s); {
		r, sz := utf8.DecodeRuneInString(s[i:])
		end := false
		switch r {
		case '!', '?', '।', '॥', '\n':
			end = true
		case '.':
			end = isSentenceDot(s, i)
		}
		if end {
			if i > start {
				out = append(out, [2]int{start, i})
			}
			start = i + sz
		}
		i += sz
	}
	if start < len(s) {
		out = append(out, [2]int{start, len(s)})
	}
	return out
}

// splitSegments returns byte spans of comma/semicolon segments of s[a:b].
func splitSegments(s string, a, b int) [][2]int {
	var out [][2]int
	start := a
	for i := a; i < b; i++ {
		if s[i] == ',' || s[i] == ';' {
			if i > start {
				out = append(out, [2]int{start, i})
			}
			start = i + 1
		}
	}
	if start < b {
		out = append(out, [2]int{start, b})
	}
	return out
}
