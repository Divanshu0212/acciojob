package nlu

import (
	"fmt"
	"sort"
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
}

// negatableCats are intent categories that a directly attached negator
// cancels or flips ("chahiye nahi", "dont deliver", "online nahi", "cash nahi
// dunga").
var negatableCats = setOf(catWantIt, catDontWant, catPayOnline, catCashLater)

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

	// --- temporal ---------------------------------------------------------
	tm := lx.extractTemporal(toks, neg, &res.Reasons)
	tm.spellingFixed = lx.temporalNeedsSpellingFix(tm, rawToks, origin, fixed)
	res.Date, res.Slot = tm.date, tm.slot

	// --- lexicon intents --------------------------------------------------
	var yes, no, stopHit, injection bool
	stopCover := make([]bool, len(toks))
	otherCover := make([]bool, len(toks))
	for _, m := range ms {
		raw := joinTokens(toks, m.start, m.end)
		switch m.cat {
		case catYes:
			yes = true
			res.Reasons = append(res.Reasons, fmt.Sprintf("yes: %q", raw))
		case catNo:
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
		case catNeutral, catApology, catAddressFiller:
			// consumed on purpose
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

	// --- STOP: exact / near-exact only -----------------------------------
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
	if addrCtx || (hasDigit && hasAddrWord) {
		a, cands := lx.extractAddress(n, rawToks, &res.Reasons)
		res.PincodeCandidates = cands
		res.Address = a
	} else {
		for _, r := range pincodeRuns(n) {
			res.PincodeCandidates = append(res.PincodeCandidates, r.text)
		}
	}
	// Expected landmark and a bare phrase: the whole message is the landmark.
	if ctx.Expected == ExpectLandmark && (res.Address == nil || res.Address.Landmark == "") &&
		len(ev.score) == 0 && !yes && !no && !stopHit && len(toks) > 0 && len(toks) <= 8 && !hasDigit {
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

	// --- reschedule -------------------------------------------------------
	if res.Date != nil || res.Slot != nil {
		ev.add(IntentReschedule, 0.85, "date/slot mentioned")
	} else if tm.negatedDates+tm.negatedSlots > 0 {
		ev.add(IntentReschedule, 0.6, "only negated dates/slots mentioned")
	}

	// --- yes / no ---------------------------------------------------------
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
		if ctx.Expected == ExpectLandmark && a.Landmark != "" {
			return true, "landmark provided"
		}
		if a.Line1 == "" {
			return false, "line1 missing"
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
