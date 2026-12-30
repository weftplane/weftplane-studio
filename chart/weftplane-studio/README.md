# weftplane-studio chart

Studio is an optional management-plane add-on (degrades authoring only —
it sits on no deploy/inference critical path). One Deployment serves the
TLS REST API on **9447** (OpenAPI at `/openapi.json`) and the
unauthenticated ops surface on **8082** (`/healthz`, `/readyz`,
`/metrics`).

Chart **1.0.3** is published to GHCR
(`oci://ghcr.io/weftplane/weftplane-studio --version 1.0.3`). The release
workflow packages it with `appVersion: 1.0.3`, matching the source chart's
`appVersion: 1.0.3`, so both the published chart and an install from a checkout
default to image `ghcr.io/weftplane/weftplane-studio:v1.0.3`. Umbrella chart
v1.2.5 vendors chart 1.0.3 (disabled by default).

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

3. **Core v1.0.9 or newer.** `core.url` and
   `core.servicePrincipal.existingSecret` are REQUIRED in-cluster: the
   process fails fast without them (authn has no JWKS source; policy/catalog
   have no credential). Core v1.0.9+ is also required for workspace
   selection: its `/v1/whoami` bindings carry `workspaceId` (the workspace
   UUID), which the SPA uses for `/v1/workspaces/{workspaceId}`
   routes; older Core bindings lack the UUID and those routes reject
   non-UUID path values with 400. Dev posture (no `KUBERNETES_SERVICE_HOST`)
   logs loudly and fails closed per request instead.

4. **Executor** (`executor.enabled`, default `false`). Enabling requires
   `core.url`, `core.servicePrincipal.existingSecret`, `gateway.url` (and
   its projected credential above), and `replicaCount: 1`. There is no
   eval-model setting: evaluation sessions invoke the candidate's
   in-sandbox endpoint via JSON-RPC `eval/invoke`, and the resolved
   candidate definition determines its model. The Operator-side adapter
   for `eval/invoke` is implemented in the Operator tree; its release is
   pending. The executor is a single-writer loop; the template fails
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
- `networkPolicy.enabled` (default) default-denies: ingress is the API
  port from the release namespace plus `allowedPeerNamespaces`, plus the
  ops port for kubelet probes from `probeCIDR` (pin it); egress is Core,
  Gateway, Lens, SandboxRun eval/invoke endpoints, cluster DNS, and the
  Postgres backend (`databaseCIDR` — pin it). Core/Gateway/Lens peers
  combine the component pod label with `kubernetes.io/metadata.name` for
  the release namespace and every namespace in
  `networkPolicy.platformNamespaces` (set these when those services run
  cross-namespace). SandboxRun namespaces are matched by the Operator's
  `weftplane.io/sandbox: "true"` namespace label on TCP 8080 — the
  in-sandbox Service port 80 DNATs to adapter container port 8080, so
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

## Development

`helm template` renders a plaintext dev posture when
`tls.existingSecret` is empty; the binary refuses that posture in-cluster.
`make chart-template` asserts both postures.
