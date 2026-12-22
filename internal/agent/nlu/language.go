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
// address such as "B-17, Green Park Extension, Hanuman temple அருகில்" is ta,
// with Script mixed). Roman text is classified en / hinglish / tanglish with
// weighted marker lexicons (lexicons/*.yaml "markers").
//
// Messages with no language evidence ("STOP", "ok", "👍", "411021", "Yes,
// correct") return LangUnknown: the caller keeps the previous language.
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
	script := ScriptLatin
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

	// Roman text: weighted markers.
	var en, hg, tg float64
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
		en += e
		hg += h
		tg += g
	}
	sum := en + hg + tg
	trace := fmt.Sprintf("lang markers en=%.1f hinglish=%.1f tanglish=%.1f", en, hg, tg)
	switch {
	case sum == 0 && latinWords >= 3:
		return Language{Code: LangEnglish, Script: script, Confidence: 0.4}, trace + " → en (default)"
	case sum == 0:
		return Language{Code: LangUnknown, Script: script}, trace + " → unknown"
	case tg > hg && tg >= 2 && tg >= 0.5*en:
		return Language{Code: LangTanglish, Script: script, Confidence: round2(tg / sum)}, trace + " → tanglish"
	case tg > 0 && tg >= hg && tg >= 0.5*en:
		// As much Tamil as Hindi evidence: never reply in Hinglish to a
		// Tamil speaker (Tanglish replies are English).
		return Language{Code: LangTanglish, Script: script, Confidence: round2(tg / sum)}, trace + " → tanglish (tie with hinglish)"
	case hg > tg && hg >= 2 && hg >= 0.5*en, hg > tg && en == 0 && hg >= 1.5:
		// one weak particle ("ka", "se", "do") is not Hinglish evidence on
		// its own: "Thiru Vi Ka park" is a place name
		return Language{Code: LangHinglish, Script: script, Confidence: round2(hg / sum)}, trace + " → hinglish"
	case en > 0:
		return Language{Code: LangEnglish, Script: script, Confidence: round2(en / sum)}, trace + " → en"
	case tg > 0:
		return Language{Code: LangTanglish, Script: script, Confidence: round2(tg / sum)}, trace + " → tanglish"
	}
	return Language{Code: LangUnknown, Script: script}, trace + " → unknown"
}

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
