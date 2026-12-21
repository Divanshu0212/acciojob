package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Divanshu0212/acciojob/internal/agent/datewin"
	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
	"github.com/Divanshu0212/acciojob/internal/safety"
	"github.com/Divanshu0212/acciojob/internal/store"
)

func datewinValidate(t *turn, d time.Time, slot string) *datewin.Problem {
	if d.IsZero() {
		return &datewin.Problem{Kind: datewin.ProblemBeforeToday, Suggestions: t.e.rules.ValidDays(t.now)}
	}
	return datewin.Validate(d, slot, t.now, t.e.rules)
}

// needsLLM: the rules are unsure in a way the LLM can help with. A partial
// but clear answer ("kal") is not unsure: the policy asks for the rest.
func needsLLM(in nlu.Result) bool {
	if in.Confident {
		return false
	}
	switch in.Top() {
	case nlu.IntentUnknown, nlu.IntentOffTopic:
		return true
	}
	for _, r := range in.Reasons {
		if strings.Contains(r, "conflicting intents") || strings.Contains(r, "prompt injection alongside") {
			return true
		}
	}
	return false
}

// maybeLLM runs the LLM extractor (masked text only) when LLM_MODE permits
// and the rules are unsure, and returns the result the policy should use.
// Rules and LLM disagreeing on a date or slot is resolved by asking, never
// by guessing.
func (t *turn) maybeLLM(text string, in nlu.Result) nlu.Result {
	mode := t.e.cfg.LLMMode
	if mode == LLMModeOff {
		return in
	}
	if _, noop := t.e.llm.(NoopFallback); noop {
		return in
	}
	if mode != LLMModeAlways && !needsLLM(in) {
		return in
	}
	masked := t.vault.Mask(text)
	ctx, cancel := context.WithTimeout(t.ctx, minDur(t.e.cfg.TurnDeadline/3, 8*time.Second))
	defer cancel()
	ti := t.today()
	fin := FallbackInput{
		ConversationID: t.conv.ID, ReasonCode: t.conv.ReasonCode, Expected: nlu.Expected(t.conv.Expected),
		LanguageHint: nlu.LangCode(t.lang()), Today: ti.Format("Monday 2006-01-02"),
		RulesNote: strings.Join(lastN(in.Reasons, 4), "; "), History: t.history(6), Text: masked,
	}
	start := time.Now()
	res, usage, err := t.e.llm.Extract(ctx, fin)
	if usage.Latency == 0 {
		usage.Latency = time.Since(start)
	}
	tl := &TraceLLM{Provider: usage.Provider, Model: usage.Model, LatencyMS: usage.Latency.Milliseconds(), CostINR: usage.CostINR}
	t.trace.LLM = tl
	t.recordLLMCall("extract", usage, promptHash(masked), err)
	if err != nil {
		tl.Error = safety.LogMasker()(err.Error())
		return in
	}
	// Placeholders come back verbatim: restore them in code.
	if res.Address != nil {
		a := *res.Address
		a.Line1, a.Landmark = t.vault.Unmask(a.Line1), t.vault.Unmask(a.Landmark)
		if a.Pincode != "" {
			a.PincodeValidFormat = nlu.ValidFormat(a.Pincode)
		}
		res.Address = &a
	}
	b, _ := json.Marshal(maskResult(t.vault, res))
	_ = json.Unmarshal(b, &tl.JSON)
	if res.Confident {
		tl.Confidence = 1
	}
	if t.inbound != nil {
		_ = store.InsertNLUResult(t.ctx, t.e.st.Pool, t.inbound.ID, "llm", b, tl.Confidence, usage.Latency)
	}
	if in.Confident || res.Top() == nlu.IntentUnknown || !res.Confident {
		return in // rules win when sure; an unsure LLM changes nothing
	}
	// Disagreement on date/slot: ask instead of guessing.
	if in.Date != nil && res.Date != nil && !sameDate(in.Date, res.Date) ||
		in.Slot != nil && res.Slot != nil && *in.Slot != *res.Slot {
		t.check("rules_vs_llm", false, "date/slot disagreement: clarify")
		res.Date, res.Slot = nil, nil
		res.Intents = []nlu.Intent{{Name: nlu.IntentUnknown}}
		return res
	}
	if res.Text == "" {
		res.Text = in.Text
	}
	if res.Language.Code == "" {
		res.Language = in.Language
	}
	res.Flags.Stop = in.Flags.Stop // STOP is decided by rules alone
	tl.Used = true
	return res
}

// llmRedirect phrases a steer-back with the LLM; "" means use the template.
// The text is length-capped here and promise-guarded by the gateway.
func (t *turn) llmRedirect(in nlu.Result) string {
	if t.e.cfg.LLMMode == LLMModeOff {
		return ""
	}
	if _, noop := t.e.llm.(NoopFallback); noop {
		return ""
	}
	steer := ""
	if r, ok := t.pendingReply(); ok {
		if out, err := t.e.tpl.RenderFull(r.id, t.lang(), t.brand.Tone, mergeVars(t.baseVars(), r.vars)); err == nil {
			steer = t.vault.Mask(out.Text)
		}
	}
	ctx, cancel := context.WithTimeout(t.ctx, minDur(t.e.cfg.TurnDeadline/3, 8*time.Second))
	defer cancel()
	masked := t.vault.Mask(in.Text)
	txt, usage, err := t.e.llm.Reply(ctx, ReplyInput{
		ConversationID: t.conv.ID, ReasonCode: t.conv.ReasonCode, Language: nlu.LangCode(t.lang()), Steer: steer,
		BrandName: t.ndr.Brand, History: t.history(6), Text: masked,
	})
	t.recordLLMCall("phrase", usage, promptHash(masked), err)
	if err != nil {
		return ""
	}
	txt = strings.TrimSpace(t.vault.Unmask(txt))
	if txt == "" || utf8.RuneCountInString(txt) > 300 || strings.Contains(txt, "http") {
		return ""
	}
	if v := safety.Check(txt, t.lang()); v.Blocked {
		t.check("promise_guard", false, "llm redirect blocked: "+strings.Join(v.Hits, ","))
		return ""
	}
	return txt
}

func (t *turn) recordLLMCall(purpose string, u Usage, hash string, err error) {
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

func minDur(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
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
