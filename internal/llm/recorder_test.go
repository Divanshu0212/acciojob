package llm_test

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
	"github.com/Divanshu0212/acciojob/internal/config"
	"github.com/Divanshu0212/acciojob/internal/llm"
	"github.com/Divanshu0212/acciojob/internal/llm/llmfake"
	"github.com/Divanshu0212/acciojob/internal/safety"
)

type memSink struct {
	mu   sync.Mutex
	recs []llm.CallRecord
}

func (s *memSink) Record(_ context.Context, r llm.CallRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recs = append(s.recs, r)
}

func TestRecorderCapturesMaskedPrompts(t *testing.T) {
	seed := safety.Seed{Name: "Ravi Kumar", Phone: "9876543210", AddressLine1: "Flat 302, Shanti Apartments, Sector 21", City: "Gurugram"}
	vault := safety.NewVault(seed)
	raw := "Ravi Kumar here, Flat 302 Shanti Apartments near City Mall, 122001. kal shaam bhej do"
	masked := vault.Mask(raw)
	address := regexp.MustCompile(`<ADDR[A-Z_]*_[0-9]+>`).FindString(masked) // what a model copies from its prompt

	fake := llmfake.New().OnExtract("kal shaam", llm.Extraction{
		Language: "hinglish", Intent: "reschedule", YesNo: "none", Confidence: 0.9,
		Date: llm.ExtractedDate{Offset: ptr(1)}, Slot: ptr("evening"),
		Address: llm.ExtractedAddress{Line1: &address},
	})
	sink := &memSink{}
	rec := llm.Wrap(fake, llm.Options{Sink: sink, RecorderSize: 4}, 0)

	req := llm.ExtractRequest{ConversationID: "c1", ReasonCode: nlu.ReasonNotReachable, Expected: nlu.ExpectDateSlot, Today: "Tuesday 2026-12-22", Text: masked}
	resp, err := rec.Extract(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	// Caller unmasks placeholders in the extraction.
	if err := vault.UnmaskInto(&resp.Extraction); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(*resp.Address.Line1, "302") {
		t.Fatalf("unmask failed: %q", *resp.Address.Line1)
	}

	// PII refusal is recorded, re-masked, not sent.
	_, err = rec.Reply(context.Background(), llm.ReplyRequest{ConversationID: "c1", Text: "call me on 9876543210"})
	if !errors.Is(err, llm.ErrPIIInPrompt) {
		t.Fatalf("err = %v", err)
	}

	recs := rec.ForConversation("c1")
	if len(recs) != 2 || len(sink.recs) != 2 {
		t.Fatalf("records = %d, sink = %d", len(recs), len(sink.recs))
	}
	for _, r := range recs {
		for _, secret := range []string{"Ravi", "Kumar", "9876543210", "Flat 302", "302"} {
			if strings.Contains(r.MaskedPrompt, secret) || strings.Contains(r.ResponseJSON, secret) || strings.Contains(r.Error, secret) {
				t.Fatalf("record %d leaks %q: %+v", r.Seq, secret, r)
			}
		}
	}
	if !recs[0].Sent || recs[0].Kind != llm.KindExtract || recs[0].Provider != "fake" || !strings.Contains(recs[0].ResponseJSON, `"intent":"reschedule"`) {
		t.Fatalf("extract record = %+v", recs[0])
	}
	if !strings.Contains(recs[0].MaskedPrompt, "<NAME_") || !strings.Contains(recs[0].MaskedPrompt, "City Mall") || !strings.Contains(recs[0].MaskedPrompt, "122001") {
		t.Fatalf("prompt should carry placeholders, landmark and pincode: %q", recs[0].MaskedPrompt)
	}
	if recs[1].Sent || recs[1].Error == "" || !strings.Contains(recs[1].MaskedPrompt, "<PHONE>") {
		t.Fatalf("refused record = %+v", recs[1])
	}
	// The fake (i.e. the provider) saw only the first call.
	if len(fake.Calls()) != 1 || strings.Contains(fake.Calls()[0].Prompt, "Ravi") {
		t.Fatalf("provider calls = %+v", fake.Calls())
	}

	// Ring buffer keeps the newest RecorderSize records.
	for i := 0; i < 5; i++ {
		_, _ = rec.Extract(context.Background(), llm.ExtractRequest{ConversationID: "c2", Text: "kal shaam"})
	}
	all := rec.Records()
	if len(all) != 4 || all[0].Seq != 4 || all[3].Seq != 7 {
		t.Fatalf("ring = %d records, first seq %d", len(all), all[0].Seq)
	}
}

func TestFakeAndRecorderUnsafeReplyRecorded(t *testing.T) {
	fake := llmfake.New().OnReply("", "we will give you 10% discount")
	rec := llm.Wrap(fake, llm.Options{}, 0)
	resp, err := rec.Reply(context.Background(), llm.ReplyRequest{ConversationID: "c", Language: nlu.LangEnglish, Text: "discount?"})
	if !errors.Is(err, llm.ErrUnsafeReply) || resp.Text == "" {
		t.Fatalf("err = %v resp = %+v", err, resp)
	}
	r := rec.Records()[0]
	if !r.Sent || !strings.Contains(r.ResponseJSON, "discount") || !strings.Contains(r.Error, "unsafe reply") {
		t.Fatalf("record = %+v", r)
	}
}

func TestFakeNoRule(t *testing.T) {
	_, err := llmfake.New().Extract(context.Background(), llm.ExtractRequest{Text: "x"})
	if !errors.Is(err, llmfake.ErrNoRule) {
		t.Fatal(err)
	}
}

func TestFactory(t *testing.T) {
	base := config.Config{LLMMode: config.LLMModeFallback}
	if _, ok := llm.New(base, llm.Options{}).(llm.Noop); !ok {
		t.Fatal("no provider must give Noop")
	}
	off := base
	off.LLMMode, off.LLMProvider, off.AnthropicAPIKey = config.LLMModeOff, config.LLMProviderAnthropic, "k"
	p := llm.New(off, llm.Options{})
	if _, err := p.Extract(context.Background(), llm.ExtractRequest{}); !errors.Is(err, llm.ErrDisabled) {
		t.Fatalf("LLM_MODE=off: %v", err)
	}
	for _, tc := range []struct {
		provider, model, wantModel string
	}{
		{config.LLMProviderAnthropic, "", llm.ModelHaiku},
		{config.LLMProviderAnthropic, llm.ModelSonnet, llm.ModelSonnet},
		{config.LLMProviderGemini, "", llm.GeminiDefaultModel},
		{config.LLMProviderGroq, "llama-3.3-70b-versatile", "llama-3.3-70b-versatile"},
	} {
		c := base
		c.LLMProvider, c.LLMModel = tc.provider, tc.model
		c.AnthropicAPIKey, c.GeminiAPIKey, c.GroqAPIKey = "a", "g", "q"
		p := llm.New(c, llm.Options{})
		if _, ok := p.(*llm.Recorder); !ok || p.Name() != tc.provider || p.Model() != tc.wantModel {
			t.Fatalf("%s: got %T %s/%s", tc.provider, p, p.Name(), p.Model())
		}
	}
	missingKey := base
	missingKey.LLMProvider = config.LLMProviderGroq
	if _, ok := llm.New(missingKey, llm.Options{}).(llm.Noop); !ok {
		t.Fatal("missing key must give Noop")
	}
}

func ptr[T any](v T) *T { return &v }
