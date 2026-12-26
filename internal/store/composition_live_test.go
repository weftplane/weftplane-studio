package store

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

// Live-postgres regressions for the draft/workflow keyset pagination: the
// first page (empty cursor) must bind NULL for the keyset leg — an
// empty-string bind hits ''::uuid and the server refuses it (22P02).
// Skipped without STUDIO_TEST_DATABASE_URL, per runs_live_test.go.

const (
	listDraftsWorkspace    = "01990e00-0000-7000-8000-00000000c0df"
	listWorkflowsWorkspace = "01990e00-0000-7000-8000-00000000c0e0"
)

var listDraftIDs = [3]string{
	"cccccccc-0000-7000-8000-000000000001",
	"cccccccc-0000-7000-8000-000000000002",
	"cccccccc-0000-7000-8000-000000000003",
}

func cleanupCompositionLive(t *testing.T, ctx context.Context, st *Store) {
	t.Helper()
	if _, err := st.Pool.Exec(ctx,
		`delete from studio.draft_revisions where workspace_id = $1`, listDraftsWorkspace); err != nil {
		t.Fatalf("clear draft revisions: %v", err)
	}
	if _, err := st.Pool.Exec(ctx,
		`delete from studio.drafts where workspace_id = $1`, listDraftsWorkspace); err != nil {
		t.Fatalf("clear drafts: %v", err)
	}
	if _, err := st.Pool.Exec(ctx,
		`delete from studio.workflow_revisions where workflow_id in (
			select id from studio.workflows where workspace_id = $1)`, listWorkflowsWorkspace); err != nil {
		t.Fatalf("clear workflow revisions: %v", err)
	}
	if _, err := st.Pool.Exec(ctx,
		`delete from studio.workflows where workspace_id = $1`, listWorkflowsWorkspace); err != nil {
		t.Fatalf("clear workflows: %v", err)
	}
}

func TestListDraftsFirstPageAndCursor(t *testing.T) {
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
	cleanupCompositionLive(t, ctx, st)
	defer cleanupCompositionLive(t, ctx, st)

	base := time.Now().UTC().Truncate(time.Second)
	for i, id := range listDraftIDs {
		if _, err := st.CreateDraft(ctx, CreateDraftParams{
			ID: id, WorkspaceID: listDraftsWorkspace, Name: fmt.Sprintf("draft-%d", i),
			Status: "draft", CreatedBy: "drafts-live-test",
			CreatedAt:    base.Add(time.Duration(i-3) * time.Minute),
			EvalSetRefs:  []byte(`[]`),
			RevisionHash: fmt.Sprintf("sha256:%064x", i+1),
			RevisionBody: []byte(`{"schemaVersion":1}`),
		}); err != nil {
			t.Fatalf("seed draft %s: %v", id, err)
		}
	}

	page1, next, err := st.ListDrafts(ctx, listDraftsWorkspace, "", 2)
	if err != nil {
		t.Fatalf("first page: %v", err)
	}
	if len(page1) != 2 || next == "" {
		t.Fatalf("first page = %d rows, next %q; want 2 rows and a cursor", len(page1), next)
	}
	if page1[0].ID != listDraftIDs[2] || page1[1].ID != listDraftIDs[1] {
		t.Fatalf("first page order %s,%s; want newest two", page1[0].ID, page1[1].ID)
	}

	page2, next2, err := st.ListDrafts(ctx, listDraftsWorkspace, next, 2)
	if err != nil {
		t.Fatalf("cursor page: %v", err)
	}
	if len(page2) != 1 || page2[0].ID != listDraftIDs[0] {
		t.Fatalf("cursor page = %+v; want only the oldest draft", page2)
	}
	if next2 != "" {
		t.Fatalf("cursor page must end the set, got next %q", next2)
	}
}

func TestListWorkflowsFirstPageAndCursor(t *testing.T) {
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
	cleanupCompositionLive(t, ctx, st)
	defer cleanupCompositionLive(t, ctx, st)

	base := time.Now().UTC().Truncate(time.Second)
	var ids [3]string
	for i := range ids {
		row, err := st.CreateWorkflow(ctx, CreateWorkflowParams{
			WorkspaceID: listWorkflowsWorkspace, Name: fmt.Sprintf("workflow-%d", i),
			CreatedBy:    "workflows-live-test",
			RevisionHash: fmt.Sprintf("sha256:%064x", 100+i),
			Spec:         []byte(`{}`),
			At:           base.Add(time.Duration(i-3) * time.Minute),
		})
		if err != nil {
			t.Fatalf("seed workflow %d: %v", i, err)
		}
		ids[i] = row.ID
	}

	page1, next, err := st.ListWorkflows(ctx, listWorkflowsWorkspace, "", 2)
	if err != nil {
		t.Fatalf("first page: %v", err)
	}
	if len(page1) != 2 || next == "" {
		t.Fatalf("first page = %d rows, next %q; want 2 rows and a cursor", len(page1), next)
	}
	if page1[0].ID != ids[2] || page1[1].ID != ids[1] {
		t.Fatalf("first page order %s,%s; want newest two", page1[0].ID, page1[1].ID)
	}

	page2, next2, err := st.ListWorkflows(ctx, listWorkflowsWorkspace, next, 2)
	if err != nil {
		t.Fatalf("cursor page: %v", err)
	}
	if len(page2) != 1 || page2[0].ID != ids[0] {
		t.Fatalf("cursor page = %+v; want only the oldest workflow", page2)
	}
	if next2 != "" {
		t.Fatalf("cursor page must end the set, got next %q", next2)
	}
}
