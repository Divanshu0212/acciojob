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
}

type temporal struct {
	date       *DateExpr
	slot       *string
	dates      int // distinct date values mentioned
	slots      int // distinct slot values mentioned
	slotMatch  bool
	dateTokens map[int]bool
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
// ("day after tomorrow" over "tomorrow", "நாளை மறுநாள்" over "நாளை"). When
// several distinct dates or slots are mentioned the last one is returned and
// the caller lowers confidence. Mentions inside a past-tense clause are
// ignored for "kal"/"कल" and for slots ("kal raat koi nahi aaya").
func (lx *lexicon) extractTemporal(toks []Token, reasons *[]string) temporal {
	var out temporal
	out.dateTokens = map[int]bool{}
	var mentions []temporalMention

	for _, m := range lx.scan(toks, setOf(catDate)) {
		raw := joinTokens(toks, m.start, m.end)
		if m.end-m.start == 1 && ambiguousPastDates[toks[m.start].Norm] && lx.clauseHasPast(toks, toks[m.start].Clause) {
			*reasons = append(*reasons, fmt.Sprintf("date: %q in past-tense clause ignored (yesterday)", raw))
			continue
		}
		off, _ := strconv.Atoi(m.value)
		mentions = append(mentions, temporalMention{pos: m.start, offset: &off, raw: raw})
		for k := m.start; k < m.end; k++ {
			out.dateTokens[k] = true
		}
	}
	for _, m := range lx.scan(toks, setOf(catWeekday)) {
		wd := time.Weekday(weekdayNames[m.value])
		mentions = append(mentions, temporalMention{pos: m.start, wd: &wd, raw: joinTokens(toks, m.start, m.end)})
		for k := m.start; k < m.end; k++ {
			out.dateTokens[k] = true
		}
	}
	// "2 din baad", "after 2 days", "in 3 days", "2 दिन बाद", "2 நாள் கழித்து"
	for i := 0; i+1 < len(toks); i++ {
		if !toks[i].Number || len(toks[i].Text) > 2 || !lx.inSet(tsDaysUnit, &toks[i+1]) {
			continue
		}
		n, _ := strconv.Atoi(toks[i].Text)
		pre := i > 0 && lx.inSet(tsDaysPre, &toks[i-1])
		post := i+2 < len(toks) && lx.inSet(tsDaysPost, &toks[i+2])
		if n < 1 || n > 30 || !(pre || post) {
			continue
		}
		start, end := i, i+2
		if pre {
			start = i - 1
		}
		if post {
			end = i + 3
		}
		mentions = append(mentions, temporalMention{pos: i, offset: &n, raw: joinTokens(toks, start, end)})
		for k := start; k < end; k++ {
			out.dateTokens[k] = true
		}
	}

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
		if last.offset != nil {
			*reasons = append(*reasons, fmt.Sprintf("date: %q → today%+d", last.raw, *last.offset))
		} else {
			*reasons = append(*reasons, fmt.Sprintf("date: %q → next %s", last.raw, *last.wd))
		}
		if out.dates > 1 {
			*reasons = append(*reasons, fmt.Sprintf("date: %d different dates mentioned, using the last", out.dates))
		}
	}

	type slotMention struct {
		pos  int
		slot string
		raw  string
	}
	var slots []slotMention
	for _, m := range lx.scan(toks, setOf(catSlot)) {
		raw := joinTokens(toks, m.start, m.end)
		if lx.clauseHasPast(toks, toks[m.start].Clause) && !clauseHasDate(toks, out.dateTokens, toks[m.start].Clause) {
			*reasons = append(*reasons, fmt.Sprintf("slot: %q in past-tense clause ignored", raw))
			continue
		}
		slots = append(slots, slotMention{m.start, m.value, raw})
	}
	// clock times: "5pm", "10 am"
	for i := range toks {
		h, ok := clockHour(toks, i)
		if !ok {
			continue
		}
		s := slotForHour(h)
		slots = append(slots, slotMention{i, s, toks[i].Text})
	}
	if len(slots) > 0 {
		last := slots[0]
		seen := map[string]bool{}
		for _, s := range slots {
			seen[s.slot] = true
			if s.pos >= last.pos {
				last = s
			}
		}
		out.slots = len(seen)
		v := last.slot
		out.slot = &v
		out.slotMatch = true
		*reasons = append(*reasons, fmt.Sprintf("slot: %q → %s", last.raw, v))
		if out.slots > 1 {
			*reasons = append(*reasons, fmt.Sprintf("slot: %d different slots mentioned, using the last", out.slots))
		}
	}
	return out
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
		parts = append(parts, toks[k].Text)
	}
	return strings.Join(parts, " ")
}
