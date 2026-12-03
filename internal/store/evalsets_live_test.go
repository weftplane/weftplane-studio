package store

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

// TestEvalSetDraftVersionPublishedByEmpty is a live-postgres regression
// for the draft-version NULL scan: published_by is NULL until publish,
// and the row scan must coalesce it to "" (pgx v5 refuses NULL into a
// plain string). Skipped without STUDIO_TEST_DATABASE_URL.
func TestEvalSetDraftVersionPublishedByEmpty(t *testing.T) {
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

	ws := "01990e00-0000-7000-8000-00000000c0de"
	name := fmt.Sprintf("nullscan-%d", time.Now().UnixNano())
	v, err := st.CreateEvalSet(ctx, ws, name, "regression-test", []byte(`{"cases":[]}`))
	if err != nil {
		t.Fatalf("create draft: %v", err)
	}
	got, err := st.EvalSetVersion(ctx, ws, v.SetID, 1)
	if err != nil {
		t.Fatalf("fetch draft version: %v", err)
	}
	if got.Status != "draft" {
		t.Errorf("status = %q, want draft", got.Status)
	}
	if got.PublishedBy != "" {
		t.Errorf("PublishedBy = %q, want empty on a draft version", got.PublishedBy)
	}
}
