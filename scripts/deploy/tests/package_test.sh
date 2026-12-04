#!/usr/bin/env bash
# Runs scripts/deploy/build-package.sh and checks the package it produces.
# Usage: [GOARCH=amd64] scripts/deploy/tests/package_test.sh
set -uo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
ROOT="$(cd "$HERE/../../.." && pwd -P)"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

fail=0
check() { # check <name> <condition-exit-status> <detail>
  if [[ "$2" -eq 0 ]]; then
    echo "ok   - $1"
  else
    echo "FAIL - $1: $3"
    fail=1
  fi
}

# A restrictive umask must not leak into the modes of the package.
if ! out="$(umask 077 && "$ROOT/scripts/deploy/build-package.sh")"; then
  echo "FAIL - build-package.sh exits with 0"
  exit 1
fi
package="$(tail -n 1 <<<"$out")"
[[ "$package" =~ ^dist/forgearrai-[^/]+\.tar\.gz$ && -f "$ROOT/$package" ]]
check "last line is the path of the package" $? "got '$package'"

name="$(basename "$package" .tar.gz)"
ver="${name#forgearrai-}"
listing="$(tar -tzf "$ROOT/$package")"

for file in bin/server bin/runner-linux-amd64 bin/runner-linux-amd64.sha256 web/dist/index.html env.template forgearrai.service VERSION.txt doc/despliegue.md \
  scripts/restore-db.sh scripts/backup-db.sh scripts/db-lib.sh; do
  grep -qxF "$name/$file" <<<"$listing"
  check "package contains $file" $? "missing $name/$file"
done

outside="$(awk -v prefix="$name/" 'index($0, prefix) != 1' <<<"$listing")"
[[ -z "$outside" ]]
check "everything is under $name/" $? "got '$outside'"

# Directories, the binaries and the scripts are 755, every other file 644.
wrong="$(tar -tvzf "$ROOT/$package" | awk -v server="$name/bin/server" -v runner="$name/bin/runner-linux-amd64" '
  { want = ($NF ~ /\/$/) ? "drwxr-xr-x" : ($NF == server || $NF == runner ||$NF ~ /\/scripts\/[a-z-]+\.sh$/) ? "-rwxr-xr-x" : "-rw-r--r--" }
  $1 != want')"
[[ -z "$wrong" ]]
check "modes do not depend on the umask of the build" $? "got '$wrong'"

tar -xzf "$ROOT/$package" -C "$TMP"
bin="$TMP/$name/bin/server"
arch="${GOARCH:-amd64}"
[[ -x "$bin" && "$(head -c 4 "$bin" | tail -c 3)" == "ELF" ]]
check "bin/server is an executable ELF" $? "not an executable ELF"
info="$(go version -m "$bin")"
for setting in CGO_ENABLED=0 GOOS=linux "GOARCH=$arch"; do
  grep -qE "[[:space:]]$setting\$" <<<"$info"
  check "bin/server is built with $setting" $? "not in go version -m"
done
if command -v readelf >/dev/null 2>&1; then
  headers="$(readelf -lW "$bin")"
  ! grep -qE 'INTERP|DYNAMIC' <<<"$headers"
  check "bin/server is statically linked" $? "it has an INTERP or DYNAMIC segment"
else
  echo "skip - static linking (readelf not found)"
fi

grep -qxF "version: $ver" "$TMP/$name/VERSION.txt"
check "VERSION.txt has the version" $? "$(cat "$TMP/$name/VERSION.txt")"
commit=nogit
if [[ "$(git -C "$ROOT" rev-parse --show-toplevel 2>/dev/null)" == "$ROOT" ]]; then
  commit="$(git -C "$ROOT" rev-parse HEAD)"
fi
grep -qxF "commit: $commit" "$TMP/$name/VERSION.txt"
check "VERSION.txt has the full commit" $? "$(cat "$TMP/$name/VERSION.txt")"
grep -qE '^built: [0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9:]{8}Z$' "$TMP/$name/VERSION.txt"
check "VERSION.txt has the UTC date" $? "$(cat "$TMP/$name/VERSION.txt")"

# The binary can only be run on a host of its own architecture.
if [[ "$(go env GOHOSTOS)/$(go env GOHOSTARCH)" == "linux/$arch" ]]; then
  reported="$("$bin" -version)"
  [[ "$reported" == "$ver" ]]
  check "bin/server -version reports the package version" $? "got '$reported', want '$ver'"
else
  echo "skip - bin/server -version (the host cannot run linux/$arch)"
fi

# The runner is linux/amd64 whatever the architecture of the server.
runner="$TMP/$name/bin/runner-linux-amd64"
[[ -x "$runner" && "$(head -c 4 "$runner" | tail -c 3)" == "ELF" ]]
check "bin/runner-linux-amd64 is an executable ELF" $? "not an executable ELF"
info="$(go version -m "$runner")"
for setting in CGO_ENABLED=0 GOOS=linux GOARCH=amd64; do
  grep -qE "[[:space:]]$setting\$" <<<"$info"
  check "bin/runner-linux-amd64 is built with $setting" $? "not in go version -m"
done
grep -qE '[[:space:]]path[[:space:]]+dor/cmd/runner$' <<<"$info"
check "bin/runner-linux-amd64 is cmd/runner" $? "got '$info'"
(cd "$TMP/$name/bin" && sha256sum --status --strict -c runner-linux-amd64.sha256)
check "bin/runner-linux-amd64.sha256 matches the runner" $? "$(cat "$TMP/$name/bin/runner-linux-amd64.sha256")"
if [[ "$(go env GOHOSTOS)/$(go env GOHOSTARCH)" == linux/amd64 ]]; then
  packaged="$(sed -n 's/^version: //p' "$TMP/$name/VERSION.txt")"
  reported="$("$runner" version)"
  [[ "$reported" == "$packaged" ]]
  check "runner version is the version of VERSION.txt" $? "got '$reported', want '$packaged'"
else
  echo "skip - runner version (the host cannot run linux/amd64)"
fi

git -C "$ROOT" check-ignore -q dist/x
check "dist/ is ignored by git" $? "dist/ is not in .gitignore"

exit "$fail"
