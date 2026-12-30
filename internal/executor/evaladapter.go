package executor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/weftplane/weftplane-studio/internal/grading"
	"github.com/weftplane/weftplane-studio/internal/sandbox"
)

// SandboxEval is the real EvalClient: the §4.5 session invoked over the
// candidate unit's in-sandbox eval endpoint (operator design §4.12,
// OQ-studio-02). The agent was materialized from the resolved draft
// definition, so its model and instructions are the candidate's own; the
// request carries only the advisory session identity and the ordered
// case inputs. Each Execute is a fresh session and adds no gateway wire
// exchange — the driver's provision step owns the single run-lease
// exchange and the judge owns its own.
type SandboxEval struct {
	// HTTPClient overrides http.DefaultClient. The caller's case-timeout
	// context bounds every request.
	HTTPClient *http.Client
	// BaseURL overrides the in-cluster unit Service origin for tests.
	// Production derives http://sbx-{runId}.wp-sbx-{runId}.svc.
	BaseURL func(runID string) string
}

var _ EvalClient = (*SandboxEval)(nil)

// maxEvalResponseBytes bounds the eval endpoint's response body before
// decode; the endpoint returns no streaming and no partial output.
const maxEvalResponseBytes = 16 << 20

type evalRPCRequest struct {
	JSONRPC string        `json:"jsonrpc"`
	ID      string        `json:"id"`
	Method  string        `json:"method"`
	Params  evalRPCParams `json:"params"`
}

type evalRPCParams struct {
	Session evalSession `json:"session"`
	Inputs  []evalInput `json:"inputs"`
}

type evalSession struct {
	RunID       string `json:"runId"`
	WorkspaceID string `json:"workspaceId"`
	CaseID      string `json:"caseId"`
	Attempt     int    `json:"attempt"`
}

type evalInput struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type evalRPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func evalUnitBaseURL(runID string) (string, error) {
	ns, err := sandbox.NamespaceName(runID)
	if err != nil {
		return "", err
	}
	svc, err := sandbox.CRName(runID)
	if err != nil {
		return "", err
	}
	return "http://" + svc + "." + ns + ".svc", nil
}

func (e *SandboxEval) endpoint(runID string) (string, error) {
	base := ""
	if e.BaseURL != nil {
		base = e.BaseURL(runID)
	} else {
		b, err := evalUnitBaseURL(runID)
		if err != nil {
			return "", err
		}
		base = b
	}
	if base == "" {
		return "", errors.New("executor: eval endpoint base URL is empty")
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("executor: eval endpoint base URL %q is not http(s)", base)
	}
	return strings.TrimRight(base, "/") + "/", nil
}

// Execute runs one fresh session within the caller's deadline (the §4.5
// caseTimeout context the driver wraps).
func (e *SandboxEval) Execute(ctx context.Context, req EvalRequest) (EvalResult, error) {
	endpoint, err := e.endpoint(req.RunID)
	if err != nil {
		return EvalResult{}, err
	}
	inputs := make([]evalInput, 0, len(req.Inputs))
	for _, in := range req.Inputs {
		inputs = append(inputs, evalInput{Role: in.Role, Content: in.Content})
	}
	rpc := evalRPCRequest{
		JSONRPC: "2.0",
		ID:      fmt.Sprintf("%s:%s:%d", req.RunID, req.CaseID, req.Attempt),
		Method:  "eval/invoke",
		Params: evalRPCParams{
			Session: evalSession{
				RunID:       req.RunID,
				WorkspaceID: req.WorkspaceID,
				CaseID:      req.CaseID,
				Attempt:     req.Attempt,
			},
			Inputs: inputs,
		},
	}
	body, err := json.Marshal(rpc)
	if err != nil {
		return EvalResult{}, fmt.Errorf("executor: eval request encode: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return EvalResult{}, fmt.Errorf("executor: eval request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")

	client := e.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return EvalResult{}, fmt.Errorf("executor: eval invoke: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxEvalResponseBytes+1))
	if err != nil {
		return EvalResult{}, fmt.Errorf("executor: eval response read: %w", err)
	}
	if len(raw) > maxEvalResponseBytes {
		return EvalResult{}, fmt.Errorf("executor: eval response exceeds %d bytes", maxEvalResponseBytes)
	}
	if resp.StatusCode != http.StatusOK {
		return EvalResult{}, fmt.Errorf("executor: eval endpoint status %d", resp.StatusCode)
	}

	var envelope struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Result  json.RawMessage `json:"result"`
		Error   *evalRPCError   `json:"error"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return EvalResult{}, fmt.Errorf("executor: eval response decode: %w", err)
	}
	if envelope.Error != nil {
		msg := envelope.Error.Message
		if msg == "" {
			msg = "unspecified error"
		}
		if strings.Contains(strings.ToLower(msg), "budget denied") ||
			bytes.Contains(bytes.ToLower(envelope.Error.Data), []byte("budget denied")) {
			return EvalResult{}, fmt.Errorf("%w: eval rpc error %d: %s", ErrBudgetDenied, envelope.Error.Code, msg)
		}
		return EvalResult{}, fmt.Errorf("executor: eval rpc error %d: %s", envelope.Error.Code, msg)
	}
	if envelope.JSONRPC != "2.0" {
		return EvalResult{}, errors.New("executor: eval response is not JSON-RPC 2.0")
	}
	if len(envelope.Result) == 0 || bytes.Equal(bytes.TrimSpace(envelope.Result), []byte("null")) {
		return EvalResult{}, errors.New("executor: eval response has no result")
	}

	var result struct {
		FinalOutput *string `json:"finalOutput"`
		ToolCalls   []struct {
			Name string         `json:"name"`
			Args map[string]any `json:"args"`
		} `json:"toolCalls"`
		Usage *struct {
			InputTokens  int64 `json:"inputTokens"`
			OutputTokens int64 `json:"outputTokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(envelope.Result, &result); err != nil {
		return EvalResult{}, fmt.Errorf("executor: eval result decode: %w", err)
	}
	if result.FinalOutput == nil {
		return EvalResult{}, errors.New("executor: eval result omitted finalOutput")
	}
	out := EvalResult{FinalOutput: *result.FinalOutput}
	for i, tc := range result.ToolCalls {
		if tc.Name == "" {
			return EvalResult{}, fmt.Errorf("executor: eval tool call %d has no name", i)
		}
		out.ToolCalls = append(out.ToolCalls, grading.ToolCall{Name: tc.Name, Args: tc.Args})
	}
	if result.Usage != nil {
		if result.Usage.InputTokens < 0 || result.Usage.OutputTokens < 0 {
			return EvalResult{}, errors.New("executor: eval usage must not be negative")
		}
		out.InputTokens = result.Usage.InputTokens
		out.OutputTokens = result.Usage.OutputTokens
	}
	return out, nil
}
