package runs

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/weftplane/weftplane-studio/internal/redaction"
	"github.com/weftplane/weftplane-studio/internal/store"
)

func persistManifest(ruleset int, storeTranscripts bool) []byte {
	return []byte(`{"candidate":{"draftRevision":"rev-1"},"evalSet":{"id":"` + testSetID +
		`","version":2},"graders":["exact-match"],"redaction":{"ruleset":` +
		strconv.Itoa(ruleset) + `,"storeTranscripts":` + strconv.FormatBool(storeTranscripts) + `}}`)
}

func newPersistRun(t *testing.T, f *fakeBackend, manifest []byte) {
	t.Helper()
	f.runs[runKey(testWorkspace, testRunID)] = store.RunRow{
		ID: testRunID, WorkspaceID: testWorkspace, Manifest: manifest,
		Status: store.RunRunning, FailureModifier: store.FailureModifierNone,
	}
}

func TestPersistRedactsTranscriptBodies(t *testing.T) {
	f := newFakeBackend()
	newPersistRun(t, f, persistManifest(redaction.RulesetVersion, true))
	p := NewPersister(f, 16<<10)

	err := p.RecordCase(context.Background(), testWorkspace, testRunID, CaseOutcome{
		CaseID:    "case-1",
		DataClass: "public",
		Results:   []ResultInput{{GraderID: "exact-match", Attempt: 1, Score: 1, Passed: true, Reason: "token sk-abcdef1234567890abcd"}},
		Transcript: []MessageInput{
			{Seq: 1, Role: "user", Body: "auth: Bearer abc123def456 and key sk-abcdef1234567890abcd"},
		},
	})
	if err != nil {
		t.Fatalf("record: %v", err)
	}
	if len(f.recorded) != 1 {
		t.Fatalf("want one record, got %d", len(f.recorded))
	}
	params := f.recorded[0]
	if len(params.Transcript) != 1 {
		t.Fatalf("want one transcript message, got %d", len(params.Transcript))
	}
	body := params.Transcript[0].Body
	if strings.Contains(body, "sk-abcdef1234567890abcd") || strings.Contains(body, "Bearer abc123def456") {
		t.Fatalf("raw secret survived: %q", body)
	}
	if params.Transcript[0].Ruleset != redaction.RulesetVersion {
		t.Fatalf("ruleset stamp: %d", params.Transcript[0].Ruleset)
	}
	// Grader prose is re-redacted at the last gate regardless of what
	// the grader already did.
	if len(params.Results) != 1 || strings.Contains(params.Results[0].Reason, "sk-abcdef1234567890abcd") {
		t.Fatalf("reason not redacted: %+v", params.Results)
	}
}

func TestPersistRefusesUnknownDataClassWithoutPartialWrite(t *testing.T) {
	f := newFakeBackend()
	newPersistRun(t, f, persistManifest(redaction.RulesetVersion, true))
	p := NewPersister(f, 16<<10)

	err := p.RecordCase(context.Background(), testWorkspace, testRunID, CaseOutcome{
		CaseID:     "case-1",
		DataClass:  "top-secret",
		Results:    []ResultInput{{GraderID: "exact-match", Attempt: 1, Passed: true}},
		Transcript: []MessageInput{{Seq: 1, Role: "user", Body: "hello"}},
	})
	refused, ok := ErrIsCaseRefused(err)
	if !ok {
		t.Fatalf("want CaseRefused, got %v", err)
	}
	if !errors.Is(refused.Err, redaction.ErrDataClass) {
		t.Fatalf("want ErrDataClass, got %v", refused.Err)
	}
	if refused.CaseID != "case-1" {
		t.Fatalf("case: %q", refused.CaseID)
	}
	if len(f.recorded) != 0 {
		t.Fatalf("partial persist: %d records landed", len(f.recorded))
	}
}

func TestPersistRefusesUncarriedRuleset(t *testing.T) {
	f := newFakeBackend()
	newPersistRun(t, f, persistManifest(99, true))
	p := NewPersister(f, 16<<10)

	err := p.RecordCase(context.Background(), testWorkspace, testRunID, CaseOutcome{
		CaseID:    "case-1",
		DataClass: "public",
		Results:   []ResultInput{{GraderID: "exact-match", Attempt: 1, Passed: true}},
	})
	refused, ok := ErrIsCaseRefused(err)
	if !ok {
		t.Fatalf("want CaseRefused, got %v", err)
	}
	if !errors.Is(refused.Err, redaction.ErrRulesetNotCarried) {
		t.Fatalf("want ErrRulesetNotCarried, got %v", refused.Err)
	}
	if len(f.recorded) != 0 {
		t.Fatalf("uncarried ruleset persisted: %d records", len(f.recorded))
	}
}

func TestPersistHonorsStoreTranscriptsOptOut(t *testing.T) {
	f := newFakeBackend()
	newPersistRun(t, f, persistManifest(redaction.RulesetVersion, false))
	p := NewPersister(f, 16<<10)

	err := p.RecordCase(context.Background(), testWorkspace, testRunID, CaseOutcome{
		CaseID:     "case-1",
		DataClass:  "public",
		Results:    []ResultInput{{GraderID: "exact-match", Attempt: 1, Passed: true}},
		Transcript: []MessageInput{{Seq: 1, Role: "user", Body: "never stored"}},
	})
	if err != nil {
		t.Fatalf("record: %v", err)
	}
	if len(f.recorded) != 1 || len(f.recorded[0].Transcript) != 0 {
		t.Fatalf("transcript stored despite opt-out: %+v", f.recorded)
	}
}

func TestPersistAppliesTranscriptCap(t *testing.T) {
	f := newFakeBackend()
	newPersistRun(t, f, persistManifest(redaction.RulesetVersion, true))
	p := NewPersister(f, 32)

	long := strings.Repeat("a", 200)
	err := p.RecordCase(context.Background(), testWorkspace, testRunID, CaseOutcome{
		CaseID:     "case-1",
		DataClass:  "public",
		Results:    []ResultInput{{GraderID: "exact-match", Attempt: 1, Passed: true}},
		Transcript: []MessageInput{{Seq: 1, Role: "user", Body: long}},
	})
	if err != nil {
		t.Fatalf("record: %v", err)
	}
	msg := f.recorded[0].Transcript[0]
	if !msg.Truncated {
		t.Fatalf("cap not applied: %+v", msg)
	}
	// The stored body is the truncated redacted text; CharCount counts
	// the stored body's runes.
	if len(msg.Body) > 32 || msg.CharCount != len([]rune(msg.Body)) {
		t.Fatalf("stored body: %+v", msg)
	}
}

func TestPersistPropagatesMissingRun(t *testing.T) {
	f := newFakeBackend()
	p := NewPersister(f, 16<<10)
	err := p.RecordCase(context.Background(), testWorkspace, testRunID, CaseOutcome{CaseID: "case-1"})
	if !errors.Is(err, store.ErrRunNotFound) {
		t.Fatalf("want ErrRunNotFound, got %v", err)
	}
}
