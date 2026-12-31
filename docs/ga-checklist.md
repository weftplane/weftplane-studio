# Studio GA readiness checklist

**Date:** 2026-12-31. Traces to `plan-studio.md` §2.2 exit criteria and
`design-studio.md` §10 open questions.

| Item | Status | Evidence / note |
|---|---|---|
| Studio REST API documented as alpha reference | Done | [api-reference.md](api-reference.md), `api/openapi.yaml` served at `/openapi.json` |
| Deprecation policy published | Done | [deprecation.md](deprecation.md) |
| Air-gapped installation notes | Done | [air-gap.md](air-gap.md) |
| §10 OQs dispositioned or owned with target | Done | Disposition table in `design-studio.md` §10 |
| Rate limits (run starts/writes/reads) | Done | `internal/ratelimit`, `internal/authz`; defaults 10/60/300 per principal; fixed-window limiter is per-replica in-memory (not shared across replicas) |
| Retention/purge job | Done | `internal/store/retention.go`, hourly sweep, default 90 days (max 365); chart/env config |
| Workflow editor UI (validate/save, no run button) | Done | `web/src/routes/Workflows.tsx`; YAML/JSON accepted server-side |
| Eval-set and run UI | Done | `web/src/routes/EvalSets.tsx`, `web/src/routes/Runs.tsx` |
| `expired` run status reachable | Done | `internal/executor` sets `expired` on sandbox gone / TeardownComplete |
| In-sandbox eval protocol implementation | Done | `internal/executor/evaladapter.go` (`SandboxEval`, JSON-RPC `eval/invoke`); Operator adapter `eval/invoke` implemented and shipped in Operator v1.0.5 |
| Contract fixtures C8/C2-C3/C1 | Done | `tests/contract/contract_test.go` + `tests/contract/fixtures/`; chaos/orphan sweep is Operator-owned |
| Supply chain: cosign, SBOM, SLSA-lite, GitHub release | Done | `.github/workflows/release.yml` (shared `component-release.yml` workflow) |
| Core publish handoff returning `releaseDigest` | Done | Shipped: Core v1.0.10 inline-artifact publish support (`POST /v1/workspaces/{ws}/publishes` with inline `{artifact: {name, version, descriptor, layers}}`, no `stagingRef`) and Registry v1.0.3 inline publish staging (`POST /v1/workspaces/{ws}/publish/stage`). Studio validates the C3 artifact name and optional SemVer `version` (default `0.1.<revision>`), compiles the stored revision into the inline C3 agent artifact (strict descriptor + instructions layer, prompt refs resolved via Core), and calls `POST /v1/workspaces/{ws}/publishes` with `{type, artifact, labels}` (`internal/coreclient/publish.go`; no `stagingRef`, no Studio Registry writes). Handles Core `201`/`2xx` (`releaseDigest`/`digest` validation, `policyState`/`policyPending`, exposed as `policyPending: true` while still committing the draft), defensive `202`, `422 policy-denied`/`validation-failed` → `409 studio-not-publishable`, `409 conflict` → `409`, `401`/`403` → `403 studio-forbidden`, problem `404` → `409` vs non-problem `404` → `503 studio-publish-unavailable`, and `503 policy-precheck-unavailable` vs other `503`. |
| C9 `weftplane.release.digest` = revision content hash | Done | `sandbox.Input.ReleaseDigest` is validated (`^sha256:[a-f0-9]{64}$`) and emitted as `metadata.annotations["weftplane.release.digest"]` alongside `weftplane.io/sandbox=true`; the executor passes the candidate ref (`draftRevision` hash or `releaseDigest`). Core accepts `weftplane.release.digest` in its strict SandboxRun annotation allowlist with `^sha256:[a-f0-9]{64}$` validation. Operator materialization to the pod annotation + `WP_RELEASE_DIGEST` env is implemented and shipped in Operator v1.0.5. |
| SandboxRun CRD v1beta1 | Deferred | Shipped CR is `agents.weftplane.io/v1alpha1` (`internal/sandbox/sandbox.go:27`); promotion is Core/Operator-owned; v1beta1 is deferred and Studio has no v1beta1 code path |
| T0/chaos in-repo | Partially out-of-repo | Contract fixtures are in-repo; operator kill/reap and orphan sweep live in the Operator's SandboxRun controller tests. Live T0 integration requires a cluster and is not runnable in this repo's unit gate |
| 50-case golden run / budget exhaustion golden | Covered in unit/fixture tests where feasible; full T0 load remains cluster-gated | See executor/grading tests and plan §5 test plan |
