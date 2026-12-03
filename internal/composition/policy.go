// The publish pre-check seam (design-studio.md §3.4): every referral
// piece is asked for its gate-policy state before a publish commits.
// An unavailable check parks the publish as pending rather than failing
// open or closed — pending pieces are flagged, not fatal.
package composition

import "context"

type PolicyVerdict string

const (
	PolicyClear   PolicyVerdict = "clear"
	PolicyPending PolicyVerdict = "pending"
	PolicyFailed  PolicyVerdict = "failed"
)

// PieceRef identifies the piece a verdict answers for.
type PieceRef struct {
	Kind   string
	Name   string
	Digest string
}

// PolicyChecker answers the gate-policy state of one referral piece.
// This is the wiring point for the Core client that does not exist yet:
// when that client lands, implement CheckPiece over Core's resolve +
// pre-check surface (C3 resolve returning digest, policy_state,
// curation, cosign status) and set it on Deps.Policy at wire-up. The
// zero-config default answers pending, so publishes park in the pending
// state instead of silently committing.
type PolicyChecker interface {
	CheckPiece(ctx context.Context, workspaceID string, piece PieceRef) (PolicyVerdict, string, error)
}

// DefaultPolicyChecker answers pending for every piece: pre-Wiring
// behavior per the unavailable-pre-check rule.
type DefaultPolicyChecker struct{}

func (DefaultPolicyChecker) CheckPiece(context.Context, string, PieceRef) (PolicyVerdict, string, error) {
	return PolicyPending, "gate policy check not wired yet", nil
}

// checkPiece folds a checker error into pending: an unavailable
// pre-check is policy-pending by contract, never a 500.
func checkPiece(c PolicyChecker, ctx context.Context, ws string, p PieceRef) (PolicyVerdict, string) {
	v, reason, err := c.CheckPiece(ctx, ws, p)
	if err != nil {
		return PolicyPending, "policy check unavailable"
	}
	return v, reason
}
