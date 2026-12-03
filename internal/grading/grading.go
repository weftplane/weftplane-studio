// Package grading owns the built-in grader implementations and score
// aggregation; only the llm-judge grader reaches the gateway package.
//
// Verdict reasons are grader-authored prose: Grade redacts every reason
// through the Lens ruleset before return, because the run record
// persists it verbatim (design-studio §4.3 — grader prose is redacted
// like any transcript before storage). A verdict is also refused
// outright when the run's ruleset is not carried by this build: the
// caller must fail the run case rather than persist under a ruleset
// that never ran.
package grading

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/weftplane/weftplane-studio/internal/redaction"
)

// Grader ids of the alpha built-in set (openapi GraderConfig.id). The
// alpha set is built-in only: custom graders are a post-GA surface and
// are not dispatchable here.
const (
	ExactMatch       = "exact-match"
	Contains         = "contains"
	Regex            = "regex"
	SchemaJSON       = "schema-json"
	NumericTolerance = "numeric-tolerance"
	ToolSequence     = "tool-sequence"
	LLMJudge         = "llm-judge"
)

// BuiltIn lists the built-in grader ids in dispatch order.
func BuiltIn() []string {
	return []string{ExactMatch, Contains, Regex, SchemaJSON, NumericTolerance, ToolSequence, LLMJudge}
}

// IsBuiltIn reports whether id is a dispatchable grader.
func IsBuiltIn(id string) bool {
	switch id {
	case ExactMatch, Contains, Regex, SchemaJSON, NumericTolerance, ToolSequence, LLMJudge:
		return true
	}
	return false
}

// CaseInput is one conversation input of a case.
type CaseInput struct {
	Role    string
	Content string
}

// Assertion is one per-case grader expectation with its config.
type Assertion struct {
	GraderID string
	Config   map[string]any
}

// Expected is the case's expected block.
type Expected struct {
	ReferenceAnswer string
	Assertions      []Assertion
}

// Case is the graded slice of an eval case (the runs lane maps from the
// stored version body).
type Case struct {
	CaseID    string
	DataClass string
	Inputs    []CaseInput
	Expected  Expected
	Tags      []string
}

// ToolCall is one observed MCP tool call of the attempt (§4.5: tool
// calls are exercised for real and graded as observed).
type ToolCall struct {
	Name string
	Args map[string]any
}

// Attempt is what the eval protocol collected for one attempt.
type Attempt struct {
	FinalOutput string
	ToolCalls   []ToolCall
}

// TokenUsage is metered usage; only the llm-judge reports any (built-in
// graders run locally).
type TokenUsage struct {
	InputTokens  int64
	OutputTokens int64
}

// Verdict is one grader verdict on one case attempt. Reason is redacted
// through the Lens ruleset before return; the run record persists it
// verbatim. Score is clamped to [0,1] (openapi run_results score).
type Verdict struct {
	Score      float64
	Passed     bool
	Reason     string
	LatencyMS  int64
	TokenUsage TokenUsage
	CostMicros int64
}

// ErrRulesetNotCarried is returned when the run's ruleset is not
// compiled into this build: a verdict under it would claim a redaction
// pass that never ran, so the caller fails the run case instead of
// persisting anything.
var ErrRulesetNotCarried = errors.New("grading: redaction ruleset not carried")

// ErrUnknownGrader is returned for a grader id outside the built-in set.
var ErrUnknownGrader = errors.New("grading: unknown grader")

// ErrInvalidConfig is returned when a grader's configuration cannot
// produce an honest verdict (bad regex, missing expected, unsupported
// schema keyword). The caller fails the run case with it.
var ErrInvalidConfig = errors.New("grading: invalid grader config")

// Registry dispatches grader ids to implementations.
type Registry struct {
	judge JudgeClient
	now   func() time.Time
}

// Register wires the judge client and returns the dispatch registry
// carrying the built-in graders. The gateway infer client satisfies
// JudgeClient; the gateway lane wires it here — until then llm-judge
// yields the typed not-configured verdict and never dials a network.
func Register(judge JudgeClient) *Registry {
	return &Registry{judge: judge, now: time.Now}
}

// Grade runs the named grader for one case attempt. ruleset is the run
// manifest's redaction ruleset: a ruleset the build does not carry is an
// error before any grading happens, so an unredactable verdict can never
// be produced. Config errors and unknown graders are errors — the caller
// fails the run case rather than persisting a made-up verdict.
func (r *Registry) Grade(ctx context.Context, name string, c Case, a Attempt, ruleset int) (Verdict, error) {
	if !redaction.Carried(ruleset) {
		return Verdict{}, ErrRulesetNotCarried
	}
	if !IsBuiltIn(name) {
		return Verdict{}, fmt.Errorf("%w: %q", ErrUnknownGrader, name)
	}
	cfg := assertionConfig(c, name)

	var v Verdict
	var err error
	start := r.now()
	switch name {
	case ExactMatch:
		v, err = gradeExactMatch(c, a, cfg)
	case Contains:
		v, err = gradeContains(c, a, cfg)
	case Regex:
		v, err = gradeRegex(c, a, cfg)
	case SchemaJSON:
		v, err = gradeSchemaJSON(a, cfg)
	case NumericTolerance:
		v, err = gradeNumericTolerance(c, a, cfg)
	case ToolSequence:
		v, err = gradeToolSequence(a, cfg)
	case LLMJudge:
		v = r.gradeJudge(ctx, c, a, cfg)
	}
	v.LatencyMS = time.Since(start).Milliseconds()

	reason, _ := redaction.Redact(v.Reason)
	v.Reason = reason
	v.Score = clamp01(v.Score)
	return v, err
}

// assertionConfig returns the case's first assertion config for the
// grader; a nil config means defaults apply.
func assertionConfig(c Case, graderID string) map[string]any {
	for _, a := range c.Expected.Assertions {
		if a.GraderID == graderID {
			return a.Config
		}
	}
	return nil
}

func clamp01(s float64) float64 {
	if s < 0 {
		return 0
	}
	if s > 1 {
		return 1
	}
	return s
}
