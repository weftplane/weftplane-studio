// The catalog relay over Core's artifact search proxy (C1 /v1/artifacts
// → Registry C2 /v1/search): the composition.CatalogSource
// implementation the wiring lane sets on composition.Deps.Catalog.
// Registry response shapes are relayed verbatim — studio renders no
// catalog of its own; visibility filtering is Core/Registry-side.
package coreclient

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/weftplane/weftplane-studio/internal/composition"
)

var _ composition.CatalogSource = (*Client)(nil)

// emptySearch is the honest result for kind=tool: tools are free-string
// capabilities (design-registry.md §5.8.6) with no catalog artifacts
// behind them, so the page is well-formed and empty.
const emptySearch = `{"results":[],"facets":{}}`

// Browse relays one search page. Kind maps onto the Registry artifact
// type (subAgent → agent); kind=tool short-circuits to an empty page.
func (c *Client) Browse(ctx context.Context, req composition.CatalogRequest) (composition.CatalogPage, error) {
	q := url.Values{"workspace": {req.WorkspaceID}}
	if req.Kind != "" {
		if req.Kind == "tool" {
			return composition.CatalogPage{Body: json.RawMessage(emptySearch)}, nil
		}
		typ, ok := kindToType[req.Kind]
		if !ok {
			return composition.CatalogPage{}, fmt.Errorf("coreclient: unknown catalog kind %q", req.Kind)
		}
		q.Set("type", typ)
	}
	if req.Cursor != "" {
		q.Set("cursor", req.Cursor)
	}
	if req.Limit > 0 {
		q.Set("limit", strconv.Itoa(req.Limit))
	}
	status, body, err := c.get(ctx, "/v1/artifacts", q)
	if err != nil {
		return composition.CatalogPage{}, err
	}
	if status != http.StatusOK {
		return composition.CatalogPage{}, fmt.Errorf("coreclient: search status %d: %s", status, truncate(body))
	}
	var page struct {
		NextCursor *string `json:"nextCursor"`
	}
	if err := json.Unmarshal(body, &page); err != nil {
		return composition.CatalogPage{}, fmt.Errorf("coreclient: search decode: %w", err)
	}
	next := ""
	if page.NextCursor != nil {
		next = *page.NextCursor
	}
	return composition.CatalogPage{Body: json.RawMessage(body), NextCursor: next}, nil
}
