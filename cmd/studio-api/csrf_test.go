package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/weftplane/weftplane-studio/internal/config"
)

func TestMarkerEnforcedOnMutatingV1(t *testing.T) {
	k := newSignKey(t)
	h := apiHandler(config.Config{PickupEnabled: true}, apiDeps{auth: testAuthorizer(t, k)}, testLog())

	rec := serve(t, h, http.MethodPost, "/v1/workspaces/ws/drafts", `{}`, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("marker-less POST status: %d", rec.Code)
	}
	var p struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(rec.Body.Bytes(), &p) != nil || !strings.HasSuffix(p.Type, "csrf-missing-header") {
		t.Fatalf("marker-less POST body: %s", rec.Body.String())
	}

	// With the marker the request reaches the route surface: the module
	// has not landed, so the response is the 501 problem, not a 403.
	rec = serve(t, h, http.MethodPost, "/v1/workspaces/ws/drafts", `{}`, map[string]string{studioMarker: "1"})
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("marked POST status: %d", rec.Code)
	}

	for _, m := range []string{http.MethodPut, http.MethodPatch, http.MethodDelete} {
		rec = serve(t, h, m, "/v1/workspaces/ws/drafts", "", nil)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("marker-less %s status: %d", m, rec.Code)
		}
	}
}

func TestMarkerNotRequiredOnReadsAndAuth(t *testing.T) {
	k := newSignKey(t)
	h := apiHandler(config.Config{PickupEnabled: true}, apiDeps{auth: testAuthorizer(t, k)}, testLog())

	// GETs are never gated.
	rec := serve(t, h, http.MethodGet, "/v1/whoami", "", nil)
	if rec.Code == http.StatusForbidden {
		t.Fatal("marker applied to a GET")
	}

	// The auth set is exempt: a marker-less pickup POST reaches its handler.
	rec = serve(t, h, http.MethodPost, "/auth/login", `{"token":"garbage"}`, nil)
	if rec.Code == http.StatusForbidden {
		t.Fatal("marker applied to /auth/login")
	}
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("login status: %d", rec.Code)
	}
}
