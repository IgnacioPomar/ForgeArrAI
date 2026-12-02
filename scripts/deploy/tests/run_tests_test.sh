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
[[ "$call" != "go test -v ./..." || -z "${GO_OUT:-}" ]] || echo "$GO_OUT"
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

SCRIPT_ARGS=()
# run [VAR=value...]: sets status, output and calls.
run() {
  : > "$TMP/calls"
  output="$(env -u DATABASE_URL -u FORGEARRAI_DATABASE_URL PATH="$TMP/stubs:$PATH" CALLS="$TMP/calls" "$@" \
    "$TMP/repo/scripts/deploy/run-tests.sh" ${SCRIPT_ARGS[@]+"${SCRIPT_ARGS[@]}"} 2>&1)"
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

# --require-db.
SCRIPT_ARGS=(--require-db)
req_calls=$'go vet ./...\ngo test -v ./...\nnpm run typecheck\nnpm test'
run DATABASE_URL=postgres://u:p@db.local:5432/t DEPLOY_HOST=vm.example.test
[[ $status -eq 0 && "$calls" == "$req_calls" && "$output" != *skipped* ]]
check "--require-db runs go test -v and passes with a database that is not the VM's" $? "status $status, calls '$calls'"
run DEPLOY_HOST=vm.example.test
[[ $status -ne 0 && -z "$calls" && "$output" == *"DATABASE_URL is not set"* ]]
check "--require-db fails without DATABASE_URL, before any test" $? "status $status, calls '$calls'"
run DATABASE_URL= DEPLOY_HOST=vm.example.test
[[ $status -ne 0 && -z "$calls" ]]
check "--require-db fails with an empty DATABASE_URL" $? "status $status, calls '$calls'"
run DATABASE_URL=postgres://same FORGEARRAI_DATABASE_URL=postgres://same
[[ $status -ne 0 && -z "$calls" ]]
check "--require-db fails when DATABASE_URL is FORGEARRAI_DATABASE_URL" $? "status $status, calls '$calls'"
for url in 'postgres://u:p@vm.example.test:5432/db' 'postgresql://u@VM.example.test/db?sslmode=disable' \
  'postgres://u:p@[::1]/db?host=vm.example.test' 'host=vm.example.test port=5432 dbname=x' "host='vm.example.test' dbname=x"; do
  run DATABASE_URL="$url" DEPLOY_HOST=vm.example.test
  [[ $status -ne 0 && -z "$calls" && "$output" == *"points to DEPLOY_HOST"* ]]
  check "--require-db fails when the host of '$url' is DEPLOY_HOST" $? "status $status, calls '$calls', $output"
done
run DATABASE_URL='postgres://vm.example.test:p@other.example.test/db' DEPLOY_HOST=vm.example.test
[[ $status -eq 0 ]]
check "--require-db compares the host only, not the user or the password" $? "status $status, $output"
run DATABASE_URL=postgres://u@db/t DEPLOY_HOST=vm.example.test GO_OUT='--- SKIP: TestX
    x_test.go:22: DATABASE_URL not set'
[[ $status -ne 0 && "$output" == *"database tests were skipped"* && "$calls" != *npm* ]]
check "--require-db fails when a database test was skipped, before the web tests" $? "status $status, calls '$calls'"
run DATABASE_URL=postgres://u@db/t DEPLOY_HOST=vm.example.test FAIL_ON='go test -v ./...'
[[ $status -ne 0 && "$calls" != *npm* ]]
check "--require-db fails when go test fails" $? "status $status, calls '$calls'"
SCRIPT_ARGS=(--nope)
run
[[ $status -ne 0 && -z "$calls" ]]
check "an unknown argument fails" $? "status $status"
SCRIPT_ARGS=()
run DATABASE_URL=postgres://u@db/t GO_OUT='DATABASE_URL not set'
[[ $status -eq 0 ]]
check "without --require-db a skipped database test is only a warning" $? "status $status"

exit "$fail"
