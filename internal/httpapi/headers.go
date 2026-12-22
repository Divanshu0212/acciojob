package httpapi

import (
	"net/http"
	"strings"
)

// contentSecurityPolicy fits the SPA as it is built: its own scripts, inline
// style attributes (charts, meters), Google's font files, and calls to its
// own API. Nothing may frame it: a chat link or the console inside somebody
// else's page is how a "yes" gets clicked by accident.
var contentSecurityPolicy = strings.Join([]string{
	"default-src 'self'",
	"script-src 'self'",
	"style-src 'self' 'unsafe-inline' https://fonts.googleapis.com",
	"font-src 'self' https://fonts.gstatic.com",
	"img-src 'self' data:",
	"connect-src 'self'",
	"object-src 'none'",
	"base-uri 'self'",
	"form-action 'self'",
	"frame-ancestors 'none'",
}, "; ")

// securityHeaders sets the browser-side protections on every response.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin") // a chat URL is the key to the chat
		h.Set("Permissions-Policy", "microphone=(self), camera=(), geolocation=()")
		// The proxy in front (Render, Caddy) ends TLS and says so.
		if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}
