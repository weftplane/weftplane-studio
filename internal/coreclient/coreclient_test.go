package coreclient

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/weftplane/weftplane-studio/internal/composition"
)

const (
	testCredential = "wfp_studio_service_principal_secret"
	testWorkspace  = "11111111-1111-7111-8111-111111111111"
	testDigest     = "sha256:" + hex64
)

const hex64 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func newTestClient(t *testing.T, h http.Handler) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := New(Config{BaseURL: srv.URL, Credential: testCredential})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}

func pieceOf(kind, name string) composition.PieceRef {
	return composition.PieceRef{Kind: kind, Name: name, Digest: testDigest}
}

func resolveHandler(t *testing.T, status int, body string, seen *string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/resolve" {
			http.NotFound(w, r)
			return
		}
		if seen != nil {
			*seen = r.URL.RawQuery
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+testCredential {
			t.Errorf("resolve auth %q", got)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})
}

func resolveBody(digest, policyState string) string {
	return `{"artifactId":"a1","versionId":"v1","version":"1.2.3","digest":"` + digest +
		`","repo":"reg.example.com/acme/weftplane/agent/sre","manifestMediaType":"application/vnd.weftplane.agent.v1+json","policyState":"` + policyState + `"}`
}

func TestCheckPieceClear(t *testing.T) {
	seen := ""
	c := newTestClient(t, resolveHandler(t, http.StatusOK, resolveBody(testDigest, "clear"), &seen))
	v, reason, err := c.CheckPiece(context.Background(), testWorkspace, pieceOf("subAgent", "triage-bot"))
	if err != nil {
		t.Fatalf("CheckPiece: %v", err)
	}
	if v != composition.PolicyClear {
		t.Fatalf("verdict %q", v)
	}
	if reason == "" {
		t.Fatalf("empty reason")
	}
	q, err := url.ParseQuery(seen)
	if err != nil {
		t.Fatalf("query parse: %v", err)
	}
	if q.Get("workspace") != testWorkspace || q.Get("type") != "agent" || q.Get("name") != "triage-bot" || q.Get("digest") != testDigest {
		t.Fatalf("query %v", q)
	}
}

func TestCheckPiecePending(t *testing.T) {
	c := newTestClient(t, resolveHandler(t, http.StatusOK, resolveBody(testDigest, "pending"), nil))
	v, _, err := c.CheckPiece(context.Background(), testWorkspace, pieceOf("mcp", "github-tools"))
	if err != nil {
		t.Fatalf("CheckPiece: %v", err)
	}
	if v != composition.PolicyPending {
		t.Fatalf("verdict %q", v)
	}
}

func TestCheckPieceKindMapping(t *testing.T) {
	seen := ""
	c := newTestClient(t, resolveHandler(t, http.StatusOK, resolveBody(testDigest, "clear"), &seen))
	for kind, typ := range map[string]string{"mcp": "mcp", "skill": "skill", "prompt": "prompt", "subAgent": "agent"} {
		if _, _, err := c.CheckPiece(context.Background(), testWorkspace, pieceOf(kind, "x")); err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		if !strings.Contains(seen, "type="+typ) {
			t.Fatalf("kind %s not mapped to %s: %s", kind, typ, seen)
		}
	}
}

func TestCheckPieceToolIsExternal(t *testing.T) {
	c := newTestClient(t, http.NotFoundHandler())
	v, reason, err := c.CheckPiece(context.Background(), testWorkspace, composition.PieceRef{Kind: "tool", Name: "bash", Digest: externalDigest})
	if err != nil {
		t.Fatalf("CheckPiece: %v", err)
	}
	if v != composition.PolicyClear {
		t.Fatalf("verdict %q", v)
	}
	if !strings.Contains(reason, "tool policy") {
		t.Fatalf("reason %q", reason)
	}
}

func TestCheckPieceDigestDriftFails(t *testing.T) {
	other := "sha256:" + strings.Repeat("f", 64)
	c := newTestClient(t, resolveHandler(t, http.StatusOK, resolveBody(other, "clear"), nil))
	v, reason, err := c.CheckPiece(context.Background(), testWorkspace, pieceOf("mcp", "github-tools"))
	if err != nil {
		t.Fatalf("CheckPiece: %v", err)
	}
	if v != composition.PolicyFailed {
		t.Fatalf("verdict %q", v)
	}
	if !strings.Contains(reason, "digest") {
		t.Fatalf("reason %q", reason)
	}
}

func TestCheckPieceTombstoned(t *testing.T) {
	c := newTestClient(t, resolveHandler(t, http.StatusGone, `{"detail":"removed by acme admin"}`, nil))
	v, reason, err := c.CheckPiece(context.Background(), testWorkspace, pieceOf("mcp", "github-tools"))
	if err != nil {
		t.Fatalf("CheckPiece: %v", err)
	}
	if v != composition.PolicyFailed {
		t.Fatalf("verdict %q", v)
	}
	if !strings.Contains(reason, "acme admin") {
		t.Fatalf("reason %q", reason)
	}
}

func TestCheckPieceNotFoundFails(t *testing.T) {
	c := newTestClient(t, resolveHandler(t, http.StatusNotFound, `{"detail":"no such artifact"}`, nil))
	v, _, err := c.CheckPiece(context.Background(), testWorkspace, pieceOf("mcp", "github-tools"))
	if err != nil {
		t.Fatalf("CheckPiece: %v", err)
	}
	if v != composition.PolicyFailed {
		t.Fatalf("verdict %q", v)
	}
}

func TestCheckPieceTransportErrorReturnsError(t *testing.T) {
	// 5xx and transport failure return an error, which composition's
	// checkPiece folds to pending (the unavailable-pre-check rule).
	c := newTestClient(t, resolveHandler(t, http.StatusInternalServerError, `{}`, nil))
	if _, _, err := c.CheckPiece(context.Background(), testWorkspace, pieceOf("mcp", "github-tools")); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("want ErrUnavailable, got %v", err)
	}
}

func TestCheckPieceUnknownStateFails(t *testing.T) {
	c := newTestClient(t, resolveHandler(t, http.StatusOK, resolveBody(testDigest, "mysterious"), nil))
	v, _, err := c.CheckPiece(context.Background(), testWorkspace, pieceOf("mcp", "github-tools"))
	if err != nil {
		t.Fatalf("CheckPiece: %v", err)
	}
	if v != composition.PolicyFailed {
		t.Fatalf("verdict %q", v)
	}
}

func TestCheckPieceUnknownKindErrors(t *testing.T) {
	c := newTestClient(t, http.NotFoundHandler())
	if _, _, err := c.CheckPiece(context.Background(), testWorkspace, pieceOf("gizmo", "x")); err == nil {
		t.Fatalf("unknown kind accepted")
	}
}

func TestBrowseRelaysVerbatim(t *testing.T) {
	body := `{"results":[{"id":"a1","type":"agent","name":"sre"}],"facets":{},"nextCursor":"cur-2"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/artifacts" {
			http.NotFound(w, r)
			return
		}
		if !strings.Contains(r.URL.RawQuery, "type=agent") {
			t.Errorf("subAgent kind not mapped to agent type: %s", r.URL.RawQuery)
		}
		if !strings.Contains(r.URL.RawQuery, "workspace="+testWorkspace) {
			t.Errorf("workspace not scoped: %s", r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	c, err := New(Config{BaseURL: srv.URL, Credential: testCredential})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	page, err := c.Browse(context.Background(), composition.CatalogRequest{WorkspaceID: testWorkspace, Kind: "subAgent", Limit: 50})
	if err != nil {
		t.Fatalf("Browse: %v", err)
	}
	if string(page.Body) != body {
		t.Fatalf("body not relayed verbatim: %s", page.Body)
	}
	if page.NextCursor != "cur-2" {
		t.Fatalf("cursor %q", page.NextCursor)
	}
}

func TestBrowseToolKindIsEmptyPage(t *testing.T) {
	c := newTestClient(t, http.NotFoundHandler())
	page, err := c.Browse(context.Background(), composition.CatalogRequest{WorkspaceID: testWorkspace, Kind: "tool"})
	if err != nil {
		t.Fatalf("Browse: %v", err)
	}
	if !strings.Contains(string(page.Body), `"results":[]`) {
		t.Fatalf("tool page not empty: %s", page.Body)
	}
	if page.NextCursor != "" {
		t.Fatalf("cursor on empty page %q", page.NextCursor)
	}
}

func TestBrowseNullCursorIsEmpty(t *testing.T) {
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"results":[],"facets":{},"nextCursor":null}`))
	}))
	page, err := c.Browse(context.Background(), composition.CatalogRequest{WorkspaceID: testWorkspace, Kind: ""})
	if err != nil {
		t.Fatalf("Browse: %v", err)
	}
	if page.NextCursor != "" {
		t.Fatalf("null cursor became %q", page.NextCursor)
	}
}

func TestBrowseErrorsOnProblem(t *testing.T) {
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"detail":"denied"}`))
	}))
	if _, err := c.Browse(context.Background(), composition.CatalogRequest{WorkspaceID: testWorkspace}); err == nil {
		t.Fatalf("problem body accepted")
	}
}

func TestNewRejectsBadWiring(t *testing.T) {
	if _, err := New(Config{BaseURL: "not a url", Credential: "x"}); err == nil {
		t.Fatalf("bad url accepted")
	}
	if _, err := New(Config{BaseURL: "http://core", Credential: ""}); err == nil {
		t.Fatalf("missing credential accepted")
	}
}

func TestNoCredentialInErrors(t *testing.T) {
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"detail":"denied"}`))
	}))
	if _, err := c.Browse(context.Background(), composition.CatalogRequest{WorkspaceID: testWorkspace}); err == nil {
		t.Fatalf("expected error")
	} else if strings.Contains(err.Error(), testCredential) {
		t.Fatalf("credential leaked: %v", err)
	}
}
