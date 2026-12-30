package store

import (
	"context"
	"fmt"
	"time"
)

// PurgeResult counts rows removed by one retention sweep.
type PurgeResult struct {
	Results     int64
	Transcripts int64
}

// PurgeExpired deletes run results and redacted transcripts whose run
// ended (or was created) before cutoff. Rows of a workspace deleted in
// Core disappear through Core's own delete workflow; this sweep is the
// age ceiling only and never crosses the studio schema.
func (s *Store) PurgeExpired(ctx context.Context, cutoff time.Time) (PurgeResult, error) {
	var res PurgeResult
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return res, fmt.Errorf("store: retention begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	const oldRuns = `select id from studio.runs where coalesce(ended_at, created_at) < $1`
	tag, err := tx.Exec(ctx, `delete from studio.run_results where run_id in (`+oldRuns+`)`, cutoff)
	if err != nil {
		return res, fmt.Errorf("store: retention results: %w", err)
	}
	res.Results = tag.RowsAffected()
	tag, err = tx.Exec(ctx, `delete from studio.transcripts where run_id in (`+oldRuns+`)`, cutoff)
	if err != nil {
		return res, fmt.Errorf("store: retention transcripts: %w", err)
	}
	res.Transcripts = tag.RowsAffected()
	if err := tx.Commit(ctx); err != nil {
		return res, fmt.Errorf("store: retention commit: %w", err)
	}
	return res, nil
}

// RunRetention executes PurgeExpired immediately and then on every tick
// until ctx is done. Hits on the server are reported through log.
func (s *Store) RunRetention(ctx context.Context, days int, every time.Duration, log func(PurgeResult, error)) {
	if days <= 0 || every <= 0 {
		return
	}
	sweep := func() {
		cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		cutoff := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
		res, err := s.PurgeExpired(cctx, cutoff)
		if log != nil {
			log(res, err)
		}
	}
	sweep()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			sweep()
		}
	}
}
