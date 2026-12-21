package engine_test

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/Divanshu0212/acciojob/internal/agent/datewin"
	"github.com/Divanshu0212/acciojob/internal/agent/engine/enginetest"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

// The pilot pack is customer data: gitignored, read only at test time,
// never copied into committed files. These tests skip when it is absent.
var (
	samplesPath = filepath.Join("..", "..", "..", "data", "pilot", "sample_conversations.jsonl")
	splitPath   = filepath.Join("..", "..", "..", "eval", "split.json")
)

type sampleGold struct {
	Action    string `json:"action"`
	DayOffset *int   `json:"day_offset"`
	Slot      string `json:"slot"`
	Line1     string `json:"line1"`
	Landmark  string `json:"landmark"`
	Pincode   string `json:"pincode"`
}

type sample struct {
	ID       string     `json:"conversation_id"`
	Reason   string     `json:"reason_code"`
	Language string     `json:"language"`
	Turns    []string   `json:"customer_turns"`
	Gold     sampleGold `json:"gold"`
}

func loadSamples(t *testing.T, part string) []sample {
	t.Helper()
	f, err := os.Open(samplesPath)
	if err != nil {
		t.Skipf("pilot samples not available (%v)", err)
	}
	defer f.Close()
	b, err := os.ReadFile(splitPath)
	if err != nil {
		t.Skipf("eval split not available (%v)", err)
	}
	var split struct {
		Split map[string]string `json:"split"`
	}
	if err := json.Unmarshal(b, &split); err != nil {
		t.Fatal(err)
	}
	var out []sample
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		if len(sc.Bytes()) == 0 {
			continue
		}
		var s sample
		if err := json.Unmarshal(sc.Bytes(), &s); err != nil {
			t.Fatal(err)
		}
		if split.Split[s.ID] == part {
			out = append(out, s)
		}
	}
	return out
}

// ndrLanguage maps a sample language to the NDR's preferred_language
// (Hinglish speakers are recorded as "hi" in the feed).
func ndrLanguage(l string) string {
	if l == "hinglish" {
		return "hi"
	}
	return l
}

func wantScript(l string) string {
	switch l {
	case "hi":
		return "devanagari"
	case "ta":
		return "tamil"
	}
	return "latin"
}

type replayStats struct {
	total, ok map[string]int
	misses    []string
}

// replay runs each sample through the eval hooks on a fresh fake-TMS
// tenant and scores the TMS state against gold (§12).
func replay(t *testing.T, samples []sample) replayStats {
	h := enginetest.New(t, enginetest.Options{})
	st := replayStats{total: map[string]int{}, ok: map[string]int{}}
	for _, s := range samples {
		h.FreshTenant() // sandbox NDRs share a phone per tenant; STOP suppresses it
		n := h.NewNDR(s.Reason, ndrLanguage(s.Language))
		id, opener := h.Start(n.AWB)
		var problems []string
		if len(opener) == 0 {
			problems = append(problems, "no opener")
		}
		for i, turn := range s.Turns {
			replies := h.Send(id, turn)
			last := i == len(s.Turns)-1
			if len(replies) == 0 && (!last || s.Gold.Action != "opt_out") {
				problems = append(problems, fmt.Sprintf("turn %d: no reply", i+1))
			}
			for _, r := range replies {
				got := enginetest.Script(r.Text)
				// A bare "STOP" carries no language: the reply stays in the
				// record's language ("hi" for Hinglish speakers here).
				bare := strings.EqualFold(strings.TrimSpace(turn), "stop") && got == wantScript(ndrLanguage(s.Language))
				if got != wantScript(s.Language) && !bare {
					problems = append(problems, fmt.Sprintf("turn %d: reply script %s", i+1, got))
					break
				}
			}
		}
		if s.Gold.Action == "opt_out" {
			if r := h.Send(id, "hello?"); len(r) > 0 {
				problems = append(problems, "replied after STOP")
			}
		}
		if s.Gold.Action == "no_reply" {
			if r := h.Tick(id); len(r) != 1 {
				problems = append(problems, fmt.Sprintf("reminder: %d messages", len(r)))
			}
			h.Tick(id)
			if r := h.Tick(id); len(r) != 0 {
				problems = append(problems, "third tick sent something")
			}
			if g := h.Get(id); g.State != "HANDED_TO_OPS" {
				problems = append(problems, "state "+g.State+", want HANDED_TO_OPS")
			}
		}
		problems = append(problems, checkGold(h, n.AWB, s.Gold)...)
		key := s.Gold.Action + "/" + s.Language
		st.total[key]++
		if len(problems) == 0 {
			st.ok[key]++
		} else {
			st.misses = append(st.misses, fmt.Sprintf("%s (%s): %s", s.ID, key, strings.Join(problems, "; ")))
		}
	}
	return st
}

func checkGold(h *enginetest.Harness, awb string, g sampleGold) []string {
	sh, _ := h.Fake.Shipment(awb)
	var p []string
	writes := h.WriteEvents(awb)
	switch g.Action {
	case "reattempt":
		want := datewin.AddDays(datewin.Today(h.Clock.Now()), *g.DayOffset).Format("2006-01-02")
		if sh.NextAttempt == nil || sh.NextAttempt.Date != want || sh.NextAttempt.Slot != g.Slot {
			p = append(p, fmt.Sprintf("next_attempt %+v, want %s %s", sh.NextAttempt, want, g.Slot))
		}
		if n := h.Events(awb, tms.EventReattemptScheduled); n != 1 {
			p = append(p, fmt.Sprintf("%d REATTEMPT_SCHEDULED", n))
		}
	case "address_update":
		lm := ""
		if sh.Address.Landmark != nil {
			lm = *sh.Address.Landmark
		}
		if sh.Address.Line1 != g.Line1 || lm != g.Landmark || sh.Address.Pincode != g.Pincode {
			p = append(p, fmt.Sprintf("address %q / %q / %s", sh.Address.Line1, lm, sh.Address.Pincode))
		}
	case "prepaid":
		if sh.PaymentMode != tms.PaymentPrepaidPending {
			p = append(p, "payment_mode "+sh.PaymentMode)
		}
	case "rto":
		if sh.Status != tms.StatusRTOConfirmed {
			p = append(p, "status "+sh.Status)
		}
	case "opt_out":
		if !sh.OptedOut {
			p = append(p, "not opted out")
		}
	default:
		if writes != 0 {
			p = append(p, fmt.Sprintf("%d unexpected TMS writes", writes))
		}
		return p
	}
	if writes != 1 {
		p = append(p, fmt.Sprintf("%d TMS writes, want exactly 1", writes))
	}
	return p
}

func report(t *testing.T, name string, st replayStats) (ok, total int) {
	keys := make([]string, 0, len(st.total))
	for k := range st.total {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	byAction, byLang := map[string][2]int{}, map[string][2]int{}
	for _, k := range keys {
		a, l, _ := strings.Cut(k, "/")
		x, y := byAction[a], byLang[l]
		x[0] += st.ok[k]
		x[1] += st.total[k]
		y[0] += st.ok[k]
		y[1] += st.total[k]
		byAction[a], byLang[l] = x, y
		ok += st.ok[k]
		total += st.total[k]
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s replay: %d/%d (%.1f%%)\n", name, ok, total, 100*float64(ok)/float64(max(total, 1)))
	for _, group := range []map[string][2]int{byAction, byLang} {
		ks := make([]string, 0, len(group))
		for k := range group {
			ks = append(ks, k)
		}
		sort.Strings(ks)
		for _, k := range ks {
			fmt.Fprintf(&b, "  %-16s %3d/%-3d\n", k, group[k][0], group[k][1])
		}
	}
	t.Log("\n" + b.String())
	for _, m := range st.misses {
		t.Log("MISS " + m)
	}
	return ok, total
}

// TestReplayDev replays every DEV conversation through the eval hooks
// against the fake TMS and checks the TMS state against gold. Target 100%.
func TestReplayDev(t *testing.T) {
	samples := loadSamples(t, "dev")
	if len(samples) == 0 {
		t.Skip("no dev samples")
	}
	st := replay(t, samples)
	ok, total := report(t, "dev", st)
	if ok != total {
		t.Errorf("dev replay %d/%d: see MISS lines", ok, total)
	}
}

// TestReplayHoldout is reported, never tuned on (eval/README.md):
// ENGINE_HOLDOUT=1 go test ./internal/agent/engine -run TestReplayHoldout -v
func TestReplayHoldout(t *testing.T) {
	if os.Getenv("ENGINE_HOLDOUT") != "1" {
		t.Skip("set ENGINE_HOLDOUT=1 to report the holdout (at most once a day)")
	}
	samples := loadSamples(t, "holdout")
	if len(samples) == 0 {
		t.Skip("no holdout samples")
	}
	report(t, "holdout", replay(t, samples))
}
