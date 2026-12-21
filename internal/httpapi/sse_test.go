package httpapi_test

import (
	"bufio"
	"context"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/httpapi"
)

func hubServer(t *testing.T, hub *httpapi.Hub, shutdown context.Context, readTimeout time.Duration) *httptest.Server {
	srv := httptest.NewUnstartedServer(httpapi.NewRouter(httpapi.Deps{Modules: []httpapi.Module{httpapi.ModuleFunc(func(r chi.Router) {
		r.Get("/api/test/stream", func(w http.ResponseWriter, r *http.Request) {
			hub.Serve(w, r, shutdown, func(e httpapi.SSEEvent) bool { return e.Key == "" || e.Key == r.URL.Query().Get("k") })
		})
	})}}))
	srv.Config.ReadTimeout = readTimeout
	srv.Start()
	t.Cleanup(srv.Close)
	return srv
}

// events reads n complete events (id/event/data) from the stream.
func readEvents(t *testing.T, resp *http.Response, n int, timeout time.Duration) []sseEvent {
	t.Helper()
	ch := make(chan []sseEvent, 1)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		var out []sseEvent
		var ev sseEvent
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "":
				if ev.Name != "" {
					out = append(out, ev)
					if len(out) == n {
						ch <- out
						return
					}
				}
				ev = sseEvent{}
			case strings.HasPrefix(line, "id: "):
				ev.ID = line[4:]
			case strings.HasPrefix(line, "event: "):
				ev.Name = line[7:]
			case strings.HasPrefix(line, "data: "):
				ev.Data = line[6:]
			}
		}
		ch <- out
	}()
	select {
	case out := <-ch:
		require.Len(t, out, n)
		return out
	case <-time.After(timeout):
		t.Fatalf("timed out reading %d events", n)
	}
	return nil
}

func open(t *testing.T, url string, h http.Header) *http.Response {
	req, _ := http.NewRequest("GET", url, nil)
	for k, v := range h {
		req.Header[k] = v
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { resp.Body.Close() })
	require.Equal(t, 200, resp.StatusCode)
	assert.Equal(t, "no", resp.Header.Get("X-Accel-Buffering"))
	assert.Contains(t, resp.Header.Get("Content-Type"), "text/event-stream")
	return resp
}

func TestHubReplayFilterAndRing(t *testing.T) {
	hub := httpapi.NewHub(3)
	shutdown, stop := context.WithCancel(context.Background())
	defer stop()
	srv := hubServer(t, hub, shutdown, 0)

	hub.Publish("a", "k1", map[string]int{"n": 1})
	id1 := hub.LastID()
	hub.Publish("b", "k2", map[string]int{"n": 2})
	hub.Publish("c", "k1", map[string]int{"n": 3})

	// replay after id1, filtered to k1
	resp := open(t, srv.URL+"/api/test/stream?k=k1&last_event_id="+id1, nil)
	evs := readEvents(t, resp, 1, 3*time.Second)
	assert.Equal(t, "c", evs[0].Name)
	assert.Equal(t, `{"n":3}`, evs[0].Data)

	// header form, then live events follow the backlog
	resp2 := open(t, srv.URL+"/api/test/stream?k=k2", http.Header{"Last-Event-Id": {id1}})
	go func() {
		time.Sleep(100 * time.Millisecond)
		hub.Publish("d", "k2", 4)
		hub.Broadcast("tick", "", 5) // no id, not stored
	}()
	evs = readEvents(t, resp2, 3, 3*time.Second)
	assert.Equal(t, []string{"b", "d", "tick"}, []string{evs[0].Name, evs[1].Name, evs[2].Name})
	assert.NotEmpty(t, evs[1].ID)
	assert.Empty(t, evs[2].ID)

	// the ring holds 3: id1 has fallen out after two more publishes
	hub.Publish("e", "k1", 6)
	hub.Publish("f", "k1", 7)
	resp3 := open(t, srv.URL+"/api/test/stream?k=k1&last_event_id="+id1, nil)
	go func() { time.Sleep(100 * time.Millisecond); hub.Publish("g", "k1", 8) }()
	evs = readEvents(t, resp3, 1, 3*time.Second)
	assert.Equal(t, "g", evs[0].Name, "no partial replay when the id is too old")
	// an id from another process lifetime is ignored the same way
	resp4 := open(t, srv.URL+"/api/test/stream?k=k1&last_event_id=zzz-1", nil)
	go func() { time.Sleep(100 * time.Millisecond); hub.Publish("h", "k1", 9) }()
	evs = readEvents(t, resp4, 1, 3*time.Second)
	assert.Equal(t, "h", evs[0].Name)
}

func TestHubSurvivesReadTimeoutAndStopsOnShutdown(t *testing.T) {
	hub := httpapi.NewHub(0)
	hub.Heartbeat = 100 * time.Millisecond
	shutdown, stop := context.WithCancel(context.Background())
	srv := hubServer(t, hub, shutdown, 300*time.Millisecond)
	resp := open(t, srv.URL+"/api/test/stream", nil)
	sc := bufio.NewScanner(resp.Body)
	got := make(chan string, 100)
	go func() {
		for sc.Scan() {
			got <- sc.Text()
		}
		close(got)
	}()
	time.Sleep(800 * time.Millisecond) // past the server's ReadTimeout
	hub.Publish("late", "", 1)
	sawPing, sawLate := false, false
	deadline := time.After(3 * time.Second)
	for !sawLate {
		select {
		case l, ok := <-got:
			require.True(t, ok, "stream closed early")
			sawPing = sawPing || l == ": ping"
			sawLate = sawLate || l == "event: late"
		case <-deadline:
			t.Fatal("no event after the read timeout")
		}
	}
	assert.True(t, sawPing, "heartbeat comments")
	assert.Equal(t, 1, hub.Subscribers())
	stop()
	select {
	case <-func() chan struct{} {
		c := make(chan struct{})
		go func() {
			for range got {
			}
			close(c)
		}()
		return c
	}():
	case <-time.After(3 * time.Second):
		t.Fatal("stream not closed on shutdown")
	}
	assert.Eventually(t, func() bool { return hub.Subscribers() == 0 }, time.Second, 10*time.Millisecond)
}

func TestSPAFallthrough(t *testing.T) {
	static := fstest.MapFS{"index.html": {Data: []byte("<html>app</html>")}, "assets/app.js": {Data: []byte("js")}}
	srv := httptest.NewServer(httpapi.NewRouter(httpapi.Deps{Static: fs.FS(static)}))
	defer srv.Close()
	for _, p := range []string{"/c/11111111-1111-1111-1111-111111111111?t=abc", "/ops", "/ops/c/123", "/ops/metrics"} {
		resp, err := http.Get(srv.URL + p)
		require.NoError(t, err)
		b := make([]byte, 64)
		n, _ := resp.Body.Read(b)
		resp.Body.Close()
		assert.Equal(t, 200, resp.StatusCode, p)
		assert.Equal(t, "<html>app</html>", string(b[:n]), p)
	}
	resp, err := http.Get(srv.URL + "/api/ops/whatever")
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, 404, resp.StatusCode)
	assert.Contains(t, resp.Header.Get("Content-Type"), "application/json")
}
