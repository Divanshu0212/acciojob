// Package httpapi is the HTTP surface: chi router, middleware, health probes,
// SPA serving, and the Module seam that feature areas plug into.
//
// Adding routes (one file per area, no edits to router.go needed beyond
// appending the module in cmd/server):
//
//	// internal/httpapi/eval.go
//	type EvalModule struct{ Engine *agent.Engine; Enabled bool }
//	func (m EvalModule) Mount(r chi.Router) {
//		if !m.Enabled { return }               // 404 via the JSON not-found handler
//		r.Route("/api/eval", func(r chi.Router) { ... })
//	}
//
// Then in cmd/server/main.go: deps.Modules = append(deps.Modules, httpapi.EvalModule{...}).
//
// Prefix ownership (chi panics if two modules Mount/Route the same prefix):
//
//	/api/eval/*      eval.go       (exclusive: may use r.Route)
//	/api/chat/*      chat.go       (exclusive: may use r.Route)
//	/webhooks/*      webhooks.go   (exclusive: may use r.Route)
//	/api/ops/*       SHARED by ops.go and sse.go: register full paths inside
//	                 r.Group(func(r chi.Router){ r.Use(auth); r.Get("/api/ops/stream", h) })
//	                 and never r.Route("/api/ops", ...).
//
// Use WriteJSON / WriteError (respond.go) for every JSON response so error
// shapes stay uniform. Do not log request or response bodies (PII).
package httpapi

import (
	"context"
	"io/fs"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

// Module is a feature area that registers its own routes on the root router.
type Module interface {
	Mount(r chi.Router)
}

// ModuleFunc adapts a function to Module.
type ModuleFunc func(r chi.Router)

// Mount implements Module.
func (f ModuleFunc) Mount(r chi.Router) { f(r) }

// Pinger is the slice of *pgxpool.Pool that /readyz needs.
type Pinger interface {
	Ping(ctx context.Context) error
}

// ReadyCheck is an extra readiness probe (e.g. cached TMS ping).
type ReadyCheck struct {
	Name  string
	Check func(ctx context.Context) error
}

// Deps are the router's dependencies. Only Logger is required.
type Deps struct {
	Logger *slog.Logger
	// DB is pinged by /readyz. Nil means "no database check".
	DB Pinger
	// ReadyChecks are additional /readyz checks.
	ReadyChecks []ReadyCheck
	// Modules register feature routes, in order.
	Modules []Module
	// Static is the SPA file system (normally web.Dist()). Nil disables it.
	Static fs.FS
	// Shutdown is cancelled when graceful shutdown starts. Long-lived
	// handlers (SSE) must select on Shutdown.Done() and return, otherwise
	// http.Server.Shutdown waits for them until its timeout.
	Shutdown context.Context
}

// trustedProxyPrefixes are peers allowed to set X-Forwarded-For.
var trustedProxyPrefixes = []string{
	"127.0.0.0/8", "::1/128", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "fc00::/7",
}

// NewRouter builds the HTTP handler.
func NewRouter(deps Deps) http.Handler {
	log := deps.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}

	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	// Client IP from X-Forwarded-For only when the TCP peer is a private
	// address (Caddy / docker network / platform proxy); direct clients
	// cannot spoof it. Read with middleware.GetClientIP(ctx).
	r.Use(middleware.ClientIPFromXFF(trustedProxyPrefixes...))
	r.Use(requestLogger(log))
	r.Use(securityHeaders)
	r.Use(recoverer(log))

	// Set before modules mount so sub-routers inherit them.
	spa := newSPAHandler(deps.Static)
	r.NotFound(func(w http.ResponseWriter, req *http.Request) {
		if isAPIPath(req.URL.Path) {
			WriteError(w, http.StatusNotFound, "not_found", "no route for "+req.Method+" "+req.URL.Path)
			return
		}
		spa.ServeHTTP(w, req)
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, req *http.Request) {
		WriteError(w, http.StatusMethodNotAllowed, "method_not_allowed", req.Method+" not allowed on "+req.URL.Path)
	})

	r.Get("/healthz", healthz)
	r.Get("/readyz", readyz(deps.DB, deps.ReadyChecks))

	for _, m := range deps.Modules {
		m.Mount(r)
	}
	return r
}
