# syntax=docker/dockerfile:1.7
# Build image for the Next.js console + ops BFF (docs/operations/deployment.md
# §2.1, §6.1): ghcr.io/poorcode/sass-platform/web:<short-sha>.
#
# Build context is the repository root:
#   docker build -f web/Dockerfile -t ghcr.io/poorcode/sass-platform/web:<sha> .
#
# CONSOLE_API_URL / OPS_API_URL are read by next.config.ts when `next build`
# runs (the production router's `routes-manifest.json` bakes the rewrite
# destinations), so they are build args. The defaults are same-namespace
# cluster-internal Service short names ("console-api", "ops-api"), which
# resolve identically in sass-platform-staging and sass-platform — one SHA
# image works for both environments (deployment.md §3.2, §6.1). The same
# values are set in values-<env>.yaml so Server Components read the identical
# target at runtime.
#
# Images contain no credentials: only non-sensitive in-cluster URLs are baked.

ARG NODE_VERSION=24
FROM node:${NODE_VERSION}-alpine AS deps

RUN corepack enable
WORKDIR /app

COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml ./
RUN pnpm install --frozen-lockfile

FROM node:${NODE_VERSION}-alpine AS build

ARG CONSOLE_API_URL=http://console-api:8080
ARG OPS_API_URL=http://ops-api:8080

ENV NEXT_TELEMETRY_DISABLED=1 \
    CONSOLE_API_URL=${CONSOLE_API_URL} \
    OPS_API_URL=${OPS_API_URL}

RUN corepack enable
WORKDIR /app

COPY --from=deps /app/node_modules ./node_modules
COPY web/ ./

RUN pnpm build

FROM node:${NODE_VERSION}-alpine AS runtime

RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -g 65532 -S nonroot \
    && adduser -u 65532 -S -G nonroot -h /app nonroot

ENV NODE_ENV=production \
    NEXT_TELEMETRY_DISABLED=1 \
    PORT=3000 \
    HOSTNAME=0.0.0.0

WORKDIR /app

COPY --from=build --chown=65532:65532 /app ./

USER 65532:65532

EXPOSE 3000

# next start serves the prebuilt .next output (the BFF rewrites are baked in
# routes-manifest.json); Port 3000 matches the web Service and the Higress
# routes (deployment.md §2.2).
CMD ["node_modules/.bin/next", "start", "-H", "0.0.0.0", "-p", "3000"]
