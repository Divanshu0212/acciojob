// Package safety holds the guard rails that sit between customer text, the
// LLM, logs and outgoing messages (PLANNING.md §5.5):
//
//   - pii.go: a reversible, per-conversation PII vault (Mask/Unmask) plus a
//     stateless regex-only LogMasker for logging.MaskingHandler.
//   - promiseguard.go: blocks outgoing free text that promises refunds,
//     discounts, free delivery, guarantees or exact times.
//   - injection.go: flags prompt-injection attempts in customer text.
//   - suppression.go: phone hashing and the opt-out (STOP) send gate.
//
// # What is masked, and what is not
//
// Masked: the customer's full name and name tokens (>= 3 runes), phone
// numbers (seeded and any Indian mobile), emails, UPI ids, Aadhaar-like
// 12-digit ids, PAN, the seeded address line1, house/flat/plot/door numbers
// in English, Hinglish, Hindi and Tamil, and what a customer types that is
// not on the order: a numbered street or building ("221 MG Road", "302,
// Shanti Apartments") and a name they introduce ("mera naam Rahul hai",
// "my brother Rahul"), see typed.go.
//
// Deliberately NOT masked: 6-digit pincodes, city names, landmarks and an
// area named without a number. They are not personal on their own, and the
// agent and the LLM need them to reason about serviceability and to read an
// address back. Digit runs longer
// than 12 digits, AWBs (DLV46F8100000), ISO timestamps and hex/UUID
// identifiers are left alone so logs stay debuggable.
//
// Go's regexp is RE2: no lookbehind and an ASCII-only \b. Boundaries are
// therefore checked in code (see accept funcs), Unicode-aware.
package safety

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// Kind is a PII category; it names the placeholder (<KIND_n>).
type Kind string

// PII kinds.
const (
	KindName    Kind = "NAME"
	KindPhone   Kind = "PHONE"
	KindEmail   Kind = "EMAIL"
	KindUPI     Kind = "UPI"
	KindID      Kind = "ID"       // Aadhaar-like, PAN
	KindAddrNum Kind = "ADDR_NUM" // house / flat / plot / door numbers
	KindAddr    Kind = "ADDR"     // the seeded address line1
)

// Seed is the known PII for one conversation, taken from the NDR record.
type Seed struct {
	Name         string
	Phone        string
	AddressLine1 string
	// City is never masked; it is used to avoid masking a name token that
	// equals the city.
	City string
	// Extra holds additional name spellings to mask, e.g. Devanagari or
	// Tamil transliterations of Name. An entry with >= 10 digits is treated
	// as an extra phone number.
	Extra []string
}

// Finding is one detected PII span.
type Finding struct {
	Kind  Kind
	Text  string
	Start int // byte offsets into the scanned text
	End   int
}

// ---------------------------------------------------------------------------
// detectors

type span struct {
	start, end int
	kind       Kind
	prio       int
	literal    bool // an existing placeholder found in the input
}

type detector struct {
	re     *regexp.Regexp
	kind   Kind
	prio   int
	group  int // submatch group to mask; 0 = whole match
	accept func(s string, start, end int) bool
}

// find returns every accepted match. A rejected match is retried one rune
// further on, so a bad alignment never hides a good one (RE2 has no
// lookbehind to express the boundary rules).
func (d *detector) find(s string, out []span) []span {
	pos := 0
	for pos <= len(s) {
		loc := d.re.FindStringSubmatchIndex(s[pos:])
		if loc == nil {
			break
		}
		ms, me := loc[0]+pos, loc[1]+pos
		st, en := ms, me
		if d.group > 0 {
			if loc[2*d.group] < 0 {
				pos = advance(s, ms)
				continue
			}
			st, en = loc[2*d.group]+pos, loc[2*d.group+1]+pos
		}
		if en > st && (d.accept == nil || d.accept(s, st, en)) {
			out = append(out, span{start: st, end: en, kind: d.kind, prio: d.prio})
			if me > ms {
				pos = me
			} else {
				pos = advance(s, ms)
			}
			continue
		}
		pos = advance(s, ms)
	}
	return out
}

func advance(s string, i int) int {
	if i >= len(s) {
		return len(s) + 1
	}
	_, n := utf8.DecodeRuneInString(s[i:])
	return i + n
}

func runeBefore(s string, i int) (rune, bool) {
	if i <= 0 {
		return 0, false
	}
	r, _ := utf8.DecodeLastRuneInString(s[:i])
	return r, true
}

func runeAfter(s string, i int) (rune, bool) {
	if i >= len(s) {
		return 0, false
	}
	r, _ := utf8.DecodeRuneInString(s[i:])
	return r, true
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) || r == '_'
}

func isLatinLetterOrDigit(r rune) bool {
	return unicode.IsDigit(r) || (unicode.IsLetter(r) && unicode.Is(unicode.Latin, r)) || r == '_'
}

// notWordAround: neither neighbour is a letter, digit, mark or underscore.
func notWordAround(s string, start, end int) bool {
	if r, ok := runeBefore(s, start); ok && isWordRune(r) {
		return false
	}
	if r, ok := runeAfter(s, end); ok && isWordRune(r) {
		return false
	}
	return true
}

func isHexish(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F') || b == '-'
}

// inHexIdentifier reports whether [start,end) sits inside a long run of hex
// digits and dashes that contains a hex letter: a UUID, hash or idempotency
// key, never a phone number.
func inHexIdentifier(s string, start, end int) bool {
	a, b := start, end
	for a > 0 && isHexish(s[a-1]) {
		a--
	}
	for b < len(s) && isHexish(s[b]) {
		b++
	}
	if b-a < 16 {
		return false
	}
	for i := a; i < b; i++ {
		c := s[i]
		if (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F') {
			return true
		}
	}
	return false
}

// numericAccept: used for phones and ids. No digit/letter/underscore on
// either side (any script) and not part of a hex identifier.
func numericAccept(s string, start, end int) bool {
	return notWordAround(s, start, end) && !inHexIdentifier(s, start, end)
}

// prevASCIIWord returns the lower-cased ASCII word immediately before i
// (skipping spaces and punctuation like '.' or ':').
func prevASCIIWord(s string, i int) string {
	j := i
	for j > 0 && (s[j-1] == ' ' || s[j-1] == '.' || s[j-1] == ':' || s[j-1] == '\t') {
		j--
	}
	k := j
	for k > 0 && ((s[k-1] >= 'a' && s[k-1] <= 'z') || (s[k-1] >= 'A' && s[k-1] <= 'Z')) {
		k--
	}
	return strings.ToLower(s[k:j])
}

// Words that legitimately precede "#n" or "n, Capital" without being an
// address number ("attempt #2", "Sector 21, Noida", "Rs 499, Thanks").
var notHouseContext = map[string]bool{
	"attempt": true, "retry": true, "try": true, "page": true, "row": true, "line": true,
	"item": true, "step": true, "issue": true, "pr": true, "job": true, "run": true,
	"order": true, "ticket": true, "sector": true, "phase": true, "stage": true,
	"ward": true, "lane": true, "road": true, "street": true, "main": true, "cross": true,
	"rs": true, "inr": true, "pin": true, "pincode": true, "code": true, "version": true, "v": true,
}

// Digit classes include Devanagari and Tamil digits.
const (
	dAny = `[0-9\x{0966}-\x{096F}\x{0BE6}-\x{0BEF}]`
	d69  = `[6-9\x{096C}-\x{096F}\x{0BEC}-\x{0BEF}]`
	d29  = `[2-9\x{0968}-\x{096F}\x{0BE8}-\x{0BEF}]`
	// A house number: optional letter prefix (B-, A/), 1-5 digits, optional
	// letter suffix, optional /n or -n parts. Pincodes (6 digits) never fit.
	houseNum = `(?:[A-Za-z]{1,2}[-/])?[A-Za-z]?` + dAny + `{1,5}[A-Za-z]?(?:[-/](?:` + dAny + `{1,5}[A-Za-z]?|[A-Za-z]\b))*`
)

// houseAccept: the keyword is not glued to a preceding word, and the number
// is not followed by more digits (so "No. 560038" stays a pincode).
func houseAccept(s string, start, end int) bool {
	if r, ok := runeBefore(s, start); ok && isWordRune(r) {
		return false
	}
	if r, ok := runeAfter(s, end); ok && (unicode.IsDigit(r) || isLatinLetterOrDigit(r)) {
		return false
	}
	return true
}

func hashAccept(s string, start, end int) bool {
	if !houseAccept(s, start, end) {
		return false
	}
	return !notHouseContext[prevASCIIWord(s, start)]
}

func leadingNumAccept(s string, start, end int) bool {
	if r, ok := runeBefore(s, start); ok {
		switch {
		case r == ' ' || r == ',' || r == ':' || r == '(' || r == '\n' || r == '\t':
		default:
			return false
		}
	}
	return !notHouseContext[prevASCIIWord(s, start)]
}

// regexLayer holds the identifiers and house numbers; textLayer (typed.go)
// adds what customers type and is what the Vault, LogMasker and Detect use.
var regexLayer = []*detector{
	// Emails before UPI: an email is the longer span and wins the overlap.
	{
		re:   regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9\-]+(?:\.[A-Za-z0-9\-]+)*\.[A-Za-z]{2,}`),
		kind: KindEmail, prio: 9,
		accept: func(s string, a, b int) bool {
			if r, ok := runeBefore(s, a); ok && (isLatinLetterOrDigit(r) || strings.ContainsRune("._%+-", r)) {
				return false
			}
			if r, ok := runeAfter(s, b); ok && isLatinLetterOrDigit(r) {
				return false
			}
			return true
		},
	},
	{
		re:   regexp.MustCompile(`[A-Za-z0-9._\-]{2,256}@[A-Za-z]{2,64}`),
		kind: KindUPI, prio: 8,
		accept: func(s string, a, b int) bool {
			if r, ok := runeBefore(s, a); ok && (isLatinLetterOrDigit(r) || strings.ContainsRune("._-", r)) {
				return false
			}
			if r, ok := runeAfter(s, b); ok && (isLatinLetterOrDigit(r) || r == '.' || r == '-') {
				return false
			}
			return true
		},
	},
	{
		re:     regexp.MustCompile(`(?:(?:\+|00)\s?91[\s\-]?|91[\s\-]?|0)?` + d69 + `(?:[\s\-]?` + dAny + `){9}`),
		kind:   KindPhone,
		prio:   7,
		accept: numericAccept,
	},
	{
		re:     regexp.MustCompile(d29 + dAny + `{3}[\s\-]?` + dAny + `{4}[\s\-]?` + dAny + `{4}`),
		kind:   KindID,
		prio:   6,
		accept: numericAccept,
	},
	{
		re:   regexp.MustCompile(`[A-Z]{5}[0-9]{4}[A-Z]`),
		kind: KindID, prio: 6,
		accept: notWordAround,
	},
	// House numbers, English / Hinglish. Strong keywords need no "no.".
	{
		re: regexp.MustCompile(`(?i)(?:flat|house|plot|door|villa|apt|qtr|quarter|makaan|makan|[hd]\.?\s?no)\.?\s*(?:no\.?|number|num\.?|#)?\s*[:.\-]?\s*` +
			houseNum),
		kind: KindAddrNum, prio: 5, accept: houseAccept,
	},
	// Weak keywords need an explicit "no"/"number"/"#".
	{
		re:   regexp.MustCompile(`(?i)(?:ghar|shop|room|unit|block|bldg|building|gali)\s*(?:no\.?|number|num\.?|#)\s*[:.\-]?\s*` + houseNum),
		kind: KindAddrNum, prio: 5, accept: houseAccept,
	},
	{
		re:   regexp.MustCompile(`(?:No\.|no\.|NO\.|No\s|NO\s)\s*` + houseNum),
		kind: KindAddrNum, prio: 4, accept: houseAccept,
	},
	{
		re:   regexp.MustCompile(`#\s?` + houseNum),
		kind: KindAddrNum, prio: 4, accept: hashAccept,
	},
	{
		re:   regexp.MustCompile(`[A-Z]{1,2}[\-/]` + dAny + `{1,4}[A-Za-z]?(?:[\-/]` + dAny + `{1,4})*`),
		kind: KindAddrNum, prio: 4, accept: houseAccept,
	},
	// "302, Shanti Apartments": a short number opening an address segment.
	{
		re:    regexp.MustCompile(`(` + dAny + `{1,5}[A-Za-z]?(?:[/\-]` + dAny + `{1,5}[A-Za-z]?)?)\s*,\s*\p{Lu}`),
		kind:  KindAddrNum,
		prio:  3,
		group: 1,
		accept: func(s string, a, b int) bool {
			return leadingNumAccept(s, a, b)
		},
	},
	// Hindi (Devanagari). फ़ may arrive precomposed (U+095E) or as फ+nukta.
	{
		re:   regexp.MustCompile(`(?:मकान|मकाँ|फ्लैट|फ़्लैट|\x{095E}्लैट|प्लॉट|प्लाट|हाउस|म\.\s?)\s*(?:नं\.?|नंबर|नम्बर|संख्या|क्रमांक|न\.)?\s*[:.\-]?\s*` + houseNum),
		kind: KindAddrNum, prio: 5, accept: houseAccept,
	},
	{
		re:   regexp.MustCompile(`(?:घर|दुकान|कमरा|गली)\s*(?:नं\.?|नंबर|नम्बर|संख्या|क्रमांक)\s*[:.\-]?\s*` + houseNum),
		kind: KindAddrNum, prio: 5, accept: houseAccept,
	},
	// Tamil.
	{
		re:   regexp.MustCompile(`(?:பிளாட்|ப்ளாட்|பிளாட்டு|பிளாட்\s?எண்)\s*(?:எண்|நம்பர்|நெ\.)?\s*[:.\-]?\s*` + houseNum),
		kind: KindAddrNum, prio: 5, accept: houseAccept,
	},
	{
		re:   regexp.MustCompile(`(?:கதவு|வீட்டு|வீடு|மனை|கடை|டோர்)\s*(?:எண்|நம்பர்|நெ\.?)\s*[:.\-]?\s*` + houseNum),
		kind: KindAddrNum, prio: 5, accept: houseAccept,
	},
}

var placeholderRe = regexp.MustCompile(`<(ADDR_NUM|ADDR|NAME|PHONE|EMAIL|UPI|ID)_([0-9]+)>`)

// resolve picks non-overlapping spans: longest first, then priority, then
// leftmost. Returns them sorted by start.
func resolve(c []span) []span {
	if len(c) == 0 {
		return nil
	}
	sort.SliceStable(c, func(i, j int) bool {
		// Placeholder literals already in the text always win.
		if pi, pj := c[i].literal, c[j].literal; pi != pj {
			return pi
		}
		li, lj := c[i].end-c[i].start, c[j].end-c[j].start
		if li != lj {
			return li > lj
		}
		if c[i].prio != c[j].prio {
			return c[i].prio > c[j].prio
		}
		return c[i].start < c[j].start
	})
	var out []span
	for _, s := range c {
		ok := true
		for _, o := range out {
			if s.start < o.end && o.start < s.end {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].start < out[j].start })
	return out
}

func scan(text string, dets []*detector) []span {
	var c []span
	for _, d := range dets {
		c = d.find(text, c)
	}
	return c
}

func placeholderSpans(text string) []span {
	var out []span
	for _, loc := range placeholderRe.FindAllStringSubmatchIndex(text, -1) {
		out = append(out, span{start: loc[0], end: loc[1], kind: Kind(text[loc[2]:loc[3]]), prio: 100, literal: true})
	}
	return out
}

// ---------------------------------------------------------------------------
// seeds

// Name tokens that are also everyday words: masked only in the exact casing
// of the seed (so "Will Sharma" does not eat "I will be home").
var commonWordNames = map[string]bool{
	"will": true, "may": true, "hope": true, "joy": true, "rose": true, "ruby": true,
	"sunny": true, "happy": true, "lucky": true, "baby": true, "honey": true, "pinky": true,
	"sweety": true, "golu": true, "chand": true, "suraj": true, "asha": true, "prem": true,
	"sona": true, "shanti": true, "deep": true, "ram": true, "raja": true, "rani": true,
	"jai": true, "jay": true, "kiran": true, "amber": true, "sky": true, "kal": true,
}

var honorifics = map[string]bool{
	"mr": true, "mrs": true, "ms": true, "miss": true, "dr": true, "smt": true,
	"shri": true, "sri": true, "shree": true, "prof": true, "er": true,
}

func isIndic(r rune) bool {
	return unicode.Is(unicode.Devanagari, r) || unicode.Is(unicode.Tamil, r)
}

// wordLiteral builds a detector for a literal phrase whose words may be
// separated by any whitespace/punctuation run.
func wordLiteral(phrase string, kind Kind, prio int, caseSensitive bool) *detector {
	words := strings.FieldsFunc(phrase, func(r rune) bool { return !(unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsDigit(r)) })
	if len(words) == 0 {
		return nil
	}
	parts := make([]string, len(words))
	for i, w := range words {
		parts[i] = regexp.QuoteMeta(w)
	}
	pat := strings.Join(parts, `[\s,.\-/]*`)
	if !caseSensitive {
		pat = `(?i)` + pat
	}
	last, _ := utf8.DecodeLastRuneInString(words[len(words)-1])
	indicTail := isIndic(last)
	return &detector{
		re: regexp.MustCompile(pat), kind: kind, prio: prio,
		accept: func(s string, a, b int) bool {
			if r, ok := runeBefore(s, a); ok && isWordRune(r) {
				return false
			}
			r, ok := runeAfter(s, b)
			switch {
			case !ok:
				return true
			case isLatinLetterOrDigit(r), unicode.IsMark(r):
				// "Testing" is not "Test"; a mark means we cut a cluster.
				return false
			case isIndic(r):
				// Indic words take suffixes (கார்த்திக்கிடம், "to Karthik"),
				// and a Latin name can carry a Tamil/Hindi suffix glued on.
				return true
			case isWordRune(r):
				return indicTail
			}
			return true
		},
	}
}

func digitsOf(s string) string {
	var b strings.Builder
	for _, r := range s {
		if d, ok := asciiDigit(r); ok {
			b.WriteByte(d)
		}
	}
	return b.String()
}

func asciiDigit(r rune) (byte, bool) {
	switch {
	case r >= '0' && r <= '9':
		return byte(r), true
	case r >= 0x0966 && r <= 0x096F:
		return byte('0' + r - 0x0966), true
	case r >= 0x0BE6 && r <= 0x0BEF:
		return byte('0' + r - 0x0BE6), true
	}
	return 0, false
}

// phoneSeed matches the last 10 digits of phone with any +91/91/0 prefix
// and optional space, dash or dot between digits.
func phoneSeed(phone string, prio int) *detector {
	d := digitsOf(phone)
	if len(d) < 10 {
		return nil
	}
	d = d[len(d)-10:]
	var b strings.Builder
	b.WriteString(`(?:(?:\+|00)\s?91[\s\-.]?|91[\s\-.]?|0)?`)
	for i := 0; i < len(d); i++ {
		if i > 0 {
			b.WriteString(`[\s\-.]?`)
		}
		b.WriteByte(d[i])
	}
	return &detector{re: regexp.MustCompile(b.String()), kind: KindPhone, prio: prio, accept: func(s string, a, e int) bool {
		if r, ok := runeBefore(s, a); ok && unicode.IsDigit(r) {
			return false
		}
		if r, ok := runeAfter(s, e); ok && unicode.IsDigit(r) {
			return false
		}
		return true
	}}
}

// bareToken masks a house-number token wherever it stands alone.
func bareToken(tok string, prio int) *detector {
	return &detector{
		re:   regexp.MustCompile(`(?i)` + regexp.QuoteMeta(tok)),
		kind: KindAddrNum, prio: prio,
		accept: func(s string, a, b int) bool {
			if r, ok := runeBefore(s, a); ok && (unicode.IsDigit(r) || isLatinLetterOrDigit(r)) {
				return false
			}
			if r, ok := runeAfter(s, b); ok && (unicode.IsDigit(r) || isLatinLetterOrDigit(r)) {
				return false
			}
			return true
		},
	}
}

var leadingTokenRe = regexp.MustCompile(`^\s*((?:[A-Za-z]{1,2}\s?[-/]\s?)?[A-Za-z]?` + dAny + `{1,6}[A-Za-z]?(?:[/\-]` + dAny + `{1,5}[A-Za-z]?)*)\b`)
var numberPartRe = regexp.MustCompile(`(?:[A-Za-z]{1,2}[-/])?[A-Za-z]?` + dAny + `{1,5}[A-Za-z]?(?:[/\-][0-9A-Za-z]{1,5})*$`)

// houseTokens extracts the house-number token(s) of an address line1.
func houseTokens(line1 string) (phrases, bare []string) {
	for _, sp := range resolve(scan(line1, regexLayer)) {
		if sp.kind == KindAddrNum {
			p := strings.TrimSpace(line1[sp.start:sp.end])
			phrases = append(phrases, p)
			if m := numberPartRe.FindString(p); m != "" && m != p {
				bare = append(bare, m)
			}
		}
	}
	if m := leadingTokenRe.FindStringSubmatch(line1); m != nil {
		bare = append(bare, m[1])
	}
	// A bare token is only safe to mask on its own when it is distinctive:
	// 3+ characters or containing a letter/separator. "12" alone would eat
	// dates ("12 Dec"); the context patterns still catch "House 12".
	var keep []string
	for _, t := range bare {
		distinctive := utf8.RuneCountInString(t) >= 3 || strings.ContainsAny(t, "-/") ||
			strings.IndexFunc(t, unicode.IsLetter) >= 0
		if distinctive {
			keep = append(keep, t)
		}
	}
	return phrases, keep
}

func seedDetectors(seed Seed) []*detector {
	var out []*detector
	add := func(d *detector) {
		if d != nil {
			out = append(out, d)
		}
	}
	city := strings.ToLower(strings.TrimSpace(seed.City))
	names := []string{seed.Name}
	for _, e := range seed.Extra {
		if len(digitsOf(e)) >= 10 {
			add(phoneSeed(e, 20))
			continue
		}
		names = append(names, e)
	}
	seen := map[string]bool{}
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n == "" {
			continue
		}
		add(wordLiteral(n, KindName, 20, false))
		for _, tok := range strings.FieldsFunc(n, func(r rune) bool { return !(unicode.IsLetter(r) || unicode.IsMark(r)) }) {
			low := strings.ToLower(tok)
			if utf8.RuneCountInString(tok) < 3 || honorifics[low] || low == city || seen[tok] {
				continue
			}
			seen[tok] = true
			add(wordLiteral(tok, KindName, 19, commonWordNames[low]))
		}
	}
	add(phoneSeed(seed.Phone, 20))
	if l1 := strings.TrimSpace(seed.AddressLine1); l1 != "" {
		add(wordLiteral(l1, KindAddr, 30, false))
		phrases, bare := houseTokens(l1)
		for _, p := range phrases {
			add(wordLiteral(p, KindAddrNum, 18, false))
		}
		for _, b := range bare {
			add(bareToken(b, 17))
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// Vault

// Vault masks PII in text with stable placeholders and restores them. Use
// one per conversation. It is safe for concurrent use.
//
// "The same value" means the same surface text: "9000000001" and
// "+91 90000 00001" get different placeholders, which is what makes Unmask
// an exact inverse of Mask.
type Vault struct {
	dets []*detector // seed detectors followed by the regex layer

	mu      sync.RWMutex
	forward map[string]string // surface text -> placeholder
	reverse map[string]string // placeholder -> surface text
	counts  map[Kind]int
}

// NewVault builds a vault seeded with the conversation's known PII.
func NewVault(seed Seed) *Vault {
	dets := seedDetectors(seed)
	dets = append(dets, textLayer...)
	return &Vault{
		dets:    dets,
		forward: map[string]string{},
		reverse: map[string]string{},
		counts:  map[Kind]int{},
	}
}

func (v *Vault) spans(text string) []span {
	c := scan(text, v.dets)
	c = append(c, placeholderSpans(text)...)
	return resolve(c)
}

// Mask replaces PII in text with placeholders such as <PHONE_1>. Text that
// already contains one of this vault's placeholders keeps it (masking is
// idempotent); a placeholder-shaped string the vault did not issue is itself
// masked, so Unmask(Mask(x)) == x holds for any x.
func (v *Vault) Mask(text string) string {
	if text == "" {
		return text
	}
	spans := v.spans(text)
	if len(spans) == 0 {
		return text
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	// Placeholder-shaped literals are classified first, against the state
	// before this call, so a value masked earlier in the same text can never
	// be confused with a literal that merely looks like its placeholder.
	repl := make([]string, len(spans))
	for i, sp := range spans {
		if sp.literal {
			repl[i] = v.placeholderLocked(text[sp.start:sp.end], sp.kind, true)
		}
	}
	for i, sp := range spans {
		if !sp.literal {
			repl[i] = v.placeholderLocked(text[sp.start:sp.end], sp.kind, false)
		}
	}
	var b strings.Builder
	b.Grow(len(text))
	last := 0
	for i, sp := range spans {
		b.WriteString(text[last:sp.start])
		b.WriteString(repl[i])
		last = sp.end
	}
	b.WriteString(text[last:])
	return b.String()
}

func (v *Vault) placeholderLocked(surface string, kind Kind, literal bool) string {
	if literal {
		// One of ours: keep it (masking is idempotent).
		if _, ok := v.reverse[surface]; ok {
			return surface
		}
	}
	if p, ok := v.forward[surface]; ok {
		return p
	}
	// Never issue a placeholder string that already occurred as a foreign
	// literal in the input; that would make Unmask ambiguous.
	var p string
	for {
		v.counts[kind]++
		p = fmt.Sprintf("<%s_%d>", kind, v.counts[kind])
		if _, clash := v.forward[p]; !clash || p == surface {
			break
		}
	}
	v.forward[surface] = p
	v.reverse[p] = surface
	return p
}

// Unmask restores every placeholder this vault issued. Matching is a single
// left-to-right regex pass with a greedy number, so <PHONE_10> is never read
// as <PHONE_1> followed by "0>" (the longest placeholder always wins) and a
// restored value is never re-scanned. Unknown placeholders are left as is.
func (v *Vault) Unmask(text string) string {
	if !strings.Contains(text, "<") {
		return text
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	if len(v.reverse) == 0 {
		return text
	}
	return placeholderRe.ReplaceAllStringFunc(text, func(m string) string {
		if s, ok := v.reverse[m]; ok {
			return s
		}
		return m
	})
}

// Masker returns v.Mask as a func, e.g. for a per-conversation
// logging.MaskingHandler that also hides seeded names.
func (v *Vault) Masker() func(string) string { return v.Mask }

// Mapping returns a copy of placeholder -> original value (Privacy page).
func (v *Vault) Mapping() map[string]string {
	v.mu.RLock()
	defer v.mu.RUnlock()
	out := make(map[string]string, len(v.reverse))
	for k, s := range v.reverse {
		out[k] = s
	}
	return out
}

// UnmaskFields unmasks each string in place (LLM structured-output fields).
func (v *Vault) UnmaskFields(fields ...*string) {
	for _, f := range fields {
		if f != nil {
			*f = v.Unmask(*f)
		}
	}
}

// UnmaskInto walks a pointer to a struct (or map/slice) and unmasks every
// string it can set, including nested structs, slices, maps and pointers.
func (v *Vault) UnmaskInto(ptr any) error { return MapStrings(ptr, v.Unmask) }

// UnmaskJSON unmasks every string value (not keys) of a JSON document. It
// decodes and re-encodes rather than editing bytes, so a restored value with
// quotes or backslashes cannot break the JSON.
func (v *Vault) UnmaskJSON(raw []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("safety: unmask json: %w", err)
	}
	doc = mapJSON(doc, v.Unmask)
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(doc); err != nil {
		return nil, fmt.Errorf("safety: unmask json: %w", err)
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func mapJSON(x any, f func(string) string) any {
	switch t := x.(type) {
	case string:
		return f(t)
	case []any:
		for i := range t {
			t[i] = mapJSON(t[i], f)
		}
		return t
	case map[string]any:
		for k, val := range t {
			t[k] = mapJSON(val, f)
		}
		return t
	}
	return x
}

// MapStrings applies f to every settable string reachable from ptr (which
// must be a non-nil pointer): struct fields (exported), slice/array
// elements, map values, pointers and interfaces. Cycles are not followed.
func MapStrings(ptr any, f func(string) string) error {
	rv := reflect.ValueOf(ptr)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return fmt.Errorf("safety: MapStrings needs a non-nil pointer, got %T", ptr)
	}
	walkStrings(rv, f, map[uintptr]bool{})
	return nil
}

func walkStrings(v reflect.Value, f func(string) string, seen map[uintptr]bool) {
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() || seen[v.Pointer()] {
			return
		}
		seen[v.Pointer()] = true
		walkStrings(v.Elem(), f, seen)
	case reflect.Interface:
		if v.IsNil() || !v.CanSet() {
			return
		}
		inner := v.Elem()
		cp := reflect.New(inner.Type()).Elem()
		cp.Set(inner)
		walkStrings(cp, f, seen)
		v.Set(cp)
	case reflect.String:
		if v.CanSet() {
			v.SetString(f(v.String()))
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if v.Type().Field(i).IsExported() {
				walkStrings(v.Field(i), f, seen)
			}
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			walkStrings(v.Index(i), f, seen)
		}
	case reflect.Map:
		if v.IsNil() {
			return
		}
		iter := v.MapRange()
		for iter.Next() {
			cp := reflect.New(iter.Value().Type()).Elem()
			cp.Set(iter.Value())
			walkStrings(cp, f, seen)
			v.SetMapIndex(iter.Key(), cp)
		}
	}
}

// ---------------------------------------------------------------------------
// stateless helpers

// LogMasker returns a masker for logging.MaskingHandler that applies the
// regex layer only (no vault, no seeded names), replacing hits with
// unnumbered placeholders like <PHONE>. It is safe for concurrent use.
// AWBs, ISO timestamps, pincodes and hex/UUID idempotency keys survive.
// Seeded names are not known here: never log raw customer names; log
// vault-masked text instead (Vault.Masker).
func LogMasker() func(string) string {
	return func(s string) string {
		if s == "" {
			return s
		}
		spans := resolve(scan(s, textLayer))
		if len(spans) == 0 {
			return s
		}
		var b strings.Builder
		last := 0
		for _, sp := range spans {
			b.WriteString(s[last:sp.start])
			b.WriteString("<" + string(sp.kind) + ">")
			last = sp.end
		}
		b.WriteString(s[last:])
		return b.String()
	}
}

// Detect lists the PII found in text by the regex layer plus any seeds.
func Detect(text string, seeds ...Seed) []Finding {
	dets := slices.Clone(textLayer)
	for _, s := range seeds {
		dets = append(seedDetectors(s), dets...)
	}
	var out []Finding
	for _, sp := range resolve(scan(text, dets)) {
		out = append(out, Finding{Kind: sp.kind, Text: text[sp.start:sp.end], Start: sp.start, End: sp.end})
	}
	return out
}

// ContainsPII reports whether text contains any regex-layer PII or any of
// the seeded values. It backs the CI canary (see safetytest).
func ContainsPII(text string, seeds ...Seed) bool {
	return len(Detect(text, seeds...)) > 0
}
