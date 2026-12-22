package nlu

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ambiguousPastDates are date words that mean "yesterday" in a past-tense
// clause (Hindi/Hinglish "kal" = tomorrow or yesterday).
var ambiguousPastDates = setOf("kal", "kl", "कल")

type temporalMention struct {
	pos    int // token index
	offset *int
	wd     *time.Weekday
	raw    string
	span   *tspan
	cat    string // catDate / catWeekday lexicon phrase; "" for "2 din baad"
	value  string
}

type temporal struct {
	date       *DateExpr
	slot       *string
	dates      int // distinct date values mentioned
	slots      int // distinct slot values mentioned
	slotMatch  bool
	dateTokens map[int]bool
	// negation (negation.go)
	negatedDates int          // date mentions cancelled by a negator
	negatedSlots int          // slot mentions cancelled by a negator
	conditional  bool         // "kal nahi to parso": no clear preference
	negUsed      map[int]bool // negator tokens that cancelled a date/slot
	// the chosen date or slot matched only after spelling normalization
	spellingFixed bool
	dateSpan      *tspan
	dateCat       string
	dateValue     string
	slotSpan      *tspan
	// slotValues: every distinct non-negated slot mentioned, in order.
	slotValues []string
}

func (lx *lexicon) clauseHasPast(toks []Token, clause int) bool {
	for i := range toks {
		if toks[i].Clause == clause && lx.inSet(tsPast, &toks[i]) {
			return true
		}
	}
	return false
}

// extractTemporal finds the relative date and the slot. Longest phrase wins
// ("day after tomorrow" over "tomorrow", "நாளை மறுநாள்" over "நாளை").
// Mentions cancelled by a negator ("not tomorrow", "kal nahi", "நாளை
// இல்லை"; see negation.go) are dropped. When several distinct dates or slots
// remain the last one is returned and the caller lowers confidence. Mentions
// inside a past-tense clause are ignored for "kal"/"कल" and for slots ("kal
// raat koi nahi aaya").
func (lx *lexicon) extractTemporal(toks []Token, neg []uint8, reasons *[]string) temporal {
	var out temporal
	out.dateTokens = map[int]bool{}
	var mentions []temporalMention
	addDate := func(m temporalMention, start, end int) {
		m.span = &tspan{start: start, end: end}
		mentions = append(mentions, m)
		for k := start; k < end; k++ {
			out.dateTokens[k] = true
		}
	}

	for _, m := range lx.scan(toks, setOf(catDate)) {
		raw := joinTokens(toks, m.start, m.end)
		if m.end-m.start == 1 && ambiguousPastDates[toks[m.start].Norm] && lx.clauseHasPast(toks, toks[m.start].Clause) {
			*reasons = append(*reasons, fmt.Sprintf("date: %q in past-tense clause ignored (yesterday)", raw))
			continue
		}
		off, _ := strconv.Atoi(m.value)
		addDate(temporalMention{pos: m.start, offset: &off, raw: raw, cat: catDate, value: m.value}, m.start, m.end)
	}
	for _, m := range lx.scan(toks, setOf(catWeekday)) {
		wd := time.Weekday(weekdayNames[m.value])
		addDate(temporalMention{pos: m.start, wd: &wd, raw: joinTokens(toks, m.start, m.end), cat: catWeekday, value: m.value}, m.start, m.end)
	}
	// "2 din baad", "after 2 days", "in 3 days", "2 दिन बाद", "2 நாள் கழித்து",
	// with the count as digits or a number word ("three days later", "teen
	// din baad", "तीन दिन बाद", "மூணு நாள் கழிச்சு", "ரெண்டு நாள்ல").
	for i := 0; i+1 < len(toks); i++ {
		n, ok := lx.smallNumber(&toks[i])
		if !ok || !lx.inSet(tsDaysUnit, &toks[i+1]) || toks[i+1].Clause != toks[i].Clause || out.dateTokens[i] {
			continue
		}
		pre := i > 0 && toks[i-1].Clause == toks[i].Clause && lx.inSet(tsDaysPre, &toks[i-1])
		postAt := i + 2
		if postAt+1 < len(toks) && (toks[postAt].Norm == "ke" || toks[postAt].Norm == "के") {
			postAt++ // "3 din ke baad"
		}
		post := postAt < len(toks) && toks[postAt].Clause == toks[i].Clause && lx.inSet(tsDaysPost, &toks[postAt])
		in := lx.inSet(tsDaysUnitIn, &toks[i+1])
		if n < 1 || n > 30 || !(pre || post || in) {
			continue
		}
		start, end := i, i+2
		if pre {
			start = i - 1
		}
		if post {
			end = postAt + 1
		}
		addDate(temporalMention{pos: i, offset: &n, raw: joinTokens(toks, start, end)}, start, end)
	}

	type slotMention struct {
		pos   int
		slot  string
		raw   string
		span  *tspan
		clock bool
	}
	var slots []slotMention
	for _, m := range lx.scan(toks, setOf(catSlot)) {
		raw := joinTokens(toks, m.start, m.end)
		if lx.clauseHasPast(toks, toks[m.start].Clause) && !clauseHasDate(toks, out.dateTokens, toks[m.start].Clause) {
			*reasons = append(*reasons, fmt.Sprintf("slot: %q in past-tense clause ignored", raw))
			continue
		}
		slots = append(slots, slotMention{m.start, m.value, raw, &tspan{start: m.start, end: m.end}, false})
	}
	// clock times: "5pm", "10 am"
	for i := range toks {
		h, ok := clockHour(toks, i)
		if !ok {
			continue
		}
		end := i + 1
		if toks[i].Number {
			end = i + 2 // "10 am"
		}
		slots = append(slots, slotMention{i, slotForHour(h), toks[i].Text, &tspan{start: i, end: end}, true})
	}

	// --- negation ---------------------------------------------------------
	spans := make([]*tspan, 0, len(mentions)+len(slots))
	for _, m := range mentions {
		spans = append(spans, m.span)
	}
	for _, s := range slots {
		spans = append(spans, s.span)
	}
	nr := lx.applyNegation(toks, neg, spans, reasons)
	out.negUsed, out.conditional = nr.used, nr.conditional
	kept := mentions[:0:0]
	for _, m := range mentions {
		if m.span.negated {
			out.negatedDates++
			continue
		}
		kept = append(kept, m)
	}
	mentions = kept
	keptSlots := slots[:0:0]
	for _, s := range slots {
		if s.span.negated {
			out.negatedSlots++
			continue
		}
		keptSlots = append(keptSlots, s)
	}
	slots = keptSlots

	if len(mentions) > 0 {
		last := mentions[0]
		seen := map[string]bool{}
		for _, m := range mentions {
			seen[mentionKey(m)] = true
			if m.pos >= last.pos {
				last = m
			}
		}
		out.dates = len(seen)
		out.date = &DateExpr{Offset: last.offset, Weekday: last.wd, Raw: last.raw}
		out.dateSpan, out.dateCat, out.dateValue = last.span, last.cat, last.value
		if last.offset != nil {
			*reasons = append(*reasons, fmt.Sprintf("date: %q → today%+d", last.raw, *last.offset))
		} else {
			*reasons = append(*reasons, fmt.Sprintf("date: %q → next %s", last.raw, *last.wd))
		}
		if out.dates > 1 {
			*reasons = append(*reasons, fmt.Sprintf("date: %d different dates mentioned, using the last", out.dates))
		}
	} else if out.negatedDates > 0 {
		*reasons = append(*reasons, "date: every date mentioned is negated")
	}

	if len(slots) > 0 {
		last := slots[0]
		seen := map[string]bool{}
		for _, s := range slots {
			if !seen[s.slot] {
				out.slotValues = append(out.slotValues, s.slot)
			}
			seen[s.slot] = true
			if s.pos >= last.pos {
				last = s
			}
		}
		out.slots = len(seen)
		v := last.slot
		out.slot = &v
		if !last.clock {
			out.slotSpan = last.span
		}
		out.slotMatch = true
		*reasons = append(*reasons, fmt.Sprintf("slot: %q → %s", last.raw, v))
		if out.slots > 1 {
			*reasons = append(*reasons, fmt.Sprintf("slot: %d different slots mentioned, using the last", out.slots))
		}
	} else if out.negatedSlots > 0 {
		*reasons = append(*reasons, "slot: every slot mentioned is negated")
	}
	return out
}

// temporalNeedsSpellingFix reports whether the chosen date or slot was
// recognised only because SMS spellings were normalized ("tommorow evning",
// "2day"): such a reading is plausible but unverified. Spellings listed in
// the date/slot lexicons themselves ("tmrw", "evng") do not count.
func (lx *lexicon) temporalNeedsSpellingFix(tm temporal, raw []Token, origin []int, fixed []bool) bool {
	check := func(sp *tspan, cat, value string) bool {
		if sp == nil {
			return false
		}
		any := false
		for k := sp.start; k < sp.end && k < len(fixed); k++ {
			any = any || fixed[k]
		}
		if !any {
			return false
		}
		if cat == "" { // "after 2 days": structural, not a lexicon phrase
			return false
		}
		rs, re := origin[sp.start], origin[sp.end-1]+1
		return !lx.matchesAsWritten(raw, rs, re, cat, value)
	}
	if tm.date != nil && check(tm.dateSpan, tm.dateCat, tm.dateValue) {
		return true
	}
	if tm.slot != nil && tm.slotSpan != nil && check(tm.slotSpan, catSlot, *tm.slot) {
		return true
	}
	return false
}

// smallNumber reads a day count: one or two ASCII digits, or a number word
// (lexicons/common.yaml numbers).
func (lx *lexicon) smallNumber(t *Token) (int, bool) {
	if t.Number {
		if len(t.Text) > 2 {
			return 0, false
		}
		n, err := strconv.Atoi(t.Text)
		return n, err == nil
	}
	n, ok := lx.numberWords[t.Norm]
	return n, ok
}

func clauseHasDate(toks []Token, dateTokens map[int]bool, clause int) bool {
	for k := range dateTokens {
		if toks[k].Clause == clause {
			return true
		}
	}
	return false
}

func mentionKey(m temporalMention) string {
	if m.offset != nil {
		return "o" + strconv.Itoa(*m.offset)
	}
	return "w" + m.wd.String()
}

// clockHour parses "5pm", "10am", "5 pm", "10 a m" at token i into a 24h hour.
func clockHour(toks []Token, i int) (int, bool) {
	t := toks[i].Norm
	var num, suf string
	switch {
	case strings.HasSuffix(t, "am") || strings.HasSuffix(t, "pm"):
		num, suf = t[:len(t)-2], t[len(t)-2:]
	case toks[i].Number && i+1 < len(toks) && (toks[i+1].Norm == "am" || toks[i+1].Norm == "pm"):
		num, suf = t, toks[i+1].Norm
	default:
		return 0, false
	}
	h, err := strconv.Atoi(num)
	if err != nil || h < 1 || h > 12 {
		return 0, false
	}
	if suf == "pm" && h != 12 {
		h += 12
	}
	if suf == "am" && h == 12 {
		h = 0
	}
	return h, true
}

// slotForHour maps a clock hour to a named slot. Hours outside 08:00–20:00
// have no slot.
func slotForHour(h int) string {
	switch {
	case h >= 8 && h < 12:
		return SlotMorning
	case h >= 12 && h < 16:
		return SlotAfternoon
	case h >= 16 && h < 20:
		return SlotEvening
	}
	return SlotUnsupported
}

func joinTokens(toks []Token, start, end int) string {
	if start >= end || start < 0 || end > len(toks) {
		return ""
	}
	parts := make([]string, 0, end-start)
	for k := start; k < end; k++ {
		if toks[k].Text != "" { // extra token from a multi-word normalization
			parts = append(parts, toks[k].Text)
		}
	}
	return strings.Join(parts, " ")
}
