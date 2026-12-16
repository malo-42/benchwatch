# The images of benchwatch, built from the same stage:
#
#   docker build --target api -t benchwatch-api .
#   docker build --target worker -t benchwatch-worker .
#
# docker compose up builds and starts both, with PostgreSQL (see
# docs/deploy.md). The dashboard is not rebuilt here: web/dist is committed
# and embedded in the API.

ARG GO_VERSION=1.27.5

# Go cross-compiles: the build runs on the platform of the builder, for
# the platform of the image.
FROM --platform=$BUILDPLATFORM golang:${GO_VERSION} AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -o /out/ ./cmd/api ./cmd/worker

# The worker, root: it drives Docker through the socket of the host, which
# only root and the docker group can use. The measured code never runs as
# root: its containers run as BENCHWATCH_SANDBOX_USER. Its work and cache
# directories must be mounted from the host at the same paths.
FROM gcr.io/distroless/static-debian13 AS worker
LABEL org.opencontainers.image.title="benchwatch-worker" \
      org.opencontainers.image.description="Measures the Go benchmarks of pull requests in Docker containers and explains the regressions" \
      org.opencontainers.image.source="https://github.com/malo-42/benchwatch" \
      org.opencontainers.image.licenses="MIT"
COPY --from=build /out/worker /usr/local/bin/worker
ENV BENCHWATCH_LOG_FORMAT=json \
    BENCHWATCH_ADMIN_ADDR=:6061 \
    BENCHWATCH_WORK_DIR=/var/lib/benchwatch/work \
    BENCHWATCH_CACHE_DIR=/var/lib/benchwatch/cache \
    BENCHWATCH_SANDBOX_USER=65532:65532
EXPOSE 6061
# The first start pulls the image of the containers: give it time.
HEALTHCHECK --interval=30s --timeout=10s --start-period=10m --retries=3 \
    CMD ["/usr/local/bin/worker", "-healthcheck"]
ENTRYPOINT ["/usr/local/bin/worker"]

# The API and the dashboard, as an unprivileged user.
FROM gcr.io/distroless/static-debian13:nonroot AS api
LABEL org.opencontainers.image.title="benchwatch-api" \
      org.opencontainers.image.description="The REST API, the GitHub App webhooks and the dashboard of benchwatch" \
      org.opencontainers.image.source="https://github.com/malo-42/benchwatch" \
      org.opencontainers.image.licenses="MIT"
COPY --from=build /out/api /usr/local/bin/api
ENV BENCHWATCH_LOG_FORMAT=json \
    BENCHWATCH_ADDR=:8080 \
    BENCHWATCH_ADMIN_ADDR=:6060
EXPOSE 8080 6060
HEALTHCHECK --interval=30s --timeout=10s --start-period=1m --retries=3 \
    CMD ["/usr/local/bin/api", "-healthcheck"]
ENTRYPOINT ["/usr/local/bin/api"]
