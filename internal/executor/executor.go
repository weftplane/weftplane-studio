package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/weftplane/weftplane-studio/internal/gateway"
	"github.com/weftplane/weftplane-studio/internal/grading"
	"github.com/weftplane/weftplane-studio/internal/runs"
	"github.com/weftplane/weftplane-studio/internal/sandbox"
	"github.com/weftplane/weftplane-studio/internal/store"
)

// LoopBackend is the store surface the driver needs: the route layer's
// Backend plus the executor-side writes and reads.
type LoopBackend interface {
	runs.Backend
	SetRunSandboxRef(ctx context.Context, workspaceID, runID, ref string) error
	SetRunIncomplete(ctx context.Context, workspaceID, runID string) error
	RevisionBodyByHash(ctx context.Context, workspaceID, hash string) ([]byte, error)
	ListLiveRuns(ctx context.Context, limit int) ([]store.RunRow, error)
	RecordEvent(ctx context.Context, requestID, actor, kind string, payload map[string]any) error
}

var _ LoopBackend = (*store.Store)(nil)

// LoopDeps carries the wired collaborators. Gateway, Core, and Eval are
// required; Judge nil means the llm-judge grader yields its honest
// not-configured verdict; Registry nil fails definition resolution
// closed when a candidate carries a referral. Durations zero to their
// defaults; TranscriptCap zero to the 16 KiB convention.
type LoopDeps struct {
	Backend LoopBackend
	Gateway *gateway.Client
	Core    SandboxCore
	Eval    EvalClient
	Judge   grading.JudgeClient
	// Registry resolves prompt referral pieces (§4.4 model-profile
	// and instructions referrals) to their descriptor bodies.
	Registry PromptArtifacts

	TranscriptCap    int
	SweepInterval    time.Duration
	PollInterval     time.Duration
	ProvisionTimeout time.Duration
	SandboxTTL       time.Duration
	SweepBatch       int

	Now func() time.Time
}

// Loop is the §5.2 run driver. Build once with New; drive runs with Run
// (single-run seam) or Start (sweep supervisor).
type Loop struct {
	deps      LoopDeps
	persister *runs.Persister
	now       func() time.Time

	mu       sync.Mutex
	inflight map[string]struct{}
}

// New validates deps and returns the driver.
func New(deps LoopDeps) (*Loop, error) {
	var missing []string
	if deps.Backend == nil {
		missing = append(missing, "backend")
	}
	if deps.Gateway == nil {
		missing = append(missing, "gateway")
	}
	if deps.Core == nil {
		missing = append(missing, "core")
	}
	if deps.Eval == nil {
		missing = append(missing, "eval")
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("executor: missing deps: %s", strings.Join(missing, ", "))
	}
	if deps.TranscriptCap <= 0 {
		deps.TranscriptCap = 16 << 10
	}
	if deps.SweepInterval <= 0 {
		deps.SweepInterval = 5 * time.Second
	}
	if deps.PollInterval <= 0 {
		deps.PollInterval = 2 * time.Second
	}
	if deps.ProvisionTimeout <= 0 {
		deps.ProvisionTimeout = 15 * time.Minute
	}
	if deps.SandboxTTL <= 0 {
		deps.SandboxTTL = 2 * time.Hour
	}
	if deps.SandboxTTL > sandbox.MaxTTL {
		deps.SandboxTTL = sandbox.MaxTTL
	}
	if deps.SweepBatch <= 0 {
		deps.SweepBatch = 32
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	return &Loop{
		deps:      deps,
		persister: runs.NewPersister(deps.Backend, deps.TranscriptCap),
		now:       now,
		inflight:  map[string]struct{}{},
	}, nil
}

// drive is the per-invocation state: budget-exhaustion observation and
// the teardown-once guard live for exactly one drive.
type drive struct {
	ws, id       string
	denied       atomic.Bool
	expired      atomic.Bool
	teardownOnce sync.Once
}

// Run drives one run to a terminal state. A run already being driven
// coalesces: the extra call returns nil without touching it. A driver
// error (storage, transport) aborts with the run still live — the sweep
// or a later Run call resumes from the row's status.
func (l *Loop) Run(ctx context.Context, workspaceID, runID string) error {
	if !l.tryClaim(runID) {
		return nil
	}
	defer l.release(runID)
	return l.driveRun(ctx, &drive{ws: workspaceID, id: runID})
}

// Start sweeps until ctx is done: claims live runs oldest-first and
// drives each in its own goroutine. It returns ctx.Err() on shutdown;
// interrupted runs stay live and resume on the next sweep.
func (l *Loop) Start(ctx context.Context) error {
	ticker := time.NewTicker(l.deps.SweepInterval)
	defer ticker.Stop()
	for {
		rows, err := l.deps.Backend.ListLiveRuns(ctx, l.deps.SweepBatch)
		if err == nil {
			for _, row := range rows {
				if !l.tryClaim(row.ID) {
					continue
				}
				go func(row store.RunRow) {
					defer l.release(row.ID)
					if err := l.driveRun(ctx, &drive{ws: row.WorkspaceID, id: row.ID}); err != nil && ctx.Err() == nil {
						// The sweep discards the drive error; a run that
						// keeps erroring would otherwise spin invisibly
						// between sweeps (each drive re-arms its provision
						// deadline). Ledger it so the events trail shows
						// the loop. Shutdown is not an error.
						l.ledger(ctx, &drive{ws: row.WorkspaceID, id: row.ID}, "run.drive.aborted", map[string]any{"error": err.Error()})
					}
				}(row)
			}
		} else if ctx.Err() != nil {
			return ctx.Err()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (l *Loop) tryClaim(runID string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.inflight[runID]; ok {
		return false
	}
	l.inflight[runID] = struct{}{}
	return true
}

func (l *Loop) release(runID string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.inflight, runID)
}

// driveRun re-reads and dispatches by status until the run is terminal.
// Each phase is idempotent, so a redrive from any live status resumes.
func (l *Loop) driveRun(ctx context.Context, st *drive) error {
	for {
		row, err := l.deps.Backend.GetRun(ctx, st.ws, st.id)
		if err != nil {
			return err
		}
		if runs.IsTerminal(row.Status) {
			return nil
		}
		switch row.Status {
		case runs.StatusQueued:
			if _, landed, err := l.advance(ctx, row, runs.StatusProvisioning, ""); err != nil {
				return err
			} else if !landed {
				continue
			}
		case runs.StatusProvisioning:
			if err := l.provision(ctx, st, row); err != nil {
				return err
			}
		case runs.StatusRunning:
			if err := l.evalPhase(ctx, st, row); err != nil {
				return err
			}
		case runs.StatusFinalizing:
			if err := l.finalize(ctx, st, row); err != nil {
				return err
			}
		default:
			return fmt.Errorf("executor: unknown run status %q", row.Status)
		}
	}
}

// advance attempts the CAS to `to` and answers with the fresh row and
// whether the move landed. A lost race is not an error — another writer
// (cancel, a sibling driver) moved first; the caller re-reads.
func (l *Loop) advance(ctx context.Context, row store.RunRow, to, modifier string) (store.RunRow, bool, error) {
	if modifier == "" {
		// The store's sentinel for "no failure modifier" is the literal
		// "none" — an empty string would read as an unclassified modifier
		// and refuse every non-failed CAS.
		modifier = store.FailureModifierNone
	}
	fresh, err := l.deps.Backend.TransitionRun(ctx, store.TransitionRunParams{
		WorkspaceID: row.WorkspaceID, RunID: row.ID,
		From: row.Status, To: to, FailureModifier: modifier, At: l.now(),
	})
	if err == nil {
		return fresh, true, nil
	}
	if errors.Is(err, store.ErrRunState) {
		fresh, gerr := l.deps.Backend.GetRun(ctx, row.WorkspaceID, row.ID)
		if gerr != nil {
			return row, false, gerr
		}
		return fresh, false, nil
	}
	return row, false, err
}

// land takes the run to its terminal state: teardown first (§5.2 step
// 8, before the CAS — a crash between them re-drives finalizing, and
// the Operator TTL is the backstop either way), then budget forget,
// then the transition. A lost race means cancel landed first; teardown
// and forget already served it.
func (l *Loop) land(ctx context.Context, st *drive, row store.RunRow, to, modifier, kind, detail string) error {
	l.teardown(ctx, st)
	l.deps.Gateway.ForgetBudget(st.id)
	if kind != "" {
		l.ledger(ctx, st, kind, map[string]any{"detail": detail})
	}
	_, _, err := l.advance(ctx, row, to, modifier)
	return err
}

// failRun lands a failed/expired terminal state with a ledgered reason.
func (l *Loop) failRun(ctx context.Context, st *drive, row store.RunRow, to, modifier, kind, detail string) error {
	return l.land(ctx, st, row, to, modifier, kind, detail)
}

// teardown requests the §5.6 no-orphan teardown exactly once per drive.
// Core answers an absent sandbox benignly; a failed request is ledgered
// and the Operator TTL backstop still bounds the sandbox.
func (l *Loop) teardown(ctx context.Context, st *drive) {
	st.teardownOnce.Do(func() {
		if err := l.deps.Core.RequestTeardown(ctx, st.ws, st.id); err != nil {
			l.ledger(ctx, st, "run.teardown.request_failed", map[string]any{"error": err.Error()})
		}
	})
}

// ledger appends one operational event; request_id carries the run id
// so run-scoped events correlate. Best-effort: a ledger failure never
// fails the phase.
func (l *Loop) ledger(ctx context.Context, st *drive, kind string, payload map[string]any) {
	if payload == nil {
		payload = map[string]any{}
	}
	payload["runId"] = st.id
	_ = l.deps.Backend.RecordEvent(ctx, st.id, "studio-executor", kind, payload)
}

// manifestOf unmarshals the stored manifest; submit validated it, so a
// decode failure here is a corrupt row and fails the run honest.
func manifestOf(row store.RunRow) (*runs.RunManifest, error) {
	var m runs.RunManifest
	if err := json.Unmarshal(row.Manifest, &m); err != nil {
		return nil, fmt.Errorf("executor: stored manifest undecodable: %w", err)
	}
	return &m, nil
}

// manifestBudget is the client's proposal from the manifest; the
// gateway clamps it against the deployment ceiling at registration.
func manifestBudget(m *runs.RunManifest) gateway.Budget {
	if m.Gateway == nil || m.Gateway.Budget == nil {
		return gateway.Budget{}
	}
	b := m.Gateway.Budget
	return gateway.Budget{TokenCap: b.TokenCap, CostCapMicros: b.CostCapMicros, Currency: b.Currency}
}

// manifestExecution applies the §4.5 defaults (concurrency 4,
// caseTimeout 120s, repeats 1) and caps repeats — the eval protocol's
// bounded-concurrency ceiling applies to attempt volume too.
func manifestExecution(m *runs.RunManifest) (concurrency, repeats int, caseTimeout time.Duration) {
	concurrency, repeats, caseTimeout = 4, 1, 120*time.Second
	if m.Execution == nil {
		return
	}
	if m.Execution.Concurrency >= 1 {
		concurrency = m.Execution.Concurrency
	}
	if m.Execution.Repeats >= 1 {
		repeats = m.Execution.Repeats
	}
	if repeats > maxRepeats {
		repeats = maxRepeats
	}
	if d, err := time.ParseDuration(m.Execution.CaseTimeout); err == nil && d > 0 {
		caseTimeout = d
	}
	return
}

// maxRepeats bounds the manifest's repeats knob per drive.
const maxRepeats = 16
