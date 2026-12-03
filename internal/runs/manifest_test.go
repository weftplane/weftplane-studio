package runs

import (
	"encoding/json"
	"testing"
)

const testSetID = "018f0000-0000-7000-8000-000000000001"

// baseManifest returns a minimal valid manifest body.
func baseManifest() map[string]any {
	return map[string]any{
		"candidate": map[string]any{"draftRevision": validDigest},
		"evalSet":   map[string]any{"id": testSetID, "version": 2},
		"graders":   []any{"exact-match"},
	}
}

func marshal(t *testing.T, m map[string]any) []byte {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return raw
}

func wantNoErrors(t *testing.T, errs []fieldError) {
	t.Helper()
	if len(errs) != 0 {
		t.Fatalf("want no errors, got %v", errs)
	}
}

func wantErrorAt(t *testing.T, errs []fieldError, pointer string) fieldError {
	t.Helper()
	for _, e := range errs {
		if e.Pointer == pointer {
			return e
		}
	}
	t.Fatalf("want error at %s, got %v", pointer, errs)
	return fieldError{}
}

func TestParseManifestAcceptsMinimal(t *testing.T) {
	m, errs := parseManifest(marshal(t, baseManifest()))
	wantNoErrors(t, errs)
	if m.Candidate.Ref() != validDigest {
		t.Fatalf("candidate ref: %q", m.Candidate.Ref())
	}
	if m.EvalSet.ID != testSetID || m.EvalSet.Version != 2 {
		t.Fatalf("evalSet: %+v", m.EvalSet)
	}
}

func TestParseManifestRejectsUnknownField(t *testing.T) {
	m := baseManifest()
	m["leaseTenent"] = "typo"
	_, errs := parseManifest(marshal(t, m))
	wantErrorAt(t, errs, "/leaseTenent")
}

func TestParseManifestIgnoresLeaseAudienceValue(t *testing.T) {
	// The lease audience is derived from the allocated runId at
	// provision time; any client value is carried but never checked.
	for _, audience := range []string{"", "weftplane-core", "anything-else"} {
		m := baseManifest()
		m["gateway"] = map[string]any{"leaseAudience": audience}
		_, errs := parseManifest(marshal(t, m))
		wantNoErrors(t, errs)
	}
}

func TestParseManifestCandidateExactlyOneOf(t *testing.T) {
	m := baseManifest()
	m["candidate"] = map[string]any{
		"draftRevision": validDigest, "releaseDigest": validDigest2,
	}
	_, errs := parseManifest(marshal(t, m))
	if len(errs) == 0 {
		t.Fatal("want exactly-one-of rejection")
	}

	m["candidate"] = map[string]any{}
	_, errs = parseManifest(marshal(t, m))
	if len(errs) == 0 {
		t.Fatal("want missing-candidate rejection")
	}
}

const validDigest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

const validDigest2 = "sha256:f0e1d2c3b4a5968778695a4b3c2d1e0ff0e1d2c3b4a5968778695a4b3c2d1e0f"

func TestParseManifestDigestShape(t *testing.T) {
	m := baseManifest()
	m["candidate"] = map[string]any{"releaseDigest": "v1.2.3"}
	_, errs := parseManifest(marshal(t, m))
	wantErrorAt(t, errs, "/candidate/releaseDigest")

	m["candidate"] = map[string]any{"releaseDigest": validDigest}
	_, errs = parseManifest(marshal(t, m))
	wantNoErrors(t, errs)
}

func TestParseManifestGradersMustBeBuiltIn(t *testing.T) {
	m := baseManifest()
	m["graders"] = []any{"exact-match", "custom-grader"}
	parsed, errs := parseManifest(marshal(t, m))
	wantErrorAt(t, errs, "/graders/1")

	// An empty graders array passes the shape check and fails the rule.
	m["graders"] = []any{}
	parsed, errs = parseManifest(marshal(t, m))
	wantNoErrors(t, errs)
	errs = validateManifestRules(parsed)
	wantErrorAt(t, errs, "/graders")
}

func TestParseManifestExecutionBounds(t *testing.T) {
	m := baseManifest()
	m["execution"] = map[string]any{"concurrency": 0, "caseTimeout": "120s", "repeats": 1}
	_, errs := parseManifest(marshal(t, m))
	wantErrorAt(t, errs, "/execution/concurrency")

	m["execution"] = map[string]any{"concurrency": 17}
	_, errs = parseManifest(marshal(t, m))
	wantErrorAt(t, errs, "/execution/concurrency")

	m["execution"] = map[string]any{"concurrency": 16, "caseTimeout": "0s"}
	_, errs = parseManifest(marshal(t, m))
	wantErrorAt(t, errs, "/execution/caseTimeout")
}

func TestParseManifestRedactionRulesetMustBeCarried(t *testing.T) {
	m := baseManifest()
	m["redaction"] = map[string]any{"ruleset": 99}
	parsed, errs := parseManifest(marshal(t, m))
	wantNoErrors(t, errs)
	errs = validateManifestRules(parsed)
	wantErrorAt(t, errs, "/redaction/ruleset")

	m["redaction"] = map[string]any{"ruleset": 1, "storeTranscripts": false}
	parsed, errs = parseManifest(marshal(t, m))
	wantNoErrors(t, errs)
	wantNoErrors(t, validateManifestRules(parsed))
}

func TestClampBudgetMinOfManifestAndCeiling(t *testing.T) {
	m, errs := parseManifest(marshal(t, baseManifest()))
	wantNoErrors(t, errs)

	// No gateway budget: the ceiling is the cap.
	limits := Limits{TokenCap: 200_000, CostCapMicros: 5_000_000}
	got := clampBudget(m, limits)
	if got.TokenCap != 200_000 || got.CostCapMicros != 5_000_000 {
		t.Fatalf("default clamp: %+v", got)
	}

	// Under the ceiling: the manifest wins.
	m2 := baseManifest()
	m2["gateway"] = map[string]any{"budget": map[string]any{"tokenCap": 100, "costCapMicros": 250}}
	m2m, errs := parseManifest(marshal(t, m2))
	wantNoErrors(t, errs)
	got = clampBudget(m2m, limits)
	if got.TokenCap != 100 || got.CostCapMicros != 250 {
		t.Fatalf("manifest clamp: %+v", got)
	}

	// Over the ceiling: the ceiling wins (fail closed).
	m3 := baseManifest()
	m3["gateway"] = map[string]any{"budget": map[string]any{"tokenCap": 10_000_000, "costCapMicros": 9_000_000}}
	m3m, errs := parseManifest(marshal(t, m3))
	wantNoErrors(t, errs)
	got = clampBudget(m3m, limits)
	if got.TokenCap != 200_000 || got.CostCapMicros != 5_000_000 {
		t.Fatalf("ceiling clamp: %+v", got)
	}
}

func TestParseManifestBaselineOptional(t *testing.T) {
	m := baseManifest()
	m["baseline"] = map[string]any{"releaseDigest": validDigest2}
	parsed, errs := parseManifest(marshal(t, m))
	wantNoErrors(t, errs)
	if parsed.Baseline == nil || parsed.Baseline.Ref() != validDigest2 {
		t.Fatalf("baseline: %+v", parsed.Baseline)
	}
}
