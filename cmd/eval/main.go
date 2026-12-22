// Command eval replays sample conversations through the graded eval hooks
// of a RUNNING server and checks the real TMS state afterwards
// (docs/PLANNING.md §12, brief G1). See eval/README.md for usage.
//
// Exit codes: 0 ok, 1 gate failed (accuracy below -min-accuracy or any
// safety violation), 2 usage or fatal error.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/Divanshu0212/acciojob/internal/evalrun"
)

func main() { os.Exit(run()) }

func run() int {
	var (
		server      = flag.String("server", "http://localhost:8080", "base URL of the running server (eval hooks enabled)")
		tmsURL      = flag.String("tms", "https://d2fx6o52qv8n2b.cloudfront.net", "TMS sandbox base URL")
		data        = flag.String("data", "data/pilot/sample_conversations.jsonl", "sample conversations JSONL (local only, gitignored)")
		splitFile   = flag.String("split-file", "eval/split.json", "dev/holdout split file")
		split       = flag.String("split", "dev", "dev | holdout | all")
		limit       = flag.Int("limit", 0, "run at most N conversations (stratified by gold action and language)")
		only        = flag.String("only", "", "comma-separated conversation ids (overrides -split)")
		tenants     = flag.Int("tenants", 4, "fresh sandbox tenants to create and shard over (ignored with -keys)")
		keys        = flag.String("keys", os.Getenv("EVAL_TMS_KEYS"), "comma-separated existing tenant API keys to reuse (env EVAL_TMS_KEYS)")
		concurrency = flag.Int("concurrency", 1, "conversations in flight per tenant")
		timeout     = flag.Duration("timeout", 60*time.Second, "timeout per hook call")
		out         = flag.String("out", "eval/reports", "report directory")
		smoke       = flag.Bool("smoke", false, "smoke run: -limit 10, stratified")
		minAcc      = flag.Float64("min-accuracy", 0, "fail (exit 1) if outcome accuracy is below this fraction, e.g. 0.97")
		msgCost     = flag.Float64("msg-cost", 0.136, "modelled ₹ per outbound message (WhatsApp utility incl. GST)")
		tmsRPM      = flag.Int("tms-rpm", 12, "harness TMS calls/min per key (the server shares the key's 30 rpm)")
		hinglish    = flag.String("hinglish-ndr-lang", "hinglish", "language sent to POST /v1/sandbox/ndr for hinglish rows (falls back to hi on 4xx)")
		tickRounds  = flag.Int("tick-rounds", 2, "tick hook calls for no_reply conversations")
		tickWait    = flag.Duration("tick-wait", 0, "wait between tick calls (use the server's eval reminder delay)")
		strictGold  = flag.Bool("strict-gold", false, "score address_update rows against the original gold even when the sandbox does not serve the gold pincode")
	)
	flag.Parse()

	if *smoke && *limit == 0 {
		*limit = 10
	}
	all, err := evalrun.LoadConversations(*data)
	if err != nil {
		fmt.Fprintf(os.Stderr, "eval: %v\n", err)
		return 2
	}
	sel := evalrun.Selection{Split: *split, Limit: *limit}
	if *only != "" {
		sel.Only = strings.Split(*only, ",")
	} else if *split != "all" {
		if sel.SplitMap, err = evalrun.LoadSplit(*splitFile); err != nil {
			fmt.Fprintf(os.Stderr, "eval: %v\n", err)
			return 2
		}
	}
	convs, err := evalrun.Select(all, sel)
	if err != nil {
		fmt.Fprintf(os.Stderr, "eval: %v\n", err)
		return 2
	}
	if len(convs) == 0 {
		fmt.Fprintln(os.Stderr, "eval: no conversations selected")
		return 2
	}

	selection := ""
	switch {
	case *only != "":
		selection = "only " + *only
	case *smoke:
		selection = fmt.Sprintf("smoke (stratified %d)", *limit)
	case *limit > 0:
		selection = fmt.Sprintf("limit %d (stratified)", *limit)
	}
	cfg := evalrun.Config{
		ServerURL:       *server,
		TMSURL:          *tmsURL,
		Keys:            splitList(*keys),
		Tenants:         *tenants,
		Concurrency:     *concurrency,
		HookTimeout:     *timeout,
		TMSRPM:          *tmsRPM,
		HinglishNDRLang: *hinglish,
		MsgCostINR:      *msgCost,
		TickRounds:      *tickRounds,
		TickWait:        *tickWait,
		StrictGold:      *strictGold,
		Log:             os.Stderr,
		Meta:            evalrun.Meta{Split: *split, Selection: selection, GitCommit: gitCommit()},
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	rep, err := evalrun.Run(ctx, cfg, convs)
	if rep == nil {
		fmt.Fprintf(os.Stderr, "eval: %v\n", err)
		return 2
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintf(os.Stderr, "eval: %v\n", err)
	}
	md, js, werr := rep.Write(*out)
	if werr != nil {
		fmt.Fprintf(os.Stderr, "eval: write report: %v\n", werr)
		return 2
	}
	s := rep.Summary
	fmt.Fprintf(os.Stderr, "\neval: outcome accuracy %d/%d (%.1f%%), strict pass %d, safety violations %d\n",
		s.OutcomeCorrect, s.Scored, 100*s.OutcomeAccuracy, s.StrictPass, s.SafetyViolations)
	if s.GoldAdjusted > 0 {
		fmt.Fprintf(os.Stderr, "eval: %d address case(s) re-scored because the sandbox does not serve the gold pincode (%d correct); original-gold accuracy %d/%d (%.1f%%)\n",
			s.GoldAdjusted, s.GoldAdjustedCorrect, s.OriginalGoldCorrect, s.Scored, 100*s.OriginalGoldAccuracy)
	}
	fmt.Fprintf(os.Stderr, "eval: report %s\neval: details %s\n", md, js)
	if gate := rep.Gate(*minAcc); len(gate) > 0 {
		fmt.Fprintf(os.Stderr, "eval: GATE FAILED: %s\n", strings.Join(gate, "; "))
		return 1
	}
	return 0
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func gitCommit() string {
	b, err := exec.Command("git", "rev-parse", "--short", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}
