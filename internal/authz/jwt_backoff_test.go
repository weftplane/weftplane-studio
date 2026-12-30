package authz

import (
	"context"
	"crypto/ecdsa"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestJWKSFetchFailureBackoff(t *testing.T) {
	v := NewVerifier("", "weftplane-core", time.Minute)
	v.failureBackoff = 200 * time.Millisecond
	fetchErr := errors.New("jwks down")
	var fetches atomic.Int64
	v.fetch = func(context.Context) (map[string]*ecdsa.PublicKey, error) {
		fetches.Add(1)
		return nil, fetchErr
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	tok := ghostToken("k1")

	start := time.Now()
	if _, err := v.Verify(ctx, tok, time.Now()); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("verify with failing jwks: %v", err)
	}
	if elapsed := time.Since(start); elapsed >= 500*time.Millisecond {
		t.Fatalf("first verify took %v, want prompt failure", elapsed)
	}
	if n := fetches.Load(); n != 1 {
		t.Fatalf("fetches = %d, want 1", n)
	}

	// Within the backoff window Verify fails closed without refetching.
	start = time.Now()
	if _, err := v.Verify(ctx, tok, time.Now()); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("verify within backoff: %v", err)
	}
	if elapsed := time.Since(start); elapsed >= 500*time.Millisecond {
		t.Fatalf("verify within backoff took %v, want prompt failure", elapsed)
	}
	if n := fetches.Load(); n != 1 {
		t.Fatalf("fetches within backoff = %d, want 1", n)
	}

	_, keyErr := v.keyFor(ctx, "k1")
	if !errors.Is(keyErr, fetchErr) || !strings.Contains(keyErr.Error(), "jwks unavailable") {
		t.Fatalf("backoff error = %v, want wrapped fetch error", keyErr)
	}
	if n := fetches.Load(); n != 1 {
		t.Fatalf("keyFor within backoff drove a fetch: %d", n)
	}

	// After the backoff the next verify retries.
	time.Sleep(250 * time.Millisecond)
	if _, err := v.Verify(ctx, tok, time.Now()); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("verify after backoff: %v", err)
	}
	if n := fetches.Load(); n != 2 {
		t.Fatalf("fetches after backoff = %d, want 2", n)
	}
}

func TestJWKSFetchFailureRecoversAfterBackoff(t *testing.T) {
	k := newTestKeys(t, "k1")
	v := NewVerifier("", "weftplane-core", time.Minute)
	v.failureBackoff = 30 * time.Millisecond
	var fetches atomic.Int64
	var fail atomic.Bool
	fail.Store(true)
	v.fetch = func(context.Context) (map[string]*ecdsa.PublicKey, error) {
		fetches.Add(1)
		if fail.Load() {
			return nil, errors.New("jwks down")
		}
		return map[string]*ecdsa.PublicKey{k.kid: k.pub}, nil
	}
	tok := k.sign(t, accessClaims("weftplane-core", time.Now().Add(time.Minute)))
	ctx := context.Background()
	if _, err := v.Verify(ctx, tok, time.Now()); err == nil {
		t.Fatal("verify succeeded with failing jwks")
	}
	if n := fetches.Load(); n != 1 {
		t.Fatalf("fetches = %d, want 1", n)
	}

	fail.Store(false)
	time.Sleep(80 * time.Millisecond)
	if _, err := v.Verify(ctx, tok, time.Now()); err != nil {
		t.Fatalf("verify after backoff recovery: %v", err)
	}
	if n := fetches.Load(); n != 2 {
		t.Fatalf("fetches after recovery = %d, want 2", n)
	}
	if _, err := v.Verify(ctx, tok, time.Now()); err != nil {
		t.Fatalf("cached verify: %v", err)
	}
	if n := fetches.Load(); n != 2 {
		t.Fatalf("recovery did not cache the snapshot: fetches = %d", n)
	}
}

func TestJWKSFetchFailureConcurrentWaiters(t *testing.T) {
	v := NewVerifier("", "weftplane-core", time.Minute)
	var fetches atomic.Int64
	release := make(chan struct{})
	v.fetch = func(context.Context) (map[string]*ecdsa.PublicKey, error) {
		fetches.Add(1)
		<-release
		return nil, errors.New("jwks down")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	const spray = 16
	var wg sync.WaitGroup
	start := make(chan struct{})
	for g := 0; g < spray; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			<-start
			_, _ = v.Verify(ctx, ghostToken(fmt.Sprintf("ghost-%d", g)), time.Now())
		}(g)
	}
	close(start)
	time.Sleep(100 * time.Millisecond)
	if n := fetches.Load(); n != 1 {
		t.Fatalf("concurrent callers drove %d fetches, want 1", n)
	}
	close(release)
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("waiters did not return promptly after fetch failure")
	}
	if n := fetches.Load(); n != 1 {
		t.Fatalf("post-failure fetches = %d, want 1", n)
	}
}

func TestJWKSFetchHonorsContextDeadline(t *testing.T) {
	v := NewVerifier("", "weftplane-core", time.Minute)
	var fetches atomic.Int64
	v.fetch = func(ctx context.Context) (map[string]*ecdsa.PublicKey, error) {
		fetches.Add(1)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := v.Verify(ctx, ghostToken("k1"), time.Now()); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("verify: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("verify ignored ctx deadline: %v", elapsed)
	}
	if n := fetches.Load(); n != 1 {
		t.Fatalf("fetches = %d, want 1", n)
	}
}

func TestJWKSWaiterHonorsContextDeadline(t *testing.T) {
	v := NewVerifier("", "weftplane-core", time.Minute)
	started := make(chan struct{})
	release := make(chan struct{})
	v.fetch = func(context.Context) (map[string]*ecdsa.PublicKey, error) {
		close(started)
		<-release
		return nil, errors.New("jwks down")
	}
	ownerDone := make(chan struct{})
	go func() {
		defer close(ownerDone)
		_, _ = v.Verify(context.Background(), ghostToken("owner"), time.Now())
	}()
	<-started

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := v.Verify(ctx, ghostToken("waiter"), time.Now()); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("waiter verify: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("waiter ignored ctx deadline: %v", elapsed)
	}
	close(release)
	<-ownerDone
}
