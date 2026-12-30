# Multi-stage build for the Go API (api-go). Build context is the REPO ROOT,
# like every other docker/*.Dockerfile here:
#   docker build -f docker/api-go.Dockerfile .
#
# The Fastify image this replaced carried node_modules, a repo tree and git,
# because its code read schemas/ from disk and shelled out to clone. Only the
# git part applies here too — internal/content/clone.go spawns git at runtime
# for admin imports (the final stage spells out why). Everything else: the
# binary is static and the migrations are EMBEDDED in it (internal/migrate's
# go:embed copy), so no other file of ours belongs in this image.

# The SPA (spa/, docs/plans/2026-12-18-web-spa-plan.md): built here, served by
# the binary from /web (LEARN_WEB_DIR) on the API's own origin. Dev
# dependencies are needed (vite, typescript: `npm run build` type-checks).
FROM node:22-slim AS web
WORKDIR /src
COPY package.json package-lock.json ./
COPY spa/package.json spa/
RUN npm ci --workspace=spa
COPY spa/ ./spa/
RUN npm run build --workspace=spa

FROM golang:1.27 AS builder

WORKDIR /src

# Module files first, source second: editing a .go file must not invalidate the
# dependency-download layer. The module lives in api-go/, so it is flattened to
# the workdir root — nothing in the build cares where go.mod sits.
COPY api-go/go.mod api-go/go.sum ./
RUN go mod download

COPY api-go/ ./

# CGO off: pgx is pure-Go, so this cross-compiles cleanly and produces a binary
# with no glibc dependency to satisfy later. tzdata is imported in main.go, not
# read from /usr/share/zoneinfo, so the final image needs no timezone files.
RUN CGO_ENABLED=0 GOOS=linux go build -tags nodynamic -trimpath -ldflags "-s -w" \
      -o /out/learn-api ./cmd/learn-api

# Alpine, not distroless: internal/content/clone.go SPAWNS `git` at runtime
# for admin imports, so this stage must be able to install it — alpine's git also
# pulls the openssh-client that ssh:// remotes need. The binary itself is static
# and the migrations are EMBEDDED in it (internal/migrate's go:embed copy), so
# this stage still carries no other file of ours.
# `apk upgrade` because the published base can lag Alpine's security fixes for weeks.
FROM alpine:3.25

RUN apk upgrade --no-cache && apk add --no-cache git ca-certificates

# Same numeric uid/gid the distroless :nonroot image ran as, so anything that
# was chowned for volumes still matches — and the import pipeline only ever
# writes to its own mkdtemp directory anyway (design §4: nothing left on disk).
COPY --from=builder /out/learn-api /learn-api
COPY --from=web /src/spa/dist /web
ENV LEARN_WEB_DIR=/web

EXPOSE 3001

USER 65532:65532

ENTRYPOINT ["/learn-api"]

# Timings match what the Fastify image used, so both flavours present one
# behaviour to `docker ps`; the probe is the compiled-in subcommand (see
# internal/healthcheck), which replaces curl — this image installs no curl, and
# the old node image's comment on why an inline probe was a mistake applies
# doubly here.
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD ["/learn-api", "healthcheck"]
