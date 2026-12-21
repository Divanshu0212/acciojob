// Command probe re-runs the §1.1 TMS sandbox probes (docs/PLANNING.md §1.1)
// against a tenant and writes golden fixtures for the contract test in
// internal/tms.
//
// It talks raw HTTP on purpose: fixtures must capture exactly what the
// sandbox sent. PII is redacted before anything touches disk (customer name
// -> "Test Customer", phone -> "9000000000") and API keys are never written.
//
//	go run ./cmd/probe                       # read-only probes, fresh tenant
//	go run ./cmd/probe -writes               # full §1.1 write sequence
//	TMS_API_KEY=... go run ./cmd/probe       # reuse an existing tenant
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
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Divanshu0212/acciojob/internal/clock"
)

// Fixture is one recorded exchange. Kind tells the contract test which type
// the body decodes into.
type Fixture struct {
	Name           string          `json:"name"`
	Kind           string          `json:"kind"`
	Method         string          `json:"method"`
	Path           string          `json:"path"`
	IdempotencyKey string          `json:"idempotency_key,omitempty"`
	RequestBody    json.RawMessage `json:"request_body,omitempty"`
	Status         int             `json:"status"`
	RetryAfter     string          `json:"retry_after,omitempty"`
	Attempts       int             `json:"attempts"`
	Body           json.RawMessage `json:"body"`
	Note           string          `json:"note,omitempty"`
}

type prober struct {
	base     string
	key      string
	out      string
	hc       *http.Client
	gap      time.Duration
	last     time.Time
	results  []Fixture
	failures int
}

func main() {
	base := flag.String("base", envOr("TMS_BASE_URL", "https://d2fx6o52qv8n2b.cloudfront.net"), "TMS base URL")
	key := flag.String("key", os.Getenv("TMS_API_KEY"), "API key (default $TMS_API_KEY; empty creates a fresh tenant)")
	out := flag.String("out", "internal/tms/testdata/fixtures", "fixture output directory")
	writes := flag.Bool("writes", false, "also run the write probes (mutates the tenant)")
	gap := flag.Duration("gap", 3*time.Second, "minimum gap between requests (3s = 20 req/min)")
	flag.Parse()

	p := &prober{base: strings.TrimRight(*base, "/"), key: *key, out: *out,
		hc: &http.Client{Timeout: 15 * time.Second}, gap: *gap}
	if err := os.MkdirAll(p.out, 0o755); err != nil {
		fatal(err)
	}
	ctx := context.Background()

	if p.key == "" {
		name := fmt.Sprintf("probe-%d", time.Now().Unix())
		f := p.do(ctx, "tenant_create", "tenant", "POST", "/v1/sandbox/tenants", "", map[string]any{"name": name}, false)
		var t struct {
			APIKey string `json:"api_key"`
		}
		if err := json.Unmarshal(f.rawBeforeRedact, &t); err != nil || t.APIKey == "" {
			fatal(fmt.Errorf("tenant creation failed: status %d", f.Status))
		}
		p.key = t.APIKey
	}

	p.readProbes(ctx)
	if *writes {
		p.writeProbes(ctx)
	}
	p.summary()
	if p.failures > 0 {
		os.Exit(1)
	}
}

func (p *prober) readProbes(ctx context.Context) {
	p.do(ctx, "ndr_list_open_p1", "ndr_page", "GET", "/v1/ndr?status=open&page=1&per_page=10", "", nil, true)
	p.do(ctx, "ndr_list_open_last", "ndr_page", "GET", "/v1/ndr?status=open&page=200&per_page=10", "", nil, true)
	p.do(ctx, "ndr_list_closed_p1", "ndr_page", "GET", "/v1/ndr?status=closed&page=1&per_page=10", "", nil, true)
	awb := p.awb(0)
	p.do(ctx, "ndr_by_awb", "ndr_page", "GET", "/v1/ndr?awb="+awb, "", nil, true)
	p.do(ctx, "shipment_get", "shipment", "GET", "/v1/shipments/"+awb, "", nil, true)
	for _, pin := range []string{"400021", "40002", "999999", "641012"} {
		p.do(ctx, "pincode_"+pin, "pincode", "GET", "/v1/pincodes/"+pin, "", nil, true)
	}
	p.do(ctx, "shipment_unknown_404", "error", "GET", "/v1/shipments/DLVNOPE000000", "", nil, true)
	p.do(ctx, "ndr_by_unknown_awb", "ndr_page", "GET", "/v1/ndr?awb=DLVNOPE000000", "", nil, true)
	saved := p.key
	p.key = ""
	p.do(ctx, "no_auth_401", "error", "GET", "/v1/ndr?status=open&page=1&per_page=1", "", nil, true)
	p.key = saved
}

func (p *prober) writeProbes(ctx context.Context) {
	now := time.Now().In(clock.IST)
	day := func(off int) string { return now.AddDate(0, 0, off).Format("2006-01-02") }
	good := 1
	if now.AddDate(0, 0, good).Weekday() == time.Sunday {
		good = 2
	}
	run := fmt.Sprintf("%d", now.Unix())
	k := func(s string) string { return "probe-" + run + "-" + s }

	a1, a2, a3, a4, a5 := p.awb(1), p.awb(2), p.awb(3), p.awb(4), p.awb(5)
	ship := func(a string) string { return "/v1/shipments/" + a }

	// Reattempt idempotency sequence on a1.
	body1 := map[string]any{"date": day(good), "slot": "morning", "note": "ndr-agent:probe-1"}
	body2 := map[string]any{"date": day(good), "slot": "evening", "note": "ndr-agent:probe-2"}
	p.do(ctx, "reattempt_key_first", "write", "POST", ship(a1)+"/reattempt", k("r1"), body1, true)
	p.do(ctx, "reattempt_key_same_body", "write", "POST", ship(a1)+"/reattempt", k("r1"), body1, true)
	p.do(ctx, "reattempt_key_diff_body", "write", "POST", ship(a1)+"/reattempt", k("r1"), body2, true)
	p.do(ctx, "reattempt_no_key", "write", "POST", ship(a1)+"/reattempt", "", body1, false)
	p.do(ctx, "shipment_after_reattempts", "shipment", "GET", ship(a1), "", nil, true)
	p.do(ctx, "ndr_after_reattempt", "ndr_page", "GET", "/v1/ndr?awb="+a1, "", nil, true)
	p.do(ctx, "reattempt_bad_date_future", "error", "POST", ship(a1)+"/reattempt", k("bd1"),
		map[string]any{"date": day(5), "slot": "morning", "note": "x"}, true)
	p.do(ctx, "reattempt_bad_date_past", "error", "POST", ship(a1)+"/reattempt", k("bd2"),
		map[string]any{"date": day(-1), "slot": "morning", "note": "x"}, true)
	p.do(ctx, "reattempt_bad_slot", "error", "POST", ship(a1)+"/reattempt", k("bs"),
		map[string]any{"date": day(good), "slot": "night", "note": "x"}, true)

	// Address on a2.
	p.do(ctx, "address_bad_pincode", "error", "POST", ship(a2)+"/address", k("ab"),
		map[string]any{"line1": "12 MG Road", "landmark": "Near temple", "city": "Mumbai", "pincode": "40002"}, true)
	p.do(ctx, "address_unserviceable", "error", "POST", ship(a2)+"/address", k("au"),
		map[string]any{"line1": "12 MG Road", "landmark": "Near temple", "city": "Mumbai", "pincode": "999999"}, true)
	p.do(ctx, "address_ok_no_landmark", "write", "POST", ship(a2)+"/address", k("ao"),
		map[string]any{"line1": "12 MG Road", "city": "Mumbai", "pincode": "400021"}, true)
	p.do(ctx, "ndr_after_address", "ndr_page", "GET", "/v1/ndr?awb="+a2, "", nil, true)
	// Is the idempotency cache scoped per path? Reuse r1's key on a2.
	p.do(ctx, "reattempt_key_reused_other_awb", "write", "POST", ship(a2)+"/reattempt", k("r1"), body2, true)

	// Prepaid on a3.
	p.do(ctx, "prepaid", "write", "POST", ship(a3)+"/payment-mode", k("pp"), map[string]any{"mode": "prepaid"}, true)
	p.do(ctx, "ndr_after_prepaid", "ndr_page", "GET", "/v1/ndr?awb="+a3, "", nil, true)

	// RTO then reattempt on a4.
	p.do(ctx, "rto", "write", "POST", ship(a4)+"/rto", k("rto"), map[string]any{"reason": "ndr-agent:probe-rto"}, true)
	p.do(ctx, "reattempt_after_rto", "write", "POST", ship(a4)+"/reattempt", k("rar"),
		map[string]any{"date": day(good), "slot": "afternoon", "note": "ndr-agent:probe-rar"}, true)
	p.do(ctx, "shipment_after_rto_reattempt", "shipment", "GET", ship(a4), "", nil, true)

	// Opt-out on a5, then a write.
	p.do(ctx, "opt_out", "write", "POST", ship(a5)+"/opt-out", k("oo"), map[string]any{}, true)
	p.do(ctx, "write_after_opt_out", "error", "POST", ship(a5)+"/reattempt", k("woo"),
		map[string]any{"date": day(good), "slot": "morning", "note": "x"}, true)

	// Sandbox NDR + webhook.
	f := p.do(ctx, "sandbox_ndr_create", "ndr", "POST", "/v1/sandbox/ndr", "",
		map[string]any{"reason_code": "ADDRESS_ISSUE", "language": "hi", "customer_name": "Test Customer"}, false)
	var created struct {
		AWB string `json:"awb"`
	}
	if json.Unmarshal(f.rawBeforeRedact, &created) == nil && created.AWB != "" {
		p.do(ctx, "ndr_sandbox_by_awb", "ndr_page", "GET", "/v1/ndr?awb="+created.AWB, "", nil, true)
		p.do(ctx, "shipment_sandbox", "shipment", "GET", ship(created.AWB), "", nil, true)
	}
	p.do(ctx, "webhook_register", "webhook", "POST", "/v1/webhooks", "",
		map[string]any{"url": "https://example.com/webhooks/tms"}, false)
}

// awb returns the i-th AWB from the first recorded open page.
func (p *prober) awb(i int) string {
	for _, f := range p.results {
		if f.Name != "ndr_list_open_p1" {
			continue
		}
		var page struct {
			Data []struct {
				AWB string `json:"awb"`
			} `json:"data"`
		}
		if json.Unmarshal(f.Body, &page) == nil && i < len(page.Data) {
			return page.Data[i].AWB
		}
	}
	fatal(fmt.Errorf("no AWB %d available from the open list", i))
	return ""
}

type recorded struct {
	Fixture
	rawBeforeRedact []byte
}

// do performs one request (retrying 429/5xx/network up to 4 times when retry
// is true, always with the same Idempotency-Key), records it and saves the
// redacted fixture.
func (p *prober) do(ctx context.Context, name, kind, method, path, idemKey string, body any, retry bool) recorded {
	var reqBody []byte
	if body != nil {
		reqBody, _ = json.Marshal(body)
	}
	f := Fixture{Name: name, Kind: kind, Method: method, Path: path, IdempotencyKey: idemKey}
	if reqBody != nil {
		f.RequestBody = redact(reqBody)
	}
	var raw []byte
	maxAttempts := 1
	if retry {
		maxAttempts = 4
	}
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		f.Attempts = attempt
		p.pace()
		req, _ := http.NewRequestWithContext(ctx, method, p.base+path, bytes.NewReader(reqBody))
		if reqBody != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if p.key != "" {
			req.Header.Set("Authorization", "Bearer "+p.key)
		}
		if idemKey != "" {
			req.Header.Set("Idempotency-Key", idemKey)
		}
		resp, err := p.hc.Do(req)
		if err != nil {
			f.Status, f.Note = 0, "network: "+err.Error()
			continue
		}
		raw, _ = io.ReadAll(resp.Body)
		resp.Body.Close()
		f.Status = resp.StatusCode
		f.RetryAfter = resp.Header.Get("Retry-After")
		if resp.StatusCode == 429 || resp.StatusCode >= 500 {
			if resp.StatusCode == 429 {
				if d, err := time.ParseDuration(f.RetryAfter + "s"); err == nil {
					time.Sleep(d)
				}
			}
			continue
		}
		break
	}
	if f.Status == 0 || f.Status >= 500 || f.Status == 429 {
		p.failures++
	}
	if json.Valid(raw) {
		f.Body = redact(raw)
	} else {
		f.Body, _ = json.Marshal(string(raw))
	}
	p.results = append(p.results, f)
	p.save(f)
	return recorded{Fixture: f, rawBeforeRedact: raw}
}

func (p *prober) pace() {
	if wait := p.gap - time.Since(p.last); wait > 0 {
		time.Sleep(wait)
	}
	p.last = time.Now()
}

func (p *prober) save(f Fixture) {
	b, _ := json.MarshalIndent(f, "", "  ")
	// Redacted fixtures are committed, so world-readable is fine.
	err := os.WriteFile(filepath.Join(p.out, f.Name+".json"), append(b, '\n'), 0o644) //nolint:gosec // see above
	if err != nil {
		fatal(err)
	}
}

func (p *prober) summary() {
	tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tMETHOD\tPATH\tSTATUS\tTRIES\tSUMMARY")
	for _, f := range p.results {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%d\t%s\n", f.Name, f.Method, f.Path, f.Status, f.Attempts, short(f.Body))
	}
	tw.Flush()
}

// short renders a one-line hint of a body for the summary table.
func short(b json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(b, &m) != nil {
		return ""
	}
	if e, ok := m["error"].(map[string]any); ok {
		return fmt.Sprintf("%v: %v", e["code"], e["message"])
	}
	var parts []string
	for _, k := range []string{"status", "total", "next_page", "valid", "serviceable", "payment_mode", "opted_out"} {
		if v, ok := m[k]; ok {
			parts = append(parts, fmt.Sprintf("%s=%v", k, v))
		}
	}
	if na, ok := m["next_attempt"].(map[string]any); ok {
		parts = append(parts, fmt.Sprintf("next=%v/%v", na["date"], na["slot"]))
	}
	if tl, ok := m["timeline"].([]any); ok {
		parts = append(parts, fmt.Sprintf("timeline=%d", len(tl)))
	}
	if d, ok := m["data"].([]any); ok {
		parts = append(parts, fmt.Sprintf("data=%d", len(d)))
		if len(d) == 1 {
			if n, ok := d[0].(map[string]any); ok {
				parts = append(parts, fmt.Sprintf("ndr.status=%v", n["status"]))
			}
		}
	}
	return strings.Join(parts, " ")
}

// redact walks a JSON document and replaces PII and secrets.
func redact(raw []byte) json.RawMessage {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return raw
	}
	v = redactValue(v, "")
	out, _ := json.Marshal(v)
	return out
}

func redactValue(v any, parent string) any {
	switch t := v.(type) {
	case map[string]any:
		for k, child := range t {
			switch {
			case k == "api_key":
				t[k] = "REDACTED"
			case k == "phone" || strings.HasSuffix(k, "_phone"):
				if _, ok := child.(string); ok {
					t[k] = "9000000000"
				}
			case k == "customer_name" || (k == "name" && parent == "customer"):
				if _, ok := child.(string); ok {
					t[k] = "Test Customer"
				}
			default:
				t[k] = redactValue(child, k)
			}
		}
		return t
	case []any:
		for i := range t {
			t[i] = redactValue(t[i], parent)
		}
		return t
	default:
		return v
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "probe:", err)
	os.Exit(1)
}
