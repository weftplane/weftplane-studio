package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/weftplane/weftplane-studio/internal/authz"
	"github.com/weftplane/weftplane-studio/internal/httpx"
)

// maxAuthBody bounds every auth request and relay body (console parity).
const maxAuthBody = 1 << 20

// refreshCookie is the HttpOnly rotating-refresh cookie. Path=/auth keeps
// it off every /v1 request: the SPA rides the Authorization header alone.
const refreshCookie = "wfp_studio_srt"

// refreshCookieTTL is the fallback cookie lifetime when Core's session
// expiry is absent or in the past (Core session rules: 30 days).
const refreshCookieTTL = 30 * 24 * time.Hour

// sessionRefresher exchanges a rotating refresh token at Core.
type sessionRefresher interface {
	Refresh(ctx context.Context, refreshToken string) (refreshSession, error)
}

// refreshSession is the subset of Core's session document studio relays
// onward: the new access token, the rotated refresh token, and the
// session expiry that bounds the cookie.
type refreshSession struct {
	AccessToken  string    `json:"accessToken"`
	RefreshToken string    `json:"refreshToken"`
	ExpiresAt    time.Time `json:"expiresAt"`
}

// coreSessions is the Core session client. Studio never sees or stores
// the refresh token beyond the response hop: it arrives from Core and
// leaves in the Set-Cookie, nothing at rest.
type coreSessions struct {
	baseURL string
	client  *http.Client
}

func newCoreSessions(coreURL string) *coreSessions {
	return &coreSessions{
		baseURL: strings.TrimSuffix(coreURL, "/"),
		client: &http.Client{
			Timeout: 5 * time.Second,
			// This hop carries the refresh token: a 307/308 must never be
			// followed — the body would be re-POSTed to the redirect
			// target. The redirect response itself surfaces as a 502.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

// statusError carries a non-200 from Core with its problem slug so the
// handler can distinguish a dead token family (401, clear the cookie)
// from an upstream outage (502).
type statusError struct {
	status int
	slug   string
	title  string
}

func (e *statusError) Error() string {
	return fmt.Sprintf("core session refresh: status %d", e.status)
}

func (c *coreSessions) Refresh(ctx context.Context, refreshToken string) (refreshSession, error) {
	var out refreshSession
	body, err := json.Marshal(map[string]string{"refreshToken": refreshToken})
	if err != nil {
		return out, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/auth/sessions/refresh", bytes.NewReader(body))
	if err != nil {
		return out, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAuthBody))
	if err != nil {
		return out, err
	}
	if resp.StatusCode != http.StatusOK {
		se := &statusError{status: resp.StatusCode, title: "Core rejected the session refresh"}
		var p struct {
			Type  string `json:"type"`
			Title string `json:"title"`
		}
		if json.Unmarshal(raw, &p) == nil {
			se.slug = problemSlug(p.Type)
			if p.Title != "" {
				se.title = p.Title
			}
		}
		return out, se
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, err
	}
	return out, nil
}

// authHandlers serves the console-parity session set plus the ratified
// refresh route. The presented access JWT IS the session — memory-only
// on the client, riding the Authorization header — and the rotating
// refresh token rides the HttpOnly cookie. Nothing server-side holds
// session state.
type authHandlers struct {
	authorizer *authz.Authorizer
	sessions   sessionRefresher
	pickup     bool
	secure     bool
}

// sessionTokens is the SessionTokens wire shape (openapi SessionTokens).
type sessionTokens struct {
	AccessToken string    `json:"accessToken"`
	ExpiresAt   time.Time `json:"expiresAt"`
}

// authConfigView is the SessionConfig wire shape.
type authConfigView struct {
	PickupEnabled bool `json:"pickupEnabled"`
}

func (h *authHandlers) register(mux *http.ServeMux) {
	mux.HandleFunc("POST /auth/login", h.login)
	mux.HandleFunc("POST /auth/session/refresh", h.refresh)
	mux.HandleFunc("POST /auth/logout", h.logout)
	mux.HandleFunc("GET /auth/config", h.authConfig)
}

// login validates the presented Core JWT via the studio verifier and
// hands it back as the session: no Core round trip, no cookie, no
// server-side state. A token that fails validation is indistinguishable
// from a stale one — the single 401 shape.
func (h *authHandlers) login(w http.ResponseWriter, r *http.Request) {
	if !h.pickup {
		httpx.WriteProblem(w, r, httpx.Problem{
			Type: "not-found", Title: "Not found", Status: http.StatusNotFound,
		})
		return
	}
	var req struct {
		Token string `json:"token"`
	}
	if err := decodeAuthJSON(w, r, &req); err != nil || strings.TrimSpace(req.Token) == "" {
		httpx.WriteProblem(w, r, httpx.Problem{
			Type: "invalid-input", Title: "Expected {token}", Status: http.StatusBadRequest,
		})
		return
	}
	claims, err := h.authorizer.Verifier.Verify(r.Context(), req.Token, time.Now())
	if err != nil {
		httpx.WriteProblem(w, r, httpx.Problem{
			Type: "unauthenticated", Title: "Token rejected", Status: http.StatusUnauthorized,
		})
		return
	}
	writeJSON(w, http.StatusOK, sessionTokens{
		AccessToken: req.Token,
		ExpiresAt:   time.Unix(claims.Expires, 0).UTC(),
	})
}

// refresh rotates the refresh cookie against Core and returns the fresh
// access token. A 401 from Core means the family is dead or the token is
// unknown: the cookie is cleared and the problem relayed. Other Core
// failures are a 502 and leave the cookie intact — a transient outage
// must not burn a live session family.
func (h *authHandlers) refresh(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie(refreshCookie)
	if err != nil || cookie.Value == "" {
		httpx.WriteProblem(w, r, httpx.Problem{
			Type: "unauthenticated", Title: "No studio session", Status: http.StatusUnauthorized,
		})
		return
	}
	next, err := h.sessions.Refresh(r.Context(), cookie.Value)
	if err != nil {
		var se *statusError
		if errors.As(err, &se) && se.status == http.StatusUnauthorized {
			setRefreshCookie(w, h.secure, "", -1)
			slug := se.slug
			if slug == "" {
				slug = "unauthenticated"
			}
			httpx.WriteProblem(w, r, httpx.Problem{
				Type: slug, Title: se.title, Status: http.StatusUnauthorized,
			})
			return
		}
		httpx.WriteProblem(w, r, httpx.Problem{
			Type: "upstream", Title: "Core unreachable", Status: http.StatusBadGateway,
		})
		return
	}
	if next.AccessToken == "" || next.RefreshToken == "" {
		httpx.WriteProblem(w, r, httpx.Problem{
			Type: "upstream", Title: "Core refresh response incomplete", Status: http.StatusBadGateway,
		})
		return
	}
	maxAge := int(refreshCookieTTL.Seconds())
	if d := time.Until(next.ExpiresAt); d > 0 && d < refreshCookieTTL {
		maxAge = int(math.Ceil(d.Seconds()))
	}
	setRefreshCookie(w, h.secure, next.RefreshToken, maxAge)
	// The expiry handed to the UI is the access token's own exp — the
	// same semantics as login. The token was minted by Core over the
	// server-to-server hop seconds ago; decoding unverified here only
	// reads that expiry, and every later request re-verifies anyway.
	writeJSON(w, http.StatusOK, sessionTokens{
		AccessToken: next.AccessToken,
		ExpiresAt:   accessTokenExp(next.AccessToken, next.ExpiresAt),
	})
}

// logout clears the refresh cookie. There is no server-side session to
// drop (the token is the session), so this succeeds unconditionally —
// an expired bearer must still be able to tidy up its cookie.
func (h *authHandlers) logout(w http.ResponseWriter, r *http.Request) {
	// MaxAge -1 renders Max-Age=0: delete now.
	setRefreshCookie(w, h.secure, "", -1)
	w.WriteHeader(http.StatusNoContent)
}

// authConfig is the unauthenticated pre-login configuration view.
func (h *authHandlers) authConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, authConfigView{PickupEnabled: h.pickup})
}

func setRefreshCookie(w http.ResponseWriter, secure bool, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     refreshCookie,
		Value:    value,
		Path:     "/auth",
		MaxAge:   maxAge,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   secure,
	})
}

// accessTokenExp decodes the exp claim from an access-token payload
// without verifying: the caller supplies a token received directly from
// Core, and the fallback covers a shape Core never mints.
func accessTokenExp(token string, fallback time.Time) time.Time {
	parts := strings.Split(token, ".")
	if len(parts) == 3 {
		if payload, err := base64.RawURLEncoding.DecodeString(parts[1]); err == nil {
			var c struct {
				Expires int64 `json:"exp"`
			}
			if json.Unmarshal(payload, &c) == nil && c.Expires > 0 {
				return time.Unix(c.Expires, 0).UTC()
			}
		}
	}
	if fallback.IsZero() {
		return time.Now().Add(refreshCookieTTL).UTC()
	}
	return fallback
}

// problemSlug reduces a problem type URI to its slug — Core and studio
// share the base, and relaying a URI would double-prefix it.
func problemSlug(typeURI string) string {
	if i := strings.LastIndexByte(typeURI, '/'); i >= 0 {
		return typeURI[i+1:]
	}
	return typeURI
}

func decodeAuthJSON(w http.ResponseWriter, r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxAuthBody))
	return dec.Decode(v)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
