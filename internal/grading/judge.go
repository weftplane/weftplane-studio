package grading

import (
	"context"
	"errors"
	"fmt"
)

// JudgeRequest is the narrow judge input: the rubric and model from the
// grader config plus the case content to score. Lease and budget
// attribution ride the gateway client's own exchange, not this request.
type JudgeRequest struct {
	Rubric string
	Model  string
	Inputs []CaseInput
	Output string
}

// JudgeVerdict is the judge's outcome. Reason is rubric rationale and is
// redacted by Grade like any grader prose before storage.
type JudgeVerdict struct {
	Score      float64
	Reason     string
	TokenUsage TokenUsage
	CostMicros int64
}

// ErrJudgeNotConfigured is returned by the placeholder client and mapped
// by the llm-judge grader to the typed not-configured verdict.
var ErrJudgeNotConfigured = errors.New("grading: judge not configured")

// JudgeClient is the narrow judge surface the llm-judge grader needs.
type JudgeClient interface {
	Judge(ctx context.Context, req JudgeRequest) (JudgeVerdict, error)
}

// NotConfigured is the placeholder JudgeClient used until the gateway
// infer client is wired into Register.
type NotConfigured struct{}

// Judge returns the typed not-configured error; the llm-judge grader
// maps it to an honest failed verdict, never a fabricated score.
func (NotConfigured) Judge(context.Context, JudgeRequest) (JudgeVerdict, error) {
	return JudgeVerdict{}, ErrJudgeNotConfigured
}

// ReasonJudgeNotConfigured is the typed verdict reason when no judge
// client is wired: score 0, failed, and honest about why.
const ReasonJudgeNotConfigured = "llm-judge not configured"

// DefaultJudgeThreshold applies when the grader config carries none
// (the design example value).
const DefaultJudgeThreshold = 0.8

// gradeJudge runs the rubric through the judge client.
func (r *Registry) gradeJudge(ctx context.Context, c Case, a Attempt, cfg map[string]any) Verdict {
	rubric, ok := cfgStr(cfg, "rubric", "")
	if !ok {
		return Verdict{Score: 0, Passed: false,
			Reason: "llm-judge config error: rubric required"}
	}
	if r.judge == nil {
		return Verdict{Score: 0, Passed: false, Reason: ReasonJudgeNotConfigured}
	}
	model, _ := cfgStr(cfg, "model", "")
	v, err := r.judge.Judge(ctx, JudgeRequest{
		Rubric: rubric,
		Model:  model,
		Inputs: c.Inputs,
		Output: a.FinalOutput,
	})
	switch {
	case errors.Is(err, ErrJudgeNotConfigured):
		return Verdict{Score: 0, Passed: false, Reason: ReasonJudgeNotConfigured}
	case err != nil:
		return Verdict{Score: 0, Passed: false,
			Reason: fmt.Sprintf("judge call failed: %v", err)}
	}
	threshold := DefaultJudgeThreshold
	if t, ok := cfgFloat(cfg, "threshold"); ok {
		threshold = t
	}
	return Verdict{
		Score:      v.Score,
		Passed:     v.Score >= threshold,
		Reason:     v.Reason,
		TokenUsage: v.TokenUsage,
		CostMicros: v.CostMicros,
	}
}
