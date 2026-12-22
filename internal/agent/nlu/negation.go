package nlu

import "fmt"

// Clause-level negation.
//
// A negator ("not", "no", "nahi", "नहीं", "मत", "இல்லை", "வேண்டாம்", ...)
// cancels the date or slot it is attached to, so "not tomorrow, day after",
// "kal nahi parso", "कल नहीं परसों", "நாளை இல்லை, நாளை மறுநாள்" and "no not
// morning, evening" select the remaining, non-negated candidate. Attachment
// never crosses a clause boundary (, ; : . ! ? । newline) and never jumps over
// another negator.
//
// Direction depends on the word (lexicons/common.yaml tokens):
//   - neg_pre ("not", "dont", "never", "neither"): the following date/slot,
//     up to negPreferredGap words away ("not at home today"); otherwise a
//     preceding one at most one word away ("tomorrow is not possible").
//   - neg_post ("nahi", "no", "नहीं", "मत", "இல்லை", "வேண்டாம்"): the
//     preceding date/slot, up to negPreferredGap words away ("kal ghar pe
//     nahi"); otherwise the directly following one ("no evening, morning").
//   - neg_strict ("na", "ना", "न"): only the directly preceding word ("kal
//     na, parso"), because "aa jao na" is an emphatic tag. Two of them in one
//     clause are correlative ("na aaj na kal"): each negates the next word.
//
// The negation extends over a contiguous run of date/slot words ("kal subah
// nahi" negates both kal and subah; "not tomorrow morning" both tomorrow and
// morning), allowing one glue word ("shaam ko nahi").
//
// A negation that is a condition ("kal nahi to parso", "if not tomorrow then
// day after", "कल नहीं तो परसों") does not tell us which day the customer
// prefers, so it makes the date non-confident instead of picking one.
//
// A negator is "free" only when it is not part of a longer lexicon phrase
// ("koi baat nahi", "no problem", "not interested", "nahi chahiye" are
// phrases with their own meaning); being a bare yes/no word or a one-word
// refusal ("வேண்டாம்") does not stop it from negating.

const (
	negPre uint8 = 1 << iota
	negPost
	negStrict
)

// negPreferredGap is how many words may separate a negator from its date or
// slot on its preferred side; on the other side it must be adjacent
// (negFallbackGap).
const (
	negPreferredGap = 3
	negFallbackGap  = 1
)

// freeNegators marks negator tokens that are not consumed by a longer
// lexicon phrase. ms are the intent-pass matches.
func (lx *lexicon) freeNegators(toks []Token, ms []match) []uint8 {
	out := make([]uint8, len(toks))
	blocked := make([]bool, len(toks))
	allowed := make([]bool, len(toks))
	for _, m := range ms {
		ok := m.cat == catNo || (m.cat == catDontWant && m.end-m.start == 1)
		for k := m.start; k < m.end && k < len(toks); k++ {
			if ok {
				allowed[k] = true
			} else {
				blocked[k] = true
			}
		}
	}
	for i := range toks {
		if blocked[i] && !allowed[i] {
			continue
		}
		var f uint8
		if lx.inSet(tsNegPre, &toks[i]) {
			f |= negPre
		}
		if lx.inSet(tsNegPost, &toks[i]) {
			f |= negPost
		}
		if lx.inSet(tsNegStrict, &toks[i]) {
			f |= negStrict
		}
		out[i] = f
	}
	return out
}

// tspan is one date or slot mention, by token span.
type tspan struct {
	start, end int
	negated    bool
}

type negResult struct {
	used        map[int]bool // negator token → it negated a date/slot
	conditional bool
}

// applyNegation marks the spans cancelled by a free negator.
func (lx *lexicon) applyNegation(toks []Token, neg []uint8, spans []*tspan, reasons *[]string) negResult {
	res := negResult{used: map[int]bool{}}
	if len(spans) == 0 {
		return res
	}
	owner := make([][]*tspan, len(toks))
	for _, s := range spans {
		for k := s.start; k < s.end && k < len(toks); k++ {
			owner[k] = append(owner[k], s)
		}
	}
	strictInClause := map[int]int{}
	for i := range toks {
		if neg[i]&negStrict != 0 {
			strictInClause[toks[i].Clause]++
		}
	}
	// find walks from negator i in direction d over at most gap intervening
	// words and returns the first date/slot token, or -1.
	find := func(i, d, gap int) int {
		for step := 1; step <= gap+1; step++ {
			k := i + d*step
			if k < 0 || k >= len(toks) || toks[k].Clause != toks[i].Clause {
				return -1
			}
			if len(owner[k]) > 0 {
				return k
			}
			if neg[k] != 0 {
				return -1
			}
		}
		return -1
	}
	for i := range toks {
		f := neg[i]
		if f == 0 || len(owner[i]) > 0 {
			continue
		}
		target, dir := -1, 0
		switch {
		case f&negPost != 0:
			if target = find(i, -1, negPreferredGap); target >= 0 {
				dir = -1
			} else if target = find(i, +1, negFallbackGap-1); target >= 0 {
				dir = +1
			}
		case f&negPre != 0:
			if target = find(i, +1, negPreferredGap); target >= 0 {
				dir = +1
			} else if target = find(i, -1, negFallbackGap); target >= 0 {
				dir = -1
			}
		case f&negStrict != 0:
			d := -1
			if strictInClause[toks[i].Clause] > 1 {
				d = +1
			}
			if target = find(i, d, 0); target >= 0 {
				dir = d
			}
		}
		if target < 0 {
			continue
		}
		res.used[i] = true
		// negate the target and the contiguous run of mentions beyond it
		k := target
		for {
			edge := k
			for _, s := range owner[k] {
				s.negated = true
				if dir > 0 && s.end-1 > edge {
					edge = s.end - 1
				}
				if dir < 0 && s.start < edge {
					edge = s.start
				}
			}
			next := edge + dir
			if next >= 0 && next < len(toks) && len(owner[next]) == 0 && lx.inSet(tsNegRunGlue, &toks[next]) &&
				toks[next].Clause == toks[i].Clause {
				next += dir
			}
			if next < 0 || next >= len(toks) || toks[next].Clause != toks[i].Clause || len(owner[next]) == 0 ||
				allNegated(owner[next]) {
				break
			}
			k = next
		}
		*reasons = append(*reasons, fmt.Sprintf("negation: %q cancels %q", toks[i].Text, joinTokens(toks, minInt(i, target), maxInt(i, target)+1)))
		// conditional negation: "if not ...", "nahi to ...", "नहीं तो ..."
		cond := i+1 < len(toks) && toks[i+1].Clause == toks[i].Clause && lx.inSet(tsNegCondPost, &toks[i+1])
		for b := 1; b <= 2 && !cond; b++ {
			if i-b >= 0 && toks[i-b].Clause == toks[i].Clause && lx.inSet(tsNegCondPre, &toks[i-b]) {
				cond = true
			}
		}
		if cond {
			res.conditional = true
			*reasons = append(*reasons, fmt.Sprintf("negation: %q is conditional (no clear preference)", toks[i].Text))
		}
	}
	return res
}

func allNegated(ss []*tspan) bool {
	for _, s := range ss {
		if !s.negated {
			return false
		}
	}
	return true
}

// intentNegation classifies how a free negator relates to an intent match
// [start, end): negated ("dont deliver", "chahiye nahi", "online nahi",
// "deliver mat karo") or ambiguous (a bare "no"/"nahi" directly before it:
// "no deliver it" may be "no, deliver it" or "don't deliver it").
func (lx *lexicon) intentNegation(toks []Token, neg []uint8, start, end int) (negated, ambiguous bool) {
	if start < 0 || end > len(toks) || start >= end {
		return false, false
	}
	cl := toks[start].Clause
	// before: a forward-scoping negator directly before, or with one word
	// between ("do not deliver", "not going to accept")
	for b := 1; b <= 2; b++ {
		j := start - b
		if j < 0 || toks[j].Clause != cl {
			break
		}
		if neg[j]&negPre != 0 {
			return true, false
		}
		if neg[j] != 0 {
			if b == 1 {
				ambiguous = true
			}
			break
		}
	}
	// after: a backward-scoping negator directly after, or with one word
	// between ("chahiye hi nahi", "deliver mat karo")
	for a := 0; a <= 1; a++ {
		j := end + a
		if j >= len(toks) || toks[j].Clause != cl {
			break
		}
		if neg[j]&negPost != 0 { // not neg_strict: "chahiye na" is emphatic
			if j+1 < len(toks) && toks[j+1].Clause == cl && lx.inSet(tsNegCondPost, &toks[j+1]) {
				// "aa jana nahi to ..." = "come, otherwise ...": not a negation
				return false, false
			}
			return true, false
		}
		if neg[j] != 0 {
			break
		}
	}
	return false, ambiguous
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// confidentAfterNegation: when false (the default), a reschedule whose date
// or slot was chosen after a negation cancelled another candidate ("not
// tomorrow, day after", "kal nahi parso shaam") picks the remaining candidate
// but is not confident, so the engine double-checks it (LLM fallback, or a
// clarifying question with chips) before anything is written to the TMS.
// A misjudged negation scope would otherwise become a wrong reattempt.
const confidentAfterNegation = false

// confidentAfterSpellingFix: same policy for a date or slot that matched only
// after SMS spelling normalization ("tommorow evning", "2day"); spellings
// listed in the date/slot lexicons themselves ("tmrw", "evng") stay confident.
const confidentAfterSpellingFix = false
