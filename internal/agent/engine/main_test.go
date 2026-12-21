package engine_test

import (
	"fmt"
	"os"
	"testing"

	"github.com/Divanshu0212/acciojob/internal/agent/engine/enginetest"
)

// TestMain runs the PII canary over the whole engine test suite: every
// prompt and response any harness LLM recorded is checked against every
// name / phone / address line seeded into a harness NDR (§5.5).
func TestMain(m *testing.M) {
	code := m.Run()
	if leaks := enginetest.Canary.Leaks(); len(leaks) > 0 {
		fmt.Fprintf(os.Stderr, "PII canary FAILED: %d leak(s) in recorded LLM payloads:\n", len(leaks))
		for _, l := range leaks {
			fmt.Fprintln(os.Stderr, "  "+l)
		}
		code = 1
	} else if testing.Verbose() {
		fmt.Fprintf(os.Stderr, "PII canary: %d recorded LLM calls, no seeded PII\n", enginetest.Canary.Count())
	}
	os.Exit(code)
}
