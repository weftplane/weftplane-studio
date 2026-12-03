package main

import (
	"io/fs"
	"net/http"
	"os"
	"path"
	"strings"

	"github.com/weftplane/weftplane-studio/internal/httpx"
)

// documentCSP is the exact policy carried by HTML/document responses,
// including trusted-types and upgrade-insecure-requests. API responses
// keep the tighter default-src none policy from httpx.Middleware.
const documentCSP = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; require-trusted-types-for 'script'; upgrade-insecure-requests"

var staticMIME = map[string]string{
	".html":        "text/html; charset=utf-8",
	".js":          "text/javascript; charset=utf-8",
	".mjs":         "text/javascript; charset=utf-8",
	".css":         "text/css; charset=utf-8",
	".json":        "application/json",
	".map":         "application/json",
	".svg":         "image/svg+xml",
	".png":         "image/png",
	".ico":         "image/x-icon",
	".woff":        "font/woff",
	".woff2":       "font/woff2",
	".ttf":         "font/ttf",
	".txt":         "text/plain; charset=utf-8",
	".webmanifest": "application/manifest+json",
}

// staticHandler serves the built SPA. Source precedence: STUDIO_STATIC_DIR
// on disk, else the dist compiled in under the studioembed tag, else a
// 503 problem (the SPA was never built into this binary). Extension-less
// routes fall back to index.html; missing hashed assets are 404s.
func staticHandler(dir string) http.Handler {
	var source fs.FS
	if dir != "" {
		source = os.DirFS(dir)
	} else if embedded := embeddedDist(); embedded != nil {
		if sub, err := fs.Sub(embedded, "dist"); err == nil {
			source = sub
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", documentCSP)
		h.Set("X-Content-Type-Options", "nosniff")
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			httpx.WriteProblem(w, r, httpx.Problem{
				Type: "method-not-allowed", Title: "Static surface is read-only",
				Status: http.StatusMethodNotAllowed,
			})
			return
		}
		if source == nil {
			httpx.WriteProblem(w, r, httpx.Problem{
				Type: "spa-unbuilt", Title: "web/dist is not built",
				Status: http.StatusServiceUnavailable,
			})
			return
		}
		// Anchored clean: the leading slash means the result can never
		// climb above the source root.
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if name == "" {
			name = "index.html"
		}
		data, err := fs.ReadFile(source, name)
		if err != nil && path.Ext(name) == "" {
			name = "index.html"
			data, err = fs.ReadFile(source, name)
		}
		if err != nil {
			httpx.WriteProblem(w, r, httpx.Problem{
				Type: "not-found", Title: "Not found", Status: http.StatusNotFound,
			})
			return
		}
		if ctype, ok := staticMIME[path.Ext(name)]; ok {
			h.Set("Content-Type", ctype)
		} else {
			h.Set("Content-Type", "application/octet-stream")
		}
		if strings.HasPrefix(r.URL.Path, "/assets/") {
			h.Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			h.Set("Cache-Control", "no-cache")
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	})
}
