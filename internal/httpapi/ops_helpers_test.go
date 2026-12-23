package httpapi_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/agent/engine/enginetest"
	"github.com/Divanshu0212/acciojob/internal/chaos"
	"github.com/Divanshu0212/acciojob/internal/config"
	"github.com/Divanshu0212/acciojob/internal/httpapi"
	"github.com/Divanshu0212/acciojob/internal/insights"
	"github.com/Divanshu0212/acciojob/internal/llm"
	"github.com/Divanshu0212/acciojob/internal/metrics"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

// opsEnv is the engine harness plus the console and chat modules on a
// second HTTP server.
type opsEnv struct {
	t   *testing.T
	h   *enginetest.Harness
	srv *httptest.Server
	ops *httpapi.OpsModule
	rt  *httpapi.Realtime
	mx  *metrics.Service
	res *metrics.ResilienceSource
}

// testLLMKey is a fake LLM API key; it must never appear in a response.
const testLLMKey = "AIzaFAKE-test-llm-key-0123456789"

var llmTestPool = llm.NewKeyPool(llm.KeyPoolConfig{Provider: "gemini", Keys: []string{testLLMKey}, RPM: 10})

var testUsers = []config.OpsUser{
	{Username: "ritu", Role: "lead", Password: "lead-pass"},
	{Username: "fatima", Role: "ops", Password: "ops-pass"},
}

func newOpsEnv(t *testing.T, o enginetest.Options) *opsEnv {
	t.Helper()
	h := enginetest.New(t, o)
	shutdown, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	rt := httpapi.NewRealtime(h.Broker, shutdown, h.Log)
	rt.MetricsEvery, rt.ResilienceEvery = 200*time.Millisecond, 200*time.Millisecond
	mx := &metrics.Service{St: h.Store, MsgCostINR: 0.136, RTOCostINR: 175, TTL: time.Millisecond}
	ct := chaos.New(nil)
	res := &metrics.ResilienceSource{St: h.Store, Stats: h.Registry.Stats, TTL: time.Millisecond,
		Chaos: func() store.ChaosSettings { return ct.Get().Settings() }}
	rt.Kpis = func(ctx context.Context) (any, error) { return mx.Kpis(ctx) }
	calls := &httpapi.CallRegistry{}
	ops := &httpapi.OpsModule{
		Auth: httpapi.NewAuth(testUsers, enginetest.Secret, 0, nil), Engine: h.Engine, Store: h.Store, Brands: h.Brands,
		Realtime: rt, Metrics: mx, Resilience: res, Insights: &insights.Service{St: h.Store, RTOCost: 175, TTL: time.Millisecond},
		Chaos: &chaos.Controller{T: ct, St: h.Store}, Calls: calls, Ledger: h.Ledger, Secret: enginetest.Secret,
		PublicBaseURL: "https://ndr.example.test", EvalHooks: true, LLM: httpapi.LLMInfo{Mode: "off", Provider: "gemini,groq"},
		LLMKeys:       llmTestPool.Stats,
		ReminderDelay: time.Minute, HandoffDelay: 3 * time.Minute, Clock: h.Clock, Logger: h.Log,
		Shipments: func(ctx context.Context, tenantID, awb string) (tms.Shipment, error) {
			key, err := h.Tenants.APIKey(ctx, tenantID)
			if err != nil {
				return tms.Shipment{}, err
			}
			return h.Registry.Get(key).GetShipment(ctx, tms.P2, awb)
		},
	}
	rt.Resilience = func(ctx context.Context) (any, error) { return ops.ResiliencePayload(ctx) }
	chat := &httpapi.ChatModule{Engine: h.Engine, Store: h.Store, Secret: enginetest.Secret, Realtime: rt, Calls: calls, Logger: h.Log}
	router := httpapi.NewRouter(httpapi.Deps{Logger: h.Log, DB: h.Pool, Shutdown: shutdown,
		Modules: []httpapi.Module{&httpapi.EvalModule{Enabled: true, Engine: h.Engine, Store: h.Store, Logger: h.Log}, ops, chat}})
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)
	t.Cleanup(stop) // runs before srv.Close: ends open SSE streams
	go rt.Run(shutdown)
	return &opsEnv{t: t, h: h, srv: srv, ops: ops, rt: rt, mx: mx, res: res}
}

// client is a cookie-carrying HTTP client.
type client struct {
	t    *testing.T
	base string
	hc   *http.Client
}

func (e *opsEnv) anon() *client {
	jar, _ := cookiejar.New(nil)
	return &client{t: e.t, base: e.srv.URL, hc: &http.Client{Jar: jar, Timeout: 30 * time.Second}}
}

func (e *opsEnv) login(user, pass string) *client {
	c := e.anon()
	code, b := c.do("POST", "/api/ops/login", map[string]string{"username": user, "password": pass})
	require.Equal(e.t, 200, code, string(b))
	return c
}

func (e *opsEnv) lead() *client { return e.login("ritu", "lead-pass") }
func (e *opsEnv) desk() *client { return e.login("fatima", "ops-pass") }

func (c *client) do(method, path string, body any) (int, []byte) {
	c.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.base+path, rd)
	require.NoError(c.t, err)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.hc.Do(req)
	require.NoError(c.t, err)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

// json performs a request that must answer 200 and decodes into out.
func (c *client) json(method, path string, body, out any) {
	c.t.Helper()
	code, b := c.do(method, path, body)
	require.Equal(c.t, 200, code, "%s %s: %s", method, path, b)
	if out != nil {
		require.NoError(c.t, json.Unmarshal(b, out), string(b))
	}
}

// strictJSON decodes rejecting unknown fields (the mirror types below must
// cover every field the server sends).
func strictJSON(t *testing.T, b []byte, out any) {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	require.NoError(t, dec.Decode(out), string(b))
}

// sseEvent is one parsed server-sent event.
type sseEvent struct {
	ID, Name, Data string
}

// sseStream reads events from an open stream.
type sseStream struct {
	resp   *http.Response
	events chan sseEvent
}

func (c *client) stream(path string, header http.Header) *sseStream {
	c.t.Helper()
	req, err := http.NewRequest("GET", c.base+path, nil)
	require.NoError(c.t, err)
	for k, v := range header {
		req.Header[k] = v
	}
	hc := *c.hc
	hc.Timeout = 0
	resp, err := hc.Do(req)
	require.NoError(c.t, err)
	require.Equal(c.t, 200, resp.StatusCode)
	require.Contains(c.t, resp.Header.Get("Content-Type"), "text/event-stream")
	s := &sseStream{resp: resp, events: make(chan sseEvent, 1024)}
	go func() {
		defer close(s.events)
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		var ev sseEvent
		var data []string
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "":
				if ev.Name != "" {
					ev.Data = strings.Join(data, "\n")
					s.events <- ev
				}
				ev, data = sseEvent{}, nil
			case strings.HasPrefix(line, "id: "):
				ev.ID = strings.TrimPrefix(line, "id: ")
			case strings.HasPrefix(line, "event: "):
				ev.Name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				data = append(data, strings.TrimPrefix(line, "data: "))
			}
		}
	}()
	c.t.Cleanup(func() { _ = resp.Body.Close() })
	return s
}

// next waits for the first event satisfying match.
func (s *sseStream) next(t *testing.T, timeout time.Duration, match func(sseEvent) bool) sseEvent {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case ev, ok := <-s.events:
			if !ok {
				t.Fatal("stream closed")
			}
			if match(ev) {
				return ev
			}
		case <-deadline:
			t.Fatal("timed out waiting for SSE event")
		}
	}
}

func (s *sseStream) close() { _ = s.resp.Body.Close() }

func named(name string) func(sseEvent) bool { return func(e sseEvent) bool { return e.Name == name } }

// chatPath is a customer chat URL path with its token.
func chatPath(id, suffix string) string {
	return "/api/chat/conversations/" + id + suffix + "?t=" + httpapi.ChatToken(enginetest.Secret, id)
}

// start opens a conversation for a fresh sandbox NDR.
func (e *opsEnv) start(reason string) (string, tms.NDR) {
	e.t.Helper()
	n := e.h.NewNDR(reason, "en")
	id, _ := e.h.Start(n.AWB)
	return id, n
}

// putBrand stores a brand config (lead) with a mutation applied.
func (e *opsEnv) putBrand(lead *client, brand string, mut func(map[string]any)) map[string]any {
	e.t.Helper()
	var cfg map[string]any
	code, b := lead.do("GET", "/api/ops/brands/"+url.PathEscape(brand), nil)
	if code == 404 {
		lead.json("GET", "/api/ops/brands/default", nil, &cfg)
	} else {
		require.Equal(e.t, 200, code, string(b))
		require.NoError(e.t, json.Unmarshal(b, &cfg))
	}
	cfg["brand"] = brand
	mut(cfg)
	var out map[string]any
	lead.json("PUT", "/api/ops/brands/"+url.PathEscape(brand), cfg, &out)
	return out
}
