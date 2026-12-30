package coreclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/weftplane/weftplane-studio/internal/composition"
)

func publishInput() composition.PublishInput {
	return composition.PublishInput{
		WorkspaceID: testWorkspace, DraftID: "22222222-2222-7222-8222-222222222222",
		RevisionHash: testDigest, Revision: 3, Version: "1.2.3", IdempotencyKey: "idem-1",
		Artifact: composition.PublishArtifact{
			Name:       "sre-triage",
			Version:    "1.2.3",
			Descriptor: json.RawMessage(`{"schemaVersion":1,"type":"agent","spec":{"name":"sre-triage","version":"1.2.3","instructionsDigest":"` + testDigest + `"}}`),
			Layers: []composition.PublishLayer{{
				MediaType:     "application/vnd.weftplane.agent.instructions.v1+markdown",
				ContentBase64: "dHJpYWdl",
			}},
		},
	}
}

func TestPublishDraftContract(t *testing.T) {
	in := publishInput()
	t.Run("201 posts inline artifact and release digest", func(t *testing.T) {
		release := "sha256:" + strings.Repeat("cd", 32)
		c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/workspaces/"+testWorkspace+"/publishes" || r.Method != http.MethodPost {
				t.Fatalf("path/method: %s %s", r.Method, r.URL.Path)
			}
			if r.Header.Get("Idempotency-Key") != "idem-1" {
				t.Fatalf("idempotency key: %q", r.Header.Get("Idempotency-Key"))
			}
			var raw map[string]json.RawMessage
			if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if _, ok := raw["stagingRef"]; ok {
				t.Fatalf("publish request must not carry stagingRef: %s", raw["stagingRef"])
			}
			var body struct {
				Type     string `json:"type"`
				Artifact struct {
					Name       string          `json:"name"`
					Version    string          `json:"version"`
					Descriptor json.RawMessage `json:"descriptor"`
					Layers     []struct {
						MediaType     string `json:"mediaType"`
						ContentBase64 string `json:"contentBase64"`
					} `json:"layers"`
				} `json:"artifact"`
				Labels map[string]string `json:"labels"`
			}
			if err := json.Unmarshal(mustMarshal(t, raw), &body); err != nil {
				t.Fatalf("shape: %v", err)
			}
			if body.Type != "agent" || body.Artifact.Name != "sre-triage" || body.Artifact.Version != "1.2.3" {
				t.Fatalf("publish request: %+v", body)
			}
			if string(body.Artifact.Descriptor) != string(in.Artifact.Descriptor) {
				t.Fatalf("descriptor changed: %s", body.Artifact.Descriptor)
			}
			if len(body.Artifact.Layers) != 1 || body.Artifact.Layers[0].MediaType != in.Artifact.Layers[0].MediaType ||
				body.Artifact.Layers[0].ContentBase64 != "dHJpYWdl" {
				t.Fatalf("layers: %+v", body.Artifact.Layers)
			}
			if body.Labels["studio.workspace"] != testWorkspace || body.Labels["studio.revision"] != "3" ||
				body.Labels["studio.revision-hash"] != testDigest || body.Labels["studio.draft"] != in.DraftID {
				t.Fatalf("labels: %+v", body.Labels)
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"releaseDigest":"` + release + `"}`))
		}))
		res, err := c.PublishDraft(context.Background(), in)
		if err != nil {
			t.Fatalf("PublishDraft: %v", err)
		}
		if res.ReleaseDigest != release || res.Pending || res.PolicyPending {
			t.Fatalf("result: %+v", res)
		}
	})

	t.Run("201 digest fallback with policyPending", func(t *testing.T) {
		release := "sha256:" + strings.Repeat("ef", 32)
		c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"digest":"` + release + `","policyState":"pending","policyPending":true}`))
		}))
		res, err := c.PublishDraft(context.Background(), in)
		if err != nil {
			t.Fatalf("PublishDraft: %v", err)
		}
		if res.ReleaseDigest != release || res.Pending || !res.PolicyPending || res.PolicyState != "pending" {
			t.Fatalf("result: %+v", res)
		}
	})

	t.Run("201 policyState pending marks policyPending", func(t *testing.T) {
		release := "sha256:" + strings.Repeat("12", 32)
		c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"releaseDigest":"` + release + `","policyState":"pending"}`))
		}))
		res, err := c.PublishDraft(context.Background(), in)
		if err != nil {
			t.Fatalf("PublishDraft: %v", err)
		}
		if !res.PolicyPending || res.Pending {
			t.Fatalf("result: %+v", res)
		}
	})

	t.Run("200 response accepted", func(t *testing.T) {
		release := "sha256:" + strings.Repeat("34", 32)
		c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"releaseDigest":"` + release + `"}`))
		}))
		res, err := c.PublishDraft(context.Background(), in)
		if err != nil || res.ReleaseDigest != release {
			t.Fatalf("result: %+v err: %v", res, err)
		}
	})

	t.Run("202 stays defensive pending", func(t *testing.T) {
		c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"status":"pending"}`))
		}))
		res, err := c.PublishDraft(context.Background(), in)
		if err != nil || !res.Pending || res.ReleaseDigest != "" {
			t.Fatalf("result: %+v err: %v", res, err)
		}
	})

	t.Run("201 invalid digest rejected", func(t *testing.T) {
		c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"releaseDigest":"sha256:not-a-digest"}`))
		}))
		if _, err := c.PublishDraft(context.Background(), in); err == nil {
			t.Fatal("invalid release digest accepted")
		}
	})

	t.Run("422 policy denied carries ruleIds", func(t *testing.T) {
		c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"type":"https://weftplane.io/problems/policy-denied","detail":"license check failed","ruleIds":["publish-license"]}`))
		}))
		_, err := c.PublishDraft(context.Background(), in)
		var denied *composition.PublishDeniedError
		if !errors.As(err, &denied) || denied.Detail != "license check failed" || len(denied.RuleIDs) != 1 || denied.RuleIDs[0] != "publish-license" {
			t.Fatalf("denied: %v", err)
		}
		if errors.Is(err, ErrUnavailable) {
			t.Fatalf("policy denial mapped to unavailable: %v", err)
		}
	})

	t.Run("422 validation failed maps to denied without ruleIds", func(t *testing.T) {
		c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"type":"https://weftplane.io/problems/validation-failed","detail":"descriptor rejected"}`))
		}))
		_, err := c.PublishDraft(context.Background(), in)
		var denied *composition.PublishDeniedError
		if !errors.As(err, &denied) || denied.Detail != "descriptor rejected" || len(denied.RuleIDs) != 0 {
			t.Fatalf("validation denied: %v", err)
		}
		if errors.Is(err, ErrUnavailable) {
			t.Fatalf("validation failure mapped to unavailable: %v", err)
		}
	})

	t.Run("409 conflict maps to denied not unavailable", func(t *testing.T) {
		c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"type":"https://weftplane.io/problems/conflict","title":"Version conflict","detail":"expected version 2 does not match"}`))
		}))
		_, err := c.PublishDraft(context.Background(), in)
		var denied *composition.PublishDeniedError
		if !errors.As(err, &denied) || denied.Detail != "expected version 2 does not match" {
			t.Fatalf("conflict: %v", err)
		}
		if errors.Is(err, ErrUnavailable) {
			t.Fatalf("conflict mapped to ErrUnavailable: %v", err)
		}
	})

	t.Run("403 maps to forbidden", func(t *testing.T) {
		c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"type":"https://weftplane.io/problems/forbidden","detail":"missing publish capability"}`))
		}))
		_, err := c.PublishDraft(context.Background(), in)
		var forbidden *composition.PublishForbiddenError
		if !errors.As(err, &forbidden) || forbidden.Detail != "missing publish capability" {
			t.Fatalf("forbidden: %v", err)
		}
		if errors.Is(err, ErrUnavailable) {
			t.Fatalf("403 mapped to ErrUnavailable: %v", err)
		}
	})

	t.Run("401 maps to forbidden", func(t *testing.T) {
		c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"type":"unauthenticated","detail":"bad credential"}`))
		}))
		_, err := c.PublishDraft(context.Background(), in)
		var forbidden *composition.PublishForbiddenError
		if !errors.As(err, &forbidden) || forbidden.Detail != "bad credential" {
			t.Fatalf("forbidden: %v", err)
		}
	})

	t.Run("404 problem body maps to denied", func(t *testing.T) {
		c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"type":"https://weftplane.io/problems/not-found","detail":"workspace not found"}`))
		}))
		_, err := c.PublishDraft(context.Background(), in)
		var denied *composition.PublishDeniedError
		if !errors.As(err, &denied) || denied.Detail != "workspace not found" {
			t.Fatalf("404 problem: %v", err)
		}
		if errors.Is(err, ErrUnavailable) {
			t.Fatalf("problem 404 mapped to unavailable: %v", err)
		}
	})

	t.Run("missing route is unavailable", func(t *testing.T) {
		c := newTestClient(t, http.NotFoundHandler())
		_, err := c.PublishDraft(context.Background(), in)
		if !errors.Is(err, ErrUnavailable) {
			t.Fatalf("absent route: %v", err)
		}
	})

	t.Run("503 fail-closed precheck", func(t *testing.T) {
		c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"type":"https://weftplane.io/problems/policy-precheck-unavailable","detail":"gate down"}`))
		}))
		_, err := c.PublishDraft(context.Background(), in)
		if !errors.Is(err, composition.ErrPublishPrecheckUnavailable) {
			t.Fatalf("precheck: %v", err)
		}
	})

	t.Run("other 503 is unavailable", func(t *testing.T) {
		c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"type":"https://weftplane.io/problems/internal","detail":"registry down"}`))
		}))
		_, err := c.PublishDraft(context.Background(), in)
		if !errors.Is(err, ErrUnavailable) {
			t.Fatalf("503: %v", err)
		}
		if errors.Is(err, composition.ErrPublishPrecheckUnavailable) {
			t.Fatalf("other 503 mapped to precheck: %v", err)
		}
	})
}

func mustMarshal(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return b
}
