package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/weftplane/weftplane-studio/internal/grading"
)

const (
	testCredential = "wfp_studio_service_principal_secret"
	testRunID      = "0198f3ac-2b7c-7111-8111-3ac2b7c11e11"
	testWorkspace  = "11111111-1111-7111-8111-111111111111"
)

func testConfig(baseURL string) Config {
	return Config{
		BaseURL:    baseURL,
		Credential: testCredential,
		Now:        func() time.Time { return time.Unix(0, 0).UTC() },
	}
}

// exchangeRecorder captures the decoded exchange bodies the client
// sends so tests assert the derived studio shapes and the origin.
type exchangeRecorder struct {
	Credential string   `json:"credential"`
	Audiences  []string `json:"audiences"`
	Origin     *Origin  `json:"origin"`
}

func leaseServer(t *testing.T, status int, body string, calls *int, seen *[]exchangeRecorder) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls != nil {
			*calls++
		}
		if r.URL.Path != "/v1/token/exchange" {
			http.NotFound(w, r)
			return
		}
		var req exchangeRecorder
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("exchange body decode: %v", err)
			return
		}
		if req.Credential != testCredential {
			t.Errorf("exchange credential mismatch")
		}
		if seen != nil {
			*seen = append(*seen, req)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
}

func leaseBody() string {
	b, _ := json.Marshal(leaseToken{
		Token:     "lease-jwt-value",
		ExpiresAt: time.Unix(600, 0).UTC(),
		Audiences: []string{"wp:sbx:" + testRunID, "wp:studio:" + testWorkspace},
	})
	return string(b)
}

func TestRunLeaseAudienceShape(t *testing.T) {
	got, err := RunLeaseAudience(testRunID)
	if err != nil {
		t.Fatalf("RunLeaseAudience: %v", err)
	}
	if got != "wp:sbx:"+testRunID {
		t.Fatalf("audience %q", got)
	}
	if _, err := RunLeaseAudience(""); err == nil {
		t.Fatalf("empty runId accepted")
	}
	if _, err := RunLeaseAudience("wp:sbx:evil"); err == nil {
		t.Fatalf("colon-bearing runId accepted")
	}
}

func TestJudgeLeaseAudienceShape(t *testing.T) {
	got, err := JudgeLeaseAudience(testWorkspace)
	if err != nil {
		t.Fatalf("JudgeLeaseAudience: %v", err)
	}
	if got != "wp:studio:"+testWorkspace {
		t.Fatalf("audience %q", got)
	}
	if _, err := JudgeLeaseAudience("bad/slash"); err == nil {
		t.Fatalf("slash-bearing workspace accepted")
	}
}

func TestExchangeRunLeaseRequestsStudioShapes(t *testing.T) {
	var seen []exchangeRecorder
	srv := leaseServer(t, http.StatusOK, leaseBody(), nil, &seen)
	defer srv.Close()
	c, err := New(testConfig(srv.URL))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	lease, err := c.ExchangeRunLease(context.Background(), testRunID, testWorkspace)
	if err != nil {
		t.Fatalf("ExchangeRunLease: %v", err)
	}
	if lease.Token != "lease-jwt-value" {
		t.Fatalf("token %q", lease.Token)
	}
	if !strings.HasPrefix(lease.ScopeAudience, "wp:sbx:") {
		t.Fatalf("scope audience %q", lease.ScopeAudience)
	}
	if len(seen) != 1 {
		t.Fatalf("exchanges %d", len(seen))
	}
	want := []string{"wp:sbx:" + testRunID, "wp:studio:" + testWorkspace}
	if len(seen[0].Audiences) != 2 || seen[0].Audiences[0] != want[0] || seen[0].Audiences[1] != want[1] {
		t.Fatalf("run-lease audiences %+v", seen[0].Audiences)
	}
	if seen[0].Origin != nil {
		t.Fatalf("run lease must not carry origin: %+v", seen[0].Origin)
	}
}

func TestExchangeJudgeLeaseCarriesOriginRunID(t *testing.T) {
	var seen []exchangeRecorder
	srv := leaseServer(t, http.StatusOK, leaseBody(), nil, &seen)
	defer srv.Close()
	c, err := New(testConfig(srv.URL))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := c.ExchangeJudgeLease(context.Background(), testWorkspace, testRunID); err != nil {
		t.Fatalf("ExchangeJudgeLease: %v", err)
	}
	if len(seen) != 1 {
		t.Fatalf("exchanges %d", len(seen))
	}
	if len(seen[0].Audiences) != 1 || seen[0].Audiences[0] != "wp:studio:"+testWorkspace {
		t.Fatalf("judge-lease audiences %+v", seen[0].Audiences)
	}
	if seen[0].Origin == nil || seen[0].Origin.RunID != testRunID || seen[0].Origin.GraderID != grading.LLMJudge {
		t.Fatalf("judge origin %+v", seen[0].Origin)
	}
}

func TestLeaseCacheServesWithinHorizon(t *testing.T) {
	calls := 0
	srv := leaseServer(t, http.StatusOK, leaseBody(), &calls, nil)
	defer srv.Close()
	c, err := New(testConfig(srv.URL))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	for i := 0; i < 3; i++ {
		if _, err := c.ExchangeRunLease(context.Background(), testRunID, testWorkspace); err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
	}
	if calls != 1 {
		t.Fatalf("expected one exchange, got %d", calls)
	}
	// The judge lease is a distinct generation under the same workspace:
	// its cache key rides the runId, so it always exchanges separately.
	if _, err := c.ExchangeJudgeLease(context.Background(), testWorkspace, testRunID); err != nil {
		t.Fatalf("judge exchange: %v", err)
	}
	if calls != 2 {
		t.Fatalf("expected the judge exchange, got %d calls", calls)
	}
}

func TestLeaseInvalidOn401(t *testing.T) {
	srv := leaseServer(t, http.StatusUnauthorized, `{"type":"lease-invalid"}`, nil, nil)
	defer srv.Close()
	c, err := New(testConfig(srv.URL))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	_, err = c.ExchangeRunLease(context.Background(), testRunID, testWorkspace)
	if !errors.Is(err, ErrLeaseInvalid) {
		t.Fatalf("want ErrLeaseInvalid, got %v", err)
	}
}

func TestExchangeUnavailableOn5xx(t *testing.T) {
	srv := leaseServer(t, http.StatusInternalServerError, `{"type":"internal"}`, nil, nil)
	defer srv.Close()
	c, err := New(testConfig(srv.URL))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	_, err = c.ExchangeRunLease(context.Background(), testRunID, testWorkspace)
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("want ErrUnavailable, got %v", err)
	}
}

func TestRegisterBudgetAppliesServerCaps(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/budgets/register" {
			http.NotFound(w, r)
			return
		}
		var req struct {
			Credential    string `json:"credential"`
			RunID         string `json:"runId"`
			TokenCap      int64  `json:"tokenCap"`
			CostCapMicros int64  `json:"costCapMicros"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("register decode: %v", err)
			return
		}
		if req.Credential != testCredential {
			t.Errorf("register credential mismatch")
		}
		if req.RunID != "r2" || req.TokenCap != 500 || req.CostCapMicros != 7 {
			t.Errorf("register proposal %+v", req)
		}
		_, _ = w.Write([]byte(`{"runId":"r2","tokenCap":400,"costCapMicros":7}`))
	}))
	defer srv.Close()
	c, err := New(testConfig(srv.URL))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	applied, err := c.RegisterBudget(context.Background(), "r2", Budget{TokenCap: 500, CostCapMicros: 7})
	if err != nil {
		t.Fatalf("RegisterBudget: %v", err)
	}
	// The gateway's applied caps — not the proposal — are recorded.
	if applied.TokenCap != 400 || applied.CostCapMicros != 7 {
		t.Fatalf("applied %+v", applied)
	}
	if recorded, ok := c.AppliedBudget("r2"); !ok || recorded.TokenCap != 400 {
		t.Fatalf("recorded %+v ok=%v", recorded, ok)
	}
	c.ForgetBudget("r2")
	if _, ok := c.AppliedBudget("r2"); ok {
		t.Fatalf("budget not forgotten")
	}
}

func TestRegisterBudgetAbsent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"type":"https://weftplane.io/problems/budget-absent","title":"Budget absent","detail":"the applied budget has no token cap"}`))
	}))
	defer srv.Close()
	c, err := New(testConfig(srv.URL))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := c.RegisterBudget(context.Background(), "r1", Budget{}); !errors.Is(err, ErrBudgetAbsent) {
		t.Fatalf("want ErrBudgetAbsent, got %v", err)
	}
}

func TestRegisterBudgetRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"type":"studio-class-required","detail":"budget registration requires the studio identity class"}`))
	}))
	defer srv.Close()
	c, err := New(testConfig(srv.URL))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	_, err = c.RegisterBudget(context.Background(), "r1", Budget{TokenCap: 5})
	if !errors.Is(err, ErrRegisterRefused) {
		t.Fatalf("want ErrRegisterRefused, got %v", err)
	}
}

func TestJudgeAdapter(t *testing.T) {
	var inferAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/token/exchange":
			_, _ = w.Write([]byte(leaseBody()))
		case "/v1/budgets/register":
			_, _ = w.Write([]byte(`{"runId":"run-1","tokenCap":1000,"costCapMicros":0}`))
		case "/v1/infer":
			inferAuth = r.Header.Get("Authorization")
			var req InferRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("infer body decode: %v", err)
				return
			}
			if req.Model != "claude-haiku-5-5" {
				t.Errorf("infer model %q", req.Model)
			}
			if len(req.Messages) != 1 || req.Messages[0].Role != "user" {
				t.Errorf("infer messages %+v", req.Messages)
			}
			if !strings.Contains(req.System, "score correctness") || !strings.Contains(req.System, `"score"`) {
				t.Errorf("infer system prompt %q", req.System)
			}
			_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"{\"score\":0.9,\"rationale\":\"matches rubric\"}"}],"usage":{"input_tokens":11,"output_tokens":7}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c, err := New(testConfig(srv.URL))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := c.RegisterBudget(context.Background(), "run-1", Budget{TokenCap: 1000}); err != nil {
		t.Fatalf("RegisterBudget: %v", err)
	}
	ctx := WithJudgeScope(context.Background(), testWorkspace, "run-1")
	v, err := c.Judge(ctx, grading.JudgeRequest{
		Rubric: "score correctness",
		Model:  "claude-haiku-5-5",
		Inputs: []grading.CaseInput{{Role: "user", Content: "what is 2+2"}},
		Output: "4",
	})
	if err != nil {
		t.Fatalf("Judge: %v", err)
	}
	if v.Score != 0.9 || v.Reason != "matches rubric" {
		t.Fatalf("verdict %+v", v)
	}
	if v.TokenUsage.InputTokens != 11 || v.TokenUsage.OutputTokens != 7 {
		t.Fatalf("usage %+v", v.TokenUsage)
	}
	if inferAuth != "Bearer lease-jwt-value" {
		t.Fatalf("infer auth %q", inferAuth)
	}
}

func TestJudgeRequiresScope(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	c, err := New(testConfig(srv.URL))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	_, err = c.Judge(context.Background(), grading.JudgeRequest{Rubric: "r", Model: "m"})
	if !errors.Is(err, ErrNoJudgeScope) {
		t.Fatalf("want ErrNoJudgeScope, got %v", err)
	}
}

func TestJudgeRejectsOutOfRangeScore(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/token/exchange" {
			_, _ = w.Write([]byte(leaseBody()))
			return
		}
		_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"{\"score\":1.5,\"rationale\":\"x\"}"}]}`))
	}))
	defer srv.Close()
	c, err := New(testConfig(srv.URL))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx := WithJudgeScope(context.Background(), testWorkspace, "run-1")
	_, err = c.Judge(ctx, grading.JudgeRequest{Rubric: "r", Model: "m"})
	if !errors.Is(err, ErrJudgeResponse) {
		t.Fatalf("want ErrJudgeResponse, got %v", err)
	}
}

func TestNoCredentialInErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"detail":"no"}`))
	}))
	defer srv.Close()
	c, err := New(testConfig(srv.URL))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	_, err = c.ExchangeRunLease(context.Background(), testRunID, testWorkspace)
	if err == nil {
		t.Fatalf("expected error")
	}
	if strings.Contains(err.Error(), testCredential) {
		t.Fatalf("credential leaked in error: %v", err)
	}
}

func TestCredentialFileReadPerCall(t *testing.T) {
	dir := t.TempDir()
	file := dir + "/tok"
	if err := write(file, "token-one"); err != nil {
		t.Fatal(err)
	}
	var last string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req exchangeRecorder
		_ = json.NewDecoder(r.Body).Decode(&req)
		last = req.Credential
		_, _ = w.Write([]byte(leaseBody()))
	}))
	defer srv.Close()
	c, err := New(Config{BaseURL: srv.URL, CredentialFile: file})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := c.ExchangeRunLease(context.Background(), testRunID, testWorkspace); err != nil {
		t.Fatalf("first exchange: %v", err)
	}
	if last != "token-one" {
		t.Fatalf("credential %q", last)
	}
	if err := write(file, "token-two"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ExchangeRunLease(context.Background(), testRunID, testWorkspace); err != nil {
		t.Fatalf("second exchange: %v", err)
	}
	if last != "token-two" {
		t.Fatalf("rotated credential not picked up: %q", last)
	}
}

func write(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o600)
}
