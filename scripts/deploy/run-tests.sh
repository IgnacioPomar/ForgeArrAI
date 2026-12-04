#!/usr/bin/env bash
# Runs the backend and frontend test suites.
#
# Usage: scripts/deploy/run-tests.sh [--require-db]
#
# Needs go and npm on this machine. When web/node_modules has no vue, it runs
# npm ci first.
#
# Variables: DATABASE_URL enables the database tests (without it they are
# skipped with a warning); it must not be the database of the running platform
# (FORGEARRAI_DATABASE_URL), and the script refuses if it is.
#
# --require-db (deploy.sh always passes it in prod): the database tests must
# really run. It fails when
#   - DATABASE_URL is not set;
#   - it is the same as FORGEARRAI_DATABASE_URL;
#   - its host is DEPLOY_HOST (the VM that is going to be deployed to);
#   - the output of go test -v ./... has "DATABASE_URL not set", which is what
#     the skipped database tests print.
set -euo pipefail

# shellcheck source=scripts/deploy/lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
ROOT="$(root)"

require_db=""
for arg in "$@"; do
  case "$arg" in
    --require-db) require_db=1 ;;
    *) die "unknown argument: $arg" ;;
  esac
done

# db_host <url>: prints the host of a postgres URL (postgres://user:pass@host:port/db?...)
# or of a key=value connection string (host=... port=...), in lower case.
db_host() {
  local url="$1" host=""
  if [[ "$url" =~ ^[A-Za-z][A-Za-z0-9+.-]*:// ]]; then
    local rest="${url#*://}"
    local authority="${rest%%[/?#]*}"
    authority="${authority##*@}"
    if [[ "$authority" == \[* ]]; then
      host="${authority#\[}"
      host="${host%%\]*}"
    else
      host="${authority%%:*}"
    fi
    # A host given as a parameter wins, as in libpq.
    if [[ "$rest" =~ [?\&]host=([^\&#]*) ]]; then
      host="${BASH_REMATCH[1]}"
    fi
  elif [[ "$url" =~ (^|[[:space:]])host[[:space:]]*=[[:space:]]*\'?([^[:space:]\']+) ]]; then
    host="${BASH_REMATCH[2]}"
  fi
  printf '%s\n' "${host,,}"
}

if [[ -n "${DATABASE_URL:-}" && "$DATABASE_URL" == "${FORGEARRAI_DATABASE_URL:-}" ]]; then
  die "DATABASE_URL is the same as FORGEARRAI_DATABASE_URL; the tests need a separate database"
fi
if [[ -z "${DATABASE_URL:-}" ]]; then
  [[ -z "$require_db" ]] || die "--require-db: DATABASE_URL is not set; the database tests must run"
  log "WARNING: DATABASE_URL is not set; the database tests are skipped"
fi
if [[ -n "$require_db" && -n "${DEPLOY_HOST:-}" ]]; then
  if [[ "$(db_host "$DATABASE_URL")" == "${DEPLOY_HOST,,}" ]]; then
    die "--require-db: DATABASE_URL points to DEPLOY_HOST ($DEPLOY_HOST); the tests must not use the database of the VM"
  fi
fi

cd "$ROOT"
log "go vet"
go vet ./...
log "go test"
if [[ -n "$require_db" ]]; then
  gotest_out="$(mktemp)"
  trap 'rm -f "$gotest_out"' EXIT
  go test -v ./... 2>&1 | tee "$gotest_out"
  if grep -qF "DATABASE_URL not set" "$gotest_out"; then
    die "--require-db: some database tests were skipped (DATABASE_URL not set)"
  fi
else
  go test ./...
fi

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
