package safety

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Detectors for what a customer types about themselves. The seed only knows
// what is on the order; a new address or another person's name arrives as
// free text: "mera naam Rahul hai, ghar 221 MG Road".

// word is one word of a street or area name, in any script.
const word = `[\p{L}\p{M}0-9][\p{L}\p{M}0-9.'’]*`

// streetWord ends a street, building or area name ("MG Road", "2nd Cross",
// "Anna Salai", "Shanti Apartments", "राम नगर").
const streetWord = `(?:road|rd|street|marg|nagar|colony|coloni|gali|lane|salai|theru|avenue|layout|vihar|enclave|` +
	`society|apartments?|apts?|towers?|residency|complex|heights|chowk|mohalla|` +
	`[0-9]{1,2}\s?(?:st|nd|rd|th)\s+(?:cross|main)(?:\s+road)?|` +
	`रोड|मार्ग|नगर|कॉलोनी|कालोनी|गली|मोहल्ला|चौक|विहार|सोसाइटी|अपार्टमेंट|` +
	`சாலை|தெரு|நகர்|ரோடு|காலனி|அபார்ட்மெண்ட்)`

// streetSuffix ends an area name written as one word ("Jayanagar", "Rampuram").
const streetSuffix = `[\p{L}\p{M}]{2,}(?:nagar|puram|wadi|halli|palli|pally|pet|peta|bagh|ganj|नगर|पुरम|நகர்|புரம்)`

// houseCue may stand before the number and belongs to the address.
const houseCue = `(?:(?:flat|house|plot|door|villa|apt|qtr|quarter|makaan|makan|ghar|shop|room|unit|block|bldg|building|[hd]\.?\s?no|` +
	`मकान|फ्लैट|फ़्लैट|प्लॉट|घर|दुकान|கதவு|வீட்டு|வீடு|பிளாட்|ப்ளாட்|மனை)\.?\s*` +
	`(?:no\.?|number|num\.?|#|नं\.?|नंबर|नम्बर|संख्या|எண்|நம்பர்|நெ\.?)?\s*[:.\-]?\s*)?`

// notStreetNumber: words that make the number before them a time, a day, a
// distance or a price ("6 baje", "5 min", "25 ko", "100 rs").
var notStreetNumber = map[string]bool{}

// hourBefore: a small number after one of these is a clock time ("after 6").
var hourBefore = map[string]bool{}

// notAName: words that follow a name cue without being a name
// ("mera naam galat hai", "my name is not on it").
var notAName = map[string]bool{}

func init() {
	fill := func(m map[string]bool, words string) {
		for _, w := range strings.Fields(words) {
			m[w] = true
		}
	}
	fill(notStreetNumber, `baje bje bajey baj bajke am pm oclock min mins minute minutes hr hrs hour hours ghanta ghante din dino days day
		week weeks hafte mahine month months year years saal tarikh tareekh date th nd
		jan january feb february mar march apr april may jun june jul july aug august sep sept september oct october nov november dec december
		ko ke se tak baad pehle pahle or ya and aur to at on in by from near m mtr meter metre meters km kms kadam feet ft steps
		rs rupees rupee rupaye rupay inr percent times baar log people pieces pcs items orders attempts
		not no nahi nahin nhi नहीं नही இல்லை illa
		बजे मिनट घंटे दिन तारीख को के से तक बाद रुपये रुपए मीटर किमी मணி மணிக்கு மணி நிமிடம் நாள் தேதி ரூபாய் மீட்டர்
		mani maniku manikku nimisham naal`)
	fill(hourBefore, `after before by till until around post since baad between within above only last
		jan january feb february mar march apr april may jun june jul july aug august sep sept september oct october nov november dec december`)
	fill(notAName, `dairy not wrong right correct incorrect galat sahi theek kya kyun nahi nahin nhi the a an is on same change changed update
		spelled written mentioned there here hai tha thi please and or aur bhi se ka ki ko par pe only also still missing
		kal aaj parso abhi baad subah shaam ghar office phone call aap aapse tum tumse usse unse kisi khud sach jhooth hindi english tamil
		कल आज परसों अभी बाद सुबह शाम घर आप आपसे उनसे किसी खुद सच हिंदी
		नहीं गलत सही क्या बदल வேண்டாம் தவறு இல்லை என்ன thappu thappa illa enna`)
}

// lowerWord reads the first word of s, lower-cased, without punctuation.
func lowerWord(s string) string {
	s = strings.TrimLeft(s, " \t,.:-")
	end := strings.IndexFunc(s, func(r rune) bool { return !(unicode.IsLetter(r) || unicode.IsMark(r)) })
	if end < 0 {
		end = len(s)
	}
	return strings.ToLower(s[:end])
}

// streetAccept: the number opens an address, it is not a clock time, a date
// or a distance that happens to stand before a street name
// ("6 baje MG Road pe", "after 6 MG Road", "5 min from Station Road").
func streetAccept(s string, start, end int) bool {
	if !houseAccept(s, start, end) || notHouseContext[prevASCIIWord(s, start)] {
		return false
	}
	digit := strings.IndexFunc(s[start:end], unicode.IsDigit)
	if digit < 0 {
		return false
	}
	rest := s[start+digit : end]
	tail := strings.TrimLeftFunc(rest, func(r rune) bool { return unicode.IsDigit(r) || r == '/' || r == '-' })
	for _, w := range strings.Fields(tail) {
		if notStreetNumber[lowerWord(w)] {
			return false
		}
	}
	num := digitsOf(rest[:len(rest)-len(tail)])
	return !(len(num) <= 2 && hourBefore[prevASCIIWord(s, start)])
}

// looseHouseAccept: "ghar 221" and "gali 14B" without a "no.". The same words
// stand before a time or a date ("ghar 6 baje aana", "ghar 25 ko"), so the
// number must be past the days of a month or carry a letter or a slash.
func looseHouseAccept(s string, start, end int) bool {
	if !houseAccept(s, start, end) || notStreetNumber[lowerWord(s[end:])] {
		return false
	}
	digit := strings.IndexFunc(s[start:end], unicode.IsDigit)
	if digit < 0 {
		return false
	}
	num := s[start+digit : end]
	if strings.IndexFunc(num, unicode.IsLetter) >= 0 {
		return true
	}
	for _, part := range strings.FieldsFunc(num, func(r rune) bool { return !unicode.IsDigit(r) }) {
		if d := digitsOf(part); len(d) > 2 || len(d) == 2 && d > "31" {
			return true
		}
	}
	return false
}

func nameAccept(s string, start, end int) bool {
	if !notWordAround(s, start, end) {
		return false
	}
	return utf8.RuneCountInString(s[start:end]) >= 3 && !notAName[lowerWord(s[start:end])]
}

// name is one word, and a second one when it is written like a name.
const name = `([\p{L}][\p{L}\p{M}]*(?:\s\p{Lu}[\p{L}\p{M}]+)?)`

// typedLayer is used next to regexLayer by the vault, the log masker and the
// PII canary. It is not used to split the address on the order into its
// house number and the rest (houseTokens).
var typedLayer = []*detector{
	// "221 MG Road", "flat 302, Shanti Apartments", "12, 2nd Cross Road"
	{
		re:   regexp.MustCompile(`(?i)` + houseCue + houseNum + `\s*[,\s]\s*(?:` + word + `[\s,]+){0,3}?` + streetWord),
		kind: KindAddr, prio: 6, accept: streetAccept,
	},
	{
		re:   regexp.MustCompile(`(?i)` + houseCue + houseNum + `\s*[,\s]\s*(?:` + word + `[\s,]+)?` + streetSuffix),
		kind: KindAddr, prio: 6, accept: streetAccept,
	},
	// "ghar 221", "gali 14B"
	{
		re:   regexp.MustCompile(`(?i)(?:ghar|shop|room|unit|block|bldg|building|gali|घर|गली|दुकान|कमरा|வீடு|கடை)\s*[:.\-]?\s*` + houseNum),
		kind: KindAddrNum, prio: 5, accept: looseHouseAccept,
	},
	// "my name is Rahul", "mera naam Rahul hai", "मेरा नाम राहुल", "en peyar Rahul"
	{
		re: regexp.MustCompile(`(?i:\bmy name is|\bmy name's|\bname is|\bname\s*[:\-]|\bcall me|\bnaam hai|\b(?:mera|meraa|apna|uska|unka) naam|\bnaam\s*[:\-]|` +
			`\ben (?:peyar|per|peru)|मेरा नाम|उसका नाम|उनका नाम|नाम है|என் பெயர்|பெயர்)\s+` + name),
		kind: KindName, prio: 5, group: 1, accept: nameAccept,
	},
	// "main Rahul bol raha hoon", "Rahul speaking", "this is Rahul here"
	{
		re:   regexp.MustCompile(`(?i:\bmain|\bmai|\bmein|मैं)\s+` + name + `\s+(?i:bol|baat kar|बोल|बात कर)`),
		kind: KindName, prio: 5, group: 1, accept: nameAccept,
	},
	{
		re:   regexp.MustCompile(`(?i:\bthis is)\s+` + name + `\s+(?i:here|speaking|this side)`),
		kind: KindName, prio: 5, group: 1, accept: nameAccept,
	},
	// "give it to my brother Rahul", "watchman Suresh ko de dena": a relation
	// and a capitalised word
	{
		re: regexp.MustCompile(`(?i:\b(?:brother|sister|wife|husband|son|daughter|father|mother|neighbou?r|watchman|guard|friend|roommate|colleague|` +
			`uncle|aunty|bhai|behen|padosi|cousin|maid|driver))\s+(\p{Lu}\p{Ll}[\p{L}\p{M}]*(?:\s\p{Lu}\p{Ll}[\p{L}\p{M}]*)?)`),
		kind: KindName, prio: 5, group: 1, accept: nameAccept,
	},
}

// textLayer is everything recognised by shape alone, without a seed.
var textLayer = slices.Concat(regexLayer, typedLayer)
