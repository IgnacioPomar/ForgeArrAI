#!/usr/bin/env bash
# Tests scripts/deploy/remote/backup-db.sh with stubs of id, install, runuser,
# psql, pg_dump, pg_restore and date on the PATH. It needs neither root nor
# PostgreSQL.
# Usage: scripts/deploy/tests/backup_test.sh
set -uo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
SCRIPT="$HERE/../remote/backup-db.sh"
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
cat > "$STUBS/id" <<'STUB'
#!/usr/bin/env bash
echo "${STUB_UID:-0}"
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
cat > "$STUBS/psql" <<'STUB'
#!/usr/bin/env bash
statement="$(cat)"
echo "psql: $statement" >> "$CALLS"
case "$statement" in
  *"FROM pg_database"*) echo "${STUB_DB-1}" ;;
esac
STUB
# A database just prepared by bootstrap.sh has no table: the dump is only the
# header. STUB_DUMP overrides it (an empty value is an empty output).
cat > "$STUBS/pg_dump" <<'STUB'
#!/usr/bin/env bash
echo "pg_dump $*" >> "$CALLS"
printf '%s' "${STUB_DUMP-PGDMP empty database}"
exit "${STUB_PG_DUMP:-0}"
STUB
cat > "$STUBS/pg_restore" <<'STUB'
#!/usr/bin/env bash
content="$(cat)"
echo "pg_restore $* ($content)" >> "$CALLS"
[[ "$content" == PGDMP* ]]
STUB
# A fixed time, so that two runs can meet in the same second.
cat > "$STUBS/date" <<'STUB'
#!/usr/bin/env bash
echo "${STUB_STAMP:-20260102T030405Z}"
STUB
chmod +x "$STUBS"/*

CALLS="$TMP/calls"
case_number=0
# new_case: a new root R with its .env.
new_case() {
  case_number=$((case_number + 1))
  R="$TMP/case$case_number/root"
  mkdir -p "$R/shared"
  echo 'DATABASE_URL=postgres://app:s3cret@127.0.0.1:5433/appdb' > "$R/shared/.env"
}
# run [VAR=value...] [-- argument...]: sets status, output (stdout), errors
# (stderr) and calls. The umask is a loose one.
run() {
  local vars=()
  while [[ $# -gt 0 && "$1" != -- ]]; do
    vars+=("$1")
    shift
  done
  local args=(--root "$R" --label 0.1-to-0.2)
  if [[ $# -gt 0 ]]; then
    shift
    args=("$@")
  fi
  : > "$CALLS"
  output="$(cd "$TMP" && umask 022 && env PATH="$STUBS:$PATH" CALLS="$CALLS" "${vars[@]}" \
    bash "$SCRIPT" "${args[@]}" 2>"$TMP/errors")"
  status=$?
  errors="$(cat "$TMP/errors")"
  calls="$(cat "$CALLS")"
}
detail() { printf 'status %s, calls:\n%s\nstdout:\n%s\nstderr:\n%s' "$status" "$calls" "$output" "$errors"; }
file_of() { echo "$R/backups/predeploy-${1:-20260102T030405Z}-0.1-to-0.2.dump"; }

# A copy of an empty database.
new_case
run
f="$(file_of)"
[[ $status -eq 0 && "$output" == "$f" && -f "$f" ]]
check "makes the copy and prints only its path on stdout" $? "$(detail)"
[[ "$(stat -c %a "$R/backups")" == 700 && "$(stat -c %a "$f")" == 600 ]]
check "the directory is 700 and the file 600, whatever the umask" $? "$(stat -c '%a %n' "$R/backups" "$f")"
[[ "$(cat "$f")" == "PGDMP empty database" && ! -e "$f.partial" ]]
check "a database without tables gives a readable dump and no .partial" $? "$(ls -a "$R/backups")"
[[ "$calls" == *"pg_dump -p 5433 -Fc -d appdb"* && "$calls" == *"pg_restore --list"* ]]
check "it dumps with pg_dump -Fc on the port of DATABASE_URL and checks the dump" $? "$calls"
[[ "$errors" != *s3cret* && "$output" != *s3cret* ]]
check "it prints no password" $? "$(detail)"

# Never overwrites.
run
[[ $status -ne 0 && -z "$output" && "$errors" == *"already exists"* && "$(cat "$f")" == "PGDMP empty database" ]]
check "an existing copy is never overwritten" $? "$(detail)"
[[ "$calls" != *pg_dump* && ! -e "$f.partial" ]]
check "an existing copy is not even dumped again" $? "$(detail)"
run STUB_STAMP=20260102T030406Z STUB_DUMP="PGDMP second"
[[ $status -eq 0 && "$output" == "$(file_of 20260102T030406Z)" && "$(cat "$f")" == "PGDMP empty database" ]]
check "another second gives another file and keeps the first" $? "$(detail)"

# Failures leave no file.
new_case
run STUB_PG_DUMP=1
[[ $status -ne 0 && -z "$output" && "$errors" == *"backup failed"* && -z "$(ls -A "$R/backups")" ]]
check "a failing pg_dump leaves no file, not even a partial one" $? "$(detail)$(ls -A "$R/backups")"
run STUB_DUMP=
[[ $status -ne 0 && -z "$output" && -z "$(ls -A "$R/backups")" ]]
check "an empty dump is refused and removed" $? "$(detail)"
run STUB_DUMP="garbage"
[[ $status -ne 0 && -z "$output" && "$errors" == *"not a readable dump"* && -z "$(ls -A "$R/backups")" ]]
check "a dump that pg_restore cannot read is refused and removed" $? "$(detail)"
run STUB_DB=
[[ $status -ne 0 && "$errors" == *"does not exist"* && "$calls" != *pg_dump* ]]
check "a missing database is refused" $? "$(detail)"
run STUB_UID=1000
[[ $status -ne 0 && "$errors" == *"must run as root"* ]]
check "refuses to run as another user" $? "$(detail)"

# Arguments and environment.
for bad in "--root $R" "--label x" "--root $R --label" "--root rel --label x" "--root $R --label a/b" \
  "--root $R --label ../x" "--root $R --label -x" "--root $R --label x --other y"; do
  # shellcheck disable=SC2086 # the words are the arguments
  run -- $bad
  [[ $status -ne 0 && -z "$output" && -z "$(ls -A "$R/backups" 2>/dev/null)" ]]
  check "refuses the arguments: $bad" $? "$(detail)"
done
new_case
rm "$R/shared/.env"
run
[[ $status -ne 0 && "$errors" == *"missing"* ]]
check "refuses a root without shared/.env" $? "$(detail)"
new_case
ln -s /tmp "$R/backups"
run
[[ $status -ne 0 && "$errors" == *"must be a directory"* ]]
check "refuses a symlink as the backups directory" $? "$(detail)"

# A bad DATABASE_URL is reported by the script that ran, not by restore-db.sh.
for bad in 'DATABASE_URL=postgres://app:s3cret@db.example.com/appdb|this machine' \
  'DATABASE_URL=|has no DATABASE_URL' \
  $'DATABASE_URL=postgres://app@localhost/appdb\nFORGEARRAI_DB_SCHEMA=x;drop|unsafe schema name'; do
  new_case
  printf '%s\n' "${bad%|*}" > "$R/shared/.env"
  run
  [[ $status -ne 0 && "$errors" == "backup-db.sh: "*"${bad##*|}"* && "$errors" != *restore-db.sh* && "$errors" != *s3cret* ]]
  check "reports as backup-db.sh: ${bad##*|}" $? "$(detail)"
done

# db-lib.sh must be next to it.
mkdir -p "$TMP/alone"
cp "$SCRIPT" "$TMP/alone/backup-db.sh"
new_case
output="$(env PATH="$STUBS:$PATH" CALLS="$CALLS" bash "$TMP/alone/backup-db.sh" --root "$R" --label x 2>&1)"
[[ $? -ne 0 && "$output" == *"db-lib.sh must be next to backup-db.sh"* ]]
check "refuses to run without db-lib.sh next to it" $? "$output"
output="$(env PATH="$STUBS:$PATH" bash -s -- --root "$R" --label x < "$SCRIPT" 2>&1)"
[[ $? -ne 0 && "$output" == *"read from stdin"* ]]
check "refuses to run from stdin" $? "$output"

exit "$fail"
