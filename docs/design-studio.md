> Mirrored from the weftplane envision workspace — source of truth: envision/design-studio.md.

# Weftplane Studio — Design

| Field | Value |
|---|---|
| Document | `design-studio.md` |
| Status | v1.0 (2026-12-28) — shipped baseline; reconciled to the implementation; supersedes Draft v0.1 (2026-11-17) |
| Scope | Agent composition from catalog pieces (digest-pinned drafts), eval sets/graders/scoring, sandbox test runs with in-sandbox eval invocation (C8 for leases/judge), the AgentWorkflow specification (implementation post-GA), the Studio REST API |
| Parent | `design-platform.md` (Approved v1.0 + security amendments S1.1–S4.6, 2026-11-16) |
| Contract ownership | Studio REST API (§7) — proposed **C13**; ratification by `design-platform.md` §9 tracked as OQ-studio-01 |
| Siblings | `design-core.md`, `design-registry.md`, `design-operator.md`, `design-gate.md`, `design-gateway.md`, `design-lens.md` (`design-console.md` not yet on disk — OQ-studio-06) |
| Plan | `plan-studio.md` (milestones M7a–M7b) |
| Decision log | §11 |

---

## 1. Purpose and alpha scope boundary

Studio (`weftplane-studio` repo) is the platform's **authoring and evaluation surface**. Per `design-platform.md` §6.1 it owns: *agent composition, eval harness, test runs via Gateway sandboxes*, plus the Studio API ("later" in the platform's contract table — its numbering is OQ-studio-01). `plan-platform.md` §4 Phase 7 fixes the deliverable: *"Studio alpha (compose from catalog pieces, eval sets, sandbox test runs via Gateway); AgentWorkflow spec finalized (implementation post-GA); GA review."*

Studio is where an author turns catalog pieces into a candidate agent, proves the candidate against eval sets in an isolated sandbox, and hands the result to the **normal** publish path. It is a productivity surface over contracts that already exist — C1 (Core REST), C2/C3 (catalog via Core), C8 (Gateway data path), C4 (Operator CRDs, indirectly), C9 (eval telemetry comparability) — and it owns no runtime, no policy, no catalog, no telemetry store.

### 1.1 What Studio is and is not

| Studio is | Studio is not |
|---|---|
| A composer: assembles digest-pinned catalog pieces into a draft agent definition | A runtime or deploy path — nothing user-facing deploys *through* Studio (`design-operator.md` §4.11 conditions come from Core/Fleet, never Studio) |
| An eval harness: datasets, graders, scoring, baseline comparison | A catalog or registry — C2/C3 data is browsed via Core, owned by Registry |
| A sandbox orchestrator *client*: requests ephemeral test environments and runs evals against them | A Kubernetes client — D-13 applies in full (§2.3); Studio touches clusters only via Core-mediated writes |
| A consumer of C8 with its own service-principal lease (`design-gateway.md` §2.2 NG5) | A holder of provider keys or any secret material — D10; §8 |
| A producer of eval results comparable to production telemetry (C9 span conventions) | A telemetry store — eval state lives in Studio's Postgres schema (§4.6); traces land in Lens like any other producer's |

### 1.2 Alpha scope (Phase 7)

| In alpha (M7a–M7b) | Explicitly post-GA |
|---|---|
| Draft composition from catalog pieces with mandatory digest pinning (§3) | AgentWorkflow **implementation** — the spec is finalized in §6; no controller ships in Phase 7 (`design-operator.md` §4.8 inert rule) |
| Eval sets, built-in graders, scoring, baseline delta reports (§4) | Custom graders as OCI/WASM artifacts (supply-chain surface — D-studio-09) |
| Sandbox test runs on the management cluster: ephemeral namespaces, Gateway transit, budget caps, hard teardown (§5) | Sandbox execution on workload clusters in T2 (transport question deferred — D-studio-05) |
| Publish handoff through Core → Registry validate ∥ Gate pre-check (§3.4) — no Studio bypass of Gate | Multi-agent DAG sandbox runs (requires AgentWorkflow execution, post-GA) |
| Studio REST API + React UI (D-1) with Core-session authn | Studio CLI verbs (`wftctl studio …` — OQ-studio-07), Console deep links (OQ-studio-06) |
| Eval transcripts redacted at rest (S2.11) with the Lens ruleset (§4.7) | Scheduled/recurring eval campaigns, regression gates wired into Fleet rollouts (platform §10 S5), eval-set sharing across workspaces |

Anything in the right column that a Phase-7 demo might tempt an implementer to include is deliberately out: each item drags in a contract (grader artifacts → C2 media types; workload-cluster sandboxes → Fleet transport; scheduled runs → a scheduler owner) that is not frozen for Phase 7.

### 1.3 Contract inventory

| Contract | Studio's role | Where |
|---|---|---|
| C1 (Core REST) | Consumer — sessions, RBAC context, catalog proxy (C2/C3), publish flow, sandbox CR writes, C9 proxy | §2.3, §3.4, §5.2, §7 |
| C2/C3 (Registry) | Indirect consumer via Core only — descriptors, referrals, resolution, visibility | §3 |
| C4 (Operator CRDs) | Indirect consumer via Core — SandboxRun (proposed §4.9), adapter materialization, conditions | §5 |
| C5/C6 (Gate) | Beneficiary, never a caller — baseline rules apply to sandbox materialization and publish; approvals post-GA (§6.3) | §3.4, §5.3 |
| C8 (Gateway) | Direct consumer — token exchange, `/v1/infer` (judge), budgets | §5.5, §7 |
| C9 (Lens) | Producer (sandbox spans) + consumer via Core proxy (comparability views) | §4.6 |
| Studio API (proposed C13) | **Owner** — §7; ratification OQ-studio-01 | §7 |
| C11 (events) | Consumer (post-GA: workflow triggers, §6.2); producer: never | §6.2, §7.2 |

## 2. Architecture and trust boundaries

### 2.1 Internal decomposition

Studio ships two artifacts from one repo (`weftplane-studio`, Phase 1 stub — `plan-platform.md` §2 row 10):

| Component | Responsibility | Notes |
|---|---|---|
| `studio-api` | Draft/eval-set/run REST API (§7), pin validation, revision store, run orchestration, redaction, transcript storage, publish handoff | Go 1.27.5 (D-1; `go.mod`), stateless Deployment; state in the `studio` Postgres schema (§2.4) |
| `studio-ui` | Composition UI, catalog browsers (per artifact kind), eval-set editors, run dashboards, workflow YAML editor | TypeScript + React, Vite build, design tokens from `weftplane-console` (D-1); served by `studio-api` as static assets |

```
 studio-ui (browser)                studio-api                       management plane
┌──────────────────┐   HTTPS    ┌──────────────────────┐   C1 REST (mTLS, sa/studio + D-core-20 context)
│ React (Vite)     │──────────▶│ 9447 REST API        │───────────────────────────▶ Core (sessions, RBAC,
│ short-lived Core │  Core      │  RBAC enforced here  │                             catalog C2/C3 proxy,
│ session in mem   │  session   │                      │                             publish, sandbox CR writes)
│ no localStorage  │  JWT       │                      │──────────────┐
└──────────────────┘            └──────────┬───────────┘              │ C8 :8443 token exchange +
                                           │ ▲                        │ /v1/infer (run + judge leases)
                                           │ │ eval endpoint          ▼
                                           │ │ (ingress:        ┌──────────┐   ┌──────────┐
                                           │ │  studio-api only)│ Gateway  │   │  Lens    │
                                           │ └──────────────┐   │ (C8)     │   │ (C9)     │
                                           │                ▼   └──────────┘   └──────────┘
                                           │        ┌──────────────────────┐
                                           └─Core──▶│ SandboxRun namespace │  egress: Gateway (+ lens-ingest
                                                    │ wp-sbx-* (Operator-  │  only); no K8s API, no internet,
                                                    │ provisioned, §5)     │  no metadata svc (S2.3)
                                                    └──────────────────────┘
```

### 2.2 Placement — not on any critical path

- **Topology:** management-plane only. T0/T1: in-cluster Deployment (2+ replicas). T2: management cluster only — *never* on workload clusters (v0.x; D-studio-05). Chart `weftplane-studio`, optional (`studio.enabled=true` umbrella default, skippable per install).
- **Failure isolation:** no component's deploy, reconcile, or inference path traverses Studio. Studio down ⇒ authoring/eval unavailable; deploys, agent runs, policy, telemetry all unaffected. Studio is likewise absent from `design-platform.md` §11's SLO rows — its availability target is component-local (§9.3 of this doc's plan: 99% alpha-grade, not platform-grade).
- **Standalone (D-14):** the chart installs with degraded-but-real function when Lens is absent (no trace comparability) and errors clearly when Core lacks the sandbox route (OQ-studio-03) — it never partially provisions a run.

### 2.3 Trust boundaries and the D-13 rule

| Boundary | Rule |
|---|---|
| Browser → `studio-api` | Untrusted client. Core-issued access JWT (15-min, in-memory only — no localStorage, strict CSP, no tokens in URLs; mirrors `design-console.md` session requirements as recorded in OQ-studio-06). RBAC is enforced **server-side** in `studio-api`; the UI renders outcomes only |
| `studio-api` → Core | Service identity `sa/studio` over mTLS; every human-originated call carries the resolved principal context per **D-core-20** (`actor_type`, `actor_id`, `workspace_id`, resolved role, `request_id`). Studio never decodes end-user tokens beyond signature/audience validation against Core's JWKS |
| `studio-api` → Registry / Operator / Gate / Fleet / Lens | **Never direct.** Catalog reads and publishes go through Core (C1/C2/C3); CR writes go through Core; trace comparisons go through Core's C9 proxy (`design-lens.md` §5.5). Hub-and-spoke (`design-platform.md` §6.3) |
| `studio-api` → Gateway | Direct, as a **C8 consumer** (`design-gateway.md` §2.2 non-goal 5): token exchange at :8443 (§5.8), `/v1/infer` for grader/judge calls. Provider keys are never seen, stored, or proxied by Studio (D10) |
| Sandbox pods → anything | Egress default-deny; allowlist = Gateway (models/MCP) and `lens-ingest` (telemetry) only. No K8s API (`automountServiceAccountToken: false`), no metadata service, no DNS-resolvable cluster internals (S2.3) |
| `studio-api` → Kubernetes | **Nothing.** D-13 in full: Studio issues no API-server calls; sandbox namespaces are created by Core writing the `SandboxRun` CR (§5.2), which the Operator reconciles |

The D-13 discipline has one consequence worth stating: Studio cannot *secretly* depend on cluster state. Every piece of infrastructure it needs (a CRD, a Core route, a Gateway profile, a Lens attribute) is an explicit cross-doc carry in §10.

### 2.4 Data ownership

Postgres **schema `studio`** with its own least-privilege role `studio` (S1.4 — schema-per-component; §5.2 of `design-platform.md`). Studio owns: drafts and revisions, eval sets and cases, run records and results, redacted transcripts, its own metrics/config. Studio never writes `iam`, `events`, `gate`, `registry`, or `lens` stores; it never reads another component's schema. `studio` holds no credential-shaped values at rest (§8.4).

### 2.5 Ports, config, RBAC surface

| Item | Value |
|---|---|
| API port | 9447 (TLS, REST; OpenAPI 3.1 served at `/openapi.json`) |
| Ops port | 8082 (`/healthz`, `/readyz`, `/metrics`) — unauthenticated surfaces limited to these |
| K8s RBAC | `secrets: none` (S3.13). The `studio-api` SA has **no** CRD/Secret/ConfigMap verbs; its only mount is its Core service-principal credential via `secretKeyRef` (kubelet-resolved; code never reads the Secret API) |
| Config | ConfigMap: Core/Gateway endpoints, run limits (§5.6), TTL/budget defaults, redaction ruleset ref, feature flags for post-GA surfaces |

Chart NetworkPolicy (`networkPolicy.enabled`, default true): default-deny
with fail-closed CIDR defaults. `networkPolicy.probeCIDR` and
`networkPolicy.databaseCIDR`/`databaseCIDRs` are strictly validated
`<ip>/<prefix>` values (IPv4 or IPv6; no whitespace or zone); empty omits
the corresponding rule, and a catch-all entry (prefix length 0 for either
family, any `<addr>/0`) fails render unless the explicit
`networkPolicy.probeAllowAny` / `networkPolicy.databaseAllowAny` opt-in is
`true` (both default `false`). Core/Gateway/Lens egress peers select pods
by the configurable `networkPolicy.corePodLabels`,
`networkPolicy.gatewayPodLabels`, and `networkPolicy.lensPodLabels` maps
(defaults `app.kubernetes.io/name: weftplane-core`, `weftplane-gateway`, and
`weftplane-lens`) in the release namespace and
`networkPolicy.platformNamespaces`. Override the maps when those components
carry other labels — the umbrella chart sets them to `core` / `gateway` /
`lens` for its subchart aliases. Each map must be a non-empty map of
non-empty string label values; a missing/null, empty, or non-map value
fails render (fail-closed — an empty `matchLabels` would match every pod in
the namespace).

### 2.6 Internal decomposition of `studio-api`

Single binary, module boundaries enforced by Go package layout — each module owns its tables and none of another's:

| Module | Owns | Calls |
|---|---|---|
| `composition` | Drafts, revisions, pin validation, canonical JSON | Core (C3 resolve), Registry fixtures via Core |
| `evalsets` | Eval sets, versions, cases, data classes | — |
| `runs` | Run records, manifests, state machine, results, delta reports | `sandbox`, `grading` |
| `sandbox` | SandboxRun submission via Core, condition polling, teardown requests, limit accounting | Core (OQ-studio-03) |
| `gateway` | Token exchange, lease cache, budget registration, `/v1/infer` client (judge calls) | Gateway (C8) |
| `grading` | Built-in grader implementations, score aggregation | `gateway` (llm-judge only) |
| `redaction` | Lens-ruleset application (§4.7), canary self-check at startup | — |
| `authz` | JWT validation, role→capability table, D-core-20 context forwarding | Core JWKS/introspection |

No module reaches through another to a network dependency — `runs` never dials Gateway directly; it asks `gateway`. This is what makes the §9 contract tests assignable per module.

## 3. Composition model

Composition is **assembly of pinned references, not free-text authoring of dependencies**. A draft is a candidate `AgentDefinition` (the `design-operator.md` §4.1 shape: `modelProfile`, exactly-one `instructions`, referral lists for `tools`/`skills`/`prompts`/`subAgents`) whose every referral resolves to a **digest**. Studio composes; Registry remains the source of truth for what pieces are.

### 3.1 Draft anatomy

| Field | Type | Notes |
|---|---|---|
| `id`, `workspace_id`, `project_id` | uuid | Workspace-scoped; RBAC per §7.3 |
| `name` | string | Draft name; becomes the artifact name at publish and must satisfy the C3 artifact-name grammar `^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$` with length 3–63; invalid names fail publish with `409 studio-not-publishable` naming the name (uniqueness enforced by Registry at that point, not before) |
| `base` | AgentDefinition JSON | `modelProfile` + `instructions` (inline text or prompt-ref); instructions text is draft-local, hashed at finalize (S-reg-2.9 `instructionsDigest`) |
| `pieces[]` | resolved referrals | Every entry: `{kind: tool\|mcp\|skill\|prompt\|subAgent, name, digest, resolved_at, policy_state, source_referral}` — the `design-registry.md` §5.1 referral schema with `version` replaced by the **resolved digest** |
| `values` | plain-data only | Draft-local `AgentRelease.values` candidates; `secretKeyRef` entries are carried as *references* only — Studio never resolves them, and D10 bars secret material from the draft body |
| `eval_set_refs` | id@version | Eval sets attached for the draft's test matrix (§4) |
| `status` | enum | `draft` → `ready` (all pins validated) → `publishing` → `published` (frozen pointer to release digest) / `failed` |
| `revision` | int | Monotonic; see §3.3 |

### 3.2 Pinning rules (hard validation, server-enforced)

| Rule | Enforcement |
|---|---|
| Every referral pins a digest `sha256:[a-f0-9]{64}` | Save rejected with `studio-pin-invalid` (422) otherwise — **floating version tags are rejected at composition time**, not merely at publish. Client-side validation mirrors it for UX; the server is authoritative |
| Tool referrals use the `sha256:external` sentinel semantics of `design-registry.md` §5.1 | The digest is *never publisher-supplied*; Studio records the sentinel plus a provenance URI and lets Gate/Registry adjudicate at publish |
| Piece resolution is a Registry read via Core (C3) returning `{digest, policy_state, curation, cosign_status}` | `policy_state: pending` pieces (S-reg-1.1) are **allowed in drafts and sandboxes but flagged in the UI** and stamped on the run record; publish-time rules belong to Gate, not Studio |
| Visibility (S1.2) governs the browser | Studio's catalog lists only `own ∪ share-grants ∪ verified/featured`; an unresolvable reference (tombstoned or invisible since selection) fails save with `studio-pin-invalid` and names the piece |
| Re-resolution on publish | §3.4 — a draft is publishable only if every digest still resolves (not-tombstoned) at commit time |

### 3.3 Draft revisions: immutable and content-addressed

Every save creates a new **immutable revision**: `revision = (n, sha256(canonical JSON of {schemaVersion, name, base, values, pieces}))`. Revisions are never mutated in place; edits fork a new revision. *(Landed 2026-11-30: the hash input is the full canonical revision body — `schemaVersion` and `name` included — so a rename or a schema bump addresses a distinct revision rather than silently reusing the old content address.)* Consequences, each deliberate:

- **Provenance:** a run record cites `draft_revision = sha256:…` exactly, so any historical result is reproducible against the exact bytes that ran (§4.6).
- **Optimistic concurrency:** writes carry `If-Match: <revision-hash>`; a stale base yields `studio-draft-conflict` (409). Last-writer-wins *per revision*, never silent merge.
- **Publish compilation:** at publish time Studio compiles the stored revision envelope (`schemaVersion`, `name`, `base`, `values`, `pieces`) into an inline C3 agent artifact (§3.4); the revision content hash is carried as `studio.revision-hash` in the descriptor annotations and never substitutes for the immutable revision identity.
- **Telemetry identity pre-publish:** an unpublished revision's content hash is its `weftplane.release.digest` in C9 attributes (§4.6, D-studio-11) — no anonymous eval traces. Shipped carrier (2026-12-28): the executor passes the candidate ref (`draftRevision` content hash for unpublished drafts, `releaseDigest` for published candidates) to `sandbox.Input.ReleaseDigest`; `Compose` validates `^sha256:[a-f0-9]{64}$` and emits `metadata.annotations["weftplane.release.digest"]` alongside `weftplane.io/sandbox=true`. Core accepts `weftplane.release.digest` in its strict SandboxRun annotation allowlist with `^sha256:[a-f0-9]{64}$` validation, and the Operator materializer projects it to the pod annotation and `WP_RELEASE_DIGEST` env.

### 3.4 Publish handoff (no Studio bypass of Gate)

```
studio-api                     Core (C1)                          Registry ∥ Gate
   │ POST /v1/workspaces/{ws}/   │                                   │
   │  drafts/{id}/publish        │ 1 validate principal + publish role (RBAC §7.3)
   │  {revisionHash, version?}   │ 2 re-validate pins + artifact name;
   │  + Idempotency-Key          │   compile inline C3 artifact
   │                             │ 3 POST /v1/workspaces/{ws}/publishes
   │                             │   {type:"agent", artifact:{name,version,
   │                             │    descriptor,layers}, labels}
   │                             │   Core stages in Registry, runs Gate pre-check,
   │                             │   and commits synchronously
   │                             │   (pre-check unavailable → 201 with
   │                             │    policyPending=true, policyState="pending";
   │                             │    fail-closed unavailable → 503)
   │                             │ 4 commit event → artifact.published (C11)
   │◀── 201 {releaseDigest,       │
   │     policyPending?}          │
   │  409 studio-not-publishable  │◀── 422 policy-denied {ruleIds}
   │                             │    422 validation-failed
   │                             │    409 conflict
   │  403 studio-forbidden       │◀── 403/401 forbidden
   │  503 policy-precheck-unavailable / studio-publish-unavailable
   │ draft.status = published    │
   │ published_digest=<digest>
```

Studio's publish request body is `{revisionHash}` plus optional `version`.
`version` must be Semantic Versioning 2.0.0 without a leading `v`; when
omitted it defaults to `0.1.<revision>` (for example revision 3 becomes
`0.1.3`). An invalid version is `422 invalid-input`. The artifact name is the
stored revision envelope's `name` and must satisfy the C3 artifact-name
grammar `^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$` with length 3–63; an invalid
name fails with `409 studio-not-publishable` naming the name. Studio rejects
both before any Core handoff.

Studio compiles the stored revision envelope
(`schemaVersion`, `name`, `base`, `values`, `pieces`) into one inline C3
agent artifact in `internal/composition/artifact.go`: a strict agent
descriptor (no unknown fields; labels omitted unless set) with
`schemaVersion: 1`, `type: "agent"`, and `spec` carrying `name`, `version`,
optional `description` (the prompt artifact description only when
`modelProfile` is a prompt ref), optional `model.providers` (the inline
provider for an inline `modelProfile`, else the fetched prompt artifact's
`modelHints.providers` when non-empty), `references`, `instructionsDigest`,
and annotations `studio.workspace`, `studio.draft`, `studio.revision`, and
`studio.revision-hash`. Base referral lists map to `references` buckets in
order, omitting empty buckets: `tools` kind `tool` becomes
`references.tools {kind,name}` with no digest (tools never carry digests),
`mcp` inside `tools` moves to `references.mcp {kind,name,digest}`, and
`skills`/`prompts`/`subAgents` become `references.skills` / `prompts` /
`subAgents`; every non-tool entry must pin a valid `sha256:[a-f0-9]{64}`
digest (the `sha256:external` sentinel is rejected for non-tools). Non-tool
referral names and prompt refs must satisfy the same 3–63-character lowercase
`[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?` grammar; tool names must not contain
control characters. The build enforces Registry's hard caps before handoff:
at most 100 referrals across all buckets, descriptor JSON ≤ 1 MiB, and
instructions ≤ 256 KiB, failing `409 studio-not-publishable`; draft input
rejects invalid names and over-limit referral counts as `400 invalid-input`.
Inline
instructions are passed through as-is (possibly empty); prompt refs are
resolved through the `PromptResolver` seam wired to Core's prompt-artifact
lookup. Instructions resolve to the single template body when the prompt ref
has exactly one template, otherwise the publish is refused. The instructions
layer uses media type
`application/vnd.weftplane.agent.instructions.v1+markdown` with
`contentBase64` of the instruction bytes, and `instructionsDigest` is
`sha256:<hex>` over those same bytes. Missing or invalid prompt digests,
tombstoned/unresolvable prompt artifacts, template-count mismatches, and
invalid names are `409 studio-not-publishable` naming the offending piece;
an unwired resolver or transport/unavailable fetch is `503
studio-publish-unavailable`.

`internal/coreclient/publish.go` posts `{type: "agent", artifact: {name,
version, descriptor, layers}, labels}` to Core's
`POST /v1/workspaces/{ws}/publishes` with the caller's `Idempotency-Key`
(default key includes the effective version) and does not send a
`stagingRef`. Core v1.0.10+ is required for this inline publish path (Core
v1.0.9 covers only `workspaceId` whoami bindings). Core mediates Registry
staging and commit; Studio performs
**no Registry writes and no Gate calls of its own** — it is a C1 client like
the CLI. Core commits synchronously: on `201`/any `2xx` Studio decodes
`releaseDigest` (falling back to `digest`) and validates it as
`^sha256:[a-f0-9]{64}$`, and decodes `policyPending` and `policyState`.
`policyPending: true` (`policyState: "pending"`) means the release is
committed while Gate's pre-check remains pending: Studio still writes
`published_digest`, records the clear verdict, and returns
`201 {outcome: "published", revision, releaseDigest, policyPending: true}`.
A `202` is only a defensive pending case and parks the draft in `publishing`
with `202 {status: "pending"}`. Studio stores the Core release digest in
`published_digest` and the revision content hash in
`published_revision_hash` (migration 0011).

Core error mapping: `422 policy-denied` (with `ruleIds`) and `422
validation-failed` both become `409 studio-not-publishable` (policy rule IDs
preserved when present); `409 conflict` becomes `409 studio-not-publishable`
with Core's detail; `403`/`401` becomes `403 studio-forbidden`; a `404`
problem body becomes `409 studio-not-publishable`, while a non-problem `404`
(route not mounted) is `503 studio-publish-unavailable`; `503
policy-precheck-unavailable` becomes `503 policy-precheck-unavailable`
(retryable, workspace fail-closed); any other `503` or transport failure is
`503 studio-publish-unavailable`.

Publish re-validates every pin (§3.2) — a piece tombstoned since
composition fails the publish with the offending piece named. When Core
returns a release digest it is written back onto the draft; from then on
runs may cite `releaseDigest` instead of `draft_revision`. The composed
bundle passes the same Gate baseline (`gate.baseline.digest-pinned`,
`publish-committed`, `not-tombstoned`, …) as any CLI publish — Studio
confers **zero** policy exemptions (D-studio-04). When no Core publisher is
wired (dev posture without a policy client), Studio falls back to a local
per-piece policy check through Core's `/v1/resolve` proxy and records no
Core release digest.

### 3.5 UI surface (brief)

The composition UI renders one browser pane per artifact kind (C2/C3 via Core), a definition canvas showing the assembled referral graph with per-piece `policy_state`/curation badges, a diff view between revisions, and the publish dialog showing the Gate pre-check outcome verbatim (pass / policy-pending / failed-with-piece). The UI never computes pin state client-side beyond display; all validation is `studio-api`'s.

### 3.6 Worked example: a draft revision

A revision is stored (and hashed) as its canonical JSON — one concrete example fixes the shape for implementers:

```json
{
  "schemaVersion": 1,
  "name": "sre-triage",
  "base": {
    "modelProfile": { "ref": { "kind": "prompt", "name": "sre-profile", "digest": "sha256:9f1c…" } },
    "instructions": { "inline": "You are an SRE triage assistant…" },
    "tools":   [{ "kind": "tool", "name": "kubernetes-logs", "digest": "sha256:external", "provenance": "https://github.com/org/repo@v2.1.0" }],
    "skills":  [{ "kind": "skill", "name": "incident-writeup", "digest": "sha256:77ab…" }],
    "prompts": [{ "kind": "prompt", "name": "triage-system", "digest": "sha256:0c3d…" }],
    "subAgents": []
  },
  "values": { "logLevel": "plain:info", "apiKey": "secretKeyRef:provider-credentials/key" },
  "revision": 7,
  "revisionHash": "sha256:c41e…",
  "pieces": [
    { "kind": "prompt", "name": "triage-system", "digest": "sha256:0c3d…", "policy_state": "clear", "resolved_at": "2026-11-17T10:12:00Z" },
    { "kind": "skill",  "name": "incident-writeup", "digest": "sha256:77ab…", "policy_state": "pending", "resolved_at": "2026-11-17T10:12:00Z" }
  ]
}
```

Notes the example carries: `sha256:external` appears for the out-of-catalog tool (§3.2); the `pending` skill is legal in a draft and flagged (§3.2, surfaced on runs §5.3); `values.apiKey` is a **reference** — `studio-api` resolves it never, and the sandbox never receives it (the lease — plus the run-scoped ingest token when `telemetry.ingest` — is the only credential, §5.5) *(security pass-6 S-stu-3.1, 2026-11-17)*. The revision hash covers `schemaVersion` + `name` + `base` + `values` + `pieces` exactly as serialized above (§3.3).

## 4. Eval sets and evaluation model

### 4.1 EvalSet model

An eval set is a versioned, append-only-once-published dataset of cases. Stored in the `studio` schema; published versions are **immutable** (runs cite `evalSetId@version`, and mutation of a cited version would falsify results — D-studio-09 keeps graders built-in for the same reason: a cited configuration must not change under a result).

```json
{
  "id": "uuid", "workspace": "acme", "name": "sre-triage-regression",
  "version": 3, "status": "draft | published",
  "graders": [{ "id": "schema-json", "config": {…} }, { "id": "llm-judge", "config": { "rubric": "…", "model": "claude-sonnet-5-5", "threshold": 0.8 } }],
  "cases": [{
    "caseId": "c-041",
    "dataClass": "public | internal | sensitive",
    "inputs": [{ "role": "user", "content": "…" }],
    "context": { "mcpFixtures": ["…"], "notes": "…" },
    "expected": { "referenceAnswer": "…", "assertions": [{ "graderId": "schema-json", "config": {…} }] },
    "tags": ["tool-use", "rollback"]
  }],
  "metadata": { "createdBy": "uuid", "redactionRuleset": 1 }
}
```

`dataClass` on a case drives handling (§4.7): `sensitive` cases require an explicit per-run acknowledgment flag, are redacted like everything else, and appear in transcripts only to principals whose role the server has verified — the flag is a server-side gate, not a UI convention.

### 4.2 Built-in graders (alpha set)

| Grader | Verdict | Runs where |
|---|---|---|
| `exact-match` / `contains` | string equality / substring on the final output | `studio-api`, local |
| `regex` | named-capture pattern with required groups | `studio-api`, local |
| `schema-json` | final output parsed and validated against an embedded JSON Schema | `studio-api`, local |
| `numeric-tolerance` | extracted number within ±tolerance | `studio-api`, local |
| `tool-sequence` | expected ordered subset of MCP tool calls with argument schema match (from the case's `expected.assertions`) | `studio-api`, local |
| `llm-judge` | rubric scored 0.0–1.0 by a model call through Gateway `/v1/infer` (`design-gateway.md` §5.2), model + threshold from config; judge calls carry their own lease and budget attribution (§5.5) | Gateway, metered |

Custom graders (OCI/WASM artifacts, Registry-published, digest-pinned) are post-GA (D-studio-09): they add a code-execution surface whose supply-chain story (signature, sandboxing, capability limits) must be designed, not improvised.

### 4.3 Scoring and baseline comparison

A run produces per-case results `{caseId, graderId, score, passed, reason, latencyMs, tokenUsage, costMicros}`; the run score is `{passRate, perGrader: {…}, perCase: […]}`. `reason` is grader-authored prose (schema violations quote the path; judge verdicts quote the rubric rationale) and is **redacted like any transcript** before storage.

The core alpha deliverable is the **delta report**: run the same eval set against a *baseline* (an earlier draft revision or a published release digest) and a *candidate* (§5), then emit per-case `{caseId, baseline: pass/fail, candidate: pass/fail, delta}` with regression/improvement counts per grader and per tag. Flaky-case detection (pass-rate variance across repeated cases) is a per-case `flakiness` field computed from intra-run repeats, not a separate subsystem.

### 4.4 Run manifest

The manifest is the complete, auditable specification of a run — the object `POST /v1/workspaces/{ws}/runs` accepts and the run record preserves verbatim:

```json
{
  "manifestId": "uuid", "workspace": "acme",
  "candidate": { "draftRevision": "sha256:…" },            // or { "releaseDigest": "sha256:…" }
  "baseline": { "draftRevision": "sha256:…" } | null,
  "evalSet": { "id": "uuid", "version": 3 },
  "graders": ["schema-json", "llm-judge"],
  "modelProfile": { "name": "…", "overrides": {…} },
  "gateway": { "leaseAudience": "wp:sbx:{runId}", "budget": { "tokenCap": 200000, "costCapMicros": 5000000, "currency": "USD" } },
  "execution": { "concurrency": 4, "caseTimeout": "120s", "repeats": 1 },
  "redaction": { "ruleset": 1, "storeTranscripts": true },
  "ackSensitiveCases": false
}
```

Manifest validation is total (unknown grader, missing eval-set version, `sensitive` cases without ack → 422 with the offending field). Gateway fields are **not trusted client input** *(security pass-6 S-stu-2.1, 2026-11-17)*: (a) `gateway.leaseAudience` in a saved manifest is **ignored** — the lease audience is derived at provision time from the allocated runId (`wp:sbx:{runId}`, §5.5); a client value that mismatches is a `422 studio-pin-invalid`-class validation error. (b) `gateway.budget` caps are **clamped, not trusted**: effective `tokenCap`/`costCapMicros` = min(manifest, workspace policy ceiling) per S4.2, and the **applied** caps are recorded in `SandboxRun.status` so the run view shows what was enforced. (c) Model allowlist + residency ride the workspace policy on the lease (§5.5) — the manifest carries none. The manifest is stored with the run and re-displayed verbatim in the UI.

### 4.5 Evaluation protocol (Studio-driven, §5.4 for why)

For each case: `studio-api` opens a fresh session against the candidate's in-sandbox eval endpoint (the adapter contract carried in OQ-studio-02), sends the case inputs, and collects `{finalOutput, toolCalls[], usage}` within `caseTimeout`. Cases execute with bounded concurrency (default 4, cap 16). Tool calls are exercised for real — the sandbox agent reaches MCP through Gateway with the run lease — so `tool-sequence` grades observed behavior, not simulations.

### 4.6 Telemetry: eval runs comparable to production (C9)

The candidate agent in the sandbox emits ordinary OTel spans (`agent.run`, `llm.call`, `tool.call` — `design-lens.md` §5.1) through `lens-ingest`, stamped with the ingestion-schema-v1 required attributes. Two identity rules make eval-vs-production comparison sound:

- **Pre-publish identity:** the design target is an unpublished draft revision
  runs under `weftplane.release.digest = <revision content hash>` (D-studio-11)
  — the same `sha256:…` shape Lens requires, never a placeholder.
- **Sandbox marking:** `weftplane.sandbox.run_id = {runId}` on every sandbox span, so Lens queries can include or exclude eval traffic and Studio's comparison views can pull the candidate's production-telemetry window via Core's C9 proxy.

**Shipped carrier (2026-12-28):** Studio composes every sandbox `SandboxRun`
with `metadata.annotations["weftplane.release.digest"]` alongside
`weftplane.io/sandbox=true`. `internal/executor/lifecycle.go` passes the
candidate ref — `draftRevision` content hash before publish, `releaseDigest`
after — as `sandbox.Input.ReleaseDigest`; `internal/sandbox/compose.go`
validates `^sha256:[a-f0-9]{64}$` and rejects anything else. `spec.definitionDigest`
remains the canonical flat-spec definition digest (the Operator re-hashes
`spec.definition` against it), while the annotation carries the C9 identity.
Core accepts `weftplane.release.digest` in its strict SandboxRun annotation
allowlist with `^sha256:[a-f0-9]{64}$` validation, and the Operator
materializer projects it to the pod annotation and `WP_RELEASE_DIGEST` env.
`weftplane.sandbox.run_id` already rides the run-id markings in §5.7.

### 4.7 Redaction of eval data (S2.11)

Eval sets are exactly the kind of asset that accumulates secrets: real incident text, customer tickets, credential-shaped fixtures. Rules, applied by `studio-api` before any persistence:

1. **Ruleset reuse:** the versioned Lens redaction ruleset (`design-lens.md` §7.2, ruleset 1 — email, cards, keys, JWTs, high-entropy…) is applied verbatim; Studio does not fork detectors. `redaction_ruleset = 1` is stamped on transcripts; ruleset bumps propagate by re-applying to newly written records only (historical transcripts keep their stamp; re-scrub jobs are explicit, like Lens's re-pricing precedent).
2. **Transcripts at rest:** stored only when the manifest says so (`storeTranscripts`, default true for alpha usefulness), always **redacted**, size-capped 16 KiB per message with `truncated` flag — the same caps as `lens.span_bodies`.
3. **Fixtures:** case bodies are stored redacted-at-rest as well (`dataClass: sensitive` additionally requires the ack flag at run time). Disk encryption (S4.1) is the platform baseline, not a substitute for redaction.
4. **Canary verification:** the §9 test suite plants canary credentials in fixtures and asserts their absence from every stored row and API response — the same golden-fixture discipline as Lens §7.2.

### 4.8 Storage schema (`studio`, sketch)

Postgres; UUIDv7 ids (`design-core.md` §4 convention); JSONB where shape is open, columns where it is queried. Full DDL lands with the repo; this is the implementer's index:

| Table | Key columns | Notes |
|---|---|---|
| `drafts` | id, workspace_id, project_id, name, status, published_digest?, timestamps | One row per draft; `published_digest` set on successful publish |
| `draft_revisions` | draft_id, revision, revision_hash (unique), body jsonb, created_by, created_at | Immutable; `If-Match` concurrency keyed on `revision_hash` |
| `eval_sets` / `eval_set_versions` | id, workspace, name / set_id, version, body jsonb (cases inline), status | Versions immutable once `published`; cases inline (bounded by manifest-size validation, ≤ 2 MiB) |
| `runs` | id, workspace, manifest jsonb, candidate_ref, baseline_ref?, status, incomplete bool, sandbox_ref, started_at, ended_at | `manifest` stored verbatim (§4.4); `status` per §5.2 state machine |
| `run_results` | run_id, case_id, grader_id, score numeric, passed bool, reason text (redacted), latency_ms, token_usage jsonb, cost_micros | Append-only during a run; read path paginated |
| `transcripts` | run_id, case_id, seq, role, body_redacted text, char_count, truncated bool, redaction_ruleset int | Written only when `storeTranscripts`; **no raw body column exists** (S2.11 — nothing to leak) |
| `studio.events` | ts, request_id, actor, kind, payload jsonb | Append-only, operational (§8.4) — not audit |

Retention: transcripts and run results follow the workspace's eval-retention setting (default 90 days, configurable via `STUDIO_RETENTION_DAYS` / `config.retentionDays`, bounded to 1–365 days by the chart and `config.MaxRetentionDays`) — Studio data is authoring context, not records of record; the durable audit trail is Core's (§8.4). A purge of a workspace's Studio data rides Core's delete workflow as a Studio-executed job (pattern of `design-lens.md` §5.7), never a raw cross-schema delete. The shipped retention job (`internal/store/retention.go`) runs at boot and hourly, deleting `run_results` and `transcripts` for runs whose `coalesce(ended_at, created_at)` is older than the cutoff; each sweep is bounded by a two-minute context timeout.

## 5. Sandbox test runs

A sandbox is an **ephemeral namespace purpose-built for one run**: it contains the candidate agent materialized from a draft revision (or a published digest), nothing else, and it cannot outlive its deadline even if every component involved crashes. Studio orchestrates the run; Core mediates; the Operator provisions and reaps.

### 5.1 The SandboxRun CR (proposed — adoption is OQ-studio-02)

Studio defines the shape; the Operator owns reconciliation. The shipped CR
contract is `agents.weftplane.io/v1alpha1`
(`internal/sandbox/sandbox.go:27`); the v1beta1 promotion is deferred pending
Core/Operator's CRD contract change, and Studio does not switch CR versions
unilaterally. Filed as a proposed §4.9 of `design-operator.md`:

```yaml
apiVersion: agents.weftplane.io/v1alpha1
kind: SandboxRun
metadata:
  name: sbx-8f3ac2                    # namespace: weftplane-system (CR); ns is created by the controller
  annotations:
    weftplane.io/sandbox: "true"
    weftplane.release.digest: sha256:…  # candidate ref (draft revision hash or release digest; C9)
spec:
  workspace: acme
  project: sre-assistant
  definitionDigest: sha256:…          # resolved concrete definition (canonical flat spec); the draft revision hash stays in the manifest/DB
  definition: { … }                   # the resolved flat AgentDefinition JSON, ≤ 256 KiB, validated against definitionDigest
  ttl: 2h                             # hard deadline; max 8h (validation)
  resources:                          # per-namespace ResourceQuota inputs
    cpu: "4" ; memory: 8Gi ; pods: 10
  gatewayLease:                       # token injected by studio-api at submission; Secret written via Core
    secretName: wp-sbx-8f3ac2-lease
  egressProfile: gateway+lens         # §5.3 — the only allowed profile set
  redaction: { ruleset: 1 }
  telemetry: { ingest: true }         # stamp weftplane.sandbox.run_id on emitted spans
status:                               # Operator-owned only (mirrors §4.11 condition style)
  namespace: wp-sbx-8f3ac2
  conditions: [ Provisioned, Ready, TeardownComplete ]
  provisionedAt: … ; expiresAt: …
```

The CR is **self-contained** (definition rides inline, hash-verified): materialization must not depend on Studio being reachable. Studio writes no CRs itself — submission is `studio-api → Core → (Core SA writes CR)` (OQ-studio-03), keeping D-13 intact.

### 5.2 Lifecycle

```
studio-api            Core                Operator (controller)          sandbox ns            Gateway
   │ POST runs (manifest §4.4)
   ├─ 202 {runId} ────────────────────────────────────────────────────────────────────────────────▶
   │ 1 validate manifest, pins, budget; studio-api derives the lease audience from the runId and registers the budget with clamped caps (§5.5)  *(security pass-6 S-stu-2.1, 2026-11-17)*
   │ 2 exchange sa/studio → run lease (aud wp:sbx:{runId}, ≤15 min, S3.2)         ────────────────▶
   │ 3 request sandbox via Core (OQ-studio-03) ─▶ SandboxRun CR (+ lease Secret via Core SA)
   │                             │ 4 create ns wp-sbx-{runId}; ResourceQuota + LimitRange;
   │                             │   NetworkPolicies (egress allowlist, eval ingress only from
   │                             │    Studio pods labeled weftplane.io/studio=true);
   │                             │   materialize agent (custom-adapter Deployment from definition);
   │                             │   automountServiceAccountToken: false
   │                             │ 5 Provisioned → Ready conditions
   │ 6 poll CR conditions via Core; when Ready: execute eval protocol (§4.5)
   │ 7 persist results + redacted transcripts (§4.7); compute score/delta
   │ 8 request teardown (or TTL expires / crash / cancel)
   │                             │ 9 delete namespace; finalizer: budget close + lease revoke event
   │◀── run status: Succeeded/Failed/Expired/Cancelled (studio DB, not CR status) ────────────────▶
```

State machine (Studio-side run record): `queued → provisioning → running → finalizing → succeeded | failed | expired | cancelled`, with `budget-exhausted` as a terminal failure *modifier* (partial results retained, marked `incomplete: true`). Infrastructure truth lives in CR conditions; eval truth lives in `studio` — neither is written by the other party.

### 5.3 Isolation guarantees

| Guarantee | Mechanism |
|---|---|
| No internet / cluster egress | Default-deny NetworkPolicy; allowlist: Gateway (C8: `/v1/infer`, MCP proxy) and — when `telemetry.ingest` — `lens-ingest` (C9). S2.3's intent (no arbitrary egress) with the two sanctioned data paths; both destinations are platform services with their own authn |
| No K8s API, no identity | `automountServiceAccountToken: false` on every sandbox pod; the namespace gets **no** RoleBindings at all. A compromised sandbox agent has no cluster credentials to abuse |
| No secrets beyond the lease | Sanctioned namespace Secrets are exactly two: the single `wp-sbx-{runId}-lease` Secret — the run-scoped Gateway token, a ≤15-min credential, **not** a provider key (D10: keys stay in Gateway) — and, only when `telemetry.ingest: true`, a run-scoped `*-ingest` token Secret (`wp-sbx-{runId}-ingest`: Lens per-cluster token class, scoped to this runId, TTL = run TTL, revoked at teardown), injected by the Operator. Both are run-scoped and revoked at teardown, so the §7 surface is unchanged *(security pass-6 S-stu-3.1, 2026-11-17)* |
| Resource containment | ResourceQuota + LimitRange per §5.1; workspace-level concurrency cap (§5.6) |
| Ingress containment | The eval endpoint is the only ingress, allowed **only** from Studio pods labeled `weftplane.io/studio: "true"` in any namespace (Operator NetworkPolicy uses `namespaceSelector: {}` plus that pod selector). No NodePort/LoadBalancer on sandbox Services. Studio's chart NetworkPolicy egress admits namespaces labeled `weftplane.io/sandbox: "true"` on TCP 8080 (Service port 80 DNATs to container port 8080) for eval/invoke calls |
| Policy still applies | Sandbox materialization passes Gate admission under a **sandbox context**: baseline rules (digest-pinned, not-tombstoned) enforced; approval workflows skipped because the workload is ephemeral and non-production (context keyed on the `weftplane.io/sandbox` annotation — OQ-studio-10). Studio grants no exemptions it does not own |

### 5.4 Why Studio drives the eval (D-studio-06)

The alternatives were: (a) a harness Job inside the sandbox — then results must egress back out through the allowlist (a third data path or a credential inside the sandbox for `studio-api`), and fixtures would be copied into the sandbox (widening the sensitive-data blast radius); (b) an agent-side harness — every adapter grows an eval runner. Studio-driving needs exactly one ingress (the eval endpoint), keeps fixtures in `studio`, and keeps the sandbox as dumb as possible: a materialized candidate plus a lease. Rejected for the record; revisit only if latency between management plane and sandbox becomes measurable at fleet scale (T2 workload-cluster sandboxes are post-GA anyway, D-studio-05).

### 5.5 Gateway transit: leases and budgets

- **Run lease:** one token exchange per run (`POST /v1/token/exchange`, `design-gateway.md` §5.8) — sa/studio credential → lease scoped `aud=wp:sbx:{runId}`, derived from the allocated runId (a manifest-supplied `gateway.leaseAudience` is ignored — §4.4), TTL ≤15 min, ES256/kid-rotated (S3.2) *(security pass-6 S-stu-2.1, 2026-11-17)*. The sandbox agent presents it for `/v1/infer` and MCP. Two exchanges per run total (§4.2 judge lease, `aud=wp:studio:{workspace}`) — comfortably inside the 30 req/min caller budget (§7.5).
- **Budget:** a per-run budget is registered with the Gateway (§5.4 pre-request reservation, post-response reconcile, fail-closed at 30 s staleness per S4.2) with caps clamped from the manifest: effective `tokenCap`/`costCapMicros` = min(manifest, workspace policy ceiling) per S4.2, and the **applied** caps are recorded in `SandboxRun.status` so the run view shows what was enforced *(security pass-6 S-stu-2.1, 2026-11-17)*. The judge lease draws from the **same** budget with origin attribution (`weftplane.sandbox.run_id` + `graderId`), so a judge cannot starve the candidate mid-run — reservation is per-call and the budget fail-closes honestly: exhaustion ends the run `failed: budget-exhausted` with partial results kept.
- **Lease hygiene:** short TTL makes orphaned leases self-immolating; teardown additionally revokes (belt and braces — §5.6). Model allowlist + residency ride the workspace policy on the lease — the manifest carries none (§4.4); never a client honor system *(security pass-6 S-stu-2.1, 2026-11-17)*.

### 5.6 Teardown and the no-orphan invariant

| Guarantee | Mechanism |
|---|---|
| Hard deadline | `expiresAt` is set **once** at provision and never extended; the Operator's TTL controller deletes the namespace at deadline — wall-clock, not reconcile-count-based, so a paused controller cannot stretch a sandbox's life |
| Crash-safe | The deadline is re-derived from the CR's `provisionedAt` on every controller start (deterministic, no external state): an Operator that crashed mid-run reaps on restart |
| Finalizer | `TeardownComplete` finalizer: namespace deleted, lease-revocation issued, budget closed; the CR is removed only after. A stuck finalizer alarms (§9.3) rather than blocking deletion forever |
| Orphan sweep | The controller sweeps namespaces labeled `weftplane.io/sandbox=true` with no live SandboxRun CR → delete. Covers the "CR deleted, ns left" half-orphan |
| Limits | Per-workspace concurrent sandboxes: default 3 (chart, max 16); TTL default 2 h, max 8 h; a run request beyond the cap is `429 studio-run-limit` |

The invariant under test in §9: **kill any component at any point — api, Core, Operator, kubelet — and no namespace, lease, or budget survives its deadline.** Self-healing comes from deadlines derived from durable state (the CR), never from component memory.

### 5.7 Sandbox namespace layout (reference manifests)

What the Operator provisions inside `wp-sbx-{runId}` — the security-relevant subset, per §5.3 *(consistency pass CS-4, 2026-11-17)*:

```yaml
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy                      # egress: the entire allowlist
metadata: { name: egress-allowlist, namespace: wp-sbx-8f3ac2 }
spec:
  podSelector: {}
  policyTypes: [Egress, Ingress]
  egress:
    - to: [{ namespaceSelector: { matchLabels: { weftplane.io/gateway: "true" } } }]
    - to: [{ namespaceSelector: { matchLabels: { weftplane.io/lens-ingest: "true" } } }]
      # when spec.telemetry.ingest — else omitted; NO IP blocks, no DNS wildcards
  ingress:
    - from: [{ namespaceSelector: {}, podSelector: { matchLabels: { weftplane.io/studio: "true" } } }]
---
apiVersion: v1
kind: ResourceQuota
metadata: { name: quota, namespace: wp-sbx-8f3ac2 }
spec: { hard: { pods: "10", requests.cpu: "4", requests.memory: 8Gi, limits.cpu: "4", limits.memory: 8Gi } }
```

Plus: the agent Deployment (custom adapter, `automountServiceAccountToken: false`, lease Secret mounted read-only as an env-sourced file), the `wp-sbx-{runId}-lease` Secret plus — only when `telemetry.ingest: true`, injected by the Operator — the run-scoped `wp-sbx-{runId}-ingest` token Secret (Lens per-cluster token class, scoped to this runId, revoked at teardown; §5.3), and the agent's ClusterIP Service (eval endpoint) *(security pass-6 S-stu-3.1, 2026-11-17)* *(consistency pass CS-4, 2026-11-17)*. No Role/RoleBinding exists in the namespace — the default service account has no permissions beyond system defaults, and pods never mount it. The namespace carries labels `weftplane.io/sandbox=true`, `weftplane.io/workspace={ws}`, `weftplane.io/run-id={runId}` (the orphan sweep keys on the first; Lens queries and cost attribution key on the others).

## 6. AgentWorkflow specification

> **Status: finalized spec, explicitly no implementation in Phase 7.** `design-operator.md` §4.8 specifies AgentWorkflow as *inert-but-present*: CRs validate, no controller reconciles, and any future controller requires the `workflow-ack` annotation before acting. This section finalizes what that future controller must implement. Per `plan-platform.md` Phase 7, "implementation post-GA" is a scope commitment, not a deferral of design. Studio's alpha interaction is authoring and validation only (§6.5).

### 6.1 CRD (v1beta1 proposed; shipped Operator CR is v1alpha1 — promotion deferred)

```yaml
apiVersion: agents.weftplane.io/v1beta1
kind: AgentWorkflow
metadata: { name: triage-pipeline }
spec:
  variables:                          # typed workflow inputs
    - { name: incident, type: json }
  steps:
    - name: classify
      agentRef: { kind: agent, name: sre-triage, digest: sha256:… }   # digest-pinned, never floating
      dependsOn: []
      inputMapping:                   # CEL over { variables, steps.<name>.output }
        incident: "variables.incident"
        severityHint: "variables.incident.severity"
      outputMapping: { classification: "output.result" }
      retry: { maxAttempts: 3, backoff: { initial: 5s, max: 60s } }
      timeout: 120s
      budget: { tokenCap: 50000 }
    - name: approve-rollback
      type: approval                  # human gate — §6.3
      dependsOn: [classify]
    - name: remediate
      agentRef: { kind: agent, name: sre-remediator, digest: sha256:… }
      dependsOn: [approve-rollback]
  triggers:
    - { type: manual }
    - { type: event, ref: io.weftplane.release.failed, filter: "event.data.workspace == 'acme'" }
  failurePolicy: failFast             # | continueOnStepFailure (per-step override: onFailure: continue|fail)
  maxDuration: 30m
  budgets: { tokenCap: 500000, costCapMicros: 20000000, currency: "USD" }
```

### 6.2 Field semantics (normative for the future controller)

| Field | Semantics |
|---|---|
| `agentRef.digest` | Mandatory sha256 pin; the controller materializes/invokes that exact revision. Referral kinds: `agent` or `subAgent` (both are `AgentDefinition`-backed) |
| `dependsOn` | Step runs only after all listed steps are `Succeeded` (or `Satisfied` — see `onFailure: continue`, which marks a failed step `Degraded` and satisfies dependents). Cycles are a **write-time** error |
| `inputMapping` / `outputMapping` | CEL expressions evaluated against `{variables, steps}`; outputs are typed `string | json`, passed **by value** (no shared mutable state between steps). A mapping referencing a not-yet-run step is a write-time error |
| `retry` | Per-attempt full re-invocation; exponential backoff with jitter, capped at `backoff.max`; retries are idempotency-keyed (§6.4) so the budget is not re-charged for deduplicated attempts |
| `timeout` | Step-level ≤ `maxDuration`; a timed-out step follows its `onFailure` |
| `triggers` | `manual` (API-initiated) or `event` (subscription to a `io.weftplane.*` type via the C11 event stream, CEL `filter` on the envelope) — event-triggered workflows make the controller a Core-event consumer, not a spoke-caller |
| `budgets` | Workflow-level cap; **per-step attribution** via `budgets` on steps (S4.3-style origin tagging: every `llm.call` carries `weftplane.workflow.{uid, step}` so Lens attributes spend per step — `design-lens.md` §5.1 optional-attribute path) |

### 6.3 Approval gates and policy

`type: approval` steps pause the workflow and bind to the Gate approval workflow (**C6**): the pause creates an approval request carrying `decision_id` + `change_digest`, author-self-approval is refused, expiry auto-denies (`design-gate.md` §C6 rules). The controller resumes on the approval-decision event; a denial marks the step `Failed` and the workflow follows `failurePolicy`. Approvals for workflows are Gate decisions like any other — one chain, one audit surface.

### 6.4 Execution semantics

1. **Write-time validation is total:** acyclicity, resolvable digest pins, well-formed CEL, timeout ordering, trigger event types against the C11 catalog. Invalid workflows are rejected before any controller exists to misinterpret them.
2. **Idempotency:** step execution is keyed `(workflowUID, stepName, attempt)`; this key is the `dedup_key` for metering (Lens §5.3) and the idempotency key for agent invocations — a retry after an ambiguous failure re-invokes only if the key has no recorded terminal state.
3. **State:** step outputs are persisted by the controller (its own store, Operator-owned — post-GA schema decision belongs to `design-operator.md`); the workflow UID is the correlation id across traces, budgets, and approvals.
4. **Observability:** one trace per workflow — `agent.run` spans per step with workflow attributes; the workflow span is the parent. Eval comparability rules (§4.6) apply unchanged.
5. **Failure containment:** `failFast` cancels pending steps and lets running ones finish their current attempt; `continueOnStepFailure` marks failures `Degraded` and proceeds. Either way budgets stop being *reserved* the moment a step terminalizes (Gateway §5.4 reconcile).

### 6.5 Studio's alpha interaction with workflows

Authoring only: the Studio UI provides a workflow YAML editor with the §6.2 validation suite run server-side (`POST /v1/workspaces/{ws}/workflows/validate`), stored as workflow drafts with the same revision discipline as §3.3. No run button exists — running requires the post-GA controller. This is deliberate: it lets the spec harden against real authoring friction in alpha without shipping an executor.

### 6.6 Validation error catalog

The validator's rejection set (each is a `studio-manifest-invalid`/`workflow-invalid` problem with a JSON-pointer to the offending node) — this table is the conformance fixture list for §9:

| Code | Condition |
|---|---|
| `workflow-cycle` | `dependsOn` graph has a cycle |
| `workflow-unresolved-ref` | `agentRef.digest` missing, not `sha256:…`, or floating tag |
| `workflow-dangling-dep` | `dependsOn` names a step that does not exist |
| `workflow-forward-mapping` | `inputMapping` references `steps.X.output` where X is not an ancestor |
| `workflow-mapping-unparseable` | CEL expression fails to compile |
| `workflow-timeout-ordering` | step `timeout` > `maxDuration` |
| `workflow-budget-ordering` | step `budget.tokenCap` > workflow `budgets.tokenCap` |
| `workflow-unknown-trigger` | trigger `ref` not in the C11 event-type catalog, or `filter` CEL does not compile against the envelope schema |
| `workflow-approval-orphan` | `type: approval` step is terminal (no dependents) and `failurePolicy: failFast` — the gate can never affect the outcome |

## 7. API surface

The Studio API is the proposed **C13** (OQ-studio-01 — `design-platform.md` §9 ratification). It follows C1's conventions wholesale: REST + OpenAPI 3.1, RFC 9457 `application/problem+json`, cursor pagination, `Idempotency-Key` on unsafe methods (drafts, runs, and workflows dedupe; eval-set POSTs accept the header but do not dedupe — each version POST freezes a new version; ratified deviation, 2026-11-30), `X-Request-Id` echoed on every response, UTC RFC 3339 timestamps, UUIDv7 ids (`design-core.md` §4). All paths below are prefixed `/v1`.

### 7.1 Authentication and authorization

- **Humans:** the UI presents a Core-issued access JWT (15-min access / 30-day rotating refresh — `design-core.md` session rules) to `studio-api`, which validates signature (Core JWKS) and audience, then **re-checks the resolved role server-side** via the D-core-20 principal context (Core introspection on first use per token, cached ≤60 s — the S3.5 staleness pattern). The browser never talks to Core directly for Studio data; D-13 keeps every data path REST and mediated.
- **Automation (CI):** Core API tokens (C1 pattern) against the same endpoints; the principal context distinguishes `actor_type`.
- **Studio's own spoke identity:** `sa/studio` (identity class — OQ-studio-03) for Core and Gateway calls, always carrying the forwarded context.
- **Deny-by-default** (S2.9): no valid session ⇒ 401; valid session, insufficient role ⇒ 403 `studio-forbidden`. No public endpoints beyond `/.well-known` and the ops port.

### 7.2 Endpoints

| Method + path | Purpose | Role |
|---|---|---|
| `POST/GET /workspaces/{ws}/drafts` | Create/list drafts | author |
| `GET/PATCH/DELETE /workspaces/{ws}/drafts/{id}` | Draft lifecycle (PATCH is revision-forking, §3.3) | author |
| `POST /workspaces/{ws}/drafts/{id}/revisions` | Save new revision (validates pins §3.2) | author |
| `GET /workspaces/{ws}/drafts/{id}/revisions[?cursor]` | Revision history (content hashes) | viewer |
| `POST /workspaces/{ws}/drafts/{id}/publish` | Core-mediated inline artifact publish (§3.4); optional `version` (default `0.1.<revision>`), `201` with `policyPending` when committed before Gate finishes; `202` defensive pending only | publisher |
| `POST/GET /workspaces/{ws}/eval-sets` · `POST …/eval-sets/{id}/versions` | Eval set authoring; version publish (immutable) | author |
| `GET …/eval-sets/{id}/versions/{v}` | Fetch a frozen version | viewer |
| `POST /workspaces/{ws}/runs` | Submit run manifest (§4.4) → `202 {runId}` | author |
| `GET /workspaces/{ws}/runs/{id}` | Status, progress, aggregate score, CR conditions relayed | viewer |
| `GET …/runs/{id}/results[?cursor]` | Per-case results | viewer |
| `GET …/runs/{id}/transcripts/{caseId}` | Redacted transcript (§4.7) | `transcripts:read` |
| `POST …/runs/{id}/compare` `{baselineRunId}` | Delta report (§4.3) | viewer |
| `POST …/runs/{id}/cancel` | Cancel + immediate teardown request | author |
| `POST/GET /workspaces/{ws}/workflows` · `POST …/workflows/validate` | Workflow authoring + validation (§6.5; no execution) | author |
| `GET /whoami` | Resolved principal + roles (mirrors C1 `design-core.md` §5.2) | any authenticated |

Run resources are idempotent under `Idempotency-Key` (retry of a crashed submit cannot double-provision a sandbox — the key maps to the same `runId`). No webhooks and no event emission: Studio is not a C11 producer; clients poll run status (a run is minutes, not milliseconds — polling is honest; SSE is post-GA if demoed need).

### 7.3 RBAC mapping

Server-side enforcement (§7.1); the **`author`** role row is proposed to `design-core.md` §5.4 (OQ-studio-03). Until ratified, alpha maps: `viewer` → read-only endpoints; `deployer`/`publisher` → runs + drafts; `publisher` → publish. The mapping is data, not code: the role→capability table ships in config so ratification cannot require a code change.

| Capability | Minimum role (alpha mapping) |
|---|---|
| Read drafts/eval-sets/runs/results | viewer |
| Author drafts/eval-sets, start/cancel runs, read transcripts | author |
| Publish (Core-mediated) | publisher |
| Cross-workspace admin (none in v0.x — no PA-grade Studio surfaces) | — |

### 7.4 Errors and limits

Problem types (slug rendered under `https://weftplane.io/problems/`, e.g. `studio-pin-invalid` → `https://weftplane.io/problems/studio-pin-invalid`): `studio-pin-invalid` (422), `studio-draft-conflict` (409), `studio-eval-set-immutable` (409), `studio-not-publishable` (409, names the failing piece; also maps Core `422 policy-denied` with `ruleIds`, `422 validation-failed`, `409 conflict`, and problem-shaped `404`), `studio-run-limit` (429, concurrent-sandbox cap), `studio-rate-limit` (429, per-principal edge budget), `studio-budget-exhausted` (409, terminal run state — the run itself failed, the API is fine), `studio-forbidden` (403, including Core `401`/`403`), `studio-manifest-invalid` (422, field-level details), `policy-precheck-unavailable` (503 retryable when publish is fail-closed), `studio-publish-unavailable` (503 when the Core publish handoff or prompt resolution is unavailable). Publish request validation failures such as an invalid `version` are `422 invalid-input`. Rate limits at the API edge per S2.10 (RFC 9457 `429` with `Retry-After`): per-principal run starts 10/min, writes 60/min, reads 300/min; the alpha limiter is a fixed-window in-memory limiter per replica (not shared across replicas). Downstream budgets the caller cannot inflate: Gateway token exchange 30 req/min (§5.5 stays under it by construction), Core rate limits apply to the proxied calls as for any C1 client.

## 8. Security considerations

### 8.1 Trust model

Inherited from `design-platform.md` §4: management plane trusted, tenants untrusted, prompt-as-data everywhere. Studio adds one class: **eval fixtures are untrusted content** — they are data to graders, transcripts, and models, never instructions to `studio-api` or the Operator.

### 8.2 Threat model

| Threat | Vector | Mitigation |
|---|---|---|
| Provider-key exposure (D10) | Drafts/runs touching key material | Keys never enter Studio: no `secretKeyRef` resolution, no provider config; Gateway alone holds keys and leases scoped tokens (§5.5). `values` in drafts carry references only (§3.1) |
| Sandbox escape / SSRF | Compromised candidate agent phones home | Egress default-deny except Gateway + lens-ingest (S2.3); no SA token (`automountServiceAccountToken: false`); no metadata-service route; short TTL caps dwell time |
| Lease theft | Run token exfiltrated and replayed | `aud`-bound to `wp:sbx:{runId}`, ≤15-min TTL, model-allowlist scoped, revoked at teardown. Off-sandbox replay is bounded by those controls: a thief consumes the run's own remaining budget (attributed to `weftplane.sandbox.run_id`) within the allowlist and TTL, and teardown revocation kills the window; the sandbox egress policy is a namespace-local control and is NOT a defense against off-cluster replay. §9's replay test asserts denial via revocation + TTL, not via egress *(security pass-6 S-stu-2.2, 2026-11-17)* |
| Budget piracy | One run starving others | Per-run budget objects at the Gateway (§5.4 reservation/reconcile, fail-closed S4.2); workspace sandbox concurrency caps (§5.6) |
| Prompt injection via fixtures | Malicious eval case steering the grader/judge or exfiltrating data | Fixtures are data: graders receive case content as parameterized inputs, judge rubrics are author-controlled, judge outputs are scores (not executed). `sensitive`-class handling (§4.7) limits what a hostile fixture can reach; the sandbox has nothing to exfiltrate to |
| Malicious catalog piece | Draft includes a pending/uncurated skill or MCP server | Digest pinning + `policy_state` surfacing (§3.2); sandbox isolation is the containment (no creds, no egress, hard TTL); publish-time Gate rules apply unchanged (§3.4) |
| Cross-tenant access | Workspace A reads B's drafts/runs/transcripts | Workspace scoping on every query path, deny-by-default (S2.9), server-side RBAC (§7.1); transcripts additionally role-gated (§7.3) |
| Sensitive fixture exposure | `dataClass: sensitive` content over-read | Run-time ack flag enforced server-side; redaction at rest (§4.7); transcript endpoint gated by `transcripts:read`; S4.1 disk encryption as baseline |
| Draft/result tampering | Silent edits falsifying comparisons | Immutable content-addressed revisions (§3.3); manifests stored verbatim (§4.4); publish and run lifecycle audited by Core's chains (§8.4) |
| UI token theft | XSS siphoning sessions | Strict CSP, no localStorage tokens (in-memory only, Core refresh), no tokens in URLs; session rules mirror Console (OQ-studio-06) |

### 8.3 RBAC and `secrets: none`

The `studio-api` SA holds no Secret/CRD/ConfigMap verbs (§2.5); its only mount is its Core service-principal credential via `secretKeyRef`, kubelet-resolved (S3.13 pattern — code never reads the Secret API). Sandbox namespaces get no RoleBindings at all. No Studio principal appears in any audit chain as a writer: Studio's durable audit lives in Core's (§8.4).

### 8.4 Audit boundary (A2 discipline)

`design-platform.md` A2 splits durable audit: Core (`events.audit_log`) and Gate (`gate.decisions`). Studio adds **no third chain**:

- Publish, sandbox provisioning, and any Core-proxied call are audited by Core write-ahead (C1, `design-core.md` §6.8) because they *are* C1 requests.
- Studio keeps a local append-only `studio.events` table (draft revisions, eval-set versions, run state transitions — request_id-correlated) for operational traceability. It is **explicitly not audit**: no hash chain, no S2.7 guarantees, never surfaced as audit in the UI (the `design-lens.md` §7.6 labeling discipline applied to Studio).
- Studio never reads `/v1/audit` beyond what its role mapping allows via Core, and never renders Gate decision records as its own.

### 8.5 Supply chain (summary)

Studio consumes only digest-pinned OCI artifacts (§3.2); its own images are multi-arch, cosign-signed, SBOM-attested (`plan-platform.md` §7). Custom graders would be the dangerous extension — which is why they are post-GA (D-studio-09). The plan (§3 of `plan-studio.md`) carries the install requirements: pinned dependencies, SBOM, air-gapped compatibility.

## 9. Testing strategy

| Layer | Approach |
|---|---|
| Unit | Pin validation (floating tag / sentinel / tombstoned matrices); canonical-JSON revision hashing stability; manifest validation field matrix; inline C3 artifact assembly (strict descriptor shape, instructions digest/layer parity, tool digest stripping, mcp-in-tools bucket mapping, model providers, annotations, name/version validation, prompt-ref resolution and failure modes); Core publish response/error mapping (201 digest + `policyPending`, 422 policy-denied/validation-failed, 409 conflict, 403/401 forbidden, 404 problem vs absent route, 503 precheck vs unavailable); grader verdicts (exact/regex/schema/numeric/tool-sequence) against golden cases; DAG validation (cycles, dangling refs, timeout ordering); lease/budget bookkeeping |
| Contract | OpenAPI-generated suite (C13 proposal); **C8 consumer conformance** via Gateway fixture packages (token exchange, `/v1/infer`, budget reservation); C2/C3 referral-resolution fixtures from Registry CI; Core publish inline-artifact exchange fixtures (request `{type,artifact,labels}`, synchronous 201 with `policyPending`, problem mappings) — the `plan-platform.md` §7 cross-repo gate, both directions |
| Integration (T0 kind) | Compose → sandbox → eval → results happy path; inline artifact publish handoff through Core with Gate-lite policy (Core stages Registry, Studio writes no Registry object); baseline delta report correctness; eval spans visible in Lens with revision-hash identity (§4.6) |
| Teardown / chaos | Kill Operator mid-run → reap on restart; delete SandboxRun CR → orphan sweep reaps namespace; kill `studio-api` mid-eval → TTL expires sandbox, budget closes; Gateway staleness > 30 s → run fails closed (S4.2) with partial results |
| Budget exhaustion | `tokenCap` hit mid-run → `failed: budget-exhausted`, results marked incomplete, no further reservations (S4.2 fail-closed) |
| Security | Sandbox egress probes (metadata svc, cluster DNS, internet → all denied); lease replay outside the sandbox → denied (asserted via teardown revocation + TTL expiry, not via egress policy); redaction canaries in fixtures **absent from every stored row and API response** (§4.7); cross-workspace access matrix (S1.2-style probes); no-SA-token verification inside sandbox pods *(security pass-6 S-stu-2.2, 2026-11-17)* |
| Load | 16 concurrent runs × 50-case sets on T1-sized env: no run-limit false rejections, eval throughput within §9.3 targets, Gateway under reservation churn stays honest |

Every M7a/M7b exit criterion in `plan-studio.md` §2 traces to a row here.

### 9.1 Alpha SLOs (component-local, not platform §11)

| SLO | Target |
|---|---|
| Run start → sandbox Ready (T0) | p95 ≤ 60 s |
| Eval case execution overhead (studio-api, excluding agent time) | p95 ≤ 250 ms |
| API availability | 99% monthly (alpha-grade; Studio is off the critical path by §2.2) |
| Teardown after deadline | ≤ 2 min past `expiresAt`, including post-crash reap |

## 10. Open questions

| # | Question | Owner | Target | Disposition (2026-12-28) |
|---|---|---|---|---|
| OQ-studio-01 | **Contract designation:** ratify the Studio API as C13 in `design-platform.md` §9 (contract index, consumer list: Studio UI, CI authors), or renumber | `design-platform.md` | M7a start | Implemented as `/v1` C13 contract; alpha API reference + OpenAPI published in-repo (`docs/api-reference.md`, `api/openapi.yaml`). Owner disposition on formal C13 index remains tracked by `design-platform.md`; no Studio code block. |
| OQ-studio-02 | **SandboxRun CRD adoption** (§5.1) as operator §4.9: controller ownership, condition set, TTL-controller semantics, and the **adapter eval-invocation endpoint contract** (`{session, inputs}` → `{finalOutput, toolCalls, usage}`) that both adapters must expose | `design-operator.md` | M7a | Adopted as `agents.weftplane.io/v1alpha1`; CR is emitted by Studio (`internal/sandbox/sandbox.go:27`) and reconciled by Operator. Eval endpoint implemented in `SandboxEval` (`eval/invoke`, JSON-RPC 2.0). v1beta1 promotion deferred to Core/Operator (no Studio switch until contract promotes). |
| OQ-studio-03 | **Core-side carries:** sandbox-provisioning route (Core writes SandboxRun CR on Studio's behalf, D-13), `sa/studio` identity class (§2.3), `author` role row (§7.3), publish-proxy for draft revisions | `design-core.md` | M7a | Sandbox route implemented in Studio against the ratified wire (`CoreSandbox`: `POST/GET /v1/sandboxes`, teardown); C1 contract fixtures pinned (`tests/contract`). Publish is Core-mediated with no Studio Registry writes: Studio compiles the stored revision into an inline C3 agent artifact (`artifact: {name, version, descriptor, layers}` plus `labels`, no `stagingRef`) and posts it to Core's `POST /v1/workspaces/{ws}/publishes`; Core stages the validated manifest in Registry, runs the Gate pre-check, and commits synchronously. Core `201`/`2xx` may carry `policyPending: true` with `policyState: "pending"` (committed while pre-check pending) and Studio still emits its `201` outcome with `policyPending: true`; `202` is only defensive pending. Core `422 policy-denied` (with `ruleIds`), `422 validation-failed`, `409 conflict`, and problem-shaped `404` map to Studio `409 studio-not-publishable`; `401`/`403` to `403 studio-forbidden`; `503 policy-precheck-unavailable` to `503 policy-precheck-unavailable`; other `503`/absent route to `503 studio-publish-unavailable`. `author` role mapping remains configurable data. |
| OQ-studio-04 | **Gateway run-lease profile:** `wp:sbx:{runId}` audience convention, renewal semantics, revocation endpoint reachable from Core-mediated teardown, judge-lease audience | `design-gateway.md` | M7a | Implemented and contract-pinned: run exchange names `{wp:sbx:{runId}, wp:studio:{ws}}`; judge lease `wp:studio:{ws}` with origin `{runId, graderId}`; budget register clamps applied caps; C8 fixtures green in `tests/contract`. |
| OQ-studio-05 | **C9 eval comparability:** acceptance of `weftplane.sandbox.*` attributes in the ingestion schema; Lens-side filtering guidance for eval-vs-production comparison views | `design-lens.md` | M7b | Studio carrier Done: every SandboxRun carries `weftplane.release.digest` = candidate revision hash/release digest (§4.6); Core accepts `weftplane.release.digest` in its strict annotation allowlist with `^sha256:[a-f0-9]{64}$` validation; Operator materialization to the pod annotation and `WP_RELEASE_DIGEST` env is implemented. Lens-side filtering remains owned by `design-lens.md`. |
| OQ-studio-06 | **Console parity:** `design-console.md` was **not on disk when this spec was written** (2026-11-17). Session-handling, CSP, and design-token requirements here (§2.1, §8.2) are stated as Studio-side commitments and must be reconciled with the Console spec when it lands; deep links Console→Studio are post-GA | `design-console.md` | Phase 5/7 boundary | Studio-side commitments implemented (in-memory session, CSP, no localStorage tokens); deep links post-GA. Console reconciliation remains with `design-console.md` owner. |
| OQ-studio-07 | **CLI verbs:** `wftctl studio drafts|eval-sets|runs …` — worth a surface in alpha or post-GA? | `design-cli.md` | post-GA | Deferred post-GA; Studio REST API covers alpha. |
| OQ-studio-08 | **Embeddings/similarity grader:** does C8 expose an embeddings route (§5.2 extension) or is the `semantic-similarity` grader blocked until it does? | `design-gateway.md` | M7b or post-GA | Not shipped in alpha (built-in graders only, D-studio-09); deferred pending Gateway embeddings route. |
| OQ-studio-09 | **Registry batch resolution:** a batch "resolve N referrals → digest + policy_state" endpoint (C3) vs N single reads per draft save | `design-registry.md` | M7a | Alpha uses per-piece resolution through Core (N reads per save); batch endpoint not required for alpha. Owner: `design-registry.md`. |
| OQ-studio-10 | **Gate sandbox admission context:** baseline rules enforced, approval workflows skipped for `weftplane.io/sandbox: "true"` namespaces (§5.3) — needs a namespace-class dimension in policy context | `design-gate.md` | M7a | Implemented via the `weftplane.io/sandbox: "true"` annotation contract (enforced by Core's strict CR allowlist/Operator materializer); owner doc `design-gate.md` retains policy dimension ownership. |
| OQ-studio-11 | **Eval fixture JSON Schema publication** (fixture package for grader/dataset conformance, mirroring the Lens §5.1 pattern) | Studio (this repo) | M7b | In-repo contract fixtures published under `tests/contract/fixtures/` and `tests/contract/contract_test.go`; external package publication deferred post-GA. |

## 11. Decision log

| ID | Decision | Rationale | Alternatives |
|---|---|---|---|
| D-studio-01 | Studio is an **optional management-plane add-on**; its failure degrades authoring only and sits on no deploy/inference critical path (§2.2) | A productivity surface must never tax the reliability the platform sells; §11 SLOs stay clean of alpha-grade components | Bundle Studio into the core chart, always-on (rejected: couples availability); T2 workload-cluster placement (rejected: post-GA, D-studio-05) |
| D-studio-02 | Own Postgres **schema `studio`** + least-privilege role (S1.4); no cross-schema reads or writes (§2.4) | S1 exactly-one-writer holds per store; authoring state is Studio's alone | Reuse Core's `iam` schema for drafts (rejected: violates S1.4, couples migrations); no DB, everything in CRs (rejected: eval results are query-shaped, wrong store) |
| D-studio-03 | All catalog access and publishes via **Core** (C1/C2/C3); all CR writes via Core; Gateway accessed **directly** as a C8 consumer only (§2.3) | D-13 plus hub-and-spoke (§6.3) with the one sanctioned exception Gateway itself grants (`design-gateway.md` §2.2 non-goal 5) | Studio→Registry direct (rejected: spoke-to-spoke); Studio→K8s API for sandboxes (rejected: D-13 verbatim) |
| D-studio-04 | **Digest-only pinning** enforced at draft save; immutable content-addressed revisions; publish re-validates pins and grants zero Gate exemptions (§3.2–§3.4) | A composer that permits floating tags manufactures non-reproducible agents; Studio's convenience must not erode Gate's guarantees | Pin-at-publish-only (rejected: silent drift between compose and publish); mutable drafts (rejected: falsifies run provenance) |
| D-studio-05 | Sandboxes = **ephemeral namespaces via a SandboxRun CR**, Operator-reconciled, management-cluster-only in v0.x (§5.1) | Reuses C4 machinery (conditions, adapters, finalizers) instead of inventing a second provisioning path; T2 transport is an unsolved cross-cluster question, not an alpha blocker | Studio-managed namespaces via its own controller (rejected: D-13 + duplicate logic); Docker-in-Docker sandboxes (rejected: weaker isolation, outside the platform's trust model) |
| D-studio-06 | **Studio-driven eval**: `studio-api` calls the candidate's in-sandbox eval endpoint; no harness Job, no in-sandbox credentials (§5.4) | One ingress, fixtures stay in `studio`, sandbox stays minimal; alternatives widen the sensitive-data surface or the adapter contract | Harness Job in sandbox (rejected: reverse egress path + fixture copy); agent-side harness (rejected: every adapter grows an eval runner) |
| D-studio-07 | **No provider keys ever** (D10): run/judge leases via Gateway token exchange, ≤2 exchanges per run, audience-bound, ≤15-min TTL (§5.5) | D10 is absolute; leases are scoped, short-lived, and fail-closed via Gateway budgets (S4.2) | Broker provider keys through Studio (rejected outright); per-case exchanges (rejected: 30 req/min §7.5 and pointless churn) |
| D-studio-08 | Eval transcripts and sensitive fixtures **redacted at rest** with the Lens ruleset reused verbatim (§4.7) | S2.11 without a second detector codebase; ruleset version stamps keep history honest | Studio-private regex set (rejected: divergence is where leaks live); store-raw-encrypt-at-rest (rejected: S2.11 says redacted, not merely encrypted) |
| D-studio-09 | **Built-in graders only** in alpha; custom OCI/WASM graders post-GA (§4.2) | Custom code execution needs its own supply-chain design (signing, sandboxing, capabilities); alpha's value doesn't depend on it | Ship WASM graders now (rejected: unresolved exec sandbox); allow "prompt-template" custom graders (rejected: they are llm-judge configs — covered) |
| D-studio-10 | AgentWorkflow: **spec finalized here, implementation post-GA**; inert-but-present per `design-operator.md` §4.8 with the `workflow-ack` gate (§6) | Phase 7's commitment is the spec; shipping an executor would multiply the sandbox threat model mid-alpha | Implement minimal DAG runner in Phase 7 (rejected: re-runs the S4 security review on a new executor); spec-after-GA (rejected: leaves C4 §4.8 half-defined) |
| D-studio-11 | Unpublished drafts run under their **revision content hash as `weftplane.release.digest`** in C9 attributes (§4.6) | Keeps eval telemetry schema-valid (Lens §5.1 requires the sha256 shape) and reproducible; sandbox marking separates eval traffic | No telemetry for unpublished drafts (rejected: breaks C9 comparability, the point of §4.6); fake digest namespace (rejected: schema says sha256, period). Shipped carrier (2026-12-28): `sandbox.Compose` emits the validated `weftplane.release.digest` annotation from the executor's candidate ref; Core accepts `weftplane.release.digest` in its strict annotation allowlist with `^sha256:[a-f0-9]{64}$` validation, and the Operator materializes it as the pod annotation and `WP_RELEASE_DIGEST` env. |
| D-studio-12 | Studio's local event table is **operational, not audit** (§8.4); durable audit remains Core/Gate chains | A2's two-chain split exists precisely to stop audit-shaped data from accreting in component stores | Third hash chain in `studio` (rejected: dilutes anchors, S2.7 workload for zero benefit) |
