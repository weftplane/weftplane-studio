// Delta reports (§4.3): per-case baseline-vs-candidate pass/fail with
// regression/improvement counts per grader and per tag, and per-case
// flakiness from intra-run repeats. Absence is first-class: a case (or
// case×grader pair) with no rows on one side is absent there and is
// excluded from the counts — a verdict is never claimed from data that
// did not run.
package runs

import (
	"sort"

	"github.com/weftplane/weftplane-studio/internal/store"
)

// DeltaReport is the compare response body (openapi DeltaReport).
type DeltaReport struct {
	CandidateRunID string                `json:"candidateRunId"`
	BaselineRunID  string                `json:"baselineRunId"`
	PerCase        []DeltaCase           `json:"perCase"`
	Counts         DeltaCounts           `json:"counts"`
	PerGrader      map[string]DeltaSwing `json:"perGrader"`
	PerTag         map[string]DeltaSwing `json:"perTag,omitempty"`
}

// DeltaCase is one case's comparison row.
type DeltaCase struct {
	CaseID    string   `json:"caseId"`
	Baseline  string   `json:"baseline"`
	Candidate string   `json:"candidate"`
	Delta     int      `json:"delta"`
	Flakiness *float64 `json:"flakiness,omitempty"`
}

// DeltaCounts aggregates the per-case rows.
type DeltaCounts struct {
	Improvements int `json:"improvements"`
	Regressions  int `json:"regressions"`
	Unchanged    int `json:"unchanged"`
}

// DeltaSwing is one grader's or tag's regression/improvement tally.
type DeltaSwing struct {
	Improvements int `json:"improvements"`
	Regressions  int `json:"regressions"`
}

const (
	verdictPass   = "pass"
	verdictFail   = "fail"
	verdictAbsent = "absent"
)

// BuildDeltaReport computes the comparison of a candidate run against a
// baseline run from their full result sets. tags maps caseId → eval-set
// tags for the per-tag counts (nil skips per-tag).
func BuildDeltaReport(candidateRunID, baselineRunID string, candidate, baseline []store.RunResultRow, tags map[string][]string) *DeltaReport {
	cand := caseVerdicts(candidate)
	base := caseVerdicts(baseline)
	candGrader := graderVerdicts(candidate)
	baseGrader := graderVerdicts(baseline)
	candFlaky := flakiness(candidate)

	caseIDs := make([]string, 0, len(cand)+len(base))
	seen := map[string]bool{}
	for id := range cand {
		if !seen[id] {
			seen[id] = true
			caseIDs = append(caseIDs, id)
		}
	}
	for id := range base {
		if !seen[id] {
			seen[id] = true
			caseIDs = append(caseIDs, id)
		}
	}
	sort.Strings(caseIDs)

	report := &DeltaReport{
		CandidateRunID: candidateRunID,
		BaselineRunID:  baselineRunID,
		PerCase:        make([]DeltaCase, 0, len(caseIDs)),
		PerGrader:      map[string]DeltaSwing{},
		PerTag:         map[string]DeltaSwing{},
	}

	for _, id := range caseIDs {
		b, hasB := base[id]
		c, hasC := cand[id]
		row := DeltaCase{CaseID: id, Baseline: verdictAbsent, Candidate: verdictAbsent}
		if hasB {
			row.Baseline = boolVerdict(b)
		}
		if hasC {
			row.Candidate = boolVerdict(c)
		}
		if hasB && hasC {
			row.Delta = boolDelta(c) - boolDelta(b)
			switch {
			case row.Delta > 0:
				report.Counts.Improvements++
			case row.Delta < 0:
				report.Counts.Regressions++
			default:
				report.Counts.Unchanged++
			}
		}
		if f, ok := candFlaky[id]; ok {
			row.Flakiness = &f
		}
		report.PerCase = append(report.PerCase, row)

		if !hasB || !hasC {
			continue
		}
		for _, g := range graderIDs(candidate, baseline) {
			bOK, hasBG := baseGrader[g][id]
			cOK, hasCG := candGrader[g][id]
			if !hasBG || !hasCG {
				continue
			}
			if cOK && !bOK {
				report.PerGrader[g] = DeltaSwing{
					Improvements: report.PerGrader[g].Improvements + 1,
					Regressions:  report.PerGrader[g].Regressions,
				}
			} else if !cOK && bOK {
				report.PerGrader[g] = DeltaSwing{
					Improvements: report.PerGrader[g].Improvements,
					Regressions:  report.PerGrader[g].Regressions + 1,
				}
			}
		}
		if tags != nil {
			for _, tag := range tags[id] {
				s := report.PerTag[tag]
				switch {
				case row.Delta > 0:
					s.Improvements++
				case row.Delta < 0:
					s.Regressions++
				}
				report.PerTag[tag] = s
			}
		}
	}
	return report
}

// graderIDs lists the distinct grader ids across both result sets in a
// stable order.
func graderIDs(candidate, baseline []store.RunResultRow) []string {
	seen := map[string]bool{}
	var out []string
	for _, rows := range [][]store.RunResultRow{candidate, baseline} {
		for _, r := range rows {
			if !seen[r.GraderID] {
				seen[r.GraderID] = true
				out = append(out, r.GraderID)
			}
		}
	}
	sort.Strings(out)
	return out
}

// caseVerdicts reduces a result set to caseId → pass: a case passes when
// every row on it passed (all graders, all attempts).
func caseVerdicts(rows []store.RunResultRow) map[string]bool {
	out := map[string]bool{}
	for _, r := range rows {
		prev, seen := out[r.CaseID]
		if !seen {
			out[r.CaseID] = r.Passed
			continue
		}
		out[r.CaseID] = prev && r.Passed
	}
	return out
}

// graderVerdicts reduces a result set to (graderId, caseId) → pass.
func graderVerdicts(rows []store.RunResultRow) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for _, r := range rows {
		if out[r.GraderID] == nil {
			out[r.GraderID] = map[string]bool{}
		}
		prev, seen := out[r.GraderID][r.CaseID]
		if !seen {
			out[r.GraderID][r.CaseID] = r.Passed
			continue
		}
		out[r.GraderID][r.CaseID] = prev && r.Passed
	}
	return out
}

// flakiness computes, per case, the variance of the per-attempt pass
// indicator on one run's rows. An attempt passes when all of its grader
// rows passed; a single attempt has zero variance.
func flakiness(rows []store.RunResultRow) map[string]float64 {
	attempts := map[string]map[int]bool{}
	maxAttempt := map[string]int{}
	for _, r := range rows {
		if attempts[r.CaseID] == nil {
			attempts[r.CaseID] = map[int]bool{}
		}
		prev, seen := attempts[r.CaseID][r.Attempt]
		if !seen {
			attempts[r.CaseID][r.Attempt] = r.Passed
		} else {
			attempts[r.CaseID][r.Attempt] = prev && r.Passed
		}
		if r.Attempt > maxAttempt[r.CaseID] {
			maxAttempt[r.CaseID] = r.Attempt
		}
	}
	out := map[string]float64{}
	for caseID, per := range attempts {
		n := maxAttempt[caseID]
		if n <= 1 {
			out[caseID] = 0
			continue
		}
		var sum float64
		for a := 1; a <= n; a++ {
			passed := per[a] // absent attempt reads as failed
			if passed {
				sum++
			}
		}
		mean := sum / float64(n)
		var acc float64
		for a := 1; a <= n; a++ {
			v := 0.0
			if per[a] {
				v = 1.0
			}
			acc += (v - mean) * (v - mean)
		}
		out[caseID] = acc / float64(n)
	}
	return out
}

func boolVerdict(passed bool) string {
	if passed {
		return verdictPass
	}
	return verdictFail
}

func boolDelta(passed bool) int {
	if passed {
		return 1
	}
	return 0
}
