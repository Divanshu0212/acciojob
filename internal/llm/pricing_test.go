package llm

import (
	"bytes"
	"context"
	"log/slog"
	"math"
	"strings"
	"testing"

	"github.com/Divanshu0212/acciojob/internal/config"
)

func near(t *testing.T, what string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-9 {
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
}

// One million tokens of each kind cost the list price times the rate.
func TestListPricingPerMillion(t *testing.T) {
	p := ListPricing()
	const m = 1_000_000
	for _, tc := range []struct {
		model               string
		in, cached, outputs float64 // USD per million tokens
	}{
		{"openai/gpt-oss-120b", 0.33, 0.17, 0.71},
		{"gemini-3.1-flash-lite", 0.25, 0.025, 1.50},
	} {
		near(t, tc.model+" input", p.CostINR(tc.model, Usage{InputTokens: m}), tc.in*DefaultUSDToINR)
		near(t, tc.model+" cached", p.CostINR(tc.model, Usage{CachedTokens: m}), tc.cached*DefaultUSDToINR)
		near(t, tc.model+" output", p.CostINR(tc.model, Usage{OutputTokens: m}), tc.outputs*DefaultUSDToINR)
	}
	near(t, "unknown model", p.CostINR("no-such-model", Usage{InputTokens: m}), 0)
}

// Calls through the configured provider are priced with USD_INR.
func TestFactoryPricesWithConfiguredRate(t *testing.T) {
	c := newCapture(t, reply{status: 200, body: groqBody(t, sampleExtractionJSON(t), "stop")})
	var logs bytes.Buffer
	cfg := config.Config{LLMProvider: "groq", LLMMode: "fallback", GroqAPIKey: "k", GroqModel: "openai/gpt-oss-120b", USDToINR: 100}
	opts := Options{BaseURL: c.srv.URL, Logger: slog.New(slog.NewTextHandler(&logs, nil))}
	resp, err := New(cfg, opts).Extract(context.Background(), sampleExtractRequest())
	if err != nil {
		t.Fatal(err)
	}
	near(t, "cost", resp.Usage.CostINR, (500*0.33+200*0.17+120*0.71)/1e6*100)
	if logs.Len() != 0 {
		t.Fatalf("unexpected log: %s", logs.String())
	}

	cfg.GroqModel = "some/other-model"
	New(cfg, opts)
	if !strings.Contains(logs.String(), "no list price") || !strings.Contains(logs.String(), "some/other-model") {
		t.Fatalf("want a warning for a model without a price, got %q", logs.String())
	}
}

func TestConfiguredPrices(t *testing.T) {
	cfg := config.Config{LLMProvider: "groq,gemini,anthropic", LLMMode: "fallback", USDToINR: 100,
		GroqAPIKey: "k", GroqModel: "openai/gpt-oss-120b", GeminiAPIKey: "k", GeminiModel: "gemini-3.1-flash-lite"}
	got := ConfiguredPrices(cfg)
	if len(got) != 2 || got[0].Provider != "groq" || got[1].Model != "gemini-3.1-flash-lite" {
		t.Fatalf("want groq then gemini (anthropic has no key), got %+v", got)
	}
	near(t, "gemini input", got[1].InputINR, 25)
	near(t, "gemini cached", got[1].CachedInputINR, 2.5)
	near(t, "gemini output", got[1].OutputINR, 150)
	cfg.LLMMode = "off"
	if got := ConfiguredPrices(cfg); len(got) != 0 {
		t.Fatalf("LLM off: want none, got %+v", got)
	}
}
