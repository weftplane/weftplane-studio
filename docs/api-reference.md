# Studio API reference (alpha)

> The machine-readable contract is [`api/openapi.yaml`](../api/openapi.yaml),
> served by `studio-api` at `/openapi.json` on the TLS API port (9447).
> This page is the human-oriented alpha reference and points at the
> authoritative schema for field-level detail.

Studio is an optional management-plane add-on. Its REST surface is the
proposed **C13** contract; changes follow the policy in
[deprecation.md](deprecation.md).

## Conventions

- Base path `/v1`; JSON request/response bodies unless noted.
- Authn: Core-issued access JWT in `Authorization: Bearer <token>`, or Core
  API token for automation (`actor_type` distinguishes principals).
- RBAC is enforced server-side in `studio-api` from the configurable
  role-to-capability table (`STUDIO_ROLE_CAPABILITIES`). Deny-by-default:
  unauthenticated `401`, insufficient capability `403 studio-forbidden`.
- Errors are RFC 9457 `application/problem+json` with problem types
  `https://weftplane.io/problems/<slug>`.
- Unsafe requests accept `Idempotency-Key` (drafts, publish, runs, workflows
  dedupe per key; eval-set POSTs accept the header but always freeze a new
  version).
- `X-Request-Id` is echoed; timestamps are UTC RFC 3339; ids are UUIDv7.
- Per-principal edge rate limits: run starts `10/min`, writes `60/min`, reads
  `300/min` (configurable with `STUDIO_RATE_LIMIT_*`). The alpha limiter is a
  fixed-window in-memory limiter per replica, so limits are not shared across
  replicas. Exceeding a limit returns `429` (`studio-rate-limit`) with
  `Retry-After`.
- Retention: run results and redacted transcripts older than the retention
  window (default 90 days, `STUDIO_RETENTION_DAYS`, max 365) are purged by
  the hourly sweep.

## Endpoints

All workspace-scoped paths are `/v1/workspaces/{workspaceId}/...`, with
`workspaceId` a canonical lowercase UUID.

| Method + path | Capability | Purpose |
|---|---|---|
| `GET /v1/whoami` | any authenticated | Resolved principal, roles, workspace bindings |
| `GET /v1/workspaces/{ws}/catalog?kind=&cursor=&limit=` | read | Catalog browse relayed from Core (Registry C2/C3 shapes verbatim) |
| `POST/GET /v1/workspaces/{ws}/drafts` | write/read | Create/list drafts |
| `GET/PATCH/DELETE /v1/workspaces/{ws}/drafts/{id}` | read/write/write | Draft lifecycle; PATCH forks a revision |
| `POST /v1/workspaces/{ws}/drafts/{id}/revisions` | write | Save new immutable content-addressed revision; pin validation |
| `GET /v1/workspaces/{ws}/drafts/{id}/revisions[/{n}]` | read | Revision history/body |
| `POST /v1/workspaces/{ws}/drafts/{id}/publish` | publish | Core-mediated inline artifact publish handoff; body `{revisionHash, version?}` |
| `POST/GET /v1/workspaces/{ws}/eval-sets` | write/read | Create eval set (freezes version 1) / list sets |
| `POST /v1/workspaces/{ws}/eval-sets/{id}/versions` | write | Publish a new immutable version |
| `GET /v1/workspaces/{ws}/eval-sets/{id}/versions/{n}` | read | Fetch a frozen version |
| `POST /v1/workspaces/{ws}/runs` | write | Validate manifest and submit a run (`202 {runId,status}`) |
| `GET /v1/workspaces/{ws}/runs[/{id}]` | read | List runs / run status, aggregate score, conditions |
| `GET /v1/workspaces/{ws}/runs/{id}/results` | read | Per-case results |
| `GET /v1/workspaces/{ws}/runs/{id}/transcripts/{caseId}` | `transcripts:read` | Redacted transcript |
| `POST /v1/workspaces/{ws}/runs/{id}/compare` | read | Delta report against a baseline run |
| `POST /v1/workspaces/{ws}/runs/{id}/cancel` | write | Cancel and request immediate teardown |
| `POST/GET /v1/workspaces/{ws}/workflows` | write/read | Store/list workflow drafts (`application/json` or `application/yaml`) |
| `POST /v1/workspaces/{ws}/workflows/validate` | write | Server-side validation of a JSON/YAML workflow document |

## Publish handoff

`POST /v1/workspaces/{ws}/drafts/{id}/publish` accepts:

```json
{
  "revisionHash": "sha256:...",
  "version": "1.2.3"
}
```

`revisionHash` is required. `version` is optional Semantic Versioning 2.0.0
without a leading `v`; when omitted it defaults to `0.1.<revision>` (for
example revision 3 becomes `0.1.3`). An invalid version is `422
invalid-input`. The artifact name is the stored revision envelope's `name`
and must match the C3 artifact-name grammar
`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$` with length 3–63; an invalid name is
`409 studio-not-publishable` naming the name.

Studio re-validates every pin, resolves prompt refs through Core's
prompt-artifact lookup, and compiles the stored revision envelope into an
inline C3 agent artifact: a strict agent descriptor (`schemaVersion: 1`,
`type: "agent"`, `spec` with `name`, `version`, optional `description`,
optional `model.providers`, ordered `references` buckets, `instructionsDigest`,
and the `studio.workspace`/`studio.draft`/`studio.revision`/
`studio.revision-hash` annotations) plus one instructions layer
(`application/vnd.weftplane.agent.instructions.v1+markdown`, base64 content
matching `instructionsDigest`). Base `tools` of kind `tool` carry no digest;
`mcp` inside `tools` maps to `references.mcp`; non-tool referrals require a
valid `sha256:[a-f0-9]{64}` digest and reject the `sha256:external` sentinel.
Non-tool referral names and prompt refs must satisfy the same 3–63-character
lowercase `[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?` grammar; tool names must not
contain control characters. The artifact carries at most 100 referrals across
all buckets, the descriptor is at most 1 MiB, and the instructions layer is at
most 256 KiB; draft input rejects invalid names and over-limit referral counts
as `400 invalid-input`, and publish re-validation/cap failures are
`409 studio-not-publishable` naming the offending piece.
Missing/invalid prompt digests, tombstoned/unresolvable prompt artifacts,
instructions refs without exactly one template, and invalid names are `409
studio-not-publishable` naming the offending piece; an unwired or unavailable
prompt resolver is `503 studio-publish-unavailable`.

Studio posts `{type: "agent", artifact: {name, version, descriptor, layers},
labels}` (no `stagingRef`) to Core's `POST /v1/workspaces/{ws}/publishes` with
an `Idempotency-Key` (default key includes the effective version). Core
v1.0.10+ is required for this inline publish path (Core v1.0.9 covers only
`workspaceId` whoami bindings). Core mediates Registry staging, the Gate
pre-check, and commit; Studio performs no Registry writes and no Gate calls
itself.

Outcomes:

| Status | Body / problem | Meaning |
|---|---|---|
| `201` | `{outcome: "published", revision, releaseDigest, policyPending?}` | Core committed; the validated `releaseDigest` (Core `releaseDigest`, falling back to `digest`) is written to the draft. `policyPending: true` means Core committed synchronously while Gate's pre-check is still pending (`policyState: "pending"`); the draft is still published and the flag is exposed on the Studio response |
| `202` | `{status: "pending"}` | Defensive Core pending response only; draft parked in `publishing` (Core's committed-with-pending-precheck response is `201` with `policyPending: true`, not `202`) |
| `400` | `invalid-input` | Malformed request; missing/malformed `revisionHash` |
| `422` | `invalid-input` | Invalid `version` |
| `409` | `studio-not-publishable` (`ruleIds` preserved from Core `422 policy-denied`) | Core `422 policy-denied`, Core `422 validation-failed`, Core `409 conflict`, a problem-shaped Core `404`, re-validation failure, invalid artifact name, or invalid/unresolvable prompt ref (piece named in `details`/`piece` as applicable) |
| `403` | `studio-forbidden` | Core `401`/`403` authorization refusal |
| `503` | `policy-precheck-unavailable` | Core `503 policy-precheck-unavailable` retryable failure while workspace `publish.fail-closed` is set |
| `503` | `studio-publish-unavailable` | Other Core `503`, transport failure, absent/non-problem `404` route, or unwired/unavailable prompt resolver |

When no Core publisher is wired (dev posture without a policy client), Studio
runs a local per-piece policy pre-check through Core's `/v1/resolve` proxy and
records the outcome without a Core release digest.

## Runs and evaluation

A run manifest is validated totally (unknown grader, missing eval-set version,
unacknowledged `sensitive` cases, invalid gateway fields -> `422
studio-manifest-invalid`). Gateway lease audiences are derived from the
allocated `runId`; manifest-supplied audiences are ignored. Budget caps are
clamped by the Gateway and the applied caps are recorded.

Run states: `queued -> provisioning -> running -> finalizing ->
succeeded | failed | expired | cancelled`, with `failure_modifier` `none` or
`budget-exhausted`. `expired` is recorded when the sandbox is gone or reports
`TeardownComplete` while the run is live (TTL expiry).

Each composed `SandboxRun` carries `metadata.annotations["weftplane.release.digest"]`
with the candidate revision hash or released digest. Core accepts this
annotation under strict `^sha256:[a-f0-9]{64}$` validation, and the Operator
materializes it as the pod annotation and `WP_RELEASE_DIGEST` env.

Evaluation uses Studio-driven in-sandbox sessions (design D-studio-06): for
each case, `studio-api` sends a JSON-RPC 2.0 `eval/invoke` request to the
candidate's in-sandbox endpoint (`http://sbx-<runId>.wp-sbx-<runId>.svc`).
There is no eval model setting; the candidate's resolved definition determines
its own model. The Operator-side `eval/invoke` adapter is implemented in the
Operator tree and shipped in Operator v1.0.5. Tool calls observed in the
session are recorded and graded by `tool-sequence`.

## Workflows

`POST /v1/workspaces/{ws}/workflows/validate` and `POST .../workflows` accept
`application/json` or `application/yaml` (YAML is normalized to JSON before
strict validation). Validation is server-side and total per design §6.6
(error codes carry a JSON pointer). Workflow authoring is editor-only in
alpha: no execution/controller path exists, and the UI has no run button.

## Ops surface

Unauthenticated `GET /healthz`, `GET /readyz`, `GET /metrics` on port 8082.
The ops port is restricted to probes by the chart's NetworkPolicy
(`networkPolicy.probeCIDR`, a strictly validated CIDR; a catch-all prefix-0
source requires the explicit `networkPolicy.probeAllowAny: true` opt-in).
