// The workflow authoring routes: create (with the revision
// discipline), list, and validate. All validation is write-time; the
// stored document is inert.
package workflows

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/weftplane/weftplane-studio/internal/authz"
	"github.com/weftplane/weftplane-studio/internal/httpx"
	"github.com/weftplane/weftplane-studio/internal/store"
)

// Backend is the persistence seam; *store.Store is production.
type Backend interface {
	CreateWorkflow(ctx context.Context, p store.CreateWorkflowParams) (store.WorkflowRow, error)
	ListWorkflows(ctx context.Context, workspaceID, cursor string, limit int) ([]store.WorkflowRow, string, error)
	IdemGet(ctx context.Context, key, scope string) (*store.IdemRecord, error)
	IdemPut(ctx context.Context, key, scope, bodyHash string, status int, body []byte) error
}

var _ Backend = (*store.Store)(nil)

// Deps carries the wired collaborators; Backend and Auth are required.
type Deps struct {
	Backend Backend
	Auth    *authz.Authorizer
	Now     func() time.Time
	// Options tunes validation; zero falls back to the defaults.
	Options Options
}

// Register mounts the workflow routes. Per the contract, authoring and
// validation both sit behind workflows:write; listing is workflows:read.
func Register(mux *http.ServeMux, d Deps) error {
	if d.Backend == nil {
		return errors.New("workflows: Backend is required")
	}
	if d.Auth == nil {
		return errors.New("workflows: Auth is required")
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	h := &handlers{deps: d}
	const ws = "/v1/workspaces/{workspaceId}"
	mux.Handle("POST "+ws+"/workflows", d.Auth.Require(authz.CapWorkflowsWrite, h.create))
	mux.Handle("GET "+ws+"/workflows", d.Auth.Require(authz.CapWorkflowsRead, h.list))
	mux.Handle("POST "+ws+"/workflows/validate", d.Auth.Require(authz.CapWorkflowsWrite, h.validate))
	return nil
}

type handlers struct {
	deps Deps
}

const (
	scopeCreate   = "workflows:create"
	scopeValidate = "workflows:validate"
	maxBodyBytes  = 2 << 20
	defaultLimit  = 50
	maxLimit      = 500
)

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func writeInvalid(w http.ResponseWriter, r *http.Request, errs []ValidationError) {
	httpx.WriteProblem(w, r, httpx.Problem{
		Type: "studio-manifest-invalid", Title: "Workflow validation failed",
		Status: http.StatusUnprocessableEntity, Details: errs,
	})
}

// create stores a workflow draft. The revision discipline is
// content-addressed: an identical spec under an existing name is a
// no-op answering the current revision; a changed spec forks the next
// immutable revision.
func (h *handlers) create(w http.ResponseWriter, r *http.Request) {
	if !pathUUIDs(w, r, "workspaceId") {
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		httpx.WriteProblem(w, r, httpx.Problem{Type: "invalid-input", Title: "Invalid input",
			Status: http.StatusBadRequest, Detail: "workflow body could not be read"})
		return
	}
	if !h.replay(w, r, scopeCreate, raw) {
		h.createInner(w, r, raw)
	}
}

func (h *handlers) createInner(w http.ResponseWriter, r *http.Request, raw []byte) {
	draft, errs := ParseDraft(raw)
	if len(errs) == 0 && draft != nil {
		errs = append(errs, Validate(draft.Spec, h.deps.Options)...)
	}
	if len(errs) > 0 {
		writeInvalid(w, r, errs)
		return
	}

	actorID := ""
	if p, ok := authz.PrincipalOf(r); ok {
		actorID = p.ActorID
	}
	hash, err := revisionHash(draft.Spec)
	if err != nil {
		httpx.WriteProblem(w, r, httpx.Problem{Type: "internal", Title: "Internal error",
			Status: http.StatusInternalServerError})
		return
	}
	row, err := h.deps.Backend.CreateWorkflow(r.Context(), store.CreateWorkflowParams{
		WorkspaceID:  r.PathValue("workspaceId"),
		Name:         draft.Name,
		CreatedBy:    actorID,
		RevisionHash: hash,
		Spec:         draft.RawSpec,
		At:           h.deps.Now(),
	})
	if err != nil {
		httpx.WriteProblem(w, r, httpx.Problem{Type: "internal", Title: "Internal error",
			Status: http.StatusInternalServerError})
		return
	}

	body, err := json.Marshal(draftResponse{
		ID: row.ID, WorkspaceID: row.WorkspaceID, Name: row.Name,
		Revision: row.Revision, RevisionHash: row.RevisionHash,
		Spec: json.RawMessage(row.Spec), CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	})
	if err != nil {
		httpx.WriteProblem(w, r, httpx.Problem{Type: "internal", Title: "Internal error",
			Status: http.StatusInternalServerError})
		return
	}
	h.record(r, scopeCreate, bodyFingerprint(raw), http.StatusCreated, body)
	writeJSON(w, http.StatusCreated, json.RawMessage(body))
}

// validate runs the suite without storing: 200 {"valid":true} or the
// 422 problem with the catalog details.
func (h *handlers) validate(w http.ResponseWriter, r *http.Request) {
	if !pathUUIDs(w, r, "workspaceId") {
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		httpx.WriteProblem(w, r, httpx.Problem{Type: "invalid-input", Title: "Invalid input",
			Status: http.StatusBadRequest, Detail: "workflow body could not be read"})
		return
	}
	if h.replay(w, r, scopeValidate, raw) {
		return
	}
	draft, errs := ParseDraft(raw)
	if len(errs) == 0 && draft != nil {
		errs = append(errs, Validate(draft.Spec, h.deps.Options)...)
	}
	if len(errs) > 0 {
		writeInvalid(w, r, errs)
		return
	}
	h.record(r, scopeValidate, bodyFingerprint(raw), http.StatusOK, []byte(`{"valid":true}`+"\n"))
	writeJSON(w, http.StatusOK, map[string]bool{"valid": true})
}

// list pages the workspace's workflow drafts.
func (h *handlers) list(w http.ResponseWriter, r *http.Request) {
	if !pathUUIDs(w, r, "workspaceId") {
		return
	}
	limit := defaultLimit
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxLimit {
			httpx.WriteProblem(w, r, httpx.Problem{Type: "invalid-input", Title: "Invalid input",
				Status: http.StatusBadRequest, Detail: "limit must be between 1 and 500"})
			return
		}
		limit = n
	}
	rows, next, err := h.deps.Backend.ListWorkflows(r.Context(), r.PathValue("workspaceId"),
		r.URL.Query().Get("cursor"), limit)
	if err != nil {
		httpx.WriteProblem(w, r, httpx.Problem{Type: "internal", Title: "Internal error",
			Status: http.StatusInternalServerError})
		return
	}
	items := make([]draftResponse, 0, len(rows))
	for _, row := range rows {
		items = append(items, draftResponse{
			ID: row.ID, WorkspaceID: row.WorkspaceID, Name: row.Name,
			Revision: row.Revision, RevisionHash: row.RevisionHash,
			Spec: json.RawMessage(row.Spec), CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
		})
	}
	if next != "" {
		w.Header().Set("X-Next-Cursor", next)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// draftResponse is the openapi WorkflowDraft: server-assigned envelope
// fields snake_case, the content hash camelCase, spec verbatim.
type draftResponse struct {
	ID           string          `json:"id"`
	WorkspaceID  string          `json:"workspace_id"`
	Name         string          `json:"name"`
	Revision     int             `json:"revision"`
	RevisionHash string          `json:"revisionHash"`
	Spec         json.RawMessage `json:"spec"`
	CreatedAt    time.Time       `json:"created_at"`
	UpdatedAt    time.Time       `json:"updated_at"`
}

// revisionHash content-addresses a spec: the re-marshal of the parsed
// struct is canonical (fixed field order, sorted map keys), so the same
// spec under different key order or whitespace hashes equal, while
// step and variable order — semantic — participates.
func revisionHash(spec *Spec) (string, error) {
	b, err := json.Marshal(spec)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

func bodyFingerprint(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// replay answers a recorded response for (key, scope) when the bytes
// match, refuses a key reuse with different bytes, and reports a miss.
func (h *handlers) replay(w http.ResponseWriter, r *http.Request, scope string, raw []byte) bool {
	key := r.Header.Get("Idempotency-Key")
	if key == "" {
		return false
	}
	rec, err := h.deps.Backend.IdemGet(r.Context(), key, scope)
	if err != nil {
		httpx.WriteProblem(w, r, httpx.Problem{Type: "internal", Title: "Internal error",
			Status: http.StatusInternalServerError})
		return true
	}
	if rec == nil {
		return false
	}
	if rec.BodyHash != bodyFingerprint(raw) {
		httpx.WriteProblem(w, r, httpx.Problem{Type: "conflict", Title: "Conflict",
			Status: http.StatusConflict,
			Detail: "Idempotency-Key already bound to a different request body"})
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(rec.Status)
	_, _ = w.Write(rec.Body)
	return true
}

func (h *handlers) record(r *http.Request, scope, bodyHash string, status int, body []byte) {
	key := r.Header.Get("Idempotency-Key")
	if key == "" {
		return
	}
	// Best-effort: a failed replay-record costs the replay guarantee
	// only, never the response already written.
	_ = h.deps.Backend.IdemPut(r.Context(), key, scope, bodyHash, status, body)
}

// pathUUIDs validates named path segments as UUID shapes so the store
// queries' uuid casts can never fail; malformed values are a 400.
func pathUUIDs(w http.ResponseWriter, r *http.Request, names ...string) bool {
	for _, n := range names {
		if !uuidShape(r.PathValue(n)) {
			httpx.WriteProblem(w, r, httpx.Problem{Type: "invalid-input", Title: "Invalid input",
				Status: http.StatusBadRequest, Detail: n + " must be a UUID"})
			return false
		}
	}
	return true
}

func uuidShape(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !isHex(c) {
				return false
			}
		}
	}
	return true
}

func isHex(c rune) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}
