#!/usr/bin/env bash
# Tests scripts/deploy/remote/bootstrap.sh: the rendering of its templates, with
# the functions sourced, and whole runs in temporary roots with stubs of the
# system commands on the PATH. It needs neither root, systemd nor PostgreSQL.
# Usage: scripts/deploy/tests/bootstrap_test.sh
set -uo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
SCRIPT="$HERE/../remote/bootstrap.sh"
TEMPLATE="$HERE/../remote/env.template"
UNIT="$HERE/../remote/forgearrai.service"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

# shellcheck source=scripts/deploy/remote/bootstrap.sh
source "$SCRIPT"

fail=0
check() { # check <name> <condition-exit-status> [detail]
  if [[ "$2" -eq 0 ]]; then
    echo "ok   - $1"
  else
    echo "FAIL - $1: ${3:-}"
    fail=1
  fi
}
printed() { grep -qF -- "$1" <<<"$OUT"; }

# --- Rendering of shared/.env ---

URL='https://vm.example:8443/a?x=1&y=\2'
DB='postgres://forgearrai:dbpw@127.0.0.1:5432/forgearrai?sslmode=disable'

# render <template> <dest> [url]: sets OUT and STATUS.
render() {
  OUT="$(render_env "$1" "$2" "${3-$URL}" "$DB" api-tok read-tok runner-tok 2>&1)"
  STATUS=$?
}

(umask 022 && render_env "$TEMPLATE" "$TMP/env" "$URL" "$DB" api-tok read-tok runner-tok)
check "the real template renders" $?
for line in "DATABASE_URL=$DB" FORGE_API_TOKEN=api-tok FORGE_API_READ_TOKEN=read-tok \
  FORGE_RUNNER_TOKEN=runner-tok "FORGE_PUBLIC_URL=$URL" SERVER_API_PORT=28100; do
  grep -qxF "$line" "$TMP/env"
  check "the result has ${line%%=*} with its exact value" $? "$(grep "^${line%%=*}=" "$TMP/env")"
done
! grep -qE '@[A-Z_]+@' "$TMP/env"
check "no marker is left" $?
diff <(grep '^#' "$TEMPLATE") <(grep '^#' "$TMP/env") >/dev/null
check "comments are copied as they are" $?
mode="$(stat -c %a "$TMP/env")"
[[ "$mode" == 600 ]]
check "the result has mode 600" $? "got $mode"

echo 'edited by hand' > "$TMP/env"
render "$TEMPLATE" "$TMP/env"
[[ "$STATUS" -ne 0 && "$(cat "$TMP/env")" == "edited by hand" ]] && printed "never overwritten"
check "an existing file is not overwritten" $? "status $STATUS: $OUT"

ln -s "$TMP/link-target" "$TMP/env.link"
render "$TEMPLATE" "$TMP/env.link"
[[ "$STATUS" -ne 0 && ! -e "$TMP/link-target" ]]
check "a dangling link is not written through" $? "status $STATUS: $OUT"

# rejected <name> <template> <message> [url]
rejected() {
  rm -f "$TMP/rejected"
  render "$2" "$TMP/rejected" "${4-$URL}"
  [[ "$STATUS" -ne 0 && ! -e "$TMP/rejected" ]] && printed "$3"
  check "$1 is rejected and writes nothing" $? "status $STATUS: $OUT"
}

for marker in DATABASE_URL FORGE_API_TOKEN FORGE_API_READ_TOKEN FORGE_RUNNER_TOKEN FORGE_PUBLIC_URL; do
  grep -v "^[A-Z_]*=@$marker@\$" "$TEMPLATE" > "$TMP/missing"
  rejected "a template without @$marker@" "$TMP/missing" "lacks the marker @$marker@"
  echo "# @$marker@" >> "$TMP/missing"
  rejected "@$marker@ only in a comment" "$TMP/missing" "lacks the marker @$marker@"
done
{ cat "$TEMPLATE"; echo 'OTHER=@OTHER_TOKEN@'; } > "$TMP/unknown"
rejected "an unknown marker" "$TMP/unknown" "cannot be replaced: @OTHER_TOKEN@"
rejected "an unreadable template" "$TMP/absent" "cannot read the template"
for url in '' vm.example ftp://vm.example http:// 'http://vm example' $'http://vm\nX=1'; do
  rejected "the URL '${url//$'\n'/\\n}'" "$TEMPLATE" "invalid public URL" "$url"
done
render "$TEMPLATE" "$TMP/plain" http://10.0.0.5:28100
check "a plain http URL is accepted" "$STATUS" "$OUT"

OUT="$(render_unit "$UNIT" /srv/forge 2>&1)"
STATUS=$?
[[ "$STATUS" -eq 0 ]] && printed "EnvironmentFile=/srv/forge/shared/.env" && ! printed "@ROOT@"
check "the unit gets the root" $? "status $STATUS: $OUT"

# --- Whole runs with stubs ---

STUBS="$TMP/stubs"
mkdir -p "$STUBS"
REAL_INSTALL="$(command -v install)"

# Every stub logs its call in $STATE/calls and keeps its state in $STATE.
cat > "$STUBS/id" <<'STUB'
#!/usr/bin/env bash
echo "${STUB_UID:-0}"
STUB
cat > "$STUBS/apt-get" <<'STUB'
#!/usr/bin/env bash
echo "apt-get $*" >> "$STATE/calls"
STUB
cat > "$STUBS/systemctl" <<'STUB'
#!/usr/bin/env bash
echo "systemctl $*" >> "$STATE/calls"
STUB
cat > "$STUBS/getent" <<'STUB'
#!/usr/bin/env bash
[[ -f "$STATE/$1" ]] && cat "$STATE/$1"
STUB
cat > "$STUBS/groupadd" <<'STUB'
#!/usr/bin/env bash
echo "groupadd $*" >> "$STATE/calls"
echo "forgearrai:x:999:" > "$STATE/group"
STUB
cat > "$STUBS/useradd" <<'STUB'
#!/usr/bin/env bash
echo "useradd $*" >> "$STATE/calls"
echo "forgearrai:x:999:999::/x:/usr/sbin/nologin" > "$STATE/passwd"
STUB
cat > "$STUBS/chown" <<'STUB'
#!/usr/bin/env bash
echo "chown $*" >> "$STATE/calls"
STUB
# Without root it cannot give files away, so -o and -g are only logged.
cat > "$STUBS/install" <<STUB
#!/usr/bin/env bash
echo "install \$*" >> "\$STATE/calls"
args=()
while [[ \$# -gt 0 ]]; do
  case "\$1" in
    -o | -g) shift 2 ;;
    *) args+=("\$1"); shift ;;
  esac
done
exec "$REAL_INSTALL" "\${args[@]}"
STUB
# As forgearrai it runs the command, a reachability check that STUB_UNREACHABLE
# makes fail for one directory. As postgres it is a PostgreSQL that knows the
# statements of the script. Its arguments are logged apart from the statements,
# which arrive through stdin.
cat > "$STUBS/runuser" <<'STUB'
#!/usr/bin/env bash
echo "runuser $*" >> "$STATE/calls"
case "$1 $2 $3" in
  "-u forgearrai --")
    [[ -z "${STUB_UNREACHABLE:-}" || "${!#}" != */"$STUB_UNREACHABLE" ]] || exit 1
    exec "${@:4}"
    ;;
  "-u postgres --") ;;
  *) exit 1 ;;
esac
statement="$(cat)"
echo "$statement" >> "$STATE/statements"
case "$statement" in
  "SHOW server_version_num") echo "${STUB_PG_VERSION:-150004}" ;;
  "SHOW port") echo 5433 ;;
  *"FROM pg_roles"*) [[ ! -f "$STATE/role" ]] || echo 1 ;;
  *"CREATE ROLE"*) [[ -z "${STUB_ROLE_FAILS:-}" && ! -f "$STATE/role" ]] && sed -n "s/.*PASSWORD '\(.*\)';/\1/p" <<<"$statement" > "$STATE/role" ;;
  "SELECT 1 FROM pg_database"*) [[ ! -f "$STATE/db" ]] || echo 1 ;;
  "SELECT pg_get_userbyid"*) echo forgearrai ;;
  "CREATE DATABASE"*) [[ -z "${STUB_DB_FAILS:-}" && ! -f "$STATE/db" ]] && touch "$STATE/db" ;;
  *) exit 1 ;;
esac
STUB
chmod +x "$STUBS"/*

# new_vm <name>: sets ROOT, STATE and UNITS to an empty machine.
new_vm() {
  ROOT="$TMP/$1/opt/forgearrai"
  STATE="$TMP/$1/state"
  UNITS="$TMP/$1/units"
  mkdir -p "$STATE" "$UNITS" "$TMP/$1/systemd"
  SYSTEMD="$TMP/$1/systemd"
}

# run_bootstrap [VAR=value...] [-- arguments]: sets OUT and STATUS. The calls
# and statements logs start empty.
run_bootstrap() {
  local vars=() args=(--root "$ROOT" --environment test --public-url http://vm.example:28100 --template "$TEMPLATE" --unit "$UNIT")
  while [[ $# -gt 0 && "$1" != -- ]]; do
    vars+=("$1")
    shift
  done
  if [[ $# -gt 0 ]]; then
    shift
    args=("$@")
  fi
  rm -f "$STATE/calls" "$STATE/statements"
  touch "$STATE/calls" "$STATE/statements"
  # A restrictive umask must not leak into the directories.
  OUT="$(umask 077 && env PATH="${RUN_PATH:-$STUBS:$PATH}" STATE="$STATE" FORGE_UNIT_DIR="$UNITS" \
    FORGE_SYSTEMD_RUNTIME_DIR="$SYSTEMD" "${vars[@]}" "$SCRIPT" "${args[@]}" 2>&1)"
  STATUS=$?
}

called() { grep -qF -- "$1" "$STATE/calls"; }
stated() { grep -qF -- "$1" "$STATE/statements"; }
value() { sed -n "s/^$1=//p" "$ROOT/shared/.env"; }

new_vm fresh
run_bootstrap
check "the first run exits with 0" "$STATUS" "$OUT"
called "apt-get install -y postgresql curl ca-certificates"
check "it installs the dependencies" $? "$(cat "$STATE/calls")"
! grep -E '^apt-get' "$STATE/calls" | grep -qiE 'docker|golang|nodejs|npm'
check "it installs no Docker, Go or Node" $? "$(cat "$STATE/calls")"
called "useradd --system --gid forgearrai" && called "--shell /usr/sbin/nologin forgearrai"
check "it creates a system user with nologin" $? "$(cat "$STATE/calls")"
called "install -d -m 750 -o root -g forgearrai $ROOT/releases $ROOT/shared"
check "releases and shared belong to root:forgearrai" $? "$(cat "$STATE/calls")"
modes="$(stat -c %a "$ROOT" "$ROOT/releases" "$ROOT/shared" "$ROOT/shared/.env" "$UNITS/forgearrai.service" | xargs)"
[[ "$modes" == "755 750 750 600 644" ]]
check "modes of the root, directories, .env and unit" $? "got '$modes'"
grep -qE '^chown forgearrai:forgearrai .*/env$' "$STATE/calls"
check ".env is given to the service user" $? "$(cat "$STATE/calls")"
password="$(cat "$STATE/role" 2>/dev/null)"
secrets=("$password" "$(value FORGE_API_TOKEN)" "$(value FORGE_API_READ_TOKEN)" "$(value FORGE_RUNNER_TOKEN)")
[[ "$(printf '%s\n' "${secrets[@]}" | grep -cE '^[0-9a-f]{64}$')" == 4 \
  && "$(printf '%s\n' "${secrets[@]}" | sort -u | wc -l)" == 4 ]]
check "the password and the three tokens are different random secrets" $?
[[ "$(value DATABASE_URL)" == "postgres://forgearrai:$password@127.0.0.1:5433/forgearrai?sslmode=disable" ]]
check "DATABASE_URL has the password of the role and the port of PostgreSQL" $?
stated "CREATE DATABASE forgearrai OWNER forgearrai"
check "it creates the database" $?
leaked=0
for secret in "${secrets[@]}"; do
  ! printed "$secret" && ! called "$secret" || leaked=1
done
check "secrets are neither printed nor passed as arguments" "$leaked"
printed "sudo cat $ROOT/shared/.env"
check "it says where to read the secrets" $? "$OUT"
grep -qxF "EnvironmentFile=$ROOT/shared/.env" "$UNITS/forgearrai.service" && ! grep -qF '@ROOT@' "$UNITS/forgearrai.service"
check "the installed unit has the root" $?
called "systemctl daemon-reload" && called "systemctl enable forgearrai" \
  && ! grep -qE '^systemctl .*(start|restart|--now) .*forgearrai' "$STATE/calls"
check "the service is enabled but not started" $? "$(cat "$STATE/calls")"
[[ -z "$(find "$ROOT/shared" -name '.bootstrap.*')" ]]
check "no temporary directory is left" $?

before="$(sha256sum "$ROOT/shared/.env"; stat -c '%a %i %Y' "$ROOT/shared/.env")"
run_bootstrap -- --root "$ROOT" --environment test --public-url https://other.example --template "$TEMPLATE" --unit "$UNIT"
check "the second run exits with 0" "$STATUS" "$OUT"
[[ "$(sha256sum "$ROOT/shared/.env"; stat -c '%a %i %Y' "$ROOT/shared/.env")" == "$before" ]]
check "the second run leaves shared/.env intact" $?
! stated "CREATE" && ! stated "ALTER" && ! stated "PASSWORD" && [[ "$(cat "$STATE/role")" == "$password" ]]
check "the second run changes no role, database or password" $? "$(cat "$STATE/statements")"
! called useradd && ! called groupadd && ! called chown
check "the second run creates no user and changes no owner" $? "$(cat "$STATE/calls")"

# The marker of the environment.
[[ "$(stat -c '%a' "$ROOT/shared/environment")" == 644 && "$(cat "$ROOT/shared/environment")" == test ]]
check "the first run writes the marker: test, mode 644" $? "$(ls -l "$ROOT/shared")"
[[ "$(stat -c %U "$ROOT/shared/environment")" == "$(id -un)" ]] && [[ -z "$(find "$ROOT/shared" -name 'environment.tmp')" ]]
check "the marker is owned by who runs the script and no temporary file is left" $?
before="$(stat -c '%i %Y' "$ROOT/shared/environment")"
run_bootstrap
[[ "$STATUS" -eq 0 && "$(stat -c '%i %Y' "$ROOT/shared/environment")" == "$before" ]]
check "a second run with the same environment leaves the marker as it is" $? "$OUT"
run_bootstrap -- --root "$ROOT" --environment prod --public-url http://vm.example:28100 --template "$TEMPLATE" --unit "$UNIT"
[[ "$STATUS" -ne 0 && "$(cat "$ROOT/shared/environment")" == test ]] && printed "marked as 'test'" && [[ ! -s "$STATE/calls" ]]
check "another environment is refused before changing anything" $? "status $STATUS: $OUT"
run_bootstrap -- --root "$ROOT" --environment dev --public-url http://vm.example:28100 --template "$TEMPLATE" --unit "$UNIT"
[[ "$STATUS" -ne 0 ]] && printed "invalid --environment"
check "an unknown environment is refused" $? "status $STATUS: $OUT"
run_bootstrap -- --root "$ROOT" --public-url http://vm.example:28100 --template "$TEMPLATE" --unit "$UNIT"
[[ "$STATUS" -ne 0 ]] && printed "usage:"
check "--environment is required" $? "status $STATUS: $OUT"

new_vm prodmark
run_bootstrap -- --root "$ROOT" --environment prod --public-url http://vm.example:28100 --template "$TEMPLATE" --unit "$UNIT"
[[ "$STATUS" -eq 0 && "$(cat "$ROOT/shared/environment")" == prod ]]
check "a prod run writes prod" $? "status $STATUS: $OUT"
new_vm oldvm
mkdir -p "$ROOT/shared"
run_bootstrap
[[ "$STATUS" -eq 0 && "$(cat "$ROOT/shared/environment")" == test ]]
check "an existing root without marker gets it" $? "status $STATUS: $OUT"

new_vm retry
run_bootstrap STUB_DB_FAILS=1
[[ "$STATUS" -ne 0 && -f "$ROOT/shared/.env" ]]
check "a failed database creation keeps the .env of the new role" $? "status $STATUS: $OUT"
run_bootstrap
[[ "$STATUS" -eq 0 && -f "$STATE/db" ]] && ! stated "CREATE ROLE"
check "running again completes the preparation" $? "status $STATUS: $OUT"

new_vm role-fails
run_bootstrap STUB_ROLE_FAILS=1
[[ "$STATUS" -ne 0 && ! -f "$STATE/role" ]] && stated "CREATE ROLE" && printed "cannot create the role"
check "a failed role creation fails the run" $? "status $STATUS: $OUT"
[[ ! -e "$ROOT/shared/.env" && ! -L "$ROOT/shared/.env" ]]
check "a failed role creation leaves no shared/.env" $?
[[ -d "$ROOT/shared" && -z "$(find "$ROOT/shared" -name '.bootstrap.*')" ]]
check "a failed role creation leaves no temporary directory" $?
run_bootstrap
[[ "$STATUS" -eq 0 && -f "$ROOT/shared/.env" && -f "$STATE/db" ]] \
  && [[ "$(value DATABASE_URL)" == *":$(cat "$STATE/role")@"* ]]
check "running again after a failed role creation succeeds" $? "status $STATUS: $OUT"

# An existing root, or one of its parents, may be closed to the service user.
for dir in releases shared; do
  new_vm "unreachable-$dir"
  mkdir -p "$ROOT"
  chmod 700 "$ROOT"
  run_bootstrap STUB_UNREACHABLE="$dir"
  [[ "$STATUS" -ne 0 ]] && printed "cannot reach $ROOT/$dir" && printed "use the root $ROOT." \
    && ! printed "the VM is ready"
  check "an unreachable $dir/ fails naming the root" $? "status $STATUS: $OUT"
  called "runuser -u forgearrai -- test -x $ROOT/$dir"
  check "$dir/ is checked as the service user" $? "$(cat "$STATE/calls")"
  [[ "$(stat -c %a "$ROOT")" == 700 ]] && ! called chmod
  check "the existing root keeps its permissions ($dir)" $?
  [[ ! -e "$ROOT/shared/.env" && ! -e "$UNITS/forgearrai.service" ]] && ! stated "CREATE" \
    && ! called "systemctl enable forgearrai"
  check "an unreachable $dir/ creates no .env, role or unit" $? "$(cat "$STATE/calls")"
done

new_vm orphan-role
echo old-password > "$STATE/role"
run_bootstrap
[[ "$STATUS" -ne 0 && ! -e "$ROOT/shared/.env" && "$(cat "$STATE/role")" == old-password ]] \
  && printed "passwords are never changed" && printed "DROP ROLE forgearrai" \
  && ! stated "CREATE" && ! stated "ALTER"
check "a role without .env fails with instructions" $? "status $STATUS: $OUT"
# The commands are compared as whole lines: they are meant to be copied.
instructs() { grep -qxF -- "      sudo -u postgres psql $1" <<<"$OUT"; }
instructs "-c 'DROP ROLE forgearrai'"
check "without a database, the role is just dropped" $? "$OUT"
instructs "-v ON_ERROR_STOP=1 -d forgearrai -c 'CREATE ROLE forgearrai_hold NOLOGIN; REASSIGN OWNED BY forgearrai TO forgearrai_hold; DROP ROLE forgearrai;'"
check "with a database, a role without login holds its objects" $? "$OUT"
instructs "-v ON_ERROR_STOP=1 -d forgearrai -c 'REASSIGN OWNED BY forgearrai_hold TO forgearrai; DROP ROLE forgearrai_hold;'"
check "the objects are given back to the new role" $? "$OUT"
! printed "TO postgres"
check "nothing is reassigned to postgres" $? "$OUT"

new_vm orphan-env
mkdir -p "$ROOT/shared"
echo keep > "$ROOT/shared/.env"
run_bootstrap
[[ "$STATUS" -ne 0 && "$(cat "$ROOT/shared/.env")" == keep ]] && printed "role forgearrai does not" \
  && ! stated "CREATE"
check "a .env without role fails with instructions" $? "status $STATUS: $OUT"

# untouched <name> <expected message>: the run fails before installing anything.
untouched() {
  [[ "$STATUS" -ne 0 ]] && printed "$2" && [[ ! -s "$STATE/calls" && ! -e "$ROOT" ]]
  check "$1 fails before changing anything" $? "status $STATUS: $OUT"
}

new_vm preflight
run_bootstrap -- --root "$ROOT" --environment test --public-url vm.example --template "$TEMPLATE" --unit "$UNIT"
untouched "a URL without http(s)://" "invalid --public-url"
run_bootstrap -- --root "$ROOT" --environment test --public-url http://vm --template "$TMP/missing" --unit "$UNIT"
untouched "a template without a marker" "lacks the marker"
run_bootstrap -- --root relative --environment test --public-url http://vm --template "$TEMPLATE" --unit "$UNIT"
untouched "a relative root" "--root must be an absolute path"
run_bootstrap -- --root "$ROOT" --environment test --public-url http://vm --template "$TEMPLATE"
untouched "a missing argument" "usage:"
run_bootstrap STUB_UID=1000
untouched "a non-root user" "must run as root"
SYSTEMD="$TMP/preflight/no-systemd"
run_bootstrap
untouched "a machine not running systemd" "systemd is not running"
SYSTEMD="$TMP/preflight/systemd"

# A PATH with nothing but what the preflight needs, to leave commands out.
BARE="$TMP/bare"
mkdir -p "$BARE"
ln -s "$(command -v bash)" "$BARE/bash"
cp "$STUBS/id" "$BARE/"
RUN_PATH="$BARE" run_bootstrap
untouched "a machine without apt-get" "apt-get not found"
cp "$STUBS/apt-get" "$BARE/"
RUN_PATH="$BARE" run_bootstrap
untouched "a machine without systemctl" "systemctl not found"
cp "$STUBS/systemctl" "$BARE/"
RUN_PATH="$BARE" run_bootstrap
untouched "a machine without flock" "flock not found"

new_vm old-postgres
run_bootstrap STUB_PG_VERSION=130011
[[ "$STATUS" -ne 0 && ! -e "$ROOT" ]] && printed "PostgreSQL 14 or later" && ! called useradd
check "PostgreSQL 13 is rejected" $? "status $STATUS: $OUT"

new_vm minimum-postgres
run_bootstrap STUB_PG_VERSION=140000
check "PostgreSQL 14.0 is accepted" "$STATUS" "$OUT"

exit "$fail"
