package runs

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/weftplane/weftplane-studio/internal/redaction"
	"github.com/weftplane/weftplane-studio/internal/store"
)

const runsBase = "/v1/workspaces/" + testWorkspace

// mustRun is a stored queued run for read/cancel paths.
func mustRun(t *testing.T) store.RunRow {
	t.Helper()
	return store.RunRow{
		ID: testRunID, WorkspaceID: testWorkspace,
		Manifest:        marshal(t, baseManifest()),
		CandidateRef:    validDigest,
		Status:          store.RunQueued,
		FailureModifier: store.FailureModifierNone,
		AppliedBudget:   []byte(`{"tokenCap":200000,"costCapMicros":5000000}`),
	}
}

// problemType extracts the rendered problem type slug.
func problemType(t *testing.T, body []byte) string {
	t.Helper()
	var p struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		t.Fatalf("problem body: %v (%s)", err, body)
	}
	return strings.TrimPrefix(p.Type, "https://weftplane.io/problems/")
}

func TestSubmitAcceptsAndClamps(t *testing.T) {
	s := newRunsStack(t, "author", nil)
	body := baseManifest()
	body["gateway"] = map[string]any{
		"leaseAudience": "anything",
		"budget":        map[string]any{"tokenCap": 10_000_000, "costCapMicros": 100},
	}
	rec := s.do(t, http.MethodPost, runsBase+"/runs", marshal(t, body), nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status: %d body %s", rec.Code, rec.Body.String())
	}
	var accepted struct {
		RunID  string `json:"runId"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &accepted); err != nil {
		t.Fatalf("body: %v", err)
	}
	if accepted.Status != "queued" || accepted.RunID == "" {
		t.Fatalf("accepted: %+v", accepted)
	}
	row := s.backend.runs[runKey(testWorkspace, accepted.RunID)]
	if row.Status != "queued" {
		t.Fatalf("stored status: %q", row.Status)
	}
	var applied struct {
		TokenCap      int64 `json:"tokenCap"`
		CostCapMicros int64 `json:"costCapMicros"`
	}
	if err := json.Unmarshal(row.AppliedBudget, &applied); err != nil {
		t.Fatalf("applied: %v", err)
	}
	// Over-ceiling token cap clamps to the platform ceiling; the
	// under-ceiling cost cap rides as requested. The lease audience is
	// ignored and the manifest stored verbatim.
	if applied.TokenCap != 200_000 || applied.CostCapMicros != 100 {
		t.Fatalf("applied budget: %+v", applied)
	}
	if row.CandidateRef != validDigest {
		t.Fatalf("candidate: %q", row.CandidateRef)
	}
	if !strings.Contains(string(row.Manifest), "leaseAudience") {
		t.Fatal("manifest must be stored verbatim")
	}
}

func TestSubmitInvalidManifest422WithPointers(t *testing.T) {
	s := newRunsStack(t, "author", nil)
	body := baseManifest()
	body["graders"] = []any{"no-such-grader"}
	body["sneaky"] = true
	rec := s.do(t, http.MethodPost, runsBase+"/runs", marshal(t, body), nil)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status: %d body %s", rec.Code, rec.Body.String())
	}
	if got := problemType(t, rec.Body.Bytes()); got != "studio-manifest-invalid" {
		t.Fatalf("problem type: %s (%s)", got, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "/graders/0") || !strings.Contains(rec.Body.String(), "/sneaky") {
		t.Fatalf("want field pointers: %s", rec.Body.String())
	}
}

func TestSubmitSensitiveEvalSetDemandsAck(t *testing.T) {
	s := newRunsStack(t, "author", nil)
	s.backend.evalSet.Body = []byte(`{"cases":[{"caseId":"case-1","dataClass":"sensitive"}]}`)

	rec := s.do(t, http.MethodPost, runsBase+"/runs", marshal(t, baseManifest()), nil)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status: %d body %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "/ackSensitiveCases") {
		t.Fatalf("want ack pointer: %s", rec.Body.String())
	}

	body := baseManifest()
	body["ackSensitiveCases"] = true
	rec = s.do(t, http.MethodPost, runsBase+"/runs", marshal(t, body), nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("acknowledged status: %d body %s", rec.Code, rec.Body.String())
	}
}

func TestSubmitDraftEvalSetVersionRejected(t *testing.T) {
	s := newRunsStack(t, "author", nil)
	s.backend.evalSet.Status = "draft"
	rec := s.do(t, http.MethodPost, runsBase+"/runs", marshal(t, baseManifest()), nil)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status: %d body %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "/evalSet") {
		t.Fatalf("want evalSet pointer: %s", rec.Body.String())
	}
}

func TestSubmitUnknownEvalSetRejected(t *testing.T) {
	s := newRunsStack(t, "author", nil)
	s.backend.evalSet.SetID = ""
	rec := s.do(t, http.MethodPost, runsBase+"/runs", marshal(t, baseManifest()), nil)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status: %d body %s", rec.Code, rec.Body.String())
	}
}

func TestSubmitRunLimit429(t *testing.T) {
	s := newRunsStack(t, "author", nil)
	s.backend.active = 3
	rec := s.do(t, http.MethodPost, runsBase+"/runs", marshal(t, baseManifest()), nil)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status: %d body %s", rec.Code, rec.Body.String())
	}
	if got := problemType(t, rec.Body.Bytes()); got != "studio-run-limit" {
		t.Fatalf("problem type: %s", got)
	}

	// Queued runs consume no slot: one below the cap admits the submit.
	s.backend.active = 2
	rec = s.do(t, http.MethodPost, runsBase+"/runs", marshal(t, baseManifest()), nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("below cap status: %d", rec.Code)
	}
}

func TestSubmitIdempotencyReplay(t *testing.T) {
	s := newRunsStack(t, "author", nil)
	raw := marshal(t, baseManifest())
	headers := map[string]string{"Idempotency-Key": "key-1"}

	first := s.do(t, http.MethodPost, runsBase+"/runs", raw, headers)
	if first.Code != http.StatusAccepted {
		t.Fatalf("first: %d", first.Code)
	}
	second := s.do(t, http.MethodPost, runsBase+"/runs", raw, headers)
	if second.Code != http.StatusAccepted || second.Body.String() != first.Body.String() {
		t.Fatalf("replay: %d %s vs %s", second.Code, second.Body.String(), first.Body.String())
	}
	if len(s.backend.runs) != 1 {
		t.Fatalf("replay created a second run: %d", len(s.backend.runs))
	}

	// Same key, different bytes: a conflict, not a replay.
	other := append([]byte(nil), raw...)
	other[0] = '{'
	other = append(other, ' ')
	third := s.do(t, http.MethodPost, runsBase+"/runs", other, headers)
	if third.Code != http.StatusConflict {
		t.Fatalf("mismatched replay: %d", third.Code)
	}
}

func TestGetRunShape(t *testing.T) {
	s := newRunsStack(t, "author", nil)
	s.backend.runs[runKey(testWorkspace, testRunID)] = mustRun(t)
	rec := s.do(t, http.MethodGet, runsBase+"/runs/"+testRunID, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status: %d body %s", rec.Code, rec.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("body: %v", err)
	}
	if got["status"] != "queued" || got["failure_modifier"] != "none" {
		t.Fatalf("run: %v", got)
	}
	if got["manifest"] == nil {
		t.Fatal("manifest must ride the response verbatim")
	}
}

func TestResultsEndpoint(t *testing.T) {
	s := newRunsStack(t, "viewer", nil)
	s.backend.runs[runKey(testWorkspace, testRunID)] = mustRun(t)
	s.backend.resultRows = []store.RunResultRow{
		{CaseID: "case-1", GraderID: "exact-match", Attempt: 1, Score: 1, Passed: true},
	}
	rec := s.do(t, http.MethodGet, runsBase+"/runs/"+testRunID+"/results", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status: %d", rec.Code)
	}
	var got struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("body: %v", err)
	}
	if len(got.Items) != 1 || got.Items[0]["caseId"] != "case-1" {
		t.Fatalf("items: %v", got.Items)
	}
}

func TestTranscriptServesRedactedOnly(t *testing.T) {
	s := newRunsStack(t, "author", nil)
	s.backend.runs[runKey(testWorkspace, testRunID)] = mustRun(t)
	s.backend.transcript = []store.TranscriptRow{{
		RunID: testRunID, CaseID: "case-1", Seq: 1, Role: "user",
		Body: "[REDACTED]", CharCount: 10, Ruleset: redaction.RulesetVersion,
	}}

	rec := s.do(t, http.MethodGet, runsBase+"/runs/"+testRunID+"/transcripts/case-1", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status: %d", rec.Code)
	}
	var got struct {
		RedactionRuleset int `json:"redactionRuleset"`
		Entries          []struct {
			BodyRedacted string `json:"bodyRedacted"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("body: %v", err)
	}
	if got.RedactionRuleset != redaction.RulesetVersion {
		t.Fatalf("ruleset: %d", got.RedactionRuleset)
	}
	if len(got.Entries) != 1 || got.Entries[0].BodyRedacted != "[REDACTED]" {
		t.Fatalf("entries: %+v", got.Entries)
	}

	// No stored transcript: 404, and never a raw-column fallback.
	s.backend.transcript = nil
	rec = s.do(t, http.MethodGet, runsBase+"/runs/"+testRunID+"/transcripts/case-1", nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("empty transcript status: %d", rec.Code)
	}
}

func TestCompareDeltaReport(t *testing.T) {
	s := newRunsStack(t, "author", nil)
	baseID := "018f0000-0000-7000-8000-000000000008"
	base := mustRun(t)
	base.ID = baseID
	s.backend.runs[runKey(testWorkspace, base.ID)] = base
	s.backend.runs[runKey(testWorkspace, testRunID)] = mustRun(t)
	s.backend.resultRows = []store.RunResultRow{
		{CaseID: "case-1", GraderID: "exact-match", Attempt: 1, Passed: true},
	}

	rec := s.do(t, http.MethodPost, runsBase+"/runs/"+testRunID+"/compare",
		[]byte(`{"baselineRunId":"`+baseID+`"}`), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status: %d body %s", rec.Code, rec.Body.String())
	}
	var report struct {
		CandidateRunID string `json:"candidateRunId"`
		BaselineRunID  string `json:"baselineRunId"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil {
		t.Fatalf("body: %v", err)
	}
	if report.CandidateRunID != testRunID || report.BaselineRunID != baseID {
		t.Fatalf("report: %+v", report)
	}

	// Missing baseline: 404.
	rec = s.do(t, http.MethodPost, runsBase+"/runs/"+testRunID+"/compare",
		[]byte(`{"baselineRunId":"018f0000-0000-7000-8000-000000000007"}`), nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing baseline: %d", rec.Code)
	}

	// Malformed body: 400.
	rec = s.do(t, http.MethodPost, runsBase+"/runs/"+testRunID+"/compare", []byte(`{}`), nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("malformed: %d", rec.Code)
	}
}

func TestCancelLifecycle(t *testing.T) {
	s := newRunsStack(t, "author", nil)
	s.backend.runs[runKey(testWorkspace, testRunID)] = mustRun(t)

	rec := s.do(t, http.MethodPost, runsBase+"/runs/"+testRunID+"/cancel", nil, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status: %d body %s", rec.Code, rec.Body.String())
	}
	var got struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("body: %v", err)
	}
	if got.Status != "cancelled" {
		t.Fatalf("status: %q", got.Status)
	}

	// Terminal runs are immutable: a second cancel is a conflict.
	rec = s.do(t, http.MethodPost, runsBase+"/runs/"+testRunID+"/cancel", nil, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("second cancel: %d body %s", rec.Code, rec.Body.String())
	}
	if got := problemType(t, rec.Body.Bytes()); got != "conflict" {
		t.Fatalf("problem type: %s", got)
	}
}

func TestViewerCannotSubmit(t *testing.T) {
	s := newRunsStack(t, "viewer", nil)
	rec := s.do(t, http.MethodPost, runsBase+"/runs", marshal(t, baseManifest()), nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status: %d body %s", rec.Code, rec.Body.String())
	}
}

func TestBadPathUUIDsRejected(t *testing.T) {
	s := newRunsStack(t, "author", nil)
	rec := s.do(t, http.MethodGet, runsBase+"/runs/not-a-uuid", nil, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status: %d", rec.Code)
	}
}
