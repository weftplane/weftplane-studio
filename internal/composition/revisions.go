// Revision surfaces: save a new fork, page the immutable history, and
// the ratified revision-body route the diff view renders from.
package composition

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/weftplane/weftplane-studio/internal/store"
)

type revisionJSON struct {
	SchemaVersion int             `json:"schemaVersion"`
	Name          string          `json:"name"`
	Base          json.RawMessage `json:"base"`
	Values        json.RawMessage `json:"values"`
	Revision      int             `json:"revision"`
	RevisionHash  string          `json:"revisionHash"`
	Pieces        json.RawMessage `json:"pieces"`
	CreatedBy     string          `json:"created_by"`
	CreatedAt     string          `json:"created_at"`
}

// marshalRevision renders a stored revision: content members come from
// the canonical body, server-assigned members from the row.
func marshalRevision(row store.RevisionRow) []byte {
	var sb storedRevisionBody
	_ = json.Unmarshal(row.Body, &sb)
	b, _ := json.Marshal(revisionJSON{
		SchemaVersion: sb.SchemaVersion, Name: sb.Name,
		Base: nilJSON(sb.Base), Values: nilJSON(sb.Values), Pieces: nilJSON(sb.Pieces),
		Revision: row.Revision, RevisionHash: row.RevisionHash,
		CreatedBy: row.CreatedBy, CreatedAt: row.CreatedAt.UTC().Format(time.RFC3339),
	})
	return b
}

func nilJSON(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return json.RawMessage("null")
	}
	return raw
}

func (h *handlers) createRevision(w http.ResponseWriter, r *http.Request) {
	h.forkRevision(w, r, scopeFork)
}

// forkRevision is the shared save path: validate, hash the canonical
// body, fork. Both PATCH and POST /revisions land here — the contract
// gives them the same body and response.
func (h *handlers) forkRevision(w http.ResponseWriter, r *http.Request, scope string) {
	ws := r.PathValue("workspaceId")
	draftID := r.PathValue("draftId")
	raw, ok := h.readBody(w, r)
	if !ok {
		return
	}
	createdBy, ok := callerID(r)
	if !ok {
		writeUnauthenticated(w, r)
		return
	}
	if h.replayAnswers(w, r, scope+":"+ws+":"+draftID+":"+createdBy, raw) {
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
	var ifMatch *string
	if v := r.Header.Get("If-Match"); v != "" {
		if !ifMatchShape.MatchString(v) {
			failInput(w, r, "If-Match must carry the base revision hash (sha256:…)")
			return
		}
		ifMatch = &v
	}
	row, err := h.deps.Backend.InsertRevision(r.Context(), store.InsertRevisionParams{
		WorkspaceID: ws, DraftID: draftID, Name: in.Name,
		EvalSetRefs: json.RawMessage(in.EvalSetRefs), RevisionHash: revisionHash(canonical),
		RevisionBody: canonical, CreatedBy: createdBy, At: h.nowUTC(),
		IfMatch: ifMatch, NextStatus: draftStatusFor(in),
	})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	body := marshalRevision(row)
	h.recordIdempotency(r, scope+":"+ws+":"+draftID+":"+createdBy, raw, http.StatusCreated, body)
	writeJSON(w, http.StatusCreated, json.RawMessage(body))
}

func (h *handlers) listRevisions(w http.ResponseWriter, r *http.Request) {
	ws := r.PathValue("workspaceId")
	draftID := r.PathValue("draftId")
	cursor, limit, err := parsePage(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if _, err := h.deps.Backend.GetDraft(r.Context(), ws, draftID); err != nil {
		h.fail(w, r, err)
		return
	}
	rows, next, err := h.deps.Backend.ListRevisions(r.Context(), ws, draftID, cursor, limit)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	items := make([]json.RawMessage, 0, len(rows))
	for _, row := range rows {
		items = append(items, json.RawMessage(marshalRevision(row)))
	}
	if next != "" {
		w.Header().Set("X-Next-Cursor", next)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *handlers) getRevision(w http.ResponseWriter, r *http.Request) {
	revNum, err := strconv.Atoi(r.PathValue("revision"))
	if err != nil || revNum < 1 {
		failInput(w, r, "revision must be a positive integer")
		return
	}
	row, err := h.deps.Backend.GetRevision(r.Context(), r.PathValue("workspaceId"), r.PathValue("draftId"), revNum)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, json.RawMessage(marshalRevision(row)))
}
