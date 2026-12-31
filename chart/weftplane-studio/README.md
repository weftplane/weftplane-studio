# weftplane-studio chart

Studio is an optional management-plane add-on (degrades authoring only —
it sits on no deploy/inference critical path). One Deployment serves the
TLS REST API on **9447** (OpenAPI at `/openapi.json`) and the
unauthenticated ops surface on **8082** (`/healthz`, `/readyz`,
`/metrics`).

Chart **1.0.4** is published to GHCR
(`oci://ghcr.io/weftplane/weftplane-studio --version 1.0.4`). The release
workflow packages it with `appVersion: 1.0.4`, matching the source chart's
`appVersion: 1.0.4`, so both the published chart and an install from a checkout
default to image `ghcr.io/weftplane/weftplane-studio:v1.0.4`. The Studio chart
ships as its own OCI artifact and is consumed as an OCI dependency by umbrella
chart v1.2.6 (disabled by default) — it is not vendored as a tarball in the
umbrella repo.

## Prerequisites

1. **Database schema + role.** Studio owns exactly the `studio` schema.
   On first boot against a database the bootstrap creates the schema and
   migrations 0001–0012 create its tables. Migration
   `0001_studio_schema.sql` runs `if not exists (...) create role studio
   nologin` and grants usage on `studio` to that role: if the `studio`
   role does not already exist, the connecting role **must** have
   `CREATEROLE` (or an administrator must pre-create the role before
   boot). If the role already exists, the migration does not create it.
   Provision the login credentials out of band — a migration cannot mint
   credential material — and point `database.existingSecret` at a Secret
   whose `url` key carries the DSN. Dev shortcut: connect as a
   superuser/admin role once and let the migrations set everything up,
   then issue the login role:

   ```sql
   CREATE ROLE studio_login LOGIN PASSWORD '<from your secret manager>';
   GRANT studio TO studio_login;
   ```

2. **Credentials** (secrets are all `secretKeyRef` — never plain values):
   - `database.existingSecret` — key `url`: the studio DSN.
   - `core.servicePrincipal.existingSecret` — key `credential`: the
     sa/studio credential for Core calls only.
   - Gateway credential — **not** from the service principal Secret: when
     `gateway.url` is set, the chart projects a ServiceAccount token
     (audience `gateway.audience`, default `weftplane-gateway`; file
     `gateway.tokenPath`, default
     `/var/run/secrets/weftplane/gateway-token`) and exports its path as
     `STUDIO_GATEWAY_CREDENTIAL_FILE`. Kubelet rotates the token and it is
     re-read per request. The file is required in-cluster when
     `STUDIO_GATEWAY_URL` is set.
   - `tls.existingSecret` — keys `tls.crt`/`tls.key` for the API port.

3. **Core v1.0.10 or newer.** `core.url` and
   `core.servicePrincipal.existingSecret` are REQUIRED in-cluster: the
   process fails fast without them (authn has no JWKS source; policy/catalog
   have no credential). **Core v1.0.10+ is required for the inline publish
   path** (`POST /v1/workspaces/{ws}/publishes` with inline
   `{artifact: {name, version, descriptor, layers}}`, no `stagingRef`); Core
   v1.0.9 covers only workspace selection — its `/v1/whoami` bindings carry
   `workspaceId` (the workspace UUID), which the SPA uses for
   `/v1/workspaces/{workspaceId}` routes, and older Core bindings lack the
   UUID so those routes reject non-UUID path values with 400. Dev posture
   (no `KUBERNETES_SERVICE_HOST`) logs loudly and fails closed per request
   instead.

4. **Executor** (`executor.enabled`, default `false`). Enabling requires
   `core.url`, `core.servicePrincipal.existingSecret`, `gateway.url` (and
   its projected credential above), and `replicaCount: 1`. There is no
   eval-model setting: evaluation sessions invoke the candidate's
   in-sandbox endpoint via JSON-RPC `eval/invoke`, and the resolved
   candidate definition determines its model. The Operator-side adapter
   for `eval/invoke` is implemented in the Operator tree and shipped in
   Operator v1.0.5. The executor is a single-writer loop; the template fails
   rendering when `executor.enabled` is set with `replicaCount != 1`.

## Posture

- The ServiceAccount is named `studio` (`serviceAccount.name`), created
  with `automountServiceAccountToken: false`, and the chart renders **no
  RBAC rules**: studio issues no API-server calls (the sandbox path is
  Core-mediated). Credentials are the secretKeyRef-injected Core service
  principal, plus — only when `gateway.url` is set — a projected SA token
  volume (audience `gateway.audience`, 3600 s expiry) for the Gateway
  exchange. The SA name is the gateway's studio identity class
  (`sa/studio`).
- `networkPolicy.enabled` (default `true`; must be a real boolean — a null or
  non-boolean value fails the render; `false` omits the policy and skips CIDR
  validation for clusters with an external default-deny policy)
  default-denies: ingress is the API
  port from the release namespace plus `allowedPeerNamespaces`; the ops
  port for kubelet probes is admitted only when `networkPolicy.probeCIDR`
  is set (empty default = rule omitted, fail-closed). Egress is Core,
  Gateway, Lens, SandboxRun eval/invoke endpoints, cluster DNS, and — only
  when `networkPolicy.databaseCIDR` or `networkPolicy.databaseCIDRs` is set
  — the Postgres backend on TCP 5432 (empty defaults = rule omitted,
  fail-closed). CIDR values (`databaseCIDR`, `databaseCIDRs[]`, `probeCIDR`)
  are strictly validated as `<ip>/<prefix>`: IPv4 is four decimal octets
  0–255 with prefix 0–32; IPv6 is hex groups of 1–4 digits with at most one
  `::` (exactly 8 groups without `::`, fewer than 8 with it) and prefix
  0–128; whitespace and zone suffixes are rejected. Malformed values fail
  render. Pin explicit cluster CIDRs in production. A catch-all entry
  (prefix length 0 for either family — any `<addr>/0`, e.g. `0.0.0.0/0`,
  `10.0.0.0/0`, or `::/0`) fails render unless explicitly opted in: DB
  catch-alls require `networkPolicy.databaseAllowAny: true`, and a probe
  catch-all requires `networkPolicy.probeAllowAny: true` (both default
  `false`; wide — avoid in production). Core/Gateway/Lens peers combine the
  configurable pod-label maps `networkPolicy.corePodLabels`,
  `gatewayPodLabels`, and `lensPodLabels` (defaults
  `app.kubernetes.io/name: weftplane-core` / `weftplane-gateway` /
  `weftplane-lens`; the umbrella chart sets them to `core` / `gateway` /
  `lens` for its subchart aliases) with `kubernetes.io/metadata.name` for
  the release namespace and every namespace in
  `networkPolicy.platformNamespaces` (set these when those services run
  cross-namespace). Override the maps when Core/Gateway/Lens pods carry
  other labels. Each map must be a non-empty map of non-empty string label
  values; a missing/null, empty, or non-map value fails render (fail-closed
  — an empty `matchLabels` would match every pod in the namespace). SandboxRun
  namespaces are matched by the
  Operator's `weftplane.io/sandbox: "true"` namespace label on TCP 8080 —
  the in-sandbox Service port 80 DNATs to adapter container port 8080, so
  the post-DNAT egress rule admits 8080.
- Pods carry `weftplane.io/studio: "true"` so the Operator-owned sandbox
  NetworkPolicies for `wp-sbx-*` namespaces (not rendered by this chart)
  select Studio pods by pod label as the allowed source of eval-endpoint
  ingress (`namespaceSelector: {}` + podSelector
  `weftplane.io/studio: "true"`). This chart creates no ingress policy
  for sandbox namespaces.
- `config.rateLimitRunStarts` / `rateLimitWrites` / `rateLimitReads`
  (defaults 10/60/300 per principal per minute; fixed-window per-replica
  in-memory limiter, not shared across replicas) and
  `config.retentionDays` (default 90, max 365) configure the API edge
  limiter and the hourly retention sweep for run results and transcripts.
- **Image reference:** `image.tag` defaults to `v` + `.Chart.AppVersion`;
  set `image.digest` to `sha256:<64 lowercase hex>` to render
  `image.repository@image.digest` instead (takes precedence over
  `image.tag`; malformed digests fail render).

## Development

`helm template` renders a plaintext dev posture when
`tls.existingSecret` is empty; the binary refuses that posture in-cluster.
`make chart-template` asserts both postures, strict CIDR validation
(malformed syntax, bad prefixes, IPv6 shape), catch-all rejection and
`databaseAllowAny`/`probeAllowAny` opt-ins, boolean type checks, default
platform pod labels, umbrella alias overrides, and missing/empty/non-map
label-map failures.
