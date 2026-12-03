package executor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/weftplane/weftplane-studio/internal/coreclient"
	"github.com/weftplane/weftplane-studio/internal/sandbox"
)

// testCRDocument composes a real §5.1 document for the run id, so the
// adapter's name derivation rides the composer's output shape.
func testCRDocument(t *testing.T, runID string) []byte {
	t.Helper()
	def := []byte(`{"name":"t"}`)
	sum := sha256.Sum256(def)
	doc, err := sandbox.ComposeDocument(sandbox.Input{
		RunID:            runID,
		Workspace:        "ws",
		DefinitionDigest: "sha256:" + hex.EncodeToString(sum[:]),
		Definition:       def,
		TTL:              sandbox.MaxTTL,
	})
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func newCoreAdapter(t *testing.T, h http.HandlerFunc) *CoreSandbox {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := coreclient.New(coreclient.Config{BaseURL: srv.URL, Credential: "sa-token"})
	if err != nil {
		t.Fatal(err)
	}
	return &CoreSandbox{Client: c}
}

func TestCoreSandboxSubmitWire(t *testing.T) {
	var gotPath, gotKey, gotAuth, gotToken, gotSandboxName string
	core := newCoreAdapter(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotKey = r.Header.Get("Idempotency-Key")
		gotAuth = r.Header.Get("Authorization")
		var body struct {
			Sandbox    json.RawMessage `json:"sandbox"`
			LeaseToken string          `json:"leaseToken"`
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		gotToken = body.LeaseToken
		var cr struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
		}
		_ = json.Unmarshal(body.Sandbox, &cr)
		gotSandboxName = cr.Metadata.Name
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"name":"sbx-r1","namespace":"wp-sbx-r1"}`))
	})
	err := core.SubmitSandboxRun(context.Background(), "ws", SubmitRequest{
		CRDocument: testCRDocument(t, "r1"), LeaseToken: "lease-tok",
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if gotPath != "/v1/sandboxes" || gotKey != "r1" || gotAuth != "Bearer sa-token" {
		t.Fatalf("wire: path=%s key=%s auth=%s", gotPath, gotKey, gotAuth)
	}
	if gotToken != "lease-tok" {
		t.Fatalf("lease token not carried in the body: %q", gotToken)
	}
	if gotSandboxName != "sbx-r1" {
		t.Fatalf("CR name on the wire: %q", gotSandboxName)
	}
}

// TestCoreSandboxSubmitNamespaceFree: the composed document carries no
// metadata.namespace — Core files the CR itself and refuses an override.
func TestCoreSandboxSubmitNamespaceFree(t *testing.T) {
	doc := testCRDocument(t, "r1")
	if strings.Contains(string(doc), `"namespace"`) {
		t.Fatalf("composed document carries a namespace: %s", doc)
	}
}

func TestCoreSandboxSubmitSentinels(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		body    string
		ctype   string
		wantErr error
	}{
		{"duplicate live name", http.StatusConflict, `{"type":"conflict","title":"Sandbox name already live","detail":"sbx-r1"}`, "application/problem+json", ErrSandboxExists},
		{"route absent", http.StatusNotFound, "404 page not found\n", "text/plain; charset=utf-8", ErrSandboxRouteAbsent},
		{"core refusal 404", http.StatusNotFound, `{"type":"not-found","title":"Workspace not found"}`, "application/problem+json", nil},
		{"core down", http.StatusBadGateway, `bad gateway`, "text/plain", coreclient.ErrUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			core := newCoreAdapter(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tc.ctype)
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			err := core.SubmitSandboxRun(context.Background(), "ws", SubmitRequest{
				CRDocument: testCRDocument(t, "r1"), LeaseToken: "tok",
			})
			if tc.wantErr == nil {
				if err == nil {
					t.Fatal("want an error for a Core-authored 404")
				}
				if errors.Is(err, ErrSandboxRouteAbsent) || errors.Is(err, ErrSandboxExists) {
					t.Fatalf("refusal %v must not read as a route/exists sentinel", err)
				}
				return
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestCoreSandboxConditions(t *testing.T) {
	t.Run("maps true conditions", func(t *testing.T) {
		core := newCoreAdapter(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/sandboxes/sbx-r1" {
				t.Errorf("conditions path = %q", r.URL.Path)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"name":"sbx-r1","namespace":"wp-sbx-r1","conditions":[
				{"type":"Provisioned","status":"True","reason":"Provisioned"},
				{"type":"Ready","status":"True","reason":"Ready"},
				{"type":"TeardownComplete","status":"False","reason":"Tearing"}]}`))
		})
		conds, err := core.SandboxRunConditions(context.Background(), "ws", "r1")
		if err != nil {
			t.Fatalf("conditions: %v", err)
		}
		if !conds.Provisioned || !conds.Ready || conds.TeardownComplete {
			t.Fatalf("conditions = %+v", conds)
		}
	})
	t.Run("pending on problem 404", func(t *testing.T) {
		core := newCoreAdapter(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"type":"not-found","title":"Sandbox not found"}`))
		})
		if _, err := core.SandboxRunConditions(context.Background(), "ws", "r1"); !errors.Is(err, ErrSandboxPending) {
			t.Fatalf("err = %v, want ErrSandboxPending", err)
		}
	})
	t.Run("route absent on bare 404", func(t *testing.T) {
		core := newCoreAdapter(t, func(w http.ResponseWriter, r *http.Request) {
			http.NotFound(w, r)
		})
		if _, err := core.SandboxRunConditions(context.Background(), "ws", "r1"); !errors.Is(err, ErrSandboxRouteAbsent) {
			t.Fatalf("err = %v, want ErrSandboxRouteAbsent", err)
		}
	})
}

func TestCoreSandboxTeardown(t *testing.T) {
	t.Run("202 accepted", func(t *testing.T) {
		var path string
		core := newCoreAdapter(t, func(w http.ResponseWriter, r *http.Request) {
			path = r.URL.Path
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"name":"sbx-r1"}`))
		})
		if err := core.RequestTeardown(context.Background(), "ws", "r1"); err != nil {
			t.Fatalf("teardown: %v", err)
		}
		if path != "/v1/sandboxes/sbx-r1/teardown" {
			t.Fatalf("teardown path = %q", path)
		}
	})
	t.Run("unavailable on 5xx", func(t *testing.T) {
		core := newCoreAdapter(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		})
		if err := core.RequestTeardown(context.Background(), "ws", "r1"); !errors.Is(err, coreclient.ErrUnavailable) {
			t.Fatalf("err = %v, want ErrUnavailable", err)
		}
	})
}

func TestCoreSandboxDefinitionByDigest(t *testing.T) {
	want := []byte(`{"resolved":true}`)
	core := &CoreSandbox{Definitions: fakeSource{body: want}}
	got, err := core.DefinitionByDigest(context.Background(), "ws", "sha256:"+strings.Repeat("a", 64))
	if err != nil || string(got) != string(want) {
		t.Fatalf("definition = (%s, %v)", got, err)
	}
	_, err = core.DefinitionByDigest(context.Background(), "ws", "sha256:"+strings.Repeat("b", 64))
	if err == nil {
		t.Fatal("want the ordinary not-held error")
	}
}

type fakeSource struct{ body []byte }

func (f fakeSource) RevisionBodyByHash(ctx context.Context, ws, hash string) ([]byte, error) {
	if hash == "sha256:"+strings.Repeat("a", 64) {
		return f.body, nil
	}
	return nil, errors.New("store: no revision with that content hash")
}
