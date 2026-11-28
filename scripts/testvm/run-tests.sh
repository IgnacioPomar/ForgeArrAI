#!/usr/bin/env bash
# Runs the backend and frontend test suites.
#
# Usage: scripts/testvm/run-tests.sh
#
# DATABASE_URL enables the database tests; it must not be the database of the
# running platform (FORGEARRAI_DATABASE_URL).
set -euo pipefail

# shellcheck source=scripts/testvm/lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
ROOT="$(root)"

if [[ -n "${DATABASE_URL:-}" && "$DATABASE_URL" == "${FORGEARRAI_DATABASE_URL:-}" ]]; then
  die "DATABASE_URL is the same as FORGEARRAI_DATABASE_URL; the tests need a separate database"
fi
if [[ -z "${DATABASE_URL:-}" ]]; then
  log "WARNING: DATABASE_URL is not set; the database tests are skipped"
fi

cd "$ROOT"
log "go vet"
go vet ./...
log "go test"
go test ./...

cd "$ROOT/web"
if [[ ! -d node_modules/vue ]]; then
  log "npm ci"
  npm ci
fi
log "web typecheck"
npm run typecheck
log "web tests"
npm test

log "all tests passed"
