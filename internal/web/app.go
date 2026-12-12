package web

import (
	"bytes"
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
)

// dist holds the built React app. `make web` (and the Dockerfile's Node stage)
// write it here; a fresh checkout has only dist/.gitkeep, so Go builds and
// tests need no Node. Without dist/index.html the server shows placeholder.html.
//
//go:embed all:dist
var dist embed.FS

// builtApp returns the embedded build, rooted at the dist directory.
func builtApp() fs.FS {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err) // dist is a literal directory name, so this cannot happen
	}
	return sub
}

// contentTypes are served by file extension, so the answer does not depend on
// the host's MIME database.
var contentTypes = map[string]string{
	".html":        "text/html; charset=utf-8",
	".js":          "text/javascript; charset=utf-8",
	".mjs":         "text/javascript; charset=utf-8",
	".css":         "text/css; charset=utf-8",
	".json":        "application/json",
	".map":         "application/json",
	".webmanifest": "application/manifest+json",
	".txt":         "text/plain; charset=utf-8",
	".svg":         "image/svg+xml",
	".png":         "image/png",
	".jpg":         "image/jpeg",
	".jpeg":        "image/jpeg",
	".gif":         "image/gif",
	".webp":        "image/webp",
	".avif":        "image/avif",
	".ico":         "image/x-icon",
	".woff":        "font/woff",
	".woff2":       "font/woff2",
	".wasm":        "application/wasm",
}

// appHandler serves the built app from fsys. Hashed files under /assets/ are
// cached for a year; everything else is revalidated each time. A path with no
// file extension that matches no file gets index.html, so client-side routes
// load. A missing file with an extension is a 404. /v1/ never reaches this handler:
// the mux sends it to the service forward.
func appHandler(fsys fs.FS) http.Handler {
	index, err := fs.ReadFile(fsys, "index.html")
	if err != nil {
		return placeholderHandler()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.NotFound(w, r)
			return
		}
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if hasDotSegment(name) {
			http.NotFound(w, r)
			return
		}
		body := index
		if name != "" && name != "index.html" {
			if data, err := fs.ReadFile(fsys, name); err == nil {
				body = data
			} else if path.Ext(name) != "" {
				http.NotFound(w, r)
				return
			} else {
				name = "index.html" // a client-side route
			}
		} else {
			name = "index.html"
		}
		h := w.Header()
		if ct, ok := contentTypes[strings.ToLower(path.Ext(name))]; ok {
			h.Set("Content-Type", ct)
		}
		if strings.HasPrefix(name, "assets/") {
			h.Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			h.Set("Cache-Control", "no-cache")
		}
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(body))
	})
}

// placeholderHandler is the page shown when the binary was built without the
// React app.
func placeholderHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(placeholder)
	})
}

// hasDotSegment reports whether any path segment starts with a dot, such as
// the .gitkeep file in dist.
func hasDotSegment(name string) bool {
	for _, part := range strings.Split(name, "/") {
		if strings.HasPrefix(part, ".") {
			return true
		}
	}
	return false
}
