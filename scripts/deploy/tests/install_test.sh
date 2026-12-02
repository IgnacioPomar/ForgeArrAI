#!/usr/bin/env bash
# Tests scripts/deploy/remote/install.sh in temporary roots, with stubs of id,
# systemctl, journalctl and curl on the PATH. It needs neither root nor systemd.
# Usage: scripts/deploy/tests/install_test.sh
set -uo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
SCRIPT="$HERE/../remote/install.sh"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

fail=0
check() { # check <name> <condition-exit-status> [detail]
  if [[ "$2" -eq 0 ]]; then
    echo "ok   - $1"
  else
    echo "FAIL - $1: ${3:-}"
    fail=1
  fi
}

STUBS="$TMP/stubs"
mkdir -p "$STUBS"
REAL_MV="$(command -v mv)"

cat > "$STUBS/id" <<'STUB'
#!/usr/bin/env bash
echo "${STUB_UID:-0}"
STUB
# Every call is logged with the target current has at that moment.
cat > "$STUBS/systemctl" <<'STUB'
#!/usr/bin/env bash
echo "systemctl $* [current=$(readlink "$STUB_ROOT/current")]" >> "$STUB_STATE/calls"
count() { # count <name>: how many times it has been asked, this one included
  local n
  n=$(($(cat "$STUB_STATE/$1" 2>/dev/null || echo 0) + 1))
  echo "$n" > "$STUB_STATE/$1"
  echo "$n"
}
case "$1" in
  cat) [[ -z "${STUB_NO_UNIT:-}" ]] ;;
  stop) echo inactive > "$STUB_STATE/active" ;;
  start | restart) echo "${STUB_START_STATE:-active}" > "$STUB_STATE/active" ;;
  reset-failed) ;;
  show)
    case "$3" in
      ActiveState)
        if [[ -n "${STUB_DOWN_AFTER:-}" ]] && (($(count states) > STUB_DOWN_AFTER)); then
          echo activating
        else
          cat "$STUB_STATE/active"
        fi
        ;;
      MainPID)
        if [[ -n "${STUB_PID_CHANGE_AFTER:-}" ]] && (($(count pids) > STUB_PID_CHANGE_AFTER)); then
          echo 200
        else
          echo 100
        fi
        ;;
    esac
    ;;
  *) exit 1 ;;
esac
STUB
cat > "$STUBS/journalctl" <<'STUB'
#!/usr/bin/env bash
echo "journalctl $*" >> "$STUB_STATE/calls"
echo "stub journal line"
STUB
cat > "$STUBS/curl" <<'STUB'
#!/usr/bin/env bash
out=""
args=("$@")
for ((i = 0; i < $#; i++)); do
  [[ "${args[i]}" != -o ]] || out="${args[i + 1]}"
done
echo "curl ${args[$# - 1]}" >> "$STUB_STATE/calls"
echo "${STUB_BODY-ok}" > "$out"
printf '%s' "${STUB_CODE:-200}"
STUB
cat > "$STUBS/mv" <<STUB
#!/usr/bin/env bash
[[ -z "\${STUB_STATE:-}" ]] || echo "mv \$*" >> "\$STUB_STATE/calls"
exec "$REAL_MV" "\$@"
STUB
cat > "$STUBS/sudo" <<'STUB'
#!/usr/bin/env bash
exec "$@"
STUB
chmod +x "$STUBS"/*

SECRETS=(db-s3cret api-s3cret read-s3cret runner-s3cret)

# new_root <name>: sets ROOT and STATE to a prepared deployment root.
new_root() {
  ROOT="$TMP/$1/root"
  STATE="$TMP/$1/state"
  mkdir -p "$ROOT/releases" "$ROOT/shared" "$STATE"
  # The command substitution must reach the file as text: it is never run.
  cat > "$ROOT/shared/.env" <<ENV
# SERVER_API_PORT=1111
DATABASE_URL=postgres://forge:db-s3cret@localhost/forge
SERVER_API_PORT="28555"
FORGE_API_TOKEN=api-s3cret
FORGE_API_READ_TOKEN=read-s3cret
FORGE_RUNNER_TOKEN=runner-s3cret
EVIL=\$(touch $STATE/sourced)
ENV
}

# make_package <version> [version the binary reports] [marker]: sets PACKAGE.
make_package() {
  local ver="$1" reported="${2:-$1}" dir
  dir="$(mktemp -d "$TMP/pkg.XXXXXX")"
  local top="$dir/forgearrai-$ver"
  mkdir -p "$top/bin" "$top/web/dist"
  printf '#!/bin/sh\n[ "$1" = --version ] && echo "%s"\n' "$reported" > "$top/bin/server"
  chmod +x "$top/bin/server"
  echo '<html></html>' > "$top/web/dist/index.html"
  printf 'version: %s\ncommit: nogit\n' "$ver" > "$top/VERSION.txt"
  [[ -z "${3:-}" ]] || touch "$top/$3"
  PACKAGE="$dir/forgearrai-$ver.tar.gz"
  tar -C "$dir" -czf "$PACKAGE" "forgearrai-$ver"
}

# run_install [VAR=value...] [-- extra arguments]: sets OUT, STATUS and ELAPSED.
# The calls log and the stub counters start empty.
run_install() {
  local vars=() extra=(--timeout 2 --interval 1 --stability 2)
  while [[ $# -gt 0 && "$1" != -- ]]; do
    vars+=("$1")
    shift
  done
  if [[ $# -gt 0 ]]; then
    shift
    extra=("$@")
  fi
  rm -f "$STATE/calls" "$STATE/pids" "$STATE/states"
  touch "$STATE/calls"
  local start=$SECONDS
  # A restrictive umask must not leak into the installed release.
  OUT="$(umask 077 && env PATH="$STUBS:$PATH" STUB_ROOT="$ROOT" STUB_STATE="$STATE" "${vars[@]}" \
    "$SCRIPT" "$PACKAGE" --root "$ROOT" "${extra[@]}" 2>&1)"
  STATUS=$?
  ELAPSED=$((SECONDS - start))
}

called() { grep -qF -- "$1" "$STATE/calls"; }
printed() { grep -qF -- "$1" <<<"$OUT"; }
no_leftovers() {
  [[ -z "$(find "$ROOT/releases" -maxdepth 1 -name '.staging.*')" && ! -e "$ROOT/current.tmp" && ! -L "$ROOT/current.tmp" ]]
}
no_secrets() {
  local secret
  for secret in "${SECRETS[@]}"; do
    ! printed "$secret" || return 1
  done
}

V1=0.1.20260101+aaaaaaaa
V2=0.1.20260202+bbbbbbbb
ROLLBACK_PREFIX='sudo ln -sfn'

# Success: first install, upgrade and reinstall of the same version.
new_root success
make_package "$V1"
run_install
check "first install exits with 0" "$STATUS" "$OUT"
[[ -L "$ROOT/current" && "$(readlink "$ROOT/current")" == "releases/$V1" && -x "$ROOT/current/bin/server" ]]
check "current points to the new release" $? "$(ls -l "$ROOT")"
modes="$(stat -c %a "$ROOT/releases/$V1" "$ROOT/releases/$V1/bin/server" "$ROOT/releases/$V1/VERSION.txt" | xargs)"
[[ "$modes" == "755 755 644" ]]
check "the release is readable whatever the umask" $? "got '$modes'"
called "curl http://127.0.0.1:28555/healthz"
check "health URL uses the port of shared/.env" $? "$(cat "$STATE/calls")"
[[ ! -e "$STATE/sourced" ]]
check "shared/.env is parsed, not sourced" $?
order="$(grep -oE '^(systemctl (stop|reset-failed|start)|mv -T [^ ]+current\.tmp)' "$STATE/calls" | sed "s#$ROOT/##" | paste -sd,)"
[[ "$order" == "systemctl stop,mv -T current.tmp,systemctl reset-failed,systemctl start" ]]
check "stop, atomic switch with mv -T, reset-failed, start" $? "got '$order'"
called "systemctl start forgearrai [current=releases/$V1]"
check "the service starts on the new release" $? "$(cat "$STATE/calls")"
((ELAPSED >= 2))
check "success waits for the stability window" $? "took ${ELAPSED}s"
no_leftovers
check "success leaves no staging directory or temporary link" $?
no_secrets
check "success prints no secrets" $? "$OUT"

make_package "$V2" "$V2" first-copy
run_install
check "upgrade exits with 0" "$STATUS" "$OUT"
[[ "$(readlink "$ROOT/current")" == "releases/$V2" && -d "$ROOT/releases/$V1" ]]
check "upgrade switches current and keeps the old release" $?
called "systemctl stop forgearrai [current=releases/$V1]"
check "the old release is current while the service stops" $? "$(cat "$STATE/calls")"

make_package "$V2" "$V2" second-copy
run_install
check "reinstalling the same version exits with 0" "$STATUS" "$OUT"
[[ -f "$ROOT/releases/$V2/second-copy" && ! -e "$ROOT/releases/$V2/first-copy" && ! -e "$ROOT/releases/$V2/forgearrai-$V2" ]]
check "reinstalling the same version replaces it" $? "$(ls "$ROOT/releases/$V2")"
no_leftovers
check "reinstall leaves no staging directory" $?

run_install STUB_CODE=503
[[ "$STATUS" -eq 1 ]] && ! printed "$ROLLBACK_PREFIX" && printed "its files have been replaced"
check "a failed reinstall offers no rollback to itself" $? "$OUT"

# Health failures.
new_root health
make_package "$V1"
run_install STUB_CODE=503
[[ "$STATUS" -eq 1 ]]
check "failed health without a previous version exits with 1" $? "status $STATUS: $OUT"
! printed "$ROLLBACK_PREFIX" && printed "there is no previous version"
check "no rollback command without a previous version" $? "$OUT"

# V1 is now current, and becomes the previous version.
make_package "$V2"
run_install STUB_CODE=503
[[ "$STATUS" -eq 1 ]] && printed "did not answer 200 'ok' within 2s (last HTTP status 503)"
check "HTTP 503 fails after the timeout with its reason" $? "status $STATUS: $OUT"
called "journalctl -u forgearrai -n 50 --no-pager" && printed "stub journal line"
check "failure prints the last 50 log lines" $? "$OUT"
printed "does not undo the database migrations"
check "failure warns about migrations" $? "$OUT"
[[ "$(readlink "$ROOT/current")" == "releases/$V2" ]] && ! called "systemctl restart"
check "there is no automatic rollback" $?
no_secrets
check "failure prints no secrets" $? "$OUT"
no_leftovers
check "failure leaves no staging directory" $?
rollback="$(grep -F "$ROLLBACK_PREFIX" <<<"$OUT")"
env PATH="$STUBS:$PATH" STUB_ROOT="$ROOT" STUB_STATE="$STATE" bash -c "$rollback"
rc=$?
[[ "$rc" -eq 0 && -L "$ROOT/current" && "$(readlink "$ROOT/current")" == "releases/$V1" ]] \
  && called "systemctl reset-failed forgearrai" && called "systemctl restart forgearrai [current=releases/$V1]"
check "the printed command rolls back to the previous version" $? "rc=$rc command: $rollback"

new_root body
make_package "$V1"
run_install STUB_BODY=starting
[[ "$STATUS" -eq 1 ]] && printed "did not answer 200 'ok'"
check "HTTP 200 with another body fails" $? "status $STATUS: $OUT"

new_root url
make_package "$V1"
run_install -- --health-url http://example.invalid/healthz --timeout 2 --interval 1 --stability 0
[[ "$STATUS" -eq 0 ]] && called "curl http://example.invalid/healthz"
check "--health-url overrides the default" $? "status $STATUS: $OUT"

new_root failed
make_package "$V1"
run_install STUB_START_STATE=failed STUB_CODE=000 -- --timeout 60 --interval 1 --stability 2
[[ "$STATUS" -eq 1 ]] && printed "entered the failed state"
check "a failed service aborts the deployment" $? "status $STATUS: $OUT"
((ELAPSED < 15))
check "a failed service does not wait for the timeout" $? "took ${ELAPSED}s"

# Stability failures.
new_root restart
make_package "$V1"
run_install STUB_PID_CHANGE_AFTER=2
[[ "$STATUS" -eq 1 ]] && printed "MainPID changed from 100 to '200'"
check "a PID change during stability fails" $? "status $STATUS: $OUT"
called "journalctl -u forgearrai -n 50 --no-pager"
check "a PID change prints the logs" $?

new_root down
make_package "$V1"
run_install STUB_DOWN_AFTER=2
[[ "$STATUS" -eq 1 ]] && printed "is not active (state 'activating')"
check "leaving the active state during stability fails" $? "status $STATUS: $OUT"

# Preflight and package validation: nothing is stopped or changed.
# untouched <name> <expected message>
untouched() {
  [[ "$STATUS" -ne 0 ]] && printed "$2" && ! called "systemctl stop" && ! called "systemctl start" \
    && [[ "$(readlink "$ROOT/current")" == "releases/$V1" ]] && no_leftovers
  check "$1 fails before stopping anything" $? "status $STATUS: $OUT"
}

new_root preflight
make_package "$V1"
run_install -- --timeout 2 --interval 1 --stability 0
check "preflight root is prepared" "$STATUS" "$OUT"
make_package "$V2"

mv "$ROOT/shared/.env" "$ROOT/shared/env.off"
run_install
untouched "a missing shared/.env" "missing $ROOT/shared/.env"
mv "$ROOT/shared/env.off" "$ROOT/shared/.env"

run_install STUB_NO_UNIT=1
untouched "a missing service" "service forgearrai is not installed"

run_install STUB_UID=1000
untouched "a non-root user" "must run as root"

cp "$ROOT/shared/.env" "$TMP/env.good"
echo 'SERVER_API_PORT=nope' >> "$ROOT/shared/.env"
run_install
untouched "an invalid port" "invalid SERVER_API_PORT"
cp "$TMP/env.good" "$ROOT/shared/.env"

good="$PACKAGE"
PACKAGE="$TMP/absent.tar.gz"
run_install
untouched "a missing package" "package not found"

PACKAGE="$TMP/corrupt.tar.gz"
echo garbage > "$PACKAGE"
run_install
untouched "a corrupt package" "cannot unpack"

make_package "$V2" 0.1.20260303+cccccccc
run_install
untouched "a binary of another version" "VERSION.txt says '$V2'"

PACKAGE="$good"
run_install -- --interval 0
untouched "a zero interval" "--interval must be a positive number"

# The files installed next to the releases.
unit="$HERE/../remote/forgearrai.service"
for line in User=forgearrai 'EnvironmentFile=@ROOT@/shared/.env' \
  'ExecStart=@ROOT@/current/bin/server --web-dir @ROOT@/current/web/dist' \
  'WorkingDirectory=@ROOT@/current' Restart=on-failure RestartSec=5 \
  'Wants=postgresql.service' NoNewPrivileges=true ProtectSystem=strict; do
  grep -qxF "$line" "$unit"
  check "unit has $line" $?
done
grep -qE '^After=.*postgresql\.service' "$unit"
check "unit starts after postgresql" $?

template="$HERE/../remote/env.template"
for line in FORGEARRAI_DB_SCHEMA=forgearrai SERVER_API_PORT=28100 \
  DATABASE_URL=@DATABASE_URL@ FORGE_API_TOKEN=@FORGE_API_TOKEN@ \
  FORGE_API_READ_TOKEN=@FORGE_API_READ_TOKEN@ FORGE_RUNNER_TOKEN=@FORGE_RUNNER_TOKEN@ \
  FORGE_PUBLIC_URL=@FORGE_PUBLIC_URL@; do
  grep -qxF "$line" "$template"
  check "env.template has $line" $?
done
! grep -E '^#' "$template" | grep -qE '@[A-Z_]+@'
check "env.template has no markers in comments" $?

exit "$fail"
