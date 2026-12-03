package executor

import (
	"context"
	"errors"
	"strings"

	"github.com/weftplane/weftplane-studio/internal/coreclient"
	"github.com/weftplane/weftplane-studio/internal/grading"
)

// Executor errors.
var (
	// ErrSandboxRouteAbsent reports the Core sandbox route (OQ-studio-03)
	// not being deployed: the run holds in provisioning and backs off
	// instead of failing, until the provision deadline passes.
	ErrSandboxRouteAbsent = errors.New("executor: core sandbox route absent")

	// ErrSandboxPending reports the conditions read finding no SandboxRun
	// yet (the wire's 404 until the CR exists — normal immediately after
	// submission and on any redrive): the run holds and backs off, same
	// as an absent route.
	ErrSandboxPending = errors.New("executor: sandbox pending")

	// ErrSandboxExists reports the submit hitting the wire's 409 on a
	// duplicate live name: the CR is already registered for this run —
	// benign on a redrive, where the original submission survived.
	ErrSandboxExists = errors.New("executor: sandbox already exists")

	// ErrSandboxGone reports the SandboxRun disappearing while the run is
	// live — the §5.6 TTL expired under it. From running/finalizing the
	// run lands expired; from provisioning it is an honest failure.
	ErrSandboxGone = errors.New("executor: sandbox gone")

	// ErrBudgetDenied reports the gateway refusing an infer for budget
	// (§4.3): the run's applied budget is exhausted. Adapters surface it
	// by wrapping this or by echoing the gateway's stable "budget denied"
	// wording.
	ErrBudgetDenied = errors.New("executor: budget denied")

	// ErrDefinitionUnresolvable reports a §4.4 candidate definition the
	// driver cannot turn into a self-contained concrete spec: a missing
	// referral piece, a manifest/base model-profile conflict, or no
	// registry client wired. Fatal for the run — never a silent drop
	// and never a submission with an unresolved referral.
	ErrDefinitionUnresolvable = errors.New("executor: definition unresolvable")
)

// PromptArtifacts resolves prompt referral pieces to their descriptor
// bodies (identity + model hints). The coreclient implements it over
// Core's C1 resolve/detail proxies (D-13: never the registry, never
// OCI); nil means referral resolution fails closed.
type PromptArtifacts interface {
	FetchPromptArtifact(ctx context.Context, workspaceID, name, digest string) (coreclient.PromptArtifact, error)
}

// SandboxCore is the Core-mediated sandbox surface (D-13: every CR
// operation rides Core; the studio never speaks to the Kubernetes
// API). The wire contract (OQ-studio-03, lead-ratified):
//
//	POST /v1/sandboxes
//	    body {"sandbox": <Compose-emitted CR>, "leaseToken": string};
//	    201 {name, namespace}; 409 problem on a duplicate live name;
//	    Idempotency-Key per C1 (key on the run id so a redrive replays)
//	GET /v1/sandboxes/{name}
//	    200 {name, namespace, conditions, provisionedAt, expiresAt};
//	    404 problem UNTIL the CR exists — ErrSandboxPending, the
//	    provisioning backoff keys on it
//	POST /v1/sandboxes/{name}/teardown
//	    202, idempotent (a repeat is another 202)
//
// Implementations derive the CR name and the lease Secret name from
// the run id (sandbox.CRName, sandbox.LeaseSecretName) and write the
// lease Secret plus the CR via Core's service account. Until the route
// exists, implementations return ErrSandboxRouteAbsent and runs hold
// in provisioning with the dependency ledgered.
type SandboxCore interface {
	// SubmitSandboxRun registers the composed SandboxRun document and
	// carries the run lease token in the body (§5.2 steps 3-4, §5.1:
	// the lease is injected by studio at submission; Core writes the
	// Secret). ErrSandboxExists on the duplicate-live-name 409 — the
	// driver proceeds to polling, not a failure.
	SubmitSandboxRun(ctx context.Context, workspaceID string, req SubmitRequest) error

	// SandboxRunConditions returns the CR's observed conditions.
	// ErrSandboxPending on the pre-creation 404.
	SandboxRunConditions(ctx context.Context, workspaceID, runID string) (Conditions, error)

	// RequestTeardown asks for the §5.6 no-orphan teardown (namespace
	// garbage-collected, lease revoked). Idempotent: an absent sandbox
	// is a 202 too.
	RequestTeardown(ctx context.Context, workspaceID, runID string) error

	// DefinitionByDigest fetches a composition by content digest (§4.4
	// release-digest candidate). A digest nothing holds is an ordinary
	// error — the run fails honest; ErrSandboxRouteAbsent means the
	// route itself is missing and the run keeps backing off.
	DefinitionByDigest(ctx context.Context, workspaceID, digest string) ([]byte, error)
}

// SubmitRequest is one sandbox submission: the canonical document plus
// the run lease token to inject. Core writes the lease Secret.
type SubmitRequest struct {
	CRDocument []byte
	LeaseToken string
}

// Conditions is the SandboxRun status subset the driver polls.
type Conditions struct {
	Provisioned      bool
	Ready            bool
	TeardownComplete bool
}

// EvalClient is the OQ-studio-02 adapter contract: one Execute is one
// fresh session against the candidate's in-sandbox eval endpoint — the
// one sanctioned ingress (D-studio-06). The adapter sends Inputs over a
// new session and returns the final output and usage within the caller's
// deadline.
type EvalClient interface {
	Execute(ctx context.Context, req EvalRequest) (EvalResult, error)
}

// EvalRequest is one case attempt.
type EvalRequest struct {
	RunID       string
	WorkspaceID string
	CaseID      string
	Attempt     int
	Inputs      []grading.CaseInput
}

// EvalResult is one session's outcome (§4.5).
type EvalResult struct {
	FinalOutput  string
	ToolCalls    []grading.ToolCall
	InputTokens  int64
	OutputTokens int64
}

// retryable reports errors the driver backs off on and retries rather
// than failing the run: the absent Core route, the not-yet-created
// SandboxRun, and Core-side unavailability (transport failures, 5xx).
func retryable(err error) bool {
	return errors.Is(err, ErrSandboxRouteAbsent) ||
		errors.Is(err, ErrSandboxPending) ||
		errors.Is(err, coreclient.ErrUnavailable)
}

// isBudgetDenied reports a gateway budget refusal. The gateway's infer
// path words its 402/429 failures "gateway: infer budget denied"; that
// wording is stable in-repo, so match it as well as the sentinel — a
// denial must stay observable through adapters that wrap the gateway
// error text.
func isBudgetDenied(err error) bool {
	return errors.Is(err, ErrBudgetDenied) ||
		(err != nil && strings.Contains(err.Error(), "budget denied"))
}
