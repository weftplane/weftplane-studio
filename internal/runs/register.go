package runs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/weftplane/weftplane-studio/internal/authz"
	"github.com/weftplane/weftplane-studio/internal/httpx"
	"github.com/weftplane/weftplane-studio/internal/store"
)

// Backend is the persistence seam the route layer codes against;
// *store.Store is the production implementation.
type Backend interface {
	CreateRun(ctx context.Context, p store.CreateRunParams) (store.RunRow, error)
	GetRun(ctx context.Context, workspaceID, runID string) (store.RunRow, error)
	ListRuns(ctx context.Context, workspaceID, cursor string, limit int) ([]store.RunRow, string, error)
	CountActiveRuns(ctx context.Context, workspaceID string) (int, error)
	TransitionRun(ctx context.Context, p store.TransitionRunParams) (store.RunRow, error)
	ListRunResults(ctx context.Context, runID, cursor string, limit int) ([]store.RunResultRow, string, error)
	AllRunResults(ctx context.Context, runID string) ([]store.RunResultRow, error)
	RunTranscript(ctx context.Context, workspaceID, runID, caseID string) ([]store.TranscriptRow, error)
	RecordCase(ctx context.Context, p store.CaseRecordParams) error
	EvalSetVersion(ctx context.Context, workspaceID, setID string, version int) (store.EvalSetVersionRow, error)
	IdemGet(ctx context.Context, key, scope string) (*store.IdemRecord, error)
	IdemPut(ctx context.Context, key, scope, bodyHash string, status int, body []byte) error
}

var _ Backend = (*store.Store)(nil)

// Deps carries the wired collaborators. Backend and Auth are required;
// the limits default to the platform policy when zero.
type Deps struct {
	Backend Backend
	Auth    *authz.Authorizer
	Now     func() time.Time

	// Limits is the workspace policy ceiling budgets clamp against.
	Limits Limits
	// WorkspaceSandboxLimit is the concurrent-sandbox cap; a submit
	// beyond it is a 429 studio-run-limit.
	WorkspaceSandboxLimit int
	// TranscriptCap bounds one transcript message (16 KiB per the
	// contract).
	TranscriptCap int
}

// Register mounts the run routes on mux. Capabilities follow the
// contract's route table (runs:read / runs:write / transcripts:read —
// the transcript surface is gated by transcripts:read).
func Register(mux *http.ServeMux, d Deps) error {
	if d.Backend == nil {
		return errors.New("runs: Backend is required")
	}
	if d.Auth == nil {
		return errors.New("runs: Auth is required")
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Limits.TokenCap == 0 && d.Limits.CostCapMicros == 0 {
		d.Limits = platformLimits()
	}
	if d.WorkspaceSandboxLimit == 0 {
		d.WorkspaceSandboxLimit = 3
	}
	if d.TranscriptCap == 0 {
		d.TranscriptCap = 16 << 10
	}
	h := &handlers{deps: d}
	const ws = "/v1/workspaces/{workspaceId}"
	const run = ws + "/runs/{runId}"

	mux.Handle("POST "+ws+"/runs", d.Auth.Require(authz.CapRunsWrite, h.submit))
	mux.Handle("GET "+ws+"/runs", d.Auth.Require(authz.CapRunsRead, h.list))
	mux.Handle("GET "+run, d.Auth.Require(authz.CapRunsRead, h.get))
	mux.Handle("GET "+run+"/results", d.Auth.Require(authz.CapRunsRead, h.results))
	mux.Handle("GET "+run+"/transcripts/{caseId}", d.Auth.Require(authz.CapTranscriptsRead, h.transcript))
	mux.Handle("POST "+run+"/compare", d.Auth.Require(authz.CapRunsRead, h.compare))
	mux.Handle("POST "+run+"/cancel", d.Auth.Require(authz.CapRunsWrite, h.cancel))
	return nil
}

type handlers struct {
	deps Deps
}

// Idempotency scopes: a key is bound to one route, so a reused key
// cannot replay across surfaces.
const (
	scopeSubmit  = "runs:submit"
	scopeCompare = "runs:compare"
	scopeCancel  = "runs:cancel"
)

const (
	maxBodyBytes = 2 << 20 // manifest bodies
	defaultLimit = 50
	maxLimit     = 500
)

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func writeProblem(w http.ResponseWriter, r *http.Request, slug, title string, status int, detail string, details any) {
	httpx.WriteProblem(w, r, httpx.Problem{
		Type: slug, Title: title, Status: status, Detail: detail, Details: details,
	})
}

var problemTitles = map[string]string{
	"invalid-input":           "Invalid input",
	"not-found":               "Not found",
	"conflict":                "Conflict",
	"internal":                "Internal error",
	"studio-manifest-invalid": "Manifest validation failed",
	"studio-run-limit":        "Run limit reached",
}

func (h *handlers) fail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, store.ErrRunNotFound):
		writeProblem(w, r, "not-found", problemTitles["not-found"], http.StatusNotFound,
			"no such resource in this workspace", nil)
	case errors.Is(err, store.ErrRunState):
		writeProblem(w, r, "conflict", problemTitles["conflict"], http.StatusConflict,
			"the run state refuses the requested transition: terminal runs are immutable", nil)
	case errors.Is(err, store.ErrInvalidCursor):
		writeProblem(w, r, "invalid-input", problemTitles["invalid-input"], http.StatusBadRequest,
			"invalid cursor", nil)
	default:
		writeProblem(w, r, "internal", problemTitles["internal"], http.StatusInternalServerError, "", nil)
	}
}

func (h *handlers) principalID(w http.ResponseWriter, r *http.Request) (string, bool) {
	p, ok := authz.PrincipalOf(r)
	if !ok {
		writeProblem(w, r, "unauthenticated", "Authentication required", http.StatusUnauthorized, "", nil)
		return "", false
	}
	return p.ActorID, true
}

// pathUUIDs validates every named path segment as a UUID shape so the
// queries' uuid casts can never fail; malformed values are a 400.
func pathUUIDs(w http.ResponseWriter, r *http.Request, names ...string) bool {
	for _, n := range names {
		if !uuidShape(r.PathValue(n)) {
			writeProblem(w, r, "invalid-input", problemTitles["invalid-input"], http.StatusBadRequest,
				n+" must be a UUID", nil)
			return false
		}
	}
	return true
}

// queryLimit parses ?limit= (default 50, max 500, the C13 convention).
func queryLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	v := r.URL.Query().Get("limit")
	if v == "" {
		return defaultLimit, true
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > maxLimit {
		writeProblem(w, r, "invalid-input", problemTitles["invalid-input"], http.StatusBadRequest,
			"limit must be between 1 and 500", nil)
		return 0, false
	}
	return n, true
}

// bodyFingerprint fingerprints raw request bytes for idempotency replay
// binding: a key re-presented with different bytes is a client error.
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
		h.fail(w, r, err)
		return true
	}
	if rec == nil {
		return false
	}
	if rec.BodyHash != bodyFingerprint(raw) {
		writeProblem(w, r, "conflict", problemTitles["conflict"], http.StatusConflict,
			"Idempotency-Key already bound to a different request body", nil)
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(rec.Status)
	_, _ = w.Write(rec.Body)
	return true
}

func (h *handlers) record(w http.ResponseWriter, r *http.Request, scope, bodyHash string, status int, body []byte) {
	key := r.Header.Get("Idempotency-Key")
	if key == "" {
		return
	}
	// Store exactly what writeJSON emits (Encoder appends a newline) so
	// a replay is byte-identical to the first response. A failed
	// replay-record only costs the replay guarantee, never the request.
	_ = h.deps.Backend.IdemPut(r.Context(), key, scope, bodyHash, status, append(body, '\n'))
}
