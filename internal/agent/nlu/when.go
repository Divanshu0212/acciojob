package nlu

import "regexp"

// whenTokens are the tokens of a message with the days and clock times found
// in it.
type whenTokens struct {
	toks []Token
	tm   temporal
}

// whenOf finds the days and clock times in toks on their own.
func (lx *lexicon) whenOf(toks []Token) whenTokens {
	var reasons []string
	return whenTokens{toks, lx.extractTemporal(toks, lx.freeNegators(toks, lx.scan(toks, intentPassCats)), &reasons)}
}

// ordinalDay: "26th" next to a time of day is a date, not a house number.
var ordinalDay = regexp.MustCompile(`^([12]?\d|3[01])(st|nd|rd|th)$`)

// bareHour is a number that can be an hour when a day stands next to it ("4",
// "6ish").
var bareHour = regexp.MustCompile(`^(0?[1-9]|1[0-2])[a-z]*$`)

// saysWhen reports whether bytes from..to of the message only say when to
// come ("come tomorrow after 5 pm", "kal 6 baje aana", "நாளைக்கு 6 மணிக்கு
// வாங்க"): it names a day or a clock time, and has neither a number that is
// no part of them nor a word that names a place. In an address conversation
// such a time must not become the address because of its number.
func (lx *lexicon) saysWhen(w whenTokens, from, to int) bool {
	var part []Token
	day, hour, bare, ordinal, glue := false, false, false, false, false
	for i := range w.toks {
		t := &w.toks[i]
		if t.Start < from || t.End > to {
			continue
		}
		part = append(part, *t)
		switch {
		case w.tm.clockTokens[i]:
			hour = true
		case w.tm.dateTokens[i]:
			day = true
		case ordinalDay.MatchString(t.Norm):
			ordinal = true
		case bareHour.MatchString(t.Norm): // "between 4 and 6 tomorrow"
			if n := len(part); n > 1 && lx.inSet(tsAddressWord, &part[n-2]) {
				return false // "house 7 tomorrow"
			}
			bare = true
		case hasASCIIDigit(t.Text), lx.inSet(tsAddressWord, t) && !lx.inSet(tsDwelling, t):
			return false
		case lx.inSet(tsNegRunGlue, t): // "shaam ko", "in the evening"
			glue = true
		}
	}
	switch {
	case hour:
		return true
	case day: // "near Friday Mosque" is a place
		return !landmarkCueIn(lx, part)
	case bare:
		return false
	}
	return (ordinal || glue) && len(lx.scan(part, setOf(catSlot))) > 0
}
