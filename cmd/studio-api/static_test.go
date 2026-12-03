package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/weftplane/weftplane-studio/internal/config"
)

func staticTestHandler(t *testing.T, dir string) http.Handler {
	t.Helper()
	k := newSignKey(t)
	return apiHandler(config.Config{StaticDir: dir, PickupEnabled: true}, apiDeps{auth: testAuthorizer(t, k)}, testLog())
}

func TestStaticServesSPA(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"index.html":      "<!doctype html><html><body>studio</body></html>",
		"assets/app.js":   "export {};",
		"assets/app.css":  "body{}",
		"assets/logo.svg": "<svg/>",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	h := staticTestHandler(t, dir)

	t.Run("root document carries the exact CSP", func(t *testing.T) {
		rec := serve(t, h, http.MethodGet, "/", "", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("root status: %d", rec.Code)
		}
		if got := rec.Header().Get("Content-Security-Policy"); got != documentCSP {
			t.Fatalf("document CSP: %q", got)
		}
		if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("nosniff: %q", got)
		}
		if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
			t.Fatalf("content type: %q", got)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
			t.Fatalf("document cache-control: %q", got)
		}
	})

	t.Run("spa routes fall back to index", func(t *testing.T) {
		rec := serve(t, h, http.MethodGet, "/workspaces/ws-1/drafts", "", nil)
		if rec.Code != http.StatusOK || rec.Body.String() != files["index.html"] {
			t.Fatalf("spa fallback: %d %s", rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
			t.Fatalf("fallback content type: %q", got)
		}
	})

	t.Run("hashed assets are immutable", func(t *testing.T) {
		for _, tc := range []struct{ path, ctype, cache string }{
			{"/assets/app.js", "text/javascript; charset=utf-8", "public, max-age=31536000, immutable"},
			{"/assets/app.css", "text/css; charset=utf-8", "public, max-age=31536000, immutable"},
			{"/assets/logo.svg", "image/svg+xml", "public, max-age=31536000, immutable"},
		} {
			rec := serve(t, h, http.MethodGet, tc.path, "", nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s status: %d", tc.path, rec.Code)
			}
			if got := rec.Header().Get("Content-Type"); got != tc.ctype {
				t.Fatalf("%s content type: %q", tc.path, got)
			}
			if got := rec.Header().Get("Cache-Control"); got != tc.cache {
				t.Fatalf("%s cache-control: %q", tc.path, got)
			}
		}
	})

	t.Run("missing assets are a problem 404", func(t *testing.T) {
		rec := serve(t, h, http.MethodGet, "/assets/absent.js", "", nil)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("missing asset status: %d", rec.Code)
		}
		var p struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(rec.Body.Bytes(), &p) != nil || p.Type == "" {
			t.Fatalf("missing asset body: %s", rec.Body.String())
		}
	})

	t.Run("static surface is read-only", func(t *testing.T) {
		rec := serve(t, h, http.MethodPost, "/", "", nil)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("POST / status: %d", rec.Code)
		}
	})
}

func TestStaticAbsentIsAProblem(t *testing.T) {
	if embeddedDistAvailable {
		t.Skip("dist compiled in under studioembed: the no-source posture does not exist")
	}
	k := newSignKey(t)
	h := apiHandler(config.Config{PickupEnabled: true}, apiDeps{auth: testAuthorizer(t, k)}, testLog())
	rec := serve(t, h, http.MethodGet, "/", "", nil)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unbuilt spa status: %d", rec.Code)
	}
	var p struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(rec.Body.Bytes(), &p) != nil || !strings.HasSuffix(p.Type, "spa-unbuilt") {
		t.Fatalf("unbuilt spa body: %s", rec.Body.String())
	}
}

func TestAccessTokenExpDecodes(t *testing.T) {
	k := newSignKey(t)
	exp := time.Now().Add(15 * time.Minute).Round(time.Second)
	token := k.token(t, "weftplane-core", exp)
	if got := accessTokenExp(token, time.Time{}); !got.Equal(exp) {
		t.Fatalf("decoded exp %s want %s", got, exp)
	}
	if got := accessTokenExp("garbage", exp); !got.Equal(exp) {
		t.Fatalf("fallback exp %s want %s", got, exp)
	}
}
