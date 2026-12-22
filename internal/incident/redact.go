package incident

import (
	"encoding/json"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The report is written to be forwarded to a brand, so its quotes carry no
// name, phone or address. Quotes start from the stored masked text (the
// conversation's PII vault, internal/safety) and lose here what the vault
// leaves in on purpose: pincodes, landmarks and names of one or two letters.
// A message that carries an address is not quoted at all.

const maxQuoteRunes = 280

var (
	placeholder = regexp.MustCompile(`<(ADDR_NUM|ADDR|NAME|PHONE|EMAIL|UPI|ID)_[0-9]+>`)
	sixDigits   = regexp.MustCompile(`[1-9][0-9]{2}\s?[0-9]{3}`)
	hiddenWord  = map[string]string{"NAME": "[name]", "PHONE": "[phone]", "EMAIL": "[email]", "UPI": "[payment id]", "ID": "[id number]",
		"ADDR": "[address]", "ADDR_NUM": "[address]"}
)

// redactor hides one conversation's personal data.
type redactor struct {
	names  []string
	places []string
}

func newRedactor(name string, places []string) redactor {
	r := redactor{names: append(strings.Fields(name), name)}
	for _, p := range places {
		if p = strings.TrimSpace(p); utf8.RuneCountInString(p) >= 4 {
			r.places = append(r.places, p)
		}
	}
	// Longest first: "Shanti Nagar Main Road" before "Shanti Nagar".
	for _, l := range [][]string{r.names, r.places} {
		sort.SliceStable(l, func(i, j int) bool { return len(l[i]) > len(l[j]) })
	}
	return r
}

// quote returns the masked text ready to be shown to anyone.
func (r redactor) quote(masked string) string {
	s := strings.Join(strings.Fields(masked), " ")
	s = placeholder.ReplaceAllStringFunc(s, func(m string) string {
		return hiddenWord[placeholder.FindStringSubmatch(m)[1]]
	})
	for _, p := range r.places {
		s = replaceWord(s, p, "[address]", true)
	}
	for _, n := range r.names {
		// Exact case for short names: "Om" is a name, "om" may not be.
		s = replaceWord(s, n, "[name]", utf8.RuneCountInString(n) >= 3)
	}
	s = replacePincodes(s)
	if utf8.RuneCountInString(s) > maxQuoteRunes {
		s = strings.TrimSpace(string([]rune(s)[:maxQuoteRunes-1])) + "…"
	}
	return s
}

func wordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsDigit(r) }

// standsAlone reports whether s[a:b] is not part of a longer word.
func standsAlone(s string, a, b int) bool {
	before, _ := utf8.DecodeLastRuneInString(s[:a])
	next, _ := utf8.DecodeRuneInString(s[b:])
	return (a == 0 || !wordRune(before)) && (b == len(s) || !wordRune(next))
}

func replaceWord(s, word, with string, fold bool) string {
	if word == "" {
		return s
	}
	pat := regexp.QuoteMeta(word)
	if fold {
		pat = `(?i)` + pat
	}
	return replaceAlone(s, regexp.MustCompile(pat), with)
}

func replacePincodes(s string) string { return replaceAlone(s, sixDigits, "[pincode]") }

func replaceAlone(s string, re *regexp.Regexp, with string) string {
	var b strings.Builder
	last := 0
	for _, loc := range re.FindAllStringIndex(s, -1) {
		if standsAlone(s, loc[0], loc[1]) {
			b.WriteString(s[last:loc[0]])
			b.WriteString(with)
			last = loc[1]
		}
	}
	return b.String() + s[last:]
}

func placesIn(raw json.RawMessage) []string {
	var p struct {
		Line1    string `json:"line1"`
		Landmark string `json:"landmark"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return nil
	}
	return []string{p.Line1, p.Landmark}
}
