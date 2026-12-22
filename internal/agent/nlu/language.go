package nlu

import (
	"fmt"
	"math"
	"unicode"
)

// Detect returns the language and script of text.
//
// Script comes from the share of Devanagari, Tamil and Latin letters. Any
// Indic word decides the language (a Tamil sentence that carries an English
// address such as "C-24, Lake Garden Extension, Hanuman temple அருகில்" is ta,
// with Script mixed). Roman text is classified en / hinglish / tanglish with
// weighted marker lexicons (lexicons/*.yaml "markers"); its Confidence is the
// share of the winner over the other Romanised language, or, for English, how
// much of it is more than loanwords (LoanwordsOnly).
//
// Messages with no language evidence ("STOP", "ok", "👍", "411021", "Yes,
// correct") or with as much Tamil as Hindi return LangUnknown: the caller
// keeps the previous language.
func Detect(text string) Language {
	n, toks := Analyze(text)
	lang, _ := defaultLexicon.detect(n, toks)
	return lang
}

func (lx *lexicon) detect(normalized string, toks []Token) (Language, string) {
	var dev, tam, lat float64
	for _, r := range normalized {
		if !unicode.IsLetter(r) {
			continue
		}
		switch runeScript(r) {
		case ScriptDevanagari:
			dev++
		case ScriptTamil:
			tam++
		default:
			lat++
		}
	}
	total := dev + tam + lat
	if total == 0 {
		return Language{Code: LangUnknown, Script: ScriptNone}, "lang: no letters"
	}
	var script Script
	switch {
	case dev/total >= 0.8:
		script = ScriptDevanagari
	case tam/total >= 0.8:
		script = ScriptTamil
	case lat/total >= 0.8:
		script = ScriptLatin
	default:
		script = ScriptMixed
	}

	// Any Indic word decides the language.
	var devWords, tamWords int
	for i := range toks {
		switch toks[i].Script {
		case ScriptDevanagari:
			devWords++
		case ScriptTamil:
			tamWords++
		}
	}
	if devWords+tamWords > 0 {
		if script == ScriptLatin {
			script = ScriptMixed // Indic words inside a mostly-Roman message
		}
		indic := dev + tam
		if tam > dev || (tam == dev && tamWords >= devWords) {
			return Language{Code: LangTamil, Script: script, Confidence: round2(math.Max(0.6, tam/indic))},
				fmt.Sprintf("lang: ta by script (tamil letters %.0f/%.0f)", tam, total)
		}
		return Language{Code: LangHindi, Script: script, Confidence: round2(math.Max(0.6, dev/indic))},
			fmt.Sprintf("lang: hi by script (devanagari letters %.0f/%.0f)", dev, total)
	}

	// Roman text: weighted markers. English words that Tamil and Hindi speakers
	// use too ("evening delivery") are counted apart: they say little about
	// the language.
	var en, loan, hg, tg float64
	var strongHg, strongTg bool
	latinWords := 0
	for i := range toks {
		t := &toks[i]
		if t.Script != ScriptLatin {
			continue
		}
		latinWords++
		// A word that is a marker as written counts only for the languages
		// it is written in: "anna" (Tanglish) must not also count as Hinglish
		// "aana" because both squeeze to "ana".
		e, h, g := lx.exactMarker(LangEnglish, t), lx.exactMarker(LangHinglish, t), lx.exactMarker(LangTanglish, t)
		if e+h+g == 0 {
			e, h, g = lx.markerWeight(LangEnglish, t), lx.markerWeight(LangHinglish, t), lx.markerWeight(LangTanglish, t)
		}
		if lx.inSet(tsLoanword, t) {
			loan += e
		} else {
			en += e
		}
		hg += h
		tg += g
		strongHg = strongHg || h >= strongMarker
		strongTg = strongTg || g >= strongMarker
	}
	sum := en + loan + hg + tg
	trace := fmt.Sprintf("lang markers en=%.1f loanwords=%.1f hinglish=%.1f tanglish=%.1f", en, loan, hg, tg)
	switch {
	case sum == 0 && latinWords >= 3:
		return Language{Code: LangEnglish, Script: script, Confidence: 0.4}, trace + " → en (default)"
	case hg == tg && (strongHg || strongTg) && hg >= en:
		// As much Tamil as Hindi: a guess could answer a Tamil speaker in
		// Hindi or the other way round, so the message decides nothing.
		return Language{Code: LangUnknown, Script: script}, trace + " → unknown (hinglish or tanglish)"
	case strongTg && tg > hg && tg >= en:
		return Language{Code: LangTanglish, Script: script, Confidence: round2(tg / (tg + hg))}, trace + " → tanglish"
	case strongHg && hg > tg && hg >= en, hg > tg && en+loan == 0 && hg >= strongMarker:
		// one weak particle ("ka", "se", "do") is not Hinglish evidence on
		// its own: "Thiru Vi Ka park" is a place name
		return Language{Code: LangHinglish, Script: script, Confidence: round2(hg / (hg + tg))}, trace + " → hinglish"
	case en > 0:
		return Language{Code: LangEnglish, Script: script, Confidence: round2(math.Max(LoanwordsOnly+0.1, (en+loan)/sum))}, trace + " → en"
	case loan > 0:
		return Language{Code: LangEnglish, Script: script, Confidence: LoanwordsOnly}, trace + " → en (loanwords only)"
	}
	return Language{Code: LangUnknown, Script: script}, trace + " → unknown"
}

// strongMarker is the weight from which one word is evidence of Hinglish or
// Tanglish by itself. Lighter words (particles; "anna" and "appa", which are
// also names and places) only support a strong one.
const strongMarker = 2

// LoanwordsOnly is the Confidence of a Roman-script message that reads as
// English only because of words people also use when they write Tamil or
// Hindi ("tomorrow evening", "online payment"): it does not show that the
// customer changed to English.
const LoanwordsOnly = 0.5

func (lx *lexicon) exactMarker(code LangCode, t *Token) float64 {
	return lx.markers[code][t.Norm]
}

func (lx *lexicon) markerWeight(code LangCode, t *Token) float64 {
	if w, ok := lx.markers[code][t.Norm]; ok {
		return w
	}
	if t.Sq != "" {
		if w, ok := lx.markersSq[code][t.Sq]; ok {
			return w
		}
	}
	return 0
}

func round2(x float64) float64 { return math.Round(x*100) / 100 }
