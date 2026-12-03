// Draft CRUD: create (initial revision hashed and stored), read, list,
// revision-forking edit, soft delete. Writes honor Idempotency-Key by
// replaying the recorded response for the same key+scope+body.
package composition

import (
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"time"

	"github.com/weftplane/weftplane-studio/internal/authz"
	"github.com/weftplane/weftplane-studio/internal/store"
)

var ifMatchShape = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

type draftJSON struct {
	ID              string          `json:"id"`
	WorkspaceID     string          `json:"workspace_id"`
	ProjectID       *string         `json:"project_id"`
	Name            string          `json:"name"`
	Status          string          `json:"status"`
	Revision        int             `json:"revision"`
	RevisionHash    string          `json:"revision_hash"`
	PublishedDigest *string         `json:"published_digest"`
	EvalSetRefs     json.RawMessage `json:"eval_set_refs"`
	CreatedAt       string          `json:"created_at"`
	UpdatedAt       string          `json:"updated_at"`
}

func marshalDraft(d store.DraftRow) []byte {
	refs := json.RawMessage(d.EvalSetRefs)
	if len(refs) == 0 {
		refs = json.RawMessage("[]")
	}
	b, _ := json.Marshal(draftJSON{
		ID: d.ID, WorkspaceID: d.WorkspaceID, ProjectID: d.ProjectID,
		Name: d.Name, Status: d.Status, Revision: d.Revision, RevisionHash: d.RevisionHash,
		PublishedDigest: d.PublishedDigest, EvalSetRefs: refs,
		CreatedAt: d.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt: d.UpdatedAt.UTC().Format(time.RFC3339),
	})
	return b
}

func (h *handlers) nowUTC() time.Time { return h.deps.Now().UTC() }

func (h *handlers) readBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		failInput(w, r, "request body is missing, malformed, or over the size cap")
		return nil, false
	}
	return raw, true
}

// callerID resolves the forwarded principal for created_by attribution.
func callerID(r *http.Request) (string, bool) {
	p, ok := authz.PrincipalOf(r)
	return p.ActorID, ok && p.ActorID != ""
}

// idempotencyKey reads the replay key; the contract bounds it at 255
// characters. Empty means the caller opted out of replay protection.
func idempotencyKey(r *http.Request) (string, error) {
	key := r.Header.Get("Idempotency-Key")
	if key == "" {
		return "", nil
	}
	if len(key) > 255 {
		return "", badInput("Idempotency-Key must be at most 255 characters")
	}
	return key, nil
}

// replayAnswers writes the recorded response for a retried write, or
// reports whether the request should proceed.
func (h *handlers) replayAnswers(w http.ResponseWriter, r *http.Request, scope string, rawBody []byte) bool {
	key, err := idempotencyKey(r)
	if err != nil {
		h.fail(w, r, err)
		return true
	}
	if key == "" {
		return false
	}
	rec, err := h.deps.Backend.IdemGet(r.Context(), key, scope)
	if err != nil {
		h.fail(w, r, err)
		return true
	}
	if rec == nil {
		return false
	}
	if rec.BodyHash != bodyFingerprint(rawBody) {
		httpxConflict(w, r, "Idempotency-Key was already used with a different request body")
		return true
	}
	writeJSON(w, rec.Status, json.RawMessage(rec.Body))
	return true
}

func httpxConflict(w http.ResponseWriter, r *http.Request, detail string) {
	httpxWriteProblem(w, r, "conflict", http.StatusConflict, detail)
}

func httpxWriteProblem(w http.ResponseWriter, r *http.Request, slug string, status int, detail string) {
	httpxProblem(w, r, slug, status, detail)
}

func (h *handlers) recordIdempotency(r *http.Request, scope string, rawBody []byte, status int, body []byte) {
	key, err := idempotencyKey(r)
	if err != nil || key == "" {
		return
	}
	_ = h.deps.Backend.IdemPut(r.Context(), key, scope, bodyFingerprint(rawBody), status, body)
}

// draftStatusFor maps piece policy states onto the draft state machine:
// all-clear compositions are ready; any pending piece keeps draft.
func draftStatusFor(in *parsedInput) string {
	if in.allClear() {
		return "ready"
	}
	return "draft"
}

func (h *handlers) createDraft(w http.ResponseWriter, r *http.Request) {
	ws := r.PathValue("workspaceId")
	raw, ok := h.readBody(w, r)
	if !ok {
		return
	}
	createdBy, ok := callerID(r)
	if !ok {
		writeUnauthenticated(w, r)
		return
	}
	if h.replayAnswers(w, r, scopeCreate+":"+ws+":"+createdBy, raw) {
		return
	}
	in, err := parseDraftInput(raw)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	canonical, err := buildRevisionBody(in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	now := h.nowUTC()
	row, err := h.deps.Backend.CreateDraft(r.Context(), store.CreateDraftParams{
		ID: store.UUIDv7(), WorkspaceID: ws, Name: in.Name,
		Status: draftStatusFor(in), CreatedBy: createdBy, CreatedAt: now,
		EvalSetRefs:  json.RawMessage(in.EvalSetRefs),
		RevisionHash: revisionHash(canonical), RevisionBody: canonical,
	})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	body := marshalDraft(row)
	h.recordIdempotency(r, scopeCreate+":"+ws+":"+createdBy, raw, http.StatusCreated, body)
	writeJSON(w, http.StatusCreated, json.RawMessage(body))
}

func (h *handlers) getDraft(w http.ResponseWriter, r *http.Request) {
	row, err := h.deps.Backend.GetDraft(r.Context(), r.PathValue("workspaceId"), r.PathValue("draftId"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, json.RawMessage(marshalDraft(row)))
}

func (h *handlers) listDrafts(w http.ResponseWriter, r *http.Request) {
	cursor, limit, err := parsePage(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	rows, next, err := h.deps.Backend.ListDrafts(r.Context(), r.PathValue("workspaceId"), cursor, limit)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	items := make([]json.RawMessage, 0, len(rows))
	for _, d := range rows {
		items = append(items, json.RawMessage(marshalDraft(d)))
	}
	if next != "" {
		w.Header().Set("X-Next-Cursor", next)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// patchDraft is revision-forking edit: the body replaces the draft
// content and forks a new immutable revision (design-studio.md §3.3).
func (h *handlers) patchDraft(w http.ResponseWriter, r *http.Request) {
	h.forkRevision(w, r, scopePatch)
}

func (h *handlers) deleteDraft(w http.ResponseWriter, r *http.Request) {
	var ifMatch *string
	if v := r.Header.Get("If-Match"); v != "" {
		if !ifMatchShape.MatchString(v) {
			failInput(w, r, "If-Match must carry the base revision hash (sha256:…)")
			return
		}
		ifMatch = &v
	}
	err := h.deps.Backend.DeleteDraft(r.Context(), r.PathValue("workspaceId"), r.PathValue("draftId"), ifMatch)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
