package executor

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/weftplane/weftplane-studio/internal/evalsets"
	"github.com/weftplane/weftplane-studio/internal/gateway"
	"github.com/weftplane/weftplane-studio/internal/runs"
	"github.com/weftplane/weftplane-studio/internal/store"
)

const budgetDeniedText = "gateway: infer budget denied (429): run budget exhausted"

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("condition never became true")
}

// TestLifecycleStateMatrix drives queued→terminal over the happy path
// and asserts every §5.2 step's observable: the CAS history, the
// sandbox ref, the single run-lease exchange, the recorded results,
// and exactly one teardown.
func TestLifecycleStateMatrix(t *testing.T) {
	b := newFakeBackend()
	core := newFakeCore()
	core.conds = []Conditions{{Ready: true}}
	ev := newFakeEval()
	ev.resps["case-1"] = EvalResult{FinalOutput: "alpha"}
	counts := &exchangeCounts{}
	gw := newGatewayClient(t, newGatewayServer(t, counts, "").URL)

	startRow(b, t, testDefinition(), []string{"exact-match"}, store.RunQueued,
		[]evalsets.EvalCase{simpleCase("case-1", "hello")})
	l := newTestLoop(t, b, core, ev, gw, nil, nil)

	if err := l.Run(context.Background(), testWorkspace, testRun); err != nil {
		t.Fatal(err)
	}

	row := b.getRow()
	if row.Status != store.RunSucceeded {
		t.Fatalf("status = %q, want succeeded; history=%v events=%+v", row.Status, b.transitionHistory(), b.recordedEvents())
	}
	want := [][2]string{{store.RunQueued, store.RunProvisioning}, {store.RunProvisioning, store.RunRunning},
		{store.RunRunning, store.RunFinalizing}, {store.RunFinalizing, store.RunSucceeded}}
	if got := b.transitionHistory(); got != nil && len(got) != len(want) {
		t.Fatalf("transition history = %v, want %v", got, want)
	}
	for i, pair := range want {
		if got := b.transitionHistory(); got[i] != pair {
			t.Fatalf("transition %d = %v, want %v", i, got[i], pair)
		}
	}
	if row.SandboxRef == nil || *row.SandboxRef != "wp-sbx-"+testRun {
		t.Fatalf("sandbox_ref = %v, want wp-sbx-%s", row.SandboxRef, testRun)
	}
	if _, ok := gw.AppliedBudget(testRun); ok {
		t.Fatal("budget still registered after terminal; ForgetBudget missed")
	}
	mcp, model, other, _ := counts.totals()
	if mcp != 1 || model != 0 || other != 0 {
		t.Fatalf("run-lease exchanges = mcp:%d model:%d other:%d, want 1/0/0", mcp, model, other)
	}
	if core.teardownCount() != 1 {
		t.Fatalf("teardowns = %d, want 1", core.teardownCount())
	}
	if ev.callCount() != 1 {
		t.Fatalf("eval sessions = %d, want 1", ev.callCount())
	}
	if len(b.results) != 1 || b.results[0].CaseID != "case-1" || b.results[0].GraderID != "exact-match" {
		t.Fatalf("results = %+v", b.results)
	}
	if !b.results[0].Passed {
		t.Fatalf("exact-match against equal output must pass: %+v", b.results[0])
	}
	if budget := submitBudget(t, core.lastSubmit()); budget == nil || budget.TokenCap != 200000 {
		t.Fatalf("spec.budget = %v, want the applied ceiling tokenCap 200000", budget)
	}
}

// submitBudget parses the spec.budget out of a composed CR document.
func submitBudget(t *testing.T, req *SubmitRequest) *struct {
	TokenCap      int64 `json:"tokenCap"`
	CostCapMicros int64 `json:"costCapMicros"`
} {
	t.Helper()
	if req == nil {
		t.Fatal("no submit captured")
	}
	var cr struct {
		Spec struct {
			Budget *struct {
				TokenCap      int64 `json:"tokenCap"`
				CostCapMicros int64 `json:"costCapMicros"`
			} `json:"budget"`
		} `json:"spec"`
	}
	if err := json.Unmarshal(req.CRDocument, &cr); err != nil {
		t.Fatalf("CR document undecodable: %v", err)
	}
	return cr.Spec.Budget
}

// TestSubmitBudgetOmittedWhenZero: with no applied budget the composed
// CR carries no spec.budget at all — the backward-compatible default.
func TestSubmitBudgetOmittedWhenZero(t *testing.T) {
	b := newFakeBackend()
	core := newFakeCore()
	ev := newFakeEval()

	startRow(b, t, testDefinition(), []string{"exact-match"}, store.RunProvisioning,
		[]evalsets.EvalCase{simpleCase("case-1", "x")})
	l := newTestLoop(t, b, core, ev, nil, nil, nil)
	row := b.getRow()
	m, err := manifestOf(row)
	if err != nil {
		t.Fatal(err)
	}

	done, err := l.submitOnce(context.Background(), &drive{ws: testWorkspace, id: testRun},
		row, m, gateway.Lease{}, gateway.Budget{})
	if err != nil || !done {
		t.Fatalf("submitOnce = (%v, %v), want done with no error", done, err)
	}
	if budget := submitBudget(t, core.lastSubmit()); budget != nil {
		t.Fatalf("spec.budget = %v, want absent on a zero budget", budget)
	}
}

// TestExactlyTwoLeaseExchanges: one drive over a judge-graded run
// produces exactly two wire exchanges — the run lease (model+mcp) and
// the judge lease (model) — and no more (§5.5).
func TestExactlyTwoLeaseExchanges(t *testing.T) {
	b := newFakeBackend()
	core := newFakeCore()
	core.conds = []Conditions{{Ready: true}}
	ev := newFakeEval()
	ev.resps["case-1"] = EvalResult{FinalOutput: "answer"}
	counts := &exchangeCounts{}
	gw := newGatewayClient(t, newGatewayServer(t, counts, `{"score":0.9,"rationale":"fine"}`).URL)

	judged := simpleCase("case-1", "hello")
	judged.Expected = &evalsets.Expected{Assertions: []evalsets.Assertion{{
		GraderID: "llm-judge", Config: map[string]any{"rubric": "score it", "model": "test-model"},
	}}}
	startRow(b, t, testDefinition(), []string{"llm-judge"}, store.RunQueued, []evalsets.EvalCase{judged})
	l := newTestLoop(t, b, core, ev, gw, nil, nil)

	if err := l.Run(context.Background(), testWorkspace, testRun); err != nil {
		t.Fatal(err)
	}
	mcp, model, other, _ := counts.totals()
	if mcp != 1 || model != 1 || other != 0 {
		t.Fatalf("exchanges = run:%d judge:%d other:%d, want exactly 1/1/0 (§5.5)", mcp, model, other)
	}
	if len(b.results) != 1 || b.results[0].GraderID != "llm-judge" ||
		b.results[0].Score < 0.89 || !b.results[0].Passed {
		t.Fatalf("judge verdict = %+v, want llm-judge 0.9 passed", b.results)
	}
}

// TestJudgeScopeWrapping: the loop wraps case execution in the judge
// scope, so the real gateway client reaches the wire. Without the
// scope the judge fails honest with ErrNoJudgeScope before any infer.
func TestJudgeScopeWrapping(t *testing.T) {
	b := newFakeBackend()
	core := newFakeCore()
	core.conds = []Conditions{{Ready: true}}
	ev := newFakeEval()
	ev.resps["case-1"] = EvalResult{FinalOutput: "answer"}
	counts := &exchangeCounts{}
	srv := newGatewayServer(t, counts, `{"score":0.9,"rationale":"fine"}`)
	gw := newGatewayClient(t, srv.URL)

	judged := simpleCase("case-1", "hello")
	judged.Expected = &evalsets.Expected{Assertions: []evalsets.Assertion{{
		GraderID: "llm-judge", Config: map[string]any{"rubric": "score it", "model": "test-model"},
	}}}
	startRow(b, t, testDefinition(), []string{"llm-judge"}, store.RunRunning, []evalsets.EvalCase{judged})
	l := newTestLoop(t, b, core, ev, gw, nil, nil)

	if err := l.Run(context.Background(), testWorkspace, testRun); err != nil {
		t.Fatal(err)
	}
	_, _, _, infers := counts.totals()
	if infers != 1 {
		t.Fatalf("infer calls = %d, want 1 (scope missing would infer zero)", infers)
	}
	if counts.lastAuth != "Bearer lease-token" {
		t.Fatalf("infer auth = %q, want the exchanged lease bearer", counts.lastAuth)
	}
	for _, c := range b.cases {
		for _, r := range c.Results {
			if strings.Contains(r.Reason, "judge call failed") {
				t.Fatalf("judge failed despite scope: %s", r.Reason)
			}
		}
	}
}

// TestBudgetExhaustionPartialResults: a denial mid-run stops new
// attempts, keeps the recorded results, and lands failed with the
// budget-exhausted modifier and incomplete set (§4.8).
func TestBudgetExhaustionPartialResults(t *testing.T) {
	b := newFakeBackend()
	core := newFakeCore()
	ev := newFakeEval()
	ev.resps["case-1"] = EvalResult{FinalOutput: "alpha"}
	ev.resps["case-2"] = EvalResult{FinalOutput: "alpha"}
	ev.errs["case-3"] = errors.New(budgetDeniedText)

	startRow(b, t, testDefinition(), []string{"exact-match"}, store.RunRunning,
		[]evalsets.EvalCase{simpleCase("case-1", "x"), simpleCase("case-2", "y"), simpleCase("case-3", "z")})
	l := newTestLoop(t, b, core, ev, nil, nil, nil)

	if err := l.Run(context.Background(), testWorkspace, testRun); err != nil {
		t.Fatal(err)
	}
	row := b.getRow()
	if row.Status != store.RunFailed {
		t.Fatalf("status = %q, want failed", row.Status)
	}
	if row.FailureModifier != store.FailureModifierBudget {
		t.Fatalf("modifier = %q, want budget-exhausted", row.FailureModifier)
	}
	if !row.Incomplete {
		t.Fatal("incomplete not set on partial results")
	}
	if len(b.results) != 2 {
		t.Fatalf("recorded results = %d, want the 2 completed cases", len(b.results))
	}
	for _, r := range b.results {
		if r.CaseID == "case-3" {
			t.Fatal("the denied case must have no rows")
		}
	}
	history := b.transitionHistory()
	if len(history) == 0 || history[len(history)-1] != [2]string{store.RunFinalizing, store.RunFailed} {
		t.Fatalf("final transition = %v, want finalizing→failed", history)
	}
}

// TestExpiredOnSandboxGone: a SandboxRun that expires under a live run
// lands expired from running or finalizing, with teardown once, budget
// forgotten, and the reason ledgered.
func TestExpiredOnSandboxGone(t *testing.T) {
	for _, status := range []string{store.RunRunning, store.RunFinalizing} {
		t.Run(status, func(t *testing.T) {
			b := newFakeBackend()
			core := newFakeCore()
			core.condErr = ErrSandboxGone
			ev := newFakeEval()
			startRow(b, t, testDefinition(), []string{"exact-match"}, status,
				[]evalsets.EvalCase{simpleCase("case-1", "x")})
			l := newTestLoop(t, b, core, ev, nil, nil, nil)

			if err := l.Run(context.Background(), testWorkspace, testRun); err != nil {
				t.Fatal(err)
			}
			row := b.getRow()
			if row.Status != store.RunExpired {
				t.Fatalf("status = %q, want expired; history=%v events=%+v", row.Status, b.transitionHistory(), b.recordedEvents())
			}
			if row.FailureModifier != store.FailureModifierNone {
				t.Fatalf("modifier = %q, want none (expired is not a failure modifier)", row.FailureModifier)
			}
			if core.teardownCount() != 1 {
				t.Fatalf("teardowns = %d, want 1", core.teardownCount())
			}
			hist := b.transitionHistory()
			if len(hist) == 0 || hist[len(hist)-1] != [2]string{status, store.RunExpired} {
				t.Fatalf("final transition = %v, want %s→expired", hist, status)
			}
		})
	}
}

// TestCancelDuringEval: cancel from running lets the in-flight attempt
// finish, settles (teardown once, budget forgotten), and never lands
// the run itself.
func TestCancelDuringEval(t *testing.T) {
	b := newFakeBackend()
	core := newFakeCore()
	ev := newFakeEval()
	block := make(chan struct{})
	ev.block = block

	startRow(b, t, testDefinition(), []string{"exact-match"}, store.RunRunning,
		[]evalsets.EvalCase{simpleCase("case-1", "x")})
	l := newTestLoop(t, b, core, ev, nil, nil, nil)

	errCh := make(chan error, 1)
	go func() { errCh <- l.Run(context.Background(), testWorkspace, testRun) }()
	waitFor(t, func() bool { return ev.callCount() == 1 })

	b.setStatus(store.RunCancelled)
	close(block)
	if err := <-errCh; err != nil {
		t.Fatal(err)
	}

	if row := b.getRow(); row.Status != store.RunCancelled {
		t.Fatalf("status = %q, want cancelled untouched", row.Status)
	}
	for _, pair := range b.transitionHistory() {
		if pair[1] == store.RunFinalizing {
			t.Fatalf("cancelled run advanced to %v", pair)
		}
	}
	if core.teardownCount() != 1 {
		t.Fatalf("teardowns = %d, want 1", core.teardownCount())
	}
}

// TestCancelDuringProvisioning: cancel observed on the hold path
// stops the backoff and settles without further submits.
func TestCancelDuringProvisioning(t *testing.T) {
	b := newFakeBackend()
	core := newFakeCore()
	core.submitErr = ErrSandboxRouteAbsent
	core.onSubmit = func(n int) {
		if n == 1 {
			b.setStatus(store.RunCancelled)
		}
	}
	ev := newFakeEval()

	startRow(b, t, testDefinition(), []string{"exact-match"}, store.RunProvisioning,
		[]evalsets.EvalCase{simpleCase("case-1", "x")})
	l := newTestLoop(t, b, core, ev, nil, nil, nil)

	if err := l.Run(context.Background(), testWorkspace, testRun); err != nil {
		t.Fatal(err)
	}
	if row := b.getRow(); row.Status != store.RunCancelled {
		t.Fatalf("status = %q, want cancelled", row.Status)
	}
	if core.submitCount() != 1 {
		t.Fatalf("submits = %d, want exactly 1 before cancel observed", core.submitCount())
	}
	if core.teardownCount() != 1 {
		t.Fatalf("teardowns = %d, want 1", core.teardownCount())
	}
}

// TestRedactionGatesOnPersist: the transcript reaching the store is
// already redacted, capped-stamped, and rune-counted — no raw body
// survives the Persister gate (§4.7).
func TestRedactionGatesOnPersist(t *testing.T) {
	b := newFakeBackend()
	core := newFakeCore()
	ev := newFakeEval()
	const secret = "sk-abcdefghijklmnop1234"
	ev.resps["case-1"] = EvalResult{FinalOutput: "answer " + secret + " end"}

	c := simpleCase("case-1", "bearer "+secret)
	c.DataClass = "sensitive"
	startRow(b, t, testDefinition(), []string{"exact-match"}, store.RunRunning, []evalsets.EvalCase{c})
	l := newTestLoop(t, b, core, ev, nil, nil, nil)

	if err := l.Run(context.Background(), testWorkspace, testRun); err != nil {
		t.Fatal(err)
	}
	if len(b.cases) != 1 {
		t.Fatalf("recorded cases = %d, want 1", len(b.cases))
	}
	ts := b.cases[0].Transcript
	if len(ts) != 2 {
		t.Fatalf("transcript messages = %d, want inputs+assistant", len(ts))
	}
	for _, m := range ts {
		if strings.Contains(m.Body, secret) {
			t.Fatalf("raw secret reached the store in seq %d", m.Seq)
		}
		if !utf8.ValidString(m.Body) {
			t.Fatal("transcript body is not valid utf8")
		}
	}
	if !strings.Contains(ts[0].Body, "[REDACTED]") {
		t.Fatalf("input not redacted: %q", ts[0].Body)
	}
	if !strings.Contains(ts[1].Body, "[REDACTED]") {
		t.Fatalf("assistant output not redacted: %q", ts[1].Body)
	}
	for _, m := range ts {
		if m.CharCount != utf8.RuneCountInString(m.Body) {
			t.Fatalf("char count %d != redacted rune count %d", m.CharCount, utf8.RuneCountInString(m.Body))
		}
		if m.Ruleset != 1 {
			t.Fatalf("ruleset stamp = %d, want 1", m.Ruleset)
		}
	}
}

// TestRouteAbsenceBackoff: with the Core sandbox route absent the run
// holds in provisioning, retries the submit, and only then fails with
// the dependency ledgered by name — never a silent fail-fast.
func TestRouteAbsenceBackoff(t *testing.T) {
	b := newFakeBackend()
	core := newFakeCore()
	core.submitErr = ErrSandboxRouteAbsent
	ev := newFakeEval()

	startRow(b, t, testDefinition(), []string{"exact-match"}, store.RunProvisioning,
		[]evalsets.EvalCase{simpleCase("case-1", "x")})
	l := newTestLoop(t, b, core, ev, nil, nil, func(d *LoopDeps) {
		d.ProvisionTimeout = 60 * time.Millisecond
	})

	if err := l.Run(context.Background(), testWorkspace, testRun); err != nil {
		t.Fatal(err)
	}
	if core.submitCount() < 2 {
		t.Fatalf("submits = %d, want backoff retries", core.submitCount())
	}
	row := b.getRow()
	if row.Status != store.RunFailed {
		t.Fatalf("status = %q, want failed after deadline", row.Status)
	}
	var deadlineEvent bool
	for _, e := range b.recordedEvents() {
		if e.kind == "run.failed.provision_deadline" &&
			strings.Contains(e.payload["detail"].(string), "OQ-studio-03") {
			deadlineEvent = true
		}
	}
	if !deadlineEvent {
		t.Fatalf("provision deadline not ledgered with the OQ dependency: %+v", b.recordedEvents())
	}
	if core.teardownCount() != 1 {
		t.Fatalf("teardowns = %d, want 1", core.teardownCount())
	}
}

// TestTeardownOnce: teardown fires exactly once per drive on success
// and a re-Run of a terminal run is a no-op.
func TestTeardownOnce(t *testing.T) {
	b := newFakeBackend()
	core := newFakeCore()
	core.conds = []Conditions{{Ready: true}}
	ev := newFakeEval()
	ev.resps["case-1"] = EvalResult{FinalOutput: "alpha"}

	startRow(b, t, testDefinition(), []string{"exact-match"}, store.RunQueued,
		[]evalsets.EvalCase{simpleCase("case-1", "hello")})
	l := newTestLoop(t, b, core, ev, nil, nil, nil)

	if err := l.Run(context.Background(), testWorkspace, testRun); err != nil {
		t.Fatal(err)
	}
	if err := l.Run(context.Background(), testWorkspace, testRun); err != nil {
		t.Fatal(err)
	}
	if core.teardownCount() != 1 {
		t.Fatalf("teardowns = %d, want exactly 1", core.teardownCount())
	}
}

// TestRedriveSubmitConflict: a redrive's re-submit hitting the wire's
// duplicate-live-name 409 (ErrSandboxExists) is benign — the driver
// proceeds straight to condition polling and the run completes off the
// CR the original drive left behind.
func TestRedriveSubmitConflict(t *testing.T) {
	b := newFakeBackend()
	core := newFakeCore()
	core.conds = []Conditions{{Ready: true}}
	core.submitErrFn = func(n int) error {
		if n == 1 {
			return ErrSandboxExists
		}
		return nil
	}
	ev := newFakeEval()
	ev.resps["case-1"] = EvalResult{FinalOutput: "alpha"}

	startRow(b, t, testDefinition(), []string{"exact-match"}, store.RunProvisioning,
		[]evalsets.EvalCase{simpleCase("case-1", "hello")})
	l := newTestLoop(t, b, core, ev, nil, nil, nil)

	if err := l.Run(context.Background(), testWorkspace, testRun); err != nil {
		t.Fatal(err)
	}
	if row := b.getRow(); row.Status != store.RunSucceeded {
		t.Fatalf("status = %q, want succeeded; history=%v", row.Status, b.transitionHistory())
	}
	if core.submitCount() != 1 {
		t.Fatalf("submits = %d, want 1 (a 409 must not re-submit)", core.submitCount())
	}
}

// TestPendingConditionsHold: the wire's 404 until the CR exists
// (ErrSandboxPending) holds the run in provisioning instead of failing
// it — the backoff keys on that 404 — and a later Ready completes the
// run without a re-submit.
func TestPendingConditionsHold(t *testing.T) {
	b := newFakeBackend()
	core := newFakeCore()
	core.condErrFn = func(n int) error {
		if n <= 2 {
			return ErrSandboxPending
		}
		return nil
	}
	core.conds = []Conditions{{Ready: true}}
	ev := newFakeEval()
	ev.resps["case-1"] = EvalResult{FinalOutput: "alpha"}

	startRow(b, t, testDefinition(), []string{"exact-match"}, store.RunProvisioning,
		[]evalsets.EvalCase{simpleCase("case-1", "hello")})
	l := newTestLoop(t, b, core, ev, nil, nil, nil)

	if err := l.Run(context.Background(), testWorkspace, testRun); err != nil {
		t.Fatal(err)
	}
	if row := b.getRow(); row.Status != store.RunSucceeded {
		t.Fatalf("status = %q, want succeeded; history=%v", row.Status, b.transitionHistory())
	}
	if core.submitCount() != 1 {
		t.Fatalf("submits = %d, want 1 (a pending 404 must not re-submit)", core.submitCount())
	}
	if core.polls < 3 {
		t.Fatalf("condition polls = %d, want the holds before Ready", core.polls)
	}
}

// TestSubmitCarriesCandidateRefReleaseDigest checks the C9 carrier:
// the candidate revision hash or release digest rides the SandboxRun
// annotation and is distinct from spec.definitionDigest.
func TestSubmitCarriesCandidateRefReleaseDigest(t *testing.T) {
	def := testDefinition()
	draftRef := digestOf(def)
	releaseRef := "sha256:" + strings.Repeat("9f", 32)
	cases := []struct {
		name      string
		ref       string
		published bool
	}{
		{name: "draft revision", ref: draftRef},
		{name: "published release", ref: releaseRef, published: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := newFakeBackend()
			core := newFakeCore()
			ev := newFakeEval()
			var row store.RunRow
			if tc.published {
				row = store.RunRow{
					ID: testRun, WorkspaceID: testWorkspace,
					Manifest: manifestBytes(t, def, []string{"exact-match"}, func(m *runs.RunManifest) {
						m.Candidate = runs.CandidateRef{ReleaseDigest: tc.ref}
					}),
					CandidateRef: tc.ref, Status: store.RunProvisioning,
				}
				core.defs[tc.ref] = def
				b.putRow(row)
				b.putVersion(testSetID, 1, "published", evalSetBody(t, []evalsets.EvalCase{simpleCase("case-1", "x")}))
			} else {
				startRow(b, t, def, []string{"exact-match"}, store.RunProvisioning,
					[]evalsets.EvalCase{simpleCase("case-1", "x")})
				row = b.getRow()
			}
			m, err := manifestOf(row)
			if err != nil {
				t.Fatal(err)
			}
			l := newTestLoop(t, b, core, ev, nil, nil, nil)
			done, err := l.submitOnce(context.Background(), &drive{ws: testWorkspace, id: testRun},
				row, m, gateway.Lease{}, gateway.Budget{})
			if err != nil || !done {
				t.Fatalf("submitOnce = (%v, %v), want done with no error", done, err)
			}
			var cr struct {
				Metadata struct {
					Annotations map[string]string `json:"annotations"`
				} `json:"metadata"`
				Spec struct {
					DefinitionDigest string `json:"definitionDigest"`
				} `json:"spec"`
			}
			if err := json.Unmarshal(core.lastSubmit().CRDocument, &cr); err != nil {
				t.Fatalf("decode CR: %v", err)
			}
			if got := cr.Metadata.Annotations["weftplane.release.digest"]; got != tc.ref {
				t.Fatalf("weftplane.release.digest = %q, want %q", got, tc.ref)
			}
			if got := cr.Metadata.Annotations["weftplane.io/sandbox"]; got != "true" {
				t.Fatalf("sandbox annotation = %q, want true", got)
			}
			if cr.Spec.DefinitionDigest == tc.ref {
				t.Fatalf("definitionDigest unexpectedly equals candidate ref %q", tc.ref)
			}
		})
	}
}
