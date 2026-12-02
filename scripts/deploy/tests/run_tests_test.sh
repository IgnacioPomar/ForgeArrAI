#!/usr/bin/env bash
# Tests scripts/deploy/run-tests.sh with stub go and npm commands.
# Usage: scripts/deploy/tests/run_tests_test.sh
set -uo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

mkdir -p "$TMP/repo/scripts/deploy" "$TMP/repo/web" "$TMP/stubs"
cp "$HERE/../lib.sh" "$HERE/../run-tests.sh" "$TMP/repo/scripts/deploy/"
# Each stub records its call and fails when the call equals $FAIL_ON.
for cmd in go npm; do
  cat > "$TMP/stubs/$cmd" <<'STUB'
#!/usr/bin/env bash
call="${0##*/} $*"
echo "$call" >> "$CALLS"
[[ "$call" != "${FAIL_ON:-}" ]]
STUB
  chmod +x "$TMP/stubs/$cmd"
done

fail=0
check() { # check <name> <condition-exit-status> <detail>
  if [[ "$2" -eq 0 ]]; then
    echo "ok   - $1"
  else
    echo "FAIL - $1: $3"
    fail=1
  fi
}

# run [VAR=value...]: sets status, output and calls.
run() {
  : > "$TMP/calls"
  output="$(env -u DATABASE_URL -u FORGEARRAI_DATABASE_URL PATH="$TMP/stubs:$PATH" CALLS="$TMP/calls" "$@" \
    "$TMP/repo/scripts/deploy/run-tests.sh" 2>&1)"
  status=$?
  calls="$(cat "$TMP/calls")"
}

all=$'go vet ./...\ngo test ./...\nnpm ci\nnpm run typecheck\nnpm test'
run
[[ $status -eq 0 && "$calls" == "$all" ]]
check "runs every step, with npm ci when vue is missing" $? "status $status, calls '$calls'"
[[ "$output" == *"database tests are skipped"* ]]
check "warns without DATABASE_URL" $? "got '$output'"

mkdir -p "$TMP/repo/web/node_modules/vue"
run DATABASE_URL=postgres://test
[[ $status -eq 0 && "$calls" != *"npm ci"* && "$output" != *skipped* ]]
check "skips npm ci when vue is installed and does not warn with DATABASE_URL" $? "status $status, calls '$calls'"

for step in "go vet ./..." "go test ./..." "npm run typecheck" "npm test"; do
  run FAIL_ON="$step"
  [[ $status -ne 0 && "$(tail -n 1 <<<"$calls")" == "$step" ]]
  check "fails when '$step' fails" $? "status $status, calls '$calls'"
done

run DATABASE_URL=postgres://same FORGEARRAI_DATABASE_URL=postgres://same
[[ $status -ne 0 && -z "$calls" ]]
check "aborts when DATABASE_URL equals FORGEARRAI_DATABASE_URL" $? "status $status, calls '$calls'"

run DATABASE_URL= FORGEARRAI_DATABASE_URL=
[[ $status -eq 0 ]]
check "two empty database URLs do not abort" $? "status $status, output '$output'"

exit "$fail"
