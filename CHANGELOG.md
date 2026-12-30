# Changelog

All notable changes to Weftplane Studio are recorded here. Versions follow the
chart/appVersion train; dates are UTC.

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
