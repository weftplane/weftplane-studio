package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.yaml.in/yaml/v3"

	"github.com/weftplane/weftplane-studio/api"
	"github.com/weftplane/weftplane-studio/internal/authz"
	"github.com/weftplane/weftplane-studio/internal/composition"
	"github.com/weftplane/weftplane-studio/internal/config"
	"github.com/weftplane/weftplane-studio/internal/coreclient"
	"github.com/weftplane/weftplane-studio/internal/evalsets"
	"github.com/weftplane/weftplane-studio/internal/gateway"
	"github.com/weftplane/weftplane-studio/internal/grading"
	"github.com/weftplane/weftplane-studio/internal/httpx"
	"github.com/weftplane/weftplane-studio/internal/runs"
	"github.com/weftplane/weftplane-studio/internal/store"
	"github.com/weftplane/weftplane-studio/internal/workflows"
)

// promptResolver adapts Core's prompt-artifact lookup to composition's
// publish-time prompt resolution seam without composition importing coreclient.
type promptResolver struct {
	client *coreclient.Client
}

func (p promptResolver) FetchPromptMaterial(ctx context.Context, workspaceID, name, digest string) (composition.PromptMaterial, error) {
	art, err := p.client.FetchPromptArtifact(ctx, workspaceID, name, digest)
	if err != nil {
		if errors.Is(err, coreclient.ErrPieceUnresolvable) {
			return composition.PromptMaterial{}, fmt.Errorf("%w: %v", composition.ErrPromptUnresolvable, err)
		}
		return composition.PromptMaterial{}, fmt.Errorf("%w: %v", composition.ErrPublishUnavailable, err)
	}
	mat := composition.PromptMaterial{Description: art.Description}
	for _, t := range art.Templates {
		mat.Templates = append(mat.Templates, struct{ Body string }{Body: t.Body})
	}
	if art.ModelHints != nil {
		mat.ModelHints = &struct{ Providers []string }{Providers: append([]string(nil), art.ModelHints.Providers...)}
	}
	return mat, nil
}

// apiDeps carries the module collaborators assembled and fail-fast
// checked in run(). Policy and judge are nil in the dev posture:
// composition falls back to its zero-config checker and unconfigured
// catalog, and llm-judge yields the typed not-configured verdict.
type apiDeps struct {
	store   *store.Store
	auth    *authz.Authorizer
	policy  *coreclient.Client
	gateway *gateway.Client
	judge   grading.JudgeClient
}

// apiHandler assembles the TLS API surface: the OpenAPI 3.1 document at
// /openapi.json (the contract description, not data), the session set
// under /auth, the module surfaces under authorization, and the versioned
// REST 501 for routes whose modules land later — clients always see the
// convention set, never a bare 404. The built SPA is the catch-all
// static surface.
func apiHandler(cfg config.Config, deps apiDeps, log *slog.Logger) http.Handler {
	openapiJSON, err := openapiDocument()
	if err != nil {
		// The embedded spec is compiled in; a conversion failure is a
		// build-time bug, not a runtime condition.
		panic("openapi spec: " + err.Error())
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /openapi.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(openapiJSON)
	})
	mux.HandleFunc("GET /v1/whoami", deps.auth.WhoamiHandler())
	auth := &authHandlers{
		authorizer: deps.auth,
		sessions:   newCoreSessions(cfg.CoreURL),
		pickup:     cfg.PickupEnabled,
		secure:     cfg.CookieSecure,
	}
	auth.register(mux)
	// Module surfaces mount with a backing store and authorizer; the
	// surface unit tests run store-less and keep the 501 convention for
	// every /v1 route.
	if deps.store != nil && deps.auth != nil {
		var publisher composition.Publisher
		var resolver composition.PromptResolver
		if deps.policy != nil {
			publisher = deps.policy
			resolver = promptResolver{client: deps.policy}
		}
		if err := composition.Register(mux, composition.Deps{
			Backend:        deps.store,
			Auth:           deps.auth,
			Policy:         deps.policy,
			Catalog:        deps.policy,
			Publisher:      publisher,
			PromptResolver: resolver,
			Now:            time.Now,
		}); err != nil {
			panic("composition register: " + err.Error())
		}
		evalsets.Register(mux, evalsets.Deps{
			Store:   deps.store,
			Auth:    deps.auth,
			Ruleset: cfg.RedactionRuleset,
			Now:     time.Now,
		})
		if err := runs.Register(mux, runs.Deps{
			Backend: deps.store,
			Auth:    deps.auth,
			Now:     time.Now,
			Limits: runs.Limits{
				TokenCap:      cfg.BudgetTokenCapDefault,
				CostCapMicros: cfg.BudgetCostCapMicrosDefault,
			},
			WorkspaceSandboxLimit: cfg.WorkspaceSandboxLimit,
			TranscriptCap:         cfg.TranscriptMessageCap,
		}); err != nil {
			panic("runs register: " + err.Error())
		}
		if err := workflows.Register(mux, workflows.Deps{
			Backend: deps.store,
			Auth:    deps.auth,
			Now:     time.Now,
		}); err != nil {
			panic("workflows register: " + err.Error())
		}
	}
	for _, prefix := range []string{"/v1/", "/auth/"} {
		mux.HandleFunc(prefix, func(w http.ResponseWriter, r *http.Request) {
			httpx.WriteProblem(w, r, httpx.Problem{
				Type:   "not-implemented",
				Title:  "Surface not implemented yet",
				Status: http.StatusNotImplemented,
			})
		})
	}
	mux.Handle("/", staticHandler(cfg.StaticDir))

	var h http.Handler = mux
	h = httpx.Recover(func(msg string, v any) { log.Warn(msg, "panic", v) })(h)
	h = requireStudioMarker(h)
	h = httpx.Middleware("/v1/", "/auth/")(h)
	return h
}

// openapiDocument converts the embedded OpenAPI YAML to JSON once.
func openapiDocument() ([]byte, error) {
	var doc any
	if err := yaml.Unmarshal(api.Spec(), &doc); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// opsHandler is the unauthenticated ops surface: /healthz, /readyz,
// /metrics on the ops port only.
func opsHandler(st *store.Store) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if err := st.Ping(r.Context()); err != nil {
			httpx.WriteProblem(w, r, httpx.Problem{
				Type: "unready", Title: "Database unreachable", Status: http.StatusServiceUnavailable,
			})
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("ok"))
	})
	mux.Handle("GET /metrics", promhttp.Handler())
	return httpx.Recover(nil)(mux)
}
