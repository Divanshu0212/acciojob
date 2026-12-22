package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakePinger struct{ err error }

func (p fakePinger) Ping(context.Context) error { return p.err }

func do(t *testing.T, h http.Handler, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

func TestHealthAndReady(t *testing.T) {
	h := NewRouter(Deps{DB: fakePinger{}})
	assert.Equal(t, http.StatusOK, do(t, h, "GET", "/healthz").Code)
	rec := do(t, h, "GET", "/readyz")
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"status":"ok","checks":{"db":"ok"}}`, rec.Body.String())

	down := NewRouter(Deps{
		DB:          fakePinger{err: errors.New("down")},
		ReadyChecks: []ReadyCheck{{Name: "tms", Check: func(context.Context) error { return nil }}},
	})
	assert.Equal(t, http.StatusOK, do(t, down, "GET", "/healthz").Code)
	rec = do(t, down, "GET", "/readyz")
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.JSONEq(t, `{"status":"unavailable","checks":{"db":"fail","tms":"ok"}}`, rec.Body.String())
}

func TestModulesAndAPINotFound(t *testing.T) {
	h := NewRouter(Deps{Modules: []Module{
		ModuleFunc(func(r chi.Router) {
			r.Route("/api/eval", func(r chi.Router) {
				r.Post("/conversations", func(w http.ResponseWriter, _ *http.Request) {
					WriteJSON(w, http.StatusCreated, map[string]string{"ok": "1"})
				})
			})
		}),
		ModuleFunc(func(r chi.Router) {
			r.Get("/api/ops/a", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
		}),
		ModuleFunc(func(r chi.Router) {
			r.Group(func(r chi.Router) {
				r.Get("/api/ops/stream", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
			})
		}),
	}})

	assert.Equal(t, http.StatusCreated, do(t, h, "POST", "/api/eval/conversations").Code)
	assert.Equal(t, http.StatusNoContent, do(t, h, "GET", "/api/ops/a").Code)
	assert.Equal(t, http.StatusNoContent, do(t, h, "GET", "/api/ops/stream").Code)

	for _, p := range []string{"/api/nope", "/api/eval/nope", "/webhooks/x", "/api"} {
		rec := do(t, h, "GET", p)
		assert.Equal(t, http.StatusNotFound, rec.Code, p)
		assert.Contains(t, rec.Header().Get("Content-Type"), "application/json", p)
		var body ErrorBody
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body), p)
		assert.Equal(t, "not_found", body.Error.Code)
	}
	rec := do(t, h, "GET", "/api/eval/conversations")
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
}

func TestSPA(t *testing.T) {
	fsys := fstest.MapFS{
		"index.html":       {Data: []byte("<html>app</html>")},
		"assets/app-1.js":  {Data: []byte("console.log(1)")},
		"favicon.svg":      {Data: []byte("<svg/>")},
		".gitkeep":         {Data: nil},
		"assets/.hidden":   {Data: []byte("x")},
		"assets/nested/ok": {Data: []byte("ok")},
	}
	h := NewRouter(Deps{Static: fsys})

	rec := do(t, h, "GET", "/")
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "<html>app</html>", rec.Body.String())

	rec = do(t, h, "GET", "/console/conversations/123")
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "<html>app</html>", rec.Body.String())

	rec = do(t, h, "GET", "/assets/app-1.js")
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Header().Get("Cache-Control"), "immutable")

	assert.Equal(t, http.StatusOK, do(t, h, "GET", "/favicon.svg").Code)
	assert.Equal(t, http.StatusNotFound, do(t, h, "GET", "/assets/missing.js").Code)
	assert.Equal(t, http.StatusNotFound, do(t, h, "GET", "/.gitkeep").Code)
	assert.Equal(t, http.StatusNotFound, do(t, h, "GET", "/assets/.hidden").Code)
	assert.Equal(t, http.StatusMethodNotAllowed, do(t, h, "POST", "/somewhere").Code)
}

func TestSPAPlaceholderWhenUnbuilt(t *testing.T) {
	for _, fsys := range []fstest.MapFS{{".gitkeep": {}}, nil} {
		deps := Deps{}
		if fsys != nil {
			deps.Static = fsys
		}
		rec := do(t, NewRouter(deps), "GET", "/console")
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Contains(t, rec.Body.String(), "UI has not been built")
	}
}

func TestRecoverer(t *testing.T) {
	h := NewRouter(Deps{Modules: []Module{ModuleFunc(func(r chi.Router) {
		r.Get("/api/boom", func(http.ResponseWriter, *http.Request) { panic("boom") })
	})}})
	rec := do(t, h, "GET", "/api/boom")
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Contains(t, rec.Body.String(), `"internal"`)
}

func TestDecodeJSON(t *testing.T) {
	type req struct {
		Text string `json:"text"`
	}
	cases := map[string]int{
		`{"text":"hi"}`:          http.StatusOK,
		`{"text":"hi","x":1}`:    http.StatusBadRequest,
		`{"text":1}`:             http.StatusBadRequest,
		`{"text":"a"}{"text":2}`: http.StatusBadRequest,
		``:                       http.StatusBadRequest,
	}
	for body, want := range cases {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/", strings.NewReader(body))
		var dst req
		if DecodeJSON(rec, r, &dst) {
			rec.WriteHeader(http.StatusOK)
		}
		assert.Equal(t, want, rec.Code, body)
	}
}

// Every kind of answer carries the headers: the app, the API, an error.
func TestSecurityHeaders(t *testing.T) {
	h := NewRouter(Deps{Static: fstest.MapFS{"index.html": {Data: []byte("<html></html>")}}})
	for _, p := range []string{"/", "/c/some-chat", "/healthz", "/api/nope"} {
		hd := do(t, h, "GET", p).Header()
		assert.Contains(t, hd.Get("Content-Security-Policy"), "script-src 'self';", p)
		assert.Contains(t, hd.Get("Content-Security-Policy"), "frame-ancestors 'none'", p)
		assert.Equal(t, "DENY", hd.Get("X-Frame-Options"), p)
		assert.Equal(t, "nosniff", hd.Get("X-Content-Type-Options"), p)
		assert.Equal(t, "same-origin", hd.Get("Referrer-Policy"), p)
		assert.Empty(t, hd.Get("Strict-Transport-Security"), "plain http: %s", p)
	}
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.NotEmpty(t, rec.Header().Get("Strict-Transport-Security"))
}
