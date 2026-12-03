package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"

	"github.com/weftplane/weftplane-studio/internal/grading"
)

// The infer transport (C8 §5.2) and the judge adapter that lets the
// llm-judge grader consume it without editing grading: Judge satisfies
// grading.JudgeClient, wired via grading.Register.

var _ grading.JudgeClient = (*Client)(nil)

// Message is one infer conversation turn (C8 InferRequest role enum).
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// InferRequest is the provider-neutral C8 /v1/infer body. Model must
// satisfy the release's compiled allowlist; there is no provider key
// field and no way to add one (D10).
type InferRequest struct {
	Model       string    `json:"model"`
	System      string    `json:"system,omitempty"`
	Messages    []Message `json:"messages"`
	MaxTokens   int       `json:"maxTokens,omitempty"`
	Temperature float64   `json:"temperature"`
}

// InferResponse is the extracted completion: the text plus the metered
// usage. Raw carries the gateway's verbatim response body for callers
// that need more than the extraction.
type InferResponse struct {
	Text         string
	InputTokens  int64
	OutputTokens int64
	Raw          json.RawMessage
}

// Infer posts one provider-neutral completion under the lease. The
// gateway meters and enforces budgets server-side; a 429/402 is the
// budget denial surfaced as a problem-typed error.
func (c *Client) Infer(ctx context.Context, lease Lease, req InferRequest) (InferResponse, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return InferResponse{}, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base.JoinPath("/v1/infer").String(), bytes.NewReader(body))
	if err != nil {
		return InferResponse{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+lease.Token)
	resp, err := c.hc.Do(httpReq)
	if err != nil {
		return InferResponse{}, fmt.Errorf("%w: infer: %s", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return InferResponse{}, fmt.Errorf("%w: infer read: %s", ErrUnavailable, err)
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return InferResponse{}, ErrLeaseInvalid
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusPaymentRequired:
		return InferResponse{}, fmt.Errorf("gateway: infer budget denied (%d): %s", resp.StatusCode, truncate(respBody))
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		if resp.StatusCode >= 500 {
			return InferResponse{}, fmt.Errorf("%w: infer status %d", ErrUnavailable, resp.StatusCode)
		}
		return InferResponse{}, fmt.Errorf("gateway: infer status %d: %s", resp.StatusCode, truncate(respBody))
	}
	return extract(respBody)
}

// extract pulls the completion text and usage from the routed
// provider's response shape. The gateway relays the provider body, so
// both the Anthropic and OpenAI conventions are recognized; an
// unrecognized shape yields empty extraction (honest no-text) rather
// than a guess.
func extract(body []byte) (InferResponse, error) {
	var doc struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			InputTokens      int64 `json:"input_tokens"`
			OutputTokens     int64 `json:"output_tokens"`
			PromptTokens     int64 `json:"prompt_tokens"`
			CompletionTokens int64 `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return InferResponse{}, fmt.Errorf("gateway: infer decode: %w", err)
	}
	out := InferResponse{Raw: body}
	var texts []string
	for _, c := range doc.Content {
		if c.Type == "" || c.Type == "text" {
			texts = append(texts, c.Text)
		}
	}
	out.Text = strings.Join(texts, "\n")
	if len(doc.Choices) > 0 {
		out.Text = doc.Choices[0].Message.Content
	}
	out.InputTokens = doc.Usage.InputTokens
	out.OutputTokens = doc.Usage.OutputTokens
	if out.InputTokens == 0 {
		out.InputTokens = doc.Usage.PromptTokens
	}
	if out.OutputTokens == 0 {
		out.OutputTokens = doc.Usage.CompletionTokens
	}
	return out, nil
}

// The judge protocol: the rubric plus a strict reply format on the
// system turn; the case rides the user turn. The reply must be exactly
// one JSON object, so a model that cannot follow it fails honestly
// (grading maps the error to a failed verdict, never a fabricated
// score).
const (
	judgeMaxTokens = 1024
	judgeFormat    = `Reply with only one JSON object: {"score": <number from 0 to 1>, "rationale": "<brief reason>"}`

	scoreFloor = 0.0
	scoreCeil  = 1.0
)

type judgeReply struct {
	Score     float64 `json:"score"`
	Rationale string  `json:"rationale"`
}

type judgeScopeKeyType struct{}

type judgeScope struct {
	workspaceID string
	runID       string
}

// WithJudgeScope records the lease scope a judge call rides: the
// workspace whose judge lease applies (wp:studio:{workspaceId}) and
// the run whose registered budget the call draws from (§5.5). The run
// executor wraps the case context before invoking grading.
func WithJudgeScope(ctx context.Context, workspaceID, runID string) context.Context {
	return context.WithValue(ctx, judgeScopeKeyType{}, judgeScope{workspaceID: workspaceID, runID: runID})
}

func judgeScopeFrom(ctx context.Context) (judgeScope, bool) {
	s, ok := ctx.Value(judgeScopeKeyType{}).(judgeScope)
	return s, ok
}

// Judge satisfies grading.JudgeClient over the infer transport: the
// judge lease is exchanged (or served from cache) under the scope from
// the context, the rubric-scored reply is parsed strictly, and the
// verdict reason is the model's rationale — grading redacts it like
// any grader prose before storage.
func (c *Client) Judge(ctx context.Context, req grading.JudgeRequest) (grading.JudgeVerdict, error) {
	scope, ok := judgeScopeFrom(ctx)
	if !ok {
		return grading.JudgeVerdict{}, ErrNoJudgeScope
	}
	lease, err := c.ExchangeJudgeLease(ctx, scope.workspaceID, scope.runID)
	if err != nil {
		return grading.JudgeVerdict{}, err
	}
	var user strings.Builder
	for _, in := range req.Inputs {
		fmt.Fprintf(&user, "%s: %s\n", in.Role, in.Content)
	}
	user.WriteString("Candidate output:\n")
	user.WriteString(req.Output)
	resp, err := c.Infer(ctx, lease, InferRequest{
		Model:    req.Model,
		System:   req.Rubric + "\n\n" + judgeFormat,
		Messages: []Message{{Role: "user", Content: user.String()}},
		// Bounded output: a judge verdict is a score object, not an
		// essay — the cap also bounds a runaway model's token spend.
		MaxTokens:   judgeMaxTokens,
		Temperature: 0,
	})
	if err != nil {
		return grading.JudgeVerdict{}, err
	}
	var reply judgeReply
	if err := json.Unmarshal([]byte(strings.TrimSpace(resp.Text)), &reply); err != nil {
		return grading.JudgeVerdict{}, fmt.Errorf("%w: %s", ErrJudgeResponse, truncate([]byte(resp.Text)))
	}
	if math.IsNaN(reply.Score) || math.IsInf(reply.Score, 0) || reply.Score < scoreFloor || reply.Score > scoreCeil {
		return grading.JudgeVerdict{}, fmt.Errorf("%w: score %v out of range", ErrJudgeResponse, reply.Score)
	}
	// CostMicros stays zero: cost is gateway-metered (§5.5); the infer
	// response carries no cost surface.
	return grading.JudgeVerdict{
		Score:      reply.Score,
		Reason:     reply.Rationale,
		TokenUsage: grading.TokenUsage{InputTokens: resp.InputTokens, OutputTokens: resp.OutputTokens},
	}, nil
}
