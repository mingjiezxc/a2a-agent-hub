// Package webui serves the embedded React build (SPA fallback).
package webui

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed all:dist
var distFS embed.FS

type handler struct {
	fs fs.FS
}

// Handler returns a handler serving internal/webui/dist with SPA fallback.
func Handler() http.Handler {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		panic(err)
	}
	return &handler{fs: sub}
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	upath := path.Clean("/" + r.URL.Path)
	rel := strings.TrimPrefix(upath, "/")
	if rel == "" {
		rel = "index.html"
	}

	if f, err := h.fs.Open(rel); err == nil {
		_ = f.Close()
		h.serveFile(w, r, rel, upath)
		return
	}

	// Missing asset: don't fall back to HTML, it breaks module loading.
	if strings.HasPrefix(upath, "/assets/") || path.Ext(upath) != "" {
		http.NotFound(w, r)
		return
	}

	if f, err := h.fs.Open("index.html"); err == nil {
		_ = f.Close()
		h.serveFile(w, r, "index.html", upath)
		return
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = w.Write([]byte("Web UI is not built. Run `make web` or use the Docker image.\n"))
}

func (h *handler) serveFile(w http.ResponseWriter, r *http.Request, name, upath string) {
	if strings.HasPrefix(upath, "/assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	http.ServeFileFS(w, r, h.fs, name)
}
