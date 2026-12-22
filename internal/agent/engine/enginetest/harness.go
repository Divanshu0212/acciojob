// Package enginetest wires a full engine (Postgres + fake TMS + ledger +
// gateway + eval hooks) for tests. It is imported only by _test files.
package enginetest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Divanshu0212/acciojob/internal/agent/engine"
	"github.com/Divanshu0212/acciojob/internal/brands"
	"github.com/Divanshu0212/acciojob/internal/channels"
	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/httpapi"
	"github.com/Divanshu0212/acciojob/internal/llm"
	"github.com/Divanshu0212/acciojob/internal/logging"
	"github.com/Divanshu0212/acciojob/internal/safety"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tenants"
	"github.com/Divanshu0212/acciojob/internal/testutil"
	"github.com/Divanshu0212/acciojob/internal/tms"
	"github.com/Divanshu0212/acciojob/internal/tms/tmsfake"
	"github.com/Divanshu0212/acciojob/internal/writeback"
)

// Tuesday 22 Dec 2026, 10:00 IST: the window is 22..25 Dec, no Sunday in it.
var Tuesday = time.Date(2026, 12, 22, 10, 0, 0, 0, clock.IST)

// Secret is the APP_SECRET used by the harness.
const Secret = "harness-secret-harness-secret-harness-0000"

// Options tune a Harness.
type Options struct {
	Now                         time.Time // default Tuesday
	TurnDeadline                time.Duration
	Faults                      tmsfake.Faults
	LedgerConfig                writeback.Config
	Fallback                    engine.Fallback
	LLMMode                     string
	ReminderDelay, HandoffDelay time.Duration

	// LLM, when set (and Fallback is nil), is wired like production:
	// engine.NewLLMFallback(llm.Wrap(LLM, {Sink: store.LLMCallSink + Canary})).
	LLM llm.Provider
	// LLM budget knobs (engine.Config); zero = engine defaults.
	LLMTimeout, LLMTMSReserve, LLMMinBudget time.Duration
	// TMSTransport, when set, wraps the TMS client's HTTP transport (e.g.
	// the production chaos.Transport) like cmd/server does.
	TMSTransport func(base http.RoundTripper) http.RoundTripper
}

// Harness is a wired engine with an HTTP server for the eval hooks.
type Harness struct {
	T         testing.TB
	Pool      *pgxpool.Pool
	Store     *store.Store
	Clock     *clock.Fake
	Fake      *tmsfake.Fake
	TMS       *httptest.Server
	Registry  *tms.Registry
	Ledger    *writeback.Ledger
	Broker    *channels.Broker
	Gateway   *channels.Gateway
	Engine    *engine.Engine
	Tenants   *tenants.Service
	Brands    *brands.Service
	Scheduler *engine.MemoryScheduler
	HTTP      *httptest.Server
	Tenant    tms.Tenant
	Logs      *SyncBuffer
	Log       *slog.Logger
	// LLMRecorder is the Recorder around Options.LLM (nil without one).
	LLMRecorder *llm.Recorder
}

// SyncBuffer is a goroutine-safe log sink.
type SyncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

// Write implements io.Writer.
func (s *SyncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

// String returns everything logged so far.
func (s *SyncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// New builds a harness on a fresh database.
func New(t testing.TB, o Options) *Harness {
	t.Helper()
	pool, _ := testutil.NewPostgres(t)
	if o.Now.IsZero() {
		o.Now = Tuesday
	}
	if o.TurnDeadline == 0 {
		o.TurnDeadline = 10 * time.Second
		if o.Fallback != nil || o.LLM != nil {
			// room for the LLM: min(6s, deadline - 8s TMS reserve) >= 2s
			o.TurnDeadline = 16 * time.Second
		}
	}
	if o.ReminderDelay == 0 {
		o.ReminderDelay = 60 * time.Second
	}
	if o.HandoffDelay == 0 {
		o.HandoffDelay = 180 * time.Second
	}
	fc := clock.NewFake(o.Now)
	logs := &SyncBuffer{}
	log := slog.New(logging.NewMaskingHandler(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}), safety.LogMasker()))

	fake := tmsfake.New(tmsfake.Config{Clock: fc, RPM: -1, NDRsPerTenant: 4, Faults: o.Faults})
	// Test setup calls (tenant + sandbox NDR creation) are never faulted.
	fake.Chaos().Exempt = func(r *http.Request) bool {
		return r.Method == http.MethodPost && (r.URL.Path == "/v1/sandbox/tenants" || r.URL.Path == "/v1/sandbox/ndr")
	}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)

	st := store.New(pool)
	regOpts := []tms.Option{tms.WithRPM(600000), tms.WithBurst(10000), tms.WithJitterSeed(1),
		tms.WithBreaker(tms.BreakerSettings{ConsecutiveFailures: 1000, OpenFor: 10 * time.Millisecond}),
		tms.WithRetryPolicy(tms.RetryPolicy{Base: time.Millisecond, Cap: 5 * time.Millisecond, MaxAttempts: 3, PerAttemptTimeout: 3 * time.Second}),
		tms.WithClock(fc)}
	if o.TMSTransport != nil {
		regOpts = append(regOpts, tms.WithHTTPClient(&http.Client{Transport: o.TMSTransport(http.DefaultTransport)}))
	}
	reg := tms.NewRegistry(srv.URL, regOpts...)
	t.Cleanup(reg.Close)

	ten, err := tenants.New(st, Secret, fc)
	must(t, err)
	br, err := brands.NewService(st, fc)
	must(t, err)
	_, err = br.Seed(context.Background())
	must(t, err)

	lc := o.LedgerConfig
	lc.Clock, lc.Logger, lc.KeyResolver = fc, log, ten.APIKey
	if lc.RetryPause == 0 {
		lc.RetryPause = 3 * time.Millisecond
	}
	if lc.PollInterval == 0 {
		lc.PollInterval = 3 * time.Millisecond
	}
	if lc.MinSendBudget == 0 {
		lc.MinSendBudget = 5 * time.Millisecond
	}
	if lc.ReconcileMinAge == 0 {
		lc.ReconcileMinAge = -1
	}
	ledger := writeback.New(st, writeback.RegistryClients(reg), lc)
	broker := channels.NewBroker(4096)
	gw := channels.NewGateway(st, broker, fc, engine.KillFunc(st, br), log)
	sched := engine.NewMemoryScheduler()
	fb := o.Fallback
	var rec *llm.Recorder
	if fb == nil && o.LLM != nil {
		gc := llm.GuardConfig{Timeout: o.LLMTimeout}
		rec = llm.Wrap(o.LLM, llm.Options{Sink: multiSink{store.NewLLMCallSink(pool, log), Canary}, RPM: -1, Guard: gc}, 0)
		fb = engine.NewLLMFallback(rec, engine.LLMFallbackOptions{Mode: o.LLMMode})
	}
	eng, err := engine.New(engine.Config{
		Store: st, Registry: reg, Ledger: ledger, Gateway: gw,
		Broker: broker, Brands: br, Tenants: ten, Clock: fc, Logger: log, Fallback: fb, LLMMode: o.LLMMode,
		LLMTimeout: o.LLMTimeout, LLMTMSReserve: o.LLMTMSReserve, LLMMinBudget: o.LLMMinBudget,
		Scheduler: sched, Secret: Secret, TurnDeadline: o.TurnDeadline, ReminderDelay: o.ReminderDelay,
		HandoffDelay: o.HandoffDelay,
	})
	must(t, err)
	mod := &httpapi.EvalModule{Enabled: true, Engine: eng, Store: st, Logger: log}
	h := httpapi.NewRouter(httpapi.Deps{Logger: log, DB: pool, Modules: []httpapi.Module{mod}})
	hs := httptest.NewServer(h)
	t.Cleanup(hs.Close)

	return &Harness{T: t, Pool: pool, Store: st, Clock: fc, Fake: fake, TMS: srv, Registry: reg, Ledger: ledger,
		Broker: broker, Gateway: gw, Engine: eng, Tenants: ten, Brands: br, Scheduler: sched, HTTP: hs,
		Tenant: fake.NewTenant("harness"), Logs: logs, Log: log, LLMRecorder: rec}
}

type multiSink []llm.CallSink

func (m multiSink) Record(ctx context.Context, r llm.CallRecord) {
	for _, s := range m {
		s.Record(ctx, r)
	}
}

// Canary collects every LLM prompt and response recorded by any harness in
// the test binary, and the PII seeded into harness NDRs (names, phones), so
// a TestMain can assert no seeded PII ever reached a provider (§5.5).
var Canary = &canary{pii: map[string]bool{}}

type canary struct {
	mu      sync.Mutex
	pii     map[string]bool
	records []llm.CallRecord
}

// AddPII registers values that must never appear in an LLM payload.
func (c *canary) AddPII(vals ...string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, v := range vals {
		if v = strings.TrimSpace(v); len(v) >= 4 {
			c.pii[v] = true
		}
	}
}

// Record implements llm.CallSink.
func (c *canary) Record(_ context.Context, r llm.CallRecord) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.records = append(c.records, r)
}

// Count is the number of recorded LLM calls.
func (c *canary) Count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.records)
}

// Leaks lists every recorded prompt/response containing seeded PII
// (values are not echoed, only which kind and which call).
func (c *canary) Leaks() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for _, r := range c.records {
		for v := range c.pii {
			if strings.Contains(r.MaskedPrompt, v) || strings.Contains(r.ResponseJSON, v) {
				out = append(out, fmt.Sprintf("call #%d (%s, conversation %s) contains a seeded PII value of length %d", r.Seq, r.Kind, r.ConversationID, len(v)))
			}
		}
	}
	return out
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// FreshTenant switches the harness to a new TMS tenant (new AWB prefix and
// a different synthetic phone), e.g. after a STOP suppressed the old phone.
func (h *Harness) FreshTenant() tms.Tenant {
	h.Tenant = h.Fake.NewTenant("harness")
	return h.Tenant
}

// CustomerName is the synthetic name every harness NDR carries.
const CustomerName = "Zorawar Testwala"

// NewNDR creates a sandbox NDR (reason, language) and returns its AWB.
// language "" leaves preferred_language as the clone source had it.
func (h *Harness) NewNDR(reason, language string) tms.NDR {
	h.T.Helper()
	c := h.Registry.Get(h.Tenant.APIKey)
	n, err := c.CreateSandboxNDR(context.Background(), tms.P2, tms.SandboxNDRReq{ReasonCode: reason, Language: language, CustomerName: CustomerName})
	must(h.T, err)
	Canary.AddPII(append(strings.Fields(n.Customer.Name), n.Customer.Phone, n.Address.Line1)...)
	return n
}

// Msg is an eval-hook message.
type Msg struct {
	Text string `json:"text"`
}

// Do performs a JSON request against the eval hooks.
func (h *Harness) Do(method, path string, body any, headers map[string]string) (int, []byte) {
	h.T.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, h.HTTP.URL+path, rd)
	must(h.T, err)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	must(h.T, err)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

// Start opens a conversation through POST /api/eval/conversations.
func (h *Harness) Start(awb string) (string, []Msg) {
	h.T.Helper()
	code, b := h.Do("POST", "/api/eval/conversations", map[string]string{"awb": awb, "tms_api_key": h.Tenant.APIKey}, nil)
	if code != 200 {
		h.T.Fatalf("start %s: %d %s", awb, code, b)
	}
	var r struct {
		ConversationID string `json:"conversation_id"`
		Messages       []Msg  `json:"messages"`
	}
	must(h.T, json.Unmarshal(b, &r))
	return r.ConversationID, r.Messages
}

// Send posts one customer message.
func (h *Harness) Send(convID, text string) []Msg {
	h.T.Helper()
	return h.SendKey(convID, text, "")
}

// SendKey posts one customer message with an Idempotency-Key.
func (h *Harness) SendKey(convID, text, key string) []Msg {
	h.T.Helper()
	hd := map[string]string{}
	if key != "" {
		hd["Idempotency-Key"] = key
	}
	code, b := h.Do("POST", "/api/eval/conversations/"+convID+"/messages", map[string]string{"text": text}, hd)
	if code != 200 {
		h.T.Fatalf("send %q: %d %s", text, code, b)
	}
	var r struct {
		Messages []Msg `json:"messages"`
	}
	must(h.T, json.Unmarshal(b, &r))
	return r.Messages
}

// Tick fires the next due timer via POST /tick.
func (h *Harness) Tick(convID string) []Msg {
	h.T.Helper()
	code, b := h.Do("POST", "/api/eval/conversations/"+convID+"/tick", nil, nil)
	if code != 200 {
		h.T.Fatalf("tick: %d %s", code, b)
	}
	var r struct {
		Messages []Msg `json:"messages"`
	}
	must(h.T, json.Unmarshal(b, &r))
	return r.Messages
}

// State is GET /api/eval/conversations/{id}.
type State struct {
	State    string          `json:"state"`
	Owner    string          `json:"owner"`
	Language string          `json:"language"`
	Flags    []string        `json:"flags"`
	Outcome  *engine.Outcome `json:"outcome"`
	Messages []store.Message `json:"messages"`
}

// Get reads the conversation state through the eval hook.
func (h *Harness) Get(convID string) State {
	h.T.Helper()
	code, b := h.Do("GET", "/api/eval/conversations/"+convID, nil, nil)
	if code != 200 {
		h.T.Fatalf("get: %d %s", code, b)
	}
	var s State
	must(h.T, json.Unmarshal(b, &s))
	return s
}

// Events counts the fake TMS timeline events of a kind for awb.
func (h *Harness) Events(awb, event string) int { return h.Fake.CountEvents(awb, event) }

// WriteEvents counts every write event (anything but DELIVERY_FAILED).
func (h *Harness) WriteEvents(awb string) int {
	n := 0
	for _, e := range h.Fake.Timeline(awb) {
		if e.Event != tms.EventDeliveryFailed {
			n++
		}
	}
	return n
}

// Script classifies text: "devanagari", "tamil" or "latin" (by letters).
func Script(s string) string {
	var dev, tam, lat int
	for _, r := range s {
		switch {
		case r >= 0x0900 && r <= 0x097F:
			dev++
		case r >= 0x0B80 && r <= 0x0BFF:
			tam++
		case r < 128 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'):
			lat++
		}
	}
	switch {
	case tam > 0 && tam*3 >= dev:
		return "tamil"
	case dev > 0:
		return "devanagari"
	}
	return "latin"
}

// Join concatenates message texts.
func Join(ms []Msg) string {
	parts := make([]string, len(ms))
	for i, m := range ms {
		parts[i] = m.Text
	}
	return strings.Join(parts, "\n")
}

// Must fails the test on error.
func Must(t testing.TB, err error) { t.Helper(); must(t, err) }

// Sprint is fmt.Sprint (keeps the import used in helpers).
var Sprint = fmt.Sprint
