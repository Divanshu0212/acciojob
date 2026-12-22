// Command llmcheck verifies every configured Gemini / Groq API key before a
// deploy: for each key it lists the models the key can see, checks that the
// configured model (GEMINI_MODEL / GROQ_MODEL, else LLM_MODEL, else the
// provider default) is among them, and makes ONE tiny structured
// extraction call on a masked sentence ("kal shaam ko bhej do") to prove
// JSON-schema mode works on that key.
//
// It reads the same LLM_* variables as the server (config.LoadLLMFrom),
// from the process environment overlaid with a KEY=VALUE file (-env, default
// ./.env when present; file values win, as with `make dev`). Keys are never
// printed: rows show the 8-hex sha256 fingerprint.
//
//	go run ./cmd/llmcheck                 # uses ./.env if present
//	go run ./cmd/llmcheck -env prod.env -timeout 30s
//
// Exit status: 0 when at least one key passed the extraction call, 1 when
// none did, 2 on a configuration error.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Divanshu0212/acciojob/internal/agent/nlu"
	"github.com/Divanshu0212/acciojob/internal/config"
	"github.com/Divanshu0212/acciojob/internal/llm"
)

func main() {
	os.Exit(run(os.Args[1:], nil, os.Stdout, os.Stderr))
}

// row is one key's result.
type row struct {
	provider, fp, model         string
	modelsOK, modelAvail, extOK string
	schema                      string
	latency                     time.Duration
	code                        string
	passed                      bool
}

// run is main with injectable environment (nil = process env) and output.
func run(args []string, environ map[string]string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("llmcheck", flag.ContinueOnError)
	fl.SetOutput(stderr)
	envFile := fl.String("env", "", "KEY=VALUE file to load (default ./.env when it exists)")
	timeout := fl.Duration("timeout", 20*time.Second, "budget per key (model list + extraction)")
	geminiBase := fl.String("gemini-base", "", "Gemini base URL override (default "+llm.GeminiDefaultBaseURL+")")
	groqBase := fl.String("groq-base", "", "Groq base URL override (default "+llm.GroqDefaultBaseURL+")")
	if err := fl.Parse(args); err != nil {
		return 2
	}

	env := map[string]string{}
	if environ == nil {
		for _, kv := range os.Environ() {
			if k, v, ok := strings.Cut(kv, "="); ok {
				env[k] = v
			}
		}
	} else {
		for k, v := range environ {
			env[k] = v
		}
	}
	path, explicit := *envFile, *envFile != ""
	if !explicit {
		path = ".env"
	}
	n, err := loadEnvFile(path, env)
	switch {
	case err == nil:
		fmt.Fprintf(stdout, "loaded %d variables from %s (values not shown)\n", n, path)
	case errors.Is(err, fs.ErrNotExist) && !explicit:
	default:
		fmt.Fprintf(stderr, "llmcheck: %v\n", err)
		return 2
	}

	cfg, err := config.LoadLLMFrom(env)
	if err != nil {
		fmt.Fprintf(stderr, "llmcheck: %v\n", err)
		return 2
	}
	if chain := cfg.LLMChain(); len(chain) > 0 {
		fmt.Fprintf(stdout, "LLM_PROVIDER chain: %s (LLM_MODE=%s)\n", strings.Join(chain, " -> "), cfg.LLMMode)
	} else {
		fmt.Fprintln(stdout, "LLM_PROVIDER is empty: the server runs rules-only; checking keys anyway")
	}

	hc := &http.Client{}
	var rows []row
	for _, p := range []struct{ name, base, def string }{
		{config.LLMProviderGemini, *geminiBase, llm.GeminiDefaultModel},
		{config.LLMProviderGroq, *groqBase, llm.GroqDefaultModel},
	} {
		model := cfg.ModelFor(p.name)
		if model == "" {
			model = p.def
		}
		for _, key := range cfg.KeysFor(p.name) {
			rows = append(rows, checkKey(hc, p.name, p.base, model, key, *timeout))
		}
	}
	if len(rows) == 0 {
		fmt.Fprintln(stdout, "no Gemini or Groq keys configured (GEMINI_API_KEY(S) / GROQ_API_KEY(S))")
		return 1
	}

	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "PROVIDER\tKEY FP\tMODEL\tMODELS OK\tMODEL AVAILABLE\tEXTRACTION OK\tJSON SCHEMA\tLATENCY\tERROR")
	ok := 0
	for _, r := range rows {
		if r.passed {
			ok++
		}
		lat := "-"
		if r.latency > 0 {
			lat = r.latency.Round(time.Millisecond).String()
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.provider, r.fp, r.model, r.modelsOK, r.modelAvail,
			r.extOK, r.schema, lat, orDash(r.code))
	}
	_ = tw.Flush()
	fmt.Fprintf(stdout, "%d of %d keys passed\n", ok, len(rows))
	if ok == 0 {
		return 1
	}
	return 0
}

func checkKey(hc *http.Client, provider, base, model, key string, timeout time.Duration) row {
	r := row{provider: provider, fp: llm.KeyFingerprint(key), model: model, modelsOK: "no", modelAvail: "?", extOK: "no", schema: "-"}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	models, err := llm.ListModels(ctx, hc, provider, base, key)
	if err != nil {
		r.code = "models:" + llm.ErrorCode(err)
		var pe *llm.ProviderError
		if errors.As(err, &pe) && pe.InvalidKey {
			r.extOK = "skipped"
			return r
		}
	} else {
		r.modelsOK = fmt.Sprintf("yes (%d)", len(models))
		r.modelAvail = "no"
		if slices.Contains(models, strings.TrimPrefix(model, "models/")) {
			r.modelAvail = "yes"
		}
	}

	req := llm.ExtractRequest{
		ConversationID: "llmcheck", ReasonCode: nlu.ReasonNotReachable, Expected: nlu.ExpectDateSlot,
		LanguageHint: nlu.LangHinglish, Today: time.Now().Format("Monday 2006-01-02"),
		History: []llm.Turn{{Role: llm.RoleAgent, Text: "Namaste <NAME_1>, delivery kab karein?"}},
		Text:    "kal shaam ko bhej do",
	}
	var (
		resp     llm.ExtractResponse
		fallback func() bool
	)
	start := time.Now()
	switch provider {
	case config.LLMProviderGemini:
		g := llm.NewGemini(llm.GeminiConfig{APIKey: key, Model: model, BaseURL: base, HTTPClient: hc, MaxTokens: 256})
		resp, err = g.Extract(ctx, req)
	case config.LLMProviderGroq:
		g := llm.NewGroq(llm.GroqConfig{APIKey: key, Model: model, BaseURL: base, HTTPClient: hc, MaxTokens: 512})
		resp, err = g.Extract(ctx, req)
		fallback = g.SchemaFallback
	}
	r.latency = time.Since(start)
	if err != nil {
		if r.code == "" {
			r.code = llm.ErrorCode(err)
		} else {
			r.code += " extract:" + llm.ErrorCode(err)
		}
		return r
	}
	r.extOK = fmt.Sprintf("yes (%s)", resp.Intent)
	r.schema = "yes"
	if fallback != nil && fallback() {
		r.schema = "no (json_object fallback)"
	}
	r.passed = true
	return r
}

// loadEnvFile overlays KEY=VALUE lines from path onto env and returns how
// many were read. Blank lines, # comments and an "export " prefix are
// allowed; values may be single/double quoted; unquoted values lose a
// trailing " # comment". Errors name the line number, never a value.
func loadEnvFile(path string, env map[string]string) (int, error) {
	f, err := os.Open(path) //nolint:gosec // operator-supplied path
	if err != nil {
		return 0, err
	}
	defer f.Close()
	n, line := 0, 0
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		line++
		s := strings.TrimSpace(sc.Text())
		if s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		s = strings.TrimPrefix(s, "export ")
		k, v, ok := strings.Cut(s, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" || strings.ContainsAny(k, " \t") {
			return n, fmt.Errorf("%s:%d: want KEY=VALUE", path, line)
		}
		v = strings.TrimSpace(v)
		switch {
		case len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0]:
			v = v[1 : len(v)-1]
		default:
			if i := strings.Index(v, " #"); i >= 0 {
				v = strings.TrimSpace(v[:i])
			}
		}
		env[k] = v
		n++
	}
	if err := sc.Err(); err != nil {
		return n, fmt.Errorf("%s: %w", path, err)
	}
	return n, nil
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
