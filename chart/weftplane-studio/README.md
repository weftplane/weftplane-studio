# weftplane-studio chart

Studio is an optional management-plane add-on (degrades authoring only —
it sits on no deploy/inference critical path). One Deployment serves the
TLS REST API on **9447** (OpenAPI at `/openapi.json`) and the
unauthenticated ops surface on **8082** (`/healthz`, `/readyz`,
`/metrics`).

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

2. **Secrets** (all `secretKeyRef` — never plain values):
   - `database.existingSecret` — key `url`: the studio DSN.
   - `core.servicePrincipal.existingSecret` — key `credential`: the
     sa/studio credential for Core/Gateway calls.
   - `tls.existingSecret` — keys `tls.crt`/`tls.key` for the API port.

3. **Core.** `core.url` is REQUIRED in-cluster: the process fails fast
   without it (authn has no JWKS source). Dev posture (no `KUBERNETES_SERVICE_HOST`)
   logs loudly and fails closed per request instead.

## Posture

- The ServiceAccount is created with `automountServiceAccountToken: false`
  and the chart renders **no RBAC rules**: studio issues no API-server
  calls (the sandbox path is Core-mediated). Its only credential is the
  secretKeyRef-injected service principal.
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
