# syntax=docker/dockerfile:1.7
# Build image for the four Go services (docs/operations/deployment.md §6.1):
#   gateway | console-api | usage | ops-api
#
# Build context is the repository root (the image needs backend/ and
# configs/models.yaml for the migrate seed):
#
#   docker build -f backend/Dockerfile --build-arg SERVICE=gateway \
#     -t ghcr.io/poorcode/sass-platform/gateway:<sha> .
#
# Per-service extras bundled in the same image (one image per service, short
# SHA tag; deployment.md §6.1):
#   - console-api: /app/migrate (backend/cmd/migrate: `migrate` +
#     `seed-catalog` + `partition`) and /app/configs/models.yaml. The Helm
#     pre-upgrade hook Job runs this image with command ["/app/migrate","migrate"]
#     (deployment.md §7).
#   - usage: /app/migrate as well (partition maintenance runs `migrate partition`
#     with the migration/owner role; the usage Pod's own roll-up degrades
#     gracefully when its role has no DDL privileges).
#   - ops-api: /app/opsctl (backend/cmd/opsctl: ops-admin bootstrap + canary
#     add/remove/list; run from the ops network only, ADR-0020).
#   - All images include the PostgreSQL client (`psql`) so the runbook's
#     `kubectl exec ... -- psql "$DATABASE_URL"` commands work in the deployed
#     Pods (runbook.md §3).
#
# Images contain no credentials: etc/*.yaml uses ${ENV} placeholders expanded
# at startup from Kubernetes env (conf.UseEnv; deployment.md §3.1).

ARG GO_VERSION=1.26.12
FROM golang:${GO_VERSION}-alpine AS build

ARG SERVICE=gateway
ARG TARGETOS=linux
ARG TARGETARCH=amd64

RUN apk add --no-cache ca-certificates

WORKDIR /src/backend
COPY backend/go.mod backend/go.sum ./
RUN go mod download

COPY backend/ ./

RUN set -eux; \
    export CGO_ENABLED=0 GOOS="${TARGETOS}" GOARCH="${TARGETARCH}"; \
    go build -trimpath -ldflags="-s -w" -o "/out/bin/${SERVICE}" "./${SERVICE}"; \
    case "${SERVICE}" in \
      console-api|usage) \
        go build -trimpath -ldflags="-s -w" -o /out/bin/migrate ./cmd/migrate; \
        ;; \
      esac; \
    case "${SERVICE}" in \
      ops-api) \
        go build -trimpath -ldflags="-s -w" -o /out/bin/opsctl ./cmd/opsctl; \
        ;; \
    esac; \
    mkdir -p /out/etc; \
    cp "${SERVICE}/etc/${SERVICE}.yaml" "/out/etc/${SERVICE}.yaml"

FROM alpine:3.22

RUN apk add --no-cache ca-certificates tzdata postgresql17-client \
    && addgroup -g 65532 -S nonroot \
    && adduser -u 65532 -S -G nonroot -h /app nonroot

ARG SERVICE=gateway
WORKDIR /app

COPY --from=build /out/bin/ /app/bin/
COPY --from=build /out/etc/ /app/etc/
COPY configs/ /app/configs/

# The entrypoint symlink points at the service binary (ARG-expanded here; the
# etc/<service>.yaml default relative path resolves against WORKDIR /app).
# Extra tools (migrate / opsctl) get convenience symlinks when bundled.
RUN ln -s "/app/bin/${SERVICE}" /app/entrypoint \
    && ln -s "/app/bin/${SERVICE}" "/app/${SERVICE}" \
    && if [ -x /app/bin/migrate ]; then ln -s /app/bin/migrate /app/migrate; fi \
    && if [ -x /app/bin/opsctl ]; then ln -s /app/bin/opsctl /app/opsctl; fi

USER 65532:65532

EXPOSE 8080
EXPOSE 6060

ENTRYPOINT ["/app/entrypoint"]
