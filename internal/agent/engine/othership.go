package engine

import (
	"strings"
	"unicode"
)

// minAWBTail is how many characters must follow the letters of a shipment
// number ("DLV…") before a word counts as one.
const minAWBTail = 6

// namesOtherShipment reports whether text contains the number of a shipment
// other than own. A shipment number is recognised by the shape of our own:
// the same leading letters, then letters and digits. A shortened form of our
// own number is still our own.
func namesOtherShipment(text, own string) bool {
	own = strings.ToUpper(strings.TrimSpace(own))
	prefix := own[:len(own)-len(strings.TrimLeftFunc(own, unicode.IsLetter))]
	// "DLVS1A2B…": letters of the tail may follow the carrier prefix directly.
	if len(prefix) > 3 {
		prefix = prefix[:3]
	}
	if len(prefix) < 2 {
		return false
	}
	for _, w := range strings.FieldsFunc(strings.ToUpper(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if strings.HasPrefix(w, prefix) && len(w) >= len(prefix)+minAWBTail && strings.ContainsFunc(w, unicode.IsDigit) && !strings.Contains(own, w) {
			return true
		}
	}
	return false
}
