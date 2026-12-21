package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// InsertNLUResult records one parse of a message (result_json must be masked).
func InsertNLUResult(ctx context.Context, q DBTX, messageID, source string, result json.RawMessage, confidence float64, latency time.Duration) error {
	_, err := q.Exec(ctx, `INSERT INTO nlu_results (message_id, source, result_json, confidence, latency_ms)
		VALUES ($1, $2, $3, $4, $5)`, messageID, source, []byte(result), confidence, int(latency/time.Millisecond))
	if err != nil {
		return fmt.Errorf("store: insert nlu_result: %w", err)
	}
	return nil
}

// LLMCall is one llm_calls row.
type LLMCall struct {
	ConversationID   string
	MessageID        string
	Provider         string
	Model            string
	Purpose          string // extract | phrase | summary
	InputTokens      int64
	CachedTokens     int64
	OutputTokens     int64
	CostINR          float64
	Latency          time.Duration
	MaskedPromptHash string
	Error            string
	At               time.Time
}

// InsertLLMCall records an LLM call for the cost meter.
func InsertLLMCall(ctx context.Context, q DBTX, c LLMCall) error {
	_, err := q.Exec(ctx, `INSERT INTO llm_calls (conversation_id, message_id, provider, model, purpose, input_tokens,
		cached_tokens, output_tokens, cost_inr, latency_ms, masked_prompt_hash, error, at)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
		emptyNil(c.ConversationID), emptyNil(c.MessageID), c.Provider, c.Model, c.Purpose, c.InputTokens, c.CachedTokens,
		c.OutputTokens, c.CostINR, int(c.Latency/time.Millisecond), emptyNil(c.MaskedPromptHash), emptyNil(c.Error), c.At)
	if err != nil {
		return fmt.Errorf("store: insert llm_call: %w", err)
	}
	return nil
}
