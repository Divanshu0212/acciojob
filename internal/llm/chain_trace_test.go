package llm_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Divanshu0212/acciojob/internal/agent/engine"
	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
	"github.com/Divanshu0212/acciojob/internal/llm"
)

// The Decision Trace usage (engine.LLMFallback) names the provider/model
// that actually answered after a failover, not the chain head.
func TestDecisionTraceShowsAnsweringProvider(t *testing.T) {
	gem := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"quota"}}`)
	}))
	defer gem.Close()
	ext, _ := json.Marshal(`{"language":"hinglish","intent":"reschedule","date":{"offset":1,"iso":null,"weekday":null},"slot":"evening","address":null,"yes_no":"none","confidence":0.9,"reason":"r"}`)
	groq := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":`+string(ext)+`},"finish_reason":"stop"}]}`)
	}))
	defer groq.Close()

	chain := llm.NewChain(llm.ChainConfig{},
		llm.NewGemini(llm.GeminiConfig{Keys: []string{"fake-g-1", "fake-g-2"}, BaseURL: gem.URL, Model: "gemini-2.5-flash-lite"}),
		llm.NewGroq(llm.GroqConfig{APIKey: "fake-q-1", BaseURL: groq.URL, Model: "llama-3.1-8b-instant"}))
	rec := llm.Wrap(chain, llm.Options{}, 0)
	fb := engine.NewLLMFallback(rec, engine.LLMFallbackOptions{Mode: "fallback"})
	res, u, err := fb.Extract(context.Background(), engine.FallbackInput{
		ConversationID: "c1", ReasonCode: nlu.ReasonNotReachable, Expected: nlu.ExpectDateSlot,
		LanguageHint: nlu.LangHinglish, Today: "Tuesday 2026-12-22", Text: "kal shaam ko bhej do",
	})
	if err != nil {
		t.Fatal(err)
	}
	if u.Provider != "groq" || u.Model != "llama-3.1-8b-instant" {
		t.Fatalf("trace usage = %s/%s", u.Provider, u.Model)
	}
	if r := rec.Records(); len(r) != 1 || r[0].Provider != "groq" {
		t.Fatalf("records = %+v", r)
	}
	_ = res
}
