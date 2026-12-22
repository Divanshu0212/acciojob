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
	Numbers  map[string][]string `yaml:"numbers"`  // small number → number words ("three", "teen", "மூணு")
	// Normalize maps a canonical spelling (one or more words) to SMS /
	// Romanized variants (one Latin word each): see lexicons/normalize.yaml.
	Normalize map[string][]string `yaml:"normalize"`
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
	// catGhostVisit: the part of "ghost" that says nobody came (not just
	// that nobody called). Scanned on its own by SaysNobodyCame.
	catGhostVisit = "ghost_visit"
	catOffTopic   = "off_topic"
	catInjection  = "injection"
	catNeutral    = "neutral" // consumes tokens that would otherwise mislead ("cash nahi tha")
	catApology    = "apology"
	// catRefuseEvent is the refusal described as an event ("refused",
	// "mana kar diya", "மறுத்துட்டாங்க"); see rules.go for when it is not
	// a refusal intent.
	catRefuseEvent = "refuse_event"
	catMistake     = "mistake" // "by mistake", "galti se", "தப்பா"
	// catChangeMind: "changed my mind", "actually", "mann badal gaya": a
	// want/refuse stance before it is superseded by one after it.
	catChangeMind = "change_mind"
	// Opt-out building blocks (scanned separately from the intent pass):
	// a stop-type verb plus a message noun in one sentence, or a negative
	// imperative of a send/contact verb next to a message noun.
	catOptStop = "optout_stop"
	catOptNeg  = "optout_neg"
	catOptNoun = "optout_noun"
	// catOptUnwanted: "don't want", "nahi chahiye", "வேண்டாம்". An opt-out
	// only when a message noun is what is not wanted.
	catOptUnwanted = "optout_unwanted"
	// catOptStrong: an explicit opt-out request ("unsubscribe", "remove me
	// from your list", "मेरा नंबर हटा दो"): an opt-out wherever it appears.
	catOptStrong = "optout_strong"
	// catAgree: "works for me", "no issues", "बढ़िया": a yes only as the whole
	// answer to a read-back (agree.go), so it is scanned on its own too.
	catAgree = "agree"
	// catSameAddress: "same address", a yes only when the pending question
	// offers the address on the order (Context.AddressOnOrder).
	catSameAddress = "same_address"
)

// dateLatest is the "dates:" key for "the last day you can do" (DateExpr.Latest).
const dateLatest = "latest"

// Address cue categories (YAML "address:" section).
const (
	catLandmarkPre   = "landmark_pre"
	catLandmarkPost  = "landmark_post"
	catLandmarkEnd   = "landmark_end" // a cue that names a landmark only at the end of a fragment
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
	tsNegPre      = "neg_pre"      // negator that scopes forward: "not tomorrow"
	tsNegPost     = "neg_post"     // negator that scopes backward: "kal nahi", "நாளை இல்லை"
	tsNegStrict   = "neg_strict"   // negator only when directly after the word: "kal na"
	tsNegCondPre  = "neg_cond_pre" // "if not tomorrow": the negation is a condition
	tsNegCondPost = "neg_cond_post"
	tsOrElse      = "or_else"      // "or", "warna": what follows is the threat side of a demand
	tsNegRunGlue  = "neg_run_glue" // words that keep a negated date+slot run together ("shaam ko")
	tsDaysUnitIn  = "days_unit_in" // "நாள்ல": a day unit that already means "in N days"
	tsAgreeFiller = "agree_filler" // small words around an agreement ("that", "for me", "bhai")
	tsDwelling    = "dwelling"     // address words that name no place without a number
	tsNotPlace    = "not_place"    // words of a sentence about a place, not of its name
	tsLoanword    = "loanword"     // English words used in Tanglish and Hinglish too (language.go)
)

const (
	catDate    = "date"
	catWeekday = "weekday"
	catSlot    = "slot"
	catCity    = "city"
)

var phraseCats = setOf(catYes, catNo, catStop, catAbuse, catDiscount, catNotOrdered, catDontWant,
	catWantIt, catPayOnline, catCashLater, catHuman, catGhost, catOffTopic, catInjection, catNeutral, catApology,
	catRefuseEvent, catMistake, catChangeMind, catOptStop, catOptNeg, catOptNoun, catOptUnwanted, catOptStrong, catGhostVisit, catAgree, catSameAddress)

// optOutCats are scanned on their own (they must not consume tokens of the
// intent pass: "stop" is both an exact STOP word and an opt-out verb).
var optOutCats = setOf(catOptStop, catOptNeg, catOptNoun, catOptUnwanted, catOptStrong)

// agreeCats are scanned together to see whether a message is all agreement.
var agreeCats = setOf(catAgree, catYes)

// addressAgreeCats: the same, when "same address" is agreement too.
var addressAgreeCats = setOf(catAgree, catYes, catSameAddress)

var addressCats = setOf(catLandmarkPre, catLandmarkPost, catLandmarkEnd, catPincodeCue, catAddressFiller, catAddressPrefix)

var tokenSetCats = setOf(tsStopFiller, tsQuestion, tsDelivery, tsPast, tsDaysUnit, tsDaysPre, tsDaysPost,
	tsAddressWord, tsNoise, tsPinWord, tsNegPre, tsNegPost, tsNegStrict, tsNegCondPre, tsNegCondPost, tsNegRunGlue,
	tsDaysUnitIn, tsLoanword, tsAgreeFiller, tsNotPlace, tsDwelling, tsOrElse)

// intentPassCats are scanned together in one greedy pass, so the longest
// phrase across all of them wins ("nahi chahiye" beats "chahiye", "stop
// wasting my time" beats "stop", "address galat hai" swallows "galat").
var intentPassCats = func() map[string]bool {
	m := setOf(catAddressFiller)
	for k := range phraseCats {
		if !optOutCats[k] && k != catGhostVisit && k != catAgree && k != catSameAddress {
			m[k] = true
		}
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
	// normMap: folded Latin variant → canonical folded words.
	normMap map[string][]string
	// numberWords: folded number word → value ("teen" → 3, "மூணு" → 3).
	numberWords map[string]int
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
		byNorm:      map[string][]*phrase{},
		bySq:        map[string][]*phrase{},
		markers:     map[LangCode]map[string]float64{},
		markersSq:   map[LangCode]map[string]float64{},
		tokenSets:   map[string]map[string]bool{},
		numberWords: map[string]int{},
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
	parsed := make([]lexiconFile, len(files))
	for i, f := range files {
		b, err := fs.ReadFile(fsys, f)
		if err != nil {
			return nil, err
		}
		if err := yaml.Unmarshal(b, &parsed[i]); err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
	}
	// Normalization first: phrases and token sets are registered in both
	// their written and their normalized spelling.
	lx.normMap = map[string][]string{}
	for i := range parsed {
		if err := lx.addNormalize(parsed[i].Normalize); err != nil {
			return nil, fmt.Errorf("%s: %w", files[i], err)
		}
	}
	if err := lx.checkNormalize(); err != nil {
		return nil, err
	}
	for i := range parsed {
		if err := lx.addFile(&parsed[i]); err != nil {
			return nil, fmt.Errorf("%s: %w", files[i], err)
		}
	}
	return lx, nil
}

func (lx *lexicon) addNormalize(m map[string][]string) error {
	for canon, variants := range m {
		_, ctoks := Analyze(canon)
		if len(ctoks) == 0 {
			return fmt.Errorf("normalize: empty canonical %q", canon)
		}
		cw := make([]string, len(ctoks))
		for i, t := range ctoks {
			if t.Script != ScriptLatin {
				return fmt.Errorf("normalize: canonical %q must be Latin", canon)
			}
			cw[i] = t.Norm
		}
		for _, v := range variants {
			_, vt := Analyze(v)
			if len(vt) != 1 || vt[0].Script != ScriptLatin {
				return fmt.Errorf("normalize: variant %q must be one Latin word", v)
			}
			key := vt[0].Norm
			if prev, ok := lx.normMap[key]; ok && strings.Join(prev, " ") != strings.Join(cw, " ") {
				return fmt.Errorf("normalize: variant %q maps to both %q and %q", v, strings.Join(prev, " "), canon)
			}
			lx.normMap[key] = cw
		}
	}
	return nil
}

// checkNormalize rejects chains: a canonical word may not itself be a variant.
func (lx *lexicon) checkNormalize() error {
	for v, cw := range lx.normMap {
		for _, w := range cw {
			if _, ok := lx.normMap[w]; ok {
				return fmt.Errorf("normalize: %q → %q, but %q is itself a variant", v, strings.Join(cw, " "), w)
			}
		}
	}
	return nil
}

// normWord returns the canonical words for a folded Latin word, or nil.
func (lx *lexicon) normWord(norm string) []string {
	if cw, ok := lx.normMap[norm]; ok {
		return cw
	}
	if utf8.RuneCountInString(norm) >= 3 {
		if sq := squeeze(norm); sq != norm {
			if cw, ok := lx.normMap[sq]; ok {
				return cw
			}
		}
	}
	return nil
}

// normalizeTokens rewrites SMS / Romanized variants ("tmrw", "nhi", "chaiye")
// to their canonical spelling. Only Norm/Sq change; Text, offsets, sentence
// and clause indexes are kept. A multi-word canonical ("dayafter" → "day
// after") yields extra tokens with the same offsets and an empty Text.
// origin[i] is the index in toks of the word normalized token i came from;
// fixed[i] reports that its spelling was rewritten.
func (lx *lexicon) normalizeTokens(toks []Token) (out []Token, origin []int, fixed []bool) {
	out = make([]Token, 0, len(toks)+2)
	origin = make([]int, 0, len(toks)+2)
	fixed = make([]bool, 0, len(toks)+2)
	for i := range toks {
		t := toks[i]
		var cw []string
		if t.Script == ScriptLatin && !t.Number {
			cw = lx.normWord(t.Norm)
		}
		if cw == nil {
			out, origin, fixed = append(out, t), append(origin, i), append(fixed, false)
			continue
		}
		for k, w := range cw {
			nt := t
			if k > 0 {
				nt.Text = ""
			}
			nt.Norm = w
			nt.Sq = ""
			if sq := squeeze(w); utf8.RuneCountInString(sq) >= 3 {
				nt.Sq = sq
			}
			out, origin, fixed = append(out, nt), append(origin, i), append(fixed, true)
		}
	}
	return out, origin, fixed
}

// matchesAsWritten reports whether raw[start:end] (the words as written,
// before spelling normalization) is itself a lexicon phrase of cat/value.
func (lx *lexicon) matchesAsWritten(raw []Token, start, end int, cat, value string) bool {
	if start < 0 || end > len(raw) || start >= end {
		return false
	}
	t := &raw[start]
	ok := func(ph *phrase) bool {
		return ph.cat == cat && ph.value == value && matchAt(ph.toks, raw, start, t.Sent) == end
	}
	for _, ph := range lx.byNorm[t.Norm] {
		if ok(ph) {
			return true
		}
	}
	if t.Sq != "" {
		for _, ph := range lx.bySq[t.Sq] {
			if ok(ph) {
				return true
			}
		}
	}
	for _, ph := range lx.prefixFirst {
		if ok(ph) {
			return true
		}
	}
	return false
}

// normalizePhrase rewrites the plain (non-prefix, non-gap) words of a lexicon
// phrase through the normalization map. It returns raw unchanged when nothing
// applies.
func (lx *lexicon) normalizePhrase(raw string) string {
	pieces := strings.Fields(raw)
	changed := false
	for i, piece := range pieces {
		if piece == "*" || strings.HasSuffix(piece, "*") {
			continue
		}
		_, toks := Analyze(piece)
		if len(toks) != 1 || toks[0].Script != ScriptLatin || toks[0].Number {
			continue
		}
		if cw := lx.normWord(toks[0].Norm); cw != nil {
			pieces[i] = strings.Join(cw, " ")
			changed = true
		}
	}
	if !changed {
		return raw
	}
	return strings.Join(pieces, " ")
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
		if _, err := strconv.Atoi(off); err != nil && off != dateLatest {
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
			if cw := lx.normWord(toks[0].Norm); len(cw) == 1 {
				lx.tokenSets[c][cw[0]] = true
			}
		}
	}
	for v, words := range lf.Numbers {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return fmt.Errorf("number %q: must be a positive integer", v)
		}
		for _, w := range words {
			_, toks := Analyze(w)
			if len(toks) != 1 {
				return fmt.Errorf("number word %q must be one word", w)
			}
			if prev, ok := lx.numberWords[toks[0].Norm]; ok && prev != n {
				return fmt.Errorf("number word %q is both %d and %d", w, prev, n)
			}
			lx.numberWords[toks[0].Norm] = n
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
	var all []string
	for _, raw := range ps {
		all = append(all, raw)
		if nr := lx.normalizePhrase(raw); nr != raw {
			all = append(all, nr)
		}
	}
	for _, raw := range all {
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
		// On a tie, a phrase that matches as written beats one that needed
		// repeated letters squeezed: "amma" (mother) is not "aama" (yes).
		if len(best) > 1 {
			exact := best[:0:0]
			for _, ph := range best {
				if exactAt(ph.toks, toks, i) {
					exact = append(exact, ph)
				}
			}
			if len(exact) > 0 && len(exact) < len(best) {
				best = append(best[:0], exact...)
			}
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

// exactAt reports whether the gap-free leading words of p match toks from i
// by spelling (Norm or prefix), not only by their squeezed form.
func exactAt(p []patTok, toks []Token, i int) bool {
	for k, pt := range p {
		if pt.gap {
			return true
		}
		if i+k >= len(toks) {
			return false
		}
		t := &toks[i+k]
		if pt.prefix {
			if !strings.HasPrefix(t.Norm, pt.norm) {
				return false
			}
		} else if t.Norm != pt.norm {
			return false
		}
	}
	return true
}

func (lx *lexicon) inSet(set string, t *Token) bool {
	return lx.tokenSets[set][t.Norm]
}
