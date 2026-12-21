package llm

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
)

// anthropicBody builds a realistic Messages API response.
func anthropicBody(t *testing.T, text, stopReason, stopDetails string) string {
	t.Helper()
	if stopDetails == "" {
		stopDetails = "null"
	}
	content := `[]`
	if text != "" {
		tb, _ := json.Marshal(text)
		content = `[{"type":"text","text":` + string(tb) + `,"citations":null}]`
	}
	return `{
  "id": "msg_01XFDUDYJgAACzvnptvVoYEL",
  "type": "message",
  "role": "assistant",
  "model": "claude-haiku-5-5",
  "content": ` + content + `,
  "stop_reason": "` + stopReason + `",
  "stop_sequence": null,
  "stop_details": ` + stopDetails + `,
  "container": null,
  "usage": {
    "input_tokens": 312,
    "cache_creation_input_tokens": 0,
    "cache_read_input_tokens": 1200,
    "cache_creation": {"ephemeral_5m_input_tokens": 0, "ephemeral_1h_input_tokens": 0},
    "output_tokens": 95,
    "service_tier": "standard"
  }
}`
}

func newTestAnthropic(c *capture) *Anthropic {
	return NewAnthropic(AnthropicConfig{APIKey: "test-key", BaseURL: c.srv.URL})
}

func TestAnthropicExtractParsesAndPrices(t *testing.T) {
	t.Setenv("ANTHROPIC_BASE_URL", "http://127.0.0.1:1") // must be ignored
	c := newCapture(t, reply{status: 200, body: anthropicBody(t, sampleExtractionJSON(t), "end_turn", "")})
	p := newTestAnthropic(c)

	resp, err := p.Extract(context.Background(), sampleExtractRequest())
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if resp.Intent != "reschedule" || resp.Slot == nil || *resp.Slot != "evening" || *resp.Date.Offset != 1 {
		t.Fatalf("bad extraction: %+v", resp.Extraction)
	}
	if resp.Provider != "anthropic" || resp.Model != "claude-haiku-5-5" {
		t.Fatalf("provider/model = %s/%s", resp.Provider, resp.Model)
	}
	u := resp.Usage
	if u.InputTokens != 312 || u.CachedTokens != 1200 || u.OutputTokens != 95 {
		t.Fatalf("usage = %+v", u)
	}
	// (312*0.10 + 1200*0.01 + 95*0.50) USD/MTok * 92.4
	want := (312*0.10 + 1200*0.01 + 95*0.50) / 1e6 * 92.4
	if math.Abs(u.CostINR-want) > 1e-12 {
		t.Fatalf("cost = %v, want %v", u.CostINR, want)
	}
	if c.calls() != 1 || c.path(0) != "/v1/messages" {
		t.Fatalf("calls=%d path=%s", c.calls(), c.path(0))
	}
	if got := c.header(0).Get("X-Api-Key"); got != "test-key" {
		t.Fatalf("x-api-key = %q", got)
	}
}

func TestAnthropicRequestBody(t *testing.T) {
	c := newCapture(t, reply{status: 200, body: anthropicBody(t, sampleExtractionJSON(t), "end_turn", "")})
	if _, err := newTestAnthropic(c).Extract(context.Background(), sampleExtractRequest()); err != nil {
		t.Fatal(err)
	}
	b := c.body(0)
	if b["model"] != "claude-haiku-5-5" {
		t.Fatalf("model = %v", b["model"])
	}
	for _, k := range []string{"temperature", "top_p", "top_k", "tool_choice", "tools", "thinking"} {
		if _, ok := b[k]; ok {
			t.Fatalf("request must not set %q", k)
		}
	}
	sys, _ := b["system"].([]any)
	if len(sys) != 1 {
		t.Fatalf("system = %v", b["system"])
	}
	s0 := sys[0].(map[string]any)
	if s0["text"] != ExtractSystemPrompt {
		t.Fatal("system text is not the static extraction prompt")
	}
	cc, _ := s0["cache_control"].(map[string]any)
	if cc["type"] != "ephemeral" {
		t.Fatalf("cache_control = %v", s0["cache_control"])
	}
	oc, _ := b["output_config"].(map[string]any)
	if oc["effort"] != "low" {
		t.Fatalf("effort = %v", oc["effort"])
	}
	f, _ := oc["format"].(map[string]any)
	if f["type"] != "json_schema" {
		t.Fatalf("format = %v", oc["format"])
	}
	schema, _ := f["schema"].(map[string]any)
	if schema["additionalProperties"] != false {
		t.Fatalf("schema not strict: %v", schema)
	}
	props, _ := schema["properties"].(map[string]any)
	if _, ok := props["ghost_dispute"]; !ok {
		t.Fatal("schema missing ghost_dispute")
	}
	msgs, _ := b["messages"].([]any)
	if len(msgs) != 1 || msgs[0].(map[string]any)["role"] != "user" {
		t.Fatalf("messages must be exactly one user turn (no prefill): %v", msgs)
	}
	userText := msgs[0].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(userText, "<customer_message>\nkal shaam ko bhej do\n</customer_message>") {
		t.Fatalf("user content = %q", userText)
	}
}

func TestAnthropicReplyHasNoFormat(t *testing.T) {
	c := newCapture(t, reply{status: 200, body: anthropicBody(t, "Ji, samajh gaye. Delivery kal kis time karein?", "end_turn", "")})
	resp, err := newTestAnthropic(c).Reply(context.Background(), ReplyRequest{Language: nlu.LangHinglish, Text: "cricket score?", Steer: "Delivery kab karein?"})
	if err != nil || resp.Text == "" {
		t.Fatalf("Reply: %v %q", err, resp.Text)
	}
	oc := c.body(0)["output_config"].(map[string]any)
	if _, ok := oc["format"]; ok {
		t.Fatal("reply must not request a JSON format")
	}
	if oc["effort"] != "low" {
		t.Fatalf("effort = %v", oc["effort"])
	}
}

func TestAnthropicSummarize(t *testing.T) {
	sum := `{"reason":"ADDRESS_ISSUE, collecting address","customer_said":"Gave street but no pincode","blocked":"Pincode missing after two asks","suggested_reply":"Kripya apna 6 ankon ka pincode bhejiye."}`
	c := newCapture(t, reply{status: 200, body: anthropicBody(t, sum, "end_turn", "")})
	resp, err := newTestAnthropic(c).Summarize(context.Background(), SummaryRequest{ReasonCode: nlu.ReasonAddressIssue, Language: nlu.LangHinglish})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Lines()[2] != "Pincode missing after two asks" || resp.SuggestedReply == "" || resp.Usage.OutputTokens != 95 {
		t.Fatalf("summary = %+v", resp)
	}
}

func TestAnthropicStopReasons(t *testing.T) {
	cases := []struct {
		name, stop, details string
		want                error
	}{
		{"refusal", "refusal", `{"type":"refusal","category":"cyber","explanation":"declined"}`, ErrRefusal},
		{"refusal_null_category", "refusal", `{"type":"refusal","category":null,"explanation":null}`, ErrRefusal},
		{"max_tokens", "max_tokens", "", ErrTruncated},
		{"context_window", "model_context_window_exceeded", "", ErrTruncated},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Content is a truncated / partial JSON that must never be parsed.
			c := newCapture(t, reply{status: 200, body: anthropicBody(t, `{"language":"en","int`, tc.stop, tc.details)})
			resp, err := newTestAnthropic(c).Extract(context.Background(), sampleExtractRequest())
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if resp.Usage.OutputTokens != 95 {
				t.Fatalf("usage should still be reported for the cost meter: %+v", resp.Usage)
			}
		})
	}
}

func TestAnthropicBadJSON(t *testing.T) {
	c := newCapture(t, reply{status: 200, body: anthropicBody(t, `{"language":"fr","intent":"reschedule"}`, "end_turn", "")})
	_, err := newTestAnthropic(c).Extract(context.Background(), sampleExtractRequest())
	if !errors.Is(err, ErrBadOutput) {
		t.Fatalf("err = %v", err)
	}
}

const anthropic429 = `{"type":"error","error":{"type":"rate_limit_error","message":"Number of request tokens has exceeded your per-minute rate limit"}}`

func TestAnthropic429ThenSuccessRetriedOnceByGuard(t *testing.T) {
	c := newCapture(t,
		reply{status: 429, body: anthropic429, header: map[string]string{"retry-after": "0", "x-should-retry": "true"}},
		reply{status: 200, body: anthropicBody(t, sampleExtractionJSON(t), "end_turn", "")},
	)
	g := NewGuard(newTestAnthropic(c), fastGuard())
	resp, err := g.Extract(context.Background(), sampleExtractRequest())
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if c.calls() != 2 {
		t.Fatalf("calls = %d, want 2 (one retry)", c.calls())
	}
	if resp.Intent != "reschedule" {
		t.Fatalf("intent = %s", resp.Intent)
	}
}

func TestAnthropicErrorsClassified(t *testing.T) {
	cases := []struct {
		status    int
		body      string
		retryable bool
		calls     int
	}{
		{429, anthropic429, true, 2},
		{529, `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`, true, 2},
		{500, `{"type":"error","error":{"type":"api_error","message":"Internal"}}`, true, 2},
		{400, `{"type":"error","error":{"type":"invalid_request_error","message":"bad"}}`, false, 1},
		{401, `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`, false, 1},
	}
	for _, tc := range cases {
		c := newCapture(t, reply{status: tc.status, body: tc.body})
		_, err := NewGuard(newTestAnthropic(c), fastGuard()).Extract(context.Background(), sampleExtractRequest())
		var pe *ProviderError
		if !errors.As(err, &pe) || pe.StatusCode != tc.status || pe.Retryable != tc.retryable {
			t.Fatalf("status %d: err = %#v", tc.status, err)
		}
		if c.calls() != tc.calls {
			t.Fatalf("status %d: calls = %d, want %d", tc.status, c.calls(), tc.calls)
		}
		if strings.Contains(err.Error(), "test-key") {
			t.Fatal("error leaks the API key")
		}
	}
}
