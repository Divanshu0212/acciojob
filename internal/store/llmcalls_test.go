package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/llm"
	"github.com/Divanshu0212/acciojob/internal/llm/llmfake"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/testutil"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

func TestLLMCallSinkPersistsRecords(t *testing.T) {
	pool, _ := testutil.NewPostgres(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 22, 4, 30, 0, 0, time.UTC)

	ten, _, err := store.InsertTenantIfAbsent(ctx, pool, "fp00llm1", []byte{1}, "", now)
	require.NoError(t, err)
	n := tms.NDR{NDRID: "N1", AWB: "DLVLLM1", Brand: "Plum", ReasonCode: tms.ReasonCustomerNotReachable, CODAmount: 499,
		Customer: tms.Customer{Name: "Test Person", Phone: "9000000001"},
		Address:  tms.Address{Line1: "1, Road", City: "Pune", Pincode: "411001"}, Items: []tms.Item{{Name: "Kurta", Qty: 1}}}
	ev, err := store.UpsertNDR(ctx, pool, ten.ID, n, "eval", now)
	require.NoError(t, err)
	c, err := store.InsertConversation(ctx, pool, store.NewConversation{TenantID: ten.ID, NDREventID: ev.ID, AWB: n.AWB,
		Brand: n.Brand, ReasonCode: n.ReasonCode, Channel: "eval", Language: "en", Script: "latin",
		State: store.StateOpened, Expected: "date_slot", Now: now})
	require.NoError(t, err)
	msg, _, err := store.InsertMessage(ctx, pool, store.Message{ConversationID: c.ID, Direction: store.DirectionIn, Channel: "eval",
		Sender: store.SenderCustomer, Text: "kal shaam", MaskedText: "kal shaam", Status: store.MessageReceived, CreatedAt: now})
	require.NoError(t, err)

	sink := store.NewLLMCallSink(pool, nil)
	one := 1
	slot := "evening"
	fake := llmfake.New().
		Add(llmfake.Rule{Kind: llm.KindExtract, Match: "kal shaam", Extract: llm.Extraction{Language: "hinglish", Intent: "reschedule",
			Date: llm.ExtractedDate{Offset: &one}, Slot: &slot, YesNo: "none", Confidence: 0.92},
			Usage: llm.Usage{InputTokens: 900, CachedTokens: 1200, OutputTokens: 80, CostINR: 0.0123, Latency: 420 * time.Millisecond}}).
		OnError(llm.KindReply, "", errors.New("boom"))
	p := llm.Wrap(fake, llm.Options{Sink: sink}, 0)

	cctx := store.WithLLMCallMeta(ctx, store.LLMCallMeta{MessageID: msg.ID})
	_, err = p.Extract(cctx, llm.ExtractRequest{ConversationID: c.ID, Text: "kal shaam", Today: "Tuesday 2026-12-22"})
	require.NoError(t, err)
	_, err = p.Reply(ctx, llm.ReplyRequest{ConversationID: c.ID, Text: "who won?"})
	require.Error(t, err)
	// A PII-bearing prompt is refused locally and still recorded (masked, not sent).
	_, err = p.Extract(ctx, llm.ExtractRequest{ConversationID: c.ID, Text: "call me on 9876543210"})
	require.ErrorIs(t, err, llm.ErrPIIInPrompt)
	// A non-uuid conversation id does not break the insert.
	_, _ = p.Reply(ctx, llm.ReplyRequest{ConversationID: "not-a-uuid", Text: "hi"})

	rows, err := store.ListLLMCalls(ctx, pool, c.ID)
	require.NoError(t, err)
	require.Len(t, rows, 3)
	ex := rows[0]
	assert.Equal(t, "extract", ex.Purpose)
	assert.Equal(t, "extract", ex.Kind)
	assert.Equal(t, "fake", ex.Provider)
	assert.Equal(t, "fake-1", ex.Model)
	assert.Equal(t, msg.ID, ex.MessageID)
	assert.Equal(t, int64(900), ex.InputTokens)
	assert.Equal(t, int64(1200), ex.CachedTokens)
	assert.Equal(t, int64(80), ex.OutputTokens)
	assert.InDelta(t, 0.0123, ex.CostINR, 1e-6)
	assert.Equal(t, int64(420), ex.LatencyMS)
	assert.Contains(t, ex.MaskedPrompt, "<customer_message>\nkal shaam\n</customer_message>")
	assert.Contains(t, string(ex.ResponseJSON), `"intent": "reschedule"`)
	assert.True(t, ex.Sent)
	assert.Empty(t, ex.Error)

	rp := rows[1]
	assert.Equal(t, "phrase", rp.Purpose)
	assert.Equal(t, "reply", rp.Kind)
	assert.Contains(t, rp.Error, "boom")
	assert.Empty(t, rp.ResponseJSON)

	pii := rows[2]
	assert.False(t, pii.Sent)
	assert.NotContains(t, pii.MaskedPrompt, "9876543210")
	assert.Contains(t, pii.Error, "unmasked PII")

	total, err := store.LLMCostINR(ctx, pool, c.ID)
	require.NoError(t, err)
	assert.InDelta(t, 0.0123, total, 1e-6)

	all, err := store.ListLLMCalls(ctx, pool, "")
	require.NoError(t, err)
	assert.Len(t, all, 4)
}
