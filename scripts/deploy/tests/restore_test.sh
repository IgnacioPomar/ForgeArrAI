#!/usr/bin/env bash
# Tests scripts/deploy/remote/restore-db.sh: its validation of identifiers and
# arguments, with the functions sourced, and whole runs in temporary roots with
# stubs of the system and PostgreSQL commands on the PATH. It needs neither
# root, systemd nor PostgreSQL.
#
# With DATABASE_URL set to a local PostgreSQL it also restores a real dump into
# throwaway databases, which it creates and drops. That part is skipped if the
# server is not local, it is the one of FORGEARRAI_DATABASE_URL, the user cannot
# create databases or pg_dump cannot dump from it.
# Usage: scripts/deploy/tests/restore_test.sh
set -uo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
SCRIPT="$HERE/../remote/restore-db.sh"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

# shellcheck source=scripts/deploy/remote/restore-db.sh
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

# --- Identifiers and DATABASE_URL ---

long63="a$(printf '%062d' 0)"
for name in forgearrai _x a1_b2 "$long63"; do
  valid_identifier "$name"
  check "accepts the identifier $name" $?
done
for name in "" 1a A forgeArrai a-b 'a b' 'a"b' "a'b" 'a;drop' a.b 'a$(x)' $'a\nb' año "${long63}0"; do
  ! valid_identifier "$name"
  check "rejects the identifier $(printf '%q' "$name")" $?
done

# parsed <url> <user> <database> <port>
parsed() {
  parse_database_url "$1" 2>/dev/null && [[ "$DB_USER" == "$2" && "$DB_NAME" == "$3" && "$DB_PORT" == "$4" ]]
  check "parses $1" $? "user '$DB_USER', database '$DB_NAME', port '$DB_PORT'"
}
parsed 'postgres://forgearrai:pw@127.0.0.1:5433/forgearrai?sslmode=disable' forgearrai forgearrai 5433
parsed 'postgresql://app@localhost/other_db' app other_db ""
parsed 'postgres://app:p%40ss@[::1]:5432/db1' app db1 5432
parsed 'postgres://app:p@ss@127.0.0.1/db1' app db1 ""
parsed 'postgres://app:pw@/db1?sslmode=disable&connect_timeout=5' app db1 ""

# refused <url> <message>: the message must not show the password.
refused() {
  local out status
  out="$(parse_database_url "$1" 2>&1)"
  status=$?
  [[ $status -ne 0 && "$out" == *"$2"* && "$out" != *s3cret* ]]
  check "refuses $1" $? "status $status: $out"
}
refused 'host=localhost dbname=x password=s3cret' 'must be a postgres://'
refused 'mysql://app:s3cret@localhost/db' 'must be a postgres://'
refused 'postgres://localhost/db' 'has no user'
refused 'postgres://app:s3cret@db.example.com/db' 'this machine'
refused 'postgres://app:s3cret@127.0.0.1,other/db' 'this machine'
refused 'postgres://app:s3cret@localhost:x/db' 'host and port'
refused 'postgres://App:s3cret@localhost/db' 'unsafe user name'
refused 'postgres://a"b:s3cret@localhost/db' 'unsafe user name'
refused 'postgres://:s3cret@localhost/db' 'unsafe user name'
refused 'postgres://app:s3cret@localhost' 'unsafe database name'
refused 'postgres://app:s3cret@localhost/db";DROP' 'unsafe database name'
refused 'postgres://app:s3cret@localhost/my-db' 'unsafe database name'
refused 'postgres://app:s3cret@localhost/db/x' 'unsafe database name'
refused 'postgres://app:s3cret@localhost/d%62' 'unsafe database name'
# An unencoded / in the password must not put a part of it in a message.
refused 'postgres://app:ab/s3cret@localhost/db' 'has no user'
for name in postgres template0 template1; do
  refused "postgres://app:s3cret@localhost/$name" 'system database'
done
for param in host=other hostaddr=10.0.0.1 port=1 dbname=x database=x user=x service=x 'db%6Eame=x'; do
  refused "postgres://app:s3cret@localhost/db?sslmode=disable&$param" 'query parameters'
done

# --- The environment file ---

cat > "$TMP/env" <<EOF
# DATABASE_URL=postgres://comment@localhost/comment
DATABASE_URL=postgres://first@localhost/first
DATABASE_URL="postgres://app:\$(>pwned)@localhost:5432/appdb"
FORGEARRAI_DB_SCHEMA='my_schema'
EOF
cd "$TMP" || exit 1
load_database_config "$TMP/env"
status=$?
[[ $status -eq 0 && "$DB_USER" == app && "$DB_NAME" == appdb && "$DB_SCHEMA" == my_schema && ! -e "$TMP/pwned" ]]
check "reads the last setting, without quotes, and runs nothing" $? "$DB_USER $DB_NAME $DB_SCHEMA"
echo 'DATABASE_URL=postgres://app@localhost/appdb' > "$TMP/env"
load_database_config "$TMP/env" && [[ "$DB_SCHEMA" == forgearrai ]]
check "the schema defaults to forgearrai" $? "$DB_SCHEMA"
echo 'FORGEARRAI_DB_SCHEMA=x;drop' >> "$TMP/env"
out="$(load_database_config "$TMP/env" 2>&1)"
[[ $? -ne 0 && "$out" == *"unsafe schema name"* ]]
check "refuses an unsafe schema" $? "$out"

# --- The settings of the dump ---

# settings <name> <encoding> <collate> <ctype> <sql>
settings() {
  read_dump_settings "$5"
  [[ "$DUMP_ENCODING" == "$2" && "$DUMP_COLLATE" == "$3" && "$DUMP_CTYPE" == "$4" ]]
  check "reads the dump settings: $1" $? "'$DUMP_ENCODING' '$DUMP_COLLATE' '$DUMP_CTYPE'"
}
header=$'--\n-- PostgreSQL database dump\n--\nSET client_encoding = \'LATIN1\';\n'
settings "LOCALE of PostgreSQL 15" UTF8 en_US.utf8 en_US.utf8 \
  "${header}CREATE DATABASE app WITH TEMPLATE = template0 ENCODING = 'UTF8' LOCALE_PROVIDER = libc LOCALE = 'en_US.utf8';"
settings "LC_COLLATE and LC_CTYPE" UTF8 C es_ES.UTF-8 \
  "${header}CREATE DATABASE app WITH TEMPLATE = template0 ENCODING = 'UTF8' LC_COLLATE = 'C' LC_CTYPE = 'es_ES.UTF-8';"
settings "another provider gives no locale" UTF8 "" "" \
  "${header}CREATE DATABASE app WITH TEMPLATE = template0 ENCODING = 'UTF8' LOCALE_PROVIDER = icu LOCALE = 'en_US.UTF-8' ICU_LOCALE = 'en-US';"
settings "no CREATE DATABASE" LATIN1 "" "" "${header}CREATE SCHEMA forgearrai;"
settings "a later line is not read" LATIN1 "" "" \
  "${header}CREATE FUNCTION f() RETURNS text AS \$\$
CREATE DATABASE x WITH ENCODING = 'UTF8' LOCALE = 'C';
\$\$;"

# --- Whole runs with stubs ---

STUBS="$TMP/stubs"
mkdir -p "$STUBS"
cat > "$STUBS/id" <<'STUB'
#!/usr/bin/env bash
echo "${STUB_UID:-0}"
STUB
cat > "$STUBS/systemctl" <<'STUB'
#!/usr/bin/env bash
echo "systemctl $*" >> "$CALLS"
case "$1" in
  cat) [[ -z "${STUB_NO_UNIT:-}" ]] ;;
  stop) exit "${STUB_STOP:-0}" ;;
  start) exit "${STUB_START:-0}" ;;
esac
STUB
# Only root can give a directory to root.
cat > "$STUBS/install" <<STUB
#!/usr/bin/env bash
args=()
while [[ \$# -gt 0 ]]; do
  case "\$1" in
    -o | -g) shift 2 ;;
    *) args+=("\$1"); shift ;;
  esac
done
exec "$(command -v install)" "\${args[@]}"
STUB
cat > "$STUBS/runuser" <<'STUB'
#!/usr/bin/env bash
shift 3 # -u postgres --
exec "$@"
STUB
# The statement comes in stdin. STUB_SQL_FAIL: statements that contain it fail.
# STUB_SIGNAL_SQL: a statement that starts with it sends STUB_SQL_SIGNAL to the
# script and, with STUB_SIGNAL_CLIENT, to psql itself too, as a signal to the
# process group would. STUB_TMP_EXISTS: the temporary name is taken.
cat > "$STUBS/psql" <<'STUB'
#!/usr/bin/env bash
statement="$(cat)"
database="${!#}"
echo "psql $database: $statement" >> "$CALLS"
if [[ -n "${STUB_SIGNAL_SQL:-}" && "$statement" == "$STUB_SIGNAL_SQL"* ]]; then
  kill -s "$STUB_SQL_SIGNAL" "$STUB_TARGET_PID"
  [[ -z "${STUB_SIGNAL_CLIENT:-}" ]] || kill -s "$STUB_SQL_SIGNAL" "$$"
fi
[[ -z "${STUB_SQL_FAIL:-}" || "$statement" != *"$STUB_SQL_FAIL"* ]] || exit 1
case "$statement" in
  *"FROM pg_roles"*) echo "${STUB_ROLE-1}" ;;
  *datconnlimit*) printf '%s\n' "${STUB_DB_STATE-intact}" ;;
  *"datname = 'forgearrai_restore_"*) echo "${STUB_TMP_EXISTS-}" ;;
  *"FROM pg_database"*) echo "${STUB_DB-1}" ;;
  *"FROM pg_namespace"*) echo "${STUB_SCHEMA-1}" ;;
  *"FROM pg_tables"*) echo "${STUB_TABLE-1}" ;;
  *"SELECT count(*)"*) echo "${STUB_MIGRATIONS-37}" ;;
esac
STUB
cat > "$STUBS/pg_restore" <<'STUB'
#!/usr/bin/env bash
case " $* " in
  *" --list "*)
    content="$(cat)"
    echo "pg_restore --list ($content)" >> "$CALLS"
    [[ "$content" != corrupt* ]]
    ;;
  *" --create "*)
    cat >/dev/null
    printf '%s\n' "SET client_encoding = 'UTF8';" \
      "${STUB_CREATE-CREATE DATABASE app WITH TEMPLATE = template0 ENCODING = 'UTF8' LOCALE = 'en_US.UTF-8';}"
    ;;
  *)
    echo "pg_restore $* ($(cat))" >> "$CALLS"
    [[ -z "${STUB_SIGNAL:-}" ]] || kill -s "$STUB_SIGNAL" "$STUB_TARGET_PID"
    exit "${STUB_RESTORE:-0}"
    ;;
esac
STUB
cat > "$STUBS/pg_dump" <<'STUB'
#!/usr/bin/env bash
echo "pg_dump $*" >> "$CALLS"
printf '%s' "${STUB_BACKUP-backup data}"
exit "${STUB_PG_DUMP:-0}"
STUB
chmod +x "$STUBS"/*

CALLS="$TMP/calls"
case_number=0

# new_case: a new root R, with its .env, and a dump D readable by everyone.
new_case() {
  case_number=$((case_number + 1))
  R="$TMP/case$case_number/root"
  D="$TMP/case$case_number/the dump.pgdump"
  mkdir -p "$R/shared"
  echo 'DATABASE_URL=postgres://app:s3cret@127.0.0.1:5433/appdb?sslmode=disable' > "$R/shared/.env"
  echo 'dump data' > "$D"
  chmod 644 "$D"
}

# run [VAR=value...] [-- argument...]: runs the script on R and D, or with the
# given arguments; sets status, output and calls. The umask is a loose one.
run() {
  local vars=()
  while [[ $# -gt 0 && "$1" != -- ]]; do
    vars+=("$1")
    shift
  done
  local args=(--root "$R" --dump "$D")
  if [[ $# -gt 0 ]]; then
    shift
    args=("$@")
  fi
  : > "$CALLS"
  # STUB_TARGET_PID is the shell that becomes the script.
  output="$(cd "$TMP" && umask 022 && env PATH="$STUBS:$PATH" CALLS="$CALLS" "${vars[@]}" \
    bash -c 'STUB_TARGET_PID=$$ exec bash "$@"' _ "$SCRIPT" "${args[@]}" 2>&1)"
  status=$?
  calls="$(cat "$CALLS")"
}
detail() { printf 'status %s, calls:\n%s\noutput:\n%s' "$status" "$calls" "$output"; }
has() { [[ "$calls" == *"$1"* ]]; }
says() { [[ "$output" == *"$1"* ]]; }
line_of() { grep -nF -- "$1" "$CALLS" | head -n 1 | cut -d: -f1; }
# in_order <text>...: there are calls with each text, in this order.
in_order() {
  local text number previous=0
  for text in "$@"; do
    number="$(line_of "$text")"
    [[ -n "$number" ]] && ((number > previous)) || return 1
    previous="$number"
  done
}
# untouched: the service was not stopped and no database was changed.
untouched() { ! has "systemctl stop" && ! has "CREATE DATABASE" && ! has "DROP DATABASE" && ! has "ALTER DATABASE"; }
dump_kept() { [[ -f "$D" && "$(cat "$D")" == "dump data" ]]; }

# Arguments.
new_case
for args in "" "--root $R" "--dump x" "--root $R --dump x --nope" "--root $R --dump x stray"; do
  # shellcheck disable=SC2086
  run -- $args
  [[ $status -ne 0 && -z "$calls" ]] && says "usage:"
  check "shows the usage with the arguments '${args//"$R"/R}'" $? "$(detail)"
done
for flag in --root --dump --locale; do
  run -- "$flag"
  [[ $status -ne 0 && -z "$calls" ]] && says "$flag needs a value"
  check "$flag without a value is an error" $? "$(detail)"
done
run -- --root relative --dump "$D"
[[ $status -ne 0 && -z "$calls" ]] && says "absolute path"
check "--root must be absolute" $? "$(detail)"
run -- --root "$R" --dump "$D" --locale "C'; DROP"
[[ $status -ne 0 && -z "$calls" ]] && says "invalid --locale"
check "an unsafe --locale is refused" $? "$(detail)"

# Checks before the service is stopped.
run -- --root "$R" --dump "$TMP/no such dump"
[[ $status -ne 0 && -z "$calls" ]] && says "dump not found"
check "a missing dump fails before stopping the service" $? "$(detail)"
run -- --root "$R" --dump "$TMP"
[[ $status -ne 0 && -z "$calls" ]] && says "dump not found"
check "a directory is not a dump" $? "$(detail)"
: > "$TMP/empty"
run -- --root "$R" --dump "$TMP/empty"
[[ $status -ne 0 && -z "$calls" ]] && says "is empty"
check "an empty dump fails before stopping the service" $? "$(detail)"

for bad in 'DATABASE_URL=postgres://app@localhost/db";x' 'DATABASE_URL=postgres://A@localhost/db' \
  'FORGEARRAI_DB_SCHEMA=a b'; do
  new_case
  echo "$bad" >> "$R/shared/.env"
  run
  [[ $status -ne 0 && -z "$calls" ]] && says "unsafe" && dump_kept
  check "unsafe identifier: no SQL at all with $bad" $? "$(detail)"
done

for failure in STUB_UID=1000 STUB_NO_UNIT=1 STUB_ROLE= STUB_DB= "STUB_SQL_FAIL=FROM pg_roles"; do
  new_case
  run "$failure"
  [[ $status -ne 0 ]] && untouched
  check "does not stop the service with $failure" $? "$(detail)"
done

# The whole restore.
new_case
run
in_order "systemctl stop forgearrai" "pg_restore --list (dump data)" "psql postgres: CREATE DATABASE" \
  "pg_restore -p 5433 --no-owner --role=app --exit-on-error -d forgearrai_restore_" \
  "FROM pg_namespace WHERE nspname = 'forgearrai'" "tablename = 'goose_db_version'" \
  'FROM "forgearrai".goose_db_version' "pg_dump -p 5433 -Fc -d appdb" "pg_restore --list (backup data)" \
  'psql postgres: DROP DATABASE "appdb" WITH (FORCE)' 'RENAME TO "appdb"' && [[ $status -eq 0 ]]
check "restores, checks, backs up and replaces, in order" $? "$(detail)"
grep -qE "CREATE DATABASE \"forgearrai_restore_[0-9]{14}\" WITH OWNER = \"app\" TEMPLATE = template0 ENCODING = 'UTF8' LC_COLLATE = 'en_US.UTF-8' LC_CTYPE = 'en_US.UTF-8'\$" "$CALLS"
check "creates the temporary database from template0, with the settings of the dump" $? "$(detail)"
has "(dump data)" && ! has "systemctl start"
check "leaves the service stopped for install.sh" $? "$(detail)"
backups=("$R/backups"/*)
[[ "$(stat -c %a "$R/backups")" == 700 && ${#backups[@]} -eq 1 \
  && "${backups[0]}" =~ /appdb-[0-9]{14}\.dump$ && "$(stat -c %a "${backups[0]}")" == 600 \
  && "$(cat "${backups[0]}")" == "backup data" ]]
check "the backup has mode 600 in a directory of mode 700" $? "$(ls -la "$R/backups")"
dump_kept
check "the dump is kept" $?
[[ "$(stat -c %a "$D")" == 600 ]] && says "had mode 644"
check "a dump readable by others loses those permissions" $? "$(stat -c %a "$D"); $output"
says "not atomic" && says "Nothing undoes this restore" && says "${backups[0]}" && ! says s3cret
check "says the limits and the backup, and not the password" $? "$output"

new_case
chmod 400 "$D"
mkdir -m 755 "$R/backups"
run
[[ $status -eq 0 && "$(stat -c %a "$D")" == 400 && "$(stat -c %a "$R/backups")" == 700 ]]
check "keeps a private dump as it is, and closes an open backup directory" $? "$(detail)"

new_case
run -- --root "$R/" --dump "../$(basename "$TMP")/case$case_number/the dump.pgdump" --locale C
[[ $status -eq 0 ]] && has "LC_COLLATE = 'en_US.UTF-8'" && dump_kept
check "takes a relative dump; the locale of the dump comes before --locale" $? "$(detail)"

no_locale="STUB_CREATE=CREATE SCHEMA forgearrai;"
new_case
run "$no_locale" -- --root "$R" --dump "$D" --locale es_ES.UTF-8
[[ $status -eq 0 ]] && has "ENCODING = 'UTF8' LC_COLLATE = 'es_ES.UTF-8' LC_CTYPE = 'es_ES.UTF-8'"
check "uses --locale when the dump has none" $? "$(detail)"

# went_back: the old database stays, the temporary one is removed, if there was
# one, and the service starts again.
went_back() {
  [[ $status -ne 0 ]] && ! has 'DROP DATABASE "appdb"' && ! has "ALTER DATABASE" \
    && in_order "systemctl stop forgearrai" "systemctl start forgearrai" \
    && says "has not been replaced" && dump_kept
}
temporary_removed() {
  in_order "psql postgres: CREATE DATABASE" 'DROP DATABASE IF EXISTS "forgearrai_restore_' "systemctl start"
}
no_temporary() { ! has "DROP DATABASE"; }

new_case
echo 'corrupt' > "$D"
run
[[ $status -ne 0 ]] && ! has "CREATE DATABASE" && no_temporary \
  && in_order "systemctl stop" "systemctl start" && [[ "$(cat "$D")" == corrupt ]]
check "an unreadable dump: starts the service again" $? "$(detail)"
new_case
run "$no_locale"
went_back && no_temporary && ! has "CREATE DATABASE" && says "--locale"
check "without any locale it fails asking for one" $? "$(detail)"
new_case
run STUB_STOP=1
went_back && no_temporary && ! has "CREATE DATABASE"
check "a failing stop: starts the service again" $? "$(detail)"
# own_temporary_removed: the database that is dropped is the one that this run
# set out to create.
own_temporary_removed() {
  local name
  name="$(sed -n 's/^psql postgres: CREATE DATABASE "\([^"]*\)".*/\1/p' "$CALLS")"
  [[ -n "$name" ]] && temporary_removed && has "DROP DATABASE IF EXISTS \"$name\" WITH (FORCE)"
}
new_case
# As when psql is interrupted after the server has created the database.
run "STUB_SQL_FAIL=CREATE DATABASE"
went_back && own_temporary_removed
check "a failing creation removes what it may have created" $? "$(detail)"
new_case
run STUB_TMP_EXISTS=1
went_back && no_temporary && ! has "CREATE DATABASE" && says "already exists; it is not touched"
check "a database that already has the temporary name is never removed" $? "$(detail)"
new_case
run "STUB_SQL_FAIL=datname = 'forgearrai_restore_"
went_back && no_temporary && ! has "CREATE DATABASE"
check "without knowing if the temporary name is free it creates and removes nothing" $? "$(detail)"

for signal in HUP INT TERM; do
  new_case
  run "STUB_SIGNAL_SQL=CREATE DATABASE" STUB_SQL_SIGNAL="$signal"
  went_back && own_temporary_removed && ! has "pg_restore -p"
  check "a $signal during the creation removes the temporary database" $? "$(detail)"
done

for failure in STUB_RESTORE=1 STUB_SCHEMA= STUB_TABLE= STUB_MIGRATIONS=0 "STUB_SQL_FAIL=SELECT count(*)" \
  STUB_PG_DUMP=1 STUB_BACKUP= STUB_BACKUP=corrupt; do
  new_case
  run "$failure"
  went_back && temporary_removed && [[ -z "$(ls -A "$R/backups" 2>/dev/null)" ]]
  check "removes the temporary database and goes back with $failure" $? "$(detail)"
done

for signal in HUP INT TERM; do
  new_case
  run STUB_SIGNAL="$signal"
  went_back && temporary_removed
  check "a $signal during the restore goes back too" $? "$(detail)"
done

new_case
run STUB_RESTORE=1 STUB_START=1
[[ $status -ne 0 ]] && says "could not start forgearrai"
check "warns if the service does not start again" $? "$(detail)"
new_case
run STUB_RESTORE=1 "STUB_SQL_FAIL=DROP DATABASE IF EXISTS"
[[ $status -ne 0 ]] && says "could not remove it" && has "systemctl start"
check "a temporary database that cannot be removed does not keep the service down" $? "$(detail)"

# Failures of the replacement.
new_case
run 'STUB_SQL_FAIL=DROP DATABASE "appdb"'
[[ $status -ne 0 ]] && ! has "ALTER DATABASE" && has 'DROP DATABASE IF EXISTS "forgearrai_restore_' \
  && has "systemctl start" && says "cannot drop" && dump_kept
check "a failing drop that leaves the database goes back" $? "$(detail)"

# stopped_for_a_person: nothing more is removed, the service stays stopped and
# the output says where the data is.
stopped_for_a_person() {
  [[ $status -ne 0 ]] && ! has "DROP DATABASE IF EXISTS" && ! has "systemctl start" \
    && says "REPLACEMENT DID NOT FINISH" && says "forgearrai_restore_" && says "$R/backups/appdb-" \
    && says 'RENAME TO "appdb"' && says "psql -p 5433" && dump_kept && [[ -n "$(ls "$R/backups")" ]]
}
new_case
run "STUB_SQL_FAIL=RENAME TO"
stopped_for_a_person
check "a failing rename keeps the checked copy and the backup" $? "$(detail)"
new_case
run 'STUB_SQL_FAIL=DROP DATABASE "appdb"' STUB_DB_STATE=invalid
stopped_for_a_person && ! has "ALTER DATABASE"
check "a drop that leaves the database unusable keeps the copy" $? "$(detail)"
new_case
run "STUB_SQL_FAIL=FROM pg_database"
[[ $status -ne 0 ]] && untouched
check "a failing query of the databases changes nothing" $? "$(detail)"
new_case
cat > "$TMP/psql-down" <<'STUB'
#!/usr/bin/env bash
statement="$(cat)"
if [[ "$statement" == 'DROP DATABASE "appdb"'* ]]; then
  touch "$CALLS.down"
fi
if [[ -e "$CALLS.down" ]]; then
  echo "psql down: $statement" >> "$CALLS"
  exit 2
fi
exec "$REAL_STUB_PSQL" "$@" <<<"$statement"
STUB
mv "$STUBS/psql" "$TMP/psql-up"
cp "$TMP/psql-down" "$STUBS/psql"
chmod +x "$STUBS/psql"
rm -f "$CALLS.down"
run REAL_STUB_PSQL="$TMP/psql-up"
stopped_for_a_person && ! has "ALTER DATABASE"
check "PostgreSQL going down at the drop keeps the copy" $? "$(detail)"
mv "$TMP/psql-up" "$STUBS/psql"
new_case
run 'STUB_SQL_FAIL=DROP DATABASE "appdb"' STUB_DB_STATE=
[[ $status -eq 0 ]] && has 'RENAME TO "appdb"' && says "is gone"
check "goes on if the database is gone despite the error of the drop" $? "$(detail)"

# Between the drop and the rename no database has the name: signals must not stop
# the script there, nor the clients, which inherit that they are ignored.
for signal in HUP INT TERM; do
  for statement in 'DROP DATABASE "appdb"' "ALTER DATABASE"; do
    new_case
    run "STUB_SIGNAL_SQL=$statement" STUB_SQL_SIGNAL="$signal" STUB_SIGNAL_CLIENT=1
    [[ $status -eq 0 ]] && in_order 'DROP DATABASE "appdb"' 'RENAME TO "appdb"' \
      && ! has "DROP DATABASE IF EXISTS" && ! has "systemctl start" && ! says "DID NOT FINISH"
    check "a $signal during ${statement%% \"*} does not stop the replacement" $? "$(detail)"
  done
done

# A lost SSH session: stdout and stderr are a pipe that nobody reads.
mkfifo "$TMP/closed-pipe"
# SIGPIPE must not come ignored from whoever runs the tests: that would hide a
# script that does not ignore it. A shell cannot undo that by itself.
default_pipe=()
! env --default-signal=PIPE true 2>/dev/null || default_pipe=(env --default-signal=PIPE)
# into_closed_pipe <command>...: runs it with that output.
into_closed_pipe() (
  # Opened for reading too, so that opening it does not wait for a reader.
  exec 3<>"$TMP/closed-pipe" 4>"$TMP/closed-pipe" 3<&-
  exec "$@" >&4 2>&4 4>&-
)
# run_closed [VAR=value...]: as run, with a closed output.
run_closed() {
  : > "$CALLS"
  (cd "$TMP" && umask 022 && into_closed_pipe "${default_pipe[@]}" \
    env PATH="$STUBS:$PATH" CALLS="$CALLS" "$@" \
    bash -c 'STUB_TARGET_PID=$$ exec bash "$@"' _ "$SCRIPT" --root "$R" --dump "$D")
  status=$?
  calls="$(cat "$CALLS")"
  output="(closed)"
}

into_closed_pipe "${default_pipe[@]}" bash -c 'echo lost; exit 0'
status=$?
if ((status == 141)); then # killed by SIGPIPE
  new_case
  run_closed
  backups=("$R/backups"/*)
  [[ $status -eq 0 ]] && in_order "systemctl stop" "CREATE DATABASE" "pg_dump" 'DROP DATABASE "appdb"' \
    'RENAME TO "appdb"' && ! has "DROP DATABASE IF EXISTS" && ! has "systemctl start" \
    && [[ ${#backups[@]} -eq 1 && "$(cat "${backups[0]}")" == "backup data" ]] && dump_kept
  check "with a closed output the restore finishes" $? "$(detail)"
  for failure in STUB_RESTORE=1 STUB_MIGRATIONS=0 STUB_PG_DUMP=1; do
    new_case
    run_closed "$failure"
    [[ $status -eq 1 ]] && temporary_removed && ! has 'DROP DATABASE "appdb"' && ! has "ALTER DATABASE" \
      && [[ -z "$(ls -A "$R/backups" 2>/dev/null)" ]] && dump_kept
    check "with a closed output it goes back completely with $failure" $? "$(detail)"
  done
else
  check "a closed output kills a command that does not ignore SIGPIPE" 1 "status $status"
fi

# --- db-lib.sh ---

LIB="$HERE/../remote/db-lib.sh"
mkdir "$TMP/lib-cwd"
out="$(cd "$TMP/lib-cwd" && bash -c 'set -euo pipefail; source "$1"' _ "$LIB" 2>&1)"
[[ $? -eq 0 && -z "$out" && -z "$(ls -A "$TMP/lib-cwd")" ]]
check "sourcing db-lib.sh with set -euo pipefail prints nothing and writes nothing" $? "$out"
trace="$(cd "$TMP/lib-cwd" && bash -x -c 'source "$1"' _ "$LIB" 2>&1 | grep -E '^\++ ' | grep -vE '^\++ source ' || true)"
[[ -z "$trace" ]]
check "sourcing db-lib.sh only defines functions (no command, no assignment)" $? "$trace"

# restore-db.sh needs db-lib.sh next to it, also when it is read from stdin.
mkdir "$TMP/alone"
cp "$SCRIPT" "$TMP/alone/restore-db.sh"
out="$(cd "$TMP/alone" && bash restore-db.sh --root /nonexistent --dump /nonexistent 2>&1)"
status=$?
[[ $status -eq 1 && "$out" == *"db-lib.sh must be next to restore-db.sh"* ]]
check "restore-db.sh says that db-lib.sh is missing" $? "status $status: $out"
out="$(cd "$TMP/alone" && bash -s < "$TMP/alone/restore-db.sh" 2>&1)"
status=$?
[[ $status -eq 1 && "$out" == *"read from stdin"* ]]
check "restore-db.sh read from stdin says that it must run from its path" $? "status $status: $out"

# A db-lib.sh in the working directory must never be loaded, from stdin or with
# a relative path to a copy of the script.
mkdir "$TMP/planted"
cp "$SCRIPT" "$TMP/planted/restore-db.sh"
printf 'touch "%s/sourced"\n' "$TMP/planted" > "$TMP/planted/db-lib.sh"
out="$(cd "$TMP/planted" && bash -s < restore-db.sh 2>&1)"
status=$?
[[ $status -eq 1 && ! -e "$TMP/planted/sourced" ]]
check "restore-db.sh read from stdin does not source a db-lib.sh in the working directory" $? "status $status: $out"
mkdir "$TMP/planted/cwd"
cp "$TMP/planted/db-lib.sh" "$TMP/planted/cwd/db-lib.sh"
out="$(cd "$TMP/planted/cwd" && bash -s < ../restore-db.sh 2>&1)"
status=$?
[[ $status -eq 1 && ! -e "$TMP/planted/cwd/sourced" && ! -e "$TMP/planted/sourced" ]]
check "restore-db.sh from stdin in a directory with db-lib.sh does not source it" $? "status $status: $out"

# --- backup_database, called directly ---

BK="$TMP/direct"
mkdir -p "$BK/bin"
cat > "$BK/bin/install" <<STUB
#!/usr/bin/env bash
args=()
while [[ \$# -gt 0 ]]; do
  case "\$1" in
    -o | -g) shift 2 ;;
    *) args+=("\$1"); shift ;;
  esac
done
exec "$(command -v install)" "\${args[@]}"
STUB
cat > "$BK/bin/pg_dump" <<'STUB'
#!/usr/bin/env bash
case "${DUMP_MODE:-ok}" in
  fail) echo "pg_dump: stub failure" >&2; exit 1 ;;
  empty) exit 0 ;;
esac
printf 'backup data'
STUB
cat > "$BK/bin/pg_restore" <<'STUB'
#!/usr/bin/env bash
cat > /dev/null
STUB
chmod +x "$BK/bin"/*

# backup <dir> <name>: runs backup_database in a subshell with the settings of
# a database. The EXIT trap prints BACKUP, PARTIAL and the exit status, also when
# die ends the subshell. Returns the status of the subshell.
backup() {
  (
    PATH="$BK/bin:$PATH"
    DB_NAME=appdb DB_USER=app DB_PORT="" DB_SCHEMA=forgearrai DEFAULT_SCHEMA=forgearrai
    log() { :; }
    die() { echo "die: $*" >&2; exit 1; }
    as_postgres() { "$@"; }
    trap 'st=$?; echo "BACKUP=$BACKUP"; echo "PARTIAL=$PARTIAL"; echo "STATUS=$st"' EXIT
    backup_database "$1" "$2"
  )
}

rm -rf "$BK/ok"
out="$(backup "$BK/ok/backups" appdb-20260101000000.dump 2>&1)"
file="$BK/ok/backups/appdb-20260101000000.dump"
[[ "$out" == *"BACKUP=$file"* ]] && grep -qx "PARTIAL=" <<<"$out" && grep -qx "STATUS=0" <<<"$out"
check "backup_database sets BACKUP to <dir>/<name> and clears PARTIAL" $? "$out"
[[ "$(stat -c %a "$BK/ok/backups")" == 700 ]]
check "backup_database makes the directory 700" $? "$(ls -ld "$BK/ok/backups")"
[[ "$(stat -c %a "$file")" == 600 && "$(cat "$file")" == "backup data" && ! -e "$file.partial" ]]
check "backup_database writes the file 600 and removes the .partial" $? "$(ls -la "$BK/ok/backups")"

# A failing pg_dump: dies, no BACKUP is set, and the .partial is left for the caller.
rm -rf "$BK/fail"
out="$(DUMP_MODE=fail backup "$BK/fail" appdb-1.dump 2>&1)"
grep -qx "BACKUP=" <<<"$out" && grep -qx "PARTIAL=$BK/fail/appdb-1.dump.partial" <<<"$out" \
  && grep -qx "STATUS=1" <<<"$out" && [[ "$out" == *"die: the backup failed"* && ! -e "$BK/fail/appdb-1.dump" && -e "$BK/fail/appdb-1.dump.partial" ]]
check "backup_database with a failing pg_dump dies, sets no BACKUP and leaves the .partial" $? "$out"

# An empty dump: the [[ -s ]] check dies, no BACKUP is set, and the .partial is left.
rm -rf "$BK/empty"
out="$(DUMP_MODE=empty backup "$BK/empty" appdb-2.dump 2>&1)"
grep -qx "BACKUP=" <<<"$out" && grep -qx "PARTIAL=$BK/empty/appdb-2.dump.partial" <<<"$out" \
  && grep -qx "STATUS=1" <<<"$out" && [[ "$out" == *"die: the backup is not a readable dump"* && ! -e "$BK/empty/appdb-2.dump" && -e "$BK/empty/appdb-2.dump.partial" ]]
check "backup_database with an empty dump dies, sets no BACKUP and leaves the .partial" $? "$out"

printf 'older' > "$BK/existing.dump"
out="$(backup "$BK" existing.dump 2>&1)"
[[ "$out" == *"already exists"* && "$(cat "$BK/existing.dump")" == older && ! -e "$BK/existing.dump.partial" ]]
check "backup_database dies if the target exists and leaves it untouched" $? "$out"

# --- A real PostgreSQL, if there is a local one ---

# real_test restores real dumps into throwaway databases. psql, pg_dump and
# pg_restore are the real ones; the stubs replace only root and systemd, and
# runuser gives the clients the connection of DATABASE_URL.
real_test() {
  local url="${DATABASE_URL:-}"
  [[ -n "$url" ]] || { echo "skip - real database (DATABASE_URL is not set)"; return; }
  [[ "$url" != "${FORGEARRAI_DATABASE_URL:-}" ]] \
    || { echo "skip - real database (DATABASE_URL is the one of the platform)"; return; }
  # db is the PostgreSQL service of the dev container.
  [[ "$url" =~ ^postgres(ql)?://([^:@/]+)(:([^@/]*))?@(localhost|127\.0\.0\.1|db)(:([0-9]+))?/([^?]+) ]] \
    || { echo "skip - real database (DATABASE_URL is not a local URL with a user)"; return; }
  local user="${BASH_REMATCH[2]}" password="${BASH_REMATCH[4]}" host="${BASH_REMATCH[5]}"
  local port="${BASH_REMATCH[7]:-5432}" maintenance="${BASH_REMATCH[8]}"
  command -v psql >/dev/null && command -v pg_dump >/dev/null && command -v pg_restore >/dev/null \
    || { echo "skip - real database (no PostgreSQL clients)"; return; }
  valid_identifier "$user" || { echo "skip - real database (unsupported user name)"; return; }
  printf -v password '%b' "${password//%/\\x}"
  local connection=(env PGHOST="$host" PGPORT="$port" PGUSER="$user" PGPASSWORD="$password" PGCONNECT_TIMEOUT=5)
  query() { "${connection[@]}" psql -X -q -t -A -v ON_ERROR_STOP=1 -d "$1" -c "$2"; }
  local can
  can="$(query "$maintenance" "SELECT 1 FROM pg_roles WHERE rolname = current_user AND (rolcreatedb OR rolsuper)" 2>/dev/null)"
  [[ "$can" == 1 ]] || { echo "skip - real database (no connection, or the user cannot create databases)"; return; }

  local base="forge_restore_test_$$_$RANDOM"
  local current="${base}_current" source="${base}_source"
  if ! query "$maintenance" "CREATE DATABASE $source" >/dev/null; then
    check "real database: creates a throwaway database" 1
    return
  fi
  query "$source" "CREATE SCHEMA forgearrai;
    CREATE TABLE forgearrai.goose_db_version (id serial, version_id bigint, is_applied boolean);
    INSERT INTO forgearrai.goose_db_version (version_id, is_applied) VALUES (0, true), (1, true);
    CREATE TABLE forgearrai.marker AS SELECT 'from the dump' AS text;" >/dev/null
  local dump="$TMP/real.dump"
  if ! "${connection[@]}" pg_dump -Fc -d "$source" -f "$dump" 2>"$TMP/pg_dump.log"; then
    echo "skip - real database (pg_dump cannot dump from the server: $(head -n 1 "$TMP/pg_dump.log"))"
    query "$maintenance" "DROP DATABASE $source" >/dev/null
    return
  fi
  query "$maintenance" "CREATE DATABASE $current" >/dev/null
  query "$current" "CREATE TABLE public.marker AS SELECT 'old' AS text" >/dev/null

  local real="$TMP/real-stubs"
  mkdir -p "$real"
  cp "$STUBS/id" "$STUBS/systemctl" "$STUBS/install" "$real/"
  cat > "$real/runuser" <<'STUB'
#!/usr/bin/env bash
shift 3 # -u postgres --
args=("$1")
shift
# The port of the URL given to the script is not that of this server.
[[ "${1:-}" != -p ]] || shift 2
exec "${args[@]}" "$@"
STUB
  chmod +x "$real/runuser"
  local root="$TMP/real-root"
  mkdir -p "$root/shared"
  echo "DATABASE_URL=postgres://$user@localhost/$current" > "$root/shared/.env"
  restore_real() {
    : > "$CALLS"
    output="$("${connection[@]}" PATH="$real:$PATH" CALLS="$CALLS" bash "$SCRIPT" --root "$root" "$@" 2>&1)"
    status=$?
    calls="$(cat "$CALLS")"
  }
  leftovers() {
    query "$maintenance" "SELECT count(*) FROM pg_database WHERE datname LIKE 'forgearrai\\_restore\\_%' AND pg_get_userbyid(datdba) = current_user"
  }
  local before
  before="$(leftovers)"

  # A dump without the goose table must not replace anything.
  query "$source" "ALTER TABLE forgearrai.goose_db_version RENAME TO other" >/dev/null
  "${connection[@]}" pg_dump -Fc -d "$source" -f "$TMP/bad.dump"
  restore_real --dump "$TMP/bad.dump"
  [[ $status -ne 0 && "$(query "$current" "SELECT text FROM public.marker")" == old \
    && "$(leftovers)" == "$before" ]]
  check "real database: a dump without goose leaves the current one" $? "$(detail)"

  restore_real --dump "$dump"
  [[ $status -eq 0 && "$(query "$current" "SELECT text FROM forgearrai.marker")" == "from the dump" \
    && "$(leftovers)" == "$before" ]]
  check "real database: replaces the current database with the dump" $? "$(detail)"
  local saved=("$root/backups"/*.dump)
  pg_restore -f - < "${saved[0]}" 2>/dev/null | grep -qx 'old'
  check "real database: the backup holds the old data" $?

  query "$maintenance" "DROP DATABASE IF EXISTS $current WITH (FORCE)" >/dev/null
  query "$maintenance" "DROP DATABASE IF EXISTS $source WITH (FORCE)" >/dev/null
}
real_test

exit "$fail"
