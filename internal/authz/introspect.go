package authz

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// introspection is the cached resolved role for one token+workspace pair.
type introspection struct {
	role  string
	stamp time.Time
}

// Introspector re-checks the resolved role server-side via Core's whoami
// surface: the presented token is forwarded, and the workspace-scoped
// binding supplies the role. Entries are cached keyed by the token's
// SHA-256 (never the raw token) with a bounded staleness; on a failed
// refresh the last resolved role is reused only within the staleness
// cap — past the cap, or with no snapshot yet, the check denies.
type Introspector struct {
	coreURL string
	client  *http.Client
	ttl     time.Duration
	stale   time.Duration

	mu      sync.Mutex
	entries map[string]introspection
}

// IntrospectorOption adjusts an introspector before first use.
type IntrospectorOption func(*Introspector)

// WithStaleness caps how long the last-known role may be reused when
// introspection fails (default 60s).
func WithStaleness(d time.Duration) IntrospectorOption {
	return func(i *Introspector) { i.stale = d }
}

// NewIntrospector builds an introspector against the Core base URL. ttl
// is the fresh-serve bound; the failure-reuse cap is the staleness
// option (default 60s).
func NewIntrospector(coreURL string, ttl time.Duration, opts ...IntrospectorOption) *Introspector {
	i := &Introspector{
		coreURL: coreURL,
		client:  &http.Client{Timeout: 5 * time.Second},
		ttl:     ttl,
		stale:   60 * time.Second,
		entries: map[string]introspection{},
	}
	for _, opt := range opts {
		opt(i)
	}
	return i
}

// Whoami relays Core's whoami view for the presented token, uncached —
// it is the principal's own view of their bindings, not an RBAC input.
func (i *Introspector) Whoami(ctx context.Context, token string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, i.coreURL+"/v1/whoami", nil)
	if err != nil {
		return nil, http.StatusInternalServerError, fmt.Errorf("authz: whoami request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := i.client.Do(req)
	if err != nil {
		return nil, http.StatusServiceUnavailable, fmt.Errorf("authz: whoami call: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, http.StatusBadGateway, fmt.Errorf("authz: whoami read: %w", err)
	}
	return body, resp.StatusCode, nil
}

// Role resolves the caller's effective role over workspaceID. An empty
// role means no covering binding: deny.
func (i *Introspector) Role(ctx context.Context, token, workspaceID string) (string, error) {
	sum := sha256.Sum256([]byte(token))
	cacheKey := hex.EncodeToString(sum[:]) + "|" + workspaceID

	i.mu.Lock()
	if e, ok := i.entries[cacheKey]; ok && time.Since(e.stamp) < i.ttl {
		i.mu.Unlock()
		return e.role, nil
	}
	i.mu.Unlock()

	role, err := i.resolve(ctx, token, workspaceID)
	if err != nil {
		// Reuse the last snapshot only within the staleness cap: the
		// bound degrades, it does not open — past the cap the check
		// denies. No snapshot yet: fail closed.
		i.mu.Lock()
		if e, ok := i.entries[cacheKey]; ok && time.Since(e.stamp) < i.stale {
			i.mu.Unlock()
			return e.role, nil
		}
		i.mu.Unlock()
		return "", err
	}

	i.mu.Lock()
	if len(i.entries) > 4096 { // bound key churn (token rotation) growth
		i.entries = map[string]introspection{}
	}
	i.entries[cacheKey] = introspection{role: role, stamp: time.Now()}
	i.mu.Unlock()
	return role, nil
}

type whoamiBinding struct {
	Scope       string          `json:"scope"`
	Workspace   *string         `json:"workspace"`
	WorkspaceID *string         `json:"workspaceId"`
	Role        json.RawMessage `json:"role"`
}

type whoamiDoc struct {
	Principal struct {
		Type string `json:"type"`
		ID   string `json:"id"`
	} `json:"principal"`
	Bindings []whoamiBinding `json:"bindings"`
}

// resolve forwards the token to Core's whoami and extracts the effective
// role for the workspace: a workspace-scope binding wins; a platform
// binding covers every workspace. Custom-role-only grants resolve to
// viewer — the custom rules were already enforced Core-side, and the
// forwarded role only needs to satisfy studio's read matrix.
func (i *Introspector) resolve(ctx context.Context, token, workspaceID string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, i.coreURL+"/v1/whoami", nil)
	if err != nil {
		return "", fmt.Errorf("authz: introspection request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := i.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("authz: introspection call: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return "", fmt.Errorf("authz: introspection status %d: %s", resp.StatusCode, truncate(body))
	}
	var doc whoamiDoc
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		return "", fmt.Errorf("authz: introspection decode: %w", err)
	}

	role := ""
	platformRole := ""
	for _, b := range doc.Bindings {
		name, custom := roleName(b.Role)
		if name == "" && !custom {
			continue
		}
		switch {
		case b.Scope == "workspace" && bindingMatchesWorkspace(b, workspaceID):
			if role == "" {
				role = bindingRole(name, custom)
			}
		case b.Scope == "platform":
			if platformRole == "" {
				platformRole = bindingRole(name, custom)
			}
		}
	}
	if role == "" {
		role = platformRole
	}
	return role, nil
}

// bindingMatchesWorkspace matches on the workspace UUID when Core supplies
// workspaceId; display-name matching is only for legacy bindings that carry
// no UUID. Mixing the two would let a workspace named like another's UUID
// match the wrong binding.
func bindingMatchesWorkspace(b whoamiBinding, workspaceID string) bool {
	if b.WorkspaceID != nil {
		return *b.WorkspaceID == workspaceID
	}
	return b.Workspace != nil && *b.Workspace == workspaceID
}

// roleName extracts a built-in role name; custom returns custom=true.
// Core emits role as an object ({name} or {customRoleId}); a bare string
// is accepted for legacy whoami shapes.
func roleName(raw json.RawMessage) (name string, custom bool) {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strings.TrimSpace(s), false
	}
	var ref struct {
		CustomRoleID string `json:"customRoleId"`
		Name         string `json:"name"`
	}
	if err := json.Unmarshal(raw, &ref); err != nil {
		return "", false
	}
	if strings.TrimSpace(ref.CustomRoleID) != "" {
		return "viewer", true
	}
	return strings.TrimSpace(ref.Name), false
}

func bindingRole(name string, custom bool) string {
	if custom {
		return "viewer"
	}
	return name
}

func truncate(b []byte) string {
	if len(b) > 256 {
		return string(b[:256])
	}
	return string(b)
}
