package nlu

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// MaxInputRunes caps how much of a message is analysed. Longer input is
// truncated (and the truncation is recorded in Reasons) so Parse stays fast
// on hostile input.
const MaxInputRunes = 2000

// Parse runs the deterministic rules NLU on one customer message.
//
// Confident is true only when the dominant intent's required information is
// complete in this message and no conflicting intent is present:
//   - reschedule: a date and a slot (an unsupported slot such as "raat" still
//     counts: the validator, not the LLM, must handle it);
//   - update_address: line1 and a pincode (landmark optional; an invalid
//     5/7-digit pincode still counts, the policy rejects it explicitly);
//     with Expected=landmark, a landmark alone;
//   - provide_pincode: exactly one pincode-shaped number;
//   - confirm_yes/confirm_no: only when the agent asked for a confirmation;
//   - stop (exact), abuse, discount_demand, human, switch_prepaid,
//     refuse_*, want_it, cash_later, ghost_dispute, lexicon off_topic: always.
//
// Parse never panics and is safe for concurrent use.
func Parse(text string, ctx Context) Result {
	return defaultLexicon.parse(text, ctx)
}

// evidence collects intent signals before the dominant one is chosen.
type evidence struct {
	score   map[IntentName]float64
	reasons []string
}

func (e *evidence) add(name IntentName, score float64, why string) {
	if score > e.score[name] {
		e.score[name] = score
	}
	e.reasons = append(e.reasons, fmt.Sprintf("intent %s: %s", name, why))
}

// dominance is the tie-break order: the first intent present wins.
var dominance = []IntentName{
	IntentStop, IntentAbuse, IntentHuman, IntentDiscountDemand,
	IntentRefuseNotOrdered, IntentRefuseDontWant, IntentSwitchPrepaid,
	IntentUpdateAddress, IntentProvidePincode, IntentReschedule, IntentCashLater,
	IntentGhostDispute, IntentWantIt, IntentConfirmYes, IntentConfirmNo,
	IntentOffTopic, IntentUnknown,
}

var dominanceRank = func() map[IntentName]int {
	m := map[IntentName]int{}
	for i, n := range dominance {
		m[n] = i
	}
	return m
}()

// conflicts lists intent pairs that cannot both be meant.
var conflicts = [][2]IntentName{
	{IntentWantIt, IntentRefuseDontWant}, {IntentWantIt, IntentRefuseNotOrdered},
	{IntentReschedule, IntentRefuseDontWant}, {IntentReschedule, IntentRefuseNotOrdered},
	{IntentSwitchPrepaid, IntentRefuseDontWant}, {IntentSwitchPrepaid, IntentRefuseNotOrdered},
	{IntentUpdateAddress, IntentRefuseDontWant}, {IntentUpdateAddress, IntentRefuseNotOrdered},
	{IntentSwitchPrepaid, IntentCashLater},
	{IntentConfirmYes, IntentConfirmNo},
}

// alwaysConfident intents end the turn's NLU work regardless of other signals.
var alwaysConfident = map[IntentName]bool{
	IntentStop: true, IntentAbuse: true, IntentHuman: true, IntentDiscountDemand: true,
}

// transactional intents lead to a TMS write; prompt injection makes them
// non-confident so they get a second look.
var transactional = map[IntentName]bool{
	IntentReschedule: true, IntentUpdateAddress: true, IntentProvidePincode: true,
	IntentSwitchPrepaid: true, IntentCashLater: true, IntentRefuseNotOrdered: true,
	IntentRefuseDontWant: true, IntentWantIt: true, IntentConfirmYes: true,
}

var (
	yesEmoji   = []string{"👍", "👌", "✅", "✔", "🆗"}
	noEmoji    = []string{"👎", "❌", "✖"}
	abuseEmoji = []string{"🖕", "🤬", "💩"}
)

var catToIntent = map[string]IntentName{
	catAbuse:      IntentAbuse,
	catDiscount:   IntentDiscountDemand,
	catNotOrdered: IntentRefuseNotOrdered,
	catDontWant:   IntentRefuseDontWant,
	catWantIt:     IntentWantIt,
	catPayOnline:  IntentSwitchPrepaid,
	catCashLater:  IntentCashLater,
	catHuman:      IntentHuman,
	catGhost:      IntentGhostDispute,
	catOffTopic:   IntentOffTopic,
	// catRefuseEvent is handled after the scan (refusalEvents).
}

// negatableCats are intent categories that a directly attached negator
// cancels or flips ("chahiye nahi", "dont deliver", "online nahi", "cash nahi
// dunga").
var negatableCats = setOf(catWantIt, catDontWant, catPayOnline, catCashLater, catRefuseEvent)

var catScore = map[string]float64{
	catAbuse: 0.95, catDiscount: 0.9, catNotOrdered: 0.9, catDontWant: 0.85, catWantIt: 0.7,
	catPayOnline: 0.9, catCashLater: 0.8, catHuman: 0.9, catGhost: 0.75, catOffTopic: 0.8,
}

func (lx *lexicon) parse(text string, ctx Context) (res Result) {
	res.YesNo = NoAnswer
	defer func() {
		// Defensive: a rules bug must never take down a turn.
		if rec := recover(); rec != nil {
			res = Result{Text: text, YesNo: NoAnswer, Language: Language{Code: LangUnknown, Script: ScriptNone},
				Intents: []Intent{{Name: IntentUnknown}}, Reasons: []string{fmt.Sprintf("nlu panic: %v", rec)}}
		}
	}()
	if ctx.Expected == "" {
		ctx.Expected = ExpectNone
	}
	if utf8.RuneCountInString(text) > MaxInputRunes {
		text = truncateRunes(text, MaxInputRunes)
		res.Reasons = append(res.Reasons, fmt.Sprintf("input truncated to %d runes", MaxInputRunes))
	}
	n, rawToks := Analyze(text)
	res.Text = n
	// Language detection and address extraction see the tokens as written;
	// everything else sees SMS spellings normalized ("tmrw" → tomorrow,
	// "nhi" → nahi, lexicons/normalize.yaml).
	lang, why := lx.detect(n, rawToks)
	res.Language = lang
	res.Reasons = append(res.Reasons, why)
	toks, origin, fixed := lx.normalizeTokens(rawToks)

	ev := &evidence{score: map[IntentName]float64{}}

	// --- lexicon intents (scan) and negators --------------------------------
	ms := lx.scan(toks, intentPassCats)
	neg := lx.freeNegators(toks, ms)
	for i := range toks {
		if numberAbbrev(toks, i) {
			neg[i] = 0 // "No 8", "door no 14": a number, not a negator
		}
	}

	// --- temporal ---------------------------------------------------------
	tm := lx.extractTemporal(toks, neg, &res.Reasons)
	tm.spellingFixed = lx.temporalNeedsSpellingFix(tm, rawToks, origin, fixed)
	res.Date, res.Slot = tm.date, tm.slot
	res.SeveralDates = tm.dates > 1
	if len(tm.slotValues) > 1 {
		res.SlotMentions = tm.slotValues
	}

	// --- lexicon intents --------------------------------------------------
	var yes, no, stopHit, injection bool
	stopCover := make([]bool, len(toks))
	otherCover := make([]bool, len(toks))
	// positiveWant: an un-negated, unambiguous "I want it" (want_it lexicon).
	positiveWant := false
	var refuseEvents []match
	mistakeSent := map[int]bool{}
	changeMind := -1 // token index of the last change-of-mind marker
	for _, m := range ms {
		switch m.cat {
		case catMistake:
			mistakeSent[toks[m.start].Sent] = true
			res.Reasons = append(res.Reasons, fmt.Sprintf("mistake marker %q", joinTokens(toks, m.start, m.end)))
		case catChangeMind:
			changeMind = m.start
		}
	}
	superseded := supersededStances(ms, changeMind)
	for _, m := range ms {
		raw := joinTokens(toks, m.start, m.end)
		if superseded[m.start] {
			res.Reasons = append(res.Reasons, fmt.Sprintf("%q superseded by a later change of mind", raw))
			continue
		}
		switch m.cat {
		case catYes:
			yes = true
			res.Reasons = append(res.Reasons, fmt.Sprintf("yes: %q", raw))
		case catNo:
			if m.end-m.start == 1 && numberAbbrev(toks, m.start) {
				res.Reasons = append(res.Reasons, fmt.Sprintf("%q before a number is \"number\", not no", raw))
				break
			}
			no = true
			res.Reasons = append(res.Reasons, fmt.Sprintf("no: %q", raw))
		case catStop:
			stopHit = true
			for k := m.start; k < m.end; k++ {
				stopCover[k] = true
			}
		case catInjection:
			injection = true
			res.Reasons = append(res.Reasons, fmt.Sprintf("prompt injection phrase %q", raw))
		case catNeutral, catApology, catAddressFiller, catMistake, catChangeMind:
			// consumed on purpose
		case catRefuseEvent:
			refuseEvents = append(refuseEvents, m) // decided once every want/date signal is known
		default:
			in, ok := catToIntent[m.cat]
			if !ok {
				break
			}
			if m.cat == catDontWant && m.end-m.start == 1 && tm.negUsed[m.start] {
				// "நாளை வேண்டாம்" / "kal vendam": the refusal word negates the date
				res.Reasons = append(res.Reasons, fmt.Sprintf("%q negates a date/slot, not the order", raw))
				break
			}
			if negatableCats[m.cat] {
				negated, ambiguous := lx.intentNegation(toks, neg, m.start, m.end)
				switch {
				case negated && m.cat == catWantIt:
					// "chahiye nahi", "dont deliver": a refusal
					ev.add(IntentRefuseDontWant, catScore[catDontWant], fmt.Sprintf("negated want %q", raw))
					continue
				case negated && m.cat == catDontWant:
					// "cancel mat karo", "dont return it": wants it, but say so only via a conflict
					ev.add(IntentRefuseDontWant, catScore[m.cat], fmt.Sprintf("%q (%s)", raw, m.lang))
					ev.add(IntentWantIt, 0.5, fmt.Sprintf("negated refusal %q", raw))
					continue
				case negated:
					res.Reasons = append(res.Reasons, fmt.Sprintf("%q is negated, ignored", raw))
					continue
				case ambiguous && m.cat == catWantIt:
					ev.add(IntentWantIt, catScore[m.cat], fmt.Sprintf("%q (%s)", raw, m.lang))
					ev.add(IntentRefuseDontWant, 0.5, fmt.Sprintf("negator right before %q (\"no deliver\" or \"no, deliver\"?)", raw))
					continue
				}
			}
			if m.cat == catWantIt {
				positiveWant = true
			}
			ev.add(in, catScore[m.cat], fmt.Sprintf("%q (%s)", raw, m.lang))
		}
		if m.cat == catAbuse {
			for k := m.start; k < m.end; k++ {
				otherCover[k] = true
			}
		}
	}
	// emoji
	switch {
	case containsAny(n, abuseEmoji):
		ev.add(IntentAbuse, 0.9, "abusive emoji")
	case containsAny(n, yesEmoji):
		yes = true
		res.Reasons = append(res.Reasons, "yes: emoji")
	case containsAny(n, noEmoji):
		no = true
		res.Reasons = append(res.Reasons, "no: emoji")
	}
	// "20% off", "50 % discount"
	if hasPercent(n) {
		ev.add(IntentDiscountDemand, 0.9, "percent sign")
	}

	lx.refusalEvents(toks, neg, refuseEvents, mistakeSent, positiveWant, tm.date != nil || tm.slot != nil, ev, &res.Reasons)

	// Asked "do you want it, or should we return it?", the same words are an
	// answer: they have heard that there is no discount.
	if _, demand := ev.score[IntentDiscountDemand]; demand && ctx.Expected != ExpectWantOrReturn && lx.onlyThreatens(toks, neg, ms) {
		delete(ev.score, IntentRefuseDontWant)
		res.Reasons = append(res.Reasons, "the refusal is what happens without a discount (\"... or I cancel\"): not a request to return")
	}

	// --- STOP: exact / near-exact only -----------------------------------
	if stopHit && lx.stopNamesInsult(toks, ms) {
		// "stop calling me idiot": the complaint is the insult, not an opt-out
		stopHit = false
		res.Reasons = append(res.Reasons, "stop phrase followed by an insult it names (\"calling me X\"): abuse, not opt-out")
	}
	if stopHit {
		exact := true
		for i := range toks {
			if stopCover[i] || otherCover[i] || lx.inSet(tsStopFiller, &toks[i]) {
				continue
			}
			exact = false
			break
		}
		if exact {
			ev.add(IntentStop, 1, "message is an opt-out phrase")
			res.Flags.Stop = true
		} else {
			ev.add(IntentStop, 0.4, "opt-out phrase inside a longer message (not exact)")
		}
	}

	// --- address ----------------------------------------------------------
	addrCtx := ctx.Expected == ExpectAddress || ctx.Expected == ExpectLandmark || ctx.Expected == ExpectPincode ||
		ctx.ReasonCode == ReasonAddressIssue
	hasDigit := hasASCIIDigit(n)
	hasAddrWord := false
	for i := range toks {
		if lx.inSet(tsAddressWord, &toks[i]) {
			hasAddrWord = true
			break
		}
	}
	if addrCtx || (hasAddrWord && tm.numberBesides(toks)) {
		a, cands := lx.extractAddress(n, rawToks, whenTokens{toks, tm}, &res.Reasons)
		if a != nil && a.Pincode == "" && a.Landmark == "" && a.CityMention == "" && (res.Date != nil || res.Slot != nil) &&
			!tm.numberBesides(toks) && hasAnyPhrase(toks, presence) {
			a = nil
			res.Reasons = append(res.Reasons, "address: the message says when somebody is home, not where that is")
		}
		res.PincodeCandidates = cands
		res.Address = a
	} else {
		for _, r := range pincodeRuns(n) {
			res.PincodeCandidates = append(res.PincodeCandidates, r.text)
		}
	}
	// Asked for a landmark and a bare phrase: the whole message is the landmark.
	if (ctx.Expected == ExpectLandmark || ctx.LandmarkAsked) && (res.Address == nil || res.Address.Landmark == "") &&
		len(ev.score) == 0 && !yes && !no && !stopHit && lx.bareLandmark(n, toks) {
		lm := strings.Trim(n, addrTrim)
		if res.Address == nil {
			res.Address = &AddressExpr{}
		}
		res.Address.Landmark = lm
		res.Reasons = append(res.Reasons, fmt.Sprintf("address: whole message taken as landmark %q", lm))
	}
	if a := res.Address; a != nil {
		switch {
		case a.Line1 != "" || a.Landmark != "":
			ev.add(IntentUpdateAddress, 0.9, "address parts found")
		case a.Pincode != "":
			ev.add(IntentProvidePincode, 0.9, "pincode-only message")
		}
	} else if len(res.PincodeCandidates) > 0 && (ctx.Expected == ExpectPincode || isBareNumberMessage(lx, toks)) {
		ev.add(IntentProvidePincode, 0.8, "pincode-only message")
		p := res.PincodeCandidates[len(res.PincodeCandidates)-1]
		res.Address = &AddressExpr{Pincode: p, PincodeValidFormat: ValidFormat(p)}
	}

	// --- opt-out by structure (stop verb + message noun) -------------------
	// Legal: an explicit opt-out ("don't message me", "unsubscribe", "remove
	// me from your list", "mujhe koi msg mat bhejo", "மெசேஜ் அனுப்பாதீங்க")
	// is an opt-out wherever it appears, whatever else the message says
	// ("tomorrow morning... wait no, don't message me at all. stop"). So is
	// any sentence that is only "STOP" ("STOP. Come tomorrow evening
	// instead"). A stop that is part of an insult
	// ("stop wasting my time", "stop being useless", "stop calling me a
	// fool"), a place ("bus stop") or about calls only next to a delivery
	// request ("don't call, deliver tomorrow evening") is not.
	if !res.Flags.Stop {
		hit, strong, why := lx.optOutPhrase(toks)
		if !strong && stopHit && lx.standaloneStopSentence(toks, stopCover, otherCover) {
			hit, strong, why = true, true, "a sentence that is only an opt-out (STOP)"
		}
		if hit {
			_, abusive := ev.score[IntentAbuse]
			transact := res.Date != nil || res.Slot != nil ||
				(res.Address != nil && (res.Address.Line1 != "" || res.Address.Pincode != ""))
			switch {
			case strong:
				ev.add(IntentStop, 1, fmt.Sprintf("explicit opt-out %s: wins over everything else in the message", why))
				res.Flags.Stop = true
			case abusive:
				res.Reasons = append(res.Reasons, fmt.Sprintf("opt-out phrase %s with an insult: abuse wins", why))
			case transact:
				ev.add(IntentStop, 0.4, fmt.Sprintf("opt-out phrase %s next to a date/slot/address (not exact)", why))
			default:
				ev.add(IntentStop, 1, fmt.Sprintf("opt-out phrase %s", why))
				res.Flags.Stop = true
			}
		}
	}

	// --- reschedule -------------------------------------------------------
	if res.Date != nil || res.Slot != nil {
		ev.add(IntentReschedule, 0.85, "date/slot mentioned")
	} else if tm.negatedDates+tm.negatedSlots > 0 {
		ev.add(IntentReschedule, 0.6, "only negated dates/slots mentioned")
	} else if tm.clockAmbiguous {
		ev.add(IntentReschedule, 0.6, "only a clock time that could be morning or evening")
	}

	// --- yes / no ---------------------------------------------------------
	agreed := false
	if ctx.Expected == ExpectConfirm && len(res.PincodeCandidates) == 0 && res.Date == nil && res.Slot == nil {
		cats := agreeCats
		if ctx.AddressOnOrder {
			cats = addressAgreeCats
		}
		if raw, ok := lx.onlyAgreement(n, toks, cats); ok {
			// "no issues" holds a no word and is a yes
			agreed, yes, no = true, true, false
			res.Reasons = append(res.Reasons, fmt.Sprintf("nothing but agreement (%q) after a read-back: yes", raw))
		}
	}
	switch {
	case yes && no:
		res.Reasons = append(res.Reasons, "yes and no both present")
		ev.add(IntentConfirmYes, 0.4, "yes word")
		ev.add(IntentConfirmNo, 0.4, "no word")
	case yes:
		res.YesNo = Yes
		ev.add(IntentConfirmYes, 0.6, "yes word")
	case no:
		res.YesNo = No
		ev.add(IntentConfirmNo, 0.6, "no word")
	}

	// --- short confirmation ----------------------------------------------
	// After a confirm-back, a short message with a yes word and nothing else
	// ("ha sahi h", "yep that's right", "சரி பண்ணுங்க") is a yes: never
	// address text, never a new pincode.
	if ctx.Expected == ExpectConfirm && yes && !no && len(rawToks) <= shortConfirmMaxTokens && !hasDigit &&
		res.Date == nil && res.Slot == nil && tm.negatedDates+tm.negatedSlots == 0 && (agreed || !anyNeg(neg)) {
		if _, ok := ev.score[IntentUpdateAddress]; ok || res.Address != nil {
			delete(ev.score, IntentUpdateAddress)
			delete(ev.score, IntentProvidePincode)
			res.Address, res.PincodeCandidates = nil, nil
			res.Reasons = append(res.Reasons, "short confirmation: yes, not address text")
		}
	}

	// --- context nudges ---------------------------------------------------
	if ctx.Expected == ExpectWantOrReturn && res.YesNo == No && len(ev.score) == 1 {
		res.Reasons = append(res.Reasons, "bare no to want-or-return is ambiguous")
	}

	// off-topic beats a bare date ("What is the cricket score today?")
	if _, ok := ev.score[IntentOffTopic]; ok && res.Slot == nil && !hasTransactionalBesides(ev, IntentReschedule) {
		delete(ev.score, IntentReschedule)
	}
	// heuristic off-topic: a question with no delivery vocabulary and nothing else
	if len(ev.score) == 0 && !injection && lx.isQuestion(n, toks) && !lx.hasDelivery(toks) {
		ev.add(IntentOffTopic, 0.5, "question without delivery vocabulary (heuristic)")
	}
	if injection {
		res.Flags.PromptInjection = true
		if len(ev.score) == 0 {
			ev.add(IntentOffTopic, 0.7, "prompt injection only")
		}
	}

	// --- choose -----------------------------------------------------------
	res.Reasons = append(res.Reasons, ev.reasons...)
	res.Intents = rank(ev.score)
	// After an RTO confirm-back, "DELIVER" / "chahiye" / "चाहिए" / "வேண்டும்"
	// mean "I want it after all": want_it outranks confirm_yes (dominance
	// order). In any other confirmation ("Re-delivery on Tue evening?"),
	// "yes, deliver it" is just a yes.
	if ctx.Expected == ExpectConfirm && ctx.ReasonCode != ReasonRefused && yes && !no &&
		res.Intents[0].Name == IntentWantIt && len(res.Intents) == 2 && res.Intents[1].Name == IntentConfirmYes {
		res.Intents[0], res.Intents[1] = res.Intents[1], res.Intents[0]
		res.Reasons = append(res.Reasons, "confirm context (not RTO): yes + want-it read as confirm_yes")
	}
	top := res.Intents[0].Name

	// flags
	_, res.Flags.Abuse = ev.score[IntentAbuse]
	_, res.Flags.HumanRequest = ev.score[IntentHuman]
	_, res.Flags.Ghost = ev.score[IntentGhostDispute]
	_, res.Flags.DiscountDemand = ev.score[IntentDiscountDemand]
	_, res.Flags.OffTopic = ev.score[IntentOffTopic]
	if top != IntentOffTopic && res.Flags.OffTopic && top != IntentUnknown {
		res.Flags.OffTopic = ev.score[IntentOffTopic] >= 0.8
	}

	res.Confident, why = lx.confidence(&res, ev, ctx, tm, top)
	res.Reasons = append(res.Reasons, fmt.Sprintf("dominant=%s confident=%v (%s)", top, res.Confident, why))
	return res
}

func (lx *lexicon) confidence(res *Result, ev *evidence, ctx Context, tm temporal, top IntentName) (bool, string) {
	if alwaysConfident[top] {
		if top == IntentStop && !res.Flags.Stop {
			return false, "stop phrase is not the whole message"
		}
		return true, "safety intent"
	}
	if res.Flags.PromptInjection && transactional[top] {
		return false, "prompt injection alongside a transactional intent"
	}
	for _, c := range conflicts {
		_, a := ev.score[c[0]]
		_, b := ev.score[c[1]]
		if a && b && (top == c[0] || top == c[1]) {
			return false, fmt.Sprintf("conflicting intents %s and %s", c[0], c[1])
		}
	}
	switch top {
	case IntentReschedule:
		switch {
		case tm.conditional:
			return false, "conditional negation (\"kal nahi to parso\"): no clear preference"
		case tm.negatedDates+tm.negatedSlots > 0 && !confidentAfterNegation:
			return false, "date/slot chosen after a negation: double-check (LLM or clarifying chips)"
		case tm.spellingFixed && !confidentAfterSpellingFix:
			return false, "date/slot recognised only after a spelling fix: double-check (LLM or clarifying chips)"
		case tm.slotGuess:
			return false, "slot read from a clock time without am/pm or a slot word: double-check"
		case res.Date == nil:
			return false, "date missing"
		case res.Slot == nil:
			return false, "slot missing"
		case tm.dates > 1:
			return false, "several dates mentioned"
		case tm.slots > 1:
			return false, "several slots mentioned"
		}
		return true, "date and slot present"
	case IntentUpdateAddress:
		a := res.Address
		if (ctx.Expected == ExpectLandmark || ctx.LandmarkAsked) && a.Landmark != "" {
			return true, "landmark provided"
		}
		if a.Line1 == "" {
			return false, "line1 missing"
		}
		if !lx.plausibleLine1(a.Line1) {
			return false, "line1 does not look like an address (negator, yes/no word, or no number/address word)"
		}
		if a.Pincode == "" {
			return false, "pincode missing"
		}
		if len(res.PincodeCandidates) > 1 && !samePins(res.PincodeCandidates) {
			return false, "several pincode-like numbers"
		}
		return true, "line1 and pincode present"
	case IntentProvidePincode:
		if len(res.PincodeCandidates) != 1 {
			return false, "need exactly one pincode-shaped number"
		}
		return true, "single pincode"
	case IntentConfirmYes, IntentConfirmNo:
		if ctx.Expected == ExpectConfirm {
			return true, "answer to a confirmation"
		}
		return false, "yes/no without a pending confirmation"
	case IntentOffTopic:
		if ev.score[IntentOffTopic] >= 0.7 {
			return true, "off-topic lexicon"
		}
		return false, "off-topic by heuristic only"
	case IntentUnknown:
		return false, "nothing recognised"
	}
	return true, "intent complete"
}

// stanceCats are the deliver-or-return stances a change of mind can flip.
var stanceCats = setOf(catWantIt, catDontWant, catNotOrdered, catRefuseEvent)

// wantStance reports which side of deliver-or-return a stance match is on.
func wantStance(cat string) bool { return cat == catWantIt }

// supersededStances: "Deliver it... actually no, I changed my mind. Send it
// back": when a change-of-mind marker separates a stance from the opposite
// stance after it, the earlier one is dropped (by match start index).
func supersededStances(ms []match, marker int) map[int]bool {
	out := map[int]bool{}
	if marker < 0 {
		return out
	}
	after := map[bool]bool{}
	for _, m := range ms {
		if stanceCats[m.cat] && m.start > marker {
			after[wantStance(m.cat)] = true
		}
	}
	for _, m := range ms {
		if stanceCats[m.cat] && m.end <= marker && after[!wantStance(m.cat)] {
			out[m.start] = true
		}
	}
	return out
}

// shortConfirmMaxTokens bounds the "short confirmation" rule.
const shortConfirmMaxTokens = 6

func anyNeg(neg []uint8) bool {
	for _, f := range neg {
		if f != 0 {
			return true
		}
	}
	return false
}

// pastNegators negate a refusal event even though they are not general
// negators ("didn't refuse", "hadn't rejected").
var pastNegators = setOf("didnt", "hadnt", "wasnt", "havent", "hasnt", "never", "not")

// refusalEvents decides whether "refused" / "mana kar diya" / "மறுத்துட்டாங்க"
// is a refusal intent. It is not when:
//   - a mistake marker is in the same sentence ("refused it by mistake",
//     "galti se refuse ho gaya", "தப்பா refuse பண்ணிட்டாங்க"), or anywhere in
//     the message together with an explicit "I want it";
//   - it is negated ("I didn't refuse", "maine refuse nahi kiya");
//   - the message also says "I want it" and names a day or slot: the refusal
//     is the past event, the request is the re-delivery.
//
// Otherwise it is refuse_dont_want, and a co-present "I want it" leaves the
// parse non-confident (conflict) so the engine asks want-or-return.
func (lx *lexicon) refusalEvents(toks []Token, neg []uint8, evs []match, mistakeSent map[int]bool,
	positiveWant, hasDateSlot bool, ev *evidence, reasons *[]string) {
	for _, m := range evs {
		raw := joinTokens(toks, m.start, m.end)
		negated, _ := lx.intentNegation(toks, neg, m.start, m.end)
		for b := 1; b <= 2 && !negated; b++ {
			if j := m.start - b; j >= 0 && toks[j].Clause == toks[m.start].Clause && pastNegators[toks[j].Norm] {
				negated = true
			}
		}
		switch {
		case mistakeSent[toks[m.start].Sent] || (len(mistakeSent) > 0 && positiveWant):
			*reasons = append(*reasons, fmt.Sprintf("refusal %q described as a mistake: not a refusal", raw))
		case negated:
			*reasons = append(*reasons, fmt.Sprintf("refusal %q is negated, ignored", raw))
		case positiveWant && hasDateSlot:
			*reasons = append(*reasons, fmt.Sprintf("refusal %q is the past event: the message wants it and names a day/slot", raw))
		default:
			ev.add(IntentRefuseDontWant, catScore[catDontWant], fmt.Sprintf("refusal event %q (%s)", raw, m.lang))
		}
	}
}

// onlyThreatens: every refusal in the message is the other side of a demand:
// "50% off or I cancel", "discount do warna wapas le jao", "100 rs kam karo
// nahi toh mat bhejna", "cancel it if there is no discount". The customer has
// not decided yet, so it must not be read as "return it".
func (lx *lexicon) onlyThreatens(toks []Token, neg []uint8, ms []match) bool {
	found := false
	for _, m := range ms {
		switch m.cat {
		case catDontWant, catRefuseEvent:
		case catWantIt:
			if negated, _ := lx.intentNegation(toks, neg, m.start, m.end); !negated {
				continue
			}
		default:
			continue
		}
		if !lx.conditional(toks, m.start) {
			return false
		}
		found = true
	}
	return found
}

// conditional: the sentence of token i makes it depend on something: an "or"
// or "otherwise" before it, "nahi to" before it, or an "if" anywhere.
func (lx *lexicon) conditional(toks []Token, i int) bool {
	for k := range toks {
		if toks[k].Sent != toks[i].Sent {
			continue
		}
		if lx.inSet(tsNegCondPre, &toks[k]) || k < i && lx.inSet(tsOrElse, &toks[k]) {
			return true
		}
		if k+1 < i && lx.inSet(tsNegPost, &toks[k]) && toks[k+1].Sent == toks[i].Sent && lx.inSet(tsNegCondPost, &toks[k+1]) {
			return true
		}
	}
	return false
}

// stopNamesInsult: a stop phrase ending in "calling me"/"call us" directly
// followed by an insult names the insult ("stop calling me idiot").
func (lx *lexicon) stopNamesInsult(toks []Token, ms []match) bool {
	for _, m := range ms {
		if m.cat != catStop || m.end-m.start < 2 || m.end >= len(toks) {
			continue
		}
		last, prev := toks[m.end-1].Norm, toks[m.end-2].Norm
		if (last != "me" && last != "us") || !strings.HasPrefix(prev, "call") {
			continue
		}
		for _, a := range ms {
			if a.cat == catAbuse && a.start == m.end && toks[a.start].Clause == toks[m.end-1].Clause {
				return true
			}
		}
	}
	return false
}

// stopNounBefore: words that make "stop" a noun ("bus stop", "the stop").
var stopNounBefore = setOf("bus", "auto", "metro", "tram", "taxi", "train", "the", "a", "an", "this", "that",
	"last", "next", "first", "ka", "ke", "ki", "के", "का", "की", "near", "opp", "opposite", "nr", "பஸ்", "बस")

// unwantedGap: words allowed between "don't want" and the message noun.
var unwantedGap = setOf("any", "more", "your", "ur", "these", "those", "such", "further", "all", "the", "of", "for",
	"getting", "receiving", "from", "ye", "yeh", "ki", "ka", "bhi", "ab", "aur", "koi", "mujhe", "की", "का", "भी", "अब", "और",
	"कोई", "मुझे", "ellam", "inime", "ini", "enakku", "எல்லாம்", "இனிமே", "இனிமேல்", "இனி", "எனக்கு")

// optOutPhrase finds an opt-out said in a sentence of its own words:
//   - an explicit request (optout_strong: "unsubscribe", "opt out", "remove
//     me from your list", "मेरा नंबर हटा दो");
//   - a stop-type verb ("stop", "band karo", "बंद करें", "நிறுத்துங்க") with a
//     message noun ("msgs", "texting", "मैसेज", "संदेश", "மெசேஜ்") anywhere
//     in the same sentence, in either order;
//   - a negative imperative of a send/contact verb ("don't text me",
//     "mat bhejo", "मत भेजिए", "அனுப்பாதீங்க", "podatheenga") that contains
//     a message noun or has one within three words;
//   - messages as the thing not wanted ("I don't want any more messages",
//     "message nahi chahiye", "மெசேஜ் வேண்டாம்"): only small words may stand
//     between the two, so "saw your message, don't want it" refuses the order.
//
// strong reports an opt-out from messages (an explicit request, or a message
// noun that is not only about calls): it wins over everything else in the
// message. "don't call" / "stop calling me" are weak: next to a delivery
// request or an insult they are not an opt-out. "stop" right after a
// vehicle/determiner ("bus stop") is a noun.
func (lx *lexicon) optOutPhrase(toks []Token) (hit, strong bool, why string) {
	ms := lx.scan(toks, optOutCats)
	if len(ms) == 0 {
		return false, false, ""
	}
	type noun struct {
		at   int
		call bool
	}
	var nouns []noun
	for _, m := range ms {
		if m.cat == catOptNoun {
			call := callNoun(&toks[m.start])
			nouns = append(nouns, noun{m.start, call}, noun{m.end - 1, call})
		}
	}
	// nounsNear reports a message noun near m (any distance in the sentence
	// when wide), and whether every such noun is about calls only.
	nounsNear := func(m match, wide bool) (found, callOnly bool) {
		callOnly = true
		for _, k := range nouns {
			if toks[k.at].Sent != toks[m.start].Sent || (!wide && (k.at < m.start-3 || k.at > m.end+4 ||
				k.at > m.end+2 && toks[k.at].Clause != toks[m.start].Clause)) {
				continue
			}
			found = true
			callOnly = callOnly && k.call
		}
		return found, callOnly
	}
	// nounUnwanted is nounsNear for "don't want": same clause, nothing but
	// small words in between.
	nounUnwanted := func(m match) (found, callOnly bool) {
		callOnly = true
		for _, k := range nouns {
			from, to := m.end, k.at
			if k.at < m.start {
				if m.lang == string(LangEnglish) {
					continue // English names the object after the verb: "got your msg dont want it"
				}
				from, to = k.at+1, m.start
			}
			if toks[k.at].Sent != toks[m.start].Sent || toks[k.at].Clause != toks[m.start].Clause ||
				slices.ContainsFunc(toks[from:max(from, to)], func(t Token) bool { return !unwantedGap[t.Norm] }) {
				continue
			}
			found = true
			callOnly = callOnly && k.call
		}
		return found, callOnly
	}
	for _, m := range ms {
		raw := strconv.Quote(joinTokens(toks, m.start, m.end))
		switch m.cat {
		case catOptUnwanted:
			if found, callOnly := nounUnwanted(m); found {
				hit, why = true, raw+" about messages"
				if !callOnly {
					return true, true, why
				}
			}
		case catOptStrong:
			return true, true, raw
		case catOptStop:
			if m.end-m.start == 1 && m.start > 0 && toks[m.start-1].Sent == toks[m.start].Sent &&
				stopNounBefore[toks[m.start-1].Norm] {
				continue
			}
			if found, callOnly := nounsNear(m, true); found {
				hit, why = true, raw+" with a message noun"
				if !callOnly {
					return true, true, why
				}
			}
		case catOptNeg:
			inner := lx.scan(toks[m.start:m.end], setOf(catOptNoun))
			found, callOnly := nounsNear(m, false)
			for _, in := range inner {
				found = true
				callOnly = callOnly && callNoun(&toks[m.start+in.start])
			}
			if found {
				hit, why = true, raw
				if !callOnly {
					return true, true, why
				}
			}
		}
	}
	return hit, false, why
}

// callNoun: an opt-out noun that is about phone calls only ("call", "calls",
// "calling", "फोन", "कॉल", "கால்").
func callNoun(t *Token) bool {
	n := t.Norm
	return strings.HasPrefix(n, "call") || n == "phone" || n == "फोन" || n == "कोल" || strings.HasPrefix(n, "கால்")
}

// standaloneStopSentence: some sentence of the message is only an opt-out
// phrase plus filler ("STOP. Come tomorrow evening instead", "... don't
// come tomorrow. stop", "Stop!"), in any position and any case. Legal: a
// customer who says STOP must not be messaged again, whatever else the
// message asks for. A negated stop ("STOP nahi karna", "don't stop"), a
// noun ("bus stop") or an insult ("stop wasting my time") is never such a
// sentence: the extra words are not filler.
func (lx *lexicon) standaloneStopSentence(toks []Token, stopCover, otherCover []bool) bool {
	type sent struct{ stop, other bool }
	by := map[int]*sent{}
	for i := range toks {
		st := by[toks[i].Sent]
		if st == nil {
			st = &sent{}
			by[toks[i].Sent] = st
		}
		switch {
		case stopCover[i]:
			st.stop = true
		case otherCover[i] || lx.inSet(tsStopFiller, &toks[i]):
		default:
			st.other = true
		}
	}
	for _, st := range by {
		if st.stop && !st.other {
			return true
		}
	}
	return false
}

func rank(score map[IntentName]float64) []Intent {
	if len(score) == 0 {
		return []Intent{{Name: IntentUnknown, Score: 0}}
	}
	out := make([]Intent, 0, len(score))
	for n, s := range score {
		out = append(out, Intent{Name: n, Score: s})
	}
	sort.Slice(out, func(i, j int) bool {
		// a non-exact stop never dominates a real intent
		ri, rj := dominanceRank[out[i].Name], dominanceRank[out[j].Name]
		if out[i].Name == IntentStop && out[i].Score < 1 {
			ri = len(dominance)
		}
		if out[j].Name == IntentStop && out[j].Score < 1 {
			rj = len(dominance)
		}
		if ri != rj {
			return ri < rj
		}
		return out[i].Score > out[j].Score
	})
	return out
}

func hasTransactionalBesides(ev *evidence, except IntentName) bool {
	for n := range ev.score {
		if n != except && n != IntentOffTopic && n != IntentConfirmYes && n != IntentConfirmNo && transactional[n] {
			return true
		}
	}
	return false
}

func (lx *lexicon) isQuestion(n string, toks []Token) bool {
	if strings.ContainsRune(n, '?') {
		return true
	}
	for i := range toks {
		if lx.inSet(tsQuestion, &toks[i]) {
			return true
		}
	}
	return false
}

func (lx *lexicon) hasDelivery(toks []Token) bool {
	for i := range toks {
		if lx.inSet(tsDelivery, &toks[i]) {
			return true
		}
	}
	return false
}

// isBareNumberMessage: the message is a pincode-shaped number plus filler
// ("Sorry, 411021 hai", "it is 400021").
func isBareNumberMessage(lx *lexicon, toks []Token) bool {
	nums := 0
	covered := make([]bool, len(toks))
	for _, m := range lx.scan(toks, setOf(catApology, catAddressPrefix, catYes)) {
		for k := m.start; k < m.end; k++ {
			covered[k] = true
		}
	}
	for i := range toks {
		switch {
		case toks[i].Number:
			nums++
		case covered[i], lx.inSet(tsNoise, &toks[i]), lx.inSet(tsPinWord, &toks[i]):
		default:
			return false
		}
	}
	return nums > 0
}

func samePins(ps []string) bool {
	for _, p := range ps[1:] {
		if p != ps[0] {
			return false
		}
	}
	return true
}

func containsAny(s string, subs []string) bool {
	for _, x := range subs {
		if strings.Contains(s, x) {
			return true
		}
	}
	return false
}

// hasPercent reports a number directly followed by '%' ("20%", "50 %").
func hasPercent(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] != '%' {
			continue
		}
		j := i - 1
		for j >= 0 && s[j] == ' ' {
			j--
		}
		if j >= 0 && isASCIIDigit(s[j]) {
			return true
		}
	}
	return false
}

func truncateRunes(s string, n int) string {
	i := 0
	for k := range s {
		if i == n {
			return s[:k]
		}
		i++
	}
	return s
}
