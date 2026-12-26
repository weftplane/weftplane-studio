// Package store is Studio's Postgres access layer. Studio owns exactly
// the studio schema (its DB role has privileges on nothing else);
// statements are parameterized and the DDL is expand-only.
package store

import (
	"context"
	"fmt"
	"io/fs"
	"sort"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/weftplane/weftplane-studio/migrations"
)

// bootstrap creates the studio schema and the migrations ledger before
// any migration file runs. Multi-statement, parameter-less Exec takes the
// simple protocol in pgx v5.
const bootstrap = `create schema if not exists studio;
create table if not exists studio.schema_migrations (
	name text primary key,
	applied_at timestamptz not null default now()
);`

// migrateAdvisoryLockKey serializes Migrate across replicas ("WPSTUDIO").
const migrateAdvisoryLockKey int64 = 0x575053545544494f

// Store wraps the pgx pool.
type Store struct {
	Pool *pgxpool.Pool
}

// New connects and verifies reachability.
func New(ctx context.Context, dsn string) (*Store, error) {
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("store: connect: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("store: ping: %w", err)
	}
	return &Store{Pool: pool}, nil
}

// Close releases the pool.
func (s *Store) Close() { s.Pool.Close() }

// Ping verifies reachability (readiness).
func (s *Store) Ping(ctx context.Context) error { return s.Pool.Ping(ctx) }

// Migrate applies the embedded migrations in filename order, expand-only.
// Applied files are recorded in studio.schema_migrations; the DDL is
// idempotent so an apply-crash before the record write re-runs harmlessly.
func (s *Store) Migrate(ctx context.Context) error {
	conn, err := s.Pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("store: acquire: %w", err)
	}
	defer conn.Release()

	// Replicas race on the shared migrations ledger; serialize bootstrap and
	// apply with a session lock held on the same connection.
	acquired := false
	defer func() {
		if !acquired {
			return
		}
		unlockCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		var released bool
		if err := conn.QueryRow(unlockCtx, `select pg_advisory_unlock($1)`, migrateAdvisoryLockKey).Scan(&released); err != nil || !released {
			// Never return a pooled connection that may still hold the lock.
			if c := conn.Hijack(); c != nil {
				_ = c.Close(unlockCtx)
			}
		}
	}()
	if _, err := conn.Exec(ctx, `select pg_advisory_lock($1)`, migrateAdvisoryLockKey); err != nil {
		return fmt.Errorf("store: migrate lock: %w", err)
	}
	acquired = true

	if _, err := conn.Exec(ctx, bootstrap); err != nil {
		return fmt.Errorf("store: bootstrap: %w", err)
	}

	entries, err := fs.Glob(migrations.FS, "*.sql")
	if err != nil {
		return fmt.Errorf("store: glob: %w", err)
	}
	sort.Strings(entries)
	for _, name := range entries {
		var exists bool
		if err := conn.QueryRow(ctx,
			`select exists(select 1 from studio.schema_migrations where name = $1)`, name,
		).Scan(&exists); err != nil {
			return fmt.Errorf("store: check %s: %w", name, err)
		}
		if exists {
			continue
		}
		sql, err := fs.ReadFile(migrations.FS, name)
		if err != nil {
			return fmt.Errorf("store: read %s: %w", name, err)
		}
		if _, err := conn.Exec(ctx, string(sql)); err != nil {
			return fmt.Errorf("store: apply %s: %w", name, err)
		}
		if _, err := conn.Exec(ctx,
			`insert into studio.schema_migrations (name) values ($1)`, name); err != nil {
			return fmt.Errorf("store: record %s: %w", name, err)
		}
	}
	return nil
}
