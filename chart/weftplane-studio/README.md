# weftplane-studio chart

Studio is an optional management-plane add-on (degrades authoring only —
it sits on no deploy/inference critical path). One Deployment serves the
TLS REST API on **9447** (OpenAPI at `/openapi.json`) and the
unauthenticated ops surface on **8082** (`/healthz`, `/readyz`,
`/metrics`).

Chart **1.0.2** is published to GHCR
(`oci://ghcr.io/weftplane/weftplane-studio --version 1.0.2`). The release
workflow packages it with `appVersion: 1.0.2`, matching the source chart's
`appVersion: 1.0.2`, so both the published chart and an install from a checkout
default to image `ghcr.io/weftplane/weftplane-studio:v1.0.2`. Umbrella chart
v1.2.4 vendors chart 1.0.2 (disabled by default).

## Prerequisites

1. **Database schema + role.** Studio owns exactly the `studio` schema.
   On first boot against a database the migrations create the schema,
   its tables, and (when absent, and the connecting role has CREATEROLE)
   the `studio` NOLOGIN role with grants on that schema only. Provision
   the login credentials out of band — a migration cannot mint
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
   UUID), which the v1.0.2 SPA uses for `/v1/workspaces/{workspaceId}`
   routes; older Core bindings lack the UUID and those routes reject
   non-UUID path values with 400. Dev posture (no `KUBERNETES_SERVICE_HOST`)
   logs loudly and fails closed per request instead.

4. **Executor** (`executor.enabled`, default `false`). Enabling requires
   `core.url`, `core.servicePrincipal.existingSecret`, `gateway.url` (and
   its projected credential above), and `executor.evalModel`, and
   `replicaCount: 1`. The executor is a single-writer loop; the template
   fails rendering when `executor.enabled` is set with `replicaCount != 1`.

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
  Gateway, Lens, cluster DNS, and the Postgres backend (`databaseCIDR` —
  pin it).
- Pods carry `weftplane.io/studio: "true"` so sandbox NetworkPolicies
  can allow the eval-endpoint ingress from studio only.

## Development

`helm template` renders a plaintext dev posture when
`tls.existingSecret` is empty; the binary refuses that posture in-cluster.
`make chart-template` asserts both postures.
