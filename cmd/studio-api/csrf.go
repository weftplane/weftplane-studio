package main

import (
	"net/http"
	"strings"

	"github.com/weftplane/weftplane-studio/internal/httpx"
)

// studioMarker is the request marker the SPA sends on every call. Its
// presence on unsafe /v1 methods is the CSRF defense: a cross-site form
// or fetch cannot set custom headers, and the marker is never a
// cookie-borne credential.
const studioMarker = "X-Weftplane-Studio"

// requireStudioMarker enforces the marker on unsafe methods under /v1/.
// Auth routes are exempt: the refresh cookie is Path-scoped to /auth and
// SameSite=Strict, so a cross-site POST there has no credential to ride.
func requireStudioMarker(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if mutatingMethod(r.Method) && strings.HasPrefix(r.URL.Path, "/v1/") && r.Header.Get(studioMarker) != "1" {
			httpx.WriteProblem(w, r, httpx.Problem{
				Type:   "csrf-missing-header",
				Title:  "Missing X-Weftplane-Studio marker",
				Status: http.StatusForbidden,
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func mutatingMethod(m string) bool {
	switch m {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	}
	return false
}
