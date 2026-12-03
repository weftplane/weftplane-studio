// Replay-key storage for unsafe writes: a retried request carrying the
// same Idempotency-Key within the window replays the recorded response
// instead of re-applying. Scopes embed the caller principal, so a key is
// replayable only by the principal that first recorded it — a
// cross-principal key hit resolves as an ordinary miss, never as another
// principal's recorded response. Rows are pruned opportunistically on
// insert, and a per-scope quota caps stored responses.
package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// IdempotencyWindow bounds replay: the contract's 24 h key window.
const IdempotencyWindow = 24 * time.Hour

// IdempotencyQuota caps recorded responses per principal-and-route scope
// inside the window, so keyed writes cannot grow the table without
// bound. Replays of existing records are never refused.
const IdempotencyQuota = 500

// ErrIdempotencyQuota marks a scope at its recorded-response quota: the
// caller must retry with a fresh key or wait for the window to slide.
var ErrIdempotencyQuota = errors.New("store: idempotency quota exceeded")

// IdemRecord is a stored response for a replay key.
type IdemRecord struct {
	Key      string
	Scope    string
	BodyHash string
	Status   int
	Body     []byte
}

// IdemGet returns the record for (key, scope) or nil on a miss. A miss
// under an exhausted scope quota returns ErrIdempotencyQuota so the
// route refuses the write before doing work; replays of stored records
// are never quota-gated.
func (s *Store) IdemGet(ctx context.Context, key, scope string) (*IdemRecord, error) {
	var r IdemRecord
	var body []byte
	err := s.Pool.QueryRow(ctx, `select key, scope, body_hash, status, body
		from studio.write_idempotency where key = $1 and scope = $2`, key, scope).
		Scan(&r.Key, &r.Scope, &r.BodyHash, &r.Status, &body)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, s.idemQuotaOK(ctx, scope)
		}
		return nil, err
	}
	r.Body = body
	return &r, nil
}

// idemQuotaOK reports whether the scope has headroom for another
// recorded response, counting only rows inside the replay window.
func (s *Store) idemQuotaOK(ctx context.Context, scope string) error {
	var n int
	err := s.Pool.QueryRow(ctx, `select count(*) from studio.write_idempotency
		where scope = $1 and created_at > $2`, scope, time.Now().Add(-IdempotencyWindow)).Scan(&n)
	if err != nil {
		return err
	}
	if n >= IdempotencyQuota {
		return ErrIdempotencyQuota
	}
	return nil
}

// IdemPut records a response for (key, scope) and prunes expired rows.
// Insert conflicts (same key+scope written concurrently) are ignored:
// the first recorded response wins, matching replay semantics.
func (s *Store) IdemPut(ctx context.Context, key, scope, bodyHash string, status int, body []byte) error {
	if _, err := s.Pool.Exec(ctx, `insert into studio.write_idempotency (key, scope, body_hash, status, body)
		values ($1,$2,$3,$4,$5) on conflict do nothing`, key, scope, bodyHash, status, body); err != nil {
		return err
	}
	_, err := s.Pool.Exec(ctx,
		`delete from studio.write_idempotency where created_at < $1`, time.Now().Add(-IdempotencyWindow))
	return err
}
