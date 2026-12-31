> Mirrored from the weftplane envision workspace — source of truth: envision/plan-studio.md.

# Weftplane Studio — Plan

| Field | Value |
|---|---|
| Document | `plan-studio.md` |
| Status | v1.0 (2026-12-28) — shipped baseline; reconciled to the implementation; supersedes Draft v0.1 (2026-11-17) |
| Scope | Phase-7 milestones (M7a–M7b), work breakdown, dependencies, test plan, risks, supply-chain requirements |
| Companion | `design-studio.md` (architecture truth) |

---

## 1. Summary

This plan operationalizes `design-studio.md` for **Phase 7 — Studio + GA** (`plan-platform.md` §4): a Studio alpha with composition, eval sets, and sandbox test runs with in-sandbox eval invocation (Gateway for leases/judge), the AgentWorkflow spec finalized (design-only), and Studio's contribution to the GA review. Two milestones:

- **M7a — Composition & Sandbox Infrastructure:** drafts with digest pinning, Core-mediated catalog/publish, SandboxRun provisioning and teardown.
- **M7b — Evaluation & Alpha:** eval sets, graders, Studio-driven runs, scoring/baseline deltas, redaction, comparability.

Phase-7 exit criteria (`plan-platform.md` §4) map to Studio as: **stable REST v1** → the Studio API frozen at v1 (§7 of the design); **CRDs v1beta1** → SandboxRun promoted to v1beta1 if adopted — the shipped Operator contract is `agents.weftplane.io/v1alpha1` (`internal/sandbox/sandbox.go:27`); v1beta1 promotion is deferred pending Core/Operator contract changes, and Studio does not switch CR versions unilaterally; **documented deprecation process** → Studio API + CRD deprecation policy published with the v1 docs (`docs/deprecation.md`); **GA review** → design §10 OQs dispositioned or owned (see `docs/ga-checklist.md`).

## 2. Milestones

### 2.1 M7a — Composition & Sandbox Infrastructure

**Scope in:** `studio-api` skeleton (ports, config, authn per design §7.1); drafts + revisions with pin validation (§3.2–§3.3); catalog browsing via Core C2/C3; Core-mediated inline artifact publish handoff (§3.4: optional SemVer `version` default `0.1.<revision>`, C3 artifact name validation, prompt-ref resolution and inline descriptor/instructions-layer compilation, Core `201 policyPending` semantics, no Studio Registry writes); SandboxRun CRD adopted (OQ-studio-02) with Operator controller (provision, conditions, TTL, teardown, orphan sweep — §5); Core sandbox route + `sa/studio` + `author` role (OQ-studio-03); Gateway run-lease profile (OQ-studio-04); Gate sandbox admission context (OQ-studio-10); React UI: catalog browsers, definition canvas, revision diff.

**Scope out:** eval execution (M7b); workflow authoring UI (M7b); Console deep links; workload-cluster sandboxes; custom graders.

**Exit criteria:**

- [ ] A draft composed from ≥3 catalog piece kinds (prompt, skill, tool) saves with digest pins; a floating tag is rejected `studio-pin-invalid` with the piece named.
- [ ] Revision history is immutable and content-addressed; `If-Match` conflict returns 409.
- [ ] Publish compiles the stored revision into an inline C3 artifact and routes through Core → Registry validate ∥ Gate pre-check (Core v1.0.10+ inline publish, Registry v1.0.3 inline staging; Core mediates Registry staging/commit; Core `201 policyPending` means committed while pre-check pending); a tombstoned pin or unresolvable prompt fails publish naming the piece; a Core `422 policy-denied`/`validation-failed`/`409` maps to Studio `409 studio-not-publishable`, Core `401`/`403` to `403 studio-forbidden`, and Core `503 policy-precheck-unavailable` vs unavailable to distinct retryable `503`s; no Gate bypass path exists in code review.
- [ ] A sandbox provisions on the management cluster from a draft revision, agent becomes Ready, and — with no eval — the lease and namespace still tear down at TTL.
- [ ] Chaos: Operator kill mid-run → reap on restart; CR deletion → orphan sweep reaps namespace. Zero orphaned namespaces in the §5 soak.
- [ ] Contract tests: C8 token-exchange + budget fixtures green; C2/C3 resolution fixtures green; C1 sandbox-route fixtures green.

**Work breakdown:**

| Task | Done when |
|---|---|
| Repo un-stub (`weftplane-studio`): Go module, chart, CI, OpenAPI skeleton | CI green; chart installs; `make local-up` includes Studio at T0 |
| Authn/RBAC module: JWKS validation, role table, D-core-20 forwarding | Authz matrix tests (§5) green; no context-less spoke call possible |
| `composition` module + pin validation + revision store + inline artifact publish handoff | Pin matrices and inline artifact/Core publish mapping tests from design §9 unit row green |
| Core carries: sandbox route, `sa/studio`, `author` role (OQ-studio-03 landed in `design-core.md`) | C1 contract tests cover the route; role row in permission matrix |
| SandboxRun CRD + Operator controller: provision, TTL, finalizer, sweep (OQ-studio-02 landed in `design-operator.md`) | CRD v1alpha1 shipped from `weftplane-operator`; v1beta1 deferred pending Core/Operator promotion; teardown/chaos criteria above pass |
| Gate sandbox context (OQ-studio-10 landed in `design-gate.md`) | Baseline enforced, approvals skipped, decision record shows context |
| Gateway lease profile (OQ-studio-04 landed in `design-gateway.md`) | Exchange → sandbox `/v1/infer` works end-to-end on kind |
| UI: browsers, canvas, diff, publish dialog | Demo: compose → publish a two-piece agent from the browser |

### 2.2 M7b — Evaluation & Alpha

**Scope in:** eval sets/versions/cases with data classes (§4.1); built-in graders incl. llm-judge via Gateway (§4.2); Studio-driven run orchestration (§4.5, §5.2); budgets + judge sub-budget (§5.5); results, delta reports, flakiness (§4.3); transcripts redacted at rest (§4.7, §4.8); C9 comparability attributes (§4.6, OQ-studio-05); workflow authoring + validation (§6.5); UI run dashboards; rate limits and `studio-run-limit` accounting.

**Scope out:** custom graders (post-GA); scheduled campaigns; regression gates in Fleet; `wftctl studio` verbs (OQ-studio-07); SSE run streaming.

**Exit criteria:**

- [ ] A 50-case eval set runs against a draft revision in a sandbox: results, per-grader breakdown, and delta report vs a baseline revision are correct against golden fixtures.
- [ ] Budget exhaustion mid-run fail-closes (S4.2): terminal `budget-exhausted`, partial results marked incomplete, no further reservations.
- [ ] Canary credentials planted in fixtures appear in **no** stored row or API response (§4.7).
- [ ] Eval spans visible via Core's C9 proxy carry revision-hash `release.digest` + `weftplane.sandbox.run_id` (§4.6).
- [ ] `workflow validate` rejects every §6.6 catalog case; the same fixtures pass as positives when mutated to valid.
- [ ] Phase-7 GA checklist: Studio API frozen at v1 with deprecation policy; SandboxRun v1beta1 (if adopted — currently v1alpha1 shipped; v1beta1 deferred pending Core/Operator promotion); §10 OQs each dispositioned or owned with a target. See `docs/ga-checklist.md` for current status and external blockers.

**Work breakdown:**

| Task | Done when |
|---|---|
| `evalsets` module + versioning + data-class gating | Version immutability + ack-gate tests green |
| Graders (local set) + `grading` aggregation | Golden-case verdict matrices green |
| `runs` orchestrator + `sandbox`/`gateway` modules wired to M7a infra | Happy-path run demo; §5.2 state machine exercised incl. cancel |
| llm-judge via C8 with judge lease + origin attribution | Judge calls budget-tagged; starvation test (§9) green |
| Redaction module + transcript store (no raw column) | Canary suite green; `transcripts` schema review passed |
| Delta reports + flakiness | Baseline-vs-candidate golden reports match |
| C9 comparability (OQ-studio-05 landed in `design-lens.md`) | Eval-vs-prod comparison view queries Lens through Core proxy |
| Workflow authoring + validator (§6.5–§6.6) | Fixture matrix green; no execution path exists in code |
| Alpha docs: API reference, deprecation policy, air-gapped notes | Published in-repo: `docs/api-reference.md`, `docs/deprecation.md`, `docs/air-gap.md`; GA checklist in `docs/ga-checklist.md` |

## 3. Scope and deliverables

| Deliverable | Milestone | Notes |
|---|---|---|
| `studio-api` (Go 1.27.5) + `studio-ui` (React/Vite/TS, console design tokens) | M7a→M7b | One repo `weftplane-studio`; image `ghcr.io/weftplane/weftplane-studio` |
| Studio API v1 (proposed C13) frozen with deprecation policy | M7b | GA exit criterion; see `docs/api-reference.md` and `docs/deprecation.md` |
| SandboxRun CRD `agents.weftplane.io/v1alpha1` + Operator controller | M7a | Shipped from `weftplane-operator`; v1beta1 promotion deferred pending Core/Operator contract change |
| Built-in grader set + eval fixture schema (OQ-studio-11) | M7b | Fixture package published like Lens §5.1 |
| Charts: `weftplane-studio` (optional, §2.2 of design) | M7a | T0/T1 default on; T2 mgmt-cluster only |

**Supply-chain requirements (binding, per `plan-platform.md` §7 and S-review):** all dependencies pinned (Go module checksums, npm lockfile + `npm audit` gate); images multi-arch (amd64/arm64), cosign-signed, SBOM-attested; charts published as OCI artifacts from the repo; **air-gapped install compatible** (S6): no external lookups at runtime, price/config data static, grader assets vendored in the image; provenance attestations (SLSA-lite) on release builds. Custom graders would enter this surface — hence post-GA (design D-studio-09).

## 4. Dependencies

**Hard** (all frozen in earlier phases; a change to any is a contract-test failure, not a Studio change):

| Dependency | Studio needs | Land by |
|---|---|---|
| Core C1 (sessions, RBAC, D-core-20 context) | Authn, proxy calls | M7a start |
| Core carries (OQ-studio-03): sandbox route, `sa/studio`, `author` role | Sandbox submission, RBAC row | M7a |
| Registry C2/C3 (descriptors, referrals, resolution, visibility) | Composition, publish | M7a start |
| Operator C4 + SandboxRun adoption (OQ-studio-02) | Sandbox lifecycle | M7a |
| Gateway C8 (token exchange, `/v1/infer`, budgets §5.4) | Leases, judge calls | M7a |
| Gate C5 sandbox admission context (OQ-studio-10) | Policy-on-sandbox | M7a |

**Soft:** Lens C9 (comparability — M7b; Studio degrades without it, design §2.2); Console design tokens + session parity (OQ-studio-06 — `design-console.md` not yet on disk as of 2026-11-17; Studio-side commitments stated in design §2.1/§8.2 and reconciled when it lands); CLI verbs (OQ-studio-07, post-GA).

## 5. Test plan

Traces to `design-studio.md` §9; every exit criterion in §2 maps to a row there.

| Layer | Approach | Gate |
|---|---|---|
| Unit | Pin/manifest validation matrices; canonical-JSON hashing; DAG + workflow validator fixture matrix (§6.6); grader verdict goldens | per-commit |
| Contract | C13 OpenAPI suite; C8 (exchange/infer/budget), C2/C3 (resolution), C1 (sandbox route) fixture packages — **both directions** per the `plan-platform.md` §7 cross-repo gate | per-commit + nightly matrix |
| Integration (T0 kind) | Compose → sandbox → eval → results; publish through Gate-lite; C9 visibility of eval spans | M7a/M7b exit |
| Chaos / teardown | Operator kill → reap; CR deletion → orphan sweep; api kill → TTL expiry; Gateway staleness → fail-closed | M7a exit (§2.1) |
| Security | Sandbox egress probes; lease replay denied via teardown revocation + TTL expiry (not egress policy); redaction canaries in every stored row; cross-workspace authz matrix; no-SA-token check *(security pass-6 S-stu-2.2, 2026-11-17)* | every release |
| Load | 16 concurrent runs × 50 cases; SLOs of design §9.1 | M7b exit |

Release gate: no `v1.0.0` tag while a consuming repo's contract tests fail against Studio's frozen API (and vice versa).

## 6. Risk register

| # | Risk | Impact | Mitigation |
|---|---|---|---|
| PR-stu-01 | Cross-doc carries slip (OQ-studio-02/03/04/10) — Studio blocked on four owners | M7a stalls | Carries are M7a entry conditions tracked in §7; each has a single owner doc and a target milestone; contract fixtures freeze before Studio code depends on them |
| PR-stu-02 | Sandbox escape via a malicious catalog piece | Tenant data at risk | Containment is layered (§5.3): no creds, default-deny egress, no SA token, hard TTL; red-team probes in §5 security suite; pending-policy surfacing (§3.2) |
| PR-stu-03 | Eval cost blowout (runaway agents + judge calls) | Budget burn, user trust | Per-run + per-judge budgets fail-closed (S4.2); workspace concurrency caps; run-start rate limits (§7.4) |
| PR-stu-04 | Redaction gap in eval fixtures/transcripts | Sensitive-data leak at rest | Lens ruleset reuse (no forked detectors); no raw-body column exists; canary suite gates every release |
| PR-stu-05 | AgentWorkflow spec drift vs future implementation | Post-GA rework | Spec finalized in design §6 with conformance fixtures (§6.6); implementation phase must pass the same fixture set; `workflow-ack` gate prevents silent activation |
| PR-stu-06 | Studio API frozen at v1 too early (alpha churn) | Deprecation debt at GA | Freeze at M7b end only, after the §2.2 exit criteria; additive changes only thereafter per the compatibility policy (D-13) |
| PR-stu-07 | `design-console.md` absent (as of writing) → session/UI parity assumptions unverified | Rework of authn/UI shell | Studio-side commitments are explicit (design §2.1, §8.2, OQ-studio-06); reconcile at Phase 5/7 boundary; Core-session JWT is already C1-frozen, so the risk is surface-level, not protocol-level |

## 7. Open items

All OQ-studio-01…11 from `design-studio.md` §10, with owners and targets as listed there; each row now carries a 2026-12-28 disposition. M7a entry requires: 01 (C13 designation), 02, 03, 04, 10 dispositioned. M7b entry adds 05 (C9 comparability). Items 06–09 and 11 do not block milestones and are tracked to their owners.

Tracker (`plan-platform.md` §6): Studio pair moves ⚪ → 🟡 (this writing) → 🔵 on review → ✅ after the cross-doc consistency pass and security review.

## 8. Decision log

| ID | Decision | Rationale | Alternatives |
|---|---|---|---|
| P-stu-01 | Two milestones, **infra before eval**: M7a (composition + sandbox) precedes M7b (eval harness) | Eval is meaningless without a sandbox to run in; M7a's carries (02/03/04/10) are the critical path and get the schedule headroom | Single milestone (rejected: hides carry risk behind eval work); eval-first (rejected: demo-able only against fake infrastructure) |
| P-stu-02 | Cross-doc carries are **entry conditions with frozen fixtures**, not parallel hopes | A subagent writing against an unratified route is how contract drift starts; fixtures-first mirrors the platform's contract-tests-before-features principle | Code-first, reconcile later (rejected: rework lands on Core/Operator/Gateway teams) |
| P-stu-03 | Studio API freezes at **v1 only at M7b end**, additive-only thereafter | Balances GA's stable-REST-v1 exit criterion against alpha's need to iterate | Freeze at M7a (rejected: eval surface unproven); no freeze (rejected: fails Phase-7 exit) |
| P-stu-04 | SandboxRun ships from `weftplane-operator`, not `weftplane-studio` | C4 is the CRD home and the controller already owns namespace lifecycle patterns; a second operator would violate exactly-one-writer instincts (S1) | Studio-owned mini-controller (rejected: duplicate reconcilers, D-13 adjacency) |
| P-stu-05 | Grader fixture schema + eval-set JSON Schema **published as a package** (OQ-studio-11) | Third parties (and the future custom-grader work) need a conformance target; precedent: Lens §5.1, Operator C4 fixtures | Keep schema internal (rejected: blocks ecosystem, repeats the C8/C9 lesson) |
| P-stu-06 | Alpha availability 99% and explicitly **not** in `design-platform.md` §11 | Keeps platform SLOs honest while alpha iterates; failure isolation (design §2.2) makes the distinction real | Platform-grade 99.9% (rejected: over-promises an alpha; drives ops cost before value) |

*(security pass-6 S-stu-3.2, 2026-11-17)* — deleted the empty duplicate `## 3. Scope and deliverables` heading and the four empty trailing stub sections (`## 5. Test plan` – `## 8. Decision log`) that duplicated the populated §3–§8.
