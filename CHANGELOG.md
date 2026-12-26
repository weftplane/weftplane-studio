# Changelog

All notable changes to Weftplane Studio are recorded here. Versions follow the
chart/appVersion train; dates are UTC.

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
