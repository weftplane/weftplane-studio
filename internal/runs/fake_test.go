package runs

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/weftplane/weftplane-studio/internal/authz"
	"github.com/weftplane/weftplane-studio/internal/store"
)

const (
	testWorkspace = "11111111-1111-7111-8111-111111111111"
	testAudience  = "weftplane-core"
	testActor     = "user-1"
	testRunID     = "018f0000-0000-7000-8000-000000000009"
)

// es256Key is a minimal ES256 signer for the JWKS stub.
type es256Key struct {
	pub  *ecdsa.PublicKey
	priv *ecdsa.PrivateKey
	kid  string
}

func newES256Key(t *testing.T, kid string) es256Key {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	return es256Key{pub: &priv.PublicKey, priv: priv, kid: kid}
}

func (k es256Key) jwksEntry() map[string]any {
	return map[string]any{
		"kty": "EC", "crv": "P-256", "kid": k.kid, "alg": "ES256", "use": "sig",
		"x": base64.RawURLEncoding.EncodeToString(k.pub.X.Bytes()),
		"y": base64.RawURLEncoding.EncodeToString(k.pub.Y.Bytes()),
	}
}

func (k es256Key) sign(t *testing.T, claims map[string]any) string {
	t.Helper()
	b64 := base64.RawURLEncoding.EncodeToString
	hb, _ := json.Marshal(map[string]string{"alg": "ES256", "typ": "JWT", "kid": k.kid})
	pb, _ := json.Marshal(claims)
	signing := b64(hb) + "." + b64(pb)
	sum := sha256.Sum256([]byte(signing))
	// Core's wire form: raw 64-byte r||s (auth.rawSignature), never DER.
	r, s, err := ecdsa.Sign(rand.Reader, k.priv, sum[:])
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return signing + "." + b64(sig)
}

// fakeBackend is the in-memory Backend implementation behind both the
// persister and the HTTP tests.
type fakeBackend struct {
	runs       map[string]store.RunRow
	resultRows []store.RunResultRow
	transcript []store.TranscriptRow
	recorded   []store.CaseRecordParams
	evalSet    store.EvalSetVersionRow
	idem       map[string]store.IdemRecord
	active     int
	failState  bool
}

func newFakeBackend() *fakeBackend {
	return &fakeBackend{
		runs: map[string]store.RunRow{},
		idem: map[string]store.IdemRecord{},
		evalSet: store.EvalSetVersionRow{
			SetID: testSetID, Version: 2, Status: "published",
			Body: []byte(`{"cases":[{"caseId":"case-1","dataClass":"public","tags":["triage"]}]}`),
		},
	}
}

func runKey(workspaceID, runID string) string { return workspaceID + "|" + runID }

func (f *fakeBackend) CreateRun(_ context.Context, p store.CreateRunParams) (store.RunRow, error) {
	row := store.RunRow{
		ID: p.ID, WorkspaceID: p.WorkspaceID, Manifest: p.Manifest,
		CandidateRef: p.CandidateRef, BaselineRef: p.BaselineRef,
		Status: "queued", FailureModifier: "none",
		AppliedBudget: p.AppliedBudget, CreatedBy: p.CreatedBy, CreatedAt: p.CreatedAt,
	}
	f.runs[runKey(p.WorkspaceID, p.ID)] = row
	return row, nil
}

func (f *fakeBackend) GetRun(_ context.Context, workspaceID, runID string) (store.RunRow, error) {
	row, ok := f.runs[runKey(workspaceID, runID)]
	if !ok {
		return store.RunRow{}, store.ErrRunNotFound
	}
	return row, nil
}

func (f *fakeBackend) ListRuns(context.Context, string, string, int) ([]store.RunRow, string, error) {
	return nil, "", nil
}

func (f *fakeBackend) CountActiveRuns(context.Context, string) (int, error) {
	return f.active, nil
}

func (f *fakeBackend) TransitionRun(_ context.Context, p store.TransitionRunParams) (store.RunRow, error) {
	row, ok := f.runs[runKey(p.WorkspaceID, p.RunID)]
	if !ok {
		return store.RunRow{}, store.ErrRunNotFound
	}
	if f.failState || !store.CanTransitionRun(row.Status, p.To) {
		return store.RunRow{}, store.ErrRunState
	}
	row.Status = p.To
	f.runs[runKey(p.WorkspaceID, p.RunID)] = row
	return row, nil
}

func (f *fakeBackend) ListRunResults(context.Context, string, string, int) ([]store.RunResultRow, string, error) {
	return f.resultRows, "", nil
}

func (f *fakeBackend) AllRunResults(context.Context, string) ([]store.RunResultRow, error) {
	return f.resultRows, nil
}

func (f *fakeBackend) RunTranscript(context.Context, string, string, string) ([]store.TranscriptRow, error) {
	return f.transcript, nil
}

func (f *fakeBackend) RecordCase(_ context.Context, p store.CaseRecordParams) error {
	f.recorded = append(f.recorded, p)
	return nil
}

func (f *fakeBackend) EvalSetVersion(context.Context, string, string, int) (store.EvalSetVersionRow, error) {
	if f.evalSet.SetID == "" {
		return store.EvalSetVersionRow{}, store.ErrRunNotFound
	}
	return f.evalSet, nil
}

func (f *fakeBackend) IdemGet(_ context.Context, key, scope string) (*store.IdemRecord, error) {
	rec, ok := f.idem[scope+"|"+key]
	if !ok {
		return nil, nil
	}
	return &rec, nil
}

func (f *fakeBackend) IdemPut(_ context.Context, key, scope, bodyHash string, status int, body []byte) error {
	f.idem[scope+"|"+key] = store.IdemRecord{Key: key, Scope: scope, BodyHash: bodyHash, Status: status, Body: body}
	return nil
}

// runsStack mounts the run routes behind a real Authorizer with stubbed
// JWKS and role introspection.
type runsStack struct {
	auth     *authz.Authorizer
	backend  *fakeBackend
	role     *atomic.Pointer[string]
	keys     es256Key
	mux      *http.ServeMux
	tokenExp time.Time
}

func newRunsStack(t *testing.T, role string, deps func(*Deps)) *runsStack {
	t.Helper()
	key := newES256Key(t, "k1")
	jwks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]any{key.jwksEntry()}})
	}))
	t.Cleanup(jwks.Close)

	roleRef := &atomic.Pointer[string]{}
	roleRef.Store(&role)
	whoami := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"principal": map[string]any{"type": "user", "id": testActor},
			"bindings":  []map[string]any{{"scope": "workspace", "workspace": testWorkspace, "role": *roleRef.Load()}},
		})
	}))
	t.Cleanup(whoami.Close)

	table, err := authz.NewTable(map[string][]string{
		"viewer": {"runs:read", "transcripts:read"},
		"author": {"runs:read", "runs:write", "transcripts:read",
			"workflows:read", "workflows:write"},
	})
	if err != nil {
		t.Fatalf("table: %v", err)
	}
	verifier := authz.NewVerifier(jwks.URL+"/.well-known/jwks.json", testAudience, time.Minute)
	introspector := authz.NewIntrospector(whoami.URL, time.Minute)
	auth := authz.New(verifier, introspector, table)

	backend := newFakeBackend()
	d := Deps{
		Backend: backend,
		Auth:    auth,
		Now:     func() time.Time { return time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC) },
	}
	if deps != nil {
		deps(&d)
	}
	mux := http.NewServeMux()
	if err := Register(mux, d); err != nil {
		t.Fatalf("register: %v", err)
	}
	return &runsStack{
		auth: auth, backend: backend, role: roleRef, keys: key, mux: mux,
		tokenExp: time.Now().Add(time.Hour),
	}
}

func (s *runsStack) token(t *testing.T) string {
	t.Helper()
	return s.keys.sign(t, map[string]any{
		"sub": testActor, "typ": "user", "sid": "sess-1",
		"iat": s.tokenExp.Add(-15 * time.Minute).Unix(),
		"exp": s.tokenExp.Unix(), "aud": testAudience,
	})
}

func (s *runsStack) do(t *testing.T, method, path string, body []byte, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+s.token(t))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, req)
	return rec
}
