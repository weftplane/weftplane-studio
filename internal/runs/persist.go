// The case persist path for the eval executor: everything a run writes
// per case flows through here, and everything that flows through here
// passes the Lens ruleset first. A redaction refusal refuses the case —
// never a partial persist, never the run. There is no path from a raw
// body to a stored row.
package runs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/weftplane/weftplane-studio/internal/redaction"
	"github.com/weftplane/weftplane-studio/internal/store"
)

// ResultInput is one grader verdict to persist. Reason is grader prose —
// redacted here regardless of what the grader already did, because this
// is the last gate before the row lands.
type ResultInput struct {
	GraderID     string
	Attempt      int
	Score        float64
	Passed       bool
	Reason       string
	LatencyMS    int64
	InputTokens  int64
	OutputTokens int64
	CostMicros   int64
}

// MessageInput is one transcript message in the raw; it is only ever an
// in-memory value.
type MessageInput struct {
	Seq  int
	Role string
	Body string
}

// CaseOutcome is one case's graded slice: its results and, when the
// manifest says so, its transcript.
type CaseOutcome struct {
	CaseID     string
	DataClass  string
	Results    []ResultInput
	Transcript []MessageInput
}

// CaseRefused reports a case that could not be persisted redacted. The
// run continues; the case fails. Nothing for the case reached the store.
type CaseRefused struct {
	CaseID string
	Err    error
}

func (e *CaseRefused) Error() string {
	return fmt.Sprintf("case %q refused: %v", e.CaseID, e.Err)
}

func (e *CaseRefused) Unwrap() error { return e.Err }

// Persister persists case outcomes through the mandatory ruleset pass.
type Persister struct {
	backend       Backend
	transcriptCap int
}

// NewPersister wires a persister over the run backend; cap is the
// per-message transcript bound (0 applies none).
func NewPersister(backend Backend, transcriptCap int) *Persister {
	return &Persister{backend: backend, transcriptCap: transcriptCap}
}

// RecordCase persists one case: its result rows always (with reasons
// re-redacted) and its transcript only when the run's manifest says so.
// A redaction refusal — a ruleset this build does not carry, an unknown
// data class — refuses the whole case atomically: nothing is persisted.
func (p *Persister) RecordCase(ctx context.Context, workspaceID, runID string, c CaseOutcome) error {
	run, err := p.backend.GetRun(ctx, workspaceID, runID)
	if err != nil {
		return err
	}
	ruleset, storeTranscripts := manifestRedaction(run.Manifest)
	if !redaction.Carried(ruleset) {
		// A ruleset this build does not carry would stamp a redaction
		// pass that never ran; the case is refused, never persisted.
		return &CaseRefused{CaseID: c.CaseID, Err: redaction.ErrRulesetNotCarried}
	}

	params := store.CaseRecordParams{RunID: runID}
	for _, r := range c.Results {
		reason, _ := redaction.Redact(r.Reason)
		usage, err := json.Marshal(map[string]int64{
			"inputTokens": r.InputTokens, "outputTokens": r.OutputTokens,
		})
		if err != nil {
			return err
		}
		var cost *int64
		if r.CostMicros != 0 {
			v := r.CostMicros
			cost = &v
		}
		params.Results = append(params.Results, store.ResultInsert{
			CaseID: c.CaseID, GraderID: r.GraderID, Attempt: r.Attempt,
			Score: r.Score, Passed: r.Passed, Reason: reason, LatencyMS: r.LatencyMS,
			TokenUsage: usage, CostMicros: cost,
		})
	}

	if storeTranscripts {
		for _, m := range c.Transcript {
			body, charCount, truncated, err := redaction.Entry(ruleset, c.DataClass, m.Body, p.transcriptCap)
			if err != nil {
				// Refuse the case, not the run: nothing for this case
				// persists, and no raw body exists to leak anywhere.
				return &CaseRefused{CaseID: c.CaseID, Err: err}
			}
			params.Transcript = append(params.Transcript, store.TranscriptInsert{
				CaseID: c.CaseID, Seq: m.Seq, Role: m.Role, Body: body,
				CharCount: charCount, Truncated: truncated, Ruleset: ruleset,
			})
		}
	}
	return p.backend.RecordCase(ctx, params)
}

// manifestRedaction extracts the run's ruleset stamp and transcript
// opt-in from the stored verbatim manifest, applying the same defaults
// as submit.
func manifestRedaction(manifest []byte) (ruleset int, storeTranscripts bool) {
	ruleset, storeTranscripts = redaction.RulesetVersion, true
	var m struct {
		Redaction *struct {
			Ruleset          int   `json:"ruleset"`
			StoreTranscripts *bool `json:"storeTranscripts"`
		} `json:"redaction"`
	}
	if json.Unmarshal(manifest, &m) == nil && m.Redaction != nil {
		if m.Redaction.Ruleset != 0 {
			ruleset = m.Redaction.Ruleset
		}
		if m.Redaction.StoreTranscripts != nil {
			storeTranscripts = *m.Redaction.StoreTranscripts
		}
	}
	return ruleset, storeTranscripts
}

// ErrIsCaseRefused reports whether err is a case refusal (errors.As).
func ErrIsCaseRefused(err error) (*CaseRefused, bool) {
	var r *CaseRefused
	ok := errors.As(err, &r)
	return r, ok
}
