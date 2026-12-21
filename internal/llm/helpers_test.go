package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
)

func ptr[T any](v T) *T { return &v }

// sampleExtraction is a valid extraction for "kal shaam ko bhej do".
func sampleExtraction() Extraction {
	return Extraction{
		Language:   "hinglish",
		Intent:     "reschedule",
		Date:       ExtractedDate{Offset: ptr(1)},
		Slot:       ptr("evening"),
		YesNo:      "none",
		Confidence: 0.92,
		Reason:     "customer asks for tomorrow evening",
	}
}

func sampleExtractionJSON(t *testing.T) string {
	t.Helper()
	b, err := json.Marshal(sampleExtraction())
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func sampleExtractRequest() ExtractRequest {
	return ExtractRequest{
		ConversationID: "conv-1",
		ReasonCode:     nlu.ReasonNotReachable,
		Expected:       nlu.ExpectDateSlot,
		LanguageHint:   nlu.LangHinglish,
		Today:          "Tuesday 2026-12-22",
		History:        []Turn{{Role: RoleAgent, Text: "Namaste <NAME_1>, delivery kab karein?"}},
		Text:           "kal shaam ko bhej do",
	}
}

// capture is a test HTTP server that records request bodies and replies
// from a scripted list (the last entry repeats).
type capture struct {
	t       *testing.T
	srv     *httptest.Server
	mu      sync.Mutex
	bodies  []map[string]any
	headers []http.Header
	paths   []string
	n       atomic.Int32
	replies []reply
}

type reply struct {
	status int
	body   string
	header map[string]string
}

func newCapture(t *testing.T, replies ...reply) *capture {
	c := &capture{t: t, replies: replies}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		c.mu.Lock()
		c.bodies = append(c.bodies, m)
		c.headers = append(c.headers, r.Header.Clone())
		c.paths = append(c.paths, r.URL.Path)
		c.mu.Unlock()
		i := int(c.n.Add(1)) - 1
		if i >= len(c.replies) {
			i = len(c.replies) - 1
		}
		rp := c.replies[i]
		for k, v := range rp.header {
			w.Header().Set(k, v)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(rp.status)
		_, _ = io.WriteString(w, rp.body)
	}))
	t.Cleanup(c.srv.Close)
	return c
}

func (c *capture) calls() int { return int(c.n.Load()) }

func (c *capture) body(i int) map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bodies[i]
}

func (c *capture) header(i int) http.Header {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.headers[i]
}

func (c *capture) path(i int) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.paths[i]
}

// fastGuard keeps retry waits tiny in tests.
func fastGuard() GuardConfig {
	return GuardConfig{Timeout: 3 * time.Second, RetryBackoff: 5 * time.Millisecond, MaxRetryWait: 20 * time.Millisecond}
}

// stubProvider is a minimal programmable provider for guard tests.
type stubProvider struct {
	calls   atomic.Int32
	extract func(ctx context.Context, n int) (ExtractResponse, error)
	reply   string
	summary SummaryResponse
}

func (s *stubProvider) Extract(ctx context.Context, _ ExtractRequest) (ExtractResponse, error) {
	n := int(s.calls.Add(1))
	if s.extract != nil {
		return s.extract(ctx, n)
	}
	return ExtractResponse{Extraction: sampleExtraction(), Provider: "stub", Model: "stub-1"}, nil
}

func (s *stubProvider) Reply(context.Context, ReplyRequest) (ReplyResponse, error) {
	s.calls.Add(1)
	return ReplyResponse{Text: s.reply, Provider: "stub", Model: "stub-1"}, nil
}

func (s *stubProvider) Summarize(context.Context, SummaryRequest) (SummaryResponse, error) {
	s.calls.Add(1)
	r := s.summary
	r.Provider, r.Model = "stub", "stub-1"
	return r, nil
}

func (s *stubProvider) Name() string  { return "stub" }
func (s *stubProvider) Model() string { return "stub-1" }
