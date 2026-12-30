# Studio API and contract deprecation policy

**Status:** Alpha policy (2026-12-28). Applies to the Studio REST API
(proposed C13; [`api/openapi.yaml`](../api/openapi.yaml) at `/openapi.json`)
and to Studio's consumed cross-repo contracts.

## Scope

- Studio REST API under `/v1`.
- Studio's requests/responses over C1 (Core), C2/C3 (catalog/resolution via
  Core), C4 (SandboxRun CR, indirectly via Core), and C8 (Gateway token
  exchange, budget, infer).
- Studio's OpenAPI document, problem types, roles/capabilities, and the
  package boundaries named in `docs/design-studio.md`.

## Alpha phase (current)

- Additive changes are preferred; a breaking change to an `/v1` shape requires
  a changelog entry and a corresponding update to `api/openapi.yaml` and the
  contract fixtures under `tests/contract/fixtures/`.
- Removed or renamed fields/endpoints are announced in `CHANGELOG.md` and this
  policy, with the replacement documented.
- A caller may pin compatibility by checking `api/openapi.yaml` and the
  contract fixtures; new required request fields are treated as breaking.
- Consumers must tolerate unknown response properties (JSON decoders ignore
  unknown fields); producers may add optional properties without a version
  bump.

## Post-GA / v1 freeze

At the M7b/GA boundary the `/v1` surface freezes (plan exit criterion):

- Breaking changes require a new major API version (`/v2`) and a migration
  note. `/v1` remains served for at least two minor releases after its
  deprecation is announced, or 180 days, whichever is longer.
- Deprecated endpoints and fields are annotated `deprecated: true` in
  `api/openapi.yaml`, emit a `Deprecation` header (and a `Sunset` header when
  known), and are named in the changelog. Removal happens only after the
  sunset date.
- Deprecated problem types remain accepted/documented until the same window
  ends; replacements are listed in the changelog and API reference.
- Contract fixtures are versioned with the API; changes to C1/C2/C3/C4/C8
  contracts are coordinated with the owning repo (Core/Registry/Operator/
  Gateway) before Studio adopts them. No silent cross-repo break is allowed.
- SandboxRun CRD: Studio currently emits `agents.weftplane.io/v1alpha1`.
  `v1beta1` is a deferred promotion owned by Core/Operator; Studio will not
  switch CR versions until those contracts promote the CRD and the
  contract-fixture package is updated in the same change.
- Additive-only changes to the frozen surface include: new optional fields,
  new endpoints, new problem types and capability names.

## Operational and data deprecations

- Retention and purge: workspace Studio data purge follows the retention
  window and Core's delete workflow; a change to retention semantics is
  announced in the chart README, values comments, and changelog.
- Removed environment variables (for example `STUDIO_EVAL_MODEL` removed when
  evaluation moved to in-sandbox invocation) are documented in the changelog
  and root README; the binary ignores unknown env vars so old manifests do
  not fail boot.
