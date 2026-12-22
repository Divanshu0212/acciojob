package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Divanshu0212/acciojob/internal/agent/datewin"
	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
	"github.com/Divanshu0212/acciojob/internal/agent/templates"
	"github.com/Divanshu0212/acciojob/internal/llm"
	"github.com/Divanshu0212/acciojob/internal/safety"
	"github.com/Divanshu0212/acciojob/internal/store"
)

// LLM budget defaults (Config.LLMTimeout / LLMTMSReserve / LLMMinBudget).
const (
	DefaultLLMTimeout    = 6 * time.Second // one LLM call, at most
	DefaultLLMTMSReserve = 8 * time.Second // kept free for TMS work in the turn
	DefaultLLMMinBudget  = 2 * time.Second // below this the LLM is skipped
)

func datewinValidate(t *turn, d time.Time, slot string) *datewin.Problem {
	if d.IsZero() {
		return &datewin.Problem{Kind: datewin.ProblemBeforeToday, Suggestions: t.e.rules.ValidDays(t.now)}
	}
	return datewin.Validate(d, slot, t.now, t.e.rules)
}

// needsLLM (LLM_MODE=fallback): the rules are not confident. That covers
// unknown / off-topic heuristics, conflicting intents, several dates or
// slots in one message, and partial answers whose missing part may just be
// misspelt ("tmrw evng": date found, slot not). A partial answer the LLM
// cannot improve costs one call; the policy still asks for the rest.
func needsLLM(in nlu.Result) bool {
	return !in.Confident
}

// llmEnabled: LLM_MODE is not off and a real fallback is wired.
func (t *turn) llmEnabled() bool {
	if t.e.cfg.LLMMode == LLMModeOff {
		return false
	}
	_, noop := t.e.llm.(NoopFallback)
	return !noop
}

// llmBudget is how long one LLM call may take in this turn:
// min(LLMTimeout, time left before the turn deadline − LLMTMSReserve).
// ok=false (skip the LLM) when less than LLMMinBudget would remain.
func (t *turn) llmBudget() (time.Duration, bool) {
	b := time.Until(t.deadline) - t.e.cfg.LLMTMSReserve
	if b > t.e.cfg.LLMTimeout {
		b = t.e.cfg.LLMTimeout
	}
	return b, b >= t.e.cfg.LLMMinBudget
}

// llmCtx carries the inbound message id to store.LLMCallSink.
func (t *turn) llmCtx() context.Context {
	if t.inbound == nil {
		return t.ctx
	}
	return store.WithLLMCallMeta(t.ctx, store.LLMCallMeta{MessageID: t.inbound.ID})
}

// disagreement is a date/slot conflict between a non-confident rules read
// and a confident LLM read: the turn asks (chips), never guesses (§5.3).
type disagreement struct {
	date, slot bool
	agreedDay  *nlu.DateExpr // a day both sides named (or only one named), when only the slot conflicts
	agreedSlot string        // likewise the slot, when only the day conflicts
}

// maybeLLM runs the LLM extractor (masked text only) when LLM_MODE permits
// and returns the result the policy should use:
//
//   - off: never called.
//   - fallback: called when the rules are not confident.
//   - always: called on every customer turn that reaches the policy; a
//     confident rules result still wins (both are in the Decision Trace
//     for A/B), otherwise as in fallback.
//
// An LLM result is used only when it is confident (>= 0.7, known intent)
// and does not contradict an unambiguous rules date or slot. A
// contradiction sets t.disagree: the pipeline asks a clarifying question
// with chips and writes nothing. Errors, timeouts and a too-small turn
// budget all mean "rules result".
func (t *turn) maybeLLM(text string, in nlu.Result) nlu.Result {
	t.disagree = nil
	if !t.llmEnabled() {
		return in
	}
	if t.e.cfg.LLMMode != LLMModeAlways && !needsLLM(in) {
		return in
	}
	budget, ok := t.llmBudget()
	if !ok {
		t.trace.LLM = &TraceLLM{Mode: t.e.cfg.LLMMode,
			Skipped: fmt.Sprintf("turn budget: %dms left for the LLM (min %dms)", max(budget.Milliseconds(), 0), t.e.cfg.LLMMinBudget.Milliseconds())}
		return in
	}
	masked := t.vault.Mask(text)
	ctx, cancel := context.WithTimeout(t.llmCtx(), budget)
	defer cancel()
	fin := FallbackInput{
		ConversationID: t.conv.ID, ReasonCode: t.conv.ReasonCode, Expected: nlu.Expected(t.conv.Expected),
		LanguageHint: nlu.LangCode(t.lang()), Today: t.today().Format("Monday 2006-01-02"),
		RulesNote: t.vault.Mask(strings.Join(lastN(in.Reasons, 4), "; ")), History: t.history(6), Text: masked,
		Vault: t.vault,
	}
	start := time.Now()
	res, usage, err := t.e.llm.Extract(ctx, fin)
	if usage.Latency == 0 {
		usage.Latency = time.Since(start)
	}
	tl := &TraceLLM{Provider: orStr(usage.Provider, "unknown"), Model: orStr(usage.Model, "unknown"), JSON: map[string]any{},
		LatencyMS: usage.Latency.Milliseconds(), CostINR: usage.CostINR, Mode: t.e.cfg.LLMMode}
	t.trace.LLM = tl
	t.recordLLMCall("extract", usage, promptHash(masked), err)
	if err != nil {
		tl.Error = safety.LogMasker()(err.Error())
		t.check("llm", false, "llm unavailable: rules result used")
		return in
	}
	// Placeholders come back verbatim: restore them in code (idempotent if
	// the fallback already did).
	if res.Address != nil {
		a := *res.Address
		a.Line1, a.Landmark, a.CityMention = nlu.WithoutPhone(t.vault.Unmask(a.Line1)), nlu.WithoutPhone(t.vault.Unmask(a.Landmark)), t.vault.Unmask(a.CityMention)
		if a.Pincode != "" {
			a.PincodeValidFormat = nlu.ValidFormat(a.Pincode)
		}
		if r := in.Address; r != nil {
			// The courier and the customer read the customer's words: a part
			// the model rewrote ("पोस्ट ऑफिस" → "post office") gives way to
			// what the rules cut out of the same message.
			if r.Landmark != "" && a.Landmark != "" && reworded(a.Landmark, text) {
				a.Landmark = r.Landmark
			}
			if nlu.PlausibleLine1(r.Line1) && a.Line1 != "" && reworded(a.Line1, text) {
				a.Line1 = r.Line1
			}
		}
		res.Address = &a
	}
	if res.YesNo == "" {
		res.YesNo = nlu.NoAnswer
	}
	tl.Confidence = llmConfidence(res)
	raw := []byte(usage.Raw)
	if len(raw) == 0 {
		raw, _ = json.Marshal(maskResult(t.vault, res))
	}
	_ = json.Unmarshal(raw, &tl.JSON)
	if t.inbound != nil {
		if err := store.InsertNLUResult(t.ctx, t.e.st.Pool, t.inbound.ID, "llm", raw, tl.Confidence, usage.Latency); err != nil {
			t.e.log.Warn("nlu_results insert", "err", err)
		}
	}
	return t.combine(in, res, tl)
}

// reworded: most words of an address part the model returned are not in the
// message it was read from.
func reworded(part, text string) bool {
	said := map[string]bool{}
	for _, tok := range nlu.Tokenize(nlu.Normalize(text)) {
		said[tok.Norm] = true
	}
	words := nlu.Tokenize(nlu.Normalize(part))
	missing := 0
	for _, w := range words {
		if !said[w.Norm] {
			missing++
		}
	}
	return 2*missing > len(words)
}

// llmConfidence is the model's confidence as the trace shows it.
func llmConfidence(r nlu.Result) float64 {
	if len(r.Intents) > 0 && r.Intents[0].Score > 0 {
		return r.Intents[0].Score
	}
	if r.Confident {
		return 1
	}
	return r.Language.Confidence
}

// combine decides between the rules and the LLM reading.
func (t *turn) combine(in, res nlu.Result, tl *TraceLLM) nlu.Result {
	// A rules date/slot counts against the LLM only when the rules saw just
	// one ("kal nahi parso" names two days: that is what the LLM is for).
	rulesDateOK := in.Date != nil && !in.SeveralDates
	rulesSlotOK := in.Slot != nil && len(in.SlotMentions) < 2
	dateDis := rulesDateOK && res.Date != nil && !t.sameDay(in.Date, res.Date)
	slotDis := rulesSlotOK && res.Slot != nil && *in.Slot != *res.Slot
	llmSure := res.Confident && res.Top() != nlu.IntentUnknown

	if in.Confident {
		if dateDis || slotDis {
			t.check("rules_vs_llm", false, "date/slot differ; rules confident, rules used")
		}
		return in // rules win when sure
	}
	if !llmSure {
		t.check("llm_confidence", false, fmt.Sprintf("llm %.2f below %.2f or intent unknown: rules result used", tl.Confidence, llm.ConfidentThreshold))
		return in
	}
	if dateDis || slotDis {
		d := &disagreement{date: dateDis, slot: slotDis}
		if !dateDis {
			d.agreedDay = in.Date
			if d.agreedDay == nil {
				d.agreedDay = res.Date
			}
		}
		if !slotDis {
			slot := in.Slot
			if slot == nil {
				slot = res.Slot
			}
			if slot != nil && *slot != nlu.SlotUnsupported {
				d.agreedSlot = *slot
			}
		}
		what := []string{}
		if dateDis {
			what = append(what, "date")
		}
		if slotDis {
			what = append(what, "slot")
		}
		t.check("rules_vs_llm", false, strings.Join(what, "+")+" disagreement: clarify with chips, no guess")
		t.disagree = d
		return in
	}
	// Use the LLM reading; keep what only the rules saw (unambiguously).
	if res.Date == nil && rulesDateOK {
		res.Date = in.Date
	}
	if res.Slot == nil && rulesSlotOK {
		res.Slot = in.Slot
	}
	if res.Address == nil && in.Address != nil {
		res.Address = in.Address
		res.PincodeCandidates = in.PincodeCandidates
	}
	res.Text = in.Text
	if res.Language.Code == "" {
		res.Language = in.Language
	}
	res.Flags.Stop = in.Flags.Stop // STOP is decided by rules alone
	res.Flags.PromptInjection = in.Flags.PromptInjection
	res.Flags.Ghost = res.Flags.Ghost || in.Flags.Ghost
	t.followLLMLanguage(in, res)
	tl.Used = true
	t.check("llm", true, fmt.Sprintf("llm reading used (intent %s, confidence %.2f)", res.Top(), tl.Confidence))
	return res
}

// followLLMLanguage lets a used LLM reading settle the language of Latin
// script text, where the rules guess between English, Hinglish and
// Tanglish from a lexicon and may know none of the words. Script-detected
// languages (Devanagari, Tamil) stay.
func (t *turn) followLLMLanguage(in, res nlu.Result) {
	if in.Language.Script != nlu.ScriptLatin && in.Language.Code != nlu.LangUnknown {
		return
	}
	l := string(res.Language.Code)
	switch res.Language.Code {
	case nlu.LangEnglish, nlu.LangHinglish, nlu.LangTanglish:
	default:
		return
	}
	if l == t.conv.Language || res.Language.Confidence < llm.ConfidentThreshold {
		return
	}
	// The same doubts as for the rules reading (followable, keepLanguage):
	// the model names a language for every message, also for "ok" or an
	// address. It may add what the rules cannot see, not contradict them.
	rules, written := string(in.Language.Code), t.conv.LanguageLocked
	doubt := latinWords(in.Text) < 2
	if l == string(nlu.LangEnglish) {
		doubt = doubt || written && (in.Language.Code == nlu.LangUnknown || loanwordsOnly(in))
	} else if l != rules { // Hinglish or Tanglish
		doubt = doubt || romanised(rules) || written && romanised(t.conv.Language)
	}
	if doubt {
		t.check("llm_language", false, fmt.Sprintf("llm reads %s: not enough to leave %s", l, t.conv.Language))
		return
	}
	t.event(store.ActorSystem, "language.changed", map[string]any{"from": t.conv.Language, "to": l, "source": "llm"}, "")
	t.conv.Language, t.conv.Script = l, scriptOf(l)
	t.conv.LanguageLocked = true
	if t.trace != nil {
		t.trace.Language = l
	}
}

// sameDay compares two relative dates by the IST day they resolve to.
func (t *turn) sameDay(a, b *nlu.DateExpr) bool {
	da, okA := t.resolveDate(a)
	db, okB := t.resolveDate(b)
	if okA && okB {
		return da.Equal(db)
	}
	return sameDate(a, b)
}

// clarifyDisagreement asks for the conflicting field(s) with chips. Nothing
// is proposed or written; two failed clarifications hand off (§5.3).
func (t *turn) clarifyDisagreement() {
	d := t.disagree
	t.conv.Clarifications++
	if t.conv.Clarifications >= maxClarifications {
		t.handoff("low_confidence", templates.HandoffHuman)
		return
	}
	if t.conv.State == store.StatePendingTMS {
		t.say(reply{id: templates.PendingTMS})
		t.trace.Decision = DecisionNone
		return
	}
	if t.slots.Proposal != nil && !t.slots.AwaitingApproval {
		t.slots.clearProposal()
	}
	// Keep what both readings agree on; ask only for the rest.
	t.takeDate(nlu.Result{Date: d.agreedDay})
	if d.date {
		t.slots.Date, t.slots.Shift = "", nil
	}
	if d.agreedSlot != "" {
		t.takeSlot(d.agreedSlot)
	}
	if d.slot {
		t.slots.Slot = ""
	}
	if t.conv.State != store.StateResolved && t.slots.Date != "" {
		// the agreed day may be unbookable: the same proposal as in dateFlow
		if p := datewinValidate(t, Proposal{Date: t.slots.Date}.DateTime(), t.slots.Slot); p != nil {
			t.check("date_window", false, fmt.Sprintf("%s %s %s", p.Kind, t.slots.Date, t.slots.Slot))
			t.dateProblem(p)
			return
		}
	}
	r := t.missingDateSlot()
	if d.date && r.id == templates.AskDateSlot {
		r.chips = append(r.chips, slotChips(t.lang(), datewin.Slots)...)
	}
	t.say(r)
	if t.conv.State == store.StateResolved {
		// An amendment: stay resolved until the customer names a clear day.
		t.conv.Expected = string(nlu.ExpectDateSlot)
		t.trace.Decision = DecisionAsk
		return
	}
	t.collect(nlu.ExpectDateSlot, DecisionAsk)
}

// replyLanguage is the language the LLM writes free replies in: the same as
// the templates (lang).
func (t *turn) replyLanguage() nlu.LangCode {
	if l := replyLang(t.conv.Language); l != "" {
		return nlu.LangCode(l)
	}
	return nlu.LangEnglish
}

// llmRedirect phrases a steer-back with the LLM; "" means use the template.
// The text is length-capped and promise-guarded here, and again by the
// gateway (a blocked send falls back to NO_PROMISE_OFFER).
func (t *turn) llmRedirect(in nlu.Result) string {
	if !t.llmEnabled() {
		return ""
	}
	budget, ok := t.llmBudget()
	if !ok {
		t.check("llm_reply", false, "skipped: turn budget")
		return ""
	}
	steer := ""
	if r, ok := t.pendingReply(); ok {
		if out, err := t.e.tpl.RenderFull(r.id, t.lang(), t.brand.Tone, mergeVars(t.baseVars(), r.vars)); err == nil {
			steer = t.vault.Mask(out.Text)
		}
	}
	ctx, cancel := context.WithTimeout(t.llmCtx(), budget)
	defer cancel()
	masked := t.vault.Mask(in.Text)
	start := time.Now()
	txt, usage, err := t.e.llm.Reply(ctx, ReplyInput{
		ConversationID: t.conv.ID, ReasonCode: t.conv.ReasonCode, Language: t.replyLanguage(), Steer: steer,
		BrandName: t.ndr.Brand, History: t.history(6), Text: masked,
	})
	if usage.Latency == 0 {
		usage.Latency = time.Since(start)
	}
	t.recordLLMCall("phrase", usage, promptHash(masked), err)
	if err != nil {
		t.check("llm_reply", false, "template used: "+safety.LogMasker()(err.Error()))
		return ""
	}
	txt = strings.TrimSpace(t.vault.Unmask(txt))
	if txt == "" || utf8.RuneCountInString(txt) > 300 || strings.Contains(strings.ToLower(txt), "http") {
		t.check("llm_reply", false, "template used: empty, too long or a link")
		return ""
	}
	if v := safety.Check(txt, string(t.replyLanguage())); v.Blocked {
		t.check("promise_guard", false, "llm redirect blocked: "+strings.Join(v.Hits, ","))
		return ""
	}
	return txt
}

// recordLLMCall writes the cost-meter row for fallbacks that do not persist
// their own calls (LLMFallback's provider sink does).
func (t *turn) recordLLMCall(purpose string, u Usage, hash string, err error) {
	if sr, ok := t.e.llm.(selfRecording); ok && sr.RecordsCalls() {
		return
	}
	c := store.LLMCall{
		ConversationID: t.conv.ID, Provider: orStr(u.Provider, "unknown"), Model: orStr(u.Model, "unknown"), Purpose: purpose,
		InputTokens: u.InputTokens, CachedTokens: u.CachedTokens, OutputTokens: u.OutputTokens, CostINR: u.CostINR,
		Latency: u.Latency, MaskedPromptHash: hash, At: t.e.clock.Now(),
	}
	if t.inbound != nil {
		c.MessageID = t.inbound.ID
	}
	if err != nil {
		c.Error = safety.LogMasker()(err.Error())
	}
	if e := store.InsertLLMCall(context.WithoutCancel(t.ctx), t.e.st.Pool, c); e != nil {
		t.e.log.Warn("llm_calls insert", "err", e)
	}
}

func maskResult(v *safety.Vault, r nlu.Result) nlu.Result {
	r.Text = v.Mask(r.Text)
	if r.Address != nil {
		a := *r.Address
		a.Line1 = v.Mask(a.Line1)
		a.Landmark = v.Mask(a.Landmark)
		r.Address = &a
	}
	return r
}

func sameDate(a, b *nlu.DateExpr) bool {
	switch {
	case a.Offset != nil && b.Offset != nil:
		return *a.Offset == *b.Offset
	case a.Weekday != nil && b.Weekday != nil:
		return *a.Weekday == *b.Weekday
	}
	return false
}

func promptHash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:8])
}

func lastN(xs []string, n int) []string {
	if len(xs) > n {
		return xs[len(xs)-n:]
	}
	return xs
}

func orStr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage("{}")
	}
	return b
}
