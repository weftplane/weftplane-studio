package executor

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/weftplane/weftplane-studio/internal/coreclient"
	"github.com/weftplane/weftplane-studio/internal/sandbox"
)

// DefinitionSource resolves a §4.4 candidate body by its content digest.
// *store.Store satisfies it: the release digest is the composed
// revision's sha256 content address, and the store is content-addressed
// over exactly those bytes — publish freezes the draft at its revision
// hash, so a released candidate resolves through the same lookup as a
// draft. A digest nothing holds is store.ErrRevisionNotFound, the
// ordinary the-run-fails-honest error of the seam contract.
type DefinitionSource interface {
	RevisionBodyByHash(ctx context.Context, workspaceID, hash string) ([]byte, error)
}

// CoreSandbox is the real SandboxCore: the Core-mediated sandbox surface
// over the shared C1 transport (OQ-studio-03 wire). The run id is
// derived from the composed CR's name (sbx-<runId>) — the same
// derivation sandbox.CRName performs — and keys the submit's
// Idempotency-Key so a redrive replays per C1.
type CoreSandbox struct {
	// Client is the sa/studio-authenticated Core C1 client.
	Client *coreclient.Client
	// Definitions resolves release-digest candidates.
	Definitions DefinitionSource
}

var _ SandboxCore = (*CoreSandbox)(nil)

// SubmitSandboxRun registers the CR through Core: the lease token rides
// the body (never the CR), the run id keys idempotency, and the
// duplicate-live-name 409 is the seam's ErrSandboxExists. A 404 from an
// answer that is not a Core problem is the route itself missing
// (OQ-studio-03) — ErrSandboxRouteAbsent; a problem-typed 404 is Core
// refusing (unknown workspace) and fails the run honest.
func (c *CoreSandbox) SubmitSandboxRun(ctx context.Context, _ string, req SubmitRequest) error {
	runID, err := runIDOfDocument(req.CRDocument)
	if err != nil {
		return err
	}
	body, err := json.Marshal(struct {
		Sandbox    json.RawMessage `json:"sandbox"`
		LeaseToken string          `json:"leaseToken"`
	}{Sandbox: json.RawMessage(req.CRDocument), LeaseToken: req.LeaseToken})
	if err != nil {
		return fmt.Errorf("executor: submit encode: %w", err)
	}
	ctx = coreclient.WithRequestID(ctx, runID)
	status, respBody, err := c.Client.Post(ctx, "/v1/sandboxes", body,
		map[string]string{"Idempotency-Key": runID})
	if err != nil {
		return err
	}
	switch {
	case status == http.StatusCreated:
		return nil
	case status == http.StatusConflict:
		return fmt.Errorf("%w: %s", ErrSandboxExists, coreclient.TruncateProblem(respBody))
	case status == http.StatusNotFound && !coreclient.IsProblemBody(respBody):
		return fmt.Errorf("%w: submit", ErrSandboxRouteAbsent)
	case status >= 500:
		return fmt.Errorf("%w: submit status %d", coreclient.ErrUnavailable, status)
	default:
		return fmt.Errorf("executor: submit status %d: %s", status, coreclient.TruncateProblem(respBody))
	}
}

// SandboxRunConditions polls the CR's observed conditions. The
// pre-creation 404 is ErrSandboxPending (the provisioning backoff keys
// on it); a non-problem 404 is the route itself missing.
func (c *CoreSandbox) SandboxRunConditions(ctx context.Context, _ string, runID string) (Conditions, error) {
	name, err := sandbox.CRName(runID)
	if err != nil {
		return Conditions{}, err
	}
	status, respBody, err := c.Client.Get(ctx, "/v1/sandboxes/"+name, nil)
	if err != nil {
		return Conditions{}, err
	}
	switch {
	case status == http.StatusOK:
		var doc struct {
			Conditions []struct {
				Type   string `json:"type"`
				Status string `json:"status"`
			} `json:"conditions"`
		}
		if err := json.Unmarshal(respBody, &doc); err != nil {
			return Conditions{}, fmt.Errorf("executor: conditions decode: %w", err)
		}
		var out Conditions
		for _, cond := range doc.Conditions {
			if cond.Status != conditionStatusTrue {
				continue
			}
			switch cond.Type {
			case sandboxConditionProvisioned:
				out.Provisioned = true
			case sandboxConditionReady:
				out.Ready = true
			case sandboxConditionTeardownComplete:
				out.TeardownComplete = true
			}
		}
		return out, nil
	case status == http.StatusNotFound && coreclient.IsProblemBody(respBody):
		return Conditions{}, ErrSandboxPending
	case status == http.StatusNotFound:
		return Conditions{}, fmt.Errorf("%w: conditions", ErrSandboxRouteAbsent)
	case status >= 500:
		return Conditions{}, fmt.Errorf("%w: conditions status %d", coreclient.ErrUnavailable, status)
	default:
		return Conditions{}, fmt.Errorf("executor: conditions status %d: %s", status, coreclient.TruncateProblem(respBody))
	}
}

// RequestTeardown asks for the §5.6 teardown. The wire is idempotent —
// an absent sandbox is a 202 — so only transport failures and refusals
// surface; both are ledgered by the driver, never fatal.
func (c *CoreSandbox) RequestTeardown(ctx context.Context, _ string, runID string) error {
	name, err := sandbox.CRName(runID)
	if err != nil {
		return err
	}
	ctx = coreclient.WithRequestID(ctx, runID)
	status, respBody, err := c.Client.Post(ctx, "/v1/sandboxes/"+name+"/teardown", nil, nil)
	if err != nil {
		return err
	}
	switch {
	case status == http.StatusAccepted:
		return nil
	case status == http.StatusNotFound && coreclient.IsProblemBody(respBody):
		// Name-shaped but refused: absent is a 202 on the ratified wire,
		// so this is Core refusing the call — ledgered upstream, and a
		// teardown that did not happen must not read as success.
		return fmt.Errorf("executor: teardown status %d: %s", status, coreclient.TruncateProblem(respBody))
	case status == http.StatusNotFound:
		return fmt.Errorf("%w: teardown", ErrSandboxRouteAbsent)
	case status >= 500:
		return fmt.Errorf("%w: teardown status %d", coreclient.ErrUnavailable, status)
	default:
		return fmt.Errorf("executor: teardown status %d: %s", status, coreclient.TruncateProblem(respBody))
	}
}

// DefinitionByDigest resolves the release-digest candidate through the
// content-addressed revision source.
func (c *CoreSandbox) DefinitionByDigest(ctx context.Context, workspaceID, digest string) ([]byte, error) {
	return c.Definitions.RevisionBodyByHash(ctx, workspaceID, digest)
}

// runIDOfDocument derives the run id from the composed CR: the name is
// sbx-<runId> by construction (sandbox.CRName), so the suffix is the id.
func runIDOfDocument(doc []byte) (string, error) {
	var cr struct {
		Metadata struct {
			Name string `json:"name"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(doc, &cr); err != nil {
		return "", fmt.Errorf("executor: CR document undecodable: %w", err)
	}
	if !strings.HasPrefix(cr.Metadata.Name, "sbx-") || len(cr.Metadata.Name) <= len("sbx-") {
		return "", fmt.Errorf("executor: CR name %q is not sbx-<runId>", cr.Metadata.Name)
	}
	return strings.TrimPrefix(cr.Metadata.Name, "sbx-"), nil
}

// The operator's SandboxRun condition types (api/v1alpha1); the
// conditions ride the wire as metav1.Condition, so "True" is the set
// status.
const (
	sandboxConditionProvisioned      = "Provisioned"
	sandboxConditionReady            = "Ready"
	sandboxConditionTeardownComplete = "TeardownComplete"

	conditionStatusTrue = "True"
)
