# weftplane-studio

The authoring and evaluation surface of the [Weftplane](https://github.com/weftplane/weftplane)
platform: agent composition from digest-pinned catalog pieces, eval sets
with built-in graders, and sandbox test runs
([docs/design-studio.md](docs/design-studio.md) §1).

Part of the [Weftplane](https://github.com/weftplane/weftplane) platform.

## Status

Alpha — implemented per [docs/design-studio.md](docs/design-studio.md).
Studio is an optional management-plane add-on (D-studio-01): its failure
degrades authoring only and it sits on no deploy/inference critical path.
This repository is private and the module is **not released**; the
umbrella chart carries no studio dependency.

## What it is

- **Composer** (`internal/composition`) — assembles draft
  `AgentDefinition`s from digest-pinned catalog referrals; every save
  forks an immutable, content-addressed revision; publish is
  Core-mediated (Registry validate ∥ Gate pre-check) with zero policy
  exemptions (§3.4).
- **Eval sets** (`internal/evalsets`) — versioned case datasets with the
  built-in graders (exact-match, contains, regex, schema-json,
  numeric-tolerance, tool-sequence, llm-judge via Gateway); `POST
  …/eval-sets/{id}/versions` freezes a new immutable published version
  (§4).
- **Runs** (`internal/runs`, `internal/executor`) — manifest validation,
  budget clamping against the workspace ceiling, transcript redaction
  (Lens ruleset, 16 KiB per-message cap), and the §5.2 single-run
  lifecycle driver: a crash-resumable loop from `queued` through
  provisioning/eval/teardown to a terminal state.
- **Authz** (`internal/authz`) — Core-issued JWT validation against
  Core's JWKS, introspected role re-check, and the role→capability
  table shipped as config data (`STUDIO_ROLE_CAPABILITIES`).

Studio is not a runtime, not a catalog, and **never touches the
Kubernetes API** (D-13): sandbox namespaces are created by Core writing
the `SandboxRun` CR, which the Operator reconciles. Studio's only direct
spoke calls are Core (C1) and Gateway (C8 token exchange + `/v1/infer`).

## Components

- `cmd/studio-api` — the `studio-api` binary (Go): TLS REST API on
  **9447** (contract C13 — `api/openapi.yaml`, served at
  `/openapi.json`) and an unauthenticated ops port on **8082**
  (`/healthz`, `/readyz`, `/metrics`).
- `web/` — the `studio-ui` SPA (React + Vite), served by `studio-api` as
  embedded static assets.
- `chart/weftplane-studio` — the Helm chart. `migrations/` — embedded,
  expand-only Postgres migrations for the `studio` schema.

## Deploying

Install `chart/weftplane-studio` — see
[chart/weftplane-studio/README.md](chart/weftplane-studio/README.md) for
prerequisites (studio schema/role provisioning, secret-keyRef set,
required `core.url`). The pod mounts no ServiceAccount token and the
chart renders no RBAC rules: the only credential is the `sa/studio`
service principal, injected via `secretKeyRef`.

Environment an operator most commonly sets (names and defaults from
`internal/config/config.go`; the chart wires them via values):

| Env | Default | Purpose |
|---|---|---|
| `STUDIO_CORE_URL` | — | Core C1 base URL; required in-cluster (fail fast) |
| `STUDIO_GATEWAY_URL` | — | Gateway C8 base URL; unset disables run/judge surfaces |
| `STUDIO_DATABASE_URL` | — (secret) | DSN; the role owns exactly the `studio` schema |
| `STUDIO_SERVICE_PRINCIPAL` | — (secret) | sa/studio credential; never logged |
| `STUDIO_BUDGET_TOKEN_CAP_DEFAULT` | `200000` | Default run budget token cap |
| `STUDIO_BUDGET_COST_CAP_MICROS_DEFAULT` | `5000000` | Default run budget cost cap (micros) |
| `STUDIO_WORKSPACE_SANDBOX_LIMIT` | `3` | Concurrent sandboxes per workspace |
| `STUDIO_TRANSCRIPT_MESSAGE_CAP` | `16384` | Per-message transcript cap (bytes) |
| `STUDIO_EXECUTOR_ENABLED` | `false` | Boots the §5.2 run lifecycle driver |

`STUDIO_EXECUTOR_ENABLED` stays off unless the Core sandbox route
(OQ-studio-03) and the eval adapter (OQ-studio-02) are deployed: an
enabled executor without them fails every run honestly after the
provision deadline — worse than not starting.

## Run lifecycle

One run = one manifest (`POST /v1/workspaces/{ws}/runs` → `202
{runId}`) driven by the in-process executor (§5.2): validate and clamp
the budget, register it with the Gateway, exchange the run lease
(`wp:sbx:{runId}`), request the sandbox via Core, poll `SandboxRun`
conditions, drive the eval protocol, persist redacted results and
transcripts, then request teardown. Run state (`queued → provisioning →
running → finalizing → succeeded | failed | expired | cancelled`, with
`budget-exhausted` as a terminal failure modifier) is Studio's own eval
truth; CR conditions are infra truth, polled through Core. Phases are
idempotent — a crash mid-run resumes from the row's status.

## Documentation

- [`docs/design-studio.md`](docs/design-studio.md) — architecture truth
  (mirrored from the envision workspace).
- [`docs/plan-studio.md`](docs/plan-studio.md) — Phase-7 milestones,
  work breakdown, test plan, risks.
- [`api/openapi.yaml`](api/openapi.yaml) — the Studio REST contract (C13).
- [`chart/weftplane-studio/README.md`](chart/weftplane-studio/README.md)
  — chart prerequisites and posture.

## Development

```
make build            # bin/studio-api
make test             # go test ./...
make lint             # gofmt check + vet (CI parity)
make chart-template   # render the chart (dev + strict postures)
make run              # dev posture; requires STUDIO_DATABASE_URL
```

## License

Apache-2.0 — see [LICENSE](LICENSE). DCO sign-off required on all commits.
