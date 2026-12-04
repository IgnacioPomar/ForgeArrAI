#!/usr/bin/env bash
# Builds the deployment package dist/forgearrai-<version>.tar.gz. It runs no
# tests (see run-tests.sh).
#
# Usage: [GOARCH=amd64] scripts/deploy/build-package.sh
#
# Variables: GOARCH (default amd64; linux is always the target). It applies to
# the server: the runner in the package (bin/runner-linux-amd64, with its
# .sha256) is always linux/amd64.
# Needs go and npm on this machine. When web/node_modules has no vue, it runs
# npm ci first. Removes web/dist and dist/stage before building.
#
# The path of the package, relative to the repository root, is the last line of
# stdout; everything else goes to stderr.
set -euo pipefail

# shellcheck source=scripts/deploy/lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
ROOT="$(root)"
cd "$ROOT"

arch="${GOARCH:-amd64}"
# Computed before the build writes anything into the tree.
ver="$(scripts/deploy/version.sh)"
commit=nogit
[[ "$ver" == *+nogit ]] || commit="$(git rev-parse HEAD)"
name="forgearrai-$ver"
stage="dist/stage/$name"
package="dist/$name.tar.gz"

log "building $name (linux/$arch)"
rm -rf dist/stage
mkdir -p "$stage/bin" "$stage/web" "$stage/doc" "$stage/scripts"

log "go build"
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" \
  go build -trimpath -ldflags "-s -w -X main.version=$ver" -o "$stage/bin/server" ./cmd/server

# The server offers this binary to the runners, which are amd64 whatever the VM is.
log "go build runner (linux/amd64)"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
  go build -trimpath -ldflags "-s -w -X main.version=$ver" -o "$stage/bin/runner-linux-amd64" ./cmd/runner
(cd "$stage/bin" && sha256sum runner-linux-amd64 > runner-linux-amd64.sha256)

log "web build"
# A previous build must not pass for the output of this one.
rm -rf web/dist
(
  cd web
  if [[ ! -d node_modules/vue ]]; then
    npm ci
  fi
  npx --no-install vite build
) >&2

[[ -f "$stage/bin/server" ]] || die "the build did not produce bin/server"
[[ -f "$stage/bin/runner-linux-amd64" ]] || die "the build did not produce bin/runner-linux-amd64"
[[ -f web/dist/index.html ]] || die "the build did not produce web/dist/index.html"
cp -R web/dist "$stage/web/dist"

cp scripts/deploy/remote/env.template scripts/deploy/remote/forgearrai.service "$stage/"
cp doc/despliegue.md "$stage/doc/"
# The tools of the manual way back, and the backup that install.sh --backup runs.
cp scripts/deploy/remote/restore-db.sh scripts/deploy/remote/backup-db.sh scripts/deploy/remote/db-lib.sh "$stage/scripts/"

cat > "$stage/VERSION.txt" <<VERSION
version: $ver
commit: $commit
built: $(date -u +%Y-%m-%dT%H:%M:%SZ)
VERSION

log "packaging"
# Written aside and renamed, so a failed run leaves no truncated package.
tar -C dist/stage --owner=0 --group=0 --numeric-owner --mode='u=rwX,go=rX' -czf "dist/stage/$name.tar.gz" "$name"
mv "dist/stage/$name.tar.gz" "$package"

echo "$package"
