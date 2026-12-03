package executor

import (
	"context"
	"errors"

	"github.com/weftplane/weftplane-studio/internal/gateway"
)

// GatewayEval is the real EvalClient: the §4.5 session driven over the
// gateway's C8 surface. One Execute is one fresh session — the case
// inputs as one conversation under the run lease (aud wp:sbx:{runId};
// the studio class grants infer/mcp on it per §5.5). The lease
// exchange itself rides the client's per-run cache: the driver's
// provision step already exchanged under the same cache key, so the
// eval phase adds no wire exchange and the §5.5 exactly-two invariant
// (run lease, judge lease) holds across the whole drive. Tool calls
// stay empty: a session here is one model turn, and tool sequences are
// graded from observed calls only — none is honestly none.
type GatewayEval struct {
	// Gateway is the studio-identity-class C8 client.
	Gateway *gateway.Client
	// Model is the eval session's model; the gateway enforces the
	// workspace policy allowlist on it (fail closed).
	Model string
}

var _ EvalClient = (*GatewayEval)(nil)

// caseMaxTokens is the eval session's per-request output bound. The C8
// surface requires a positive maxTokens (§5.4 budget-estimate integrity:
// the reservation estimates input + output before shaping, and the
// gateway does not default it — a zero request 400s honestly). The cap
// bounds a runaway session's reserved spend; the run budget itself
// stays the gateway's server-side clamp.
const caseMaxTokens = 4096

// Execute runs the session within the caller's deadline (the §4.5
// caseTimeout context the driver wraps).
func (e *GatewayEval) Execute(ctx context.Context, req EvalRequest) (EvalResult, error) {
	if e.Gateway == nil || e.Model == "" {
		return EvalResult{}, errors.New("executor: eval session not configured (gateway or model missing)")
	}
	lease, err := e.Gateway.ExchangeRunLease(ctx, req.RunID, req.WorkspaceID)
	if err != nil {
		return EvalResult{}, err
	}
	msgs := make([]gateway.Message, 0, len(req.Inputs))
	for _, in := range req.Inputs {
		msgs = append(msgs, gateway.Message{Role: in.Role, Content: in.Content})
	}
	resp, err := e.Gateway.Infer(ctx, lease, gateway.InferRequest{
		Model:       e.Model,
		Messages:    msgs,
		MaxTokens:   caseMaxTokens,
		Temperature: 0,
	})
	if err != nil {
		return EvalResult{}, err
	}
	return EvalResult{
		FinalOutput:  resp.Text,
		InputTokens:  resp.InputTokens,
		OutputTokens: resp.OutputTokens,
	}, nil
}
