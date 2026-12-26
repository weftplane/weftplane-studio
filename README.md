# weftplane-studio

Agent composition and evaluation for [Weftplane](https://github.com/weftplane/weftplane):
assemble draft agent definitions from digest-pinned catalog pieces, author
eval sets and graders, drive graded evaluation in a Core-mediated `SandboxRun`
(see the executor wiring note below), and author/validate `AgentWorkflow`
documents.

**Status:** Alpha.

Studio is an optional management-plane add-on (D-studio-01): it sits on no
deploy/inference critical path, so its failure degrades authoring only. It is
not a runtime, catalog, policy engine, or telemetry store, and it never calls
the Kubernetes API — sandbox `SandboxRun` CRs are composed by Studio and
written through Core, then reconciled by the Operator.

## Capabilities

- **Composition** (`internal/composition`): drafts from digest-pinned catalog
  referrals; every save forks an immutable, content-addressed revision; catalog
  browsing relays Core's `/v1/artifacts` proxy. Publish re-validates pins and
  runs a per-piece policy pre-check through Core's `/v1/resolve` proxy (Gate
  rules apply; no Studio bypass).
- **Eval sets** (`internal/evalsets`): versioned case sets with immutable
  published versions and built-in graders — `exact-match`, `contains`,
  `regex`, `schema-json`, `numeric-tolerance`, `tool-sequence`, and
  `llm-judge` via Gateway. Persisted eval data and grader prose pass through
  the Lens redaction ruleset.
- **Runs** (`internal/runs`, `internal/executor`, `internal/sandbox`): manifest
  validation, budget clamping, results/compare/cancel endpoints, redacted
  transcripts (16 KiB per-message cap), and a crash-resumable single-run
  lifecycle driver (`queued → provisioning → running → finalizing →
  succeeded|failed|expired|cancelled`, with `budget-exhausted` as a failure
  modifier). Sandbox composition emits a `SandboxRun` with an inline,
  hash-verified definition (≤256 KiB), TTL cap (8 h), egress profiles
  `gateway` / `gateway+lens`, and applied budget caps.
- **Workflows** (`internal/workflows`): `AgentWorkflow` authoring and
  write-time validation only — no execution/controller in alpha.
- **Authz** (`internal/authz`): Core-issued JWT validation via Core JWKS,
  introspected role re-check, and a configurable role→capability table
  (`STUDIO_ROLE_CAPABILITIES`; alpha default `viewer` read, `author`/
  `deployer` read+write, `publisher`/`admin` add publish).
- **UI** (`web/`): React + Vite SPA served by `studio-api` — catalog browser,
  draft composer, revision history, and login (eval-set, run, and workflow UI
  is not built yet; their backend APIs exist).

Executor wiring: `STUDIO_EXECUTOR_ENABLED` defaults off. The executor uses
the real `CoreSandbox` and `GatewayEval` adapters: `CoreSandbox` calls Core
`POST /v1/sandboxes`, `GET /v1/sandboxes/{name}`, and
`POST /v1/sandboxes/{name}/teardown` (a non-problem 404 surfaces as
`ErrSandboxRouteAbsent`, so enabled runs back off and hold in `provisioning`
until the provision deadline); `GatewayEval` drives eval sessions through
the Gateway run lease and `/v1/infer`. `executor.New` requires Gateway,
Core, and Eval collaborators, and boot fails fast when the executor is
enabled without `STUDIO_CORE_URL` + `STUDIO_SERVICE_PRINCIPAL`,
`STUDIO_GATEWAY_URL`, or `STUDIO_EVAL_MODEL`. The chart template refuses to
render when `executor.enabled` is set with `replicaCount != 1`
(single-writer loop).

## Components and ports

- `cmd/studio-api` — Go binary. TLS REST API on **9447** (OpenAPI 3.1 at
  `/openapi.json`, source `api/openapi.yaml`) and unauthenticated ops surface
  on **8082** (`/healthz`, `/readyz`, `/metrics`). In-cluster,
  `STUDIO_DATABASE_URL`, TLS cert/key, `STUDIO_CORE_URL`, and
  `STUDIO_SERVICE_PRINCIPAL` are required, plus
  `STUDIO_GATEWAY_CREDENTIAL_FILE` when `STUDIO_GATEWAY_URL` is set (fail
  fast).
- `web/` — `studio-ui` SPA; embedded into the binary with the `studioembed`
  build tag or served from `STUDIO_STATIC_DIR`.
- `migrations/` — embedded Postgres migrations for the `studio` schema,
  applied in filename order and recorded in `studio.schema_migrations`.
- `chart/weftplane-studio` — Helm chart with ServiceAccount `studio` (no
  RBAC rules, `automountServiceAccountToken: false`; the projected Gateway
  token is mounted only when `gateway.url` is set), default-deny
  NetworkPolicy, and `weftplane.io/studio: "true"` pod labels.

Tag `v1.0.2` contains chart **1.0.2** with `appVersion: 1.0.2`; because the
image tag defaults to `v` + appVersion, both the checked-in chart and the chart
published to GHCR default to `ghcr.io/weftplane/weftplane-studio:v1.0.2`.
Umbrella v1.2.4 vendors chart 1.0.2 (disabled by default).

v1.0.2 fixes the SPA's `/v1/whoami` path and workspace-UUID selection,
normalizes the Registry catalog response shape, resolves UUID workspace bindings
server-side, validates canonical lowercase workspace/draft UUID path
parameters before database access, fixes first-page keyset pagination for
drafts and workflows, and serializes migrations across replicas with a Postgres
advisory lock. It requires **Core v1.0.9+** (`workspaceId` in whoami bindings)
for the workspace-UUID flow. See [CHANGELOG.md](CHANGELOG.md).

## Deploying

Install from GHCR with
`helm install weftplane-studio oci://ghcr.io/weftplane/weftplane-studio --version 1.0.2`,
or from `chart/weftplane-studio`. See
[chart/weftplane-studio/README.md](chart/weftplane-studio/README.md) for
prerequisites (database schema/role, TLS/DB/service-principal Secrets,
required `core.url`, projected Gateway token when `gateway.url` is set, and
executor prerequisites). Commonly set environment variables (defaults from
`internal/config/config.go`):

| Variable | Default | Purpose |
|---|---|---|
| `STUDIO_DATABASE_URL` | — (secret) | Studio DSN; role owns the `studio` schema |
| `STUDIO_CORE_URL` | — | Core C1 base URL; required in-cluster |
| `STUDIO_SERVICE_PRINCIPAL` | — (secret) | `sa/studio` credential for Core calls only; never logged |
| `STUDIO_TLS_CERT` / `STUDIO_TLS_KEY` | — (secret) | API TLS material; required in-cluster |
| `STUDIO_GATEWAY_URL` | — | Gateway C8 URL; unset leaves `llm-judge` not-configured and the executor without its Gateway collaborator |
| `STUDIO_GATEWAY_CREDENTIAL_FILE` | — (chart: `/var/run/secrets/weftplane/gateway-token`) | Projected SA token file (audience `weftplane-gateway`; kubelet-rotated, re-read per request) for Gateway exchange; required in-cluster when `STUDIO_GATEWAY_URL` is set |
| `STUDIO_EXECUTOR_ENABLED` | `false` | Boot the run lifecycle driver (requires Gateway, Core, and Eval collaborators) |
| `STUDIO_EVAL_MODEL` | — | Model the eval sessions ride through Gateway; required when the executor is enabled |
| `STUDIO_BUDGET_TOKEN_CAP_DEFAULT` | `200000` | Default run token budget cap |
| `STUDIO_BUDGET_COST_CAP_MICROS_DEFAULT` | `5000000` | Default run cost cap (micros) |
| `STUDIO_WORKSPACE_SANDBOX_LIMIT` | `3` | Concurrent sandboxes per workspace |

## Development

```sh
make build            # bin/studio-api
make test             # go test ./...
make lint             # gofmt check + vet + build
make chart-template   # render dev + strict chart postures
make run              # dev posture; requires STUDIO_DATABASE_URL
```

Web UI: `cd web && npm ci && npm run dev` (Vite on :5173, proxies `/auth`,
`/v1`, and `/csp-report` to :9447).

## Documentation

- [docs/design-studio.md](docs/design-studio.md) — architecture truth
- [docs/plan-studio.md](docs/plan-studio.md) — Phase-7 milestones, work
  breakdown, test plan, risks
- [api/openapi.yaml](api/openapi.yaml) — Studio REST API contract
- [CHANGELOG.md](CHANGELOG.md) — release history
- [chart/weftplane-studio/README.md](chart/weftplane-studio/README.md) — chart
  prerequisites and posture

## License

Apache-2.0 — see [LICENSE](LICENSE). DCO sign-off required on all commits.
