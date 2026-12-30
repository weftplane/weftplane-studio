package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/weftplane/weftplane-studio/internal/evalsets"
	"github.com/weftplane/weftplane-studio/internal/gateway"
	"github.com/weftplane/weftplane-studio/internal/grading"
	"github.com/weftplane/weftplane-studio/internal/runs"
	"github.com/weftplane/weftplane-studio/internal/store"
)

// evalPhase drives §4.5 over the cited eval-set version: fresh session
// per case attempt, bounded concurrency, all manifest graders per
// attempt, transcripts from attempt 1 through the Persister. Budget
// exhaustion stops new attempts but keeps recorded results (§4.8) —
// finalize lands the modifier. A cancel observed mid-phase lets
// in-flight attempts finish (caseTimeout bounds them) and settles.
func (l *Loop) evalPhase(ctx context.Context, st *drive, row store.RunRow) error {
	m, err := manifestOf(row)
	if err != nil {
		return l.failRun(ctx, st, row, runs.StatusFailed, "", "run.failed.manifest_undecodable", err.Error())
	}

	ver, err := l.deps.Backend.EvalSetVersion(ctx, row.WorkspaceID, m.EvalSet.ID, m.EvalSet.Version)
	if err != nil {
		if errors.Is(err, store.ErrEvalSetNotFound) {
			return l.failRun(ctx, st, row, runs.StatusFailed, "", "run.failed.evalset_missing",
				fmt.Sprintf("cited eval-set version %s@%d unavailable", m.EvalSet.ID, m.EvalSet.Version))
		}
		return &driverError{err}
	}
	if ver.Status != "published" {
		return l.failRun(ctx, st, row, runs.StatusFailed, "", "run.failed.evalset_unpublished",
			"cited eval-set version is not published")
	}
	var set evalsets.EvalSetInput
	if err := json.Unmarshal(ver.Body, &set); err != nil {
		return l.failRun(ctx, st, row, runs.StatusFailed, "", "run.failed.evalset_undecodable", err.Error())
	}

	concurrency, repeats, caseTimeout := manifestExecution(m)
	recorded, err := l.recordedPairs(ctx, st.id)
	if err != nil {
		return err
	}
	ruleset := m.Redaction.RulesetOrDefault()
	storeTranscripts := m.Redaction.StoreTranscriptsOrDefault()
	reg := grading.Register(&judgeWatch{inner: l.deps.Judge, denied: &st.denied})

	type unit struct {
		ec      evalsets.EvalCase
		caseID  string
		attempt int
	}
	units := make(chan unit)
	var wg sync.WaitGroup
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for u := range units {
				l.runAttempt(ctx, st, row, m, reg, u.caseID, u.ec, u.attempt, caseTimeout, ruleset, storeTranscripts)
			}
		}()
	}

	var feedErr error
feeding:
	for ci := range set.Cases {
		ec := set.Cases[ci]
		caseID := ""
		if ec.CaseID != nil {
			caseID = *ec.CaseID
		}
		for attempt := 1; attempt <= repeats; attempt++ {
			if recorded[caseID+"|"+strconv.Itoa(attempt)] {
				continue // resume: already recorded, skip honest
			}
			if st.denied.Load() {
				break feeding
			}
			if done, err := l.observeCancel(ctx, st); done || err != nil {
				if err != nil {
					feedErr = err
				}
				break feeding
			}
			if gone, err := l.sandboxGone(ctx, row); err != nil {
				feedErr = err
				break feeding
			} else if gone {
				st.expired.Store(true)
				break feeding
			}
			select {
			case units <- unit{ec: ec, caseID: caseID, attempt: attempt}:
			case <-ctx.Done():
				break feeding
			}
		}
	}
	close(units)
	wg.Wait()
	if feedErr != nil {
		return feedErr
	}

	row2, err := l.deps.Backend.GetRun(ctx, st.ws, st.id)
	if err != nil {
		return err
	}
	if row2.Status == runs.StatusCancelled {
		l.teardown(ctx, st)
		l.deps.Gateway.ForgetBudget(st.id)
		return nil
	}
	if st.expired.Load() {
		return l.expireRun(ctx, st, row2, "sandbox expired during evaluation")
	}
	if gone, err := l.sandboxGone(ctx, row2); err != nil {
		return err
	} else if gone {
		return l.expireRun(ctx, st, row2, "sandbox expired during evaluation")
	}
	_, _, err = l.advance(ctx, row2, runs.StatusFinalizing, "")
	return err
}

// runAttempt is one (case, attempt): a fresh session over the adapter
// seam under the case deadline and the judge scope, all manifest
// graders, then the persist through the redaction-gated Persister. A
// session that produced no output leaves no rows — an absent attempt
// is honestly absent from comparison, never a fabricated zero.
func (l *Loop) runAttempt(
	ctx context.Context, st *drive, row store.RunRow, m *runs.RunManifest,
	reg *grading.Registry, caseID string, ec evalsets.EvalCase,
	attempt int, caseTimeout time.Duration, ruleset int, storeTranscripts bool,
) {
	attemptCtx, cancel := context.WithTimeout(ctx, caseTimeout)
	// §5.5: the judge draws its lease under this scope; the gateway
	// fails honest with ErrNoJudgeScope without it.
	attemptCtx = gateway.WithJudgeScope(attemptCtx, row.WorkspaceID, st.id)
	defer cancel()

	res, err := l.deps.Eval.Execute(attemptCtx, EvalRequest{
		RunID: st.id, WorkspaceID: row.WorkspaceID,
		CaseID: caseID, Attempt: attempt, Inputs: gradingInputs(ec),
	})
	if err != nil {
		if isBudgetDenied(err) {
			st.denied.Store(true)
		}
		l.ledger(ctx, st, "run.case.attempt_lost", map[string]any{
			"caseId": caseID, "attempt": attempt, "error": err.Error(),
		})
		return
	}

	gcase := toGradingCase(caseID, ec)
	gattempt := grading.Attempt{FinalOutput: res.FinalOutput, ToolCalls: res.ToolCalls}
	var results []runs.ResultInput
	for _, gid := range m.Graders {
		v, gerr := reg.Grade(attemptCtx, gid, gcase, gattempt, ruleset)
		if gerr != nil {
			l.ledger(ctx, st, "run.case.grader_error", map[string]any{
				"caseId": caseID, "graderId": gid, "error": gerr.Error(),
			})
			continue
		}
		results = append(results, runs.ResultInput{
			GraderID: gid, Attempt: attempt, Score: v.Score, Passed: v.Passed,
			Reason: v.Reason, LatencyMS: v.LatencyMS,
			InputTokens: v.TokenUsage.InputTokens, OutputTokens: v.TokenUsage.OutputTokens,
			CostMicros: v.CostMicros,
		})
	}
	if len(results) == 0 {
		return
	}

	outcome := runs.CaseOutcome{CaseID: caseID, DataClass: ec.DataClass, Results: results}
	if attempt == 1 && storeTranscripts {
		outcome.Transcript = transcriptInputs(ec, res)
	}
	// Persist on the drive context: redaction and the insert are not
	// the session's work and outlive its deadline.
	if err := l.persister.RecordCase(ctx, row.WorkspaceID, st.id, outcome); err != nil {
		var refused *runs.CaseRefused
		if errors.As(err, &refused) {
			l.ledger(ctx, st, "run.case.refused", map[string]any{
				"caseId": caseID, "error": refused.Err.Error(),
			})
			return
		}
		// Storage failure mid-persist: the case is atomic, so nothing
		// landed — a redrive retries the pair honestly.
		l.ledger(ctx, st, "run.case.persist_failed", map[string]any{
			"caseId": caseID, "error": err.Error(),
		})
	}
}

// judgeWatch observes gateway budget denials through the judge path.
// grading maps judge errors to failed verdicts, so without the watch a
// denial would be invisible and the budget-exhausted modifier would
// never land (§4.8).
type judgeWatch struct {
	inner  grading.JudgeClient
	denied *atomic.Bool
}

func (w *judgeWatch) Judge(ctx context.Context, req grading.JudgeRequest) (grading.JudgeVerdict, error) {
	if w.inner == nil {
		return grading.JudgeVerdict{}, grading.ErrJudgeNotConfigured
	}
	v, err := w.inner.Judge(ctx, req)
	if err != nil && isBudgetDenied(err) {
		w.denied.Store(true)
	}
	return v, err
}

// gradingInputs maps the stored case's inputs to the grading shape.
func gradingInputs(ec evalsets.EvalCase) []grading.CaseInput {
	out := make([]grading.CaseInput, 0, len(ec.Inputs))
	for _, in := range ec.Inputs {
		ci := grading.CaseInput{}
		if in.Role != nil {
			ci.Role = *in.Role
		}
		if in.Content != nil {
			ci.Content = *in.Content
		}
		out = append(out, ci)
	}
	return out
}

// toGradingCase builds the grading view of a stored case.
func toGradingCase(caseID string, ec evalsets.EvalCase) grading.Case {
	c := grading.Case{CaseID: caseID, DataClass: ec.DataClass, Inputs: gradingInputs(ec)}
	if ec.Expected == nil {
		return c
	}
	c.Expected.ReferenceAnswer = ec.Expected.ReferenceAnswer
	for _, a := range ec.Expected.Assertions {
		c.Expected.Assertions = append(c.Expected.Assertions, grading.Assertion{GraderID: a.GraderID, Config: a.Config})
	}
	return c
}

// transcriptInputs is the stored transcript for an attempt: the case
// inputs plus the session's final output. Bodies pass through raw
// here — they exist only in memory until the Persister's redaction
// gate; there is no path from them to a stored row unredacted.
func transcriptInputs(ec evalsets.EvalCase, res EvalResult) []runs.MessageInput {
	out := make([]runs.MessageInput, 0, len(ec.Inputs)+1)
	seq := 0
	for _, in := range ec.Inputs {
		role, body := "", ""
		if in.Role != nil {
			role = *in.Role
		}
		if in.Content != nil {
			body = *in.Content
		}
		out = append(out, runs.MessageInput{Seq: seq, Role: role, Body: body})
		seq++
	}
	out = append(out, runs.MessageInput{Seq: seq, Role: "assistant", Body: res.FinalOutput})
	return out
}

// recordedPairs is the (caseId, attempt) resume set.
func (l *Loop) recordedPairs(ctx context.Context, runID string) (map[string]bool, error) {
	rows, err := l.deps.Backend.AllRunResults(ctx, runID)
	if err != nil {
		return nil, &driverError{err}
	}
	out := make(map[string]bool, len(rows))
	for _, r := range rows {
		out[r.CaseID+"|"+strconv.Itoa(r.Attempt)] = true
	}
	return out, nil
}
