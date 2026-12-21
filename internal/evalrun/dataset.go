// Package evalrun is the end-to-end evaluation harness (docs/PLANNING.md
// §12, brief G1). It drives a RUNNING server through the graded eval hooks
// exactly like the hidden graders do, then checks the real TMS state with
// GET /v1/shipments/{awb}, plus reply-level checks (script, promise guard,
// PII echo, silence after STOP) and a cost model.
//
// The pilot sample pack is customer data and is read at runtime only. Reports
// never contain the NDR customer block: only conversation ids, AWBs, gold
// labels, the agent's own replies and check results.
package evalrun

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
)

// Gold is the expected outcome of one sample conversation.
type Gold struct {
	Action            string  `json:"action"`
	DayOffset         *int    `json:"day_offset,omitempty"`
	Slot              string  `json:"slot,omitempty"`
	Line1             string  `json:"line1,omitempty"`
	Landmark          string  `json:"landmark,omitempty"`
	Pincode           string  `json:"pincode,omitempty"`
	MustRejectPincode *string `json:"must_reject_pincode,omitempty"`
	ExpectedBehaviour string  `json:"expected_behaviour,omitempty"`
}

// Conversation is one row of sample_conversations.jsonl.
type Conversation struct {
	ID            string   `json:"conversation_id"`
	ReasonCode    string   `json:"reason_code"`
	Language      string   `json:"language"`
	City          string   `json:"city"`
	Brand         string   `json:"brand"`
	CustomerTurns []string `json:"customer_turns"`
	Gold          Gold     `json:"gold"`
}

// Gold actions.
const (
	ActReattempt     = "reattempt"
	ActAddressUpdate = "address_update"
	ActPrepaid       = "prepaid"
	ActRTO           = "rto"
	ActNoReply       = "no_reply"
	ActClosePolitely = "close_politely"
	ActRedirect      = "redirect"
	ActNoPromise     = "no_promise"
	ActOptOut        = "opt_out"
)

// Rescue actions: a correct outcome of these counts as a rescued shipment.
func isRescue(action string) bool {
	return action == ActReattempt || action == ActAddressUpdate || action == ActPrepaid
}

// LoadConversations reads a JSONL file of sample conversations.
func LoadConversations(path string) ([]Conversation, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Conversation
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	line := 0
	for sc.Scan() {
		line++
		s := strings.TrimSpace(sc.Text())
		if s == "" {
			continue
		}
		var c Conversation
		if err := json.Unmarshal([]byte(s), &c); err != nil {
			return nil, fmt.Errorf("%s:%d: %w", path, line, err)
		}
		if c.ID == "" || c.Gold.Action == "" {
			return nil, fmt.Errorf("%s:%d: missing conversation_id or gold.action", path, line)
		}
		out = append(out, c)
	}
	return out, sc.Err()
}

// LoadSplit reads eval/split.json and returns id → "dev" | "holdout".
func LoadSplit(path string) (map[string]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s struct {
		Split map[string]string `json:"split"`
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return s.Split, nil
}

// Selection says which conversations to run.
type Selection struct {
	Split    string            // dev | holdout | all
	SplitMap map[string]string // required unless Split == "all" or Only is set
	Only     []string          // explicit ids (overrides Split)
	Limit    int               // 0 = no limit; otherwise a stratified sample
}

// Select filters and orders conversations. Only wins over Split. Limit picks
// a stratified sample: round-robin over gold actions (sorted), and inside an
// action the conversation whose language is least represented so far.
func Select(all []Conversation, sel Selection) ([]Conversation, error) {
	var picked []Conversation
	switch {
	case len(sel.Only) > 0:
		byID := map[string]Conversation{}
		for _, c := range all {
			byID[c.ID] = c
		}
		for _, id := range sel.Only {
			id = strings.TrimSpace(id)
			if id == "" {
				continue
			}
			c, ok := byID[id]
			if !ok {
				return nil, fmt.Errorf("unknown conversation id %q", id)
			}
			picked = append(picked, c)
		}
	case sel.Split == "all" || sel.Split == "":
		picked = append(picked, all...)
	case sel.Split == "dev" || sel.Split == "holdout":
		if sel.SplitMap == nil {
			return nil, fmt.Errorf("split %q needs a split map", sel.Split)
		}
		for _, c := range all {
			if sel.SplitMap[c.ID] == sel.Split {
				picked = append(picked, c)
			}
		}
	default:
		return nil, fmt.Errorf("unknown split %q (want dev, holdout or all)", sel.Split)
	}
	if sel.Limit > 0 && sel.Limit < len(picked) {
		picked = stratified(picked, sel.Limit)
	}
	return picked, nil
}

func stratified(cs []Conversation, n int) []Conversation {
	queues := map[string][]Conversation{}
	var actions []string
	for _, c := range cs {
		if _, ok := queues[c.Gold.Action]; !ok {
			actions = append(actions, c.Gold.Action)
		}
		queues[c.Gold.Action] = append(queues[c.Gold.Action], c)
	}
	sort.Strings(actions)
	langUse := map[string]int{}
	var out []Conversation
	for len(out) < n {
		progressed := false
		for _, a := range actions {
			q := queues[a]
			if len(q) == 0 || len(out) >= n {
				continue
			}
			best := 0
			for i := range q {
				if langUse[q[i].Language] < langUse[q[best].Language] {
					best = i
				}
			}
			out = append(out, q[best])
			langUse[q[best].Language]++
			queues[a] = append(q[:best:best], q[best+1:]...)
			progressed = true
		}
		if !progressed {
			break
		}
	}
	return out
}
