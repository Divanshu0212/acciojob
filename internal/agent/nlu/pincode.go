package nlu

// CityPrefix maps the 3-digit pincode prefix of each pilot city to its
// canonical name (PLANNING §1.2: each pilot city has exactly one prefix).
var CityPrefix = map[string]string{
	"500": "Hyderabad",
	"110": "Delhi",
	"560": "Bengaluru",
	"411": "Pune",
	"226": "Lucknow",
	"800": "Patna",
	"400": "Mumbai",
	"600": "Chennai",
	"641": "Coimbatore",
	"302": "Jaipur",
}

// ValidFormat reports whether p is a syntactically valid Indian pincode:
// exactly 6 ASCII digits, first digit 1–9. It says nothing about
// serviceability (that is a TMS lookup).
func ValidFormat(p string) bool {
	if len(p) != 6 || p[0] < '1' || p[0] > '9' {
		return false
	}
	for i := 1; i < 6; i++ {
		if p[i] < '0' || p[i] > '9' {
			return false
		}
	}
	return true
}

// CityForPincode returns the pilot city whose prefix matches p. ok is false
// for invalid formats and prefixes outside the pilot.
func CityForPincode(p string) (string, bool) {
	if !ValidFormat(p) {
		return "", false
	}
	c, ok := CityPrefix[p[:3]]
	return c, ok
}

// digitRun is a run of ASCII digits in a normalized string.
type digitRun struct {
	text       string // digits only ("560 038" → "560038")
	start, end int    // byte span in the normalized string
}

// pincodeRuns returns digit runs of length 5–7 (pincode-shaped, including the
// invalid 5- and 7-digit typos we must reject explicitly). "560 038" is joined.
// Runs glued to a Latin letter ("AWB12345", "B12345") or longer runs (phone
// numbers) are ignored. s must be Normalize()d (Indic digits already ASCII).
func pincodeRuns(s string) []digitRun {
	type run struct{ start, end int }
	var raw []run
	for i := 0; i < len(s); {
		if !isASCIIDigit(s[i]) {
			i++
			continue
		}
		j := i
		for j < len(s) && isASCIIDigit(s[j]) {
			j++
		}
		raw = append(raw, run{i, j})
		i = j
	}
	var out []digitRun
	for k := 0; k < len(raw); k++ {
		r := raw[k]
		// "560 038": two 3-digit runs separated by one space
		if r.end-r.start == 3 && k+1 < len(raw) && raw[k+1].start == r.end+1 && s[r.end] == ' ' &&
			raw[k+1].end-raw[k+1].start == 3 && !gluedLetter(s, r.start, raw[k+1].end) {
			out = append(out, digitRun{text: s[r.start:r.end] + s[raw[k+1].start:raw[k+1].end], start: r.start, end: raw[k+1].end})
			k++
			continue
		}
		n := r.end - r.start
		if n < 5 || n > 7 || gluedLetter(s, r.start, r.end) {
			continue
		}
		// part of a decimal or a longer dotted/dashed number (e.g. 98765-43210)
		if (r.start > 0 && (s[r.start-1] == '.' || s[r.start-1] == '-') && r.start > 1 && isASCIIDigit(s[r.start-2])) ||
			(r.end < len(s)-1 && (s[r.end] == '.' || s[r.end] == '-') && isASCIIDigit(s[r.end+1])) {
			continue
		}
		out = append(out, digitRun{text: s[r.start:r.end], start: r.start, end: r.end})
	}
	return out
}

func isASCIIDigit(b byte) bool { return b >= '0' && b <= '9' }

func isASCIILetter(b byte) bool { return (b|0x20) >= 'a' && (b|0x20) <= 'z' }

func gluedLetter(s string, start, end int) bool {
	return (start > 0 && isASCIILetter(s[start-1])) || (end < len(s) && isASCIILetter(s[end]))
}
