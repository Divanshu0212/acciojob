// Package web embeds the built single-page app (web/dist, produced by the
// Vite build). Only dist/.gitkeep is committed; when the UI has not been
// built the server falls back to a small built-in placeholder page.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// Dist returns the built SPA rooted at dist/.
func Dist() fs.FS {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err) // impossible: dist is embedded at compile time
	}
	return sub
}
