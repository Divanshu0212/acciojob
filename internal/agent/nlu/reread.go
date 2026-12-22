package nlu

import (
	"slices"
	"sort"
)

// Reading a message a second time, after something was booked from it: which
// days its words name, and whether a later message says the booking is wrong.
// The incident report uses it (internal/incident); Parse shares dayLimit.

// DayMention is a day a message names.
type DayMention struct {
	DateExpr
	// Limit is LimitAfter, LimitBefore or LimitExcept when the word next to
	// the day rules that day out ("anytime after Thursday", "kal ke baad"),
	// "" when the day itself is meant.
	Limit string
}

// Day limits.
const (
	LimitAfter  = "after"
	LimitBefore = "before"
	LimitExcept = "except"
)

// Words that turn the day beside them into a limit. English puts them in
// front of the day, the Indian languages behind it. "by", "from" and "till"
// are left out: they can include the day.
var (
	limitInFront = map[string][]string{
		LimitAfter: {"after"}, LimitBefore: {"before"}, LimitExcept: {"except", "except on", "excluding", "but not"},
	}
	limitBehind = map[string][]string{
		LimitAfter: {"ke baad", "ke bad", "k baad", "के बाद", "அப்புறம்", "பிறகு", "பின்", "apram", "appuram", "piragu"},
		LimitBefore: {"se pehle", "se phle", "se pahle", "ke pehle", "से पहले", "के पहले", "முன்", "முன்னாடி", "முன்பு", "munnadi",
			"munadi"},
		LimitExcept: {"chhod ke", "chhod kar", "chhodkar", "chod ke", "chodkar", "ke alawa", "ke siva", "छोड़कर", "छोड़ के", "के अलावा",
			"के सिवा", "தவிர", "thavira"},
	}
)

// Phrases a customer uses to say that a booking is wrong (wrongPhrases) or
// that they had asked for something else. The second kind also turns up in
// small talk ("I told my brother"), so alone it only counts for a report.
var (
	wrongPhrases = foldPhrases(
		"wrong", "incorrect", "not what i", "not right", "not correct", "galat", "sahi nahi", "गलत", "सही नहीं",
		"தவறு", "தவறான", "தப்பு", "தப்பா", "தப்பான", "thappu", "thappa", "thavaru",
	)
	disputePhrases = slices.Concat(wrongPhrases, foldPhrases(
		"i said", "i had said", "i told", "i asked", "i had asked", "i meant",
		"bola tha", "boli thi", "kaha tha", "kahi thi", "bataya tha", "batayi thi",
		"बोला था", "बोली थी", "कहा था", "कही थी", "बताया था", "बताई थी",
		"சொன்னேன்", "சொல்லியிருந்தேன்", "கேட்டேன்", "sonnen", "sollirundhen", "ketten",
	))
)

func foldPhrases(ps ...string) [][]string {
	out := make([][]string, 0, len(ps))
	for _, p := range ps {
		var norm []string
		for _, t := range Tokenize(Normalize(p)) {
			norm = append(norm, t.Norm)
		}
		out = append(out, norm)
	}
	return out
}

var limitFront, limitAfterDay = foldLimits(limitInFront), foldLimits(limitBehind)

func foldLimits(m map[string][]string) map[string][][]string {
	out := make(map[string][][]string, len(m))
	for k, ps := range m {
		out[k] = foldPhrases(ps...)
	}
	return out
}

// phraseAt reports whether toks[i:] starts with phrase inside one clause.
func phraseAt(toks []Token, i int, phrase []string) bool {
	if i < 0 || i+len(phrase) > len(toks) {
		return false
	}
	for k, w := range phrase {
		if toks[i+k].Norm != w || toks[i+k].Clause != toks[i].Clause {
			return false
		}
	}
	return true
}

// dayLimit finds a limit word right beside the day at toks[start:end].
func dayLimit(toks []Token, start, end int) string {
	for _, limit := range []string{LimitAfter, LimitBefore, LimitExcept} {
		for _, p := range limitFront[limit] {
			if i := start - len(p); phraseAt(toks, i, p) && toks[i].Clause == toks[start].Clause {
				return limit
			}
		}
		for _, p := range limitAfterDay[limit] {
			if phraseAt(toks, end, p) && toks[end].Clause == toks[end-1].Clause {
				return limit
			}
		}
	}
	return ""
}

// DaysNamed lists the different days text names, in the order they appear.
// Days the customer rules out with a "no" ("kal nahi, parso") are left out.
// Parse acts on one of them; more than one means it had to choose.
func DaysNamed(text string) []DayMention {
	_, toks := Analyze(truncateRunes(text, MaxInputRunes))
	lx := defaultLexicon
	toks, _, _ = lx.normalizeTokens(toks)
	neg := lx.freeNegators(toks, lx.scan(toks, intentPassCats))
	for i := range toks {
		if numberAbbrev(toks, i) {
			neg[i] = 0
		}
	}
	var reasons []string
	ms := lx.extractTemporal(toks, neg, &reasons).mentions
	sort.SliceStable(ms, func(i, j int) bool { return ms[i].pos < ms[j].pos })
	var out []DayMention
	seen := map[string]bool{}
	for _, m := range ms {
		if seen[mentionKey(m)] {
			continue
		}
		seen[mentionKey(m)] = true
		out = append(out, DayMention{Limit: dayLimit(toks, m.span.start, m.span.end),
			DateExpr: DateExpr{Offset: m.offset, Weekday: m.wd, Latest: m.latest, Raw: m.raw}})
	}
	return out
}

// DisputesBooking reports whether text says that what was booked is wrong, or
// that the customer had asked for something else ("wrong day", "maine parso
// bola tha"). A plain change of mind ("make it Thursday instead") does not.
func DisputesBooking(text string) bool { return saysAny(text, disputePhrases) }

// CallsItWrong is the plain half of DisputesBooking: "wrong day", "galat hai",
// "तारीख गलत है". Right after a booking it needs an answer.
func CallsItWrong(text string) bool { return saysAny(text, wrongPhrases) }

func saysAny(text string, phrases [][]string) bool {
	return hasAnyPhrase(Tokenize(Normalize(truncateRunes(text, MaxInputRunes))), phrases)
}
