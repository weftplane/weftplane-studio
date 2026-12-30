// Package contract pins Studio's side of the cross-repo wire surfaces
// design-studio §9 names: C8 token exchange + budget/infer
// (internal/gateway), C2/C3 resolution/browse (internal/coreclient),
// and C1 sandbox routing (internal/executor). Chaos and orphan-sweep
// behavior belongs to the Operator's SandboxRun controller and is
// tested there, not here.
package contract

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/weftplane/weftplane-studio/internal/composition"
	"github.com/weftplane/weftplane-studio/internal/coreclient"
	"github.com/weftplane/weftplane-studio/internal/executor"
	"github.com/weftplane/weftplane-studio/internal/gateway"
)

const testCredential = "test-studio-credential"

func loadFixture(t *testing.T, name string, out any) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("fixtures", name))
	if err != nil {
		t.Fatalf("fixture %s: %v", name, err)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		t.Fatalf("fixture %s decode: %v", name, err)
	}
}

func writeFixture(t *testing.T, w http.ResponseWriter, status int, v any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		t.Fatalf("fixture response encode: %v", err)
	}
}

func requireBearer(t *testing.T, r *http.Request, want string) {
	t.Helper()
	if got := r.Header.Get("Authorization"); got != "Bearer "+want {
		t.Errorf("%s %s auth = %q, want bearer %q", r.Method, r.URL.Path, got, want)
	}
}

func TestC8TokenExchangeContract(t *testing.T) {
	var fx struct {
		Request struct {
			Audiences []string       `json:"audiences"`
			Origin    map[string]any `json:"origin"`
		} `json:"request"`
		Response struct {
			Token     string    `json:"token"`
			ExpiresAt time.Time `json:"expiresAt"`
			Audiences []string  `json:"audiences"`
		} `json:"response"`
		JudgeRequest struct {
			Audiences []string       `json:"audiences"`
			Origin    map[string]any `json:"origin"`
		} `json:"judge_request"`
		JudgeResponse struct {
			Token     string    `json:"token"`
			ExpiresAt time.Time `json:"expiresAt"`
			Audiences []string  `json:"audiences"`
		} `json:"judge_response"`
	}
	loadFixture(t, "c8_exchange.json", &fx)

	exchanges := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/token/exchange" {
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		var body struct {
			Credential string          `json:"credential"`
			Audiences  []string        `json:"audiences"`
			Origin     *gateway.Origin `json:"origin"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("exchange body: %v", err)
		}
		if body.Credential != testCredential {
			t.Errorf("credential mismatch")
		}
		exchanges++
		if exchanges == 1 {
			if strings.Join(body.Audiences, ",") != strings.Join(fx.Request.Audiences, ",") {
				t.Errorf("run audiences = %v, want %v", body.Audiences, fx.Request.Audiences)
			}
			if body.Origin != nil {
				t.Errorf("run lease must carry no origin, got %+v", body.Origin)
			}
			writeFixture(t, w, http.StatusOK, fx.Response)
			return
		}
		if strings.Join(body.Audiences, ",") != strings.Join(fx.JudgeRequest.Audiences, ",") {
			t.Errorf("judge audiences = %v, want %v", body.Audiences, fx.JudgeRequest.Audiences)
		}
		if body.Origin == nil ||
			body.Origin.RunID != fx.JudgeRequest.Origin["runId"] ||
			body.Origin.GraderID != fx.JudgeRequest.Origin["graderId"] {
			t.Errorf("judge origin = %+v, want %v", body.Origin, fx.JudgeRequest.Origin)
		}
		writeFixture(t, w, http.StatusOK, fx.JudgeResponse)
	}))
	defer srv.Close()

	client, err := gateway.New(gateway.Config{BaseURL: srv.URL, Credential: testCredential})
	if err != nil {
		t.Fatal(err)
	}
	runLease, err := client.ExchangeRunLease(context.Background(), "run-1", "ws-1")
	if err != nil {
		t.Fatalf("ExchangeRunLease: %v", err)
	}
	if runLease.ScopeAudience != "wp:sbx:run-1" || runLease.Token != fx.Response.Token {
		t.Fatalf("run lease = %+v", runLease)
	}
	judgeLease, err := client.ExchangeJudgeLease(context.Background(), "ws-1", "run-1")
	if err != nil {
		t.Fatalf("ExchangeJudgeLease: %v", err)
	}
	if judgeLease.ScopeAudience != fx.JudgeRequest.Audiences[0] || judgeLease.Token != fx.JudgeResponse.Token {
		t.Fatalf("judge lease = %+v", judgeLease)
	}
	if exchanges != 2 {
		t.Fatalf("exchanges = %d, want 2 (distinct generations)", exchanges)
	}
}

func TestC8BudgetAndInferContract(t *testing.T) {
	var fx struct {
		Proposed struct {
			TokenCap      int64  `json:"tokenCap"`
			CostCapMicros int64  `json:"costCapMicros"`
			Currency      string `json:"currency"`
		} `json:"proposed"`
		Applied struct {
			TokenCap      int64  `json:"tokenCap"`
			CostCapMicros int64  `json:"costCapMicros"`
			Currency      string `json:"currency"`
		} `json:"applied"`
		Infer         gateway.InferRequest `json:"infer"`
		InferResponse json.RawMessage      `json:"infer_response"`
		BudgetDenial  int                  `json:"budget_denial_status"`
	}
	loadFixture(t, "c8_budget_infer.json", &fx)

	deny := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/budgets/register":
			var body struct {
				Credential    string `json:"credential"`
				RunID         string `json:"runId"`
				TokenCap      int64  `json:"tokenCap"`
				CostCapMicros int64  `json:"costCapMicros"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("budget register decode: %v", err)
			}
			if body.Credential != testCredential || body.RunID != "run-1" ||
				body.TokenCap != fx.Proposed.TokenCap || body.CostCapMicros != fx.Proposed.CostCapMicros {
				t.Errorf("budget register body = %+v", body)
			}
			writeFixture(t, w, http.StatusOK, fx.Applied)
		case "/v1/infer":
			requireBearer(t, r, "lease-run-1")
			if deny {
				w.WriteHeader(fx.BudgetDenial)
				_, _ = io.WriteString(w, `{"type":"budget-denied","title":"budget exhausted"}`)
				return
			}
			var got gateway.InferRequest
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
				t.Errorf("infer decode: %v", err)
			}
			gotJSON, _ := json.Marshal(got)
			wantJSON, _ := json.Marshal(fx.Infer)
			if string(gotJSON) != string(wantJSON) {
				t.Errorf("infer body = %s, want %s", gotJSON, wantJSON)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(fx.InferResponse)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := gateway.New(gateway.Config{BaseURL: srv.URL, Credential: testCredential})
	if err != nil {
		t.Fatal(err)
	}
	applied, err := client.RegisterBudget(context.Background(), "run-1", gateway.Budget{
		TokenCap: fx.Proposed.TokenCap, CostCapMicros: fx.Proposed.CostCapMicros, Currency: fx.Proposed.Currency,
	})
	if err != nil {
		t.Fatalf("RegisterBudget: %v", err)
	}
	if applied.TokenCap != fx.Applied.TokenCap || applied.CostCapMicros != fx.Applied.CostCapMicros ||
		applied.TokenCap != 150000 {
		t.Fatalf("applied = %+v", applied)
	}
	resp, err := client.Infer(context.Background(), gateway.Lease{Token: "lease-run-1"}, fx.Infer)
	if err != nil {
		t.Fatalf("Infer: %v", err)
	}
	if resp.Text != `{"score":0.5,"rationale":"partial"}` || resp.InputTokens != 12 || resp.OutputTokens != 8 {
		t.Fatalf("infer response = %+v", resp)
	}
	deny = true
	if _, err := client.Infer(context.Background(), gateway.Lease{Token: "lease-run-1"}, fx.Infer); err == nil ||
		!strings.Contains(err.Error(), "budget denied") {
		t.Fatalf("budget denial err = %v", err)
	}
}

func TestC2C3ResolutionAndBrowseContract(t *testing.T) {
	var resFx struct {
		Workspace string `json:"workspace"`
		Pin       struct {
			Name   string `json:"name"`
			Digest string `json:"digest"`
		} `json:"pin"`
		Resolve     coreclient.Resolution `json:"resolve"`
		Detail      json.RawMessage       `json:"detail"`
		StaleDigest string                `json:"stale_digest"`
	}
	loadFixture(t, "c2_resolution.json", &resFx)

	var browseFx struct {
		Workspace    string          `json:"workspace"`
		Kind         string          `json:"kind"`
		RegistryType string          `json:"registry_type"`
		Page         json.RawMessage `json:"page"`
	}
	loadFixture(t, "c3_browse.json", &browseFx)

	stale := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requireBearer(t, r, testCredential)
		q := r.URL.Query()
		switch r.URL.Path {
		case "/v1/resolve":
			if stale {
				bad := resFx.Resolve
				bad.Digest = resFx.StaleDigest
				writeFixture(t, w, http.StatusOK, bad)
				return
			}
			if q.Get("workspace") != resFx.Workspace || q.Get("type") != "prompt" ||
				q.Get("name") != resFx.Pin.Name || q.Get("digest") != resFx.Pin.Digest {
				t.Errorf("resolve query = %v", q)
			}
			writeFixture(t, w, http.StatusOK, resFx.Resolve)
		case "/v1/artifacts/" + resFx.Resolve.ArtifactID:
			if q.Get("workspace") != resFx.Workspace {
				t.Errorf("detail workspace = %q", q.Get("workspace"))
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(resFx.Detail)
		case "/v1/artifacts":
			if q.Get("workspace") != browseFx.Workspace || q.Get("type") != browseFx.RegistryType {
				t.Errorf("browse query = %v", q)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(browseFx.Page)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := coreclient.New(coreclient.Config{BaseURL: srv.URL, Credential: testCredential})
	if err != nil {
		t.Fatal(err)
	}
	artifact, err := client.FetchPromptArtifact(context.Background(), resFx.Workspace, resFx.Pin.Name, resFx.Pin.Digest)
	if err != nil {
		t.Fatalf("FetchPromptArtifact: %v", err)
	}
	if artifact.Digest != resFx.Pin.Digest || artifact.Name != resFx.Pin.Name ||
		len(artifact.Templates) != 1 || artifact.Templates[0].Name != "system" ||
		artifact.ModelHints == nil || len(artifact.ModelHints.Providers) != 1 {
		t.Fatalf("artifact = %+v", artifact)
	}
	verdict, _, err := client.CheckPiece(context.Background(), resFx.Workspace,
		composition.PieceRef{Kind: "prompt", Name: resFx.Pin.Name, Digest: resFx.Pin.Digest})
	if err != nil || verdict != composition.PolicyClear {
		t.Fatalf("CheckPiece = %v, %v", verdict, err)
	}
	stale = true
	if _, err := client.FetchPromptArtifact(context.Background(), resFx.Workspace, resFx.Pin.Name, resFx.Pin.Digest); !errors.Is(err, coreclient.ErrPieceUnresolvable) {
		t.Fatalf("stale pin err = %v, want ErrPieceUnresolvable", err)
	}
	if verdict, _, err := client.CheckPiece(context.Background(), resFx.Workspace,
		composition.PieceRef{Kind: "prompt", Name: resFx.Pin.Name, Digest: resFx.Pin.Digest}); err != nil || verdict != composition.PolicyFailed {
		t.Fatalf("stale CheckPiece = %v, %v; want failed", verdict, err)
	}
	stale = false

	page, err := client.Browse(context.Background(), composition.CatalogRequest{WorkspaceID: browseFx.Workspace, Kind: browseFx.Kind})
	if err != nil {
		t.Fatalf("Browse: %v", err)
	}
	if page.NextCursor != "cursor-2" || !strings.Contains(string(page.Body), "legacy-runner") {
		t.Fatalf("browse page = %+v", page)
	}
}

type staticDefinitions struct{ body []byte }

func (s staticDefinitions) RevisionBodyByHash(context.Context, string, string) ([]byte, error) {
	return s.body, nil
}

func TestC1SandboxRouteContract(t *testing.T) {
	var fx struct {
		RunID            string          `json:"run_id"`
		CRName           string          `json:"cr_name"`
		Conditions       json.RawMessage `json:"conditions"`
		TeardownComplete json.RawMessage `json:"teardown_complete"`
	}
	loadFixture(t, "c1_sandbox.json", &fx)

	absent := false
	problem404 := false
	teardown := false
	var sawSubmit, sawTeardown bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requireBearer(t, r, testCredential)
		if absent {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, "404 page not found\n")
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandboxes":
			if got := r.Header.Get("Idempotency-Key"); got != fx.RunID {
				t.Errorf("idempotency key = %q, want %q", got, fx.RunID)
			}
			var body struct {
				Sandbox    json.RawMessage `json:"sandbox"`
				LeaseToken string          `json:"leaseToken"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("submit body: %v", err)
			}
			if body.LeaseToken != "lease-run" || !strings.Contains(string(body.Sandbox), fx.CRName) {
				t.Errorf("submit body = %+v", body)
			}
			sawSubmit = true
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sandboxes/"+fx.CRName:
			if problem404 {
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `{"type":"not-found","title":"not found"}`)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if teardown {
				_, _ = w.Write(fx.TeardownComplete)
				return
			}
			_, _ = w.Write(fx.Conditions)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandboxes/"+fx.CRName+"/teardown":
			sawTeardown = true
			w.WriteHeader(http.StatusAccepted)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := coreclient.New(coreclient.Config{BaseURL: srv.URL, Credential: testCredential})
	if err != nil {
		t.Fatal(err)
	}
	core := &executor.CoreSandbox{Client: client, Definitions: staticDefinitions{}}
	cr := []byte(`{"metadata":{"name":"` + fx.CRName + `"}}`)
	if err := core.SubmitSandboxRun(context.Background(), "ws-1", executor.SubmitRequest{CRDocument: cr, LeaseToken: "lease-run"}); err != nil {
		t.Fatalf("SubmitSandboxRun: %v", err)
	}
	conds, err := core.SandboxRunConditions(context.Background(), "ws-1", fx.RunID)
	if err != nil || !conds.Provisioned || !conds.Ready || conds.TeardownComplete {
		t.Fatalf("conditions = %+v, %v", conds, err)
	}
	teardown = true
	conds, err = core.SandboxRunConditions(context.Background(), "ws-1", fx.RunID)
	if err != nil || !conds.TeardownComplete {
		t.Fatalf("teardown conditions = %+v, %v", conds, err)
	}
	if err := core.RequestTeardown(context.Background(), "ws-1", fx.RunID); err != nil {
		t.Fatalf("RequestTeardown: %v", err)
	}
	if !sawSubmit || !sawTeardown {
		t.Fatalf("sawSubmit %v sawTeardown %v", sawSubmit, sawTeardown)
	}

	problem404 = true
	if _, err := core.SandboxRunConditions(context.Background(), "ws-1", fx.RunID); !errors.Is(err, executor.ErrSandboxPending) {
		t.Fatalf("problem 404 err = %v, want ErrSandboxPending", err)
	}
	problem404 = false
	absent = true
	if _, err := core.SandboxRunConditions(context.Background(), "ws-1", fx.RunID); !errors.Is(err, executor.ErrSandboxRouteAbsent) {
		t.Fatalf("absent route err = %v, want ErrSandboxRouteAbsent", err)
	}
	if err := core.SubmitSandboxRun(context.Background(), "ws-1", executor.SubmitRequest{CRDocument: cr, LeaseToken: "lease-run"}); !errors.Is(err, executor.ErrSandboxRouteAbsent) {
		t.Fatalf("absent submit err = %v, want ErrSandboxRouteAbsent", err)
	}
}
