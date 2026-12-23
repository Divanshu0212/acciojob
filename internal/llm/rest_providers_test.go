package llm

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
)

func geminiBody(t *testing.T, text, finish string) string {
	t.Helper()
	tb, _ := json.Marshal(text)
	return `{
  "candidates": [{
    "content": {"role": "model", "parts": [{"text": ` + string(tb) + `}]},
    "finishReason": "` + finish + `",
    "index": 0
  }],
  "usageMetadata": {"promptTokenCount": 900, "candidatesTokenCount": 80, "cachedContentTokenCount": 600, "totalTokenCount": 980},
  "modelVersion": "gemini-2.5-flash"
}`
}

// walk visits every map in a decoded JSON tree.
func walk(v any, f func(map[string]any)) {
	switch x := v.(type) {
	case map[string]any:
		f(x)
		for _, c := range x {
			walk(c, f)
		}
	case []any:
		for _, c := range x {
			walk(c, f)
		}
	}
}

func TestGeminiExtractMapping(t *testing.T) {
	c := newCapture(t, reply{status: 200, body: geminiBody(t, sampleExtractionJSON(t), "STOP")})
	g := NewGemini(GeminiConfig{APIKey: "g-key", BaseURL: c.srv.URL})
	resp, err := g.Extract(context.Background(), sampleExtractRequest())
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if resp.Intent != "reschedule" || resp.Provider != "gemini" || resp.Model != GeminiDefaultModel {
		t.Fatalf("resp = %+v", resp)
	}
	if resp.Usage.InputTokens != 300 || resp.Usage.CachedTokens != 600 || resp.Usage.OutputTokens != 80 || resp.Usage.CostINR != 0 { // no list price for this model
		t.Fatalf("usage = %+v", resp.Usage)
	}
	if c.path(0) != "/v1beta/models/gemini-2.5-flash:generateContent" {
		t.Fatalf("path = %s", c.path(0))
	}
	if c.header(0).Get("x-goog-api-key") != "g-key" {
		t.Fatal("missing x-goog-api-key")
	}
	b := c.body(0)
	gc := b["generationConfig"].(map[string]any)
	if gc["responseMimeType"] != "application/json" {
		t.Fatalf("generationConfig = %v", gc)
	}
	if gc["thinkingConfig"].(map[string]any)["thinkingBudget"].(float64) != 0 {
		t.Fatal("flash should disable thinking")
	}
	rs := gc["responseSchema"].(map[string]any)
	if rs["type"] != "OBJECT" {
		t.Fatalf("schema type = %v", rs["type"])
	}
	props := rs["properties"].(map[string]any)
	slot := props["slot"].(map[string]any)
	if slot["type"] != "STRING" || slot["nullable"] != true || len(slot["enum"].([]any)) != 4 {
		t.Fatalf("slot schema = %v", slot)
	}
	walk(rs, func(m map[string]any) {
		if _, ok := m["additionalProperties"]; ok {
			t.Fatal("gemini schema must not carry additionalProperties")
		}
		if _, ok := m["anyOf"]; ok {
			t.Fatal("gemini schema must not carry anyOf")
		}
	})
	if ord := rs["propertyOrdering"].([]any); ord[0] != "language" {
		t.Fatalf("propertyOrdering = %v", ord)
	}
	sys := b["systemInstruction"].(map[string]any)["parts"].([]any)[0].(map[string]any)["text"]
	if sys != ExtractSystemPrompt {
		t.Fatal("system instruction mismatch")
	}
	if _, ok := b["temperature"]; ok {
		t.Fatal("unexpected temperature")
	}
}

func TestGeminiFinishReasons(t *testing.T) {
	for finish, want := range map[string]error{"MAX_TOKENS": ErrTruncated, "SAFETY": ErrRefusal} {
		c := newCapture(t, reply{status: 200, body: geminiBody(t, `{"lang`, finish)})
		_, err := NewGemini(GeminiConfig{APIKey: "k", BaseURL: c.srv.URL}).Extract(context.Background(), sampleExtractRequest())
		if !errors.Is(err, want) {
			t.Fatalf("%s: err = %v", finish, err)
		}
	}
	c := newCapture(t, reply{status: 200, body: `{"promptFeedback":{"blockReason":"SAFETY"}}`})
	_, err := NewGemini(GeminiConfig{APIKey: "k", BaseURL: c.srv.URL}).Extract(context.Background(), sampleExtractRequest())
	if !errors.Is(err, ErrRefusal) {
		t.Fatalf("blocked prompt: err = %v", err)
	}
}

func TestGeminiReplyPlainText(t *testing.T) {
	c := newCapture(t, reply{status: 200, body: geminiBody(t, "नमस्ते! डिलीवरी किस दिन करें?", "STOP")})
	resp, err := NewGemini(GeminiConfig{APIKey: "k", BaseURL: c.srv.URL, Model: "gemini-2.0-flash-lite"}).
		Reply(context.Background(), ReplyRequest{Language: nlu.LangHindi, Text: "hello"})
	if err != nil || !strings.Contains(resp.Text, "डिलीवरी") {
		t.Fatalf("reply = %q, %v", resp.Text, err)
	}
	gc := c.body(0)["generationConfig"].(map[string]any)
	if _, ok := gc["responseSchema"]; ok {
		t.Fatal("reply must not send a schema")
	}
	if _, ok := gc["thinkingConfig"]; ok {
		t.Fatal("non-2.5-flash model must not get a thinking budget")
	}
	if !strings.Contains(c.path(0), "gemini-2.0-flash-lite") {
		t.Fatalf("model not honoured: %s", c.path(0))
	}
}

func groqBody(t *testing.T, text, finish string) string {
	t.Helper()
	tb, _ := json.Marshal(text)
	return `{
  "id": "chatcmpl-1", "object": "chat.completion", "model": "openai/gpt-oss-20b",
  "choices": [{"index": 0, "message": {"role": "assistant", "content": ` + string(tb) + `}, "finish_reason": "` + finish + `"}],
  "usage": {"prompt_tokens": 700, "completion_tokens": 120, "total_tokens": 820, "prompt_tokens_details": {"cached_tokens": 200}}
}`
}

func TestGroqExtractJSONSchema(t *testing.T) {
	c := newCapture(t, reply{status: 200, body: groqBody(t, sampleExtractionJSON(t), "stop")})
	g := NewGroq(GroqConfig{APIKey: "gq-key", BaseURL: c.srv.URL + "/openai/v1"})
	resp, err := g.Extract(context.Background(), sampleExtractRequest())
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if resp.Intent != "reschedule" || resp.Usage.InputTokens != 500 || resp.Usage.CachedTokens != 200 || resp.Usage.OutputTokens != 120 || resp.Usage.CostINR != 0 { // no list price for this model
		t.Fatalf("resp = %+v", resp)
	}
	if c.path(0) != "/openai/v1/chat/completions" || c.header(0).Get("Authorization") != "Bearer gq-key" {
		t.Fatalf("path=%s auth=%s", c.path(0), c.header(0).Get("Authorization"))
	}
	b := c.body(0)
	if b["model"] != GroqDefaultModel || b["reasoning_effort"] != "low" {
		t.Fatalf("body = %v", b)
	}
	rf := b["response_format"].(map[string]any)
	js := rf["json_schema"].(map[string]any)
	if rf["type"] != "json_schema" || js["strict"] != true || js["schema"].(map[string]any)["additionalProperties"] != false {
		t.Fatalf("response_format = %v", rf)
	}
	msgs := b["messages"].([]any)
	if msgs[0].(map[string]any)["role"] != "system" || msgs[0].(map[string]any)["content"] != ExtractSystemPrompt {
		t.Fatal("system message mismatch")
	}
}

func TestGroqFallsBackToJSONObject(t *testing.T) {
	c := newCapture(t,
		reply{status: 400, body: `{"error":{"message":"response_format` + "`json_schema`" + ` is not supported with this model","type":"invalid_request_error"}}`},
		reply{status: 200, body: groqBody(t, "```json\n"+sampleExtractionJSON(t)+"\n```", "stop")},
	)
	g := NewGroq(GroqConfig{APIKey: "k", BaseURL: c.srv.URL, Model: "llama-3.3-70b-versatile"})
	resp, err := g.Extract(context.Background(), sampleExtractRequest())
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if resp.Intent != "reschedule" || c.calls() != 2 {
		t.Fatalf("intent=%s calls=%d", resp.Intent, c.calls())
	}
	b1 := c.body(1)
	if b1["response_format"].(map[string]any)["type"] != "json_object" {
		t.Fatalf("fallback format = %v", b1["response_format"])
	}
	if _, ok := b1["reasoning_effort"]; ok {
		t.Fatal("non gpt-oss model must not get reasoning_effort")
	}
	sys := b1["messages"].([]any)[0].(map[string]any)["content"].(string)
	if !strings.Contains(sys, `"ghost_dispute"`) {
		t.Fatal("json_object fallback must embed the schema in the system prompt")
	}
	// Next call skips json_schema entirely.
	if _, err := g.Extract(context.Background(), sampleExtractRequest()); err != nil {
		t.Fatal(err)
	}
	if c.calls() != 3 || c.body(2)["response_format"].(map[string]any)["type"] != "json_object" {
		t.Fatalf("calls=%d", c.calls())
	}
}

func TestGroqFinishReasonsAndErrors(t *testing.T) {
	c := newCapture(t, reply{status: 200, body: groqBody(t, `{"lang`, "length")})
	if _, err := NewGroq(GroqConfig{APIKey: "k", BaseURL: c.srv.URL}).Extract(context.Background(), sampleExtractRequest()); !errors.Is(err, ErrTruncated) {
		t.Fatalf("length: %v", err)
	}
	c = newCapture(t, reply{status: 429, body: `{"error":{"message":"Rate limit reached","type":"tokens"}}`, header: map[string]string{"retry-after": "7"}})
	_, err := NewGroq(GroqConfig{APIKey: "k", BaseURL: c.srv.URL}).Extract(context.Background(), sampleExtractRequest())
	var pe *ProviderError
	if !errors.As(err, &pe) || !pe.Retryable || pe.RetryAfter.Seconds() != 7 {
		t.Fatalf("429: %#v", err)
	}
}

func TestGroqSummaryAndReply(t *testing.T) {
	sum := `{"reason":"COD_NOT_READY","customer_said":"Will pay next week","blocked":"Date beyond window","suggested_reply":"We can deliver within the next few days. Which day suits you?"}`
	c := newCapture(t, reply{status: 200, body: groqBody(t, sum, "stop")})
	s, err := NewGroq(GroqConfig{APIKey: "k", BaseURL: c.srv.URL}).Summarize(context.Background(), SummaryRequest{Language: nlu.LangEnglish})
	if err != nil || s.Blocked != "Date beyond window" {
		t.Fatalf("summary = %+v, %v", s, err)
	}
	c = newCapture(t, reply{status: 200, body: groqBody(t, "Sure. Which day should we deliver?", "stop")})
	r, err := NewGroq(GroqConfig{APIKey: "k", BaseURL: c.srv.URL}).Reply(context.Background(), ReplyRequest{Language: nlu.LangEnglish})
	if err != nil || r.Text == "" {
		t.Fatalf("reply = %+v, %v", r, err)
	}
	if _, ok := c.body(0)["response_format"]; ok {
		t.Fatal("reply must not set response_format")
	}
}
