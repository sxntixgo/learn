#!/bin/sh
# Run the Go binary, building it first if the cache says it is stale.
#
# Every repo-level dev command (migrate, seed, backup, restore, validate,
# import, scaffold, e2e:seed) goes through here so `npm run <name>` keeps
# working after the Node implementations were deleted. `go build` is cached:
# when nothing changed it only re-links at worst, so no staleness check here.
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
# Build inside api-go, but stay in the caller's directory for the command
# itself: `npm run import -- content/foo` passes a path relative to the repo.
(cd "$root/api-go" && go build -tags nodynamic -o bin/learn-api ./cmd/learn-api)
exec "$root/api-go/bin/learn-api" "$@"
