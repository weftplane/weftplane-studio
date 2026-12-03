package httpx

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWriteProblemShape(t *testing.T) {
	rec := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/v1/x", nil)
	r.Header.Set("X-Request-Id", "req_echoed")
	h := Middleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		WriteProblem(w, r, Problem{Type: "studio-pin-invalid", Title: "Invalid pin", Status: 422})
	}))
	h.ServeHTTP(rec, r)

	if rec.Header().Get("X-Request-Id") != "req_echoed" {
		t.Fatalf("request id not echoed: %q", rec.Header().Get("X-Request-Id"))
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("content type: %q", ct)
	}
	var p Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if p.Type != ProblemBase+"studio-pin-invalid" {
		t.Fatalf("type URI: %q", p.Type)
	}
	if p.Status != 422 || p.RequestID != "req_echoed" {
		t.Fatalf("problem: %+v", p)
	}
}

func TestRequestIDGeneratedAndSanitized(t *testing.T) {
	h := Middleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(RequestID(r)))
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/x", nil))
	if rec.Body.Len() == 0 {
		t.Fatal("no request id generated")
	}

	rec = httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/x", nil)
	req.Header.Set("X-Request-Id", "bad id\nwith newline")
	h.ServeHTTP(rec, req)
	if len(rec.Body.String()) == 0 || rec.Body.String() == "bad id\nwith newline" {
		t.Fatalf("unsanitized echo: %q", rec.Body.String())
	}
}

func TestRecover(t *testing.T) {
	h := Recover(nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("boom")
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/x", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("recovered status: %d", rec.Code)
	}
	var p Problem
	if json.Unmarshal(rec.Body.Bytes(), &p) != nil || p.Type != ProblemBase+"internal" {
		t.Fatalf("recovered problem: %s", rec.Body.String())
	}
}
