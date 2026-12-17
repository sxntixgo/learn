# Multi-stage build for the Go API (api-go). Build context is the REPO ROOT,
# like every other docker/*.Dockerfile here:
#   docker build -f docker/api-go.Dockerfile .
#
# The Fastify image (api.Dockerfile) carries node_modules, a repo tree and git
# because its code reads schemas/ from disk and shells out to clone. None of
# that applies here: the Go binary is static, and db/migrations are EMBEDDED in
# it (internal/migrate's go:embed copy), so the runtime stage has no reason to
# contain a single other file — hence distroless instead of a node base.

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

# static-debian12:nonroot — a filesystem with the CA certificates and nothing
# else, running as UID 65532. ENTRYPOINT is exec form; `learn-api <verb>` still
# works because compose (or docker run) appends its command to the entrypoint,
# e.g. `docker compose run api-go migrate`.
FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=builder /out/learn-api /learn-api

EXPOSE 3001

ENTRYPOINT ["/learn-api"]

# Same timings as api.Dockerfile so both flavours present one behaviour to
# `docker ps`; the probe is the compiled-in subcommand (see internal/healthcheck),
# which replaces curl — distroless has no shell and no curl, and the node image's
# comment on why an inline probe was a mistake applies doubly here.
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD ["/learn-api", "healthcheck"]
