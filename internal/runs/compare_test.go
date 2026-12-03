package runs

import (
	"testing"

	"github.com/weftplane/weftplane-studio/internal/store"
)

func row(caseID, grader string, attempt int, passed bool) store.RunResultRow {
	return store.RunResultRow{CaseID: caseID, GraderID: grader, Attempt: attempt, Passed: passed}
}

func verdictOf(report *DeltaReport, caseID string) DeltaCase {
	for _, c := range report.PerCase {
		if c.CaseID == caseID {
			return c
		}
	}
	return DeltaCase{}
}

func TestDeltaReportEmptyResultSets(t *testing.T) {
	report := BuildDeltaReport("cand", "base", nil, nil, nil)
	if len(report.PerCase) != 0 {
		t.Fatalf("want no cases, got %v", report.PerCase)
	}
	if report.Counts != (DeltaCounts{}) {
		t.Fatalf("want zero counts, got %+v", report.Counts)
	}
	if len(report.PerGrader) != 0 || len(report.PerTag) != 0 {
		t.Fatal("want empty grader/tag maps")
	}
}

func TestDeltaReportBasicSwings(t *testing.T) {
	candidate := []store.RunResultRow{
		row("case-a", "exact-match", 1, true),
		row("case-b", "exact-match", 1, false),
		row("case-c", "exact-match", 1, true),
	}
	baseline := []store.RunResultRow{
		row("case-a", "exact-match", 1, false),
		row("case-b", "exact-match", 1, false),
		row("case-c", "exact-match", 1, false),
	}
	report := BuildDeltaReport("cand", "base", candidate, baseline, nil)
	if report.Counts.Improvements != 2 || report.Counts.Regressions != 0 || report.Counts.Unchanged != 1 {
		t.Fatalf("counts: %+v", report.Counts)
	}
	if got := verdictOf(report, "case-a"); got.Delta != 1 || got.Candidate != verdictPass || got.Baseline != verdictFail {
		t.Fatalf("case-a: %+v", got)
	}
	if got := report.PerGrader["exact-match"]; got.Improvements != 2 {
		t.Fatalf("perGrader: %+v", got)
	}
}

func TestDeltaReportAbsentPairsExcludedFromCounts(t *testing.T) {
	// case-x ran only on the candidate, case-y only on the baseline:
	// both are absent on one side and count nowhere — a verdict is
	// never claimed from data that did not run.
	candidate := []store.RunResultRow{row("case-a", "exact-match", 1, true), row("case-x", "exact-match", 1, true)}
	baseline := []store.RunResultRow{row("case-a", "exact-match", 1, false), row("case-y", "exact-match", 1, false)}
	report := BuildDeltaReport("cand", "base", candidate, baseline, nil)
	if report.Counts.Improvements != 1 || report.Counts.Regressions != 0 || report.Counts.Unchanged != 0 {
		t.Fatalf("counts: %+v", report.Counts)
	}
	if got := verdictOf(report, "case-x"); got.Baseline != verdictAbsent || got.Candidate != verdictPass || got.Delta != 0 {
		t.Fatalf("case-x: %+v", got)
	}
	if got := verdictOf(report, "case-y"); got.Candidate != verdictAbsent || got.Baseline != verdictFail {
		t.Fatalf("case-y: %+v", got)
	}
	// case-a has rows on both sides, so its grader pair counts.
	if got := report.PerGrader["exact-match"]; got.Improvements != 1 || got.Regressions != 0 {
		t.Fatalf("perGrader: %+v", got)
	}
}

func TestDeltaReportPerGraderAndPerTag(t *testing.T) {
	candidate := []store.RunResultRow{
		row("case-a", "exact-match", 1, true),
		row("case-a", "llm-judge", 1, false),
		row("case-b", "exact-match", 1, true),
		row("case-b", "llm-judge", 1, true),
	}
	baseline := []store.RunResultRow{
		row("case-a", "exact-match", 1, false),
		row("case-a", "llm-judge", 1, true),
		row("case-b", "exact-match", 1, false),
		row("case-b", "llm-judge", 1, false),
	}
	tags := map[string][]string{"case-a": {"triage"}, "case-b": {"triage", "slow"}}
	report := BuildDeltaReport("cand", "base", candidate, baseline, tags)
	if got := report.PerGrader["exact-match"]; got.Improvements != 2 {
		t.Fatalf("exact-match: %+v", got)
	}
	if got := report.PerGrader["llm-judge"]; got.Improvements != 1 || got.Regressions != 1 {
		t.Fatalf("llm-judge: %+v", got)
	}
	// case-a's grader rows disagree, so the case itself is a failure on
	// both sides: unchanged, and no tag swing accrues from it.
	if got := report.PerTag["triage"]; got.Improvements != 1 || got.Regressions != 0 {
		t.Fatalf("triage: %+v", got)
	}
	if got := report.PerTag["slow"]; got.Improvements != 1 {
		t.Fatalf("slow: %+v", got)
	}
}

func TestDeltaReportCasePassesOnlyWhenAllRowsPass(t *testing.T) {
	candidate := []store.RunResultRow{
		row("case-a", "exact-match", 1, true),
		row("case-a", "llm-judge", 1, false),
	}
	baseline := []store.RunResultRow{row("case-a", "exact-match", 1, false)}
	report := BuildDeltaReport("cand", "base", candidate, baseline, nil)
	if got := verdictOf(report, "case-a"); got.Candidate != verdictFail {
		t.Fatalf("one failing grader row must fail the case: %+v", got)
	}
}

func TestDeltaReportFlakiness(t *testing.T) {
	// Attempt 1 passed on both graders, attempt 2 failed one: the case
	// flipped between attempts on one run.
	candidate := []store.RunResultRow{
		row("case-a", "exact-match", 1, true),
		row("case-a", "llm-judge", 1, true),
		row("case-a", "exact-match", 2, true),
		row("case-a", "llm-judge", 2, false),
	}
	baseline := []store.RunResultRow{row("case-a", "exact-match", 1, false)}
	report := BuildDeltaReport("cand", "base", candidate, baseline, nil)
	got := verdictOf(report, "case-a")
	if got.Flakiness == nil || *got.Flakiness != 0.25 {
		t.Fatalf("flakiness: want 0.25, got %v", got.Flakiness)
	}

	stable := []store.RunResultRow{
		row("case-a", "exact-match", 1, true),
		row("case-a", "exact-match", 2, true),
	}
	report = BuildDeltaReport("cand", "base", stable, baseline, nil)
	if got := verdictOf(report, "case-a"); got.Flakiness == nil || *got.Flakiness != 0 {
		t.Fatalf("stable flakiness: want 0, got %v", got.Flakiness)
	}
}
