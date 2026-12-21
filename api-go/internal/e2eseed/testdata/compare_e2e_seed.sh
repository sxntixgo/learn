#!/usr/bin/env bash
# Proves the two e2e seeders are interchangeable: seeds one fresh database with
# tools/src/e2e-seed.ts and another with `learn-api e2e-seed`, dumps both data
# sections, masks the values that are legitimately different run to run, and
# fails on any remaining difference.
#
# What gets masked — and only this:
#   * uuids            every id is gen_random_uuid() on one side
#   * timestamps       now() at seed time
#   * argon2 digests   the two ports hash independently (random salt)
#   * sha256 hex       invite token_hash (random token per run) and the
#                      submission snapshot_hash (the ports serialize the
#                      snapshot JSON with different key order; each row is
#                      self-consistent, which e2eseed's own tests verify via
#                      password.Verify / hashToken against the manifest)
# Everything else — slugs, roles, visibility, block arrays, counts — must be
# byte-identical. Run from the repo root:  ./api-go/internal/e2eseed/testdata/compare_e2e_seed.sh
set -euo pipefail
cd "$(dirname "$0")/../../../.."

BASE_URL="${TEST_DATABASE_URL:?TEST_DATABASE_URL is required (scratch databases are derived from it)}"
NODE_DB=learn_test_e2ecmp_node
GO_DB=learn_test_e2ecmp_go   # both names contain "test": the seeders' guard demands it
url_for() { echo "${BASE_URL%/*}/$1"; }
BIN=api-go/bin/learn-api

[[ -x "$BIN" || -f "$BIN" ]] || { echo "build $BIN first (cd api-go && go build -tags nodynamic -o bin/learn-api ./cmd/learn-api)" >&2; exit 1; }

sql_at_base() { psql -v ON_ERROR_STOP=1 -q "$BASE_URL" -c "$1"; }

cleanup() {
  for db in "$NODE_DB" "$GO_DB"; do
    sql_at_base "drop database if exists $db" 2>/dev/null || true
  done
}
trap cleanup EXIT
cleanup

# The real e2e/.fixtures.json is written by both seeders; stash it and restore.
MANIFEST=e2e/.fixtures.json
STASH="$(mktemp -d)"
trap 'mv "$STASH/fixtures.json" "$MANIFEST" 2>/dev/null || true; cleanup' EXIT
[[ -f $MANIFEST ]] && cp "$MANIFEST" "$STASH/fixtures.json"

sql_at_base "create database $NODE_DB"
sql_at_base "create database $GO_DB"

DATABASE_URL="$(url_for "$NODE_DB")" node tools/src/migrate.ts >/dev/null
DATABASE_URL="$(url_for "$GO_DB")"   "$BIN" migrate >/dev/null

DATABASE_URL="$(url_for "$NODE_DB")" node tools/src/e2e-seed.ts >/dev/null
mv "$MANIFEST" "$STASH/node-manifest.json"
E2E_SEED_MANIFEST="$STASH/go-manifest.json" DATABASE_URL="$(url_for "$GO_DB")" \
  "$BIN" e2e-seed --fixtures e2e/fixtures.json >/dev/null

# The manifests are contract text consumed by the specs — compare them too,
# after masking the same random/hash values (key order is contractual).
mask() {
  sed -E \
    -e 's/[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}/<uuid>/g' \
    -e 's/[0-9]{4}-[0-9]{2}-[0-9]{2}[ T][0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]+)?( ?[+-][0-9:]+)?/<ts>/g' \
    -e 's/\$argon2id\$[^\x27"]*/<hash>/g' \
    -e 's/[0-9a-f]{64}/<sha>/g' \
    -e 's|/invite/[A-Za-z0-9_-]+|/invite/<token>|g' \
    -e 's|("token": ")[^"]*|\1<token>|g' \
    -e 's|^\\(un)?restrict .*|<dump-restrict-nonce>|'
}
if ! diff -u <(mask <"$STASH/node-manifest.json") <(mask <"$STASH/go-manifest.json"); then
  echo "MANIFEST DIFF (above) — masked: uuids, timestamps, argon2 digests, sha256 hex" >&2
  exit 1
fi

dump() { pg_dump --data-only --inserts --no-sync "$1"; }
if ! diff -u \
     <(dump "$(url_for "$NODE_DB")" | mask | LC_ALL=C sort) \
     <(dump "$(url_for "$GO_DB")"   | mask | LC_ALL=C sort); then
  echo "ROW DIFF (above): the two seeders disagree beyond the masked values" >&2
  exit 1
fi

echo "IDENTICAL: node and go seeds match after masking uuid/timestamp/hash values; manifests text-identical."
