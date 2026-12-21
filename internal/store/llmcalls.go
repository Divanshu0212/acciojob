package store

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/Divanshu0212/acciojob/internal/llm"
)

// llmCallKey carries per-call metadata the llm.Recorder cannot know (the
// inbound message a call was made for) from the engine to LLMCallSink. The
// Recorder hands the sink context.WithoutCancel(ctx), which keeps values.
type llmCallKey struct{}

// LLMCallMeta is the metadata attached with WithLLMCallMeta.
type LLMCallMeta struct {
	MessageID string // inbound customer message (uuid) the call was made for
}

// WithLLMCallMeta returns ctx carrying m for the llm_calls row the sink
// writes for calls made with that context.
func WithLLMCallMeta(ctx context.Context, m LLMCallMeta) context.Context {
	return context.WithValue(ctx, llmCallKey{}, m)
}

// LLMCallMetaFrom returns the metadata set by WithLLMCallMeta, if any.
func LLMCallMetaFrom(ctx context.Context) (LLMCallMeta, bool) {
	m, ok := ctx.Value(llmCallKey{}).(LLMCallMeta)
	return m, ok
}

// PurposeOf maps an llm.Kind to the llm_calls.purpose vocabulary of
// migration 0001 (extract | phrase | summary).
func PurposeOf(k llm.Kind) string {
	switch k {
	case llm.KindReply:
		return "phrase"
	case llm.KindSummary:
		return "summary"
	}
	return "extract"
}

// LLMCallSink persists every llm.CallRecord as an llm_calls row (cost meter,
// Privacy page, PII canary). It implements llm.CallSink: build the provider
// with llm.New(cfg, llm.Options{Sink: store.NewLLMCallSink(pool, log)}).
//
// Record is synchronous (the Recorder calls it after each LLM call, outside
// the provider's timeout) and bounded by a short insert timeout; a failed
// insert is logged, never returned: the cost meter must not break a turn.
type LLMCallSink struct {
	q       DBTX
	log     *slog.Logger
	timeout time.Duration
}

// NewLLMCallSink returns a sink writing through q (normally the pool).
// log may be nil.
func NewLLMCallSink(q DBTX, log *slog.Logger) *LLMCallSink {
	if log == nil {
		log = slog.Default()
	}
	return &LLMCallSink{q: q, log: log, timeout: 3 * time.Second}
}

var _ llm.CallSink = (*LLMCallSink)(nil)

// Record implements llm.CallSink.
func (s *LLMCallSink) Record(ctx context.Context, rec llm.CallRecord) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.timeout)
	defer cancel()
	meta, _ := LLMCallMetaFrom(ctx)
	if err := InsertLLMCallRecord(ctx, s.q, rec, meta.MessageID); err != nil {
		s.log.Warn("llm_calls insert failed", "kind", string(rec.Kind), "provider", rec.Provider, "err", err)
	}
}

// InsertLLMCallRecord writes one llm_calls row from a Recorder record.
// conversation_id / message_id must be uuids or empty (stored as NULL).
func InsertLLMCallRecord(ctx context.Context, q DBTX, rec llm.CallRecord, messageID string) error {
	var resp any
	if rec.ResponseJSON != "" && json.Valid([]byte(rec.ResponseJSON)) {
		resp = []byte(rec.ResponseJSON)
	}
	at := rec.At
	if at.IsZero() {
		at = time.Now()
	}
	_, err := q.Exec(ctx, `INSERT INTO llm_calls (conversation_id, message_id, provider, model, purpose, kind,
		input_tokens, cached_tokens, output_tokens, cost_inr, latency_ms, masked_prompt, response_json, error, sent, at)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)`,
		uuidOrNil(rec.ConversationID), uuidOrNil(messageID), orUnknown(rec.Provider), orUnknown(rec.Model),
		PurposeOf(rec.Kind), string(rec.Kind), rec.InputTokens, rec.CachedTokens, rec.OutputTokens, rec.CostINR,
		rec.LatencyMS, emptyNil(rec.MaskedPrompt), resp, emptyNil(rec.Error), rec.Sent, at)
	if err != nil {
		return fmt.Errorf("store: insert llm_call record: %w", err)
	}
	return nil
}

// LLMCallEntry is one llm_calls row, typed (ListLLMCallRows in ops_queries.go is the untyped console view).
type LLMCallEntry struct {
	ID             int64           `json:"id"`
	ConversationID string          `json:"conversation_id,omitempty"`
	MessageID      string          `json:"message_id,omitempty"`
	Provider       string          `json:"provider"`
	Model          string          `json:"model"`
	Purpose        string          `json:"purpose"`
	Kind           string          `json:"kind,omitempty"`
	InputTokens    int64           `json:"input_tokens"`
	CachedTokens   int64           `json:"cached_tokens"`
	OutputTokens   int64           `json:"output_tokens"`
	CostINR        float64         `json:"cost_inr"`
	LatencyMS      int64           `json:"latency_ms"`
	MaskedPrompt   string          `json:"masked_prompt,omitempty"`
	ResponseJSON   json.RawMessage `json:"response_json,omitempty"`
	Error          string          `json:"error,omitempty"`
	Sent           bool            `json:"sent"`
	At             time.Time       `json:"at"`
}

// ListLLMCalls returns a conversation's llm_calls, oldest first ("" = all
// conversations, newest 500).
func ListLLMCalls(ctx context.Context, q DBTX, conversationID string) ([]LLMCallEntry, error) {
	sql := `SELECT id, COALESCE(conversation_id::text, ''), COALESCE(message_id::text, ''), provider, model, purpose,
		COALESCE(kind, ''), input_tokens, cached_tokens, output_tokens, cost_inr::float8, COALESCE(latency_ms, 0),
		COALESCE(masked_prompt, ''), response_json, COALESCE(error, ''), sent, at
		FROM llm_calls`
	var args []any
	if conversationID != "" {
		sql += ` WHERE conversation_id = $1::uuid ORDER BY at, id`
		args = append(args, conversationID)
	} else {
		sql += ` ORDER BY at DESC, id DESC LIMIT 500`
	}
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list llm_calls: %w", err)
	}
	defer rows.Close()
	var out []LLMCallEntry
	for rows.Next() {
		var r LLMCallEntry
		var resp []byte
		if err := rows.Scan(&r.ID, &r.ConversationID, &r.MessageID, &r.Provider, &r.Model, &r.Purpose, &r.Kind,
			&r.InputTokens, &r.CachedTokens, &r.OutputTokens, &r.CostINR, &r.LatencyMS, &r.MaskedPrompt, &resp,
			&r.Error, &r.Sent, &r.At); err != nil {
			return nil, fmt.Errorf("store: scan llm_call: %w", err)
		}
		if len(resp) > 0 {
			r.ResponseJSON = resp
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// LLMCostINR sums cost_inr for a conversation ("" = every conversation).
func LLMCostINR(ctx context.Context, q DBTX, conversationID string) (float64, error) {
	var total float64
	var err error
	if conversationID == "" {
		err = q.QueryRow(ctx, `SELECT COALESCE(SUM(cost_inr), 0)::float8 FROM llm_calls`).Scan(&total)
	} else {
		err = q.QueryRow(ctx, `SELECT COALESCE(SUM(cost_inr), 0)::float8 FROM llm_calls WHERE conversation_id = $1::uuid`,
			conversationID).Scan(&total)
	}
	if err != nil {
		return 0, fmt.Errorf("store: llm cost: %w", err)
	}
	return total, nil
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}

// uuidOrNil returns s when it looks like a uuid, else nil: a recorded call
// with a non-uuid conversation id (tests, tools) must not fail the insert.
func uuidOrNil(s string) any {
	if len(s) != 36 || s[8] != '-' || s[13] != '-' || s[18] != '-' || s[23] != '-' {
		return nil
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '-' {
			continue
		}
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return nil
		}
	}
	return s
}
