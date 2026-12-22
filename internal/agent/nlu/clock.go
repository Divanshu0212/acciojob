package nlu

import (
	"fmt"
	"strconv"
	"strings"
)

// Clock times → named slots.
//
// The TMS books slots, not times, so a clock time is mapped to the slot that
// contains it and the confirm-back names the slot ("in the evening"), never
// the time. Hours: 05–11 morning, 12–15 afternoon, 16–20 evening; earlier or
// later is unsupported (the policy asks for a slot).
//
// Forms recognised (digits; minutes are skipped):
//   - with am/pm: "5pm", "10 am", "6:30 pm", "after 8 pm", "before 9am";
//   - with an hour word: "2 baje", "9 बजे", "6 மணிக்கு", "4 mani", "7 o'clock";
//   - bare, with a before/after word: "after 6", "before 9", "7 ke baad",
//     "9 se pehle", "10 tak".
//
// Without am/pm the reading comes from a slot word in the same sentence
// ("subah 8 baje" → morning, "raat 8 baje" / "office ke baad 7 ke baad" →
// evening); the slot word is then absorbed into the clock time. With no slot
// word, hours that can only mean one thing for a delivery are mapped but the
// parse is not confident (12, 1–3 → afternoon; 9–11 → morning), and 4–8 ("7
// ke baad": morning or evening?) give no slot at all.

// slotMention is one slot named in a message (lexicon word or clock time).
type slotMention struct {
	pos   int
	slot  string
	raw   string
	span  *tspan // negation scope
	clock bool
	// fixSpan is the lexicon span checked for "matched only after a spelling
	// fix" (nil for a clock time without a slot word).
	fixSpan *tspan
	guess   bool // clock time without am/pm or a slot word
}

// clockCand is a clock time before its am/pm is settled.
type clockCand struct {
	pos      int
	hour     int  // as written (1–12), or 0–23 when explicit
	explicit bool // am/pm given, or a 24-hour value
	mod      int  // -1 before/by/till, +1 after, 0 at
	raw      string
	span     *tspan
	pre      bool // a before/after word precedes the hour
	end      int  // index just past the whole time expression
}

// clockWords follow an hour ("2 baje", "9 बजे", "6 மணிக்கு").
var clockWords = setOf("baje", "bje", "baj", "bajay", "bjey", "oclock", "hrs", "बजे", "बज", "mani", "manikku", "maniku",
	"manikki")

// clockPre: a word before the hour that sets the direction.
var clockPre = map[string]int{
	"after": +1, "aftr": +1, "post": +1, "from": +1,
	"before": -1, "b4": -1, "by": -1, "till": -1, "until": -1, "untill": -1, "upto": -1,
	"at": 0, "around": 0, "about": 0, "abt": 0, "approx": 0,
}

// clockPreBare: the words that make a bare number a clock time ("after 6");
// "at 12" is too often a door number.
var clockPreBare = setOf("after", "aftr", "before", "b4", "by", "till", "until", "untill")

// clockFollowDeny: words after a bare number that make it a count or an
// address, not a time ("after 2 days", "after 5 houses").
var clockFollowDeny = setOf("hour", "hours", "hr", "ghante", "ghanta", "ghanton", "minute", "minutes", "min", "mins",
	"house", "houses", "building", "buildings", "floor", "flat", "flats", "shop", "shops", "gali", "street", "lane",
	"cross", "km", "kms", "meter", "meters", "metres", "rs", "rupees", "rupee", "inr", "percent", "th", "st", "nd",
	"rd", "jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "sept", "oct", "nov", "dec", "january",
	"february", "march", "april", "june", "july", "august", "september", "october", "november", "december",
	"घंटे", "घंटा", "मिनट", "மணி", "நிமிடம்", "நிமிஷம்")

// clockPost reads a direction word after the hour (and its hour word):
// "ke baad", "se pehle", "tak", "के बाद", "से पहले", "மேல", "முன்", "onwards".
// It returns the direction and the index just past it.
func clockPost(toks []Token, j int) (int, int) {
	if j >= len(toks) {
		return 0, j
	}
	w := toks[j].Norm
	next := ""
	if j+1 < len(toks) && toks[j+1].Clause == toks[j].Clause {
		next = toks[j+1].Norm
	}
	switch {
	case (w == "ke" || w == "k" || w == "के") && (next == "baad" || next == "bad" || next == "बाद"):
		return +1, j + 2
	case (w == "se" || w == "से" || w == "ke" || w == "के") && (next == "pehle" || next == "pahle" || next == "phle" || next == "पहले"):
		return -1, j + 2
	case w == "baad" || w == "बाद" || w == "onwards" || w == "onward" || w == "later" || w == "mela" || w == "mele" ||
		w == "apram" || w == "appuram" || w == "மேல" || w == "மேலே" || w == "மேல்" || w == "பிறகு" || w == "அப்புறம்":
		return +1, j + 1
	case w == "pehle" || w == "पहले" || w == "tak" || w == "तक" || w == "munnadi" || w == "kulla" || w == "முன்" ||
		w == "முன்னாடி" || w == "முன்பு" || w == "முன்னால்":
		return -1, j + 1
	}
	return 0, j
}

// clockCandidates finds clock times. dateTokens are tokens already used by a
// date mention ("in 2 days").
func (lx *lexicon) clockCandidates(toks []Token, dateTokens map[int]bool, _ []slotMention) []clockCand {
	var out []clockCand
	for i := 0; i < len(toks); i++ {
		if dateTokens[i] {
			continue
		}
		c, end, ok := lx.clockAt(toks, i)
		if !ok {
			continue
		}
		// The negation span is the hour itself (and a before/after word):
		// "kal 7 baje nahi" negates it; a "nahi" four words on does not.
		c.span = &tspan{start: i, end: i + 1}
		c.raw = joinTokens(toks, i, end)
		if i > 0 && toks[i-1].Clause == toks[i].Clause {
			if d, ok := clockPre[toks[i-1].Norm]; ok {
				c.mod = d
				c.span.start = i - 1
				c.raw = joinTokens(toks, i-1, end)
				c.pre = true
			}
		}
		next := end
		if d, e := clockPost(toks, end); d != 0 && e <= len(toks) && toks[e-1].Clause == toks[i].Clause {
			// the direction word is read, but stays outside the negation
			// span ("10 baje tak aa jana, nahi to ...")
			c.mod = d
			c.raw = joinTokens(toks, c.span.start, e)
			next = e
		}
		c.end = next
		out = append(out, c)
		i = next - 1
	}
	return out
}

// clockAt reads a clock time starting at token i: the hour, whether it is
// explicit, and the index just past the time (am/pm or hour word included).
func (lx *lexicon) clockAt(toks []Token, i int) (clockCand, int, bool) {
	t := toks[i]
	// "5pm", "10am"
	if h, ok := clockHour(toks, i); ok && !t.Number {
		return clockCand{pos: i, hour: h, explicit: true}, i + 1, true
	}
	if !t.Number || len(t.Text) > 2 {
		return clockCand{}, 0, false
	}
	h, err := strconv.Atoi(t.Text)
	if err != nil || h > 23 {
		return clockCand{}, 0, false
	}
	j := i + 1
	// minutes: "6:30", "6.30" (adjacent digits), possibly "30pm"
	if j < len(toks) && toks[j].Start == t.End+1 && len(toks[j].Text) >= 2 && isASCIIDigit(toks[j].Text[0]) &&
		isASCIIDigit(toks[j].Text[1]) {
		rest := toks[j].Norm[2:]
		if rest == "am" || rest == "pm" {
			hh, ok := applyMeridiem(h, rest)
			return clockCand{pos: i, hour: hh, explicit: true}, j + 1, ok
		}
		if rest == "" && len(toks[j].Text) == 2 {
			j++
		}
	}
	sameSent := func(k int) bool { return k < len(toks) && toks[k].Sent == t.Sent }
	if sameSent(j) {
		switch w := toks[j].Norm; {
		case w == "am" || w == "pm":
			hh, ok := applyMeridiem(h, w)
			return clockCand{pos: i, hour: hh, explicit: true}, j + 1, ok
		case w == "o" && sameSent(j+1) && toks[j+1].Norm == "clock":
			return clockCand{pos: i, hour: h, explicit: h > 12}, j + 2, true
		case clockWords[w] || strings.HasPrefix(w, "மணி") || strings.HasPrefix(w, "baje"):
			end := j + 1
			if strings.HasSuffix(w, "க்குள்") || strings.HasSuffix(w, "kulla") {
				// "9 மணிக்குள்": by 9
				return clockCand{pos: i, hour: h, explicit: h > 12, mod: -1}, end, h <= 23
			}
			return clockCand{pos: i, hour: h, explicit: h > 12}, end, h <= 23
		}
	}
	// bare number: only with a before/after word, and not a count or an address
	if h == 0 {
		return clockCand{}, 0, false
	}
	pre := i > 0 && toks[i-1].Clause == t.Clause && clockPreBare[toks[i-1].Norm]
	post, pend := clockPost(toks, j)
	if post != 0 && toks[pend-1].Clause != t.Clause {
		post = 0
	}
	if !pre && post == 0 {
		return clockCand{}, 0, false
	}
	if !pre && i > 0 && toks[i-1].Clause == t.Clause && (lx.inSet(tsAddressWord, &toks[i-1]) || numberAbbrev(toks, i-1)) {
		return clockCand{}, 0, false // "gali 7 ke baad wala ghar"
	}
	k := j
	if post != 0 {
		k = pend
	}
	if k < len(toks) && toks[k].Sent == t.Sent && toks[k].Clause == t.Clause {
		if toks[k].Number || clockFollowDeny[toks[k].Norm] || lx.inSet(tsDaysUnit, &toks[k]) {
			return clockCand{}, 0, false
		}
	}
	return clockCand{pos: i, hour: h, explicit: h > 12}, j, true
}

// resolveClocks turns the (non-negated) clock candidates into slot mentions,
// reading am/pm from the nearest slot word in the same sentence. A slot word
// that agrees with its clock time is absorbed into it.
func (lx *lexicon) resolveClocks(toks []Token, clocks []clockCand, slots []slotMention, out *temporal, reasons *[]string) []slotMention {
	absorbed := map[int]bool{}
	var add []slotMention
	for _, c := range clocks {
		if c.span.negated {
			continue
		}
		// nearest slot word in the same sentence
		ctx, ci, best := "", -1, 1<<30
		for k, s := range slots {
			if s.clock || toks[s.pos].Sent != toks[c.pos].Sent {
				continue
			}
			d := s.pos - c.pos
			if d < 0 {
				d = -d
			}
			if toks[s.pos].Clause != toks[c.pos].Clause {
				d += 100 // prefer the same clause
			}
			if d < best {
				ctx, ci, best = s.slot, k, d
			}
		}
		slot, guess, ok := resolveClock(c, ctx)
		if !ok {
			out.clockAmbiguous = true
			*reasons = append(*reasons, fmt.Sprintf("slot: clock time %q without am/pm or a slot word could be morning or evening: not used", c.raw))
			continue
		}
		m := slotMention{pos: c.pos, slot: slot, raw: c.raw, span: c.span, clock: true, guess: guess}
		if ci >= 0 && !c.explicit && (slots[ci].slot == slot || slots[ci].slot == SlotUnsupported) {
			absorbed[ci] = true
			m.fixSpan = slots[ci].fixSpan
			*reasons = append(*reasons, fmt.Sprintf("slot: clock time %q read with %q → %s", c.raw, slots[ci].raw, slot))
		} else if ci >= 0 && c.explicit && slots[ci].slot == slot {
			absorbed[ci] = true
			*reasons = append(*reasons, fmt.Sprintf("slot: clock time %q → %s (agrees with %q)", c.raw, slot, slots[ci].raw))
		} else if guess {
			*reasons = append(*reasons, fmt.Sprintf("slot: clock time %q without am/pm or a slot word read as %s (not confident)", c.raw, slot))
		} else {
			*reasons = append(*reasons, fmt.Sprintf("slot: clock time %q → %s", c.raw, slot))
		}
		add = append(add, m)
	}
	if len(absorbed) == 0 && len(add) == 0 {
		return slots
	}
	kept := make([]slotMention, 0, len(slots)+len(add))
	for k, s := range slots {
		if !absorbed[k] {
			kept = append(kept, s)
		}
	}
	return append(kept, add...)
}

// resolveClock maps a clock candidate to a slot given the slot word read
// with it (ctx, "" for none). ok=false: morning or evening, no way to tell.
func resolveClock(c clockCand, ctx string) (slot string, guess, ok bool) {
	h := c.hour
	if !c.explicit {
		switch ctx {
		case SlotMorning:
			// "subah 8 baje"; "subah 12" is noon
		case SlotAfternoon:
			if h <= 6 {
				h += 12
			}
		case SlotEvening:
			h += 12 // "shaam 12" → 24: unsupported
		case SlotUnsupported: // night: "raat 8 baje" = 20:00, "raat 1 baje" = 01:00
			switch {
			case h == 12:
				h = 0
			case h >= 5:
				h += 12
			}
		default:
			switch {
			case h == 12, h >= 9:
			case h <= 3:
				h += 12
			default:
				return "", false, false // 4–8: morning or evening?
			}
			guess = true
		}
	}
	if c.mod < 0 && h > 0 {
		h-- // "before 9" → 8:xx
	}
	return slotForHour(h), guess, true
}

func applyMeridiem(h int, suf string) (int, bool) {
	if h < 1 || h > 12 {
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

// clockHour parses "5pm", "10am", "5 pm", "10 a m" at token i into a 24h hour.
func clockHour(toks []Token, i int) (int, bool) {
	t := toks[i].Norm
	var num, suf string
	switch {
	case len(t) > 2 && (strings.HasSuffix(t, "am") || strings.HasSuffix(t, "pm")):
		num, suf = t[:len(t)-2], t[len(t)-2:]
	case toks[i].Number && i+1 < len(toks) && (toks[i+1].Norm == "am" || toks[i+1].Norm == "pm"):
		num, suf = t, toks[i+1].Norm
	default:
		return 0, false
	}
	h, err := strconv.Atoi(num)
	if err != nil {
		return 0, false
	}
	return applyMeridiem(h, suf)
}

// slotForHour maps a 24h hour to a named slot: 05–11 morning, 12–15
// afternoon, 16–20 evening; anything else has no slot.
func slotForHour(h int) string {
	switch {
	case h >= 5 && h < 12:
		return SlotMorning
	case h >= 12 && h < 16:
		return SlotAfternoon
	case h >= 16 && h < 21:
		return SlotEvening
	}
	return SlotUnsupported
}
