package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Divanshu0212/acciojob/internal/config"
)

const gemini429Body = `{"error":{"code":429,"message":"Resource has been exhausted (e.g. check quota).","status":"RESOURCE_EXHAUSTED"}}`

func chainConfig() config.Config {
	return config.Config{
		LLMMode: config.LLMModeFallback, LLMProvider: "gemini,groq",
		GeminiAPIKey: fakeKeyA, GeminiAPIKeys: fakeKeyB + "," + fakeKeyA, GroqAPIKeys: fakeKeyQ,
		GeminiModel: "gemini-2.5-flash-lite", GroqModel: "llama-3.1-8b-instant",
		LLMCooldown: time.Minute,
	}
}

func newChainUnderTest(t *testing.T, gem, groq *capture, logs *bytes.Buffer) *Recorder {
	t.Helper()
	clk := newFakeClock()
	p := New(chainConfig(), Options{
		BaseURLs: map[string]string{"gemini": gem.srv.URL, "groq": groq.srv.URL},
		Guard:    fastGuard(), Now: clk.Now, Pool: KeyPoolConfig{MaxWait: 20 * time.Millisecond},
		Logger: slog.New(slog.NewTextHandler(logs, nil)),
	})
	r, ok := p.(*Recorder)
	if !ok {
		t.Fatalf("New = %T", p)
	}
	return r
}

func TestChainFailsOverOn429AndRecordsRealProvider(t *testing.T) {
	gem := newCapture(t, reply{status: 429, body: gemini429Body, header: map[string]string{"Retry-After": "30"}})
	groq := newCapture(t, reply{status: 200, body: groqBody(t, sampleExtractionJSON(t), "stop")})
	var logs bytes.Buffer
	p := newChainUnderTest(t, gem, groq, &logs)
	if p.Name() != "gemini,groq" || p.Model() != "gemini-2.5-flash-lite" {
		t.Fatalf("chain name/model = %s/%s", p.Name(), p.Model())
	}

	resp, err := p.Extract(context.Background(), sampleExtractRequest())
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if resp.Provider != "groq" || resp.Model != "llama-3.1-8b-instant" || resp.Intent != "reschedule" {
		t.Fatalf("resp = %+v", resp)
	}
	if gem.calls() != 2 || groq.calls() != 1 {
		t.Fatalf("calls gemini=%d groq=%d (want both gemini keys tried, then groq)", gem.calls(), groq.calls())
	}
	recs := p.Records()
	if len(recs) != 1 || recs[0].Provider != "groq" || recs[0].Model != "llama-3.1-8b-instant" || !recs[0].Sent || recs[0].Error != "" {
		t.Fatalf("records = %+v", recs)
	}

	// Both gemini keys now cool down: the next call goes straight to groq.
	if _, err := p.Extract(context.Background(), sampleExtractRequest()); err != nil {
		t.Fatal(err)
	}
	if gem.calls() != 2 || groq.calls() != 2 {
		t.Fatalf("cooling gemini keys were retried: gemini=%d groq=%d", gem.calls(), groq.calls())
	}
	stats := KeyStatsOf(p)
	if len(stats) != 3 {
		t.Fatalf("stats = %+v", stats)
	}
	for _, s := range stats[:2] {
		if s.Provider != "gemini" || s.State != KeyCooling || s.LastErrorCode != "429" || s.CooldownUntil == nil {
			t.Fatalf("gemini stat = %+v", s)
		}
	}
	if stats[2].Provider != "groq" || stats[2].State != KeyReady || stats[2].Requests1m != 2 || stats[2].RPMLimit != config.DefaultGroqKeyRPM {
		t.Fatalf("groq stat = %+v", stats[2])
	}

	// Key material never shows up anywhere we emit.
	js, _ := json.Marshal(stats)
	rj, _ := json.Marshal(p.Records())
	for _, s := range []string{string(js), string(rj), logs.String(), fmt.Sprintf("%+v", stats)} {
		for _, k := range []string{fakeKeyA, fakeKeyB, fakeKeyQ} {
			if strings.Contains(s, k) {
				t.Fatalf("key material leaked: %s", s)
			}
		}
	}
}

func TestChainEveryProviderExhausted(t *testing.T) {
	gem := newCapture(t, reply{status: 429, body: gemini429Body})
	groq := newCapture(t, reply{status: 503, body: `{"error":{"message":"over capacity"}}`})
	var logs bytes.Buffer
	p := newChainUnderTest(t, gem, groq, &logs)
	_, err := p.Extract(context.Background(), sampleExtractRequest())
	var ce *ChainError
	if !errors.As(err, &ce) || len(ce.Attempts) != 2 {
		t.Fatalf("err = %v", err)
	}
	var pe *ProviderError
	if !errors.As(err, &pe) || pe.Provider != "groq" {
		t.Fatalf("unwrap = %#v", err)
	}
	rec := p.Records()[0]
	if rec.Provider != "groq" || !rec.Sent || !strings.Contains(rec.Error, "gemini") {
		t.Fatalf("record = %+v", rec)
	}
	// Now everything rests: the call fails fast with ErrRateLimited and
	// nothing is sent.
	start := time.Now()
	_, err = p.Extract(context.Background(), sampleExtractRequest())
	if !errors.Is(err, ErrRateLimited) || time.Since(start) > 500*time.Millisecond {
		t.Fatalf("err = %v after %s", err, time.Since(start))
	}
	if rec := p.Records()[1]; rec.Sent {
		t.Fatalf("nothing was sent: %+v", rec)
	}
	for _, k := range []string{fakeKeyA, fakeKeyB, fakeKeyQ} {
		if strings.Contains(err.Error(), k) || strings.Contains(logs.String(), k) {
			t.Fatal("key material leaked")
		}
	}
}

func TestChainDoesNotFailOverOnParseError(t *testing.T) {
	gem := newCapture(t, reply{status: 200, body: geminiBody(t, `not json at all`, "STOP")})
	groq := newCapture(t, reply{status: 200, body: groqBody(t, sampleExtractionJSON(t), "stop")})
	var logs bytes.Buffer
	p := newChainUnderTest(t, gem, groq, &logs)
	resp, err := p.Extract(context.Background(), sampleExtractRequest())
	if !errors.Is(err, ErrBadOutput) {
		t.Fatalf("err = %v", err)
	}
	if resp.Provider != "gemini" || groq.calls() != 0 || gem.calls() != 1 {
		t.Fatalf("provider=%s gemini=%d groq=%d", resp.Provider, gem.calls(), groq.calls())
	}
	if rec := p.Records()[0]; rec.Provider != "gemini" || rec.Model != "gemini-2.5-flash-lite" {
		t.Fatalf("record = %+v", rec)
	}
	// A refusal (safety block) does not fail over either.
	gem2 := newCapture(t, reply{status: 200, body: `{"promptFeedback":{"blockReason":"SAFETY"}}`})
	p = newChainUnderTest(t, gem2, groq, &logs)
	if _, err := p.Reply(context.Background(), ReplyRequest{Text: "hi"}); !errors.Is(err, ErrRefusal) || groq.calls() != 0 {
		t.Fatalf("refusal: %v groq=%d", err, groq.calls())
	}
}

func TestChainFailsOverOnTimeout(t *testing.T) {
	block := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-block:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(slow.Close)
	t.Cleanup(func() { close(block) })
	groq := newCapture(t, reply{status: 200, body: groqBody(t, sampleExtractionJSON(t), "stop")})
	gm := NewGemini(GeminiConfig{APIKey: fakeKeyA, BaseURL: slow.URL})
	gq := NewGroq(GroqConfig{APIKey: fakeKeyQ, BaseURL: groq.srv.URL})
	ch := NewChain(ChainConfig{AttemptShare: 0.3}, gm, gq)
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	resp, err := ch.Extract(ctx, sampleExtractRequest())
	if err != nil || resp.Provider != "groq" {
		t.Fatalf("resp=%+v err=%v", resp, err)
	}
	if resp.Usage.Latency < 300*time.Millisecond {
		t.Fatalf("usage must include the failed attempt's latency: %s", resp.Usage.Latency)
	}
}

func TestFactoryChainAndKeys(t *testing.T) {
	cfg := chainConfig()
	p := New(cfg, Options{})
	r, ok := p.(*Recorder)
	if !ok {
		t.Fatalf("%T", p)
	}
	if got := len(KeyStatsOf(r)); got != 3 {
		t.Fatalf("keys = %d (GEMINI_API_KEY merged with GEMINI_API_KEYS, duplicates dropped)", got)
	}
	// A chain member without keys is skipped.
	cfg.GroqAPIKeys = ""
	p = New(cfg, Options{})
	if p.Name() != "gemini" {
		t.Fatalf("name = %s", p.Name())
	}
	// No member with keys: Noop.
	cfg.GeminiAPIKey, cfg.GeminiAPIKeys = "", ""
	if _, ok := New(cfg, Options{}).(Noop); !ok {
		t.Fatal("want Noop")
	}
}
