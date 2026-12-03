// The publish pre-check over Core's resolve proxy (C1 /v1/resolve →
// Registry C2): the composition.PolicyChecker implementation the wiring
// lane sets on composition.Deps.Policy. Verdict mapping is the
// contract: clear and pending ride the Registry's policyState; a
// tombstone or a missing artifact is a failed piece (publish refuses,
// naming the piece); anything unavailable is an error, which
// composition folds to pending — an unavailable check never fails a
// publish open or closed.
package coreclient

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"

	"github.com/weftplane/weftplane-studio/internal/composition"
)

// externalDigest is the kind=tool sentinel (design-registry.md §5.8.6):
// tools are capabilities, not artifacts — there is no registry state
// to ask for, so the pre-check clears them with the reason saying so.
const externalDigest = "sha256:external"

// kindToType maps studio referral kinds onto the Registry artifact
// type enum (agent|mcp|skill|prompt): a subAgent referral resolves
// against the agent type. kind=tool never resolves (externalDigest).
var kindToType = map[string]string{
	"mcp":      "mcp",
	"skill":    "skill",
	"prompt":   "prompt",
	"subAgent": "agent",
}

var _ composition.PolicyChecker = (*Client)(nil)

// Resolution is the C2 passthrough shape (Core ResolveResponse).
type Resolution struct {
	ArtifactID        string `json:"artifactId"`
	VersionID         string `json:"versionId"`
	Version           string `json:"version"`
	Digest            string `json:"digest"`
	Repo              string `json:"repo"`
	ManifestMediaType string `json:"manifestMediaType"`
	PolicyState       string `json:"policyState"`
	ResolvedTag       string `json:"resolvedTag"`
}

// CheckPiece resolves the pinned piece and maps the response onto the
// policy verdicts. The resolved digest must equal the pinned digest —
// drift is a failed piece, never a silent pass.
func (c *Client) CheckPiece(ctx context.Context, workspaceID string, piece composition.PieceRef) (composition.PolicyVerdict, string, error) {
	if piece.Kind == "tool" {
		return composition.PolicyClear, "external tool referral: gate evaluates tool policy, not the registry", nil
	}
	typ, ok := kindToType[piece.Kind]
	if !ok {
		return "", "", fmt.Errorf("coreclient: unknown referral kind %q", piece.Kind)
	}
	q := url.Values{
		"workspace": {workspaceID},
		"type":      {typ},
		"name":      {piece.Name},
		"digest":    {piece.Digest},
	}
	status, body, err := c.get(ctx, "/v1/resolve", q)
	if err != nil {
		return "", "", err
	}
	switch status {
	case http.StatusOK:
		var r Resolution
		if err := json.Unmarshal(body, &r); err != nil {
			return "", "", fmt.Errorf("coreclient: resolve decode: %w", err)
		}
		if r.Digest != piece.Digest {
			return composition.PolicyFailed, "resolved digest does not match the pinned digest", nil
		}
		switch r.PolicyState {
		case "clear":
			return composition.PolicyClear, "gate policy clear", nil
		case "pending":
			return composition.PolicyPending, "policy pending at the gate", nil
		default:
			return composition.PolicyFailed, "unknown policy state", nil
		}
	case http.StatusNotFound:
		return composition.PolicyFailed, "artifact not found in the workspace", nil
	case http.StatusGone:
		return composition.PolicyFailed, "tombstoned: " + problemDetail(body), nil
	default:
		if status >= 500 {
			return "", "", fmt.Errorf("%w: resolve status %d", ErrUnavailable, status)
		}
		return "", "", fmt.Errorf("coreclient: resolve status %d: %s", status, truncate(body))
	}
}
