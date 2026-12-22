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
	latest bool // "latest you can do": the last day of the window (engine)
	raw    string
	span   *tspan
	cat    string // catDate / catWeekday lexicon phrase; "" for "2 din baad"
	value  string
}

type temporal struct {
	date       *DateExpr
	slot       *string
	mentions   []temporalMention // every date mention no negator cancels, in scan order
	dates      int               // distinct date values mentioned
	slots      int               // distinct slot values mentioned
	slotMatch  bool
	dateTokens map[int]bool
	// clockTokens belong to a clock time ("after 6 pm", "7 baje tak").
	clockTokens map[int]bool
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
	// clock times (clock.go): slotGuess — the chosen slot comes from a clock
	// time with no am/pm and no slot word ("kal 2 baje": 2 pm is the only
	// plausible reading, but it is a reading); clockAmbiguous — a clock time
	// that could be morning or evening ("7 ke baad") and gave no slot.
	slotGuess      bool
	clockAmbiguous bool
}

// numberBesides reports a number that is no part of a day or a clock time.
// Only such a number can be a door number: "I'll be at my house after 6 pm"
// gives a time, not an address.
func (t *temporal) numberBesides(toks []Token) bool {
	for i := range toks {
		if hasASCIIDigit(toks[i].Text) && !t.dateTokens[i] && !t.clockTokens[i] {
			return true
		}
	}
	return false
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
		if m.value == dateLatest {
			addDate(temporalMention{pos: m.start, latest: true, raw: raw, cat: catDate, value: m.value}, m.start, m.end)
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
		// "3 days from now", "two days from today"
		fromNow := !post && i+3 < len(toks) && toks[i+2].Norm == "from" && toks[i+3].Clause == toks[i].Clause &&
			(toks[i+3].Norm == "now" || toks[i+3].Norm == "today")
		in := lx.inSet(tsDaysUnitIn, &toks[i+1])
		if n < 1 || n > 30 || !(pre || post || in || fromNow) {
			continue
		}
		start, end := i, i+2
		if pre {
			start = i - 1
		}
		if post {
			end = postAt + 1
		}
		if fromNow {
			end = i + 4
			// "4 days from today": "today" is part of the count
			kept := mentions[:0]
			for _, m := range mentions {
				if m.span.start < start || m.span.end > end {
					kept = append(kept, m)
				}
			}
			mentions = kept
		}
		addDate(temporalMention{pos: i, offset: &n, raw: joinTokens(toks, start, end)}, start, end)
	}

	var slots []slotMention
	for _, m := range lx.scan(toks, setOf(catSlot)) {
		raw := joinTokens(toks, m.start, m.end)
		if lx.clauseHasPast(toks, toks[m.start].Clause) && !clauseHasDate(toks, out.dateTokens, toks[m.start].Clause) {
			*reasons = append(*reasons, fmt.Sprintf("slot: %q in past-tense clause ignored", raw))
			continue
		}
		sp := &tspan{start: m.start, end: m.end}
		slots = append(slots, slotMention{pos: m.start, slot: m.value, raw: raw, span: sp, fixSpan: sp})
	}
	// clock times: "5pm", "10 am", "2 baje", "after 6", "9 baje se pehle", "6 மணிக்கு"
	clocks := lx.clockCandidates(toks, out.dateTokens, slots)
	out.clockTokens = map[int]bool{}
	for _, c := range clocks {
		for k := c.span.start; k < c.end; k++ {
			out.clockTokens[k] = true
		}
	}

	// --- negation ---------------------------------------------------------
	spans := make([]*tspan, 0, len(mentions)+len(slots)+len(clocks))
	for _, m := range mentions {
		spans = append(spans, m.span)
	}
	for _, s := range slots {
		spans = append(spans, s.span)
	}
	for _, c := range clocks {
		spans = append(spans, c.span)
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
	out.mentions = kept
	keptSlots := slots[:0:0]
	for _, s := range slots {
		if s.span.negated {
			out.negatedSlots++
			continue
		}
		keptSlots = append(keptSlots, s)
	}
	slots = keptSlots
	slots = lx.resolveClocks(toks, clocks, slots, &out, reasons)
	mentions, slots = dropAwayDays(toks, mentions, slots, reasons)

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
		out.date = &DateExpr{Offset: last.offset, Weekday: last.wd, Latest: last.latest, Raw: last.raw}
		out.dateSpan, out.dateCat, out.dateValue = last.span, last.cat, last.value
		if last.latest {
			*reasons = append(*reasons, fmt.Sprintf("date: %q → the last valid day of the window", last.raw))
		} else if last.offset != nil {
			*reasons = append(*reasons, fmt.Sprintf("date: %q → today%+d", last.raw, *last.offset))
		} else {
			*reasons = append(*reasons, fmt.Sprintf("date: %q → next %s", last.raw, *last.wd))
		}
		if out.dates > 1 {
			*reasons = append(*reasons, fmt.Sprintf("date: %d different dates mentioned, using the last", out.dates))
		}
		out.applyLimit(dayLimit(toks, last.span.start, last.span.end), reasons)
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
		out.slotSpan = last.fixSpan
		out.slotGuess = last.guess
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

// awayPhrases say that the customer is not there.
var awayPhrases = foldPhrases(
	"travelling", "traveling", "out of town", "out of station", "not home", "not at home", "not in town", "not there", "not available",
	"wont be home", "won't be home", "wont be there", "won't be there", "am out", "i'm out", "im out", "will be out", "am away",
	"i'm away", "im away", "busy",
	"bahar hu", "bahar hoon", "bahar hun", "bahar rahunga", "bahar rahungi", "ghar pe nahi", "ghar par nahi", "nahi rahunga",
	"nahi rahungi", "available nahi",
	"बाहर हूँ", "बाहर हूं", "बाहर रहूँगा", "बाहर रहूंगा", "बाहर रहूँगी", "बाहर रहूंगी", "घर पर नहीं", "घर पे नहीं", "नहीं रहूँगा", "नहीं रहूंगा",
	"नहीं रहूँगी", "नहीं रहूंगी", "व्यस्त",
	"ஊரில் இல்லை", "ஊர்ல இல்ல", "ஊர்ல இல்லை", "வீட்டில் இல்லை", "வீட்ல இல்ல", "வீட்ல இல்லை", "இருக்க மாட்டேன்",
	"oorla illa", "veetla illa", "irukka maaten", "irukka matten",
)

// dropAwayDays drops the days and slots of clauses in which the customer says
// they are away ("parso shaam ko, kal main bahar hoon" asks for parso). It
// only chooses between days: when every day stands in such a clause ("I'm
// travelling, bring it tomorrow" typed without the comma) nothing changes.
func dropAwayDays(toks []Token, ms []temporalMention, slots []slotMention, reasons *[]string) ([]temporalMention, []slotMention) {
	if len(ms) < 2 {
		return ms, slots
	}
	away := map[int]bool{}
	for i := range toks {
		for _, p := range awayPhrases {
			if phraseAt(toks, i, p) {
				away[toks[i].Clause] = true
			}
		}
	}
	keep := make([]temporalMention, 0, len(ms))
	for _, m := range ms {
		if !away[toks[m.span.start].Clause] {
			keep = append(keep, m)
		}
	}
	if len(keep) == 0 || len(keep) == len(ms) {
		return ms, slots
	}
	*reasons = append(*reasons, "date: a day the customer is away is not the day asked for")
	var keepSlots []slotMention
	for _, s := range slots {
		if !away[toks[s.span.start].Clause] {
			keepSlots = append(keepSlots, s)
		}
	}
	return keep, keepSlots
}

// applyLimit reads the word beside the chosen day. "After tomorrow" ("kal ke
// baad") names the first day after it. "Before Thursday" and "except Friday"
// only rule days out: no day is chosen, so the policy asks for one.
func (t *temporal) applyLimit(limit string, reasons *[]string) {
	if limit == "" || t.date.Latest {
		return
	}
	if limit != LimitAfter {
		*reasons = append(*reasons, fmt.Sprintf("date: %s %q names no single day", limit, t.date.Raw))
		t.date = nil
		return
	}
	if t.date.Offset != nil {
		next := *t.date.Offset + 1
		t.date.Offset = &next
	} else {
		next := (*t.date.Weekday + 1) % 7
		t.date.Weekday = &next
	}
	*reasons = append(*reasons, fmt.Sprintf("date: after %q → the day after it", t.date.Raw))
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
	if m.latest {
		return "latest"
	}
	if m.offset != nil {
		return "o" + strconv.Itoa(*m.offset)
	}
	return "w" + m.wd.String()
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
