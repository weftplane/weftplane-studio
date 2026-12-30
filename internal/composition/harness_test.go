package composition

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
	"strings"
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

// testStack mounts the full route stack behind a real Authorizer: a
// JWKS endpoint for token validation and a whoami endpoint for
// server-side role resolution, both stubbed in-process.
type testStack struct {
	auth      *authz.Authorizer
	h         *handlers
	backend   *fakeBackend
	policy    *fakePolicy
	catalog   *fakeCatalog
	resolver  *fakePromptResolver
	role      *atomic.Pointer[string]
	actor     *atomic.Pointer[string]
	workspace *atomic.Pointer[string]
	keys      es256Key
	now       *atomic.Int64
	whoami    *httptest.Server
	jwks      *httptest.Server
	tokenExp  time.Time
}

func newTestStack(t *testing.T, role string) *testStack {
	t.Helper()
	key := newES256Key(t, "k1")
	jwks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]any{key.jwksEntry()}})
	}))
	t.Cleanup(jwks.Close)

	roleRef := &atomic.Pointer[string]{}
	roleRef.Store(&role)
	actorRef := &atomic.Pointer[string]{}
	actor := testActor
	actorRef.Store(&actor)
	wsRef := &atomic.Pointer[string]{}
	ws := testWorkspace
	wsRef.Store(&ws)
	whoami := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"principal": map[string]any{"type": "user", "id": *actorRef.Load()},
			"bindings":  []map[string]any{{"scope": "workspace", "workspace": *wsRef.Load(), "role": *roleRef.Load()}},
		})
	}))
	t.Cleanup(whoami.Close)

	table, err := authz.NewTable(map[string][]string{
		"viewer":    {"drafts:read"},
		"author":    {"drafts:read", "drafts:write", "publish"},
		"publisher": {"drafts:read", "publish"},
	})
	if err != nil {
		t.Fatalf("table: %v", err)
	}
	verifier := authz.NewVerifier(jwks.URL+"/.well-known/jwks.json", testAudience, time.Minute)
	introspector := authz.NewIntrospector(whoami.URL, time.Minute)

	backend := newFakeBackend()
	policy := &fakePolicy{verdict: PolicyPending}
	catalog := &fakeCatalog{}
	resolver := &fakePromptResolver{material: PromptMaterial{
		Description: "default test profile",
		ModelHints:  &struct{ Providers []string }{Providers: []string{"Gateway"}},
	}}
	clock := &atomic.Int64{}
	clock.Store(time.Date(2026, 11, 17, 10, 12, 0, 0, time.UTC).UnixNano())
	dep := Deps{
		Backend: backend, Policy: policy, Catalog: catalog, PromptResolver: resolver,
		Now: func() time.Time { return time.Unix(0, clock.Load()) },
	}
	h := &handlers{deps: dep}

	s := &testStack{
		auth: authz.New(verifier, introspector, table), h: h,
		backend: backend, policy: policy, catalog: catalog, resolver: resolver,
		role: roleRef, actor: actorRef, workspace: wsRef,
		keys: key, now: clock, whoami: whoami, jwks: jwks,
		tokenExp: time.Now().Add(time.Hour),
	}
	return s
}

// token mints a valid access JWT for the stack's key.
func (s *testStack) token(t *testing.T) string {
	t.Helper()
	return s.keys.sign(t, map[string]any{
		"sub": *s.actor.Load(), "typ": "user", "sid": "sess-1",
		"iat": s.tokenExp.Add(-15 * time.Minute).Unix(),
		"exp": s.tokenExp.Unix(), "aud": testAudience,
	})
}

// run executes one request through authorization into a handler.
func (s *testStack) run(t *testing.T, capability string, hf http.HandlerFunc, method, path string, body []byte, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Authorization", "Bearer "+s.token(t))
	ws := *s.workspace.Load()
	req.SetPathValue("workspaceId", ws)
	if path == "/v1/workspaces/"+ws+"/drafts/{draftId}" ||
		strings.HasPrefix(path, "/v1/workspaces/"+ws+"/drafts/draft-1") {
		req.SetPathValue("draftId", "draft-1")
	}
	rec := httptest.NewRecorder()
	s.auth.Require(capability, hf).ServeHTTP(rec, req)
	return rec
}

// validPin is a well-formed 64-hex digest.
const validPin = "sha256:77ab00000000000000000000000000000000000000000000000000000000000b"

func pieceJSON(kind, name, digest, policy string) string {
	return `{"kind":"` + kind + `","name":"` + name + `","digest":"` + digest + `","resolved_at":"2026-11-17T10:12:00Z","policy_state":"` + policy + `"}`
}

// extToolJSON is an external tool referral carrying its provenance URI.
func extToolJSON(name string) string {
	return `{"kind":"tool","name":"` + name + `","digest":"sha256:external","resolved_at":"2026-11-17T10:12:00Z","policy_state":"clear","source_referral":"oci://registry.example/` + name + `"}`
}

func draftBody(name string, pieces ...string) []byte {
	joined := ""
	for i, p := range pieces {
		if i > 0 {
			joined += ","
		}
		joined += p
	}
	return []byte(`{"name":"` + name + `","base":{"modelProfile":{"ref":{"kind":"prompt","name":"profile","digest":"` + validPin + `"}},"instructions":{"inline":"triage"},"tools":[` + joined + `]},"values":{"logLevel":"plain:info","apiKey":"secretKeyRef:provider-credentials/key"}}`)
}

// fakeBackend is the in-memory Backend implementation.
type fakeBackend struct {
	drafts map[string]*store.DraftRow
	revs   map[string][]store.RevisionRow
	idem   map[string]store.IdemRecord
}

func newFakeBackend() *fakeBackend {
	return &fakeBackend{
		drafts: map[string]*store.DraftRow{},
		revs:   map[string][]store.RevisionRow{},
		idem:   map[string]store.IdemRecord{},
	}
}

func wsKey(workspaceID, draftID string) string { return workspaceID + "|" + draftID }

func (f *fakeBackend) CreateDraft(_ context.Context, p store.CreateDraftParams) (store.DraftRow, error) {
	for _, d := range f.drafts {
		if d.WorkspaceID == p.WorkspaceID && d.Name == p.Name {
			return store.DraftRow{}, store.ErrDraftDuplicateName
		}
	}
	if err := f.checkHash(p.WorkspaceID, p.RevisionHash); err != nil {
		return store.DraftRow{}, err
	}
	d := &store.DraftRow{
		ID: p.ID, WorkspaceID: p.WorkspaceID, ProjectID: p.ProjectID, Name: p.Name,
		Status: p.Status, EvalSetRefs: p.EvalSetRefs, CreatedBy: p.CreatedBy,
		CreatedAt: p.CreatedAt, UpdatedAt: p.CreatedAt, Revision: 1, RevisionHash: p.RevisionHash,
	}
	f.drafts[wsKey(p.WorkspaceID, p.ID)] = d
	f.revs[p.ID] = []store.RevisionRow{{
		DraftID: p.ID, Revision: 1, RevisionHash: p.RevisionHash,
		Body: p.RevisionBody, CreatedBy: p.CreatedBy, CreatedAt: p.CreatedAt,
	}}
	return *d, nil
}

// checkHash scopes duplicate detection to the workspace: the unique
// index on (workspace_id, revision_hash) never blocks two workspaces
// registering identical content.
func (f *fakeBackend) checkHash(workspaceID, hash string) error {
	for _, d := range f.drafts {
		if d.WorkspaceID != workspaceID {
			continue
		}
		for _, r := range f.revs[d.ID] {
			if r.RevisionHash == hash {
				return store.ErrRevisionDuplicateHash
			}
		}
	}
	return nil
}

func (f *fakeBackend) GetDraft(_ context.Context, workspaceID, draftID string) (store.DraftRow, error) {
	d, ok := f.drafts[wsKey(workspaceID, draftID)]
	if !ok {
		return store.DraftRow{}, store.ErrDraftNotFound
	}
	return *d, nil
}

func (f *fakeBackend) ListDrafts(_ context.Context, workspaceID, _ string, limit int) ([]store.DraftRow, string, error) {
	var out []store.DraftRow
	for _, d := range f.drafts {
		if d.WorkspaceID == workspaceID && len(out) < limit {
			out = append(out, *d)
		}
	}
	return out, "", nil
}

func (f *fakeBackend) DeleteDraft(_ context.Context, workspaceID, draftID string, ifMatch *string) error {
	d, ok := f.drafts[wsKey(workspaceID, draftID)]
	if !ok {
		return store.ErrDraftNotFound
	}
	if ifMatch != nil {
		cur := f.revs[d.ID][len(f.revs[d.ID])-1].RevisionHash
		if cur != *ifMatch {
			return store.ErrDraftStaleBase
		}
	}
	delete(f.drafts, wsKey(workspaceID, draftID))
	return nil
}

func (f *fakeBackend) InsertRevision(_ context.Context, p store.InsertRevisionParams) (store.RevisionRow, error) {
	d, ok := f.drafts[wsKey(p.WorkspaceID, p.DraftID)]
	if !ok {
		return store.RevisionRow{}, store.ErrDraftNotFound
	}
	rows := f.revs[d.ID]
	cur := rows[len(rows)-1]
	if p.IfMatch != nil && cur.RevisionHash != *p.IfMatch {
		return store.RevisionRow{}, store.ErrDraftStaleBase
	}
	if err := f.checkHash(p.WorkspaceID, p.RevisionHash); err != nil {
		return store.RevisionRow{}, err
	}
	switch d.Status {
	case "draft", "ready", "failed":
		d.Status = p.NextStatus
	}
	d.Name, d.EvalSetRefs, d.UpdatedAt = p.Name, p.EvalSetRefs, p.At
	row := store.RevisionRow{
		DraftID: d.ID, Revision: cur.Revision + 1, RevisionHash: p.RevisionHash,
		Body: p.RevisionBody, CreatedBy: p.CreatedBy, CreatedAt: p.At,
	}
	f.revs[d.ID] = append(rows, row)
	return row, nil
}

func (f *fakeBackend) ListRevisions(_ context.Context, workspaceID, draftID, _ string, limit int) ([]store.RevisionRow, string, error) {
	d, ok := f.drafts[wsKey(workspaceID, draftID)]
	if !ok {
		return nil, "", store.ErrDraftNotFound
	}
	rows := f.revs[d.ID]
	out := make([]store.RevisionRow, 0, len(rows))
	for i := len(rows) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, rows[i])
	}
	return out, "", nil
}

func (f *fakeBackend) GetRevision(_ context.Context, workspaceID, draftID string, revision int) (store.RevisionRow, error) {
	d, ok := f.drafts[wsKey(workspaceID, draftID)]
	if !ok {
		return store.RevisionRow{}, store.ErrDraftNotFound
	}
	for _, r := range f.revs[d.ID] {
		if r.Revision == revision {
			return r, nil
		}
	}
	return store.RevisionRow{}, store.ErrDraftNotFound
}

func (f *fakeBackend) GetRevisionByHash(_ context.Context, workspaceID, draftID, hash string) (store.RevisionRow, error) {
	d, ok := f.drafts[wsKey(workspaceID, draftID)]
	if !ok {
		return store.RevisionRow{}, store.ErrDraftNotFound
	}
	for _, r := range f.revs[d.ID] {
		if r.RevisionHash == hash {
			return r, nil
		}
	}
	return store.RevisionRow{}, store.ErrDraftNotFound
}

func (f *fakeBackend) ApplyPublish(_ context.Context, p store.PublishParams) (store.DraftRow, error) {
	d, ok := f.drafts[wsKey(p.WorkspaceID, p.DraftID)]
	if !ok {
		return store.DraftRow{}, store.ErrDraftNotFound
	}
	if d.Status == "published" {
		committed := d.PublishedRevisionHash
		if committed == nil {
			committed = d.PublishedDigest
		}
		if committed != nil && *committed == p.RevisionHash {
			d.Revision, d.RevisionHash = p.Revision, p.RevisionHash
			return *d, nil
		}
		return store.DraftRow{}, store.ErrDraftPublishState
	}
	if d.Status == "publishing" && (d.PublishingDigest == nil || *d.PublishingDigest != p.RevisionHash) {
		return store.DraftRow{}, store.ErrDraftPublishState
	}
	if p.Verdict == "pending" {
		d.Status, d.PublishingDigest, d.UpdatedAt = "publishing", &p.RevisionHash, p.At
	} else {
		release := p.ReleaseDigest
		if release == "" {
			release = p.RevisionHash
		}
		committed := p.RevisionHash
		d.Status, d.PublishingDigest, d.UpdatedAt = "published", nil, p.At
		d.PublishedDigest, d.PublishedRevisionHash = &release, &committed
	}
	d.Revision, d.RevisionHash = p.Revision, p.RevisionHash
	return *d, nil
}

func (f *fakeBackend) IdemGet(_ context.Context, key, scope string) (*store.IdemRecord, error) {
	if rec, ok := f.idem[key+"|"+scope]; ok {
		return &rec, nil
	}
	n := 0
	for _, rec := range f.idem {
		if rec.Scope == scope {
			n++
		}
	}
	if n >= store.IdempotencyQuota {
		return nil, store.ErrIdempotencyQuota
	}
	return nil, nil
}

func (f *fakeBackend) IdemPut(_ context.Context, key, scope, bodyHash string, status int, body []byte) error {
	f.idem[key+"|"+scope] = store.IdemRecord{Key: key, Scope: scope, BodyHash: bodyHash, Status: status, Body: body}
	return nil
}

// fakePolicy answers a fixed verdict, or per-piece overrides.
type fakePolicy struct {
	verdict PolicyVerdict
	reason  string
	err     error
	byPiece map[string]PolicyVerdict
}

func (f *fakePolicy) CheckPiece(_ context.Context, _ string, p PieceRef) (PolicyVerdict, string, error) {
	if f.err != nil {
		return PolicyPending, "", f.err
	}
	if v, ok := f.byPiece[p.Name]; ok {
		return v, "per-piece", nil
	}
	return f.verdict, f.reason, nil
}

// fakeCatalog relays a canned page.
type fakeCatalog struct {
	page CatalogPage
	err  error
	last CatalogRequest
}

// fakePublisher records the handoff and answers a scripted Core result.
type fakePublisher struct {
	result PublishResult
	err    error
	last   PublishInput
	calls  int
}

func (f *fakePublisher) PublishDraft(_ context.Context, in PublishInput) (PublishResult, error) {
	f.calls++
	f.last = in
	return f.result, f.err
}

// fakePromptResolver returns scripted prompt material for publish-time refs.
type fakePromptResolver struct {
	material      PromptMaterial
	err           error
	calls         int
	lastWorkspace string
	lastName      string
	lastDigest    string
}

func (f *fakePromptResolver) FetchPromptMaterial(_ context.Context, workspaceID, name, digest string) (PromptMaterial, error) {
	f.calls++
	f.lastWorkspace = workspaceID
	f.lastName = name
	f.lastDigest = digest
	return f.material, f.err
}

func (f *fakeCatalog) Browse(_ context.Context, req CatalogRequest) (CatalogPage, error) {
	f.last = req
	if f.err != nil {
		return CatalogPage{}, f.err
	}
	return f.page, nil
}
