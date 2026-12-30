package authz

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/weftplane/weftplane-studio/internal/httpx"
	"github.com/weftplane/weftplane-studio/internal/ratelimit"
)

// Forwarding headers: the resolved principal rides every human-originated
// spoke call to Core, keyed to the inbound request id. Spoke-side code
// must never accept these from a client — studio only ever SENDS them.
const (
	HeaderActorType   = "X-Weftplane-Actor-Type"
	HeaderActorID     = "X-Weftplane-Actor-Id"
	HeaderWorkspaceID = "X-Weftplane-Workspace-Id"
	HeaderRole        = "X-Weftplane-Role"
)

// PrincipalContext is the resolved principal forwarded on outbound calls:
// actor identity, the workspace scope of the request, the role resolved
// server-side, and the request id tying the call to its inbound request.
type PrincipalContext struct {
	ActorType   string
	ActorID     string
	WorkspaceID string
	Role        string
	RequestID   string
}

// SetHeaders writes the forwarding headers onto an outbound request.
func (c PrincipalContext) SetHeaders(h http.Header) {
	h.Set(HeaderActorType, c.ActorType)
	h.Set(HeaderActorID, c.ActorID)
	if c.WorkspaceID != "" {
		h.Set(HeaderWorkspaceID, c.WorkspaceID)
	}
	if c.Role != "" {
		h.Set(HeaderRole, c.Role)
	}
}

// Authorizer authenticates requests and enforces the capability table.
type Authorizer struct {
	Verifier     *Verifier
	Introspector *Introspector
	Table        Table
	Limiter      *ratelimit.Limiter
}

// New wires the authorizer.
func New(v *Verifier, i *Introspector, t Table) *Authorizer {
	return &Authorizer{Verifier: v, Introspector: i, Table: t}
}

type principalKey struct{}

// Principal is the authenticated caller attached to the request context.
type Principal struct {
	ActorType string
	ActorID   string
	SessionID string
	Workspace string
	Role      string
}

// PrincipalOf returns the authenticated principal, or ok=false when the
// request did not authenticate.
func PrincipalOf(r *http.Request) (Principal, bool) {
	p, ok := r.Context().Value(principalKey{}).(Principal)
	return p, ok && p.ActorID != ""
}

// workspacePattern extracts the workspace path segment of
// /v1/workspaces/{ws}/... routes.
const workspacePrefix = "/v1/workspaces/"

func workspaceOf(path string) string {
	rest, ok := strings.CutPrefix(path, workspacePrefix)
	if !ok {
		return ""
	}
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		return rest[:i]
	}
	return rest
}

// Require authenticates the request and enforces capability for the
// workspace in the path. Unauthenticated is a 401 problem; an
// authenticated caller without the capability is a 403 studio-forbidden.
func (a *Authorizer) Require(capability string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := bearerToken(r)
		if token == "" {
			httpx.WriteProblem(w, r, httpx.Problem{
				Type: "unauthenticated", Title: "Authentication required", Status: http.StatusUnauthorized,
			})
			return
		}
		claims, err := a.Verifier.Verify(r.Context(), token, time.Now())
		if err != nil {
			httpx.WriteProblem(w, r, httpx.Problem{
				Type: "unauthenticated", Title: "Authentication required", Status: http.StatusUnauthorized,
			})
			return
		}
		ws := workspaceOf(r.URL.Path)
		role, err := a.Introspector.Role(r.Context(), token, ws)
		if err != nil {
			httpx.WriteProblem(w, r, httpx.Problem{
				Type: "introspection-unavailable", Title: "Role resolution unavailable",
				Status: http.StatusServiceUnavailable,
			})
			return
		}
		if !a.Table.Allows(role, capability) {
			httpx.WriteProblem(w, r, httpx.Problem{
				Type: "studio-forbidden", Title: "Insufficient role", Status: http.StatusForbidden,
			})
			return
		}
		if a.Limiter != nil && !a.Limiter.Enforce(w, r, claims.Subject, ratelimit.ClassOf(r.Method, r.URL.Path)) {
			return
		}
		p := Principal{
			ActorType: claims.Type,
			ActorID:   claims.Subject,
			SessionID: claims.Session,
			Workspace: ws,
			Role:      role,
		}
		h(w, r.WithContext(context.WithValue(r.Context(), principalKey{}, p)))
	}
}

// WhoamiHandler relays the resolved principal view: studio validates the
// session, then Core's own principal+bindings view for the presented
// token is relayed verbatim — studio must not render its own bindings
// interpretation as authoritative.
func (a *Authorizer) WhoamiHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := bearerToken(r)
		if token == "" {
			httpx.WriteProblem(w, r, httpx.Problem{
				Type: "unauthenticated", Title: "Authentication required", Status: http.StatusUnauthorized,
			})
			return
		}
		claims, err := a.Verifier.Verify(r.Context(), token, time.Now())
		if err != nil {
			httpx.WriteProblem(w, r, httpx.Problem{
				Type: "unauthenticated", Title: "Authentication required", Status: http.StatusUnauthorized,
			})
			return
		}
		if a.Limiter != nil && !a.Limiter.Enforce(w, r, claims.Subject, ratelimit.ClassOf(r.Method, r.URL.Path)) {
			return
		}
		body, status, err := a.Introspector.Whoami(r.Context(), token)
		if err != nil {
			httpx.WriteProblem(w, r, httpx.Problem{
				Type: "introspection-unavailable", Title: "Role resolution unavailable",
				Status: http.StatusServiceUnavailable,
			})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}
}

func bearerToken(r *http.Request) string {
	auth := r.Header.Get("Authorization")
	if auth == "" {
		return ""
	}
	if rest, ok := strings.CutPrefix(auth, "Bearer "); ok {
		return strings.TrimSpace(rest)
	}
	return ""
}
