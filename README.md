# weftplane-studio

[![release](https://github.com/weftplane/weftplane-studio/actions/workflows/release.yml/badge.svg)](https://github.com/weftplane/weftplane-studio/actions/workflows/release.yml)
[![license](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)
[![go](https://img.shields.io/badge/go-1.27.5-00ADD8.svg)](go.mod)
[![release artifacts](https://img.shields.io/badge/GHCR-v1.0.4-informational)](https://github.com/weftplane/weftplane-studio/pkgs/container/weftplane-studio)

**Hero:** Studio turns digest-pinned catalog pieces into reproducible candidate
agents, lets authors prove them against eval sets in isolated Core-mediated
sandboxes, and hands the result to the platform's publish path through Core —
no provider keys, no Kubernetes credentials, no policy bypass.

Agent composition and evaluation for [Weftplane](https://github.com/weftplane/weftplane):
assemble draft agent definitions from digest-pinned catalog pieces, author
eval sets and graders, drive graded evaluation in a Core-mediated `SandboxRun`
(see the executor wiring note below), and author/validate `AgentWorkflow`
documents.

**Status:** Alpha API surface; release artifacts are published as production
releases (`v1.0.4`). See [CHANGELOG.md](CHANGELOG.md), the alpha
[API reference](docs/api-reference.md), [deprecation policy](docs/deprecation.md),
and [air-gapped install notes](docs/air-gap.md).

Studio is an optional management-plane add-on (D-studio-01): it sits on no
deploy/inference critical path, so its failure degrades authoring only. It is
not a runtime, catalog, policy engine, or telemetry store, and it never calls
the Kubernetes API — sandbox `SandboxRun` CRs are composed by Studio and
written through Core, then reconciled by the Operator.

## Capabilities

- **Composition** (`internal/composition`): drafts from digest-pinned catalog
  referrals; every save forks an immutable, content-addressed revision; catalog
  browsing relays Core's `/v1/artifacts` proxy. Publish accepts
  `{revisionHash}` plus optional Semantic Versioning 2.0.0 `version` (no
  leading `v`; default `0.1.<revision>`), validates the revision envelope's
  C3 artifact name (`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`, length 3–63;
  invalid names are `409 studio-not-publishable` naming the name), and
  compiles the stored revision into an inline C3 agent artifact (strict
  descriptor plus the instructions layer; prompt refs resolved through Core's
  prompt-artifact lookup). Studio hands that artifact to Core's publish
  orchestrator (Core v1.0.10+; `POST /v1/workspaces/{ws}/publishes` with
  `{type: "agent", artifact: {name, version, descriptor, layers}, labels}`;
  no `stagingRef`) with an `Idempotency-Key` that includes the effective
  version. Core mediates Registry staging, the Gate pre-check, and commit;
  Studio performs no Registry writes or Gate calls itself. Core `201`/`2xx`
  returns `releaseDigest` (falling back to `digest`) and may report
  `policyPending: true` with `policyState: "pending"` — a committed release
  whose pre-check is still pending; Studio treats it as published, exposes
  `"policyPending": true` in its `201` outcome, and writes the release digest
  to the draft. Core `202` is handled as a defensive pending `202 {status:
  "pending"}` that parks the draft in `publishing`. Core `422 policy-denied`
  (with `ruleIds`), `422 validation-failed`, and `409 conflict` map to Studio
  `409 studio-not-publishable`; `401`/`403` map to `403 studio-forbidden`;
  `503 policy-precheck-unavailable` maps to retryable `503
  policy-precheck-unavailable`, and other `503`/transport failures (or an
  absent route) map to `503 studio-publish-unavailable`. Invalid `version` is
  `422 invalid-input`; unresolvable/invalid prompt refs are `409
  studio-not-publishable` naming the piece, while an unwired or unavailable
  prompt resolver is `503 studio-publish-unavailable`. (If no Core publisher
  is wired in a dev posture, Studio falls back to a per-piece policy check
  through Core's `/v1/resolve` proxy and records no release digest.)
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
  modifier). `expired` is set when the sandbox is gone or reports
  `TeardownComplete` while the run is live (TTL expiry). Evaluation runs in
  the candidate's in-sandbox endpoint via JSON-RPC `eval/invoke`; the
  candidate's resolved definition determines its model, and the Operator-side
  `eval/invoke` adapter is implemented in the Operator tree (shipped in
  Operator v1.0.5). Sandbox composition emits a `SandboxRun`
  (`agents.weftplane.io/v1alpha1`) with an inline, hash-verified definition
  (≤256 KiB), the C9 `weftplane.release.digest` annotation (candidate revision
  hash or released digest), TTL cap (8 h), egress profiles `gateway` /
  `gateway+lens`, and applied budget caps. Core accepts
  `weftplane.release.digest` in its strict SandboxRun annotation allowlist
  with `^sha256:[a-f0-9]{64}$` validation, and the Operator materializes it
  as the pod annotation and `WP_RELEASE_DIGEST` env.
- **Workflows** (`internal/workflows`): `AgentWorkflow` authoring and
  write-time validation of JSON or YAML — no execution/controller in alpha.
- **Authz** (`internal/authz`): Core-issued JWT validation via Core JWKS,
  introspected role re-check, a configurable role→capability table
  (`STUDIO_ROLE_CAPABILITIES`; alpha default `viewer` read, `author`/
  `deployer` read+write, `publisher`/`admin` add publish), and per-principal
  edge rate limits (run starts 10/min, writes 60/min, reads 300/min;
  fixed-window and per-replica in-memory; RFC 9457 `429` with `Retry-After`).
- **UI** (`web/`): React + Vite SPA served by `studio-api` — login, catalog
  browser, draft composer, revision history/publish dialog, eval-set editor,
  run list/inspect/cancel with results and transcripts, and a workflow YAML
  editor with server-side validation (no workflow run button).
- **Retention:** run results and redacted transcripts are purged by an hourly
  background sweep after `STUDIO_RETENTION_DAYS` (default 90, max 365).

Executor wiring: `STUDIO_EXECUTOR_ENABLED` defaults off. The executor uses
the real `CoreSandbox` and `SandboxEval` adapters: `CoreSandbox` calls Core
`POST /v1/sandboxes`, `GET /v1/sandboxes/{name}`, and
`POST /v1/sandboxes/{name}/teardown` (a non-problem 404 surfaces as
`ErrSandboxRouteAbsent`, so enabled runs back off and hold in `provisioning`
until the provision deadline); `SandboxEval` sends JSON-RPC 2.0
`eval/invoke` requests to the candidate's in-sandbox eval endpoint at
`http://sbx-<runId>.wp-sbx-<runId>.svc` (no `STUDIO_EVAL_MODEL` setting
exists; the candidate definition supplies its model). `executor.New`
requires Gateway, Core, and Eval collaborators, and boot fails fast when the
executor is enabled without `STUDIO_CORE_URL` +
`STUDIO_SERVICE_PRINCIPAL` or `STUDIO_GATEWAY_URL`. The chart template
refuses to render when `executor.enabled` is set with `replicaCount != 1`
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
  NetworkPolicy with fail-closed CIDR defaults (no probe ingress or DB egress
  rules unless `networkPolicy.probeCIDR` / `networkPolicy.databaseCIDR(s)` are
  set; CIDRs are strictly validated and catch-all prefix-0 entries require the
  explicit `networkPolicy.databaseAllowAny` / `networkPolicy.probeAllowAny`
  opt-ins; Core/Gateway/Lens egress peers select pods by the configurable
  `networkPolicy.corePodLabels`/`gatewayPodLabels`/`lensPodLabels` maps
  (defaults `app.kubernetes.io/name: weftplane-core`/`weftplane-gateway`/
  `weftplane-lens`; the umbrella chart sets `core`/`gateway`/`lens`, and
  missing/empty/non-map maps fail render), and
  `weftplane.io/studio: "true"` pod labels.

Tag `v1.0.4` contains chart **1.0.4** with `appVersion: 1.0.4`; because the
image tag defaults to `v` + appVersion, both the checked-in chart and the chart
published to GHCR default to `ghcr.io/weftplane/weftplane-studio:v1.0.4`.
Set `image.digest` (`sha256:<64 hex>`) to render `repository@digest` instead
(takes precedence over `image.tag`; malformed digests fail render).
Umbrella chart v1.2.6 consumes Studio chart 1.0.4 as an OCI dependency
(`oci://ghcr.io/weftplane/weftplane-studio`, disabled by default); the Studio
chart is published as its own OCI artifact and is not vendored as a tarball in
the umbrella repo.

v1.0.4 adds optional `image.digest` pinning, fail-closed network-policy defaults (`networkPolicy.databaseCIDR`/`databaseCIDRs`/`probeCIDR`; catch-alls require explicit `databaseAllowAny`/`probeAllowAny`; malformed or non-list CIDRs fail render) with a null-safe `networkPolicy.enabled` guard, a documentation truth pass, and migration to the shared `component-release.yml` workflow (preserving the short-SHA tag). It requires **Core v1.0.10+** for the inline publish path.

v1.0.3 aligns inline artifact publish with Core's C3 publish contract (prompt
refs, descriptor layers/references, `policyPending`), carries
`weftplane.release.digest` on `SandboxRun` annotations, fixes `/v1/whoami` role
object parsing (`{name}` built-in roles, `{customRoleId}` custom roles →
`viewer`), adds cross-namespace `networkPolicy.platformNamespaces` egress peers,
aligns sandbox ingress selectors, and grants the runtime `studio` role access
to the workflow tables via migration 0012. It requires **Core v1.0.10+** for
the inline publish path (`POST /v1/workspaces/{ws}/publishes` with inline
`artifact`, no `stagingRef`); Core v1.0.9 covers only `workspaceId` bindings
in `/v1/whoami` for the workspace-UUID flow. See [CHANGELOG.md](CHANGELOG.md).

## Deploying

Install from GHCR with
`helm install weftplane-studio oci://ghcr.io/weftplane/weftplane-studio --version 1.0.4`,
or from `chart/weftplane-studio`. See
[chart/weftplane-studio/README.md](chart/weftplane-studio/README.md) for
prerequisites (database schema/role, TLS/DB/service-principal Secrets,
required `core.url`, projected Gateway token when `gateway.url` is set, and
executor prerequisites). The `weftplane-studio` image and OCI chart are keyless
cosign-signed; images carry SPDX JSON SBOM and SLSA-lite provenance attestations
(verified in-workflow), and each release creates a GitHub release with the chart
package attached (shared `component-release.yml` workflow in
`weftplane/weftplane`, which requires a successful `ci.yml` push run on `main`
for the tagged commit before publishing). Commonly set environment variables
(defaults from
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
| `STUDIO_BUDGET_TOKEN_CAP_DEFAULT` | `200000` | Default run token budget cap |
| `STUDIO_BUDGET_COST_CAP_MICROS_DEFAULT` | `5000000` | Default run cost cap (micros) |
| `STUDIO_WORKSPACE_SANDBOX_LIMIT` | `3` | Concurrent sandboxes per workspace |
| `STUDIO_RATE_LIMIT_RUN_STARTS` | `10` | Per-principal run starts per minute |
| `STUDIO_RATE_LIMIT_WRITES` | `60` | Per-principal write requests per minute |
| `STUDIO_RATE_LIMIT_READS` | `300` | Per-principal read requests per minute |
| `STUDIO_RETENTION_DAYS` | `90` | Days run results and transcripts are retained (1–365) |

## Quickstart

```sh
# 1. Build and run the tests (Go + web).
make build
make test
(cd web && npm ci && npm test && npm run build)

# 2. Install the chart (see chart/weftplane-studio/README.md for required
#    Secrets: database DSN, TLS cert/key, Core service principal; plus the
#    projected Gateway token when gateway.url is set).
helm install weftplane-studio \
  oci://ghcr.io/weftplane/weftplane-studio --version 1.0.4 \
  --set database.existingSecret=studio-db \
  --set tls.existingSecret=studio-tls \
  --set core.url=https://weftplane-core:8443 \
  --set core.servicePrincipal.existingSecret=studio-sp
```

To pin the image by digest, add `--set image.digest=sha256:<64 hex>` (renders
`repository@digest` and overrides `image.tag`).

Open the Studio UI from the API service, sign in through Core, and use the
**Catalog**, **Workflows**, **Eval sets**, and **Runs** views. The UI serves
embedded assets; `npm run dev` proxies `/auth`, `/v1`, and `/csp-report` to
:9447 for UI development. Screenshots are not checked into this repo; the
views are exercised by the web tests under `web/src/test/`.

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
- [docs/api-reference.md](docs/api-reference.md) — alpha API reference
- [docs/deprecation.md](docs/deprecation.md) — API/deprecation policy
- [docs/air-gap.md](docs/air-gap.md) — air-gapped installation notes
- [docs/ga-checklist.md](docs/ga-checklist.md) — GA checklist and blockers
- [api/openapi.yaml](api/openapi.yaml) — Studio REST API contract (served at
  `/openapi.json`)
- [CHANGELOG.md](CHANGELOG.md) — release history
- [chart/weftplane-studio/README.md](chart/weftplane-studio/README.md) — chart
  prerequisites and posture

## License

Apache-2.0 — see [LICENSE](LICENSE). DCO sign-off required on all commits.
