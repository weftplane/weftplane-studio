// The catalog browser is a Core C2/C3 proxy: Registry response shapes
// are relayed verbatim, with visibility filtering (own ∪ share-grants ∪
// verified/featured) applied server-side by Core. Studio renders no
// catalog of its own.
package composition

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/weftplane/weftplane-studio/internal/httpx"
)

var catalogKinds = map[string]bool{kindTool: true, kindMCP: true, kindSkill: true, kindPrompt: true, kindSubAgent: true}

// ErrCatalogUnconfigured marks the pre-wiring state of the relay.
var ErrCatalogUnconfigured = errors.New("composition: catalog source not configured")

type CatalogRequest struct {
	WorkspaceID string
	Kind        string // "" browses all kinds
	Cursor      string
	Limit       int
}

// CatalogPage is the relayed Core response plus its pagination cursor.
type CatalogPage struct {
	Body       json.RawMessage
	NextCursor string
}

type CatalogSource interface {
	Browse(ctx context.Context, req CatalogRequest) (CatalogPage, error)
}

// unconfiguredCatalog is the default source until the Core client is
// wired; the route answers 501 not-implemented while it is mounted.
type unconfiguredCatalog struct{}

func (unconfiguredCatalog) Browse(context.Context, CatalogRequest) (CatalogPage, error) {
	return CatalogPage{}, ErrCatalogUnconfigured
}

func (h *handlers) browseCatalog(w http.ResponseWriter, r *http.Request) {
	ws := r.PathValue("workspaceId")
	kind := r.URL.Query().Get("kind")
	if kind != "" && !catalogKinds[kind] {
		failInput(w, r, "kind must be one of tool, mcp, skill, prompt, subAgent")
		return
	}
	cursor, limit, err := parsePage(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	page, err := h.catalog().Browse(r.Context(), CatalogRequest{
		WorkspaceID: ws, Kind: kind, Cursor: cursor, Limit: limit,
	})
	if err != nil {
		if errors.Is(err, ErrCatalogUnconfigured) {
			httpx.WriteProblem(w, r, httpx.Problem{
				Type: "not-implemented", Title: "Surface not implemented yet",
				Status: http.StatusNotImplemented,
				Detail: "the catalog relay is not wired to Core yet",
			})
			return
		}
		httpx.WriteProblem(w, r, httpx.Problem{
			Type: "internal", Title: problemTitle("internal"),
			Status: http.StatusServiceUnavailable, Detail: "catalog source unavailable",
		})
		return
	}
	if page.NextCursor != "" {
		w.Header().Set("X-Next-Cursor", page.NextCursor)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(page.Body)
}

// parsePage reads the shared cursor/limit convention (default 50, max
// 500); out-of-range or non-numeric limits are invalid input.
func parsePage(r *http.Request) (cursor string, limit int, err error) {
	limit = defaultLimit
	if v := r.URL.Query().Get("limit"); v != "" {
		n, convErr := strconv.Atoi(v)
		if convErr != nil || n < 1 || n > maxLimit {
			return "", 0, badInput("limit must be an integer between 1 and %d", maxLimit)
		}
		limit = n
	}
	return r.URL.Query().Get("cursor"), limit, nil
}
