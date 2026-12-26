# Studio image: the SPA is built with the mock surface refused, the API is
# compiled with that dist embedded (studioembed tag), and the runtime is
# distroless static nonroot — mirroring weftplane-core's image posture.
# Base images digest-pinned; golang refreshed for 1.27.5 on 2026-12-27.
#
# go.mod carries no private modules (no github.com/weftplane/* imports), so
# unlike core there is no GOPRIVATE/token indirection in the build stage.

# --- web: build the SPA; refuse the mock surface ---
# BUILDPLATFORM: the dist is arch-independent JS — build it once on the
# builder's native arch (mirrors the console), never under emulation.
FROM --platform=$BUILDPLATFORM node:24-alpine@sha256:116b800c3754b440ee0aa3ed2f20f5bf3d99a554bfd9adeea09ea8017f6e85f5 AS web
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
# Belt and braces over the absent ARG/ENV passthrough: a builder-side
# export must fail the build, not ship the mock surface (mockFetch.ts
# accepts any bearer token).
RUN test -z "$VITE_STUDIO_MOCKS" && npm run build

# --- build: static Go binary with the dist embedded ---
FROM --platform=$BUILDPLATFORM golang:1.27-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build
WORKDIR /src
ARG TARGETOS
ARG TARGETARCH
COPY go.mod go.sum ./
COPY api/ api/
COPY cmd/ cmd/
COPY internal/ internal/
COPY migrations/ migrations/
COPY --from=web /web/dist cmd/studio-api/dist
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -tags studioembed -trimpath -ldflags='-s -w' -o /out/weftplane-studio ./cmd/studio-api

# --- run: distroless, no shell, no package manager ---
# No HEALTHCHECK instruction: liveness/readiness are Kubernetes HTTP probes
# on the ops port, configured in chart/weftplane-studio/templates/deployment.yaml.
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=build /out/weftplane-studio /weftplane-studio
# 9447 = TLS REST API (+ /openapi.json, SPA); 8082 = ops probes/metrics.
EXPOSE 9447 8082
USER nonroot:nonroot
ENTRYPOINT ["/weftplane-studio"]
