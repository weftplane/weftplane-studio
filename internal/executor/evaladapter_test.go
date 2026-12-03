package executor

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/weftplane/weftplane-studio/internal/gateway"
	"github.com/weftplane/weftplane-studio/internal/grading"
)

// captureGatewayServer serves the C8 exchange and infer endpoints and
// records the wire fields the eval adapter contract rides.
type captureGatewayServer struct {
	srv *httptest.Server

	mu          sync.Mutex
	exchanges   int
	inferCalls  int
	inferAuth   string
	inferModel  string
	inferInput  []gateway.Message
	lastExpires time.Time
}

func newCaptureGatewayServer(t *testing.T) *captureGatewayServer {
	t.Helper()
	c := &captureGatewayServer{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/token/exchange", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Credential string   `json:"credential"`
			Audiences  []string `json:"audiences"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		c.mu.Lock()
		c.exchanges++
		c.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"token":     "lease-token",
			"expiresAt": time.Now().Add(15 * time.Minute).Format(time.RFC3339Nano),
			"audiences": body.Audiences,
		})
	})
	mux.HandleFunc("POST /v1/infer", func(w http.ResponseWriter, r *http.Request) {
		var body gateway.InferRequest
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		c.mu.Lock()
		c.inferCalls++
		c.inferAuth = r.Header.Get("Authorization")
		c.inferModel = body.Model
		c.inferInput = body.Messages
		c.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"final answer"}],
			"usage":{"input_tokens":10,"output_tokens":5}}`))
	})
	c.srv = httptest.NewServer(mux)
	t.Cleanup(c.srv.Close)
	return c
}

func (c *captureGatewayServer) totals() (exchanges, infers int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.exchanges, c.inferCalls
}

// The eval adapter drives the §4.5 session over the C8 surface: the
// case inputs as the conversation under the run lease, the final output
// and usage back.
func TestGatewayEvalSession(t *testing.T) {
	cap := newCaptureGatewayServer(t)
	gw := mustGateway(t, cap.srv.URL)

	ev := &GatewayEval{Gateway: gw, Model: "test-model"}
	res, err := ev.Execute(context.Background(), EvalRequest{
		RunID: "r1", WorkspaceID: "ws", CaseID: "case-1", Attempt: 1,
		Inputs: []grading.CaseInput{{Role: "user", Content: "hello"}},
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if res.FinalOutput != "final answer" {
		t.Fatalf("final output = %q", res.FinalOutput)
	}
	if res.InputTokens != 10 || res.OutputTokens != 5 {
		t.Fatalf("usage = %d/%d", res.InputTokens, res.OutputTokens)
	}
	if cap.inferAuth != "Bearer lease-token" {
		t.Fatalf("infer rode %q, want the run lease", cap.inferAuth)
	}
	if cap.inferModel != "test-model" {
		t.Fatalf("infer model = %q", cap.inferModel)
	}
	if len(cap.inferInput) != 1 || cap.inferInput[0].Role != "user" || cap.inferInput[0].Content != "hello" {
		t.Fatalf("infer messages = %+v", cap.inferInput)
	}
}

// TestGatewayEvalNoExtraExchange: the driver's provision step already
// exchanged the run lease under the same cache key, so the eval phase
// adds no wire exchange (§5.5 exactly-two across the drive).
func TestGatewayEvalNoExtraExchange(t *testing.T) {
	cap := newCaptureGatewayServer(t)
	gw := mustGateway(t, cap.srv.URL)

	if _, err := gw.ExchangeRunLease(context.Background(), "r1", "ws"); err != nil {
		t.Fatal(err)
	}
	ev := &GatewayEval{Gateway: gw, Model: "test-model"}
	if _, err := ev.Execute(context.Background(), EvalRequest{
		RunID: "r1", WorkspaceID: "ws",
		Inputs: []grading.CaseInput{{Role: "user", Content: "x"}},
	}); err != nil {
		t.Fatal(err)
	}
	exchanges, infers := cap.totals()
	if exchanges != 1 || infers != 1 {
		t.Fatalf("wire = %d exchanges / %d infers, want the provision exchange only", exchanges, infers)
	}
}

func TestGatewayEvalUnconfigured(t *testing.T) {
	if _, err := (&GatewayEval{}).Execute(context.Background(), EvalRequest{}); err == nil {
		t.Fatal("nil gateway must fail honest")
	}
	if _, err := (&GatewayEval{Gateway: mustGateway(t, "http://127.0.0.1:1")}).Execute(context.Background(), EvalRequest{}); err == nil {
		t.Fatal("empty model must fail honest")
	}
}

func mustGateway(t *testing.T, baseURL string) *gateway.Client {
	t.Helper()
	c, err := gateway.New(gateway.Config{BaseURL: baseURL, Credential: "sa-token"})
	if err != nil {
		t.Fatal(err)
	}
	return c
}
