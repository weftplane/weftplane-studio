package authz

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type testKeys struct {
	pub  *ecdsa.PublicKey
	priv *ecdsa.PrivateKey
	kid  string
}

func newTestKeys(t *testing.T, kid string) testKeys {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	return testKeys{pub: &priv.PublicKey, priv: priv, kid: kid}
}

func (k testKeys) jwksEntry() map[string]any {
	return map[string]any{
		"kty": "EC", "crv": "P-256", "kid": k.kid, "alg": "ES256", "use": "sig",
		"x": base64.RawURLEncoding.EncodeToString(k.pub.X.Bytes()),
		"y": base64.RawURLEncoding.EncodeToString(k.pub.Y.Bytes()),
	}
}

// sign mints the exact core wire form (auth.mintTTL): ES256 over the
// SHA-256 digest with the signature rendered as the fixed-width raw
// r||s JOSE form — never DER.
func (k testKeys) sign(t *testing.T, claims map[string]any) string {
	t.Helper()
	hb, _ := json.Marshal(map[string]string{"alg": "ES256", "typ": "JWT", "kid": k.kid})
	pb, _ := json.Marshal(claims)
	b64 := func(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }
	signing := b64(hb) + "." + b64(pb)
	sum := sha256.Sum256([]byte(signing))
	r, s, err := ecdsa.Sign(rand.Reader, k.priv, sum[:])
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return signing + "." + b64(sig)
}

func accessClaims(aud string, exp time.Time) map[string]any {
	return map[string]any{
		"sub": "user-1", "typ": "user", "sid": "sess-1",
		"iat": exp.Add(-15 * time.Minute).Unix(), "exp": exp.Unix(), "aud": aud,
	}
}

type jwksServer struct {
	keys    []map[string]any
	fetches atomic.Int64
	fail    atomic.Bool
	srv     *httptest.Server
}

func newJWKSServer(t *testing.T, entries ...map[string]any) *jwksServer {
	t.Helper()
	js := &jwksServer{keys: entries}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/jwks.json", func(w http.ResponseWriter, r *http.Request) {
		js.fetches.Add(1)
		if js.fail.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": js.keys})
	})
	js.srv = httptest.NewServer(mux)
	t.Cleanup(js.srv.Close)
	return js
}

func TestVerifyOK(t *testing.T) {
	k := newTestKeys(t, "k1")
	js := newJWKSServer(t, k.jwksEntry())
	v := NewVerifier(js.srv.URL+"/.well-known/jwks.json", "weftplane-core", time.Minute)
	claims, err := v.Verify(context.Background(), k.sign(t, accessClaims("weftplane-core", time.Now().Add(time.Minute))), time.Now())
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if claims.Subject != "user-1" || claims.Session != "sess-1" || claims.Type != "user" {
		t.Fatalf("claims: %+v", claims)
	}
}

// Core mints the JOSE raw 64-byte r||s signature (auth.rawSignature), not
// the DER the old verify expected — a live core token failed verify with
// ErrInvalidToken while every test-signed DER token passed. sign now
// mints that exact wire form; the raw form must verify and a flipped
// signature bit must not.
func TestVerifyCoreRawSignature(t *testing.T) {
	k := newTestKeys(t, "k1")
	js := newJWKSServer(t, k.jwksEntry())
	v := NewVerifier(js.srv.URL+"/.well-known/jwks.json", "weftplane-core", time.Minute)
	signing := k.sign(t, accessClaims("weftplane-core", time.Now().Add(time.Minute)))
	if _, err := v.Verify(context.Background(), signing, time.Now()); err != nil {
		t.Fatalf("raw-signature verify: %v", err)
	}
	parts := strings.Split(signing, ".")
	sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
	sig[0] ^= 0x80
	if _, err := v.Verify(context.Background(), parts[0]+"."+parts[1]+"."+base64.RawURLEncoding.EncodeToString(sig), time.Now()); err == nil {
		t.Fatalf("tampered raw signature accepted")
	}
}

func TestVerifyRejects(t *testing.T) {
	k := newTestKeys(t, "k1")
	other := newTestKeys(t, "k2")
	js := newJWKSServer(t, k.jwksEntry())
	v := NewVerifier(js.srv.URL+"/.well-known/jwks.json", "weftplane-core", time.Minute)
	now := time.Now()

	cases := map[string]map[string]any{
		"wrong audience": accessClaims("weftplane-other", now.Add(time.Minute)),
		"expired":        accessClaims("weftplane-core", now.Add(-time.Minute)),
	}
	for name, claims := range cases {
		if _, err := v.Verify(context.Background(), k.sign(t, claims), now); err == nil {
			t.Fatalf("%s: accepted", name)
		}
	}
	if _, err := v.Verify(context.Background(), other.sign(t, accessClaims("weftplane-core", now.Add(time.Minute))), now); err == nil {
		t.Fatal("wrong key accepted")
	}
}

func TestVerifyIssuerAndNotBefore(t *testing.T) {
	k := newTestKeys(t, "k1")
	js := newJWKSServer(t, k.jwksEntry())
	now := time.Now()
	ctx := context.Background()
	sign := func(mut func(map[string]any)) string {
		claims := accessClaims("weftplane-core", now.Add(time.Minute))
		if mut != nil {
			mut(claims)
		}
		return k.sign(t, claims)
	}

	// Issuer unpinned: Core's mint shape (no iss) authenticates, and a
	// carried iss is not a failure — the pin is the hardening knob.
	v := NewVerifier(js.srv.URL+"/.well-known/jwks.json", "weftplane-core", time.Minute)
	if _, err := v.Verify(ctx, sign(nil), now); err != nil {
		t.Fatalf("unpinned verifier refused an iss-less token: %v", err)
	}
	if _, err := v.Verify(ctx, sign(func(c map[string]any) { c["iss"] = "https://attacker.example" }), now); err != nil {
		t.Fatalf("unpinned verifier refused a carried iss: %v", err)
	}

	// Pinned issuer: exact match; missing or foreign iss fails closed.
	pinned := NewVerifier(js.srv.URL+"/.well-known/jwks.json", "weftplane-core", time.Minute, WithIssuer("https://core.example"))
	if _, err := pinned.Verify(ctx, sign(func(c map[string]any) { c["iss"] = "https://core.example" }), now); err != nil {
		t.Fatalf("matching iss refused: %v", err)
	}
	if _, err := pinned.Verify(ctx, sign(func(c map[string]any) { c["iss"] = "https://attacker.example" }), now); err == nil {
		t.Fatal("foreign iss accepted")
	}
	if _, err := pinned.Verify(ctx, sign(nil), now); err == nil {
		t.Fatal("missing iss accepted under a pin")
	}

	// nbf is optional (Core's mint carries none); when present it is
	// enforced with a small skew allowance.
	if _, err := v.Verify(ctx, sign(func(c map[string]any) { c["nbf"] = now.Add(-time.Minute).Unix() }), now); err != nil {
		t.Fatalf("past nbf refused: %v", err)
	}
	if _, err := v.Verify(ctx, sign(func(c map[string]any) { c["nbf"] = now.Add(10 * time.Second).Unix() }), now); err != nil {
		t.Fatalf("nbf within skew refused: %v", err)
	}
	if _, err := v.Verify(ctx, sign(func(c map[string]any) { c["nbf"] = now.Add(45 * time.Second).Unix() }), now); err == nil {
		t.Fatal("nbf beyond skew accepted")
	}
}

func TestJWKSCacheBound(t *testing.T) {
	k := newTestKeys(t, "k1")
	js := newJWKSServer(t, k.jwksEntry())
	v := NewVerifier(js.srv.URL+"/.well-known/jwks.json", "weftplane-core", 40*time.Millisecond)
	tok := k.sign(t, accessClaims("weftplane-core", time.Now().Add(time.Minute)))
	ctx := context.Background()
	if _, err := v.Verify(ctx, tok, time.Now()); err != nil {
		t.Fatalf("first verify: %v", err)
	}
	if _, err := v.Verify(ctx, tok, time.Now()); err != nil {
		t.Fatalf("second verify: %v", err)
	}
	if n := js.fetches.Load(); n != 1 {
		t.Fatalf("expected 1 fetch within the bound, got %d", n)
	}
	time.Sleep(60 * time.Millisecond)
	if _, err := v.Verify(ctx, tok, time.Now()); err != nil {
		t.Fatalf("verify after bound: %v", err)
	}
	if n := js.fetches.Load(); n < 2 {
		t.Fatalf("expected refetch past the bound, got %d", n)
	}
}

func TestJWKSRefreshFailureKeepsSnapshot(t *testing.T) {
	k := newTestKeys(t, "k1")
	js := newJWKSServer(t, k.jwksEntry())
	v := NewVerifier(js.srv.URL+"/.well-known/jwks.json", "weftplane-core", 40*time.Millisecond)
	tok := k.sign(t, accessClaims("weftplane-core", time.Now().Add(time.Minute)))
	if _, err := v.Verify(context.Background(), tok, time.Now()); err != nil {
		t.Fatalf("first verify: %v", err)
	}
	js.fail.Store(true)
	time.Sleep(60 * time.Millisecond)
	if _, err := v.Verify(context.Background(), tok, time.Now()); err != nil {
		t.Fatalf("snapshot not kept on failed refresh: %v", err)
	}
}

// Rotation is observed at the next TTL boundary, never mid-cycle: a kid
// published while the snapshot is fresh is refused without a fetch, and
// the boundary cycle delivers it within the staleness bound.
func TestJWKSRotationLandsAtBoundary(t *testing.T) {
	k1 := newTestKeys(t, "k1")
	js := newJWKSServer(t, k1.jwksEntry())
	v := NewVerifier(js.srv.URL+"/.well-known/jwks.json", "weftplane-core", 40*time.Millisecond)
	k2 := newTestKeys(t, "k2")
	tok2 := k2.sign(t, accessClaims("weftplane-core", time.Now().Add(time.Minute)))
	ctx := context.Background()
	if _, err := v.Verify(ctx, tok2, time.Now()); err == nil {
		t.Fatal("unknown kid accepted")
	}
	js.keys = append(js.keys, k2.jwksEntry())
	if _, err := v.Verify(ctx, tok2, time.Now()); err == nil {
		t.Fatal("mid-cycle kid accepted")
	}
	if n := js.fetches.Load(); n != 1 {
		t.Fatalf("mid-cycle fetches = %d, want 1", n)
	}
	time.Sleep(60 * time.Millisecond)
	if _, err := v.Verify(ctx, tok2, time.Now()); err != nil {
		t.Fatalf("rotation not picked up at the boundary: %v", err)
	}
}

// ghostToken is a well-formed header with an arbitrary kid: keyFor runs
// before any signature check, so the kid alone drives the refetch path.
func ghostToken(kid string) string {
	hb, _ := json.Marshal(map[string]string{"alg": "ES256", "typ": "JWT", "kid": kid})
	return base64.RawURLEncoding.EncodeToString(hb) + ".e30.Cg"
}

// TestJWKSUnknownKidSprayBuysOneFetch pins the refetch gate: unknown
// kids hammered concurrently on an empty cache single-flight onto one
// fetch, and M distinct garbage kids on a fresh snapshot drive none —
// while the legit key keeps verifying through the whole spray.
func TestJWKSUnknownKidSprayBuysOneFetch(t *testing.T) {
	k := newTestKeys(t, "k1")
	v := NewVerifier("", "weftplane-core", time.Minute)
	var keys atomic.Pointer[map[string]*ecdsa.PublicKey]
	snapshot := map[string]*ecdsa.PublicKey{k.kid: k.pub}
	keys.Store(&snapshot)
	var fetches atomic.Int64
	release := make(chan struct{})
	v.fetch = func(ctx context.Context) (map[string]*ecdsa.PublicKey, error) {
		fetches.Add(1)
		<-release
		return *keys.Load(), nil
	}
	ctx := context.Background()

	// Concurrent boot spray: every waiter joins the one in-flight cycle —
	// N unknown kids, one fetch.
	const spray = 16
	var wg sync.WaitGroup
	start := make(chan struct{})
	for g := 0; g < spray; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			<-start
			_, _ = v.Verify(ctx, ghostToken(fmt.Sprintf("ghost-%d", g)), time.Now())
		}(g)
	}
	close(start)
	time.Sleep(100 * time.Millisecond)
	if n := fetches.Load(); n != 1 {
		t.Fatalf("concurrent unknown kids drove %d fetches, want 1", n)
	}
	close(release)
	wg.Wait()
	if n := fetches.Load(); n != 1 {
		t.Fatalf("post-cycle fetches = %d, want 1", n)
	}

	// Sequential spray of distinct garbage kids on the fresh snapshot.
	tok := k.sign(t, accessClaims("weftplane-core", time.Now().Add(time.Minute)))
	for i := 0; i < 100; i++ {
		if _, err := v.Verify(ctx, ghostToken(fmt.Sprintf("spray-%d", i)), time.Now()); err == nil {
			t.Fatal("garbage kid accepted")
		}
		if _, err := v.Verify(ctx, tok, time.Now()); err != nil {
			t.Fatalf("legit key degraded by spray: %v", err)
		}
	}
	if n := fetches.Load(); n != 1 {
		t.Fatalf("spray fetches = %d, want 1", n)
	}
}

// The last-known role degrades only within the staleness cap: past the
// cap a failing introspection denies, and an unseen token always denies.
func TestIntrospectorStalenessCap(t *testing.T) {
	is := newIntrospectionServer(t, `{"principal":{"type":"user","id":"u"},"bindings":[
		{"scope":"workspace","workspace":"ws-1","role":"author"}]}`)
	i := NewIntrospector(is.srv.URL, 40*time.Millisecond, WithStaleness(120*time.Millisecond))
	ctx := context.Background()
	if _, err := i.Role(ctx, "test-token", "ws-1"); err != nil {
		t.Fatalf("first: %v", err)
	}
	is.fail.Store(true)
	time.Sleep(60 * time.Millisecond)
	role, err := i.Role(ctx, "test-token", "ws-1")
	if err != nil || role != "author" {
		t.Fatalf("within the cap: %q %v", role, err)
	}
	time.Sleep(100 * time.Millisecond)
	if _, err := i.Role(ctx, "test-token", "ws-1"); err == nil {
		t.Fatal("last-known role reused past the staleness cap")
	}
	if _, err := i.Role(ctx, "other-token", "ws-1"); err == nil {
		t.Fatal("unseen token must fail closed during outage")
	}
}

func testTable(t *testing.T) Table {
	t.Helper()
	tbl, err := NewTable(map[string][]string{
		"viewer": {"drafts:read", "runs:read"},
		"author": {"drafts:read", "runs:read", "drafts:write", "runs:write", "transcripts:read"},
	})
	if err != nil {
		t.Fatalf("table: %v", err)
	}
	return tbl
}

func TestTableDenyByDefault(t *testing.T) {
	tbl := testTable(t)
	if !tbl.Allows("viewer", "drafts:read") {
		t.Fatal("viewer read denied")
	}
	if tbl.Allows("viewer", "drafts:write") {
		t.Fatal("viewer write allowed")
	}
	if !tbl.Allows("author", "drafts:write") {
		t.Fatal("author write denied")
	}
	if tbl.Allows("stranger", "drafts:read") {
		t.Fatal("unknown role allowed")
	}
	if tbl.Allows("", "drafts:read") {
		t.Fatal("empty role allowed")
	}
	if _, err := NewTable(map[string][]string{"viewer": {"nonsense:cap"}}); err == nil {
		t.Fatal("unknown capability accepted")
	}
	if _, err := NewTable(map[string][]string{"": {"drafts:read"}}); err == nil {
		t.Fatal("empty role accepted")
	}
}

type introspectionServer struct {
	bindings string
	hits     atomic.Int64
	fail     atomic.Bool
	srv      *httptest.Server
}

func newIntrospectionServer(t *testing.T, bindings string) *introspectionServer {
	t.Helper()
	is := &introspectionServer{bindings: bindings}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/whoami", func(w http.ResponseWriter, r *http.Request) {
		is.hits.Add(1)
		auth := r.Header.Get("Authorization")
		if len(auth) < len("Bearer ")+1 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if is.fail.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(is.bindings))
	})
	is.srv = httptest.NewServer(mux)
	t.Cleanup(is.srv.Close)
	return is
}

func TestIntrospectorRoleResolution(t *testing.T) {
	is := newIntrospectionServer(t, `{"principal":{"type":"user","id":"user-1"},"bindings":[
		{"scope":"workspace","workspace":"ws-1","role":"viewer"},
		{"scope":"platform","role":"publisher"}]}`)
	i := NewIntrospector(is.srv.URL, time.Minute)
	role, err := i.Role(context.Background(), "test-token", "ws-1")
	if err != nil {
		t.Fatalf("role: %v", err)
	}
	if role != "viewer" {
		t.Fatalf("workspace binding must win over platform: %q", role)
	}
	role, err = i.Role(context.Background(), "test-token", "ws-2")
	if err != nil {
		t.Fatalf("role: %v", err)
	}
	if role != "publisher" {
		t.Fatalf("platform binding must cover: %q", role)
	}
	// custom-role-only grants resolve to viewer (custom rules enforced Core-side)
	is2 := newIntrospectionServer(t, `{"principal":{"type":"user","id":"user-1"},"bindings":[
		{"scope":"workspace","workspace":"ws-1","role":{"customRoleId":"cr-1"}}]}`)
	i2 := NewIntrospector(is2.srv.URL, time.Minute)
	role, err = i2.Role(context.Background(), "test-token", "ws-1")
	if err != nil {
		t.Fatalf("role: %v", err)
	}
	if role != "viewer" {
		t.Fatalf("custom binding should resolve to viewer: %q", role)
	}
}

func TestIntrospectorResolvesWorkspaceByUUID(t *testing.T) {
	const wsID = "11111111-1111-7111-8111-111111111111"
	is := newIntrospectionServer(t, `{"principal":{"type":"user","id":"user-1"},"bindings":[
		{"scope":"workspace","workspace":"acme","workspaceId":"11111111-1111-7111-8111-111111111111","role":"author"}]}`)
	i := NewIntrospector(is.srv.URL, time.Minute)
	role, err := i.Role(context.Background(), "test-token", wsID)
	if err != nil {
		t.Fatalf("role: %v", err)
	}
	if role != "author" {
		t.Fatalf("workspace UUID must match workspaceId with a different display name: %q", role)
	}
	role, err = i.Role(context.Background(), "test-token", "acme")
	if err != nil {
		t.Fatalf("role by display name: %v", err)
	}
	if role != "" {
		t.Fatalf("display name must not match a binding that carries workspaceId: %q", role)
	}

	// Legacy bindings without workspaceId still resolve by display value.
	isLegacy := newIntrospectionServer(t, `{"principal":{"type":"user","id":"user-1"},"bindings":[
		{"scope":"workspace","workspace":"acme","role":"viewer"}]}`)
	iLegacy := NewIntrospector(isLegacy.srv.URL, time.Minute)
	role, err = iLegacy.Role(context.Background(), "test-token", "acme")
	if err != nil {
		t.Fatalf("legacy role: %v", err)
	}
	if role != "viewer" {
		t.Fatalf("legacy display-name binding must still match: %q", role)
	}
}

func TestIntrospectorCacheAndDegradation(t *testing.T) {
	is := newIntrospectionServer(t, `{"principal":{"type":"user","id":"u"},"bindings":[
		{"scope":"workspace","workspace":"ws-1","role":"author"}]}`)
	i := NewIntrospector(is.srv.URL, 40*time.Millisecond)
	ctx := context.Background()
	if _, err := i.Role(ctx, "test-token", "ws-1"); err != nil {
		t.Fatalf("first: %v", err)
	}
	if _, err := i.Role(ctx, "test-token", "ws-1"); err != nil {
		t.Fatalf("second: %v", err)
	}
	if n := is.hits.Load(); n != 1 {
		t.Fatalf("expected 1 introspection call within the bound, got %d", n)
	}
	is.fail.Store(true)
	time.Sleep(60 * time.Millisecond)
	role, err := i.Role(ctx, "test-token", "ws-1")
	if err != nil {
		t.Fatalf("failed refresh must keep the snapshot: %v", err)
	}
	if role != "author" {
		t.Fatalf("degraded role: %q", role)
	}
	// an unseen token during outage fails closed
	if _, err := i.Role(ctx, "other-token", "ws-1"); err == nil {
		t.Fatal("unseen token must fail closed during outage")
	}
}

func requireTestAuthorizer(t *testing.T, bindings string) (*Authorizer, testKeys) {
	t.Helper()
	k := newTestKeys(t, "k1")
	js := newJWKSServer(t, k.jwksEntry())
	is := newIntrospectionServer(t, bindings)
	v := NewVerifier(js.srv.URL+"/.well-known/jwks.json", "weftplane-core", time.Minute)
	i := NewIntrospector(is.srv.URL, time.Minute)
	return New(v, i, testTable(t)), k
}

func TestRequireDenyByDefault(t *testing.T) {
	a, k := requireTestAuthorizer(t, `{"principal":{"type":"user","id":"user-1"},"bindings":[]}`)
	h := a.Require("drafts:read", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	// no token: 401
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/workspaces/ws-1/drafts", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token: %d", rec.Code)
	}
	if typ := problemType(rec.Body.Bytes()); typ != "unauthenticated" {
		t.Fatalf("no token problem type: %q", typ)
	}

	// valid token, no binding: 403 studio-forbidden
	rec = httptest.NewRecorder()
	tok := k.sign(t, accessClaims("weftplane-core", time.Now().Add(time.Minute)))
	req := httptest.NewRequest("GET", "/v1/workspaces/ws-1/drafts", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("no binding: %d", rec.Code)
	}
	if typ := problemType(rec.Body.Bytes()); typ != "studio-forbidden" {
		t.Fatalf("forbidden problem type: %q", typ)
	}

	// wrong audience: 401 even with a token
	badAud := k.sign(t, accessClaims("weftplane-other", time.Now().Add(time.Minute)))
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/v1/workspaces/ws-1/drafts", nil)
	req.Header.Set("Authorization", "Bearer "+badAud)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad audience: %d", rec.Code)
	}
}

func TestRequireAllowsAndAttaches(t *testing.T) {
	a, k := requireTestAuthorizer(t, `{"principal":{"type":"user","id":"user-1"},"bindings":[
		{"scope":"workspace","workspace":"ws-1","role":"author"}]}`)
	var got Principal
	h := a.Require("drafts:write", func(w http.ResponseWriter, r *http.Request) {
		got, _ = PrincipalOf(r)
		w.WriteHeader(http.StatusOK)
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/v1/workspaces/ws-1/drafts", nil)
	req.Header.Set("Authorization", "Bearer "+k.sign(t, accessClaims("weftplane-core", time.Now().Add(time.Minute))))
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("author write denied: %d %s", rec.Code, rec.Body.String())
	}
	if got.ActorID != "user-1" || got.Workspace != "ws-1" || got.Role != "author" {
		t.Fatalf("principal: %+v", got)
	}
}

func problemType(body []byte) string {
	var p struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(body, &p) != nil {
		return ""
	}
	_, slug, _ := strings.Cut(p.Type, "/problems/")
	return slug
}

func TestForwardHeaders(t *testing.T) {
	c := PrincipalContext{
		ActorType: "user", ActorID: "user-1", WorkspaceID: "ws-1",
		Role: "author", RequestID: "req_abc",
	}
	req, _ := http.NewRequest("POST", "https://core.example/v1/x", nil)
	c.SetHeaders(req.Header)
	for _, tc := range [][2]string{
		{HeaderActorType, "user"},
		{HeaderActorID, "user-1"},
		{HeaderWorkspaceID, "ws-1"},
		{HeaderRole, "author"},
	} {
		if got := req.Header.Get(tc[0]); got != tc[1] {
			t.Fatalf("%s = %q, want %q", tc[0], got, tc[1])
		}
	}
	// an empty workspace/role must not forward a misleading empty scope
	c2 := PrincipalContext{ActorType: "service_account", ActorID: "sa-1"}
	req2, _ := http.NewRequest("POST", "https://core.example/v1/x", nil)
	c2.SetHeaders(req2.Header)
	if req2.Header.Get(HeaderWorkspaceID) != "" || req2.Header.Get(HeaderRole) != "" {
		t.Fatal("empty scope forwarded")
	}
}
