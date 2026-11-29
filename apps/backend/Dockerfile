# syntax=docker/dockerfile:1
# Dev image for every backend command (D-01): one Dockerfile, pick the binary with CMD.
#
#   docker build --build-arg CMD=agentpayd --build-arg VERSION=0.1.0 --build-arg COMMIT=$(git rev-parse --short HEAD) \
#     -t agentpay-agentpayd:dev apps/backend
#   docker run --rm agentpay-agentpayd:dev --version
#
# The build context is apps/backend (not the repo root), so the go.work at the root is
# not visible and GOWORK=off builds the module alone. The runtime is Alpine so compose
# healthchecks can use busybox wget; M6 hardens it to distroless and multi-arch.

ARG GO_VERSION=1.26.2
ARG ALPINE_VERSION=3.22

FROM golang:${GO_VERSION}-alpine${ALPINE_VERSION} AS build
WORKDIR /src
ENV CGO_ENABLED=0 GOWORK=off GOFLAGS=-mod=readonly
# Fail fast, before copying the source, when CMD is missing.
ARG CMD
RUN test -n "${CMD}" || { echo "set --build-arg CMD=agentpayd|demo-merchant|mockfacilitator" >&2; exit 1; }
# No separate `go mod download` layer: it would also fetch the golangci-lint tool
# dependencies; the module cache mount below keeps rebuilds fast instead.
COPY . .
ARG VERSION=dev
ARG COMMIT=unknown
RUN --mount=type=cache,target=/root/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go build -trimpath \
      -ldflags "-s -w \
        -X github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/version.Version=${VERSION} \
        -X github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/version.Commit=${COMMIT}" \
      -o /out/app ./cmd/${CMD}

FROM alpine:${ALPINE_VERSION}
ARG CMD
LABEL org.opencontainers.image.source="https://github.com/bibekgupta3333/agent-pay-402" \
      org.opencontainers.image.title="agentpay-${CMD}" \
      org.opencontainers.image.licenses="Apache-2.0"
COPY --from=build /out/app /usr/local/bin/app
# Non-root, numeric so Kubernetes runAsNonRoot can verify it (D-44).
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/app"]
