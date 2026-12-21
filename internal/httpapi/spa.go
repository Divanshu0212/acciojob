package httpapi

import (
	"bytes"
	"errors"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
)

// spaHandler serves the embedded SPA: real files as-is, extension-less
// client routes fall back to index.html, and a placeholder page when the UI
// has not been built (only web/dist/.gitkeep is committed).
type spaHandler struct {
	fsys  fs.FS
	index []byte // nil when index.html is missing
}

func newSPAHandler(fsys fs.FS) *spaHandler {
	h := &spaHandler{fsys: fsys}
	if fsys != nil {
		if b, err := fs.ReadFile(fsys, "index.html"); err == nil {
			h.index = b
		}
	}
	return h
}

func (h *spaHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		WriteError(w, http.StatusMethodNotAllowed, "method_not_allowed", r.Method+" not allowed on "+r.URL.Path)
		return
	}
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")

	if name != "" && name != "index.html" && h.fsys != nil && !hasDotSegment(name) {
		if f, err := h.fsys.Open(name); err == nil {
			st, statErr := f.Stat()
			_ = f.Close()
			if statErr == nil && !st.IsDir() {
				if strings.HasPrefix(name, "assets/") { // Vite content-hashed output
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				http.ServeFileFS(w, r, h.fsys, name) //nolint:gosec // name is path.Clean-ed and fs.FS rejects ".." (G703 false positive)
				return
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
	}

	// Missing asset-looking paths are real 404s, not the app shell.
	if ext := path.Ext(name); ext != "" && ext != ".html" {
		http.NotFound(w, r)
		return
	}

	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	body := h.index
	if body == nil {
		body = placeholderPage
	}
	http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(body))
}

// hasDotSegment rejects dotfiles such as .gitkeep.
func hasDotSegment(name string) bool {
	for _, seg := range strings.Split(name, "/") {
		if strings.HasPrefix(seg, ".") {
			return true
		}
	}
	return false
}

var placeholderPage = []byte(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>NDR Rescue</title>
<style>body{font-family:system-ui,sans-serif;max-width:40rem;margin:4rem auto;padding:0 1rem;color:#222}code{background:#f2f2f2;padding:.1rem .3rem;border-radius:3px}</style>
</head><body>
<h1>NDR Rescue API is running</h1>
<p>The web UI has not been built into this binary. Run <code>make web</code> and rebuild, or use the API directly.</p>
<p>Probes: <a href="/healthz">/healthz</a> · <a href="/readyz">/readyz</a></p>
</body></html>
`)
