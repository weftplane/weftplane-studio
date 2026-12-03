package store

import (
	"context"
	"os"
	"testing"
	"time"
)

// Live-postgres regressions for the run keyset pagination: the FIRST page
// (empty cursor) must bind NULL for the keyset leg — an empty-string bind
// hits ''::uuid and the server refuses it (22P02 invalid input syntax),
// 500ing every first page. Skipped without STUDIO_TEST_DATABASE_URL, per
// the evalsets_live_test.go pattern.

const listRunsWorkspace = "01990e00-0000-7000-8000-00000000c0de"

var listRunsIDs = [3]string{
	"aaaaaaaa-0000-7000-8000-000000000001",
	"aaaaaaaa-0000-7000-8000-000000000002",
	"aaaaaaaa-0000-7000-8000-000000000003",
}

func seedListRuns(t *testing.T, ctx context.Context, st *Store) time.Time {
	t.Helper()
	if _, err := st.Pool.Exec(ctx,
		`delete from studio.run_results where run_id::text like 'aaaaaaaa-0000-7000-8000-%'`); err != nil {
		t.Fatalf("clear results: %v", err)
	}
	if _, err := st.Pool.Exec(ctx,
		`delete from studio.runs where workspace_id = $1`, listRunsWorkspace); err != nil {
		t.Fatalf("clear runs: %v", err)
	}
	base := time.Now().UTC().Truncate(time.Second)
	for i, id := range listRunsIDs {
		if _, err := st.Pool.Exec(ctx, `insert into studio.runs
			(id, workspace_id, manifest, candidate_ref, status, incomplete, created_by, created_at)
			values ($1, $2, '{}'::jsonb, 'runs-live-test-candidate', 'succeeded', false, 'runs-live-test', $3)`,
			id, listRunsWorkspace,
			base.Add(time.Duration(i-3)*time.Minute)); err != nil {
			t.Fatalf("seed run %s: %v", id, err)
		}
	}
	return base
}

func cleanupListRuns(t *testing.T, ctx context.Context, st *Store) {
	t.Helper()
	if _, err := st.Pool.Exec(ctx,
		`delete from studio.run_results where run_id::text like 'aaaaaaaa-0000-7000-8000-%'`); err != nil {
		t.Fatalf("cleanup results: %v", err)
	}
	if _, err := st.Pool.Exec(ctx,
		`delete from studio.runs where workspace_id = $1`, listRunsWorkspace); err != nil {
		t.Fatalf("cleanup runs: %v", err)
	}
}

func TestListRunsFirstPageAndCursor(t *testing.T) {
	dsn := os.Getenv("STUDIO_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("STUDIO_TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st, err := New(ctx, dsn)
	if err != nil {
		t.Fatalf("store dial: %v", err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	seedListRuns(t, ctx, st)
	defer cleanupListRuns(t, ctx, st)

	page1, next, err := st.ListRuns(ctx, listRunsWorkspace, "", 2)
	if err != nil {
		t.Fatalf("first page: %v", err)
	}
	if len(page1) != 2 || next == "" {
		t.Fatalf("first page = %d rows, next %q; want 2 rows and a cursor", len(page1), next)
	}
	if page1[0].ID != listRunsIDs[2] || page1[1].ID != listRunsIDs[1] {
		t.Fatalf("first page order %s,%s; want newest two", page1[0].ID, page1[1].ID)
	}

	page2, next2, err := st.ListRuns(ctx, listRunsWorkspace, next, 2)
	if err != nil {
		t.Fatalf("cursor page: %v", err)
	}
	if len(page2) != 1 || page2[0].ID != listRunsIDs[0] {
		t.Fatalf("cursor page = %+v; want only the oldest run", page2)
	}
	if next2 != "" {
		t.Fatalf("cursor page must end the set, got next %q", next2)
	}
}

func TestListRunResultsFirstPageAndCursor(t *testing.T) {
	dsn := os.Getenv("STUDIO_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("STUDIO_TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st, err := New(ctx, dsn)
	if err != nil {
		t.Fatalf("store dial: %v", err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	base := seedListRuns(t, ctx, st)
	defer cleanupListRuns(t, ctx, st)

	runID := listRunsIDs[0]
	if _, err := st.Pool.Exec(ctx, `insert into studio.run_results
		(id, run_id, case_id, grader_id, attempt, score, passed, reason, latency_ms, recorded_at)
		values ($1, $2, 'case-a', 'llm-judge', 1, 1.0, true, '', 100, $3)`,
		"bbbbbbbb-0000-7000-8000-000000000001", runID, base.Add(-2*time.Minute)); err != nil {
		t.Fatalf("seed result 1: %v", err)
	}
	if _, err := st.Pool.Exec(ctx, `insert into studio.run_results
		(id, run_id, case_id, grader_id, attempt, score, passed, reason, latency_ms, recorded_at)
		values ($1, $2, 'case-b', 'llm-judge', 1, 0.0, false, '', 200, $3)`,
		"bbbbbbbb-0000-7000-8000-000000000002", runID, base.Add(-1*time.Minute)); err != nil {
		t.Fatalf("seed result 2: %v", err)
	}

	page1, next, err := st.ListRunResults(ctx, runID, "", 1)
	if err != nil {
		t.Fatalf("first page: %v", err)
	}
	if len(page1) != 1 || next == "" {
		t.Fatalf("first page = %d rows, next %q; want 1 row and a cursor", len(page1), next)
	}
	page2, next2, err := st.ListRunResults(ctx, runID, next, 1)
	if err != nil {
		t.Fatalf("cursor page: %v", err)
	}
	if len(page2) != 1 || page2[0].ID != "bbbbbbbb-0000-7000-8000-000000000001" {
		t.Fatalf("cursor page = %+v; want the older result", page2)
	}
	if next2 != "" {
		t.Fatalf("cursor page must end the set, got next %q", next2)
	}
}
