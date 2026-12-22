package nlu

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// phoneRE finds an Indian mobile number and the words that introduce it
// ("number 98...", "call me on 98...", "மொபைல் எண் 98..."). The digits around
// it are checked in blankPhones.
var phoneRE = regexp.MustCompile(`(?i)(?:(?:\b(?:my|mera|meri|apna|en)|मेरा|मेरी|என்)\s+)?` +
	`(?:(?:\b(?:please call|pls call|call|ring|contact|phone|ph|mobile|mob|whatsapp|cell|number|num|no)|फोन|फ़ोन|मोबाइल|नंबर|नम्बर|कॉल|போன்|ஃபோன்|மொபைல்|நம்பர்|எண்)[.:\-]*\s*` +
	`(?:(?:me|us|karo|karna|kariye|number|num|no|on|at|is|hai|par|pe|नंबर|नम्बर|है|पर|करें|எண்|நம்பர்)[.:\-]*\s*){0,3})?` +
	`(?:\+?91[\s\-]?|0)?[6-9][0-9]{4}[\s\-]?[0-9]{5}`)

// blankPhones overwrites every phone number with a comma and spaces, so the
// text around it falls apart where the number stood and no offset moves. A
// phone number is no part of an address: it would be read back to the
// customer and written to the TMS as one.
func blankPhones(s string) string {
	var b strings.Builder
	last := 0
	for _, loc := range phoneRE.FindAllStringIndex(s, -1) {
		if r, _ := utf8.DecodeLastRuneInString(s[:loc[0]]); loc[0] > 0 && unicode.IsDigit(r) {
			continue
		}
		if r, _ := utf8.DecodeRuneInString(s[loc[1]:]); loc[1] < len(s) && unicode.IsDigit(r) {
			continue
		}
		b.WriteString(s[last:loc[0]])
		b.WriteString("," + strings.Repeat(" ", loc[1]-loc[0]-1))
		last = loc[1]
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// WithoutPhone removes phone numbers from an address part somebody else
// extracted (the LLM).
func WithoutPhone(s string) string {
	out := blankPhones(s)
	if out == s {
		return s
	}
	var parts []string
	for _, p := range strings.Split(out, ",") {
		if p = strings.Trim(p, addrTrim); p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, ", ")
}
