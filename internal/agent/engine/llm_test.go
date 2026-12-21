package engine_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/agent/engine"
	"github.com/Divanshu0212/acciojob/internal/agent/engine/enginetest"
	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

// recordingLLM answers every extraction with "tomorrow evening" and
// records what it was sent.
type recordingLLM struct {
	mu      sync.Mutex
	inputs  []string
	replies int
}

func (r *recordingLLM) Extract(_ context.Context, in engine.FallbackInput) (nlu.Result, engine.Usage, error) {
	r.mu.Lock()
	r.inputs = append(r.inputs, in.Text)
	for _, h := range in.History {
		r.inputs = append(r.inputs, h.Text)
	}
	r.mu.Unlock()
	one, slot := 1, "evening"
	return nlu.Result{Intents: []nlu.Intent{{Name: nlu.IntentReschedule, Score: 0.9}}, Date: &nlu.DateExpr{Offset: &one},
		Slot: &slot, YesNo: nlu.NoAnswer, Confident: true}, engine.Usage{Provider: "fake", Model: "fake-1"}, nil
}

func (r *recordingLLM) Reply(_ context.Context, in engine.ReplyInput) (string, engine.Usage, error) {
	r.mu.Lock()
	r.replies++
	r.inputs = append(r.inputs, in.Text, in.Steer)
	r.mu.Unlock()
	return "I can only help with your delivery here, and I can give you 50% off!", engine.Usage{Provider: "fake"}, nil
}

func (r *recordingLLM) Summarize(context.Context, engine.SummaryInput) (engine.Summary, engine.Usage, error) {
	return engine.Summary{Reason: "r"}, engine.Usage{}, nil
}

func TestLLMFallbackMaskedAndGuarded(t *testing.T) {
	llm := &recordingLLM{}
	h := enginetest.New(t, enginetest.Options{Fallback: llm, LLMMode: engine.LLMModeFallback})
	n := h.NewNDR(tms.ReasonCustomerNotReachable, "en")
	id, _ := h.Start(n.AWB)

	// Confident rules: no LLM call.
	h.Send(id, "tomorrow morning")
	assert.Empty(t, llm.inputs)

	// Unclear message carrying PII: the LLM sees it masked; its reading drives the reply.
	r := h.Send(id, "hmm "+enginetest.CustomerName+" here, call "+n.Customer.Phone+" whenever the thing works for you guys")
	require.NotEmpty(t, r)
	assert.Contains(t, r[0].Text, "Wed, 23 Dec")
	assert.Contains(t, r[0].Text, "evening")
	require.NotEmpty(t, llm.inputs)
	for _, in := range llm.inputs {
		assert.NotContains(t, in, n.Customer.Phone)
		assert.NotContains(t, in, strings.Fields(enginetest.CustomerName)[0])
	}

	// An LLM-phrased redirect that promises a discount never reaches the customer.
	r = h.Send(id, "Who won the cricket match?")
	require.NotEmpty(t, r)
	for _, m := range r {
		assert.NotContains(t, m.Text, "50%")
	}
	assert.Equal(t, 1, llm.replies)

	// LLM_MODE=off: never called.
	off := &recordingLLM{}
	h2 := enginetest.New(t, enginetest.Options{Fallback: off, LLMMode: engine.LLMModeOff})
	n2 := h2.NewNDR(tms.ReasonCustomerNotReachable, "en")
	id2, _ := h2.Start(n2.AWB)
	h2.Send(id2, "hmm whenever the thing works for you guys")
	h2.Send(id2, "Who won the cricket match?")
	assert.Empty(t, off.inputs)
}
