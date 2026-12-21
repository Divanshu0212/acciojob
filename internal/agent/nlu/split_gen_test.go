package nlu

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"sort"
	"testing"
)

// TestGenerateSplit writes eval/split.json: a deterministic 200 dev / 100
// holdout split of the 300 sample conversations, stratified by
// gold.action × language. Within each stratum ids are ordered by
// sha256(conversation_id); the first ⌊n/3⌋ go to holdout, and the remaining
// holdout seats (to reach exactly 100) go to the strata with the largest
// fractional remainder (ties by stratum name). Only ids and labels are
// written, never conversation text.
//
//	GEN_SPLIT=1 go test ./internal/agent/nlu -run TestGenerateSplit
func TestGenerateSplit(t *testing.T) {
	if os.Getenv("GEN_SPLIT") != "1" {
		t.Skip("set GEN_SPLIT=1 to regenerate eval/split.json")
	}
	rows := loadSamples(t)
	const holdoutTotal = 100
	strata := map[string][]string{}
	for _, r := range rows {
		k := r.Gold.Action + "|" + r.Language
		strata[k] = append(strata[k], r.ID)
	}
	keys := make([]string, 0, len(strata))
	for k := range strata {
		keys = append(keys, k)
		ids := strata[k]
		sort.Slice(ids, func(i, j int) bool { return hashID(ids[i]) < hashID(ids[j]) })
	}
	sort.Strings(keys)

	quota := map[string]int{}
	type rem struct {
		key  string
		frac float64
	}
	var rems []rem
	assigned := 0
	for _, k := range keys {
		exact := float64(len(strata[k])) * holdoutTotal / float64(len(rows))
		q := int(exact)
		quota[k] = q
		assigned += q
		rems = append(rems, rem{k, exact - float64(q)})
	}
	sort.SliceStable(rems, func(i, j int) bool { return rems[i].frac > rems[j].frac })
	for i := 0; assigned < holdoutTotal; i++ {
		quota[rems[i].key]++
		assigned++
	}

	out := splitFile{
		Version:    1,
		StratifyBy: []string{"gold.action", "language"},
		Order:      "sha256(conversation_id) within stratum; largest-remainder quotas",
		Counts:     map[string]int{},
		Split:      map[string]string{},
	}
	for _, k := range keys {
		for i, id := range strata[k] {
			label := "dev"
			if i < quota[k] {
				label = "holdout"
			}
			out.Split[id] = label
			out.Counts[label]++
		}
	}
	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(splitPath, append(b, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("wrote %s: %v", splitPath, out.Counts)
}

func hashID(id string) string {
	h := sha256.Sum256([]byte(id))
	return hex.EncodeToString(h[:])
}
