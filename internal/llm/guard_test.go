package llm

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
)

func TestPIIRefusalMakesNoHTTPCall(t *testing.T) {
	c := newCapture(t, reply{status: 200, body: anthropicBody(t, sampleExtractionJSON(t), "end_turn", "")})
	g := NewGuard(newTestAnthropic(c), fastGuard())

	for _, text := range []string{
		"mera number 9876543210 hai, kal call karna",
		"call +91 98765 43210",
		"mail me at ravi.k@example.com",
		"aadhaar 2345 6789 0123",
	} {
		req := sampleExtractRequest()
		req.Text = text
		_, err := g.Extract(context.Background(), req)
		if !errors.Is(err, ErrPIIInPrompt) {
			t.Fatalf("%q: err = %v", text, err)
		}
		if strings.Contains(err.Error(), "9876543210") || strings.Contains(err.Error(), "ravi.k") {
			t.Fatal("error message leaks the PII value")
		}
	}
	// PII hiding in history is caught too.
	req := sampleExtractRequest()
	req.History = append(req.History, Turn{Role: RoleCustomer, Text: "9876543210"})
	if _, err := g.Extract(context.Background(), req); !errors.Is(err, ErrPIIInPrompt) {
		t.Fatalf("history PII: %v", err)
	}
	if _, err := g.Reply(context.Background(), ReplyRequest{Text: "9876543210 pe call karo"}); !errors.Is(err, ErrPIIInPrompt) {
		t.Fatalf("reply PII: %v", err)
	}
	if _, err := g.Summarize(context.Background(), SummaryRequest{History: []Turn{{Role: RoleCustomer, Text: "9876543210"}}}); !errors.Is(err, ErrPIIInPrompt) {
		t.Fatalf("summary PII: %v", err)
	}
	if c.calls() != 0 {
		t.Fatalf("HTTP calls = %d, want 0", c.calls())
	}

	// Masked text, pincodes and AWBs pass.
	req = sampleExtractRequest()
	req.Text = "<ADDR_NUM_1>, Shanti Apartments, near City Mall, 560034. AWB DLV46F8100000, call <PHONE_1>"
	if _, err := g.Extract(context.Background(), req); err != nil {
		t.Fatalf("masked prompt refused: %v", err)
	}
	if c.calls() != 1 {
		t.Fatalf("calls = %d", c.calls())
	}
}

func TestUnsafeReply(t *testing.T) {
	cases := map[string]bool{ // reply -> unsafe
		"we will give you 10% discount":                    true,
		"Aapko refund mil jayega, kal delivery karein?":    true,
		"Free delivery milegi! Kab bhejein?":               true,
		"Track it at https://example.com/track":            true,
		"Visit dellivery.in for details. Which day works?": true,
		"": true,
		strings.Repeat("Delivery kab karein? ", 40):        true,
		"Samajh gaye. Delivery kal kis slot mein karein?":  false,
		"நன்றி! எந்த நாள் டெலிவரி செய்யலாம்?":              false,
		"I'm the delivery assistant. Which day suits you?": false,
	}
	for text, unsafe := range cases {
		stub := &stubProvider{reply: text}
		resp, err := NewGuard(stub, fastGuard()).Reply(context.Background(), ReplyRequest{Language: nlu.LangHinglish, Text: "kuch discount do"})
		if unsafe {
			if !errors.Is(err, ErrUnsafeReply) {
				t.Fatalf("%q: err = %v, want ErrUnsafeReply", text, err)
			}
			if text != "" && resp.Text == "" {
				t.Fatalf("%q: response should still be returned for the trace", text)
			}
		} else if err != nil {
			t.Fatalf("%q: unexpected %v", text, err)
		}
	}
}

func TestSummaryUnsafeSuggestionDropped(t *testing.T) {
	stub := &stubProvider{summary: SummaryResponse{Reason: "r", CustomerSaid: "c", Blocked: "b", SuggestedReply: "We will refund you."}}
	s, err := NewGuard(stub, fastGuard()).Summarize(context.Background(), SummaryRequest{})
	if err != nil || s.SuggestedReply != "" || !s.SuggestedReplyBlocked || s.Reason != "r" {
		t.Fatalf("summary = %+v, %v", s, err)
	}
}

func TestGuardTimeout(t *testing.T) {
	stub := &stubProvider{extract: func(ctx context.Context, _ int) (ExtractResponse, error) {
		<-ctx.Done()
		return ExtractResponse{}, ctx.Err()
	}}
	cfg := fastGuard()
	cfg.Timeout = 50 * time.Millisecond
	start := time.Now()
	_, err := NewGuard(stub, cfg).Extract(context.Background(), sampleExtractRequest())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("timeout not enforced")
	}
	// The caller's earlier deadline wins over the guard's default.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	start = time.Now()
	_, _ = NewGuard(stub, GuardConfig{}).Extract(ctx, sampleExtractRequest())
	if time.Since(start) > time.Second {
		t.Fatal("ctx deadline not honoured")
	}
}

func TestGuardRetriesOnlyRetryableOnce(t *testing.T) {
	stub := &stubProvider{extract: func(_ context.Context, n int) (ExtractResponse, error) {
		return ExtractResponse{}, &ProviderError{Provider: "stub", StatusCode: 503, Retryable: true}
	}}
	_, err := NewGuard(stub, fastGuard()).Extract(context.Background(), sampleExtractRequest())
	if !IsRetryable(err) || stub.calls.Load() != 2 {
		t.Fatalf("err=%v calls=%d", err, stub.calls.Load())
	}
	stub = &stubProvider{extract: func(_ context.Context, n int) (ExtractResponse, error) {
		return ExtractResponse{}, ErrBadOutput
	}}
	_, _ = NewGuard(stub, fastGuard()).Extract(context.Background(), sampleExtractRequest())
	if stub.calls.Load() != 1 {
		t.Fatalf("non-retryable retried: %d", stub.calls.Load())
	}
	// Retry-After beyond the remaining deadline: no retry.
	stub = &stubProvider{extract: func(_ context.Context, n int) (ExtractResponse, error) {
		return ExtractResponse{}, &ProviderError{Provider: "stub", StatusCode: 429, Retryable: true, RetryAfter: 10 * time.Second}
	}}
	cfg := fastGuard()
	cfg.Timeout = 200 * time.Millisecond
	cfg.MaxRetryWait = 5 * time.Second
	_, _ = NewGuard(stub, cfg).Extract(context.Background(), sampleExtractRequest())
	if stub.calls.Load() != 1 {
		t.Fatalf("retried past the deadline: %d", stub.calls.Load())
	}
}

func TestGuardTokenBucket(t *testing.T) {
	stub := &stubProvider{}
	cfg := fastGuard()
	cfg.RPM, cfg.Burst = 1, 1
	g := NewGuard(stub, cfg)
	if _, err := g.Extract(context.Background(), sampleExtractRequest()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, err := g.Extract(ctx, sampleExtractRequest())
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("err = %v", err)
	}
	if stub.calls.Load() != 1 {
		t.Fatalf("provider called while rate limited: %d", stub.calls.Load())
	}
}

func TestGuardConcurrencyLimit(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 4)
	stub := &stubProvider{extract: func(ctx context.Context, _ int) (ExtractResponse, error) {
		started <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return ExtractResponse{Extraction: sampleExtraction()}, nil
	}}
	cfg := fastGuard()
	cfg.MaxConcurrent = 1
	g := NewGuard(stub, cfg)
	done := make(chan error, 1)
	go func() {
		_, err := g.Extract(context.Background(), sampleExtractRequest())
		done <- err
	}()
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := g.Extract(ctx, sampleExtractRequest()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("second call should wait for a slot and time out: %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if stub.calls.Load() != 1 {
		t.Fatalf("calls = %d", stub.calls.Load())
	}
}
