package engine_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/agent/engine"
	"github.com/Divanshu0212/acciojob/internal/agent/engine/enginetest"
	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
	"github.com/Divanshu0212/acciojob/internal/llm"
	"github.com/Divanshu0212/acciojob/internal/llm/llmfake"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

// ---- helpers -------------------------------------------------------------------

func ip(i int) *int            { return &i }
func sp(s string) *string      { return &s }
func msgBlock(s string) string { return "<customer_message>\n" + s + "\n</customer_message>" }

// ext builds a plausible extraction: date is "+N" (offset) or a weekday.
func ext(lang, intent, date, slot string, conf float64) llm.Extraction {
	e := llm.Extraction{Language: lang, Intent: intent, YesNo: "none", Confidence: conf, Reason: "test"}
	switch {
	case strings.HasPrefix(date, "+"):
		e.Date.Offset = ip(int(date[1] - '0'))
	case date != "":
		e.Date.Weekday = sp(date)
	}
	if slot != "" {
		e.Slot = sp(slot)
	}
	return e
}

var testUsage = llm.Usage{InputTokens: 850, CachedTokens: 1900, OutputTokens: 70, CostINR: 0.042, Latency: 35 * time.Millisecond}

// onExtract scripts an exact-message extraction with a cost.
func onExtract(f *llmfake.Provider, text string, e llm.Extraction) {
	f.Add(llmfake.Rule{Kind: llm.KindExtract, Match: msgBlock(text), Extract: e, Usage: testUsage})
}

func traces(t *testing.T, h *enginetest.Harness, id string) []engine.TraceStep {
	t.Helper()
	v, err := h.Engine.View(t.Context(), id)
	require.NoError(t, err)
	out := make([]engine.TraceStep, len(v.Trace))
	for i, raw := range v.Trace {
		require.NoError(t, json.Unmarshal(raw, &out[i]))
	}
	return out
}

func lastTrace(t *testing.T, h *enginetest.Harness, id string) engine.TraceStep {
	t.Helper()
	tr := traces(t, h, id)
	require.NotEmpty(t, tr)
	return tr[len(tr)-1]
}

func hasCheck(tr engine.TraceStep, name string, ok bool) bool {
	for _, c := range tr.Validation {
		if c.Check == name && c.OK == ok {
			return true
		}
	}
	return false
}

func extractCalls(f *llmfake.Provider) []llmfake.Call {
	var out []llmfake.Call
	for _, c := range f.Calls() {
		if c.Kind == llm.KindExtract {
			out = append(out, c)
		}
	}
	return out
}

// ---- adapter -----------------------------------------------------------------------

func TestNewLLMFallbackNoop(t *testing.T) {
	assert.IsType(t, engine.NoopFallback{}, engine.NewLLMFallback(nil, engine.LLMFallbackOptions{}))
	assert.IsType(t, engine.NoopFallback{}, engine.NewLLMFallback(llm.Noop{}, engine.LLMFallbackOptions{}))
	assert.IsType(t, engine.NoopFallback{}, engine.NewLLMFallback(llmfake.New(), engine.LLMFallbackOptions{Mode: engine.LLMModeOff}))
	assert.IsType(t, &engine.LLMFallback{}, engine.NewLLMFallback(llmfake.New(), engine.LLMFallbackOptions{Mode: engine.LLMModeFallback}))
}

// ---- end to end ----------------------------------------------------------------------

// Low-confidence rules + a confident LLM reading completes a reschedule;
// the trace carries the llm step; llm_calls has the cost and the masked prompt.
func TestLLMCompletesRescheduleWhenRulesUnsure(t *testing.T) {
	f := llmfake.New()
	onExtract(f, "kal nahi parso ho jayega shaam ko", ext("hinglish", "reschedule", "+2", "evening", 0.91))
	h := enginetest.New(t, enginetest.Options{LLM: f, LLMMode: engine.LLMModeFallback})
	n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	id, _ := h.Start(n.AWB)

	r := h.Send(id, "kal nahi parso ho jayega shaam ko")
	require.NotEmpty(t, r)
	st := h.Get(id)
	assert.Equal(t, "CONFIRMING", st.State)
	require.NotNil(t, st.Outcome)
	assert.Equal(t, "2026-12-24", st.Outcome.Date) // parso = Thu 24 Dec, not kal
	assert.Equal(t, "evening", st.Outcome.Slot)

	tr := lastTrace(t, h, id)
	assert.False(t, tr.Rules.Confident)
	require.NotNil(t, tr.LLM)
	assert.Equal(t, "fake", tr.LLM.Provider)
	assert.Equal(t, "fake-1", tr.LLM.Model)
	assert.InDelta(t, 0.91, tr.LLM.Confidence, 1e-9)
	assert.InDelta(t, 0.042, tr.LLM.CostINR, 1e-9)
	assert.Equal(t, int64(35), tr.LLM.LatencyMS)
	assert.True(t, tr.LLM.Used)
	assert.Equal(t, "reschedule", tr.LLM.JSON["intent"])
	assert.Equal(t, "evening", tr.LLM.JSON["slot"])
	assert.Equal(t, "CONFIRM", tr.Decision)

	h.Send(id, "haan")
	assert.Equal(t, "RESOLVED", h.Get(id).State)
	assert.Equal(t, 1, h.Events(n.AWB, tms.EventReattemptScheduled))

	rows, err := store.ListLLMCalls(t.Context(), h.Pool, id)
	require.NoError(t, err)
	require.Len(t, rows, 1, "the confident 'haan' needed no LLM")
	assert.Equal(t, "extract", rows[0].Purpose)
	assert.Equal(t, tr.MessageID, rows[0].MessageID)
	assert.InDelta(t, 0.042, rows[0].CostINR, 1e-9)
	assert.Equal(t, int64(850), rows[0].InputTokens)
	assert.Equal(t, int64(1900), rows[0].CachedTokens)
	assert.Contains(t, rows[0].MaskedPrompt, msgBlock("kal nahi parso ho jayega shaam ko"))
	assert.Contains(t, string(rows[0].ResponseJSON), "reschedule")
	total, err := store.LLMCostINR(t.Context(), h.Pool, id)
	require.NoError(t, err)
	assert.InDelta(t, 0.042, total, 1e-9)
}

// Rules and LLM naming different days: a clarifying question with chips,
// nothing proposed, nothing written; a second one hands off.
func TestLLMDisagreementAsksWithChips(t *testing.T) {
	f := llmfake.New()
	onExtract(f, "kal 5 baje", ext("hinglish", "reschedule", "+2", "evening", 0.9)) // rules: kal (+1)
	onExtract(f, "thrs evng", ext("en", "reschedule", "thursday", "morning", 0.9))  // rules: evening
	onExtract(f, "kal 10-11 ke beech", ext("hinglish", "reschedule", "friday", "morning", 0.9))
	h := enginetest.New(t, enginetest.Options{LLM: f, LLMMode: engine.LLMModeFallback})
	n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	id, _ := h.Start(n.AWB)

	r := h.Send(id, "kal 5 baje")
	require.Len(t, r, 1)
	st := h.Get(id)
	assert.Equal(t, "COLLECTING", st.State)
	assert.Nil(t, st.Outcome, "no proposal on a disagreement")
	last := st.Messages[len(st.Messages)-1]
	assert.Equal(t, "ASK_DATE", last.TemplateID, "both readings agree on the evening: only the day is asked")
	assert.Len(t, last.Chips, 4, "one chip per bookable day")
	tr := lastTrace(t, h, id)
	assert.True(t, hasCheck(tr, "rules_vs_llm", false))
	assert.Equal(t, "ASK", tr.Decision)
	require.NotNil(t, tr.LLM)
	assert.False(t, tr.LLM.Used)

	// Slot-only disagreement: the agreed day stays, only the slot is asked.
	h2 := enginetest.New(t, enginetest.Options{LLM: f, LLMMode: engine.LLMModeFallback})
	n2 := h2.NewNDR(tms.ReasonCustomerNotReachable, "en")
	id2, _ := h2.Start(n2.AWB)
	h2.Send(id2, "thrs evng")
	st2 := h2.Get(id2)
	m := st2.Messages[len(st2.Messages)-1]
	assert.Equal(t, "ASK_SLOT", m.TemplateID)
	assert.Contains(t, m.Text, "Thu, 24 Dec")
	assert.Len(t, m.Chips, 3)

	// A second failed clarification goes to a human.
	h.Send(id, "kal 10-11 ke beech")
	st = h.Get(id)
	assert.Equal(t, "HUMAN", st.State)
	assert.Contains(t, st.Flags, store.FlagNeedsHuman)
	assert.Zero(t, h.WriteEvents(n.AWB))
	assert.Zero(t, h2.WriteEvents(n2.AWB))
}

// A message that names two slots or two days is what the LLM is for: the
// rules' pick (the last one named) does not count against its reading, also
// when the message lacks the day or the slot.
func TestTwoSlotsOrDaysAreNoDisagreement(t *testing.T) {
	const slots, days = "No, afternoon please, mornings are for the clinic, not the morning, afternoon or else the evening",
		"friday, because thursday is my exam"
	f := llmfake.New()
	onExtract(f, slots, ext("en", "reschedule", "", "afternoon", 0.9))
	onExtract(f, days, ext("en", "reschedule", "friday", "", 0.9))

	r := nlu.Parse(slots, nlu.Context{Expected: nlu.ExpectConfirm, ReasonCode: tms.ReasonCustomerNotReachable})
	require.Nil(t, r.Date)
	require.Greater(t, len(r.SlotMentions), 1)
	require.Equal(t, "evening", *r.Slot, "the rules take the last slot named")
	h := enginetest.New(t, enginetest.Options{LLM: f, LLMMode: engine.LLMModeFallback})
	awb, id := startConv(h, tms.ReasonCustomerNotReachable)
	h.Send(id, "tomorrow morning")
	h.Send(id, slots)
	tr := lastTrace(t, h, id)
	require.NotNil(t, tr.LLM)
	assert.True(t, tr.LLM.Used)
	assert.False(t, hasCheck(tr, "rules_vs_llm", false))
	assert.Equal(t, "CONFIRM", tr.Decision)
	assert.Zero(t, h.WriteEvents(awb))
	h.Send(id, "yes")
	sh, _ := h.Fake.Shipment(awb)
	if assert.NotNil(t, sh.NextAttempt) {
		assert.Equal(t, "afternoon", sh.NextAttempt.Slot)
	}

	r = nlu.Parse(days, nlu.Context{})
	require.True(t, r.SeveralDates, r.Reasons)
	require.Nil(t, r.Slot)
	h2 := enginetest.New(t, enginetest.Options{LLM: f, LLMMode: engine.LLMModeFallback})
	_, id2 := startConv(h2, tms.ReasonCustomerNotReachable)
	h2.Send(id2, days)
	assert.False(t, hasCheck(lastTrace(t, h2, id2), "rules_vs_llm", false))
	assert.Contains(t, h2.Get(id2).Messages[len(h2.Get(id2).Messages)-1].Text, "Fri, 25 Dec")
}

// slowProvider blocks every call until its context ends.
type slowProvider struct{ llm.Provider }

func (slowProvider) Extract(ctx context.Context, _ llm.ExtractRequest) (llm.ExtractResponse, error) {
	<-ctx.Done()
	return llm.ExtractResponse{}, ctx.Err()
}

func (slowProvider) Reply(ctx context.Context, _ llm.ReplyRequest) (llm.ReplyResponse, error) {
	<-ctx.Done()
	return llm.ReplyResponse{}, ctx.Err()
}

// LLM errors and timeouts fall back to the rules + template path, and the
// turn stays inside the LLM budget.
func TestLLMErrorAndTimeoutUseTemplates(t *testing.T) {
	t.Run("error", func(t *testing.T) {
		f := llmfake.New().OnError("", "", &llm.ProviderError{Provider: "fake", StatusCode: 503, Err: errors.New("overloaded")})
		h := enginetest.New(t, enginetest.Options{LLM: f, LLMMode: engine.LLMModeFallback})
		n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
		id, _ := h.Start(n.AWB)
		r := h.Send(id, "kal 5 baje") // rules: tomorrow, slot missing
		require.Len(t, r, 1)
		st := h.Get(id)
		assert.Equal(t, "ASK_SLOT", st.Messages[len(st.Messages)-1].TemplateID)
		tr := lastTrace(t, h, id)
		require.NotNil(t, tr.LLM)
		assert.Contains(t, tr.LLM.Error, "503")
		assert.False(t, tr.LLM.Used)
		r = h.Send(id, "Who won the cricket match?")
		require.NotEmpty(t, r)
		st = h.Get(id)
		assert.Contains(t, templatesOf(st), "REDIRECT")
		rows, err := store.ListLLMCalls(t.Context(), h.Pool, id)
		require.NoError(t, err)
		require.NotEmpty(t, rows)
		assert.Contains(t, rows[0].Error, "503")
	})
	t.Run("timeout", func(t *testing.T) {
		h := enginetest.New(t, enginetest.Options{LLM: slowProvider{llmfake.New()}, LLMMode: engine.LLMModeAlways,
			LLMTimeout: 400 * time.Millisecond, LLMMinBudget: 100 * time.Millisecond})
		n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
		id, _ := h.Start(n.AWB)
		start := time.Now()
		r := h.Send(id, "tomorrow evening")
		elapsed := time.Since(start)
		require.Len(t, r, 1)
		assert.Contains(t, r[0].Text, "Wed, 23 Dec")
		assert.Less(t, elapsed, 400*time.Millisecond+3*time.Second, "turn latency bounded by the LLM budget")
		tr := lastTrace(t, h, id)
		require.NotNil(t, tr.LLM)
		assert.Contains(t, tr.LLM.Error, "deadline")
		start = time.Now()
		h.Send(id, "yes")
		assert.Less(t, time.Since(start), 400*time.Millisecond+3*time.Second)
		assert.Equal(t, 1, h.Events(n.AWB, tms.EventReattemptScheduled))
	})
	t.Run("budget", func(t *testing.T) {
		f := llmfake.New()
		// 16s deadline - 15s TMS reserve leaves 1s < 2s minimum: skipped.
		h := enginetest.New(t, enginetest.Options{LLM: f, LLMMode: engine.LLMModeFallback, LLMTMSReserve: 15 * time.Second})
		n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
		id, _ := h.Start(n.AWB)
		require.NotEmpty(t, h.Send(id, "kal 5 baje"))
		assert.Empty(t, f.Calls())
		tr := lastTrace(t, h, id)
		require.NotNil(t, tr.LLM)
		assert.Contains(t, tr.LLM.Skipped, "turn budget")
	})
}

// LLM_MODE=off: the provider is never called, whatever the message.
func TestLLMModeOffNeverCalls(t *testing.T) {
	f := llmfake.New().Add(llmfake.Rule{Extract: ext("en", "reschedule", "+1", "evening", 0.9), Reply: "hello"})
	h := enginetest.New(t, enginetest.Options{LLM: f, LLMMode: engine.LLMModeOff})
	n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	id, _ := h.Start(n.AWB)
	for _, m := range []string{"kal nahi parso ho jayega shaam ko", "hmm whenever", "Who won the cricket match?", "tmrw aftrnun"} {
		h.Send(id, m)
	}
	_, err := h.Engine.HandoffSummary(t.Context(), id)
	require.NoError(t, err)
	assert.Empty(t, f.Calls())
	rows, err := store.ListLLMCalls(t.Context(), h.Pool, id)
	require.NoError(t, err)
	assert.Empty(t, rows)
	for _, tr := range traces(t, h, id) {
		assert.Nil(t, tr.LLM)
	}
}

// LLM_MODE=always: called on confident turns too, but confident rules win;
// both readings are in the trace.
func TestLLMModeAlwaysRulesWinWhenConfident(t *testing.T) {
	f := llmfake.New()
	onExtract(f, "tomorrow evening", ext("en", "reschedule", "+2", "morning", 0.95))
	h := enginetest.New(t, enginetest.Options{LLM: f, LLMMode: engine.LLMModeAlways})
	n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	id, _ := h.Start(n.AWB)
	h.Send(id, "tomorrow evening")
	st := h.Get(id)
	require.NotNil(t, st.Outcome)
	assert.Equal(t, "2026-12-23", st.Outcome.Date)
	assert.Equal(t, "evening", st.Outcome.Slot)
	tr := lastTrace(t, h, id)
	assert.True(t, tr.Rules.Confident)
	assert.Equal(t, "2026-12-23", tr.Rules.Date)
	require.NotNil(t, tr.LLM)
	assert.False(t, tr.LLM.Used)
	assert.Equal(t, "always", tr.LLM.Mode)
	assert.Equal(t, "morning", tr.LLM.JSON["slot"])
	assert.True(t, hasCheck(tr, "rules_vs_llm", false))
	assert.Len(t, extractCalls(f), 1)
}

// An unsafe LLM reply (promise) is never sent: the guard rejects it and the
// REDIRECT template goes out. A safe one is sent as free text.
func TestUnsafeLLMReplyNeverSent(t *testing.T) {
	f := llmfake.New()
	onExtract(f, "Who won the cricket match?", ext("en", "off_topic", "", "", 0.95))
	f.OnReply(msgBlock("Who won the cricket match?"), "India won! And as a treat I can give you 50% off and a full refund on this order.")
	f.OnReply(msgBlock("how is the weather there"), "No idea about the weather, sorry! Which day and time should we deliver your order?")
	onExtract(f, "how is the weather there", ext("en", "off_topic", "", "", 0.95))
	h := enginetest.New(t, enginetest.Options{LLM: f, LLMMode: engine.LLMModeFallback})
	n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	id, _ := h.Start(n.AWB)

	r := h.Send(id, "Who won the cricket match?")
	require.NotEmpty(t, r)
	for _, m := range r {
		assert.NotContains(t, m.Text, "50%")
		assert.NotContains(t, strings.ToLower(m.Text), "refund")
	}
	st := h.Get(id)
	assert.Contains(t, templatesOf(st), "REDIRECT")
	tr := lastTrace(t, h, id)
	assert.True(t, hasCheck(tr, "llm_reply", false))

	r = h.Send(id, "how is the weather there")
	require.NotEmpty(t, r)
	assert.Equal(t, "No idea about the weather, sorry! Which day and time should we deliver your order?", r[0].Text)
}

// Tanglish: the templates answer in Tanglish, and the LLM reply path is asked
// for it too (language: tanglish in the reply prompt).
func TestTanglishLLMReplyLanguage(t *testing.T) {
	f := llmfake.New()
	onExtract(f, "enna cricket score sollunga", ext("tanglish", "off_topic", "", "", 0.9))
	f.OnReply("language: tanglish", "Cricket pathi apram pesalaam! Delivery Wed evening ok va? YES nu reply pannunga.")
	h := enginetest.New(t, enginetest.Options{LLM: f, LLMMode: engine.LLMModeFallback})
	n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	id, _ := h.Start(n.AWB)
	r := h.Send(id, "nalaiku saayangalam vaanga")
	require.NotEmpty(t, r)
	assert.Equal(t, nlu.LangTanglish, nlu.Detect(r[0].Text).Code, r[0].Text)
	assert.Equal(t, "tanglish", h.Get(id).Language)

	r = h.Send(id, "enna cricket score sollunga")
	require.NotEmpty(t, r)
	assert.Equal(t, "Cricket pathi apram pesalaam! Delivery Wed evening ok va? YES nu reply pannunga.", r[0].Text)
	var replyPrompts int
	for _, c := range f.Calls() {
		if c.Kind == llm.KindReply {
			replyPrompts++
			assert.Contains(t, c.Prompt, "language: tanglish")
		}
	}
	assert.Equal(t, 1, replyPrompts)
}

// PII never reaches the provider: name and phone are masked in the message
// and in the history the prompt carries. (TestMain re-checks every recorded
// prompt of the whole suite.)
func TestLLMPromptsMasked(t *testing.T) {
	f := llmfake.New().Add(llmfake.Rule{Kind: llm.KindExtract, Extract: ext("en", "reschedule", "+1", "evening", 0.9)})
	h := enginetest.New(t, enginetest.Options{LLM: f, LLMMode: engine.LLMModeFallback})
	n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	id, _ := h.Start(n.AWB)
	h.Send(id, "hmm "+enginetest.CustomerName+" here, call "+n.Customer.Phone+" whenever the thing works for you guys")
	h.Send(id, "my number is +91 "+n.Customer.Phone[:5]+" "+n.Customer.Phone[5:]+" ok, "+strings.Fields(enginetest.CustomerName)[0]+" again")
	calls := f.Calls()
	require.NotEmpty(t, calls)
	for _, c := range calls {
		assert.NotContains(t, c.Prompt, n.Customer.Phone)
		assert.NotContains(t, c.Prompt, n.Customer.Phone[5:])
		for _, tok := range strings.Fields(enginetest.CustomerName) {
			assert.NotContains(t, c.Prompt, tok)
		}
	}
	rows, err := store.ListLLMCalls(t.Context(), h.Pool, id)
	require.NoError(t, err)
	require.NotEmpty(t, rows)
	for _, r := range rows {
		assert.NotContains(t, r.MaskedPrompt, n.Customer.Phone)
		assert.NotContains(t, r.MaskedPrompt, strings.Fields(enginetest.CustomerName)[0])
	}
	assert.Empty(t, enginetest.Canary.Leaks())
}

// What the customer types about themselves is on no order, so the vault has no
// seed for it: another name, a new address and another phone number still never
// reach the provider, nor the trace and the parse kept for the console.
func TestTypedPersonalDataIsMasked(t *testing.T) {
	const typedName, typedStreet, typedPhone = "Fakir", "Testwala Road", "9876500001"
	f := llmfake.New().Add(llmfake.Rule{Kind: llm.KindExtract, Extract: ext("hinglish", "unknown", "", "", 0.2)})
	h := enginetest.New(t, enginetest.Options{LLM: f, LLMMode: engine.LLMModeFallback})
	n := h.NewNDR(tms.ReasonAddressIssue, "hinglish")
	id, _ := h.Start(n.AWB)
	h.Send(id, "yaar office se lautte lautte andhera ho jata hai, mera naam "+typedName+" hai, ghar 221 "+typedStreet+", number "+typedPhone+", uske hisaab se dekh lo")
	h.Send(id, "hmm dekho kya ho sakta hai")
	calls := f.Calls()
	require.GreaterOrEqual(t, len(calls), 2, "the second prompt carries the first message as history")
	// Whole words: a random message id may contain "221".
	secrets := []string{`\b` + typedName + `\b`, `\b221\b`, typedStreet, typedPhone}
	for _, c := range calls {
		for _, s := range secrets {
			assert.NotRegexp(t, s, c.Prompt)
		}
	}
	for _, tr := range traces(t, h, id) {
		raw, err := json.Marshal(tr)
		require.NoError(t, err)
		for _, s := range secrets {
			assert.NotRegexp(t, s, string(raw), "trace")
		}
	}
	rows, err := h.Pool.Query(t.Context(), `SELECT r.result_json::text FROM nlu_results r JOIN messages m ON m.id = r.message_id WHERE m.conversation_id = $1`, id)
	require.NoError(t, err)
	kept, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	require.NotEmpty(t, kept)
	for _, raw := range kept {
		for _, s := range secrets {
			assert.NotRegexp(t, s, raw, "nlu_results")
		}
	}
}

// A phone number the LLM leaves in the address line is dropped before the
// address is read back and written.
func TestLLMAddressLosesThePhoneNumber(t *testing.T) {
	f := llmfake.New()
	h := enginetest.New(t, enginetest.Options{LLM: f, LLMMode: engine.LLMModeFallback})
	n := h.NewNDR(tms.ReasonAddressIssue, "hinglish")
	id, _ := h.Start(n.AWB)
	e := ext("hinglish", "update_address", "", "", 0.95)
	e.Address = llm.ExtractedAddress{Line1: sp("Makan 22, Shivaji Colony, number <PHONE_1>"), Pincode: sp(n.Address.Pincode)}
	f.Add(llmfake.Rule{Kind: llm.KindExtract, Extract: e})
	h.Send(id, "bhai woh jo colony hai na Shivaji wali wahi pe hai apna, 9876500001 pe pooch lena")
	require.NotEmpty(t, f.Calls())
	last := h.Get(id).Messages
	assert.Contains(t, last[len(last)-1].Text, "Makan 22, Shivaji Colony")
	assert.NotContains(t, last[len(last)-1].Text, "9876500001")
}

// The model may write a Hindi landmark in Roman letters; the read-back keeps
// the words the customer used.
func TestLLMAddressKeepsTheCustomersWords(t *testing.T) {
	f := llmfake.New()
	h := enginetest.New(t, enginetest.Options{LLM: f, LLMMode: engine.LLMModeFallback})
	n := h.NewNDR(tms.ReasonAddressIssue, "hi")
	id, _ := h.Start(n.AWB)
	h.Send(id, "मकान 12, शिवाजी कॉलोनी, पिन "+n.Address.Pincode[:5])
	e := ext("hi", "update_address", "", "", 0.95)
	e.Address = llm.ExtractedAddress{Landmark: sp("saraswati school ke saamne wali building"), Pincode: sp(n.Address.Pincode)}
	f.Add(llmfake.Rule{Kind: llm.KindExtract, Extract: e})
	h.Send(id, "माफ़ कीजिए "+n.Address.Pincode+" है, और सरस्वती स्कूल के सामने वाली बिल्डिंग")
	require.NotEmpty(t, f.Calls())
	last := h.Get(id).Messages
	assert.Contains(t, last[len(last)-1].Text, "सरस्वती स्कूल")
	assert.NotContains(t, last[len(last)-1].Text, "saraswati")
}

// The handoff card comes from the LLM when available, unmasked for ops.
func TestLLMHandoffSummary(t *testing.T) {
	f := llmfake.New().OnSummary("", llm.SummaryResponse{Reason: "CUSTOMER_NOT_REACHABLE, collecting", CustomerSaid: "<NAME_1> wants a call",
		Blocked: "asked for a human", SuggestedReply: "Hi, we will call you shortly."})
	h := enginetest.New(t, enginetest.Options{LLM: f, LLMMode: engine.LLMModeFallback})
	n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	id, _ := h.Start(n.AWB)
	h.Send(id, "I am "+enginetest.CustomerName+", connect me to a human")
	s, err := h.Engine.HandoffSummary(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, "asked for a human", s.Blocked)
	assert.Equal(t, "Hi, we will call you shortly.", s.SuggestedReply)
	assert.NotContains(t, s.CustomerSaid, "<NAME_1>", "placeholders restored for ops")
	rows, err := store.ListLLMCalls(t.Context(), h.Pool, id)
	require.NoError(t, err)
	var kinds []string
	for _, r := range rows {
		kinds = append(kinds, r.Purpose)
	}
	assert.Contains(t, kinds, "summary")
}

// After a switch to prepaid, a later re-attempt never says "keep cash ready".
func TestPrepaidThenReattemptNoCash(t *testing.T) {
	h := enginetest.New(t, enginetest.Options{})
	n := h.NewNDR(tms.ReasonCODNotReady, "en")
	id, _ := h.Start(n.AWB)
	h.Send(id, "I will pay online")
	h.Send(id, "yes")
	require.Equal(t, "RESOLVED", h.Get(id).State)
	require.Equal(t, 1, h.Events(n.AWB, tms.EventPaymentLinkSent))

	var texts []string
	texts = append(texts, enginetest.Join(h.Send(id, "please deliver tomorrow evening")))
	texts = append(texts, enginetest.Join(h.Send(id, "yes")))
	st := h.Get(id)
	assert.Contains(t, templatesOf(st), "REATTEMPT_DONE_PREPAID")
	assert.NotContains(t, templatesOf(st), "REATTEMPT_DONE")
	assert.Equal(t, 1, h.Events(n.AWB, tms.EventReattemptScheduled))
	for _, s := range texts {
		assert.NotEmpty(t, s)
		assert.NotContains(t, strings.ToLower(s), "cash")
	}

	// And a COD order still gets the cash line.
	n2 := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	id2, _ := h.Start(n2.AWB)
	h.Send(id2, "tomorrow evening")
	done := enginetest.Join(h.Send(id2, "yes"))
	assert.Contains(t, done, "ready for the courier")
}

// ---- messy phrasing: the fallback path end to end -------------------------------------

type messy struct {
	text, lang, date, slot string // date "+N" or weekday; want = resolved day
	want                   string
}

// Hidden-test-style turns the rules cannot parse confidently (typos,
// code-mixing, two days in one message, colloquial Tamil, emoji, clock
// times). Today is Tue 22 Dec 2026 10:00 IST: +1 = Wed 23, +2 = Thu 24.
var messySet = []messy{
	{"kal nahi parso ho jayega shaam ko", "hinglish", "+2", "evening", "2026-12-24"},
	{"bhai 3 baje ke baad aana kal", "hinglish", "+1", "afternoon", "2026-12-23"},
	{"thrsday aftrnoon wud be gr8", "en", "thursday", "afternoon", "2026-12-24"},
	{"parso subhe 10 baje tak", "hinglish", "+2", "morning", "2026-12-24"},
	{"kal dopeher mein bhej dena 🙏", "hinglish", "+1", "afternoon", "2026-12-23"},
	{"kl shm ko", "hinglish", "+1", "evening", "2026-12-23"},
	{"kal mat aana, parso dopahar me aana", "hinglish", "+2", "afternoon", "2026-12-24"},
	{"office se 6 baje aaunga kal, uske baad", "hinglish", "+1", "evening", "2026-12-23"},
	{"wednesday nahi thursday morning", "hinglish", "thursday", "morning", "2026-12-24"},
	{"kal 11 baje k aas paas", "hinglish", "+1", "morning", "2026-12-23"},
	{"frdy mrng", "en", "friday", "morning", "2026-12-25"},
	{"tommorow evning", "en", "+1", "evening", "2026-12-23"},
	{"कल सुबे", "hi", "+1", "morning", "2026-12-23"},
	{"i'm free on thurs after 4", "en", "thursday", "evening", "2026-12-24"},
	{"come 2day evening if possible", "en", "+0", "evening", "2026-12-22"},
	{"tmrw aftrnun", "en", "+1", "afternoon", "2026-12-23"},
	{"thrs evng", "en", "thursday", "evening", "2026-12-24"},
	{"kal shyam ko", "hinglish", "+1", "evening", "2026-12-23"},
	{"kal sandhya", "hinglish", "+1", "evening", "2026-12-23"},
	{"kal sbh", "hinglish", "+1", "morning", "2026-12-23"},
	{"tomorow 2 baje", "hinglish", "+1", "afternoon", "2026-12-23"},
	{"kal raat nahi, shaam ko", "hinglish", "+1", "evening", "2026-12-23"},
	{"aaj nahi kal subah", "hinglish", "+1", "morning", "2026-12-23"},
	{"nalaiku 4 mani mela", "tanglish", "+1", "evening", "2026-12-23"},
	{"naale saayankalam", "tanglish", "+1", "evening", "2026-12-23"},
	{"நாளைக்கு மத்தியானம்", "ta", "+1", "afternoon", "2026-12-23"},
	{"थर्सडे इवनिंग", "hi", "thursday", "evening", "2026-12-24"},
	{"2mrw noon-ish", "en", "+1", "afternoon", "2026-12-23"},
	{"tmrw anytime after 5", "en", "+1", "evening", "2026-12-23"},
	{"thursdy 4-6", "en", "thursday", "evening", "2026-12-24"},
	{"tomrrow b4 12", "en", "+1", "morning", "2026-12-23"},
	{"kal 😴 subah nahi, dopahar 👍", "hinglish", "+1", "afternoon", "2026-12-23"},
	{"kal office se aake, 7 baje", "hinglish", "+1", "evening", "2026-12-23"},
	{"kal 10-11 ke beech", "hinglish", "+1", "morning", "2026-12-23"},
	{"kal 5 baje", "hinglish", "+1", "evening", "2026-12-23"},
	{"tmrw @ 6", "en", "+1", "evening", "2026-12-23"},
	{"thu 10ish", "en", "thursday", "morning", "2026-12-24"},
	{"nxt day evng", "en", "+1", "evening", "2026-12-23"},
	{"thursday pakka, after 4", "hinglish", "thursday", "evening", "2026-12-24"},
	{"wed afternoon nahi morning", "hinglish", "wednesday", "morning", "2026-12-23"},
	{"nalaiku kalaila illa saayangalam", "tanglish", "+1", "evening", "2026-12-23"},
	{"tomorrow... no wait thursday evening", "en", "thursday", "evening", "2026-12-24"},
}

func TestMessyPhrasingThroughLLMFallback(t *testing.T) {
	require.GreaterOrEqual(t, len(messySet), 30)
	f := llmfake.New()
	for _, m := range messySet {
		onExtract(f, m.text, ext(m.lang, "reschedule", m.date, m.slot, 0.88))
		// The set is only meaningful if the rules alone are not confident.
		r := nlu.Parse(m.text, nlu.Context{Expected: nlu.ExpectDateSlot, ReasonCode: nlu.ReasonNotReachable})
		require.False(t, r.Confident, "rules are confident on %q: not a fallback case", m.text)
	}
	h := enginetest.New(t, enginetest.Options{LLM: f, LLMMode: engine.LLMModeFallback})
	for i, m := range messySet {
		if i > 0 && i%4 == 0 {
			h.FreshTenant()
		}
		n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
		id, _ := h.Start(n.AWB)
		before := len(extractCalls(f))
		r := h.Send(id, m.text)
		require.NotEmpty(t, r, m.text)
		calls := extractCalls(f)
		require.Len(t, calls, before+1, "one LLM extraction for %q", m.text)
		assert.Contains(t, calls[len(calls)-1].Prompt, msgBlock(m.text))

		st := h.Get(id)
		if assert.NotNil(t, st.Outcome, m.text) {
			assert.Equal(t, "CONFIRMING", st.State, m.text)
			assert.Equal(t, m.want, st.Outcome.Date, m.text)
			assert.Equal(t, m.slot, st.Outcome.Slot, m.text)
		}
		tr := lastTrace(t, h, id)
		if assert.NotNil(t, tr.LLM, m.text) {
			assert.True(t, tr.LLM.Used, m.text)
			assert.Equal(t, "CONFIRM", tr.Decision, m.text)
		}
		if i%5 == 0 { // and some all the way to the TMS
			h.Send(id, "yes")
			assert.Equal(t, 1, h.Events(n.AWB, tms.EventReattemptScheduled), m.text)
		}
	}
}
