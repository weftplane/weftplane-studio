package composition

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/weftplane/weftplane-studio/internal/authz"
	"github.com/weftplane/weftplane-studio/internal/store"
)

var otherPin = "sha256:deadbeef" + strings.Repeat("0", 56)

// runWith drives a draft-scoped request with explicit path values, since
// the handlers read the workspace/draft/revision from the path.
func (s *testStack) runWith(t *testing.T, capability string, hf http.HandlerFunc, method, path string, body []byte, headers map[string]string, pathVals map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Authorization", "Bearer "+s.token(t))
	req.SetPathValue("workspaceId", *s.workspace.Load())
	for k, v := range pathVals {
		req.SetPathValue(k, v)
	}
	rec := httptest.NewRecorder()
	s.auth.Require(capability, hf).ServeHTTP(rec, req)
	return rec
}

func decodeBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("response is not a JSON object: %v (%s)", err, rec.Body.String())
	}
	return m
}

func problemType(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	m := decodeBody(t, rec)
	typ, _ := m["type"].(string)
	return typ
}

// createDraft posts a valid body and returns the recorder plus the
// draft id and its current revision hash.
func createDraft(t *testing.T, s *testStack, name string, pieces ...string) (*httptest.ResponseRecorder, string, string) {
	t.Helper()
	rec := s.run(t, authz.CapDraftsWrite, s.h.createDraft, http.MethodPost,
		"/v1/workspaces/"+testWorkspace+"/drafts", draftBody(name, pieces...), nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	m := decodeBody(t, rec)
	id, _ := m["id"].(string)
	hash, _ := m["revision_hash"].(string)
	if id == "" || hash == "" {
		t.Fatalf("create response missing id/revision_hash: %s", rec.Body.String())
	}
	return rec, id, hash
}

func forkBody(name string, inline string) []byte {
	base := draftBody(name, pieceJSON("tool", "k", validPin, "clear"))
	return []byte(strings.Replace(string(base), `"inline":"triage"`, `"inline":"`+inline+`"`, 1))
}

func TestCreateDraftShape(t *testing.T) {
	s := newTestStack(t, "author")
	rec, id, hash := createDraft(t, s, "sre-triage", pieceJSON("tool", "k", validPin, "clear"))
	m := decodeBody(t, rec)
	if m["workspace_id"] != testWorkspace || m["name"] != "sre-triage" {
		t.Fatalf("wrong identity members: %s", rec.Body.String())
	}
	if m["status"] != "ready" {
		t.Fatalf("all-clear composition must be ready: %s", rec.Body.String())
	}
	if m["revision"] != float64(1) || !strings.HasPrefix(hash, "sha256:") {
		t.Fatalf("revision/hash: %s", rec.Body.String())
	}
	if _, ok := m["revision_hash"]; !ok {
		t.Fatal("contract spells the hash member revision_hash")
	}
	if m["eval_set_refs"] == nil {
		t.Fatal("eval_set_refs must render")
	}
	if m["published_digest"] != nil {
		t.Fatal("fresh draft is unpublished")
	}
	_ = id
}

func TestCreateDraftPendingKeepsDraftStatus(t *testing.T) {
	s := newTestStack(t, "author")
	rec := s.run(t, authz.CapDraftsWrite, s.h.createDraft, http.MethodPost,
		"/v1/workspaces/"+testWorkspace+"/drafts", draftBody("sre-triage", pieceJSON("tool", "k", validPin, "pending")), nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	if decodeBody(t, rec)["status"] != "draft" {
		t.Fatal("pending piece must hold the draft status")
	}
}

func TestCreateDraftDuplicateName(t *testing.T) {
	s := newTestStack(t, "author")
	createDraft(t, s, "sre-triage", pieceJSON("tool", "k", validPin, "clear"))
	rec := s.run(t, authz.CapDraftsWrite, s.h.createDraft, http.MethodPost,
		"/v1/workspaces/"+testWorkspace+"/drafts", draftBody("sre-triage", pieceJSON("tool", "k", validPin, "clear")), nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate name: %d %s", rec.Code, rec.Body.String())
	}
	if typ := problemType(t, rec); !strings.Contains(typ, "conflict") {
		t.Fatalf("problem type: %s", typ)
	}
}

func TestGetDraftNotFound(t *testing.T) {
	s := newTestStack(t, "author")
	rec := s.runWith(t, authz.CapDraftsRead, s.h.getDraft, http.MethodGet,
		"/v1/workspaces/"+testWorkspace+"/drafts/missing", nil, nil, map[string]string{"draftId": "missing"})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing draft: %d", rec.Code)
	}
}

func TestListDraftsItems(t *testing.T) {
	s := newTestStack(t, "author")
	createDraft(t, s, "one", pieceJSON("tool", "k", validPin, "clear"))
	createDraft(t, s, "two", pieceJSON("tool", "k", validPin, "clear"))
	rec := s.run(t, authz.CapDraftsRead, s.h.listDrafts, http.MethodGet,
		"/v1/workspaces/"+testWorkspace+"/drafts", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list: %d %s", rec.Code, rec.Body.String())
	}
	m := decodeBody(t, rec)
	items, _ := m["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("items: %s", rec.Body.String())
	}
}

// A fork with unchanged content is refused: revisions are
// content-addressed and append-only, so an identical body re-creates
// nothing (design-studio.md §3.3).
func TestForkRevisionLifecycle(t *testing.T) {
	s := newTestStack(t, "author")
	_, id, h1 := createDraft(t, s, "sre-triage", pieceJSON("tool", "k", validPin, "clear"))

	rec := s.runWith(t, authz.CapDraftsWrite, s.h.patchDraft, http.MethodPatch,
		"/v1/workspaces/"+testWorkspace+"/drafts/"+id, forkBody("sre-triage", "triage-2"), nil, map[string]string{"draftId": id})
	if rec.Code != http.StatusCreated {
		t.Fatalf("fork: %d %s", rec.Code, rec.Body.String())
	}
	m := decodeBody(t, rec)
	if m["revision"] != float64(2) || m["revisionHash"] == h1 {
		t.Fatalf("fork must mint revision 2 with a fresh hash: %s", rec.Body.String())
	}
	h2, _ := m["revisionHash"].(string)

	// Stale If-Match: the base hash no longer matches the current revision.
	rec = s.runWith(t, authz.CapDraftsWrite, s.h.patchDraft, http.MethodPatch,
		"/v1/workspaces/"+testWorkspace+"/drafts/"+id, forkBody("sre-triage", "triage-3"),
		map[string]string{"If-Match": h1}, map[string]string{"draftId": id})
	if rec.Code != http.StatusConflict {
		t.Fatalf("stale If-Match: %d %s", rec.Code, rec.Body.String())
	}
	if typ := problemType(t, rec); !strings.Contains(typ, "studio-draft-conflict") {
		t.Fatalf("stale base must be studio-draft-conflict: %s", typ)
	}

	// Current If-Match passes.
	rec = s.runWith(t, authz.CapDraftsWrite, s.h.patchDraft, http.MethodPatch,
		"/v1/workspaces/"+testWorkspace+"/drafts/"+id, forkBody("sre-triage", "triage-3"),
		map[string]string{"If-Match": h2}, map[string]string{"draftId": id})
	if rec.Code != http.StatusCreated {
		t.Fatalf("current If-Match: %d %s", rec.Code, rec.Body.String())
	}

	// Re-submitting already-stored content is refused outright.
	rec = s.runWith(t, authz.CapDraftsWrite, s.h.patchDraft, http.MethodPatch,
		"/v1/workspaces/"+testWorkspace+"/drafts/"+id, forkBody("sre-triage", "triage-2"), nil, map[string]string{"draftId": id})
	if rec.Code != http.StatusConflict {
		t.Fatalf("identical revision re-create: %d %s", rec.Code, rec.Body.String())
	}
	if typ := problemType(t, rec); !strings.Contains(typ, "conflict") {
		t.Fatalf("problem type: %s", typ)
	}

	// The fork route behaves identically to PATCH.
	rec = s.runWith(t, authz.CapDraftsWrite, s.h.createRevision, http.MethodPost,
		"/v1/workspaces/"+testWorkspace+"/drafts/"+id+"/revisions", forkBody("sre-triage", "triage-4"), nil, map[string]string{"draftId": id})
	if rec.Code != http.StatusCreated || decodeBody(t, rec)["revision"] != float64(4) {
		t.Fatalf("revision fork: %d %s", rec.Code, rec.Body.String())
	}
}

func TestRevisionRoutes(t *testing.T) {
	s := newTestStack(t, "author")
	_, id, _ := createDraft(t, s, "sre-triage", pieceJSON("tool", "k", validPin, "clear"))
	s.runWith(t, authz.CapDraftsWrite, s.h.patchDraft, http.MethodPatch,
		"/v1/workspaces/"+testWorkspace+"/drafts/"+id, forkBody("sre-triage", "triage-2"), nil, map[string]string{"draftId": id})

	rec := s.runWith(t, authz.CapDraftsRead, s.h.listRevisions, http.MethodGet,
		"/v1/workspaces/"+testWorkspace+"/drafts/"+id+"/revisions", nil, nil, map[string]string{"draftId": id})
	if rec.Code != http.StatusOK {
		t.Fatalf("list revisions: %d %s", rec.Code, rec.Body.String())
	}
	items := decodeBody(t, rec)["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("revision items: %s", rec.Body.String())
	}
	newest := items[0].(map[string]any)
	if newest["revision"] != float64(2) || newest["created_by"] != testActor {
		t.Fatalf("newest revision: %s", rec.Body.String())
	}
	if _, ok := newest["revisionHash"]; !ok {
		t.Fatal("revision body spells revisionHash camelCase")
	}

	rec = s.runWith(t, authz.CapDraftsRead, s.h.getRevision, http.MethodGet,
		"/v1/workspaces/"+testWorkspace+"/drafts/"+id+"/revisions/1", nil, nil,
		map[string]string{"draftId": id, "revision": "1"})
	if rec.Code != http.StatusOK {
		t.Fatalf("get revision: %d %s", rec.Code, rec.Body.String())
	}
	m := decodeBody(t, rec)
	if m["revision"] != float64(1) || m["schemaVersion"] != float64(1) {
		t.Fatalf("revision body: %s", rec.Body.String())
	}
	base, _ := m["base"].(map[string]any)
	if base == nil || base["instructions"] == nil {
		t.Fatalf("revision body must carry base: %s", rec.Body.String())
	}
	pieces, _ := m["pieces"].([]any)
	if len(pieces) != 1 {
		t.Fatalf("revision pieces: %s", rec.Body.String())
	}

	rec = s.runWith(t, authz.CapDraftsRead, s.h.getRevision, http.MethodGet,
		"/v1/workspaces/"+testWorkspace+"/drafts/"+id+"/revisions/9", nil, nil,
		map[string]string{"draftId": id, "revision": "9"})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing revision: %d", rec.Code)
	}
	rec = s.runWith(t, authz.CapDraftsRead, s.h.getRevision, http.MethodGet,
		"/v1/workspaces/"+testWorkspace+"/drafts/"+id+"/revisions/0", nil, nil,
		map[string]string{"draftId": id, "revision": "0"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("revision 0: %d", rec.Code)
	}
}

func TestDeleteDraft(t *testing.T) {
	s := newTestStack(t, "author")
	_, id, h1 := createDraft(t, s, "sre-triage", pieceJSON("tool", "k", validPin, "clear"))

	rec := s.runWith(t, authz.CapDraftsWrite, s.h.deleteDraft, http.MethodDelete,
		"/v1/workspaces/"+testWorkspace+"/drafts/"+id, nil,
		map[string]string{"If-Match": otherPin}, map[string]string{"draftId": id})
	if rec.Code != http.StatusConflict {
		t.Fatalf("delete with wrong If-Match: %d", rec.Code)
	}
	if typ := problemType(t, rec); !strings.Contains(typ, "studio-draft-conflict") {
		t.Fatalf("problem type: %s", typ)
	}

	rec = s.runWith(t, authz.CapDraftsWrite, s.h.deleteDraft, http.MethodDelete,
		"/v1/workspaces/"+testWorkspace+"/drafts/"+id, nil, nil, map[string]string{"draftId": id})
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body.String())
	}
	rec = s.runWith(t, authz.CapDraftsRead, s.h.getDraft, http.MethodGet,
		"/v1/workspaces/"+testWorkspace+"/drafts/"+id, nil, nil, map[string]string{"draftId": id})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("deleted draft read: %d", rec.Code)
	}
	_ = h1
}

// The publish matrix: clear commits (201 published), pending parks
// (202 pending), a failed gate refuses with the offending piece named
// (409 studio-not-publishable).
func TestPublishOutcomes(t *testing.T) {
	t.Run("clear commits", func(t *testing.T) {
		s := newTestStack(t, "author")
		_, id, hash := createDraft(t, s, "sre-triage", pieceJSON("tool", "k", validPin, "clear"))
		s.policy.verdict = PolicyClear
		body, _ := json.Marshal(map[string]string{"revisionHash": hash})
		rec := s.runWith(t, authz.CapPublish, s.h.publish, http.MethodPost,
			"/v1/workspaces/"+testWorkspace+"/drafts/"+id+"/publish", body, nil, map[string]string{"draftId": id})
		if rec.Code != http.StatusCreated {
			t.Fatalf("publish: %d %s", rec.Code, rec.Body.String())
		}
		m := decodeBody(t, rec)
		if m["outcome"] != "published" || m["revision"] != float64(1) {
			t.Fatalf("publish outcome: %s", rec.Body.String())
		}
		rec = s.runWith(t, authz.CapDraftsRead, s.h.getDraft, http.MethodGet,
			"/v1/workspaces/"+testWorkspace+"/drafts/"+id, nil, nil, map[string]string{"draftId": id})
		d := decodeBody(t, rec)
		if d["status"] != "published" || d["published_digest"] != hash {
			t.Fatalf("draft after publish: %s", rec.Body.String())
		}
	})

	t.Run("pending parks", func(t *testing.T) {
		s := newTestStack(t, "author")
		_, id, hash := createDraft(t, s, "sre-triage", pieceJSON("tool", "k", validPin, "pending"))
		s.policy.verdict = PolicyPending
		body, _ := json.Marshal(map[string]string{"revisionHash": hash})
		rec := s.runWith(t, authz.CapPublish, s.h.publish, http.MethodPost,
			"/v1/workspaces/"+testWorkspace+"/drafts/"+id+"/publish", body, nil, map[string]string{"draftId": id})
		if rec.Code != http.StatusAccepted {
			t.Fatalf("publish: %d %s", rec.Code, rec.Body.String())
		}
		if m := decodeBody(t, rec); m["status"] != "pending" {
			t.Fatalf("publish pending body: %s", rec.Body.String())
		}
		rec = s.runWith(t, authz.CapDraftsRead, s.h.getDraft, http.MethodGet,
			"/v1/workspaces/"+testWorkspace+"/drafts/"+id, nil, nil, map[string]string{"draftId": id})
		if decodeBody(t, rec)["status"] != "publishing" {
			t.Fatal("pending publish must park the draft in publishing")
		}
	})

	t.Run("failed names the piece", func(t *testing.T) {
		s := newTestStack(t, "author")
		_, id, hash := createDraft(t, s, "sre-triage", pieceJSON("tool", "k", validPin, "clear"))
		s.policy.verdict = PolicyClear
		s.policy.byPiece = map[string]PolicyVerdict{"k": PolicyFailed}
		body, _ := json.Marshal(map[string]string{"revisionHash": hash})
		rec := s.runWith(t, authz.CapPublish, s.h.publish, http.MethodPost,
			"/v1/workspaces/"+testWorkspace+"/drafts/"+id+"/publish", body, nil, map[string]string{"draftId": id})
		if rec.Code != http.StatusConflict {
			t.Fatalf("publish: %d %s", rec.Code, rec.Body.String())
		}
		if typ := problemType(t, rec); !strings.Contains(typ, "studio-not-publishable") {
			t.Fatalf("problem type: %s", typ)
		}
		piece, _ := decodeBody(t, rec)["piece"].(map[string]any)
		if piece == nil || piece["name"] != "k" {
			t.Fatalf("409 body must name the offending piece: %s", rec.Body.String())
		}
		// A refused publish mutates nothing.
		rec = s.runWith(t, authz.CapDraftsRead, s.h.getDraft, http.MethodGet,
			"/v1/workspaces/"+testWorkspace+"/drafts/"+id, nil, nil, map[string]string{"draftId": id})
		if decodeBody(t, rec)["status"] != "ready" {
			t.Fatal("refused publish must not touch draft state")
		}
	})

	t.Run("unwired policy defaults to pending", func(t *testing.T) {
		s := newTestStack(t, "author")
		_, id, hash := createDraft(t, s, "sre-triage", pieceJSON("tool", "k", validPin, "clear"))
		s.h.deps.Policy = nil
		body, _ := json.Marshal(map[string]string{"revisionHash": hash})
		rec := s.runWith(t, authz.CapPublish, s.h.publish, http.MethodPost,
			"/v1/workspaces/"+testWorkspace+"/drafts/"+id+"/publish", body, nil, map[string]string{"draftId": id})
		if rec.Code != http.StatusAccepted {
			t.Fatalf("default policy: %d %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("unknown or malformed revision hash", func(t *testing.T) {
		s := newTestStack(t, "author")
		_, id, _ := createDraft(t, s, "sre-triage", pieceJSON("tool", "k", validPin, "clear"))
		body, _ := json.Marshal(map[string]string{"revisionHash": otherPin})
		rec := s.runWith(t, authz.CapPublish, s.h.publish, http.MethodPost,
			"/v1/workspaces/"+testWorkspace+"/drafts/"+id+"/publish", body, nil, map[string]string{"draftId": id})
		if rec.Code != http.StatusNotFound {
			t.Fatalf("unknown hash: %d", rec.Code)
		}
		body, _ = json.Marshal(map[string]string{"revisionHash": "v2.1.0"})
		rec = s.runWith(t, authz.CapPublish, s.h.publish, http.MethodPost,
			"/v1/workspaces/"+testWorkspace+"/drafts/"+id+"/publish", body, nil, map[string]string{"draftId": id})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("malformed hash: %d %s", rec.Code, rec.Body.String())
		}
	})
}

func TestPublishCoreHandoff(t *testing.T) {
	release := "sha256:" + strings.Repeat("ab", 32)
	t.Run("commits Core release digest onto the draft", func(t *testing.T) {
		s := newTestStack(t, "author")
		_, id, hash := createDraft(t, s, "sre-triage", pieceJSON("tool", "k", validPin, "clear"))
		pub := &fakePublisher{result: PublishResult{ReleaseDigest: release}}
		s.h.deps.Publisher = pub
		body, _ := json.Marshal(map[string]string{"revisionHash": hash})
		rec := s.runWith(t, authz.CapPublish, s.h.publish, http.MethodPost,
			"/v1/workspaces/"+testWorkspace+"/drafts/"+id+"/publish", body,
			map[string]string{"Idempotency-Key": "pub-core-1"}, map[string]string{"draftId": id})
		if rec.Code != http.StatusCreated {
			t.Fatalf("publish: %d %s", rec.Code, rec.Body.String())
		}
		m := decodeBody(t, rec)
		if m["outcome"] != "published" || m["releaseDigest"] != release {
			t.Fatalf("publish outcome: %s", rec.Body.String())
		}
		if pub.calls != 1 || pub.last.RevisionHash != hash || pub.last.IdempotencyKey != "pub-core-1" {
			t.Fatalf("handoff input: %+v", pub.last)
		}
		rec = s.runWith(t, authz.CapDraftsRead, s.h.getDraft, http.MethodGet,
			"/v1/workspaces/"+testWorkspace+"/drafts/"+id, nil, nil, map[string]string{"draftId": id})
		d := decodeBody(t, rec)
		if d["status"] != "published" || d["published_digest"] != release {
			t.Fatalf("draft after Core publish: %s", rec.Body.String())
		}
	})

	t.Run("policy-denied names ruleIds", func(t *testing.T) {
		s := newTestStack(t, "author")
		_, id, hash := createDraft(t, s, "sre-triage", pieceJSON("tool", "k", validPin, "clear"))
		s.h.deps.Publisher = &fakePublisher{err: &PublishDeniedError{
			Detail: "license rule failed", RuleIDs: []string{"publish-license"},
		}}
		body, _ := json.Marshal(map[string]string{"revisionHash": hash})
		rec := s.runWith(t, authz.CapPublish, s.h.publish, http.MethodPost,
			"/v1/workspaces/"+testWorkspace+"/drafts/"+id+"/publish", body, nil, map[string]string{"draftId": id})
		if rec.Code != http.StatusConflict {
			t.Fatalf("denied: %d %s", rec.Code, rec.Body.String())
		}
		if typ := problemType(t, rec); !strings.Contains(typ, "studio-not-publishable") {
			t.Fatalf("problem type: %s", typ)
		}
		if ids, _ := decodeBody(t, rec)["ruleIds"].([]any); len(ids) != 1 || ids[0] != "publish-license" {
			t.Fatalf("ruleIds: %s", rec.Body.String())
		}
	})

	t.Run("Core conflict maps to 409", func(t *testing.T) {
		s := newTestStack(t, "author")
		_, id, hash := createDraft(t, s, "sre-triage", pieceJSON("tool", "k", validPin, "clear"))
		s.h.deps.Publisher = &fakePublisher{err: &PublishConflictError{Detail: "expected version 2 does not match"}}
		body, _ := json.Marshal(map[string]string{"revisionHash": hash})
		rec := s.runWith(t, authz.CapPublish, s.h.publish, http.MethodPost,
			"/v1/workspaces/"+testWorkspace+"/drafts/"+id+"/publish", body, nil, map[string]string{"draftId": id})
		if rec.Code != http.StatusConflict {
			t.Fatalf("conflict: %d %s", rec.Code, rec.Body.String())
		}
		if typ := problemType(t, rec); !strings.Contains(typ, "studio-not-publishable") {
			t.Fatalf("problem type: %s", typ)
		}
		if detail, _ := decodeBody(t, rec)["detail"].(string); !strings.Contains(detail, "expected version 2") {
			t.Fatalf("conflict detail: %s", rec.Body.String())
		}
	})

	t.Run("fail-closed precheck is retryable 503", func(t *testing.T) {
		s := newTestStack(t, "author")
		_, id, hash := createDraft(t, s, "sre-triage", pieceJSON("tool", "k", validPin, "clear"))
		s.h.deps.Publisher = &fakePublisher{err: ErrPublishPrecheckUnavailable}
		body, _ := json.Marshal(map[string]string{"revisionHash": hash})
		rec := s.runWith(t, authz.CapPublish, s.h.publish, http.MethodPost,
			"/v1/workspaces/"+testWorkspace+"/drafts/"+id+"/publish", body, nil, map[string]string{"draftId": id})
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("precheck unavailable: %d %s", rec.Code, rec.Body.String())
		}
		if typ := problemType(t, rec); !strings.Contains(typ, "policy-precheck-unavailable") {
			t.Fatalf("problem type: %s", typ)
		}
	})

	t.Run("Core pending parks the draft", func(t *testing.T) {
		s := newTestStack(t, "author")
		_, id, hash := createDraft(t, s, "sre-triage", pieceJSON("tool", "k", validPin, "clear"))
		s.h.deps.Publisher = &fakePublisher{result: PublishResult{Pending: true}}
		body, _ := json.Marshal(map[string]string{"revisionHash": hash})
		rec := s.runWith(t, authz.CapPublish, s.h.publish, http.MethodPost,
			"/v1/workspaces/"+testWorkspace+"/drafts/"+id+"/publish", body, nil, map[string]string{"draftId": id})
		if rec.Code != http.StatusAccepted {
			t.Fatalf("pending: %d %s", rec.Code, rec.Body.String())
		}
		rec = s.runWith(t, authz.CapDraftsRead, s.h.getDraft, http.MethodGet,
			"/v1/workspaces/"+testWorkspace+"/drafts/"+id, nil, nil, map[string]string{"draftId": id})
		if decodeBody(t, rec)["status"] != "publishing" {
			t.Fatalf("draft after pending: %s", rec.Body.String())
		}
	})
}

// Idempotency-Key replays the recorded outcome for an identical body and
// refuses a key reuse with different bytes.
func TestPublishIdempotentReplay(t *testing.T) {
	s := newTestStack(t, "author")
	_, id, hash := createDraft(t, s, "sre-triage", pieceJSON("tool", "k", validPin, "clear"))
	s.policy.verdict = PolicyPending
	headers := map[string]string{"Idempotency-Key": "publish-1"}
	body, _ := json.Marshal(map[string]string{"revisionHash": hash})

	rec := s.runWith(t, authz.CapPublish, s.h.publish, http.MethodPost,
		"/v1/workspaces/"+testWorkspace+"/drafts/"+id+"/publish", body, headers, map[string]string{"draftId": id})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("first publish: %d %s", rec.Code, rec.Body.String())
	}
	replay := s.runWith(t, authz.CapPublish, s.h.publish, http.MethodPost,
		"/v1/workspaces/"+testWorkspace+"/drafts/"+id+"/publish", body, headers, map[string]string{"draftId": id})
	if replay.Code != http.StatusAccepted || !bytes.Equal(replay.Body.Bytes(), rec.Body.Bytes()) {
		t.Fatalf("replay: %d %s vs %s", replay.Code, replay.Body.String(), rec.Body.String())
	}

	other, _ := json.Marshal(map[string]string{"revisionHash": otherPin})
	rec = s.runWith(t, authz.CapPublish, s.h.publish, http.MethodPost,
		"/v1/workspaces/"+testWorkspace+"/drafts/"+id+"/publish", other, headers, map[string]string{"draftId": id})
	if rec.Code != http.StatusConflict {
		t.Fatalf("key reuse with different body: %d %s", rec.Code, rec.Body.String())
	}
}

func TestCreateIdempotentReplay(t *testing.T) {
	s := newTestStack(t, "author")
	headers := map[string]string{"Idempotency-Key": "create-1"}
	rec := s.run(t, authz.CapDraftsWrite, s.h.createDraft, http.MethodPost,
		"/v1/workspaces/"+testWorkspace+"/drafts", draftBody("sre-triage", pieceJSON("tool", "k", validPin, "clear")), headers)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d", rec.Code)
	}
	replay := s.run(t, authz.CapDraftsWrite, s.h.createDraft, http.MethodPost,
		"/v1/workspaces/"+testWorkspace+"/drafts", draftBody("sre-triage", pieceJSON("tool", "k", validPin, "clear")), headers)
	if replay.Code != http.StatusCreated || !bytes.Equal(replay.Body.Bytes(), rec.Body.Bytes()) {
		t.Fatalf("create replay: %d %s vs %s", replay.Code, replay.Body.String(), rec.Body.String())
	}
}

func TestCatalogRoutes(t *testing.T) {
	t.Run("unwired relay is 501", func(t *testing.T) {
		s := newTestStack(t, "viewer")
		s.h.deps.Catalog = nil
		rec := s.run(t, authz.CapDraftsRead, s.h.browseCatalog, http.MethodGet,
			"/v1/workspaces/"+testWorkspace+"/catalog", nil, nil)
		if rec.Code != http.StatusNotImplemented {
			t.Fatalf("unwired catalog: %d %s", rec.Code, rec.Body.String())
		}
	})
	t.Run("stub relay and cursor", func(t *testing.T) {
		s := newTestStack(t, "viewer")
		s.catalog.page = CatalogPage{Body: []byte(`{"items":[]}`), NextCursor: "cur-1"}
		rec := s.run(t, authz.CapDraftsRead, s.h.browseCatalog, http.MethodGet,
			"/v1/workspaces/"+testWorkspace+"/catalog?kind=tool", nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("catalog: %d %s", rec.Code, rec.Body.String())
		}
		if rec.Header().Get("X-Next-Cursor") != "cur-1" {
			t.Fatal("X-Next-Cursor must relay")
		}
		if s.catalog.last.Kind != "tool" {
			t.Fatal("kind must forward to the source")
		}
	})
	t.Run("bad kind is 400", func(t *testing.T) {
		s := newTestStack(t, "viewer")
		rec := s.run(t, authz.CapDraftsRead, s.h.browseCatalog, http.MethodGet,
			"/v1/workspaces/"+testWorkspace+"/catalog?kind=agent", nil, nil)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("bad kind: %d", rec.Code)
		}
	})
	t.Run("source outage is 503", func(t *testing.T) {
		s := newTestStack(t, "viewer")
		s.catalog.err = errors.New("core unreachable")
		s.h.deps.Catalog = errCatalog{errors.New("core unreachable")}
		rec := s.run(t, authz.CapDraftsRead, s.h.browseCatalog, http.MethodGet,
			"/v1/workspaces/"+testWorkspace+"/catalog", nil, nil)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("outage: %d", rec.Code)
		}
	})
}

type errCatalog struct{ err error }

func (e errCatalog) Browse(context.Context, CatalogRequest) (CatalogPage, error) {
	return CatalogPage{}, e.err
}

func TestAuthzGates(t *testing.T) {
	t.Run("unauthenticated is 401", func(t *testing.T) {
		s := newTestStack(t, "author")
		req := httptest.NewRequest(http.MethodGet, "/v1/workspaces/"+testWorkspace+"/drafts", nil)
		req.SetPathValue("workspaceId", testWorkspace)
		rec := httptest.NewRecorder()
		s.auth.Require(authz.CapDraftsRead, s.h.listDrafts).ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("no token: %d %s", rec.Code, rec.Body.String())
		}
	})
	t.Run("viewer cannot publish", func(t *testing.T) {
		s := newTestStack(t, "viewer")
		body, _ := json.Marshal(map[string]string{"revisionHash": validPin})
		rec := s.runWith(t, authz.CapPublish, s.h.publish, http.MethodPost,
			"/v1/workspaces/"+testWorkspace+"/drafts/draft-1/publish", body, nil, map[string]string{"draftId": "draft-1"})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("viewer publish: %d %s", rec.Code, rec.Body.String())
		}
		if typ := problemType(t, rec); !strings.Contains(typ, "forbidden") {
			t.Fatalf("problem type: %s", typ)
		}
	})
	t.Run("viewer can read", func(t *testing.T) {
		s := newTestStack(t, "viewer")
		rec := s.run(t, authz.CapDraftsRead, s.h.listDrafts, http.MethodGet,
			"/v1/workspaces/"+testWorkspace+"/drafts", nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("viewer read: %d", rec.Code)
		}
	})
}

// Cross-principal key reuse never replays or discloses another
// principal's recorded response: scopes embed the caller principal, so
// the same key is an independent namespace per caller.
func TestIdempotencyPrincipalBound(t *testing.T) {
	s1 := newTestStack(t, "author")
	s2 := newTestStack(t, "author")
	s2.backend = s1.backend
	s2.h.deps.Backend = s1.backend
	s2.actor.Store(func() *string { v := "user-2"; return &v }())

	headers := map[string]string{"Idempotency-Key": "shared-key"}
	rec1 := s1.run(t, authz.CapDraftsWrite, s1.h.createDraft, http.MethodPost,
		"/v1/workspaces/"+testWorkspace+"/drafts", draftBody("first-principal", pieceJSON("tool", "k", validPin, "clear")), headers)
	if rec1.Code != http.StatusCreated {
		t.Fatalf("first principal: %d %s", rec1.Code, rec1.Body.String())
	}
	id1 := decodeBody(t, rec1)["id"].(string)

	rec2 := s2.run(t, authz.CapDraftsWrite, s2.h.createDraft, http.MethodPost,
		"/v1/workspaces/"+testWorkspace+"/drafts", draftBody("second-principal", pieceJSON("tool", "k", validPin, "clear")), headers)
	if rec2.Code != http.StatusCreated {
		t.Fatalf("second principal: %d %s", rec2.Code, rec2.Body.String())
	}
	if bytes.Contains(rec2.Body.Bytes(), []byte(id1)) || bytes.Equal(rec2.Body.Bytes(), rec1.Body.Bytes()) {
		t.Fatalf("cross-principal key must not replay the recorded response: %s", rec2.Body.String())
	}
	if decodeBody(t, rec2)["id"] == id1 {
		t.Fatal("second principal received the first principal draft id")
	}

	// The first principal still replays its own record.
	rec3 := s1.run(t, authz.CapDraftsWrite, s1.h.createDraft, http.MethodPost,
		"/v1/workspaces/"+testWorkspace+"/drafts", draftBody("first-principal", pieceJSON("tool", "k", validPin, "clear")), headers)
	if rec3.Code != http.StatusCreated || !bytes.Equal(rec3.Body.Bytes(), rec1.Body.Bytes()) {
		t.Fatalf("same-principal replay broken: %d %s", rec3.Code, rec3.Body.String())
	}
}

// A scope at its recorded-response quota refuses new keyed writes with
// 429 before doing work; replays of stored records stay answerable.
func TestIdempotencyQuota(t *testing.T) {
	s := newTestStack(t, "author")
	scope := scopeCreate + ":" + testWorkspace + ":" + testActor
	for i := 0; i < store.IdempotencyQuota; i++ {
		s.backend.idem[fmt.Sprintf("k%04d|%s", i, scope)] = store.IdemRecord{
			Key: fmt.Sprintf("k%04d", i), Scope: scope, BodyHash: "x", Status: 201, Body: []byte("{}"),
		}
	}
	headers := map[string]string{"Idempotency-Key": "over-quota"}
	rec := s.run(t, authz.CapDraftsWrite, s.h.createDraft, http.MethodPost,
		"/v1/workspaces/"+testWorkspace+"/drafts", draftBody("sre-triage", pieceJSON("tool", "k", validPin, "clear")), headers)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("over-quota write: %d %s", rec.Code, rec.Body.String())
	}
	if typ := problemType(t, rec); !strings.Contains(typ, "studio-idempotency-quota") {
		t.Fatalf("problem type: %s", typ)
	}

	// An existing record replays even with the scope at quota.
	s.backend.idem["stored|"+scope] = store.IdemRecord{
		Key: "stored", Scope: scope, BodyHash: bodyFingerprint(draftBody("sre-triage", pieceJSON("tool", "k", validPin, "clear"))),
		Status: http.StatusCreated, Body: []byte("{\"replayed\":true}"),
	}
	rec = s.run(t, authz.CapDraftsWrite, s.h.createDraft, http.MethodPost,
		"/v1/workspaces/"+testWorkspace+"/drafts", draftBody("sre-triage", pieceJSON("tool", "k", validPin, "clear")), map[string]string{"Idempotency-Key": "stored"})
	if rec.Code != http.StatusCreated || !bytes.Contains(rec.Body.Bytes(), []byte("replayed")) {
		t.Fatalf("replay under quota: %d %s", rec.Code, rec.Body.String())
	}
}

// Revision content hashes are unique per workspace: identical configs
// register independently in distinct workspaces, and the same workspace
// still refuses duplicate content.
func TestRevisionHashWorkspaceScoped(t *testing.T) {
	s := newTestStack(t, "author")
	body := draftBody("same-config", pieceJSON("tool", "k", validPin, "clear"))
	rec := s.run(t, authz.CapDraftsWrite, s.h.createDraft, http.MethodPost,
		"/v1/workspaces/"+testWorkspace+"/drafts", body, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("first workspace: %d %s", rec.Code, rec.Body.String())
	}

	other := "22222222-2222-7222-8222-222222222222"
	s.workspace.Store(func() *string { v := other; return &v }())
	rec = s.run(t, authz.CapDraftsWrite, s.h.createDraft, http.MethodPost,
		"/v1/workspaces/"+other+"/drafts", body, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("second workspace: %d %s", rec.Code, rec.Body.String())
	}

	s.workspace.Store(func() *string { v := testWorkspace; return &v }())
	rec = s.run(t, authz.CapDraftsWrite, s.h.createDraft, http.MethodPost,
		"/v1/workspaces/"+testWorkspace+"/drafts", body, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate content in one workspace: %d %s", rec.Code, rec.Body.String())
	}
	if typ := problemType(t, rec); !strings.Contains(typ, "conflict") {
		t.Fatalf("problem type: %s", typ)
	}
}

// The registered router rejects malformed UUID path values with 400 before
// authorization or handlers reach UUID-typed SQL predicates.
func TestRegisteredRouterRejectsMalformedUUIDPaths(t *testing.T) {
	s := newTestStack(t, "viewer")
	deps := s.h.deps
	deps.Auth = s.auth
	mux := http.NewServeMux()
	if err := Register(mux, deps); err != nil {
		t.Fatalf("register: %v", err)
	}
	const bad = "not-a-uuid"
	const validDraft = "33333333-3333-7333-8333-333333333333"
	cases := []struct {
		name, method, path string
	}{
		{"create draft workspace", http.MethodPost, "/v1/workspaces/" + bad + "/drafts"},
		{"list drafts workspace", http.MethodGet, "/v1/workspaces/" + bad + "/drafts"},
		{"get draft workspace", http.MethodGet, "/v1/workspaces/" + bad + "/drafts/" + validDraft},
		{"patch draft workspace", http.MethodPatch, "/v1/workspaces/" + bad + "/drafts/" + validDraft},
		{"delete draft workspace", http.MethodDelete, "/v1/workspaces/" + bad + "/drafts/" + validDraft},
		{"create revision workspace", http.MethodPost, "/v1/workspaces/" + bad + "/drafts/" + validDraft + "/revisions"},
		{"list revisions workspace", http.MethodGet, "/v1/workspaces/" + bad + "/drafts/" + validDraft + "/revisions"},
		{"get revision workspace", http.MethodGet, "/v1/workspaces/" + bad + "/drafts/" + validDraft + "/revisions/1"},
		{"publish workspace", http.MethodPost, "/v1/workspaces/" + bad + "/drafts/" + validDraft + "/publish"},
		{"catalog workspace", http.MethodGet, "/v1/workspaces/" + bad + "/catalog"},
		{"get draft id", http.MethodGet, "/v1/workspaces/" + testWorkspace + "/drafts/" + bad},
		{"list revisions id", http.MethodGet, "/v1/workspaces/" + testWorkspace + "/drafts/" + bad + "/revisions"},
		{"publish draft id", http.MethodPost, "/v1/workspaces/" + testWorkspace + "/drafts/" + bad + "/publish"},
		{"uppercase workspace id", http.MethodGet, "/v1/workspaces/" + strings.ToUpper("abcdef01-2345-6789-abcd-ef0123456789") + "/drafts"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			req.Header.Set("Authorization", "Bearer "+s.token(t))
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status: %d %s", rec.Code, rec.Body.String())
			}
			if typ := problemType(t, rec); !strings.Contains(typ, "invalid-input") {
				t.Fatalf("problem type: %s", typ)
			}
		})
	}

	// A well-formed path reaches the authorized handler unchanged.
	req := httptest.NewRequest(http.MethodGet, "/v1/workspaces/"+testWorkspace+"/drafts", nil)
	req.Header.Set("Authorization", "Bearer "+s.token(t))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid UUID path: %d %s", rec.Code, rec.Body.String())
	}
}
