package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/weftplane/weftplane-studio/internal/authz"
	"github.com/weftplane/weftplane-studio/internal/config"
)

func testLog() *slog.Logger { return slog.New(slog.DiscardHandler) }

// signKey mints ES256 access tokens the verifier accepts (local twin of
// the authz package test rig).
type signKey struct {
	priv *ecdsa.PrivateKey
	kid  string
}

func newSignKey(t *testing.T) signKey {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	return signKey{priv: priv, kid: "wtest"}
}

func (k signKey) jwks(t *testing.T) []byte {
	t.Helper()
	b64 := base64.RawURLEncoding.EncodeToString
	return []byte(`{"keys":[{"kty":"EC","crv":"P-256","kid":"` + k.kid + `","alg":"ES256","use":"sig",` +
		`"x":"` + b64(k.priv.PublicKey.X.Bytes()) + `","y":"` + b64(k.priv.PublicKey.Y.Bytes()) + `"}]}`)
}

func (k signKey) token(t *testing.T, aud string, exp time.Time) string {
	t.Helper()
	b64 := base64.RawURLEncoding.EncodeToString
	header := b64([]byte(`{"alg":"ES256","typ":"JWT","kid":"` + k.kid + `"}`))
	payload := b64([]byte(`{"sub":"user-1","typ":"user","sid":"sess-1","exp":` +
		strconv.FormatInt(exp.Unix(), 10) + `,"aud":"` + aud + `"}`))
	sum := sha256.Sum256([]byte(header + "." + payload))
	// Core's wire form: raw 64-byte r||s (auth.rawSignature), never DER.
	r, s, err := ecdsa.Sign(rand.Reader, k.priv, sum[:])
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return header + "." + payload + "." + b64(sig)
}

func testAuthorizer(t *testing.T, k signKey) *authz.Authorizer {
	t.Helper()
	jwks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(k.jwks(t))
	}))
	t.Cleanup(jwks.Close)
	table, err := authz.NewTable(nil)
	if err != nil {
		t.Fatalf("table: %v", err)
	}
	return authz.New(
		authz.NewVerifier(jwks.URL+"/.well-known/jwks.json", "weftplane-core", time.Minute),
		authz.NewIntrospector("", time.Minute),
		table,
	)
}

func serve(t *testing.T, h http.Handler, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestAuthLogin(t *testing.T) {
	k := newSignKey(t)
	h := apiHandler(config.Config{PickupEnabled: true}, apiDeps{auth: testAuthorizer(t, k)}, testLog())
	valid := k.token(t, "weftplane-core", time.Now().Add(15*time.Minute))

	rec := serve(t, h, http.MethodPost, "/auth/login", `{"token":"`+valid+`"}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("login status: %d body %s", rec.Code, rec.Body.String())
	}
	var doc struct {
		AccessToken string `json:"accessToken"`
		ExpiresAt   string `json:"expiresAt"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("login body: %s", rec.Body.String())
	}
	if doc.AccessToken != valid {
		t.Fatal("login did not echo the presented token")
	}
	exp, err := time.Parse(time.RFC3339, doc.ExpiresAt)
	if err != nil || !exp.After(time.Now()) {
		t.Fatalf("expiresAt not a future RFC 3339 stamp: %q", doc.ExpiresAt)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("login cache-control: %q", got)
	}
	if rec.Header().Get("X-Request-Id") == "" {
		t.Fatal("login missing request id")
	}
	if rec.Header().Get("Set-Cookie") != "" {
		t.Fatal("login must not set a cookie: the token rides the Authorization header")
	}
}

func TestAuthLoginRejects(t *testing.T) {
	k := newSignKey(t)
	h := apiHandler(config.Config{PickupEnabled: true}, apiDeps{auth: testAuthorizer(t, k)}, testLog())

	cases := map[string]struct {
		body   string
		status int
	}{
		"missing token":  {`{}`, http.StatusBadRequest},
		"blank token":    {`{"token":"  "}`, http.StatusBadRequest},
		"malformed body": {`not-json`, http.StatusBadRequest},
		"garbage token":  {`{"token":"garbage"}`, http.StatusUnauthorized},
		"wrong audience": {`{"token":"` + k.token(t, "weftplane-other", time.Now().Add(time.Minute)) + `"}`, http.StatusUnauthorized},
		"expired token":  {`{"token":"` + k.token(t, "weftplane-core", time.Now().Add(-time.Minute)) + `"}`, http.StatusUnauthorized},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			rec := serve(t, h, http.MethodPost, "/auth/login", tc.body, nil)
			if rec.Code != tc.status {
				t.Fatalf("status: %d want %d body %s", rec.Code, tc.status, rec.Body.String())
			}
			var p struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(rec.Body.Bytes(), &p) != nil || p.Type == "" {
				t.Fatalf("body is not a problem: %s", rec.Body.String())
			}
		})
	}
}

func TestAuthLoginPickupDisabled(t *testing.T) {
	k := newSignKey(t)
	h := apiHandler(config.Config{}, apiDeps{auth: testAuthorizer(t, k)}, testLog())

	rec := serve(t, h, http.MethodPost, "/auth/login", `{"token":"x"}`, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("disabled pickup status: %d", rec.Code)
	}
	rec = serve(t, h, http.MethodGet, "/auth/config", "", nil)
	var doc struct {
		PickupEnabled bool `json:"pickupEnabled"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &doc) != nil || doc.PickupEnabled {
		t.Fatalf("config with pickup disabled: %d %s", rec.Code, rec.Body.String())
	}
}

// coreSessionStub stands in for Core's refresh surface and records the
// presented refresh token.
func coreSessionStub(t *testing.T, status int, body string, seen *string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			RefreshToken string `json:"refreshToken"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if seen != nil {
			*seen = req.RefreshToken
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestAuthRefreshRotates(t *testing.T) {
	k := newSignKey(t)
	seen := ""
	newAccess := k.token(t, "weftplane-core", time.Now().Add(15*time.Minute))
	core := coreSessionStub(t, http.StatusOK,
		`{"accessToken":"`+newAccess+`","refreshToken":"wfrt-rotated","tokenType":"Bearer","expiresAt":"`+time.Now().Add(30*24*time.Hour).UTC().Format(time.RFC3339)+`"}`,
		&seen)
	h := apiHandler(config.Config{CoreURL: core.URL, PickupEnabled: true, CookieSecure: true}, apiDeps{auth: testAuthorizer(t, k)}, testLog())

	req := httptest.NewRequest(http.MethodPost, "/auth/session/refresh", nil)
	req.AddCookie(&http.Cookie{Name: refreshCookie, Value: "wfrt-old"})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if seen != "wfrt-old" {
		t.Fatalf("core did not receive the presented refresh token: %q", seen)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("refresh status: %d body %s", rec.Code, rec.Body.String())
	}
	var doc struct {
		AccessToken string `json:"accessToken"`
		ExpiresAt   string `json:"expiresAt"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil || doc.AccessToken != newAccess {
		t.Fatalf("refresh body: %s", rec.Body.String())
	}
	if exp, err := time.Parse(time.RFC3339, doc.ExpiresAt); err != nil || !exp.After(time.Now()) {
		t.Fatalf("refresh expiresAt: %q", doc.ExpiresAt)
	}
	cookie := rec.Header().Get("Set-Cookie")
	for _, want := range []string{"wfp_studio_srt=wfrt-rotated", "Path=/auth", "HttpOnly", "SameSite=Strict", "Secure"} {
		if !strings.Contains(cookie, want) {
			t.Fatalf("rotated cookie missing %s: %s", want, cookie)
		}
	}
	if !strings.Contains(cookie, "Max-Age=") || strings.Contains(cookie, "Max-Age=0") {
		t.Fatalf("rotated cookie lifetime: %s", cookie)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("refresh cache-control: %q", got)
	}
}

func TestAuthRefreshFailures(t *testing.T) {
	k := newSignKey(t)

	t.Run("no cookie is a bare 401", func(t *testing.T) {
		core := coreSessionStub(t, http.StatusOK, `{}`, nil)
		h := apiHandler(config.Config{CoreURL: core.URL}, apiDeps{auth: testAuthorizer(t, k)}, testLog())
		rec := serve(t, h, http.MethodPost, "/auth/session/refresh", "", nil)
		if rec.Code != http.StatusUnauthorized || rec.Header().Get("Set-Cookie") != "" {
			t.Fatalf("no-cookie refresh: %d %s", rec.Code, rec.Header().Get("Set-Cookie"))
		}
	})

	t.Run("core 401 clears the cookie and relays the slug", func(t *testing.T) {
		core := coreSessionStub(t, http.StatusUnauthorized,
			`{"type":"https://weftplane.io/problems/refresh-revoked","title":"Token family revoked"}`, nil)
		h := apiHandler(config.Config{CoreURL: core.URL}, apiDeps{auth: testAuthorizer(t, k)}, testLog())
		rec := serve(t, h, http.MethodPost, "/auth/session/refresh", "", map[string]string{"Cookie": "wfp_studio_srt=wfrt-old"})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status: %d", rec.Code)
		}
		var p struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(rec.Body.Bytes(), &p) != nil || !strings.HasSuffix(p.Type, "refresh-revoked") {
			t.Fatalf("problem type not relayed: %s", rec.Body.String())
		}
		cookie := rec.Header().Get("Set-Cookie")
		if !strings.Contains(cookie, "Max-Age=0") || !strings.Contains(cookie, "Path=/auth") {
			t.Fatalf("cleared cookie: %s", cookie)
		}
	})

	t.Run("core outage is a 502 with the cookie intact", func(t *testing.T) {
		core := coreSessionStub(t, http.StatusInternalServerError, `{"type":"internal"}`, nil)
		h := apiHandler(config.Config{CoreURL: core.URL}, apiDeps{auth: testAuthorizer(t, k)}, testLog())
		rec := serve(t, h, http.MethodPost, "/auth/session/refresh", "", map[string]string{"Cookie": "wfp_studio_srt=wfrt-old"})
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("status: %d", rec.Code)
		}
		if rec.Header().Get("Set-Cookie") != "" {
			t.Fatalf("outage must not touch the cookie: %s", rec.Header().Get("Set-Cookie"))
		}
	})

	t.Run("incomplete core response is a 502", func(t *testing.T) {
		core := coreSessionStub(t, http.StatusOK, `{"accessToken":"only"}`, nil)
		h := apiHandler(config.Config{CoreURL: core.URL}, apiDeps{auth: testAuthorizer(t, k)}, testLog())
		rec := serve(t, h, http.MethodPost, "/auth/session/refresh", "", map[string]string{"Cookie": "wfp_studio_srt=wfrt-old"})
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("status: %d", rec.Code)
		}
	})

	t.Run("redirects are refused, not followed", func(t *testing.T) {
		followed := false
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			followed = true
		}))
		defer target.Close()
		redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", target.URL)
			w.WriteHeader(http.StatusTemporaryRedirect)
		}))
		defer redirector.Close()
		h := apiHandler(config.Config{CoreURL: redirector.URL}, apiDeps{auth: testAuthorizer(t, k)}, testLog())
		rec := serve(t, h, http.MethodPost, "/auth/session/refresh", "", map[string]string{"Cookie": "wfp_studio_srt=wfrt-old"})
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("redirect status: %d", rec.Code)
		}
		if followed {
			t.Fatal("refresh body followed the redirect to a second host")
		}
	})
}

func TestAuthLogout(t *testing.T) {
	k := newSignKey(t)
	h := apiHandler(config.Config{CookieSecure: true}, apiDeps{auth: testAuthorizer(t, k)}, testLog())

	rec := serve(t, h, http.MethodPost, "/auth/logout", "", nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("logout status: %d", rec.Code)
	}
	cookie := rec.Header().Get("Set-Cookie")
	for _, want := range []string{"wfp_studio_srt=;", "Path=/auth", "HttpOnly", "SameSite=Strict", "Secure", "Max-Age=0"} {
		if !strings.Contains(cookie, want) {
			t.Fatalf("cleared cookie missing %s: %s", want, cookie)
		}
	}
}

func TestAuthConfigUnauthenticated(t *testing.T) {
	k := newSignKey(t)
	h := apiHandler(config.Config{PickupEnabled: true}, apiDeps{auth: testAuthorizer(t, k)}, testLog())
	rec := serve(t, h, http.MethodGet, "/auth/config", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("config status: %d", rec.Code)
	}
	var doc struct {
		PickupEnabled bool `json:"pickupEnabled"`
	}
	if json.Unmarshal(rec.Body.Bytes(), &doc) != nil || !doc.PickupEnabled {
		t.Fatalf("config body: %s", rec.Body.String())
	}
}
