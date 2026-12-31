# Changelog

All notable changes to Weftplane Studio are recorded here. Versions follow the
chart/appVersion train; dates are UTC.

## [1.0.4] — 2026-12-31

Release train: optional image.digest, fail-closed NetworkPolicy CIDR defaults (databaseCIDR/databaseCIDRs/probeCIDR; catch-alls require explicit databaseAllowAny/probeAllowAny; malformed or non-list CIDRs fail render) with template asserts and a null-safe networkPolicy.enabled guard, documentation truth pass (Core 1.0.10+ inline publish unchanged, Core 1.0.9 workspaceId only, Operator 1.0.5 eval/invoke, umbrella 1.2.6 / Studio chart 1.0.4), and migration to the shared component-release.yml workflow preserving the short-SHA tag. Requires Core v1.0.10+.

### Added

- **Chart image digest support.** Optional `image.digest`
  (`sha256:<64 lowercase hex>`); when set the chart renders
  `image.repository@image.digest` and ignores `image.tag`. Malformed values
  fail render (values schema pattern plus template guard); an empty digest
  keeps the existing `repository:tag` behavior.
- **Fail-closed NetworkPolicy CIDR defaults.** `networkPolicy.databaseCIDR`,
  new `networkPolicy.databaseCIDRs`, and `networkPolicy.probeCIDR` default
  empty. The Postgres egress ipBlock rule (TCP 5432) renders only when
  `databaseCIDR` or `databaseCIDRs` is set, and the ops-port kubelet-probe
  ingress rule only when `probeCIDR` is set (standalone default render stays
  valid). Catch-all CIDRs require the explicit `databaseAllowAny` /
  `probeAllowAny` opt-in below and are documented as wide.
- **Strict NetworkPolicy CIDR validation and catch-all opt-ins.** New
  boolean `networkPolicy.databaseAllowAny` and
  `networkPolicy.probeAllowAny` (default `false`) explicitly permit
  catch-all entries (prefix length 0 for either family — any `<addr>/0`,
  e.g. `0.0.0.0/0`, `10.0.0.0/0`, or `::/0`) in
  `databaseCIDR`/`databaseCIDRs` and `probeCIDR`; without the flag a
  catch-all fails render with a message naming the flag. CIDR values are
  strictly validated as `<ip>/<prefix>` (IPv4: four decimal octets 0–255,
  prefix 0–32; IPv6: hex groups 1–4 digits with at most one `::`, exactly 8
  groups without `::` and fewer than 8 with it, prefix 0–128; no whitespace
  or zone), and the opt-in flags and `databaseCIDRs` list are type-checked
  (string `"true"` is rejected). Values schema, values comments, chart and
  root READMEs, and docs now record strict validation and the explicit
  catch-all opt-ins. The `chart-template` make target asserts malformed
  CIDRs, catch-all rejection/opt-in, and non-boolean flags.
- **Configurable NetworkPolicy platform pod selectors.** New
  `networkPolicy.corePodLabels`, `gatewayPodLabels`, and `lensPodLabels`
  maps (defaults `app.kubernetes.io/name: weftplane-core` /
  `weftplane-gateway` / `weftplane-lens`) drive the Core/Gateway/Lens egress
  peers in the release namespace and `platformNamespaces`; the umbrella
  chart sets them to `core` / `gateway` / `lens` for its subchart aliases.
  Each must be a non-empty map of non-empty string label values; missing/
  null, empty, or non-map values fail render (fail-closed — an empty
  `matchLabels` would match every pod in the namespace). Values schema,
  values comments, chart and root READMEs, and design docs updated.
  `chart-template` asserts default labels, umbrella alias overrides, and
  missing/empty/non-map failures.

### Changed

- **NetworkPolicy null guard.** `networkPolicy.enabled` must be a real
  boolean: a null or non-boolean value fails the render instead of silently
  dropping the NetworkPolicy.
- **Docs truth pass.** README, chart README, API reference, design, plan,
  GA checklist, and air-gap docs now require Core v1.0.10+ for the inline
  publish path (Core v1.0.9 covers `workspaceId` whoami bindings only),
  record Operator v1.0.5 `eval/invoke` adapter and Core v1.0.10 / Registry
  v1.0.3 inline-staging shipment (no longer "release pending"), and align the
  umbrella reference to v1.2.5 consuming Studio chart 1.0.3 as an OCI
  dependency published at `oci://ghcr.io/weftplane/weftplane-studio` (not
  vendored as a tarball in the umbrella repo).
- **Release workflow:** `.github/workflows/release.yml` is now a thin caller of
  the shared `component-release.yml` reusable workflow in `weftplane/weftplane`
  (pinned to `release-actions-v1`), preserving the short-SHA image tag. Each
  release first waits for a successful `ci.yml` push run on `main` for the
  tagged commit, then guards the tag against the chart version, keyless
  cosign-sign the image with SPDX JSON SBOM and SLSA-lite provenance
  attestations (verified in-workflow), keyless cosign-sign the OCI chart, and
  create a GitHub release with the chart package attached. Previously published
  artifacts are not retroactively signed.

## [1.0.3] — 2026-12-30

### Added

- **Inline artifact publish alignment.** Studio now compiles the stored
  revision envelope into the inline C3 agent descriptor plus instructions
  layer and posts it to Core's `POST /v1/workspaces/{ws}/publishes` as
  `{type: "agent", artifact: {name, version, descriptor, layers}, labels}`
  with no `stagingRef`; Core mediates Registry staging and commit so Studio
  still performs no Registry writes. Publish accepts optional SemVer 2.0.0
  `version` (default `0.1.<revision>`; invalid is `422 invalid-input`),
  validates the C3 artifact name at publish (`409 studio-not-publishable`
  naming the name), resolves prompt refs through a new composition
  `PromptResolver` wired to Core's prompt-artifact lookup, map-reduces
  referral lists to ordered descriptor `references` buckets (tool digests
  stripped, mcp moved out of tools, non-tool digests validated, external
  sentinel rejected outside tools), and exposes Core's committed
  `policyPending: true` on the Studio `201` outcome while writing
  `published_digest` and clearing the draft verdict. Core `201`/`2xx` digest
  fallback and `policyPending`/`policyState` decoding, defensive `202`,
  `422 policy-denied`/`validation-failed`, `409 conflict`, `403`/`401`,
  problem vs non-problem `404`, and `503 policy-precheck-unavailable` vs other
  `503` mappings are covered by unit and handler tests.
- **C9 release-digest carrier.** `sandbox.Input` accepts `ReleaseDigest`;
  `Compose` validates `^sha256:[a-f0-9]{64}$` and emits
  `metadata.annotations["weftplane.release.digest"]` alongside
  `weftplane.io/sandbox=true`. The executor passes the candidate ref
  (`draftRevision` revision hash or `ReleaseDigest` for published candidates).
  Core accepts `weftplane.release.digest` in its strict SandboxRun annotation
  allowlist with `^sha256:[a-f0-9]{64}$` validation; the Operator materializer
  projects it to the pod annotation and `WP_RELEASE_DIGEST`.

### Fixed

- **Whoami binding role-name parsing.** `/v1/whoami` bindings decode Core's
  object-shaped `role` (`{name}` built-in, `{customRoleId}` custom → `viewer`,
  with `customRoleId` checked first so a role object carrying both fields
  cannot elevate) as well as the legacy bare-string form; previously
  object-shaped bindings parsed as an empty role name and failed role checks.
- **NetworkPolicy cross-namespace egress.** Core, Gateway, and Lens egress
  peers now combine the component pod selector with a
  `kubernetes.io/metadata.name` namespace selector for the release namespace
  and every namespace in the new `networkPolicy.platformNamespaces` value
  (AND semantics, one peer per namespace); DNS and database egress are
  unchanged. Egress also admits namespaces labeled `weftplane.io/sandbox:
  "true"` on TCP 8080 (in-sandbox Service port 80 DNATs to adapter container
  port 8080) for eval/invoke calls. Chart README and `make chart-template`
  assertions updated.
- **Sandbox ingress selector alignment.** The reference sandbox manifests and
  design docs now model the Operator's `namespaceSelector: {}` +
  `podSelector: {weftplane.io/studio: "true"}` ingress rule; chart README
  wording reflects pod-label selection of Studio pods (Operator release
  pending).
- **Core publish error mapping.** `internal/coreclient/publish.go` maps Core
  `422 policy-denied` (with `ruleIds`) and `422 validation-failed` to
  `composition.PublishDeniedError`, `409 conflict` to the same refused
  envelope (`PublishConflictError` is retained as an alias), `403`/`401` to
  `composition.PublishForbiddenError`, problem-shaped `404` to a denial, while
  non-problem `404` remains `ErrUnavailable`; Studio maps these to `409
  studio-not-publishable`, `403 studio-forbidden`, `503
  studio-publish-unavailable`, and distinguishes `503 policy-precheck-unavailable`.
  README, design, API reference, GA checklist, plan, and air-gap docs now
  describe the inline artifact staging contract and `422 policy-denied`
  semantics instead of the stale `stagingRef` handoff.
- **API and GA docs corrections.** Transcript route capability is documented
  as `transcripts:read`; list pagination convention no longer claims
  `totalEstimate` (`{items}` + `X-Next-Cursor`); GA checklist records Studio
  eval done with Operator `eval/invoke` adapter implemented in the Operator
  tree (release pending), notes the rate limiter is per-replica in-memory,
  and keeps SandboxRun v1beta1 documented as deferred.

## [1.0.2] — 2026-12-27

### Fixed

- **SPA session and workspace identity.** The SPA now calls `/v1/whoami`
  (matching the API mount) during login and session checks. The workspace
  picker tracks `{id, name}` options, sends the workspace UUID from Core's
  `workspaceId` binding to API routes, and keeps the display name for UI
  labels; legacy bindings without `workspaceId` fall back to the prior value.
- **SPA catalog normalization.** `listCatalog` now adapts the Registry C2/C3
  browse page relayed verbatim by the API (`results[]`, `type: "agent"` →
  `subAgent`, `latest.policyState`, `cosignStatus`) as well as the legacy
  `{items}` shape, preserving `nextCursor` and tolerating additional
  curation/cosign labels. Unknown or missing policy states are flagged as
  `pending` rather than displayed as clear, and entries without a usable id
  or name are dropped.
- **Server-side workspace authorization.** Studio authz matches
  workspace-scope Core whoami bindings by `workspaceId` UUID when present;
  bindings without `workspaceId` retain the legacy `workspace` display-name
  comparison, but composition routes require UUID paths (Core v1.0.9+).
- **Composition path validation.** All registered composition routes validate
  `workspaceId` and `draftId` as canonical lowercase UUIDs at the router
  boundary and return `400 invalid-input` before authorization or database
  access.
- **First-page keyset pagination.** Draft and workflow list queries now bind
  NULL pointers with a null-gated keyset predicate for the first page instead
  of binding an empty string into `::uuid` (fixes 22P02 500 responses).
- **Migration concurrency.** `Migrate` takes a Postgres session advisory lock
  on the acquired connection around bootstrap and migration application, and
  unlocks on the same connection, preventing concurrent replicas from racing
  on `studio.schema_migrations`. A connection whose unlock fails is discarded
  instead of returning to the pool still holding the session lock.
- **Workspace picker.** Non-workspace-scope bindings and empty binding values
  are ignored; the picker keys on the workspace UUID and displays the name.

### Changed

- Chart version and `appVersion` bumped to **1.0.2**; the default image tag is
  now `v1.0.2`. Chart and repository docs reference umbrella chart v1.2.4.
- Requires Core **v1.0.9+** for `workspaceId` in `/v1/whoami` bindings.
- OpenAPI documents `workspaceId` on whoami bindings and the 400 responses for
  malformed UUID composition path parameters.
- CI runs the Go suite against a Postgres service (exercising the live store
  tests) and runs the web test and build jobs.
- Go toolchain/go directive bumped to **1.27.5** and the builder image
  refreshed to the 1.27.5 Alpine digest, clearing the stdlib OSV findings.
