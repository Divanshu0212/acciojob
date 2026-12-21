package nlu

import (
	"embed"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

//go:embed lexicons/*.yaml
var lexiconFS embed.FS

// lexiconFile is the on-disk shape of lexicons/*.yaml.
//
// Phrase syntax (all sections): words separated by spaces, matched as a token
// sequence on normalized tokens. A word ending in '*' is a prefix match
// ("ஆன்லைன*" matches ஆன்லைனில்). A lone '*' matches 0–2 arbitrary tokens
// within the same sentence ("order * nahi kiya"). Matching is greedy,
// left-to-right, longest phrase first, so "day after tomorrow" wins over
// "tomorrow" and "நாளை மறுநாள்" over "நாளை".
type lexiconFile struct {
	Language string              `yaml:"language"`
	Markers  map[string][]string `yaml:"markers"`  // weight → words (language detection, Roman text)
	Dates    map[string][]string `yaml:"dates"`    // day offset → phrases
	Weekdays map[string][]string `yaml:"weekdays"` // monday..sunday → phrases
	Slots    map[string][]string `yaml:"slots"`    // morning|afternoon|evening|unsupported → phrases
	Phrases  map[string][]string `yaml:"phrases"`  // intent category → phrases
	Address  map[string][]string `yaml:"address"`  // address cue category → phrases
	Tokens   map[string][]string `yaml:"tokens"`   // single-word sets
	Cities   map[string][]string `yaml:"cities"`   // canonical city → aliases
}

// Phrase categories (YAML "phrases:" section) scanned in the intent pass.
const (
	catYes        = "yes"
	catNo         = "no"
	catStop       = "stop"
	catAbuse      = "abuse"
	catDiscount   = "discount"
	catNotOrdered = "not_ordered"
	catDontWant   = "dont_want"
	catWantIt     = "want_it"
	catPayOnline  = "pay_online"
	catCashLater  = "cash_later"
	catHuman      = "human"
	catGhost      = "ghost"
	catOffTopic   = "off_topic"
	catInjection  = "injection"
	catNeutral    = "neutral" // consumes tokens that would otherwise mislead ("cash nahi tha")
	catApology    = "apology"
)

// Address cue categories (YAML "address:" section).
const (
	catLandmarkPre   = "landmark_pre"
	catLandmarkPost  = "landmark_post"
	catPincodeCue    = "pincode_cue"
	catAddressFiller = "address_filler"
	catAddressPrefix = "address_prefix"
)

// Token-set categories (YAML "tokens:" section).
const (
	tsStopFiller  = "stop_filler"
	tsQuestion    = "question"
	tsDelivery    = "delivery"
	tsPast        = "past"
	tsDaysUnit    = "days_unit"
	tsDaysPre     = "days_pre"
	tsDaysPost    = "days_post"
	tsAddressWord = "address_word"
	tsNoise       = "noise" // courtesy and filler words dropped from address parts
	tsPinWord     = "pin_word"
)

const (
	catDate    = "date"
	catWeekday = "weekday"
	catSlot    = "slot"
	catCity    = "city"
)

var phraseCats = setOf(catYes, catNo, catStop, catAbuse, catDiscount, catNotOrdered, catDontWant,
	catWantIt, catPayOnline, catCashLater, catHuman, catGhost, catOffTopic, catInjection, catNeutral, catApology)

var addressCats = setOf(catLandmarkPre, catLandmarkPost, catPincodeCue, catAddressFiller, catAddressPrefix)

var tokenSetCats = setOf(tsStopFiller, tsQuestion, tsDelivery, tsPast, tsDaysUnit, tsDaysPre, tsDaysPost,
	tsAddressWord, tsNoise, tsPinWord)

// intentPassCats are scanned together in one greedy pass, so the longest
// phrase across all of them wins ("nahi chahiye" beats "chahiye", "stop
// wasting my time" beats "stop", "address galat hai" swallows "galat").
var intentPassCats = func() map[string]bool {
	m := setOf(catAddressFiller)
	for k := range phraseCats {
		m[k] = true
	}
	return m
}()

var weekdayNames = map[string]int{
	"sunday": 0, "monday": 1, "tuesday": 2, "wednesday": 3, "thursday": 4, "friday": 5, "saturday": 6,
}

var slotNames = setOf(SlotMorning, SlotAfternoon, SlotEvening, SlotUnsupported)

func setOf(xs ...string) map[string]bool {
	m := make(map[string]bool, len(xs))
	for _, x := range xs {
		m[x] = true
	}
	return m
}

type patTok struct {
	norm   string
	sq     string
	prefix bool
	gap    bool
}

type phrase struct {
	cat, value, lang, raw string
	toks                  []patTok
}

type match struct {
	cat, value, lang, raw string
	start, end            int // token indexes, end exclusive
}

type lexicon struct {
	byNorm      map[string][]*phrase
	bySq        map[string][]*phrase
	prefixFirst []*phrase
	markers     map[LangCode]map[string]float64 // folded word → weight
	markersSq   map[LangCode]map[string]float64 // squeezed word → weight
	tokenSets   map[string]map[string]bool
	phrases     int
}

var defaultLexicon = mustLoadLexicon()

func mustLoadLexicon() *lexicon {
	lx, err := loadLexicon(lexiconFS)
	if err != nil {
		panic("nlu: " + err.Error())
	}
	return lx
}

func loadLexicon(fsys fs.FS) (*lexicon, error) {
	lx := &lexicon{
		byNorm:    map[string][]*phrase{},
		bySq:      map[string][]*phrase{},
		markers:   map[LangCode]map[string]float64{},
		markersSq: map[LangCode]map[string]float64{},
		tokenSets: map[string]map[string]bool{},
	}
	for c := range tokenSetCats {
		lx.tokenSets[c] = map[string]bool{}
	}
	files, err := fs.Glob(fsys, "lexicons/*.yaml")
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	if len(files) == 0 {
		return nil, fmt.Errorf("no lexicon files")
	}
	for _, f := range files {
		b, err := fs.ReadFile(fsys, f)
		if err != nil {
			return nil, err
		}
		var lf lexiconFile
		if err := yaml.Unmarshal(b, &lf); err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		if err := lx.addFile(&lf); err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
	}
	return lx, nil
}

func (lx *lexicon) addFile(lf *lexiconFile) error {
	lang := lf.Language
	if lang == "" {
		return fmt.Errorf("missing language")
	}
	for w, words := range lf.Markers {
		weight, err := strconv.ParseFloat(w, 64)
		if err != nil {
			return fmt.Errorf("marker weight %q: %w", w, err)
		}
		code := LangCode(lang)
		if lx.markers[code] == nil {
			lx.markers[code] = map[string]float64{}
			lx.markersSq[code] = map[string]float64{}
		}
		for _, word := range words {
			_, toks := Analyze(word)
			if len(toks) != 1 {
				return fmt.Errorf("marker %q must be one word", word)
			}
			lx.markers[code][toks[0].Norm] = weight
			if toks[0].Sq != "" {
				lx.markersSq[code][toks[0].Sq] = weight
			}
		}
	}
	for off, ps := range lf.Dates {
		if _, err := strconv.Atoi(off); err != nil {
			return fmt.Errorf("date offset %q: %w", off, err)
		}
		if err := lx.addPhrases(catDate, off, lang, ps); err != nil {
			return err
		}
	}
	for wd, ps := range lf.Weekdays {
		if _, ok := weekdayNames[wd]; !ok {
			return fmt.Errorf("unknown weekday %q", wd)
		}
		if err := lx.addPhrases(catWeekday, wd, lang, ps); err != nil {
			return err
		}
	}
	for s, ps := range lf.Slots {
		if !slotNames[s] {
			return fmt.Errorf("unknown slot %q", s)
		}
		if err := lx.addPhrases(catSlot, s, lang, ps); err != nil {
			return err
		}
	}
	for c, ps := range lf.Phrases {
		if !phraseCats[c] {
			return fmt.Errorf("unknown phrase category %q", c)
		}
		if err := lx.addPhrases(c, "", lang, ps); err != nil {
			return err
		}
	}
	for c, ps := range lf.Address {
		if !addressCats[c] {
			return fmt.Errorf("unknown address category %q", c)
		}
		if err := lx.addPhrases(c, "", lang, ps); err != nil {
			return err
		}
	}
	for c, words := range lf.Tokens {
		if !tokenSetCats[c] {
			return fmt.Errorf("unknown token set %q", c)
		}
		for _, w := range words {
			_, toks := Analyze(w)
			if len(toks) != 1 {
				return fmt.Errorf("token set %s: %q must be one word", c, w)
			}
			lx.tokenSets[c][toks[0].Norm] = true
		}
	}
	for city, aliases := range lf.Cities {
		if err := lx.addPhrases(catCity, city, lang, append([]string{city}, aliases...)); err != nil {
			return err
		}
	}
	return nil
}

func (lx *lexicon) addPhrases(cat, value, lang string, ps []string) error {
	for _, raw := range ps {
		p, err := compilePhrase(raw)
		if err != nil {
			return fmt.Errorf("%s %q: %w", cat, raw, err)
		}
		ph := &phrase{cat: cat, value: value, lang: lang, raw: raw, toks: p}
		first := p[0]
		switch {
		case first.prefix:
			lx.prefixFirst = append(lx.prefixFirst, ph)
		default:
			lx.byNorm[first.norm] = append(lx.byNorm[first.norm], ph)
			if first.sq != "" {
				lx.bySq[first.sq] = append(lx.bySq[first.sq], ph)
			}
		}
		lx.phrases++
	}
	return nil
}

func compilePhrase(raw string) ([]patTok, error) {
	var out []patTok
	for _, piece := range strings.Fields(raw) {
		if piece == "*" {
			out = append(out, patTok{gap: true})
			continue
		}
		prefix := strings.HasSuffix(piece, "*")
		piece = strings.TrimSuffix(piece, "*")
		_, toks := Analyze(piece)
		if len(toks) == 0 {
			return nil, fmt.Errorf("piece %q has no word characters", piece)
		}
		if prefix && len(toks) != 1 {
			return nil, fmt.Errorf("prefix piece %q must be one word", piece)
		}
		for _, t := range toks {
			pt := patTok{norm: t.Norm, prefix: prefix}
			if !prefix {
				pt.sq = t.Sq
			}
			out = append(out, pt)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("empty phrase")
	}
	if out[0].gap || out[len(out)-1].gap {
		return nil, fmt.Errorf("phrase may not start or end with a gap")
	}
	if out[0].prefix && utf8.RuneCountInString(out[0].norm) < 2 {
		return nil, fmt.Errorf("prefix too short")
	}
	return out, nil
}

func (pt patTok) matches(t *Token) bool {
	if pt.prefix {
		return strings.HasPrefix(t.Norm, pt.norm)
	}
	return t.Norm == pt.norm || (pt.sq != "" && t.Sq == pt.sq)
}

// matchAt returns the exclusive end index of the longest match of p starting
// at toks[i], or -1. Matches never cross a sentence boundary.
func matchAt(p []patTok, toks []Token, i, sent int) int {
	if len(p) == 0 {
		return i
	}
	pt := p[0]
	if pt.gap {
		best := -1
		for k := 0; k <= 2; k++ {
			if k > 0 && (i+k-1 >= len(toks) || toks[i+k-1].Sent != sent) {
				break
			}
			if e := matchAt(p[1:], toks, i+k, sent); e > best {
				best = e
			}
		}
		return best
	}
	if i >= len(toks) || toks[i].Sent != sent || !pt.matches(&toks[i]) {
		return -1
	}
	return matchAt(p[1:], toks, i+1, sent)
}

// scan finds non-overlapping matches of phrases whose category is in allow,
// greedy left to right, longest first. When several phrases tie for the
// longest span, all of them are reported (e.g. "வேண்டாம்" is both no and
// dont_want), deduplicated by category and value.
func (lx *lexicon) scan(toks []Token, allow map[string]bool) []match {
	var out []match
	var best []*phrase
	for i := 0; i < len(toks); {
		bestEnd := -1
		best = best[:0]
		consider := func(ph *phrase) {
			if !allow[ph.cat] {
				return
			}
			e := matchAt(ph.toks, toks, i, toks[i].Sent)
			if e <= i {
				return
			}
			if e > bestEnd {
				bestEnd = e
				best = append(best[:0], ph)
			} else if e == bestEnd {
				best = append(best, ph)
			}
		}
		t := &toks[i]
		for _, ph := range lx.byNorm[t.Norm] {
			consider(ph)
		}
		if t.Sq != "" {
			for _, ph := range lx.bySq[t.Sq] {
				consider(ph)
			}
		}
		for _, ph := range lx.prefixFirst {
			consider(ph)
		}
		if bestEnd <= i {
			i++
			continue
		}
		for _, ph := range best {
			dup := false
			for k := len(out) - 1; k >= 0 && out[k].start == i; k-- {
				if out[k].cat == ph.cat && out[k].value == ph.value {
					dup = true
					break
				}
			}
			if !dup {
				out = append(out, match{cat: ph.cat, value: ph.value, lang: ph.lang, raw: ph.raw, start: i, end: bestEnd})
			}
		}
		i = bestEnd
	}
	return out
}

func (lx *lexicon) inSet(set string, t *Token) bool {
	return lx.tokenSets[set][t.Norm]
}
