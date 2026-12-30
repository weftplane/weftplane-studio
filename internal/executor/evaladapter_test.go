package executor

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/weftplane/weftplane-studio/internal/grading"
)

type evalCapture struct {
	mu      sync.Mutex
	calls   int
	path    string
	auth    string
	ctype   string
	rawBody []byte
	session map[string]any
	inputs  []map[string]any
	method  string
	jsonrpc string
	reqID   any
}

func newSandboxEvalServer(t *testing.T, handler func(w http.ResponseWriter, r *http.Request, cap *evalCapture)) (*httptest.Server, *evalCapture) {
	t.Helper()
	cap := &evalCapture{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		params, _ := body["params"].(map[string]any)
		session, _ := params["session"].(map[string]any)
		inputs, _ := params["inputs"].([]any)
		cap.mu.Lock()
		cap.calls++
		cap.path = r.URL.Path
		cap.auth = r.Header.Get("Authorization")
		cap.ctype = r.Header.Get("Content-Type")
		cap.rawBody = raw
		if v, ok := body["method"].(string); ok {
			cap.method = v
		}
		if v, ok := body["jsonrpc"].(string); ok {
			cap.jsonrpc = v
		}
		cap.reqID = body["id"]
		cap.session = session
		cap.inputs = nil
		for _, in := range inputs {
			if m, ok := in.(map[string]any); ok {
				cap.inputs = append(cap.inputs, m)
			}
		}
		cap.mu.Unlock()
		handler(w, r, cap)
	}))
	t.Cleanup(srv.Close)
	return srv, cap
}

// The eval adapter drives the operator §4.12 in-sandbox JSON-RPC session:
// one fresh session per case attempt, ordered inputs, observed tool calls
// and usage back, with no gateway infer exchange or bearer token.
func TestSandboxEvalSession(t *testing.T) {
	srv, cap := newSandboxEvalServer(t, func(w http.ResponseWriter, r *http.Request, cap *evalCapture) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"jsonrpc":"2.0",
			"id":"r1:case-1:1",
			"result":{
				"finalOutput":"alpha",
				"toolCalls":[
					{"name":"lookup","args":{"q":"weather","limit":3}},
					{"name":"finish","args":{}}
				],
				"usage":{"inputTokens":12,"outputTokens":7}
			}
		}`))
	})
	ev := &SandboxEval{BaseURL: func(string) string { return srv.URL }}
	res, err := ev.Execute(context.Background(), EvalRequest{
		RunID: "r1", WorkspaceID: "ws-1", CaseID: "case-1", Attempt: 2,
		Inputs: []grading.CaseInput{
			{Role: "system", Content: "be terse"},
			{Role: "user", Content: "hello"},
		},
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if res.FinalOutput != "alpha" {
		t.Fatalf("final output = %q", res.FinalOutput)
	}
	if res.InputTokens != 12 || res.OutputTokens != 7 {
		t.Fatalf("usage = %d/%d", res.InputTokens, res.OutputTokens)
	}
	if len(res.ToolCalls) != 2 || res.ToolCalls[0].Name != "lookup" || res.ToolCalls[0].Args["q"] != "weather" || res.ToolCalls[1].Name != "finish" {
		t.Fatalf("tool calls = %+v", res.ToolCalls)
	}

	cap.mu.Lock()
	defer cap.mu.Unlock()
	if cap.calls != 1 || cap.path != "/" {
		t.Fatalf("wire = %d calls at %q, want one POST at /", cap.calls, cap.path)
	}
	if cap.method != "eval/invoke" || cap.jsonrpc != "2.0" || cap.reqID != "r1:case-1:2" {
		t.Fatalf("rpc envelope = method %q jsonrpc %q id %v", cap.method, cap.jsonrpc, cap.reqID)
	}
	if cap.ctype != "application/json" {
		t.Fatalf("content-type = %q", cap.ctype)
	}
	if cap.auth != "" {
		t.Fatalf("eval endpoint must not carry a gateway bearer, got %q", cap.auth)
	}
	if cap.session["runId"] != "r1" || cap.session["workspaceId"] != "ws-1" ||
		cap.session["caseId"] != "case-1" || cap.session["attempt"] != float64(2) {
		t.Fatalf("session = %+v", cap.session)
	}
	if len(cap.inputs) != 2 || cap.inputs[0]["role"] != "system" || cap.inputs[0]["content"] != "be terse" ||
		cap.inputs[1]["role"] != "user" || cap.inputs[1]["content"] != "hello" {
		t.Fatalf("inputs = %+v", cap.inputs)
	}
}

func TestSandboxEvalJSONRPCErrors(t *testing.T) {
	t.Run("budget denied", func(t *testing.T) {
		srv, _ := newSandboxEvalServer(t, func(w http.ResponseWriter, _ *http.Request, _ *evalCapture) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":"r1:c:1","error":{"code":-32001,"message":"gateway: infer budget denied"}}`))
		})
		ev := &SandboxEval{BaseURL: func(string) string { return srv.URL }}
		_, err := ev.Execute(context.Background(), EvalRequest{RunID: "r1", WorkspaceID: "ws", CaseID: "c", Attempt: 1})
		if !errors.Is(err, ErrBudgetDenied) {
			t.Fatalf("err = %v, want ErrBudgetDenied", err)
		}
	})
	t.Run("ordinary rpc error", func(t *testing.T) {
		srv, _ := newSandboxEvalServer(t, func(w http.ResponseWriter, _ *http.Request, _ *evalCapture) {
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":"x","error":{"code":-32602,"message":"invalid params"}}`))
		})
		ev := &SandboxEval{BaseURL: func(string) string { return srv.URL }}
		_, err := ev.Execute(context.Background(), EvalRequest{RunID: "r1", WorkspaceID: "ws", CaseID: "c", Attempt: 1})
		if err == nil || errors.Is(err, ErrBudgetDenied) {
			t.Fatalf("err = %v, want ordinary rpc error", err)
		}
	})
}

func TestSandboxEvalProtocolErrors(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{"http status", http.StatusServiceUnavailable, `{"error":"not ready"}`},
		{"malformed json", http.StatusOK, `not-json`},
		{"wrong jsonrpc", http.StatusOK, `{"jsonrpc":"1.0","id":"x","result":{"finalOutput":"x"}}`},
		{"missing result", http.StatusOK, `{"jsonrpc":"2.0","id":"x"}`},
		{"missing finalOutput", http.StatusOK, `{"jsonrpc":"2.0","id":"x","result":{"usage":{"inputTokens":1}}}`},
		{"negative usage", http.StatusOK, `{"jsonrpc":"2.0","id":"x","result":{"finalOutput":"x","usage":{"inputTokens":-1,"outputTokens":0}}}`},
		{"nameless tool", http.StatusOK, `{"jsonrpc":"2.0","id":"x","result":{"finalOutput":"x","toolCalls":[{"args":{}}]}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(srv.Close)
			ev := &SandboxEval{BaseURL: func(string) string { return srv.URL }}
			if _, err := ev.Execute(context.Background(), EvalRequest{RunID: "r1", WorkspaceID: "ws", CaseID: "c", Attempt: 1}); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func TestSandboxEvalDefaultEndpoint(t *testing.T) {
	base, err := evalUnitBaseURL("r1")
	if err != nil {
		t.Fatal(err)
	}
	if base != "http://sbx-r1.wp-sbx-r1.svc" {
		t.Fatalf("default base = %q", base)
	}
	ev := &SandboxEval{}
	endpoint, err := ev.endpoint("r1")
	if err != nil || endpoint != "http://sbx-r1.wp-sbx-r1.svc/" {
		t.Fatalf("endpoint = %q err=%v", endpoint, err)
	}
	if _, err := ev.endpoint("../bad"); err == nil {
		t.Fatal("invalid run id must be refused before URL construction")
	}
	if _, err := (&SandboxEval{BaseURL: func(string) string { return "ftp://bad" }}).endpoint("r1"); err == nil {
		t.Fatal("non-http base URL must be refused")
	}
	if _, err := (&SandboxEval{}).Execute(context.Background(), EvalRequest{RunID: "bad/../id"}); err == nil {
		t.Fatal("invalid run id must fail execute")
	}
}

func TestSandboxEvalHonorsContextDeadline(t *testing.T) {
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-block:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() {
		close(block)
		srv.Close()
	})
	ev := &SandboxEval{BaseURL: func(string) string { return srv.URL }}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ev.Execute(ctx, EvalRequest{RunID: "r1", WorkspaceID: "ws", CaseID: "c", Attempt: 1}); err == nil {
		t.Fatal("cancelled context must fail the attempt")
	}
}
