package store

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"
)

// Concurrent replicas run Migrate against one database; the session
// advisory lock must serialize bootstrap + apply without errors.
func TestMigrateConcurrent(t *testing.T) {
	dsn := os.Getenv("STUDIO_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("STUDIO_TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	const replicas = 4
	var wg sync.WaitGroup
	errs := make(chan error, replicas)
	for i := 0; i < replicas; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			st, err := New(ctx, dsn)
			if err != nil {
				errs <- fmt.Errorf("dial %d: %w", i, err)
				return
			}
			defer st.Close()
			if err := st.Migrate(ctx); err != nil {
				errs <- fmt.Errorf("migrate %d: %w", i, err)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}

	check, err := New(ctx, dsn)
	if err != nil {
		t.Fatalf("verify dial: %v", err)
	}
	defer check.Close()
	var held int
	if err := check.Pool.QueryRow(ctx, `select count(*) from pg_locks
		where locktype = 'advisory'
		  and database = (select oid from pg_database where datname = current_database())`).Scan(&held); err != nil {
		t.Fatalf("verify advisory locks: %v", err)
	}
	if held != 0 {
		t.Fatalf("advisory locks still held after Migrate: %d", held)
	}
}
