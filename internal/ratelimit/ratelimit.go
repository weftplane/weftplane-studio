// Package ratelimit enforces the fixed-window per-principal API limits of
// design-studio §7.4 (run starts, writes, reads), answering RFC 9457 429
// with Retry-After.
package ratelimit

import (
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/weftplane/weftplane-studio/internal/httpx"
)

// Class identifies one independent per-principal budget.
type Class string

const (
	RunStarts Class = "run-starts"
	Writes    Class = "writes"
	Reads     Class = "reads"
)

// Limits carries the per-minute allowances; non-positive disables a class.
type Limits struct {
	RunStarts int
	Writes    int
	Reads     int
}

// Limiter is a fixed-window counter keyed by principal and class. A denied
// probe does not consume budget; the window resets on the minute boundary
// of the first hit.
type Limiter struct {
	mu      sync.Mutex
	limits  Limits
	now     func() time.Time
	entries map[string]*entry
	calls   int
}

type entry struct {
	window time.Time
	count  int
}

// New builds a limiter; now may be nil (time.Now).
func New(l Limits, now func() time.Time) *Limiter {
	if now == nil {
		now = time.Now
	}
	return &Limiter{limits: l, now: now, entries: map[string]*entry{}}
}

// Allow reports whether actor may take one unit of class at t. When
// denied, retryAfter is at least one second and at most a minute.
func (l *Limiter) Allow(actor string, class Class, t time.Time) (bool, int) {
	limit := l.limit(class)
	if limit <= 0 || actor == "" {
		return true, 0
	}
	window := t.Truncate(time.Minute)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls++
	if l.calls%1024 == 0 {
		l.sweep(window)
	}
	key := actor + "\x00" + string(class)
	e := l.entries[key]
	if e == nil || !e.window.Equal(window) {
		e = &entry{window: window}
		l.entries[key] = e
	}
	if e.count >= limit {
		retry := int(window.Add(time.Minute).Sub(t).Seconds())
		if retry < 1 {
			retry = 1
		}
		return false, retry
	}
	e.count++
	return true, 0
}

func (l *Limiter) limit(class Class) int {
	switch class {
	case RunStarts:
		return l.limits.RunStarts
	case Writes:
		return l.limits.Writes
	case Reads:
		return l.limits.Reads
	}
	return 0
}

func (l *Limiter) sweep(window time.Time) {
	for k, e := range l.entries {
		if e.window.Before(window) {
			delete(l.entries, k)
		}
	}
}

// Enforce answers the RFC 9457 429 when the actor's budget is spent.
func (l *Limiter) Enforce(w http.ResponseWriter, r *http.Request, actor string, class Class) bool {
	t := l.now()
	ok, retry := l.Allow(actor, class, t)
	if ok {
		return true
	}
	w.Header().Set("Retry-After", strconv.Itoa(retry))
	httpx.WriteProblem(w, r, httpx.Problem{
		Type:   "studio-rate-limit",
		Title:  "Rate limit exceeded",
		Status: 429,
		Detail: "per-principal " + string(class) + " limit reached; retry after " + strconv.Itoa(retry) + "s",
	})
	return false
}

// ClassOf derives the rate-limit class from method and path: POST on a
// workspace's /runs collection is a run start, other reads are reads, and
// every other mutation is a write.
func ClassOf(method, path string) Class {
	if method == "GET" || method == "HEAD" {
		return Reads
	}
	if method == "POST" && isRunCollection(path) {
		return RunStarts
	}
	return Writes
}

func isRunCollection(path string) bool {
	const prefix = "/v1/workspaces/"
	if len(path) <= len(prefix) || path[:len(prefix)] != prefix {
		return false
	}
	rest := path[len(prefix):]
	for i := 0; i < len(rest); i++ {
		if rest[i] == '/' {
			return rest[i:] == "/runs"
		}
	}
	return false
}
