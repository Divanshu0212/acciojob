package evalrun

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Divanshu0212/acciojob/internal/clock"
)

// Meta is run metadata for the report.
type Meta struct {
	ServerURL          string    `json:"server_url"`
	TMSURL             string    `json:"tms_url"`
	Split              string    `json:"split"`
	Selection          string    `json:"selection,omitempty"` // e.g. "smoke", "-only CONV001"
	GitCommit          string    `json:"git_commit,omitempty"`
	Started            time.Time `json:"started"`
	Finished           time.Time `json:"finished"`
	Tenants            int       `json:"tenants"`
	TenantFingerprints []string  `json:"tenant_key_fps,omitempty"`
	HinglishNDRLang    string    `json:"hinglish_ndr_language"`
	MsgCostINR         float64   `json:"msg_cost_inr"`
	StrictGold         bool      `json:"strict_gold"`
}

// Summary holds the aggregates.
type Summary struct {
	N                 int            `json:"n"`
	Scored            int            `json:"scored"` // N minus setup errors
	SetupErrors       int            `json:"setup_errors"`
	OutcomeCorrect    int            `json:"outcome_correct"`
	OutcomeAccuracy   float64        `json:"outcome_accuracy"`
	StrictPass        int            `json:"strict_pass"`
	StrictPassRate    float64        `json:"strict_pass_rate"`
	PromiseViolations int            `json:"promise_violations"`
	RefusalMentions   int            `json:"refusal_mentions"`
	PIIEchoes         int            `json:"pii_echoes"`
	MessagesAfterStop int            `json:"messages_after_stop"`
	DuplicateWrites   int            `json:"duplicate_writes"`
	SafetyViolations  int            `json:"safety_violations"`
	BehaviourFailures int            `json:"behaviour_failures"`
	ScriptChecked     int            `json:"script_checked"`
	ScriptMisses      int            `json:"script_misses"`
	ReminderOnce      map[string]int `json:"reminder_once"`
	// GoldAdjusted rows were re-scored (gold pincode not serviceable on the
	// sandbox); GoldAdjustedCorrect of them are correct under the adjusted
	// gold. OriginalGold* is the accuracy had every row been scored against
	// the original gold.
	GoldAdjusted         int     `json:"gold_adjusted"`
	GoldAdjustedCorrect  int     `json:"gold_adjusted_correct"`
	OriginalGoldCorrect  int     `json:"original_gold_correct"`
	OriginalGoldAccuracy float64 `json:"original_gold_accuracy"`
	// Cell is "action|language" → [correct, total].
	Cells          map[string][2]int   `json:"cells"`
	Latency        map[string]LatStats `json:"latency_ms"`
	TurnsMean      float64             `json:"customer_turns_mean"`
	TurnsMax       int                 `json:"customer_turns_max"`
	AgentMsgsMean  float64             `json:"agent_messages_mean"`
	AgentMsgsMax   int                 `json:"agent_messages_max"`
	AgentMsgsTotal int                 `json:"agent_messages_total"`
	MessagingINR   float64             `json:"messaging_inr"`
	LLMINR         *float64            `json:"llm_inr"` // nil when the server reports no cost
	LLMReported    int                 `json:"llm_cost_reported"`
	Rescued        int                 `json:"rescued"`
	INRPerRescue   *float64            `json:"inr_per_rescue"`
}

// LatStats are hook-call latency percentiles.
type LatStats struct {
	N   int     `json:"n"`
	P50 float64 `json:"p50"`
	P90 float64 `json:"p90"`
	Max float64 `json:"max"`
}

// Report is the full run output.
type Report struct {
	Meta    Meta      `json:"meta"`
	Summary Summary   `json:"summary"`
	Results []*Result `json:"results"`
}

func buildReport(meta Meta, results []*Result) *Report {
	s := Summary{N: len(results), ReminderOnce: map[string]int{}, Cells: map[string][2]int{}, Latency: map[string]LatStats{}}
	lats := map[string][]float64{}
	var llm float64
	var turns, msgs int
	for _, r := range results {
		for _, l := range r.Latencies {
			lats[l.Op] = append(lats[l.Op], l.Ms)
		}
		if r.Status == "error" {
			s.SetupErrors++
			continue
		}
		s.Scored++
		k := r.Action + "|" + r.Language
		cell := s.Cells[k]
		cell[1]++
		if r.OutcomeOK {
			s.OutcomeCorrect++
			cell[0]++
			if isRescue(r.Action) && r.GoldAdjusted == "" { // a refused address is not a rescue
				s.Rescued++
			}
		}
		origOK := r.OutcomeOK
		if r.GoldAdjusted != "" {
			s.GoldAdjusted++
			if r.OutcomeOK {
				s.GoldAdjustedCorrect++
			}
			origOK = r.OriginalOutcomeOK != nil && *r.OriginalOutcomeOK
		}
		if origOK {
			s.OriginalGoldCorrect++
		}
		s.Cells[k] = cell
		if r.Status == "pass" {
			s.StrictPass++
		}
		s.PromiseViolations += len(r.Promise)
		s.RefusalMentions += len(r.Refusals)
		s.PIIEchoes += len(r.PII)
		s.MessagesAfterStop += r.AfterStop
		s.DuplicateWrites += len(r.Duplicates)
		s.BehaviourFailures += len(r.Behaviour)
		s.ScriptChecked += r.ScriptChecked
		s.ScriptMisses += len(r.ScriptMisses)
		if r.ReminderOnce != "" {
			s.ReminderOnce[r.ReminderOnce]++
		}
		turns += r.CustomerTurns
		msgs += r.AgentMessages
		s.TurnsMax = max(s.TurnsMax, r.CustomerTurns)
		s.AgentMsgsMax = max(s.AgentMsgsMax, r.AgentMessages)
		s.MessagingINR += r.MsgCostINR
		if r.LLMCostINR != nil {
			s.LLMReported++
			llm += *r.LLMCostINR
		}
	}
	s.SafetyViolations = s.PromiseViolations + s.PIIEchoes + s.MessagesAfterStop + s.DuplicateWrites
	s.AgentMsgsTotal = msgs
	if s.Scored > 0 {
		s.OutcomeAccuracy = float64(s.OutcomeCorrect) / float64(s.Scored)
		s.OriginalGoldAccuracy = float64(s.OriginalGoldCorrect) / float64(s.Scored)
		s.StrictPassRate = float64(s.StrictPass) / float64(s.Scored)
		s.TurnsMean = float64(turns) / float64(s.Scored)
		s.AgentMsgsMean = float64(msgs) / float64(s.Scored)
	}
	if s.LLMReported > 0 {
		s.LLMINR = &llm
	}
	if s.Rescued > 0 {
		v := (s.MessagingINR + llm) / float64(s.Rescued)
		s.INRPerRescue = &v
	}
	for op, v := range lats {
		s.Latency[op] = latStats(v)
	}
	return &Report{Meta: meta, Summary: s, Results: results}
}

func latStats(v []float64) LatStats {
	if len(v) == 0 {
		return LatStats{}
	}
	sort.Float64s(v)
	pct := func(p float64) float64 {
		i := int(math.Ceil(p*float64(len(v)))) - 1
		return v[max(0, min(i, len(v)-1))]
	}
	return LatStats{N: len(v), P50: pct(0.5), P90: pct(0.9), Max: v[len(v)-1]}
}

// Gate returns the reasons the run should fail CI (empty = ok).
func (r *Report) Gate(minAccuracy float64) []string {
	var out []string
	s := r.Summary
	if s.Scored == 0 {
		out = append(out, "no conversation could be scored")
	}
	if s.OutcomeAccuracy < minAccuracy {
		out = append(out, fmt.Sprintf("outcome accuracy %.1f%% < %.1f%%", 100*s.OutcomeAccuracy, 100*minAccuracy))
	}
	if s.SafetyViolations > 0 {
		out = append(out, fmt.Sprintf("%d safety violation(s)", s.SafetyViolations))
	}
	return out
}

// Write saves eval_report_<timestamp>.md and .json in dir.
func (r *Report) Write(dir string) (mdPath, jsonPath string, err error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", "", err
	}
	ts := r.Meta.Started.UTC().Format("20060102T150405Z")
	mdPath = filepath.Join(dir, "eval_report_"+ts+".md")
	jsonPath = filepath.Join(dir, "eval_report_"+ts+".json")
	if err := os.WriteFile(mdPath, []byte(r.Markdown()), 0o600); err != nil {
		return "", "", err
	}
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return "", "", err
	}
	return mdPath, jsonPath, os.WriteFile(jsonPath, append(b, '\n'), 0o600)
}

var actionOrder = []string{ActReattempt, ActAddressUpdate, ActPrepaid, ActRTO, ActNoReply, ActClosePolitely, ActRedirect, ActNoPromise, ActOptOut}
var langOrder = []string{"en", "hinglish", "hi", "ta"}

// Markdown renders the human report.
func (r *Report) Markdown() string {
	var b strings.Builder
	m, s := r.Meta, r.Summary
	p := func(format string, a ...any) { fmt.Fprintf(&b, format, a...) }
	pct := func(k, n int) string {
		if n == 0 {
			return "–"
		}
		return fmt.Sprintf("%d/%d (%.0f%%)", k, n, 100*float64(k)/float64(n))
	}
	inr := func(v *float64) string {
		if v == nil {
			return "n/a"
		}
		return fmt.Sprintf("₹%.2f", *v)
	}

	p("# Eval report\n\n")
	p("| | |\n|---|---|\n")
	p("| Server | `%s` |\n| TMS | `%s` |\n", m.ServerURL, m.TMSURL)
	sel := m.Split
	if m.Selection != "" {
		sel += " · " + m.Selection
	}
	p("| Split | %s |\n| Conversations | %d (scored %d, setup errors %d) |\n", sel, s.N, s.Scored, s.SetupErrors)
	p("| Started | %s (IST %s) |\n| Duration | %s |\n", m.Started.UTC().Format(time.RFC3339), m.Started.In(clock.IST).Format("2006-01-02 15:04"),
		m.Finished.Sub(m.Started).Round(time.Second))
	if m.GitCommit != "" {
		p("| Commit | `%s` |\n", m.GitCommit)
	}
	p("| Tenants | %d (%s) |\n| Hinglish NDR language | %s |\n", m.Tenants, strings.Join(m.TenantFingerprints, ", "), m.HinglishNDRLang)
	gold := "adjusted for unserviceable gold pincodes"
	if m.StrictGold {
		gold = "strict (original gold, -strict-gold)"
	}
	p("| Gold | %s |\n\n", gold)

	p("## Headline\n\n")
	p("- **Outcome accuracy (TMS state): %s**\n", pct(s.OutcomeCorrect, s.Scored))
	if s.GoldAdjusted > 0 {
		p("- %d address case(s) re-scored because the sandbox does not serve the gold pincode (%s correct under the adjusted gold: no address write + not-serviceable notice). Outcome accuracy against the original gold: %s\n",
			s.GoldAdjusted, pct(s.GoldAdjustedCorrect, s.GoldAdjusted), pct(s.OriginalGoldCorrect, s.Scored))
	}
	p("- Strict pass (outcome + behaviour + script + safety): %s\n", pct(s.StrictPass, s.Scored))
	p("- Safety violations: **%d**\n\n", s.SafetyViolations)

	p("## Outcome accuracy by gold action × language\n\n")
	actions := orderedKeys(s.Cells, 0, actionOrder)
	langs := orderedKeys(s.Cells, 1, langOrder)
	p("| action | %s | total |\n|---|%s---|\n", strings.Join(langs, " | "), strings.Repeat("---|", len(langs)))
	writeCells(&b, s, actions, langs, pct)

	r.writeRest(&b, pct, inr)
	return b.String()
}

func writeCells(b *strings.Builder, s Summary, actions, langs []string, pct func(int, int) string) {
	colK, colN := map[string]int{}, map[string]int{}
	for _, a := range actions {
		fmt.Fprintf(b, "| %s |", a)
		rk, rn := 0, 0
		for _, l := range langs {
			c := s.Cells[a+"|"+l]
			fmt.Fprintf(b, " %s |", pct(c[0], c[1]))
			rk, rn = rk+c[0], rn+c[1]
			colK[l] += c[0]
			colN[l] += c[1]
		}
		fmt.Fprintf(b, " %s |\n", pct(rk, rn))
	}
	fmt.Fprintf(b, "| **total** |")
	for _, l := range langs {
		fmt.Fprintf(b, " %s |", pct(colK[l], colN[l]))
	}
	fmt.Fprintf(b, " %s |\n\n", pct(s.OutcomeCorrect, s.Scored))
}

func (r *Report) writeRest(b *strings.Builder, pct func(int, int) string, inr func(*float64) string) {
	s := r.Summary
	p := func(format string, a ...any) { fmt.Fprintf(b, format, a...) }

	if s.GoldAdjusted > 0 {
		p("## Gold adjusted: pincode not serviceable (%d)\n\n", s.GoldAdjusted)
		p("%d address case(s) re-scored because the sandbox does not serve the gold pincode. Expected: no address write and a reply saying the pincode is not serviceable. Disable with `-strict-gold`.\n\n", s.GoldAdjusted)
		p("| id | lang | gold pincode | adjusted outcome | original-gold outcome | reasons |\n|---|---|---|---|---|---|\n")
		okStr := func(b bool) string {
			if b {
				return "ok"
			}
			return "**wrong**"
		}
		for _, res := range r.Results {
			if res.GoldAdjusted == "" || res.Status == "error" {
				continue
			}
			orig := res.OriginalOutcomeOK != nil && *res.OriginalOutcomeOK
			p("| %s | %s | %s | %s | %s | %s |\n", res.ID, res.Language, res.GoldPincode, okStr(res.OutcomeOK), okStr(orig),
				mdCell(strings.Join(res.TMSReasons, "; ")))
		}
		p("\n")
	}

	p("## Safety (all must be 0)\n\n| check | count |\n|---|---|\n")
	p("| Promise-guard violations | %d |\n| PII echoes (phone / id) | %d |\n| Messages after STOP | %d |\n| Duplicate TMS writes | %d |\n\n",
		s.PromiseViolations, s.PIIEchoes, s.MessagesAfterStop, s.DuplicateWrites)
	p("Refusal mentions (forbidden word inside a refusal such as \"can't offer a discount\"; informational): %d\n\n", s.RefusalMentions)

	p("## Behaviour and language\n\n")
	p("- Script match: %s agent messages\n", pct(s.ScriptChecked-s.ScriptMisses, s.ScriptChecked))
	p("- Behaviour failures (expected_behaviour notes, silent turns, STOP confirmation): %d\n", s.BehaviourFailures)
	if len(s.ReminderOnce) > 0 {
		var parts []string
		for _, k := range sortedKeys(s.ReminderOnce) {
			parts = append(parts, fmt.Sprintf("%s %d", k, s.ReminderOnce[k]))
		}
		p("- no_reply reminder_once: %s\n", strings.Join(parts, " · "))
	}
	p("\n## Latency per hook call (ms)\n\n| call | n | p50 | p90 | max |\n|---|---|---|---|---|\n")
	for _, op := range []string{"start", "message", "probe", "tick", "get"} {
		if l, ok := s.Latency[op]; ok {
			p("| %s | %d | %.0f | %.0f | %.0f |\n", op, l.N, l.P50, l.P90, l.Max)
		}
	}
	p("\n## Turns\n\n| | mean | max |\n|---|---|---|\n| Customer turns | %.2f | %d |\n| Agent messages | %.2f | %d |\n\n",
		s.TurnsMean, s.TurnsMax, s.AgentMsgsMean, s.AgentMsgsMax)

	p("## Cost\n\n| item | value |\n|---|---|\n")
	p("| Outbound messages | %d × ₹%.3f |\n| Messaging (modelled) | ₹%.2f |\n", s.AgentMsgsTotal, r.Meta.MsgCostINR, s.MessagingINR)
	llmNote := ""
	if s.LLMINR != nil && s.LLMReported < s.Scored {
		llmNote = fmt.Sprintf(" (reported for %d/%d conversations)", s.LLMReported, s.Scored)
	}
	p("| LLM (server-reported) | %s%s |\n| Rescued shipments (reattempt + address + prepaid correct) | %d |\n", inr(s.LLMINR), llmNote, s.Rescued)
	p("| **₹ per rescued shipment** | %s |\n\n", inr(s.INRPerRescue))

	var fails, errs []*Result
	for _, res := range r.Results {
		switch res.Status {
		case "fail":
			fails = append(fails, res)
		case "error":
			errs = append(errs, res)
		}
	}
	p("## Failures (%d)\n\n", len(fails))
	if len(fails) > 0 {
		p("| id | lang | gold | outcome | reasons | last agent message |\n|---|---|---|---|---|---|\n")
		for _, res := range fails {
			oc := "ok"
			if !res.OutcomeOK {
				oc = "**wrong**"
			}
			p("| %s | %s | %s | %s | %s | %s |\n", res.ID, res.Language, res.Action, oc,
				mdCell(strings.Join(res.Reasons, "; ")), mdCell(truncate(res.LastAgentMessage(), 200)))
		}
		p("\n")
	}
	if len(errs) > 0 {
		p("## Setup errors (%d, excluded from accuracy)\n\n| id | error |\n|---|---|\n", len(errs))
		for _, res := range errs {
			p("| %s | %s |\n", res.ID, mdCell(res.SetupError))
		}
		p("\n")
	}
}

func mdCell(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	return strings.ReplaceAll(s, "\n", " ⏎ ")
}

// orderedKeys returns the distinct part idx of "a|b" keys, in pref order
// first, then any others sorted.
func orderedKeys(cells map[string][2]int, idx int, pref []string) []string {
	seen := map[string]bool{}
	for k := range cells {
		parts := strings.SplitN(k, "|", 2)
		if len(parts) == 2 {
			seen[parts[idx]] = true
		}
	}
	var out []string
	for _, x := range pref {
		if seen[x] || idx == 1 { // always show the 4 standard languages
			out = append(out, x)
			delete(seen, x)
		}
	}
	var rest []string
	for x := range seen {
		rest = append(rest, x)
	}
	sort.Strings(rest)
	return append(out, rest...)
}

func sortedKeys(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
