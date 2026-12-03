// The run state machine (§5.2) re-exported over the store's transition
// graph — one source of truth for the pairs, two surfaces: the store
// enforces it inside the guarded status move, this package answers it
// for callers that reason about statuses.
package runs

import (
	"regexp"

	"github.com/weftplane/weftplane-studio/internal/store"
)

// Run statuses and failure modifiers (openapi Run).
const (
	StatusQueued       = store.RunQueued
	StatusProvisioning = store.RunProvisioning
	StatusRunning      = store.RunRunning
	StatusFinalizing   = store.RunFinalizing
	StatusSucceeded    = store.RunSucceeded
	StatusFailed       = store.RunFailed
	StatusExpired      = store.RunExpired
	StatusCancelled    = store.RunCancelled

	FailureModifierNone   = store.FailureModifierNone
	FailureModifierBudget = store.FailureModifierBudget
)

// CanTransition reports whether from→to is a legal run status move:
// queued → provisioning → running → finalizing → a terminal state, with
// cancel landing on cancelled from any live state.
func CanTransition(from, to string) bool { return store.CanTransitionRun(from, to) }

// IsTerminal reports whether the status is final. Terminal runs are
// immutable: no transition leaves one, and cancel against one is a
// conflict.
func IsTerminal(status string) bool { return store.RunIsTerminal(status) }

// maxRunConcurrency is the manifest's execution.concurrency bound (the
// eval protocol's bounded-concurrency ceiling).
const maxRunConcurrency = 16

// digestShape is the sha256 content-digest form of a candidate or
// baseline reference.
var digestShape = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

// uuidShape reports the canonical 8-4-4-4-12 hex form so path and body
// uuid casts can never fail at runtime.
func uuidShape(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !isHex(c) {
				return false
			}
		}
	}
	return true
}

func isHex(c rune) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}
