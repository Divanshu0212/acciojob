package nlu

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// The pilot pack is customer data: it is gitignored and only read at test
// time. Tests that need it skip when it is absent (CI, fresh clones).
var (
	samplesPath = filepath.Join("..", "..", "..", "data", "pilot", "sample_conversations.jsonl")
	splitPath   = filepath.Join("..", "..", "..", "eval", "split.json")
)

type sampleGold struct {
	Action            string  `json:"action"`
	DayOffset         *int    `json:"day_offset"`
	Slot              string  `json:"slot"`
	Line1             string  `json:"line1"`
	Landmark          string  `json:"landmark"`
	Pincode           string  `json:"pincode"`
	MustRejectPincode *string `json:"must_reject_pincode"`
}

type sampleConv struct {
	ID       string     `json:"conversation_id"`
	Reason   string     `json:"reason_code"`
	Language string     `json:"language"`
	City     string     `json:"city"`
	Turns    []string   `json:"customer_turns"`
	Gold     sampleGold `json:"gold"`
}

func loadSamples(t *testing.T) []sampleConv {
	t.Helper()
	f, err := os.Open(samplesPath)
	if err != nil {
		t.Skipf("pilot samples not available (%v); skipping", err)
	}
	defer f.Close()
	var out []sampleConv
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		if len(sc.Bytes()) == 0 {
			continue
		}
		var c sampleConv
		if err := json.Unmarshal(sc.Bytes(), &c); err != nil {
			t.Fatalf("bad sample line: %v", err)
		}
		out = append(out, c)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

type splitFile struct {
	Version    int               `json:"version"`
	StratifyBy []string          `json:"stratify_by"`
	Order      string            `json:"order"`
	Counts     map[string]int    `json:"counts"`
	Split      map[string]string `json:"split"`
}

func loadSplit(t *testing.T) splitFile {
	t.Helper()
	b, err := os.ReadFile(splitPath)
	if err != nil {
		t.Fatalf("eval/split.json missing (generate with GEN_SPLIT=1): %v", err)
	}
	var s splitFile
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	return s
}
