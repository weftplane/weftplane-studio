// The draft/revision surface of the Studio API: draft CRUD, revision
// forking over canonical-JSON content hashes, pin validation, the
// publish state machine, and the catalog relay (package doc in doc.go).
package composition

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/weftplane/weftplane-studio/internal/authz"
	"github.com/weftplane/weftplane-studio/internal/httpx"
	"github.com/weftplane/weftplane-studio/internal/store"
)

// Backend is the persistence seam the route layer codes against;
// *store.Store is the production implementation.
type Backend interface {
	CreateDraft(ctx context.Context, p store.CreateDraftParams) (store.DraftRow, error)
	GetDraft(ctx context.Context, workspaceID, draftID string) (store.DraftRow, error)
	ListDrafts(ctx context.Context, workspaceID, cursor string, limit int) ([]store.DraftRow, string, error)
	DeleteDraft(ctx context.Context, workspaceID, draftID string, ifMatch *string) error
	InsertRevision(ctx context.Context, p store.InsertRevisionParams) (store.RevisionRow, error)
	ListRevisions(ctx context.Context, workspaceID, draftID, cursor string, limit int) ([]store.RevisionRow, string, error)
	GetRevision(ctx context.Context, workspaceID, draftID string, revision int) (store.RevisionRow, error)
	GetRevisionByHash(ctx context.Context, workspaceID, draftID, hash string) (store.RevisionRow, error)
	ApplyPublish(ctx context.Context, p store.PublishParams) (store.DraftRow, error)
	IdemGet(ctx context.Context, key, scope string) (*store.IdemRecord, error)
	IdemPut(ctx context.Context, key, scope, bodyHash string, status int, body []byte) error
}

var _ Backend = (*store.Store)(nil)

// Deps carries the wired collaborators. Backend and Auth are required;
// Policy, Catalog, Publisher, PromptResolver, and Now default when nil.
type Deps struct {
	Backend        Backend
	Auth           *authz.Authorizer
	Policy         PolicyChecker
	Catalog        CatalogSource
	Publisher      Publisher
	PromptResolver PromptResolver
	Now            func() time.Time
}

// Register mounts the composition routes on mux. Every route sits under
// authorization; the capability mapping follows the contract's route
// table (drafts:read / drafts:write / publish).
func Register(mux *http.ServeMux, d Deps) error {
	if d.Backend == nil {
		return errors.New("composition: Backend is required")
	}
	if d.Auth == nil {
		return errors.New("composition: Auth is required")
	}
	if d.Policy == nil {
		d.Policy = DefaultPolicyChecker{}
	}
	if d.Catalog == nil {
		d.Catalog = unconfiguredCatalog{}
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	h := &handlers{deps: d}
	const ws = "/v1/workspaces/{workspaceId}"
	const draft = ws + "/drafts/{draftId}"

	mux.Handle("POST "+ws+"/drafts", guardUUIDPaths(d.Auth.Require(authz.CapDraftsWrite, h.createDraft), "workspaceId"))
	mux.Handle("GET "+ws+"/drafts", guardUUIDPaths(d.Auth.Require(authz.CapDraftsRead, h.listDrafts), "workspaceId"))
	mux.Handle("GET "+draft, guardUUIDPaths(d.Auth.Require(authz.CapDraftsRead, h.getDraft), "workspaceId", "draftId"))
	mux.Handle("PATCH "+draft, guardUUIDPaths(d.Auth.Require(authz.CapDraftsWrite, h.patchDraft), "workspaceId", "draftId"))
	mux.Handle("DELETE "+draft, guardUUIDPaths(d.Auth.Require(authz.CapDraftsWrite, h.deleteDraft), "workspaceId", "draftId"))
	mux.Handle("POST "+draft+"/revisions", guardUUIDPaths(d.Auth.Require(authz.CapDraftsWrite, h.createRevision), "workspaceId", "draftId"))
	mux.Handle("GET "+draft+"/revisions", guardUUIDPaths(d.Auth.Require(authz.CapDraftsRead, h.listRevisions), "workspaceId", "draftId"))
	mux.Handle("GET "+draft+"/revisions/{revision}", guardUUIDPaths(d.Auth.Require(authz.CapDraftsRead, h.getRevision), "workspaceId", "draftId"))
	mux.Handle("POST "+draft+"/publish", guardUUIDPaths(d.Auth.Require(authz.CapPublish, h.publish), "workspaceId", "draftId"))
	mux.Handle("GET "+ws+"/catalog", guardUUIDPaths(d.Auth.Require(authz.CapDraftsRead, h.browseCatalog), "workspaceId"))
	return nil
}

// guardUUIDPaths rejects malformed UUID path values before authorization
// or any handler reaches a UUID-typed SQL predicate.
func guardUUIDPaths(next http.Handler, names ...string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !pathUUIDs(w, r, names...) {
			return
		}
		next.ServeHTTP(w, r)
	})
}

func pathUUIDs(w http.ResponseWriter, r *http.Request, names ...string) bool {
	for _, n := range names {
		if !uuidShape(r.PathValue(n)) {
			failInput(w, r, n+" must be a UUID")
			return false
		}
	}
	return true
}

// uuidShape requires a canonical lowercase UUID (what Core and Studio
// return); uppercase would cast in SQL yet miss authz's case-sensitive match.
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
			if !isLowerHex(c) {
				return false
			}
		}
	}
	return true
}

func isLowerHex(c rune) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')
}

type handlers struct {
	deps Deps
}

// policy falls back to the zero-config checker when the Core-backed one
// is not wired yet; catalog falls back to the not-implemented source.
func (h *handlers) policy() PolicyChecker {
	if h.deps.Policy != nil {
		return h.deps.Policy
	}
	return DefaultPolicyChecker{}
}

func (h *handlers) catalog() CatalogSource {
	if h.deps.Catalog != nil {
		return h.deps.Catalog
	}
	return unconfiguredCatalog{}
}

func (h *handlers) publisher() Publisher { return h.deps.Publisher }

const (
	maxBodyBytes = 2 << 20 // draft and publish bodies
	defaultLimit = 50
	maxLimit     = 500
)

// Idempotency scopes: a key is bound to one route and one resource, so a
// reused key cannot replay across drafts or routes.
const (
	scopeCreate  = "drafts:create"
	scopeFork    = "drafts:revise"
	scopePatch   = "drafts:patch"
	scopePublish = "drafts:publish"
)

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

// problemTitles keeps problem rendering data-driven; slugs are the
// contract's, statuses carry the semantics.
var problemTitles = map[string]string{
	"invalid-input":               "Invalid input",
	"not-found":                   "Not found",
	"conflict":                    "Conflict",
	"internal":                    "Internal error",
	"studio-pin-invalid":          "Invalid pin",
	"studio-draft-conflict":       "Draft conflict",
	"studio-not-publishable":      "Not publishable",
	"studio-forbidden":            "Forbidden",
	"studio-publish-unavailable":  "Publish unavailable",
	"policy-precheck-unavailable": "Policy pre-check unavailable",
	"studio-idempotency-quota":    "Idempotency quota exceeded",
}

func problemTitle(slug string) string {
	if t, ok := problemTitles[slug]; ok {
		return t
	}
	return "Request failed"
}

// namedPiece is the offending-piece extension member carried on
// studio-pin-invalid and studio-not-publishable bodies.
type namedPiece struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Digest string `json:"digest"`
	Reason string `json:"reason"`
}

// writePieceProblem mirrors httpx.WriteProblem with the piece extension
// member set; httpx.Problem has no piece field and is not editable here.
func writePieceProblem(w http.ResponseWriter, r *http.Request, slug string, status int, detail string, piece namedPiece) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.Header().Set("X-Request-Id", httpx.RequestID(r))
	w.WriteHeader(status)
	_, _ = w.Write(marshalPieceProblem(slug, status, detail, piece, r))
}

// marshalPieceProblem renders the piece-bearing problem body: the full
// type URI and the requestId extension member ride along.
func marshalPieceProblem(slug string, status int, detail string, piece namedPiece, r *http.Request) []byte {
	body := struct {
		Type      string     `json:"type"`
		Title     string     `json:"title"`
		Status    int        `json:"status"`
		Detail    string     `json:"detail,omitempty"`
		RequestID string     `json:"requestId,omitempty"`
		Piece     namedPiece `json:"piece"`
	}{
		Type:      httpx.ProblemBase + slug,
		Title:     problemTitle(slug),
		Status:    status,
		Detail:    detail,
		RequestID: httpx.RequestID(r),
		Piece:     piece,
	}
	b, _ := json.Marshal(body)
	return b
}

// failInput renders a 400 invalid-input problem.
func failInput(w http.ResponseWriter, r *http.Request, detail string) {
	httpxProblem(w, r, "invalid-input", http.StatusBadRequest, detail)
}

func writeUnauthenticated(w http.ResponseWriter, r *http.Request) {
	httpxProblem(w, r, "unauthenticated", http.StatusUnauthorized, "authentication required")
}

// httpxProblem renders a problem+json through the shared conventions.
func httpxProblem(w http.ResponseWriter, r *http.Request, slug string, status int, detail string) {
	httpx.WriteProblem(w, r, httpx.Problem{
		Type: slug, Title: problemTitle(slug), Status: status, Detail: detail,
	})
}

// fail maps a store or validation error onto the convention set; the
// switch is exhaustive over the sentinel errors the backend returns.
func (h *handlers) fail(w http.ResponseWriter, r *http.Request, err error) {
	var ie *inputError
	if errors.As(err, &ie) {
		if ie.Piece != nil {
			writePieceProblem(w, r, ie.Type, ie.Status, ie.Detail, *ie.Piece)
			return
		}
		httpx.WriteProblem(w, r, httpx.Problem{
			Type: ie.Type, Title: problemTitle(ie.Type), Status: ie.Status, Detail: ie.Detail,
		})
		return
	}
	switch {
	case errors.Is(err, store.ErrDraftNotFound):
		httpx.WriteProblem(w, r, httpx.Problem{
			Type: "not-found", Title: problemTitle("not-found"), Status: http.StatusNotFound,
			Detail: "no such resource in this workspace",
		})
	case errors.Is(err, store.ErrDraftStaleBase):
		httpx.WriteProblem(w, r, httpx.Problem{
			Type: "studio-draft-conflict", Title: problemTitle("studio-draft-conflict"),
			Status: http.StatusConflict, Detail: "If-Match does not match the current revision hash",
		})
	case errors.Is(err, store.ErrRevisionDuplicateHash):
		httpx.WriteProblem(w, r, httpx.Problem{
			Type: "conflict", Title: problemTitle("conflict"), Status: http.StatusConflict,
			Detail: "an identical revision already exists: revisions are content-addressed and append-only",
		})
	case errors.Is(err, store.ErrDraftDuplicateName):
		httpx.WriteProblem(w, r, httpx.Problem{
			Type: "conflict", Title: problemTitle("conflict"), Status: http.StatusConflict,
			Detail: "a draft with this name already exists in the workspace",
		})
	case errors.Is(err, store.ErrDraftPublishState):
		httpx.WriteProblem(w, r, httpx.Problem{
			Type: "conflict", Title: problemTitle("conflict"), Status: http.StatusConflict,
			Detail: "publish state conflict: the draft already committed a different revision or has a publish in flight",
		})
	case errors.Is(err, store.ErrInvalidCursor):
		failInput(w, r, "invalid cursor")
	case errors.Is(err, store.ErrIdempotencyQuota):
		httpx.WriteProblem(w, r, httpx.Problem{
			Type: "studio-idempotency-quota", Title: problemTitle("studio-idempotency-quota"),
			Status: http.StatusTooManyRequests,
			Detail: "idempotency-key write quota exceeded for this principal/scope",
		})
	default:
		httpx.WriteProblem(w, r, httpx.Problem{
			Type: "internal", Title: problemTitle("internal"), Status: http.StatusInternalServerError,
		})
	}
}
