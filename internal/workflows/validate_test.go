package workflows

import (
	"encoding/json"
	"strings"
	"testing"
)

const testDigest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func baseSpec() *Spec {
	return &Spec{
		Steps: []Step{
			{Name: "classify", Type: "agent",
				AgentRef: &AgentRef{Kind: "agent", Name: "triage", Digest: testDigest}},
			{Name: "approve", Type: "approval"},
			{Name: "remediate", Type: "agent",
				AgentRef:  &AgentRef{Kind: "subAgent", Name: "fixer", Digest: testDigest},
				DependsOn: []string{"classify", "approve"}},
		},
		FailurePolicy: "continueOnStepFailure",
	}
}

func validate0(t *testing.T, spec *Spec) []ValidationError {
	t.Helper()
	return Validate(spec, Options{})
}

func wantCodeAt(t *testing.T, errs []ValidationError, code, pointer string) ValidationError {
	t.Helper()
	for _, e := range errs {
		if e.Code == code && (pointer == "" || e.Pointer == pointer) {
			return e
		}
	}
	t.Fatalf("want %s at %s, got %v", code, pointer, errs)
	return ValidationError{}
}

func wantClean(t *testing.T, errs []ValidationError) {
	t.Helper()
	if len(errs) != 0 {
		t.Fatalf("want no errors, got %v", errs)
	}
}

func TestValidateAcceptsBaseSpec(t *testing.T) {
	wantClean(t, validate0(t, baseSpec()))
}

func TestValidateCycle(t *testing.T) {
	spec := baseSpec()
	spec.Steps[0].DependsOn = []string{"remediate"}
	wantCodeAt(t, validate0(t, spec), CodeWorkflowCycle, "/spec/steps/0/dependsOn")
}

func TestValidateUnresolvedRef(t *testing.T) {
	spec := baseSpec()
	spec.Steps[0].AgentRef.Digest = ""
	errs := validate0(t, spec)
	wantCodeAt(t, errs, CodeWorkflowUnresolvedRef, "/spec/steps/0/agentRef/digest")

	// A floating tag is not a pin.
	spec.Steps[0].AgentRef.Digest = "v1.2.3"
	errs = validate0(t, spec)
	wantCodeAt(t, errs, CodeWorkflowUnresolvedRef, "/spec/steps/0/agentRef/digest")

	// A missing agentRef is the same rejection class.
	spec.Steps[0].AgentRef = nil
	errs = validate0(t, spec)
	wantCodeAt(t, errs, CodeWorkflowUnresolvedRef, "/spec/steps/0/agentRef")
}

func TestValidateDanglingDep(t *testing.T) {
	spec := baseSpec()
	spec.Steps[2].DependsOn = append(spec.Steps[2].DependsOn, "ghost")
	errs := validate0(t, spec)
	wantCodeAt(t, errs, CodeWorkflowDanglingDep, "/spec/steps/2/dependsOn/2")

	// An empty entry names no step.
	spec.Steps[2].DependsOn = []string{""}
	errs = validate0(t, spec)
	wantCodeAt(t, errs, CodeWorkflowDanglingDep, "/spec/steps/2/dependsOn/0")
}

func TestValidateForwardMapping(t *testing.T) {
	spec := baseSpec()
	spec.Steps[0].InputMapping = map[string]string{
		"prior": "steps.remediate.output", // a downstream step
	}
	errs := validate0(t, spec)
	wantCodeAt(t, errs, CodeWorkflowForwardMapping, "/spec/steps/0/inputMapping/prior")

	// An ancestor reference is fine.
	spec = baseSpec()
	spec.Steps[2].InputMapping = map[string]string{
		"classification": "steps.classify.output",
	}
	wantClean(t, validate0(t, spec))
}

func TestValidateMappingUnparseable(t *testing.T) {
	spec := baseSpec()
	spec.Steps[0].InputMapping = map[string]string{"x": "this is not ((cel"}
	errs := validate0(t, spec)
	wantCodeAt(t, errs, CodeWorkflowMappingUnparseable, "/spec/steps/0/inputMapping/x")

	spec.Steps[0].OutputMapping = map[string]string{"y": `"unterminated`}
	errs = validate0(t, spec)
	wantCodeAt(t, errs, CodeWorkflowMappingUnparseable, "/spec/steps/0/outputMapping/y")
}

func TestValidateTimeoutOrdering(t *testing.T) {
	spec := baseSpec()
	spec.MaxDuration = "30m"
	spec.Steps[0].Timeout = "1h"
	wantCodeAt(t, validate0(t, spec), CodeWorkflowTimeoutOrdering, "/spec/steps/0/timeout")

	// Within the envelope is fine.
	spec.Steps[0].Timeout = "5m"
	wantClean(t, validate0(t, spec))
}

func TestValidateBudgetOrdering(t *testing.T) {
	spec := baseSpec()
	cap := int64(50_000)
	spec.Steps[0].Budget = &StepBudget{TokenCap: &cap}
	wf := int64(500_000)
	spec.Budgets = &Budgets{TokenCap: &wf}
	wantClean(t, validate0(t, spec))

	spec.Steps[0].Budget.TokenCap = &wf
	over := int64(1_000_000)
	spec.Steps[0].Budget.TokenCap = &over
	wantCodeAt(t, validate0(t, spec), CodeWorkflowBudgetOrdering, "/spec/steps/0/budget/tokenCap")
}

func TestValidateUnknownTrigger(t *testing.T) {
	spec := baseSpec()
	spec.Triggers = []Trigger{{Type: "event", Ref: "io.weftplane.not.an.event"}}
	errs := validate0(t, spec)
	wantCodeAt(t, errs, CodeWorkflowUnknownTrigger, "/spec/triggers/0/ref")

	// A filter that does not compile is the same rejection.
	spec.Triggers = []Trigger{{Type: "event",
		Ref: "io.weftplane.release.failed", Filter: "event.data.((( == 1"}}
	errs = validate0(t, spec)
	wantCodeAt(t, errs, CodeWorkflowUnknownTrigger, "/spec/triggers/0/filter")

	// A catalog ref with a compiling filter passes.
	spec.Triggers = []Trigger{{Type: "event",
		Ref: "io.weftplane.release.failed", Filter: "event.data.workspace == 'acme'"}}
	wantClean(t, validate0(t, spec))

	// Unknown trigger type.
	spec.Triggers = []Trigger{{Type: "cron"}}
	errs = validate0(t, spec)
	wantCodeAt(t, errs, CodeWorkflowUnknownTrigger, "/spec/triggers/0/type")
}

func TestValidateApprovalOrphan(t *testing.T) {
	spec := baseSpec()
	spec.FailurePolicy = "failFast"
	spec.Steps = spec.Steps[:2] // approve is now terminal
	errs := validate0(t, spec)
	wantCodeAt(t, errs, CodeWorkflowApprovalOrphan, "/spec/steps/1")

	// An empty failurePolicy defaults to failFast: same refusal.
	spec.FailurePolicy = ""
	wantCodeAt(t, validate0(t, spec), CodeWorkflowApprovalOrphan, "")

	// Under continueOnStepFailure a terminal gate can still matter.
	spec.FailurePolicy = "continueOnStepFailure"
	wantClean(t, validate0(t, spec))
}

func TestValidateStructural(t *testing.T) {
	spec := baseSpec()
	spec.Steps[0].Name = "classify"
	spec.Steps[2].Name = "classify"
	errs := validate0(t, spec)
	wantCodeAt(t, errs, CodeWorkflowInvalid, "/spec/steps/2/name")

	spec = baseSpec()
	spec.Steps = nil
	errs = validate0(t, spec)
	wantCodeAt(t, errs, CodeWorkflowInvalid, "/spec/steps")

	spec = baseSpec()
	spec.FailurePolicy = "wingIt"
	wantCodeAt(t, validate0(t, spec), CodeWorkflowInvalid, "/spec/failurePolicy")

	spec = baseSpec()
	spec.Steps[0].Type = "shell"
	wantCodeAt(t, validate0(t, spec), CodeWorkflowInvalid, "/spec/steps/0/type")

	spec = baseSpec()
	spec.MaxDuration = "soon"
	wantCodeAt(t, validate0(t, spec), CodeWorkflowInvalid, "/spec/maxDuration")
}

func TestParseDraftRejectsUnknownAndRequiresNameSpec(t *testing.T) {
	_, errs := ParseDraft([]byte(`{"name":"w","spec":{"steps":[{"name":"a","type":"agent","agentRef":{"kind":"agent","name":"x","digest":"` + testDigest + `"}}],"bogus":1}}`))
	wantCodeAt(t, errs, CodeWorkflowInvalid, "/spec/bogus")

	_, errs = ParseDraft([]byte(`{"spec":{}}`))
	wantCodeAt(t, errs, CodeWorkflowInvalid, "/name")

	_, errs = ParseDraft([]byte(`{"name":"w"}`))
	wantCodeAt(t, errs, CodeWorkflowInvalid, "/spec")
}

func TestParseDraftRoundTrip(t *testing.T) {
	raw := []byte(`{"name":"w","spec":{"steps":[{"name":"a","type":"agent","agentRef":{"kind":"agent","name":"x","digest":"` + testDigest + `"}}]}}`)
	d, errs := ParseDraft(raw)
	wantClean(t, errs)
	if d.Name != "w" || len(d.Spec.Steps) != 1 {
		t.Fatalf("draft: %+v", d)
	}
	if !strings.Contains(string(d.RawSpec), `"steps"`) {
		t.Fatal("raw spec must ride verbatim")
	}
}

func TestParseDraftAcceptsYAML(t *testing.T) {
	raw := []byte(`name: w
spec:
  steps:
    - name: a
      type: agent
      agentRef:
        kind: agent
        name: x
        digest: ` + testDigest + `
`)
	d, errs := ParseDraft(raw)
	wantClean(t, errs)
	if d.Name != "w" || len(d.Spec.Steps) != 1 || d.Spec.Steps[0].AgentRef == nil {
		t.Fatalf("draft: %+v", d)
	}
	if d.Spec.Steps[0].AgentRef.Digest != testDigest {
		t.Fatalf("digest = %q", d.Spec.Steps[0].AgentRef.Digest)
	}

	_, errs = ParseDraft([]byte("name: w\nspec:\n  steps: [unterminated\n"))
	wantCodeAt(t, errs, CodeWorkflowInvalid, "")
	_, errs = ParseDraft([]byte("name: w\nspec:\n  bogus: 1\n"))
	wantCodeAt(t, errs, CodeWorkflowInvalid, "/spec/bogus")
}

func TestShallowCEL(t *testing.T) {
	cel := ShallowCEL{}
	for _, ok := range []string{
		"variables.incident",
		`event.data.workspace == 'acme'`,
		"steps.classify.output.severity == 'high' && variables.retry",
		"size(items) > 0",
		`{'a': 1}['a']`,
	} {
		if err := cel.Compile(ok); err != nil {
			t.Errorf("%q: want compile, got %v", ok, err)
		}
	}
	for _, bad := range []string{
		"",
		"unterminated 'string",
		"unbalanced ((expr)",
		"expr &&",
		"semi;colon",
		"weird\x01char",
	} {
		if err := cel.Compile(bad); err == nil {
			t.Errorf("%q: want rejection", bad)
		}
	}
}

func TestEventCatalogIsCopied(t *testing.T) {
	cat := EventCatalog()
	cat[0] = "mutated"
	if EventCatalog()[0] == "mutated" {
		t.Fatal("EventCatalog must return a copy")
	}
}

func TestRevisionHashKeyOrderInsensitive(t *testing.T) {
	a := []byte(`{"name":"w","spec":{"steps":[{"name":"a","type":"agent","agentRef":{"kind":"agent","name":"x","digest":"` + testDigest + `"}}]}}`)
	b := []byte(`{ "spec": {"steps":[{"type":"agent","name":"a","agentRef":{"digest":"` + testDigest + `","name":"x","kind":"agent"}}]}, "name":"w" }`)
	da, errs := ParseDraft(a)
	wantClean(t, errs)
	db, errs := ParseDraft(b)
	wantClean(t, errs)
	ha, err := revisionHash(da.Spec)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	hb, err := revisionHash(db.Spec)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if ha != hb {
		t.Fatalf("same spec, different key order: %s vs %s", ha, hb)
	}

	// Step order is semantic: a different order is a new revision.
	c := []byte(`{"name":"w","spec":{"steps":[{"name":"b","type":"agent","agentRef":{"kind":"agent","name":"x","digest":"` + testDigest + `"}},{"name":"a","type":"agent","agentRef":{"kind":"agent","name":"x","digest":"` + testDigest + `"}}]}}`)
	dc, errs := ParseDraft(c)
	wantClean(t, errs)
	hc, _ := revisionHash(dc.Spec)
	if hc == ha {
		t.Fatal("step order must participate in the hash")
	}
	if !strings.HasPrefix(ha, "sha256:") {
		t.Fatal("hash must be digest-shaped")
	}
}

func TestDraftResponseJSONShape(t *testing.T) {
	b, err := json.Marshal(draftResponse{
		ID: "018f0000-0000-7000-8000-00000000000f", WorkspaceID: "018f0000-0000-7000-8000-00000000000e",
		Name: "w", Revision: 1, RevisionHash: testDigest,
		Spec: json.RawMessage(`{"steps":[]}`),
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for _, key := range []string{`"workspace_id"`, `"revisionHash"`, `"created_at"`, `"spec"`} {
		if !strings.Contains(string(b), key) {
			t.Fatalf("missing %s in %s", key, b)
		}
	}
}
