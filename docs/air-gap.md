# Air-gapped Studio installation

Studio is designed to install and operate with **no external network
lookups at runtime** (plan-studio §3, supply-chain requirements).

## Image and chart availability

- Release images are published multi-arch (`linux/amd64`, `linux/arm64`) to
  `ghcr.io/weftplane/weftplane-studio` with version tags, short-SHA tags and
  `latest`. Every image digest is keyless cosign-signed and carries SPDX SBOM
  and SLSA-lite provenance attestations.
- Charts are published as OCI artifacts on the same repository (bare-semver
  tag convention), are keyless cosign-signed, and are attached to the GitHub
  release. Images and charts are produced by the shared `component-release.yml`
  workflow in `weftplane/weftplane`, invoked by `.github/workflows/release.yml`.
  The chart references the image by tag by default; set
  `image.digest` (`sha256:<64 lowercase hex>`) to render
  `image.repository@image.digest` instead (overrides `image.tag`; malformed
  digests fail render). Pin by digest in an air-gapped mirror.
- Mirror the image and OCI chart into the local registry, then install with
  `--set image.repository=<mirror>/weftplane-studio --set image.digest=sha256:<64 hex>`
  (or `--set image.tag=<tag>`).

## Runtime dependencies

Studio's static assets (SPA) are embedded in the binary (or served from a
mounted directory); grader logic is compiled in. Studio makes no DNS or HTTP
calls to the public internet. It expects only cluster-local dependencies:

| Dependency | Purpose | Air-gap note |
|---|---|---|
| Core C1 | authn/JWKS, catalog/publish/sandbox proxies | Cluster-local URL; JWKS fetched from Core; publish handoff posts the inline C3 artifact to Core's `/publishes` route (Core v1.0.10+ required; Core mediates Registry staging) |
| Gateway C8 | token exchange, budget registration, judge infer | Cluster-local; only when `gateway.url` is set |
| Postgres | `studio` schema | Cluster-local / in-cluster database |
| Lens C9 | optional trace comparison | Not required; comparison views degrade gracefully |
| Operator | SandboxRun reconciliation | Cluster-local, via Core-mediated route |

## Credentials and trust material

No provider keys, external registries, or public endpoints are used at
runtime. Credentials are Kubernetes Secrets/SecretKeyRef values (database
DSN, Core `sa/studio` service principal, TLS cert/key) plus the projected
Gateway ServiceAccount token when `gateway.url` is set. TLS validation uses
the cluster's Core CA bundle; no public CA fetch is performed.

## Evaluation and workflow behavior offline

- Evaluation sessions call the candidate's in-sandbox eval endpoint; no model
  vendor endpoint is contacted directly by Studio. Model traffic (if the
  candidate agent needs one) goes through Gateway under the run lease and
  must be reachable inside the air-gapped environment.
- Workflow authoring/validation is fully local and has no external lookup;
  workflow execution is post-GA and ships no controller in alpha.

## Verification

Follow `cosign verify` / `cosign verify-attestation` commands documented by
the release workflow (`release.yml`) against the mirrored digest. In an
air-gapped environment without Rekor/Fulcio access, verify the mirrored
signature and attestation using the published materials per the
organisation's offline Sigstore policy.
