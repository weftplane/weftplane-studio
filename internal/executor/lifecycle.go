package executor

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/weftplane/weftplane-studio/internal/coreclient"
	"github.com/weftplane/weftplane-studio/internal/gateway"
	"github.com/weftplane/weftplane-studio/internal/runs"
	"github.com/weftplane/weftplane-studio/internal/sandbox"
	"github.com/weftplane/weftplane-studio/internal/store"
)

// backoffCap bounds the hold-and-retry sleep.
const backoffCap = 8 * time.Second

// defaultProject stamps spec.project on the composed CR. The field is
// informational (§4.9) and Core refuses an empty one; the run pipeline
// carries no project dimension yet (runs have no project_id — design
// §7.2 lists it, the implemented schema does not), so the driver names
// the stable default until that dimension exists.
const defaultProject = "default"

// provision drives a run through §5.2 steps 1-6: register the applied
// budget, exchange the run lease once, compose the namespace document,
// submit through Core, and poll conditions until Ready — then moves the
// run to running. While the Core sandbox route (OQ-studio-03) is absent
// the run holds in provisioning on an exponential backoff until the
// provision deadline, with the dependency ledgered on expiry: the
// sandbox is a hard dependency, and the failure says so honestly.
func (l *Loop) provision(ctx context.Context, st *drive, row store.RunRow) error {
	m, err := manifestOf(row)
	if err != nil {
		return l.failRun(ctx, st, row, runs.StatusFailed, "", "run.failed.manifest_undecodable", err.Error())
	}

	// §5.2 step 1: the applied budget. The gateway is the single clamp
	// authority — the response's applied caps are recorded under the run
	// id and stamp the SandboxRun CR (§5.5); the judge lease draws from
	// the same server-side record.
	applied, err := l.deps.Gateway.RegisterBudget(ctx, st.id, manifestBudget(m))
	if err != nil {
		if errors.Is(err, gateway.ErrBudgetAbsent) {
			return l.failRun(ctx, st, row, runs.StatusFailed, "", "run.failed.budget_absent",
				"manifest budget is non-positive against the workspace ceiling")
		}
		if errors.Is(err, gateway.ErrRegisterRefused) {
			return l.failRun(ctx, st, row, runs.StatusFailed, "", "run.failed.budget_register", err.Error())
		}
		return err
	}

	deadline := l.now().Add(l.deps.ProvisionTimeout)
	backoff := l.deps.PollInterval
	if backoff <= 0 {
		backoff = time.Millisecond
	}
	submitted := false
	for {
		if done, err := l.observeCancel(ctx, st); done || err != nil {
			return err
		}

		// §5.2 step 2: the run lease — exactly one exchange per drive
		// (the client cache holds it; OQ-studio-04 renewal semantics are
		// upstream-unresolved, so the injected token is the snapshot).
		lease, leaseErr := l.deps.Gateway.ExchangeRunLease(ctx, st.id, row.WorkspaceID)
		if leaseErr != nil {
			if !retryable(leaseErr) && !errors.Is(leaseErr, gateway.ErrUnavailable) {
				return l.failRun(ctx, st, row, runs.StatusFailed, "", "run.failed.lease_exchange", leaseErr.Error())
			}
			lease = gateway.Lease{}
		}

		if !submitted && leaseErr == nil {
			done, err := l.submitOnce(ctx, st, row, m, lease, applied)
			switch {
			case err == nil:
				submitted = done
			case errors.Is(err, ErrSandboxExists):
				// Redrive: the original submission survived the crash —
				// go straight to condition polling.
				submitted = true
			case errors.As(err, new(*driverError)):
				return err // infrastructure down: abort the drive, stay live
			case retryable(err) || errors.Is(err, gateway.ErrUnavailable):
				// hold and retry below
			default:
				return l.failRun(ctx, st, row, runs.StatusFailed, "", "run.failed.provision", err.Error())
			}
		}

		if submitted {
			conds, err := l.deps.Core.SandboxRunConditions(ctx, row.WorkspaceID, st.id)
			switch {
			case err == nil:
				if conds.Ready {
					if _, landed, aerr := l.advance(ctx, row, runs.StatusRunning, ""); aerr != nil {
						return aerr
					} else if !landed {
						return nil // moved under us; re-read
					}
					return nil
				}
				if conds.TeardownComplete {
					return l.failRun(ctx, st, row, runs.StatusFailed, "",
						"run.failed.sandbox_gone", "sandbox torn down before Ready")
				}
			case errors.Is(err, ErrSandboxGone):
				return l.failRun(ctx, st, row, runs.StatusFailed, "",
					"run.failed.sandbox_gone", "SandboxRun absent while provisioning")
			case retryable(err):
				// hold: route absent or Core unavailable
			default:
				return l.failRun(ctx, st, row, runs.StatusFailed, "", "run.failed.provision", err.Error())
			}
		}

		if !l.now().Before(deadline) {
			return l.failRun(ctx, st, row, runs.StatusFailed, "", "run.failed.provision_deadline",
				"provisioning deadline exceeded; core sandbox route (OQ-studio-03) or gateway unavailable")
		}
		if sleepErr := sleepCtx(ctx, backoff); sleepErr != nil {
			return sleepErr
		}
		if backoff < backoffCap {
			backoff *= 2
			if backoff > backoffCap {
				backoff = backoffCap
			}
		}
	}
}

// submitOnce resolves the definition, composes the §5.7 document,
// records the sandbox ref, and submits with the lease token. It answers
// done=true once Core accepted the submission. spec.definitionDigest
// pins the CONCRETE resolved definition (sha256 over the canonical flat
// spec); the candidate ref (draft revision hash or release digest) rides
// the weftplane.release.digest annotation for C9 (D-studio-11).
func (l *Loop) submitOnce(
	ctx context.Context, st *drive, row store.RunRow, m *runs.RunManifest,
	lease gateway.Lease, applied gateway.Budget,
) (bool, error) {
	def, digest, err := l.resolveDefinition(ctx, st, row, m)
	if err != nil {
		return false, err
	}
	doc, err := sandbox.ComposeDocument(sandbox.Input{
		RunID:            st.id,
		Workspace:        row.WorkspaceID,
		Project:          defaultProject,
		DefinitionDigest: digest,
		Definition:       def,
		ReleaseDigest:    m.Candidate.Ref(),
		TTL:              l.deps.SandboxTTL,
		Resources:        sandbox.DefaultResources(),
		TelemetryIngest:  true,
		RedactionRuleset: m.Redaction.RulesetOrDefault(),
		Budget:           sandboxBudget(applied),
	})
	if err != nil {
		return false, &fatalProvision{err}
	}
	if err := l.deps.Backend.SetRunSandboxRef(ctx, row.WorkspaceID, st.id, sandboxNamespace(st.id)); err != nil {
		if errors.Is(err, store.ErrRunState) {
			return true, nil // terminal moved under us; the drive re-reads
		}
		return false, &driverError{err}
	}
	if err := l.deps.Core.SubmitSandboxRun(ctx, row.WorkspaceID, SubmitRequest{
		CRDocument: doc,
		LeaseToken: lease.Token,
	}); err != nil {
		return false, err
	}
	return true, nil
}

// sandboxNamespace is the namespace name for the run; the call cannot
// fail for a UUID-shaped run id, and a malformed one fails compose
// right after — ignore the error and let compose be the gate.
func sandboxNamespace(runID string) string {
	name, _ := sandbox.NamespaceName(runID)
	return name
}

// sandboxBudget converts the gateway's applied budget to the CR's
// spec.budget shape. A zero value converts to zero and the composer
// omits the field — the backward-compatible default when no applied
// value is available.
func sandboxBudget(applied gateway.Budget) sandbox.Budget {
	return sandbox.Budget{TokenCap: applied.TokenCap, CostCapMicros: applied.CostCapMicros}
}

// driverError marks an infrastructure failure (storage down, transport
// refused): the drive aborts with the run still live rather than
// failing the run honest — a later drive resumes.
type driverError struct{ err error }

func (e *driverError) Error() string { return e.err.Error() }
func (e *driverError) Unwrap() error { return e.err }

// resolveDefinition fetches the §4.4 candidate body — a draft revision
// from the store by content hash, a release digest through Core — and
// resolves it to the concrete flat spec (ruling (a)): the envelope
// becomes a self-contained definition with the concrete model, the
// digest is taken over the canonical resolved bytes. A missing piece or
// an unresolvable referral is fatalProvision (the run fails honest); a
// registry unavailability is a driverError (the drive aborts, a later
// one resumes).
func (l *Loop) resolveDefinition(ctx context.Context, st *drive, row store.RunRow, m *runs.RunManifest) ([]byte, string, error) {
	var body []byte
	if m.Candidate.DraftRevision != "" {
		b, err := l.deps.Backend.RevisionBodyByHash(ctx, row.WorkspaceID, m.Candidate.DraftRevision)
		switch {
		case err == nil:
			body = b
		case errors.Is(err, store.ErrRevisionNotFound):
			return nil, "", &fatalProvision{fmt.Errorf("candidate revision %s not found", m.Candidate.DraftRevision)}
		default:
			return nil, "", &driverError{err} // storage failure: abort the drive, stay live
		}
	} else {
		b, err := l.deps.Core.DefinitionByDigest(ctx, row.WorkspaceID, m.Candidate.ReleaseDigest)
		if err != nil {
			return nil, "", err
		}
		body = b
	}
	mm, err := parseManifestModelProfile(m.ModelProfile)
	if err != nil {
		return nil, "", &fatalProvision{err}
	}
	flat, digest, err := resolveCandidate(ctx, l.deps.Registry, row.WorkspaceID, mm, body)
	if err != nil {
		if errors.Is(err, coreclient.ErrUnavailable) {
			return nil, "", &driverError{err} // registry down: resume later
		}
		return nil, "", &fatalProvision{err}
	}
	return flat, digest, nil
}

// fatalProvision marks a provisioning error that is the run's fault
// (not the infrastructure's): fail honest instead of retrying.
type fatalProvision struct{ err error }

func (e *fatalProvision) Error() string { return e.err.Error() }
func (e *fatalProvision) Unwrap() error { return e.err }

// finalize decides the terminal state (§5.2 steps 7-8): a sandbox that
// expired under a live run lands expired; otherwise a budget that closed
// before every case recorded marks the run incomplete and lands it failed
// with the budget-exhausted modifier (§4.8 — partial results ride the
// run); a complete run lands succeeded. Teardown and the budget forget
// happen in land, after which the CAS fires.
func (l *Loop) finalize(ctx context.Context, st *drive, row store.RunRow) error {
	gone, err := l.sandboxGone(ctx, row)
	if err != nil {
		return err
	}
	if gone || st.expired.Load() {
		return l.expireRun(ctx, st, row, "sandbox expired before the run finalized")
	}
	if st.denied.Load() {
		if err := l.deps.Backend.SetRunIncomplete(ctx, row.WorkspaceID, st.id); err != nil && !errors.Is(err, store.ErrRunState) {
			return &driverError{err}
		}
		return l.failRun(ctx, st, row, runs.StatusFailed, runs.FailureModifierBudget,
			"run.failed.budget_exhausted", "budget closed before all cases recorded; partial results kept")
	}
	return l.land(ctx, st, row, runs.StatusSucceeded, "", "run.succeeded", "")
}

// sandboxGone reports whether the SandboxRun vanished or completed
// teardown while the run was live — the Operator TTL fire runs while
// Studio still holds running/finalizing, and a still-live run settles
// expired instead of fabricating success or failure.
func (l *Loop) sandboxGone(ctx context.Context, row store.RunRow) (bool, error) {
	conds, err := l.deps.Core.SandboxRunConditions(ctx, row.WorkspaceID, row.ID)
	switch {
	case err == nil:
		return conds.TeardownComplete, nil
	case errors.Is(err, ErrSandboxGone), errors.Is(err, ErrSandboxPending):
		return true, nil
	case retryable(err):
		return false, nil
	default:
		return false, &driverError{err}
	}
}

// expireRun lands the expired terminal state: teardown, budget forget,
// ledger, CAS. Valid from running and finalizing.
func (l *Loop) expireRun(ctx context.Context, st *drive, row store.RunRow, detail string) error {
	st.expired.Store(true)
	return l.land(ctx, st, row, runs.StatusExpired, "", "run.expired.sandbox_gone", detail)
}

// observeCancel re-reads the run row; a cancelled run settles (teardown
// already requested, budget forgotten) and reports done. Cancel is
// honored from any live state (§5.2).
func (l *Loop) observeCancel(ctx context.Context, st *drive) (bool, error) {
	row, err := l.deps.Backend.GetRun(ctx, st.ws, st.id)
	if err != nil {
		return false, err
	}
	if row.Status != runs.StatusCancelled {
		return false, nil
	}
	l.teardown(ctx, st)
	l.deps.Gateway.ForgetBudget(st.id)
	return true, nil
}

// sleepCtx sleeps or reports the context's reason for waking early.
func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		d = time.Millisecond
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
