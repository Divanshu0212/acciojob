package httpapi

import (
	"context"
	"net/http"
	"time"
)

// healthz is the liveness probe: the process is up and serving.
func healthz(w http.ResponseWriter, _ *http.Request) {
	WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// readyz is the readiness probe: the database (and any extra checks) answer.
func readyz(db Pinger, extra []ReadyCheck) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()

		checks := map[string]string{}
		ok := true
		run := func(name string, fn func(context.Context) error) {
			if err := fn(ctx); err != nil {
				checks[name] = "fail"
				ok = false
				return
			}
			checks[name] = "ok"
		}
		if db != nil {
			run("db", db.Ping)
		}
		for _, c := range extra {
			run(c.Name, c.Check)
		}

		status, code := http.StatusOK, "ok"
		if !ok {
			status, code = http.StatusServiceUnavailable, "unavailable"
		}
		WriteJSON(w, status, map[string]any{"status": code, "checks": checks})
	}
}
