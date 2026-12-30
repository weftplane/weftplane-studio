package ratelimit

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestAllowPerPrincipalAndClass(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 10, 0, time.UTC)
	l := New(Limits{RunStarts: 2, Writes: 2, Reads: 2}, func() time.Time { return now })
	for i := 0; i < 2; i++ {
		if ok, _ := l.Allow("a", RunStarts, now); !ok {
			t.Fatalf("hit %d denied", i)
		}
	}
	if ok, retry := l.Allow("a", RunStarts, now); ok || retry != 50 {
		t.Fatalf("third hit = ok %v retry %d, want denied 50", ok, retry)
	}
	if ok, _ := l.Allow("a", Writes, now); !ok {
		t.Fatal("write budget must be independent")
	}
	if ok, _ := l.Allow("b", RunStarts, now); !ok {
		t.Fatal("other principals must be independent")
	}
	now = now.Add(50 * time.Second)
	if ok, _ := l.Allow("a", RunStarts, now); !ok {
		t.Fatal("budget did not reset on the next window")
	}
}

func TestEnforceSetsRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 59, 0, time.UTC)
	l := New(Limits{Reads: 1}, func() time.Time { return now })
	if !l.Enforce(httptest.NewRecorder(), httptest.NewRequest("GET", "/v1/workspaces/x/eval-sets", nil), "a", Reads) {
		t.Fatal("first read denied")
	}
	rec := httptest.NewRecorder()
	if l.Enforce(rec, httptest.NewRequest("GET", "/v1/workspaces/x/eval-sets", nil), "a", Reads) {
		t.Fatal("second read allowed")
	}
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "1" {
		t.Fatalf("got status %d retry %q", rec.Code, rec.Header().Get("Retry-After"))
	}
}

func TestClassOf(t *testing.T) {
	cases := []struct {
		method, path string
		want         Class
	}{
		{"GET", "/v1/workspaces/w/runs", Reads},
		{"POST", "/v1/workspaces/w/runs", RunStarts},
		{"POST", "/v1/workspaces/w/runs/123/cancel", Writes},
		{"POST", "/v1/workspaces/w/eval-sets", Writes},
		{"DELETE", "/v1/workspaces/w/drafts/1", Writes},
		{"POST", "/v1/workspaces/w/runs/extra", Writes},
	}
	for _, c := range cases {
		if got := ClassOf(c.method, c.path); got != c.want {
			t.Errorf("%s %s = %s, want %s", c.method, c.path, got, c.want)
		}
	}
}
