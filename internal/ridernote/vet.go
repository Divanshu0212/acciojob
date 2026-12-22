package ridernote

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Divanshu0212/acciojob/internal/safety"
)

var (
	// A landmark that is somebody's home names a private person ("Sharma ji
	// ke ghar", "Ramesh's house"); the PII layer only knows the customer.
	privateHomeRE = regexp.MustCompile(`(?i)(?:['’]s|s['’]|\bji|\bk[aei])\s+(?:house|home|flat|ghar|makaa?n)\b|(?:का|के|की|जी)\s+(?:घर|मकान|फ्लैट)|வீடு|வீட்டு|வீட்ட`)
	// Words about money or links do not belong in a landmark. Without this a
	// customer could put "no cash, already paid" in front of the courier.
	moneyRE = regexp.MustCompile(`(?i)\b(?:cash|cod|paid|pay|payment|prepaid|online|upi|pais[ae]|rupees?|inr)\b|\brs\.?\s*\d|₹|://|\bwww\.|नकद|कैश|पैस[ाे]|भुगतान|பணம்|கேஷ்|காசு`)
	// Our own tag must appear once, in front: read-back looks for it.
	tagRE = regexp.MustCompile(`(?i)ndr\s*-\s*agent`)
)

// vetLandmark returns the landmark ready to quote, or why it is left out.
func vetLandmark(s string, seeds []safety.Seed) (landmark, omitted string) {
	s = plainText(s)
	switch {
	case utf8.RuneCountInString(s) < 2:
		return "", "empty"
	case safety.ContainsPII(s, seeds...) || privateHomeRE.MatchString(s):
		return "", "personal data"
	case moneyRE.MatchString(s) || safety.Check(s, "").Blocked:
		return "", "mentions payment or a promise"
	case tagRE.MatchString(s):
		return "", "not a landmark"
	}
	if hit, _ := safety.DetectInjection(s); hit {
		return "", "not a landmark"
	}
	return s, ""
}

// plainText keeps s on one line without control characters, text-direction
// marks or the characters the note uses itself (quotes and "|").
func plainText(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '"' || r == '“' || r == '”' || r == '|' || unicode.IsControl(r):
			return ' '
		case unicode.Is(unicode.Bidi_Control, r) || r == 0x200B || r == 0xFEFF:
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	return strings.Trim(strings.Join(strings.Fields(s), " "), " .,;:-")
}
