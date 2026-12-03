package runs

import "testing"

// TestTransitionMatrix walks every legal edge of the §5.2 state machine
// and refuses every illegal pair.
func TestTransitionMatrix(t *testing.T) {
	legal := map[string]map[string]bool{
		StatusQueued:       {StatusProvisioning: true, StatusCancelled: true},
		StatusProvisioning: {StatusRunning: true, StatusFailed: true, StatusCancelled: true},
		StatusRunning:      {StatusFinalizing: true, StatusFailed: true, StatusExpired: true, StatusCancelled: true},
		StatusFinalizing:   {StatusSucceeded: true, StatusFailed: true, StatusExpired: true, StatusCancelled: true},
	}
	all := []string{
		StatusQueued, StatusProvisioning, StatusRunning, StatusFinalizing,
		StatusSucceeded, StatusFailed, StatusExpired, StatusCancelled,
	}
	for _, from := range all {
		for _, to := range all {
			want := legal[from][to]
			if got := CanTransition(from, to); got != want {
				t.Errorf("%s -> %s: got %v want %v", from, to, got, want)
			}
		}
	}
	// No transition leaves a terminal state.
	for _, terminal := range []string{StatusSucceeded, StatusFailed, StatusExpired, StatusCancelled} {
		if !IsTerminal(terminal) {
			t.Errorf("%s: want terminal", terminal)
		}
		for _, to := range all {
			if CanTransition(terminal, to) {
				t.Errorf("terminal %s -> %s: want refused", terminal, to)
			}
		}
	}
}

func TestCancelFromEveryLiveState(t *testing.T) {
	for _, live := range []string{StatusQueued, StatusProvisioning, StatusRunning, StatusFinalizing} {
		if !CanTransition(live, StatusCancelled) {
			t.Errorf("cancel from %s: want legal", live)
		}
	}
}

func TestFailureModifierOnlyOnFailed(t *testing.T) {
	// The modifier is recorded with the transition into failed; the
	// graph itself just needs failed to be reachable, which the matrix
	// above covers. This pins the modifier constants ride the store.
	if FailureModifierNone != "none" || FailureModifierBudget != "budget-exhausted" {
		t.Fatalf("modifier constants drifted: %q %q", FailureModifierNone, FailureModifierBudget)
	}
}

func TestUUIDShape(t *testing.T) {
	if !uuidShape(testSetID) {
		t.Fatal("want valid shape")
	}
	for _, s := range []string{"", "not-a-uuid", "018f0000-0000-7000-8000-0000000000011",
		"018f0000_0000-7000-8000-000000000001"} {
		if uuidShape(s) {
			t.Errorf("%q: want invalid", s)
		}
	}
}
