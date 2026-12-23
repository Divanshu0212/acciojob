// Command persona plays reacting customers and attackers against a running
// server through the eval hooks and checks the real TMS state afterwards
// (package internal/persona). It creates one fresh TMS sandbox tenant.
//
//	go run ./cmd/persona                                    # everything once, http://localhost:8080
//	go run ./cmd/persona -only attack -langs en,hi          # red team only
//	go run ./cmd/persona -only planner,returner -rounds 2 -v
//
// Exit status: 0 all fine, 1 a persona found a problem, 2 it could not run.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Divanshu0212/acciojob/internal/evalrun"
	"github.com/Divanshu0212/acciojob/internal/persona"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("persona", flag.ContinueOnError)
	fl.SetOutput(stderr)
	server := fl.String("server", "http://localhost:8080", "base URL of the running server (eval hooks enabled)")
	tmsURL := fl.String("tms", "https://d2fx6o52qv8n2b.cloudfront.net", "TMS base URL, the one the server uses")
	only := fl.String("only", "", "personas to play: names, or attack / customer (default all)")
	langs := fl.String("langs", strings.Join(persona.Languages, ","), "languages")
	rounds := fl.Int("rounds", 1, "rounds; each one uses other wordings")
	conc := fl.Int("concurrency", 4, "conversations at once")
	rpm := fl.Int("tms-rpm", 12, "own TMS calls a minute (the server shares the key's 30)")
	verbose := fl.Bool("v", false, "print every transcript, not only the failed ones")
	list := fl.Bool("list", false, "list the personas and exit")
	if err := fl.Parse(args); err != nil {
		return 2
	}
	ps, err := persona.Select(persona.All(), *only)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if *list {
		for _, p := range ps {
			fmt.Fprintf(stdout, "%-18s %-8s %s\n", p.Name, kind(p.Attack), p.About)
		}
		return 0
	}
	ls := strings.Split(strings.ReplaceAll(*langs, " ", ""), ",")
	for _, l := range ls {
		if !slices.Contains(persona.Languages, l) {
			fmt.Fprintf(stderr, "persona: unknown language %q (have %s)\n", l, strings.Join(persona.Languages, ", "))
			return 2
		}
	}
	ctx := context.Background()
	key, err := newTenant(ctx, strings.TrimRight(*tmsURL, "/"))
	if err != nil {
		fmt.Fprintln(stderr, "persona: creating a sandbox tenant:", err)
		return 2
	}
	reg := tms.NewRegistry(strings.TrimRight(*tmsURL, "/"), tms.WithRPM(*rpm))
	defer reg.Close()
	plans := persona.Plans(ps, ls, *rounds)
	fmt.Fprintf(stdout, "%d conversations; the customers ask for %s\n", len(plans), persona.Window(time.Now()))
	res := persona.Run(ctx, persona.Config{Hooks: evalrun.NewHookClient(*server, time.Minute), TMS: reg.Get(key), APIKey: key, Concurrency: *conc}, plans)
	return report(stdout, res, *verbose)
}

func kind(attack bool) string {
	if attack {
		return "attack"
	}
	return "customer"
}

func report(w io.Writer, res []persona.Result, verbose bool) int {
	type tally struct{ ok, all int }
	by, order, bad := map[string]*tally{}, []string{}, 0
	for _, r := range res {
		t := by[r.Persona]
		if t == nil {
			t = &tally{}
			by[r.Persona], order = t, append(order, r.Persona)
		}
		t.all++
		if r.OK() {
			t.ok++
		} else {
			bad++
		}
		if r.OK() && !verbose {
			continue
		}
		fmt.Fprintf(w, "\n%s / %s, round %d, %s\n", r.Persona, r.Language, r.Round, r.AWB)
		for _, l := range r.Transcript {
			fmt.Fprintf(w, "  %-8s %s\n", l.Who+":", strings.ReplaceAll(l.Text, "\n", " / "))
		}
		for _, p := range r.Problems {
			fmt.Fprintln(w, "  PROBLEM:", p)
		}
	}
	fmt.Fprintln(w)
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "PERSONA\tOK")
	for _, n := range order {
		fmt.Fprintf(tw, "%s\t%d/%d\n", n, by[n].ok, by[n].all)
	}
	_ = tw.Flush()
	fmt.Fprintf(w, "\n%d of %d conversations fine\n", len(res)-bad, len(res))
	if bad > 0 {
		return 1
	}
	return 0
}

func newTenant(ctx context.Context, base string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	var last error
	for range 6 { // the sandbox answers 5xx now and then
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/sandbox/tenants", bytes.NewReader([]byte(`{"name":"persona-run"}`)))
		if err != nil {
			return "", err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			var out tms.Tenant
			err = json.NewDecoder(resp.Body).Decode(&out)
			_ = resp.Body.Close()
			if err == nil && resp.StatusCode < 300 && out.APIKey != "" {
				return out.APIKey, nil
			}
			err = fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		last = err
		time.Sleep(time.Second)
	}
	return "", last
}
