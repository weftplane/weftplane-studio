package main

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/weftplane/weftplane-studio/api"
	"github.com/weftplane/weftplane-studio/internal/config"
)

func TestOpenapiDocumentConverts(t *testing.T) {
	doc, err := openapiDocument()
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(doc, &parsed); err != nil {
		t.Fatalf("not valid JSON: %v", err)
	}
	if parsed["openapi"] != "3.1.0" {
		t.Fatalf("unexpected openapi field: %v", parsed["openapi"])
	}
	paths, _ := parsed["paths"].(map[string]any)
	for _, path := range []string{
		"/auth/login",
		"/auth/logout",
		"/auth/session/refresh",
		"/auth/config",
		"/v1/whoami",
		"/v1/workspaces/{workspaceId}/drafts",
		"/v1/workspaces/{workspaceId}/drafts/{draftId}/revisions",
		"/v1/workspaces/{workspaceId}/drafts/{draftId}/revisions/{revision}",
		"/v1/workspaces/{workspaceId}/drafts/{draftId}/publish",
		"/v1/workspaces/{workspaceId}/eval-sets",
		"/v1/workspaces/{workspaceId}/runs",
		"/v1/workspaces/{workspaceId}/workflows/validate",
	} {
		if _, ok := paths[path]; !ok {
			t.Fatalf("spec missing path %s", path)
		}
	}
}

func TestEmbeddedSpecCarriesStudioProblems(t *testing.T) {
	for _, slug := range []string{"studio-pin-invalid", "studio-budget-exhausted", "studio-not-publishable"} {
		if !bytes.Contains(api.Spec(), []byte(slug)) {
			t.Fatalf("embedded spec lost %s", slug)
		}
	}
}

func TestApiHandlerSurfaces(t *testing.T) {
	cfg := config.Config{}
	h := apiHandler(cfg, apiDeps{}, slog.New(slog.DiscardHandler))

	// openapi.json: served unauthenticated as valid JSON.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/openapi.json", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("openapi status: %d", rec.Code)
	}
	var parsed map[string]any
	if json.Unmarshal(rec.Body.Bytes(), &parsed) != nil {
		t.Fatal("openapi.json is not JSON")
	}

	// unrouted v1 and auth surfaces: a 501 problem, never a bare 404.
	// The auth set itself is wired and answers for its own routes.
	for _, path := range []string{"/v1/workspaces/ws-1/eval-sets", "/auth/devices"} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != http.StatusNotImplemented {
			t.Fatalf("catch-all status for %s: %d", path, rec.Code)
		}
		var p struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(rec.Body.Bytes(), &p) != nil || p.Type == "" {
			t.Fatalf("catch-all body for %s: %s", path, rec.Body.String())
		}
	}

	// auth config: served unauthenticated as the SessionConfig shape.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/auth/config", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("auth config status: %d", rec.Code)
	}
	var ac struct {
		PickupEnabled bool `json:"pickupEnabled"`
	}
	if json.Unmarshal(rec.Body.Bytes(), &ac) != nil {
		t.Fatalf("auth config body: %s", rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("auth config cache-control: %q", rec.Header().Get("Cache-Control"))
	}
}
