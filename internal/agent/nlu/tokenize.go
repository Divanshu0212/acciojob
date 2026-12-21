package nlu

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Script is the writing system of a token or a whole message.
type Script string

// Scripts. ScriptNone means the text has no letters at all (empty, digits,
// emoji only).
const (
	ScriptLatin      Script = "latin"
	ScriptDevanagari Script = "devanagari"
	ScriptTamil      Script = "tamil"
	ScriptMixed      Script = "mixed"
	ScriptNone       Script = "none"
)

// Token is one word of a normalized message.
//
// A word is a maximal run of letters, combining marks (Mn/Mc: Devanagari and
// Tamil vowel signs, virama, nukta) and digits. Go's regexp \b and \w are
// ASCII-only, so all Indic matching in this package works on these tokens,
// never on regexps.
type Token struct {
	Text   string // as written (after Normalize), original case
	Norm   string // match key: lowercased Latin, folded Devanagari
	Sq     string // Latin only: Norm with repeated letters squeezed ("haaan" → "han"); "" otherwise
	Start  int    // byte offset of Text in the normalized string
	End    int    // byte offset just past Text
	Script Script // script of the first letter (ScriptNone for pure numbers)
	Number bool   // all ASCII digits
	Sent   int    // sentence index (split on . ! ? । ॥ newline)
	Clause int    // clause index (sentence breaks plus , ; :)
}

const (
	zwnj = '\u200C'
	zwj  = '\u200D'
)

// Normalize returns text in NFC with Devanagari (०-९) and Tamil (௦-௯) digits
// converted to ASCII, zero-width spaces and soft hyphens removed, typographic
// apostrophes mapped to ' and all Unicode spaces mapped to ' '.
//
// NFC matters because mobile keyboards emit different code-point sequences for
// the same Hindi or Tamil word; lexicons are stored NFC as well.
func Normalize(s string) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "�")
	}
	s = norm.NFC.String(s)
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r >= 0x0966 && r <= 0x096F: // Devanagari digits
			b.WriteByte(byte('0' + r - 0x0966))
		case r >= 0x0BE6 && r <= 0x0BEF: // Tamil digits
			b.WriteByte(byte('0' + r - 0x0BE6))
		case r == '\u200B' || r == '\uFEFF' || r == '\u00AD' || r == '\u2060':
			// zero-width space, BOM, soft hyphen, word joiner
		case r == '\u2019' || r == '\u2018' || r == '\u02BC' || r == '`':
			b.WriteByte('\'')
		case r == '\t' || r == '\r':
			b.WriteByte(' ')
		case r != '\n' && unicode.IsSpace(r):
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsDigit(r) || r == zwj || r == zwnj
}

func runeScript(r rune) Script {
	switch {
	case unicode.Is(unicode.Devanagari, r):
		return ScriptDevanagari
	case unicode.Is(unicode.Tamil, r):
		return ScriptTamil
	case unicode.Is(unicode.Latin, r):
		return ScriptLatin
	}
	return ScriptNone
}

// sentenceAbbrev are words after which a '.' does not end a sentence.
var sentenceAbbrev = map[string]bool{
	"opp": true, "nr": true, "no": true, "h": true, "st": true, "rd": true,
	"apt": true, "bldg": true, "dr": true, "mr": true, "mrs": true, "ms": true,
	"sr": true, "flr": true, "hno": true, "vs": true, "ph": true,
}

// isSentenceDot reports whether the '.' at byte i of s ends a sentence: it is
// followed by space/end, is not between digits, and does not follow a common
// address abbreviation ("opp.", "no.", "nr.").
func isSentenceDot(s string, i int) bool {
	if i+1 < len(s) {
		next := s[i+1]
		if next != ' ' && next != '\n' && next != '.' && next != '"' && next != ')' {
			return false
		}
	}
	// previous word
	j := i
	for j > 0 {
		r, sz := utf8.DecodeLastRuneInString(s[:j])
		if !isWordRune(r) {
			break
		}
		j -= sz
	}
	w := strings.ToLower(s[j:i])
	return !sentenceAbbrev[w]
}

// Tokenize splits a Normalize()d string into tokens. It never allocates more
// than one Token per word and runs in linear time.
func Tokenize(s string) []Token {
	toks := make([]Token, 0, len(s)/4+1)
	sent, clause := 0, 0
	i := 0
	for i < len(s) {
		r, sz := utf8.DecodeRuneInString(s[i:])
		if !isWordRune(r) || r == zwj || r == zwnj {
			switch r {
			case '!', '?', '।', '॥', '\n':
				sent++
				clause++
			case '.':
				if isSentenceDot(s, i) {
					sent++
					clause++
				}
			case ',', ';', ':', '،':
				clause++
			}
			i += sz
			continue
		}
		start := i
		var prevLetter bool
		for i < len(s) {
			r, sz = utf8.DecodeRuneInString(s[i:])
			if isWordRune(r) {
				prevLetter = unicode.IsLetter(r) || unicode.IsMark(r)
				i += sz
				continue
			}
			// apostrophe inside a Latin word: don't, it's
			if r == '\'' && prevLetter && i+sz < len(s) {
				nr, _ := utf8.DecodeRuneInString(s[i+sz:])
				if unicode.IsLetter(nr) {
					i += sz
					continue
				}
			}
			break
		}
		text := s[start:i]
		t := Token{Text: text, Start: start, End: i, Sent: sent, Clause: clause}
		t.Script, t.Number = tokenScript(text)
		t.Norm = foldToken(text, t.Script)
		if t.Script == ScriptLatin {
			if sq := squeeze(t.Norm); utf8.RuneCountInString(sq) >= 3 {
				t.Sq = sq
			}
		}
		toks = append(toks, t)
	}
	return toks
}

func tokenScript(text string) (Script, bool) {
	number := true
	sc := ScriptNone
	for _, r := range text {
		if r < '0' || r > '9' {
			number = false
		}
		if sc == ScriptNone && unicode.IsLetter(r) {
			sc = runeScript(r)
			if sc == ScriptNone {
				sc = ScriptLatin // other alphabets are treated like Roman text
			}
		}
	}
	return sc, number
}

// foldToken builds the match key for a token:
//   - Latin: lowercase, apostrophes dropped ("Don't" → "dont").
//   - Devanagari: nukta removed (फ़ → फ), chandrabindu → anusvara (हाँ → हां),
//     candra vowels folded (ऑ → ओ, ॉ → ो), ZWJ/ZWNJ dropped.
//   - Tamil: ZWJ/ZWNJ dropped (NFC already composes split vowel signs).
func foldToken(text string, sc Script) string {
	var b strings.Builder
	b.Grow(len(text))
	for _, r := range text {
		switch r {
		case zwj, zwnj, '\'':
			continue
		case '़': // nukta
			continue
		case 'ँ': // chandrabindu
			r = 'ं'
		case 'ॉ': // candra o sign
			r = 'ो'
		case 'ॅ': // candra e sign
			r = 'े'
		case 'ऑ': // candra O
			r = 'ओ'
		case 'ऍ': // candra E
			r = 'ए'
		}
		if r < unicode.MaxASCII || unicode.Is(unicode.Latin, r) {
			r = unicode.ToLower(r)
		}
		b.WriteRune(r)
	}
	return b.String()
}

// squeeze collapses runs of the same rune: "haaan" → "han", "plsss" → "pls".
func squeeze(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	var prev rune = -1
	for _, r := range s {
		if r == prev {
			continue
		}
		prev = r
		b.WriteRune(r)
	}
	return b.String()
}

// Analyze normalizes text and tokenizes it.
func Analyze(text string) (string, []Token) {
	n := Normalize(text)
	return n, Tokenize(n)
}
