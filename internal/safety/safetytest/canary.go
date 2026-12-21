// Package safetytest holds test helpers for the PII canary (PLANNING.md
// §5.5): record every LLM payload and log line a test produces, then assert
// that none of them carries a seeded name, phone, address or any
// regex-layer PII.
package safetytest

import (
	"bytes"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/Divanshu0212/acciojob/internal/safety"
)

// Recorder captures outbound payloads (LLM requests) and log output. It is
// an io.Writer, so it can back a slog handler directly. Safe for concurrent
// use.
type Recorder struct {
	mu       sync.Mutex
	payloads []string
	logs     bytes.Buffer
}

// Record stores one payload (e.g. the JSON body sent to the LLM).
func (r *Recorder) Record(payload string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.payloads = append(r.payloads, payload)
}

// Write implements io.Writer for log output.
func (r *Recorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.logs.Write(p)
}

// Captured returns every payload followed by every log line.
func (r *Recorder) Captured() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := append([]string(nil), r.payloads...)
	for _, line := range strings.Split(r.logs.String(), "\n") {
		if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return out
}

// Leaks returns a description of every PII finding in texts.
func Leaks(texts []string, seeds ...safety.Seed) []string {
	var out []string
	for i, t := range texts {
		for _, f := range safety.Detect(t, seeds...) {
			out = append(out, fmt.Sprintf("text #%d: %s %q", i, f.Kind, f.Text))
		}
	}
	return out
}

// AssertNoPII fails t if any text contains seeded or regex-layer PII. The
// failure message names the kind and the offending text so the leak can be
// traced (tests use fake data only).
func AssertNoPII(t testing.TB, texts []string, seeds ...safety.Seed) {
	t.Helper()
	if leaks := Leaks(texts, seeds...); len(leaks) > 0 {
		t.Errorf("PII canary: %d leak(s):\n  %s", len(leaks), strings.Join(leaks, "\n  "))
	}
}
