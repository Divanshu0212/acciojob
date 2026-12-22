package nlu

import (
	"strings"
)

// Address corrections after a confirm-back.
//
// A customer who sees the address read back usually corrects one piece of
// it instead of resending the whole address: "No, flat is 9D not 9C",
// "गली 2 नहीं, गली 3 है", "41 இல்ல, 47", "make it B wing instead of A wing".
// Taken as a whole, such a message is not an address and must never become
// line1. ApplyCorrection reads it as a token substitution: the two units on
// either side of the pivot (a negator, a "wrong" word or "instead of") are
// compared with the pending address; the unit found there is replaced by the
// other one. The direction is never guessed from word order, because English
// ("X not Y") and Hindi/Tamil ("Y nahi, X") put the old value on opposite
// sides.

// Correction is an applied "X not Y" edit.
type Correction struct {
	Old, New string // as written in the address / the message
	Field    int    // index into the fields passed to ApplyCorrection
	Updated  string // the field after the substitution
}

// pivotPhrases are multi-word pivots ("X instead of Y", "Y ki jagah X").
var pivotPhrases = [][]string{
	{"instead", "of"}, {"in", "place", "of"}, {"rather", "than"}, {"ki", "jagah"}, {"ke", "jagah"},
	{"ki", "bajaye"}, {"ke", "badle"}, {"की", "जगह"}, {"के", "बदले"}, {"की", "बजाय"},
}

// pivotWords are one-word pivots besides the negators: "9C galat hai, 9D".
var pivotWords = setOf("instead", "wrong", "incorrect", "galat", "गलत", "தப்பு", "தவறு", "thappu", "பதிலா",
	"பதிலாக", "badhila", "badhilaa")

// correctionConj splits "not 9C but 9D".
var correctionConj = setOf("but", "balki", "lekin", "magar", "बल्कि", "लेकिन", "मगर", "ஆனா", "ஆனால்", "aana")

// ApplyCorrection parses text as an "X not Y" correction and applies it to
// the first field (line1, landmark, pincode...) in which exactly one of the
// two units occurs exactly once. isCorrection reports that the message has
// the shape of such a correction (a pivot with a unit on both sides) even
// when it could not be applied; the caller should then ask again rather
// than read the message as an address.
func ApplyCorrection(text string, fields []string) (c Correction, applied, isCorrection bool) {
	return defaultLexicon.applyCorrection(text, fields)
}

type unitSpan struct{ start, end int } // token span, end exclusive

func (lx *lexicon) canon(t *Token) string {
	if t.Script == ScriptLatin && !t.Number {
		if cw := lx.normWord(t.Norm); len(cw) == 1 {
			return cw[0]
		}
	}
	return t.Norm
}

func (lx *lexicon) isNegatorTok(toks []Token, i int) bool {
	t := &toks[i]
	w := lx.canon(t)
	set := lx.tokenSets
	if !(set[tsNegPre][w] || set[tsNegPost][w] || set[tsNegStrict][w]) {
		return false
	}
	return !numberAbbrev(toks, i)
}

// numberAbbrev: "No 8", "door no 14", "H.No. 5": "no" is "number" here.
func numberAbbrev(toks []Token, i int) bool {
	if toks[i].Norm != "no" {
		return false
	}
	return i+1 < len(toks) && toks[i+1].Clause == toks[i].Clause && hasASCIIDigit(toks[i+1].Text)
}

// contentToken: a token that can be part of a correction unit.
func (lx *lexicon) contentToken(t *Token) bool {
	if hasASCIIDigit(t.Text) || (len(t.Text) == 1 && t.Text[0] >= 'A' && t.Text[0] <= 'Z') {
		return true // "9C", "A" (wing/block letters) are never filler
	}
	w := lx.canon(t)
	if lx.tokenSets[tsNoise][w] || lx.tokenSets[tsNoise][t.Norm] {
		return false
	}
	return !correctionConj[w]
}

func (lx *lexicon) applyCorrection(text string, fields []string) (Correction, bool, bool) {
	n, toks := Analyze(text)
	if len(toks) == 0 {
		return Correction{}, false, false
	}
	// pivots: [start, end) token spans
	var pivots []unitSpan
	for i := 0; i < len(toks); i++ {
		matched := false
		for _, pp := range pivotPhrases {
			if i+len(pp) <= len(toks) {
				ok := true
				for k, w := range pp {
					if toks[i+k].Norm != w || toks[i+k].Clause != toks[i].Clause {
						ok = false
						break
					}
				}
				if ok {
					pivots = append(pivots, unitSpan{i, i + len(pp)})
					i += len(pp) - 1
					matched = true
					break
				}
			}
		}
		if matched {
			continue
		}
		if lx.isNegatorTok(toks, i) || pivotWords[lx.canon(&toks[i])] {
			pivots = append(pivots, unitSpan{i, i + 1})
		}
	}
	isPivot := make([]bool, len(toks))
	for _, p := range pivots {
		for k := p.start; k < p.end; k++ {
			isPivot[k] = true
		}
	}
	// content tokens of one clause on one side of a position
	clauseContent := func(clause, from, to int) []int {
		var out []int
		for k := from; k < to; k++ {
			if toks[k].Clause == clause && !isPivot[k] && lx.contentToken(&toks[k]) {
				out = append(out, k)
			}
		}
		return out
	}
	maxClause := toks[len(toks)-1].Clause
	type result struct {
		c Correction
	}
	var found []result
	shaped := false
	for _, p := range pivots {
		cl := toks[p.start].Clause
		left := clauseContent(cl, 0, p.start)
		right := clauseContent(cl, p.end, len(toks))
		// stop the right side at the next pivot in the clause
		for idx, k := range right {
			if k > p.end && hasPivotBetween(isPivot, p.end, k) {
				right = right[:idx]
				break
			}
		}
		if len(left) == 0 && len(right) > 1 {
			// "not 9C but 9D"
			for idx, k := range right {
				if idx > 0 && k > right[0] && hasConjBetween(lx, toks, right[0], k) {
					left, right = right[:idx], right[idx:]
					break
				}
			}
		}
		if len(left) == 0 {
			for c := cl - 1; c >= 0 && len(left) == 0; c-- {
				left = clauseContent(c, 0, p.start)
			}
		}
		if len(right) == 0 {
			for c := cl + 1; c <= maxClause && len(right) == 0; c++ {
				right = clauseContent(c, p.end, len(toks))
			}
		}
		if len(left) == 0 && len(right) > 0 {
			// "not 7, 9": the other unit is in the next clause (units are
			// matched against the address, so their order does not matter)
			for c := toks[right[len(right)-1]].Clause + 1; c <= maxClause && len(left) == 0; c++ {
				left = clauseContent(c, p.end, len(toks))
			}
		}
		k := minInt(len(left), len(right))
		if k == 0 {
			continue
		}
		shaped = true
		a := left[len(left)-k:]
		b := right[:k]
		// whole units first, then their differing tails ("गली 2" → "2")
		cands := [][2][]int{{a, b}}
		if s := commonPrefix(toks, a, b); s > 0 && s < k {
			cands = append(cands, [2][]int{a[s:], b[s:]})
		}
		for _, cd := range cands {
			if c, ok := lx.substitute(n, toks, cd[0], cd[1], fields); ok {
				found = append(found, result{c})
				break
			}
		}
	}
	if len(found) == 0 {
		if !shaped && len(fields) > 0 {
			return lx.keyedFragment(n, toks, fields[0])
		}
		return Correction{}, false, shaped
	}
	for _, f := range found[1:] {
		if f.c.Field != found[0].c.Field || f.c.Updated != found[0].c.Updated {
			return Correction{}, false, true // two different readings: ask
		}
	}
	return found[0].c, true, true
}

// valueToken: a house/flat/lane value ("9D", "3", "B"), never a pincode.
func valueToken(t *Token) bool {
	d := countASCIIDigits(t.Text)
	return (d > 0 && d <= 4) || (len(t.Text) == 1 && t.Text[0] >= 'A' && t.Text[0] <= 'Z')
}

// keyedFragment applies a one-piece correction with no pivot word: "flat
// 9D", "it's gali 3", "tower C". The message must be exactly one address key
// and one value (plus filler or a yes); the key must occur once in line1,
// followed by a value, which is replaced. A different key, or a key with no
// value after it, is correction-shaped but not applied (ask again). A value
// equal to the pending one is no correction at all.
func (lx *lexicon) keyedFragment(n string, toks []Token, line1 string) (Correction, bool, bool) {
	skip := make([]bool, len(toks))
	for _, m := range lx.scan(toks, setOf(catYes, catNo)) {
		if m.cat == catNo && numberAbbrev(toks, m.start) {
			continue
		}
		for k := m.start; k < m.end; k++ {
			skip[k] = true
		}
	}
	var content []int
	for i := range toks {
		if !skip[i] && lx.contentToken(&toks[i]) {
			content = append(content, i)
		}
	}
	if len(content) != 2 {
		return Correction{}, false, false
	}
	key, val := &toks[content[0]], &toks[content[1]]
	if !lx.tokenSets[tsAddressWord][lx.canon(key)] || !valueToken(val) {
		return Correction{}, false, false
	}
	for k := content[0] + 1; k < content[1]; k++ {
		if !lx.tokenSets[tsNoise][toks[k].Norm] {
			return Correction{}, false, false
		}
	}
	fn := Normalize(line1)
	ft := Tokenize(fn)
	at := occurrences(ft, []string{key.Norm})
	if len(at) != 1 {
		return Correction{}, false, true
	}
	v := at[0] + 1
	for v < len(ft) && !valueToken(&ft[v]) && lx.tokenSets[tsNoise][ft[v].Norm] && ft[v].Clause == ft[at[0]].Clause {
		v++
	}
	if v >= len(ft) || !valueToken(&ft[v]) || ft[v].Clause != ft[at[0]].Clause {
		return Correction{}, false, true
	}
	if ft[v].Norm == val.Norm {
		return Correction{}, false, false // same value: a reaffirmation, not a correction
	}
	newVal := n[val.Start:val.End]
	return Correction{Old: ft[v].Text, New: newVal, Field: 0, Updated: fn[:ft[v].Start] + newVal + fn[ft[v].End:]}, true, true
}

func hasPivotBetween(isPivot []bool, from, to int) bool {
	for k := from; k < to; k++ {
		if isPivot[k] {
			return true
		}
	}
	return false
}

func hasConjBetween(lx *lexicon, toks []Token, from, to int) bool {
	for k := from + 1; k < to; k++ {
		if correctionConj[lx.canon(&toks[k])] || toks[k].Clause != toks[from].Clause {
			return true
		}
	}
	return false
}

func commonPrefix(toks []Token, a, b []int) int {
	s := 0
	for s < len(a) && s < len(b) && toks[a[s]].Norm == toks[b[s]].Norm {
		s++
	}
	return s
}

// substitute finds which of the units a/b occurs (exactly once) in a field
// and replaces it by the other.
func (lx *lexicon) substitute(n string, toks []Token, a, b []int, fields []string) (Correction, bool) {
	unitText := func(u []int) string { return n[toks[u[0]].Start:toks[u[len(u)-1]].End] }
	unitNorms := func(u []int) []string {
		out := make([]string, len(u))
		for i, k := range u {
			out[i] = toks[k].Norm
		}
		return out
	}
	if !contiguous(a) || !contiguous(b) {
		return Correction{}, false
	}
	an, bn := unitNorms(a), unitNorms(b)
	if strings.Join(an, " ") == strings.Join(bn, " ") {
		return Correction{}, false
	}
	for fi, f := range fields {
		if strings.TrimSpace(f) == "" {
			continue
		}
		fn := Normalize(f)
		ft := Tokenize(fn)
		ia, ib := occurrences(ft, an), occurrences(ft, bn)
		var at, width int
		var repl string
		switch {
		case len(ia) == 1 && len(ib) == 0:
			at, width, repl = ia[0], len(an), unitText(b)
		case len(ib) == 1 && len(ia) == 0:
			at, width, repl = ib[0], len(bn), unitText(a)
		case len(ia) > 0 || len(ib) > 0:
			return Correction{}, false // ambiguous in this field
		default:
			continue
		}
		s, e := ft[at].Start, ft[at+width-1].End
		return Correction{Old: fn[s:e], New: repl, Field: fi, Updated: fn[:s] + repl + fn[e:]}, true
	}
	return Correction{}, false
}

func contiguous(u []int) bool {
	for i := 1; i < len(u); i++ {
		if u[i] != u[i-1]+1 {
			return false
		}
	}
	return len(u) > 0
}

// occurrences returns the start indexes of the token sequence want in toks.
func occurrences(toks []Token, want []string) []int {
	var out []int
	for i := 0; i+len(want) <= len(toks); i++ {
		ok := true
		for k, w := range want {
			if toks[i+k].Norm != w {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, i)
		}
	}
	return out
}

// PlausibleLine1 reports whether s looks like the first address line: at
// least two words, a digit or an address word (flat, gali, नगर, தெரு...),
// and no negator, "wrong" word or yes/no phrase ("flat is 9D not 9C",
// "ha correct h" are not addresses), and does not only say when ("tomorrow
// after 6"). "No 8" / "door no 14" are numbers.
func PlausibleLine1(s string) bool { return defaultLexicon.plausibleLine1(s) }

func (lx *lexicon) plausibleLine1(s string) bool {
	_, toks := Analyze(s)
	if len(toks) < 2 {
		return false
	}
	content := false
	for i := range toks {
		t := &toks[i]
		if hasASCIIDigit(t.Text) || lx.tokenSets[tsAddressWord][lx.canon(t)] {
			content = true
		}
		if lx.isNegatorTok(toks, i) || pivotWords[lx.canon(t)] {
			return false
		}
	}
	if !content {
		return false
	}
	nt, _, _ := lx.normalizeTokens(toks)
	if lx.saysWhen(lx.whenOf(nt), 0, len(s)) {
		return false // "come tomorrow after 5 pm"
	}
	covered := make([]bool, len(nt))
	for _, m := range lx.scan(nt, setOf(catYes, catNo)) {
		if m.cat == catNo && m.end-m.start == 1 && nt[m.start].Norm == "no" {
			continue // "No 8": handled by isNegatorTok
		}
		if m.cat == catNo {
			return false
		}
		for k := m.start; k < m.end; k++ {
			covered[k] = true
		}
	}
	for i := range nt {
		if !covered[i] && !lx.tokenSets[tsNoise][nt[i].Norm] {
			return true
		}
	}
	return false // only yes words and filler
}
