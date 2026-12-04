#!/usr/bin/env bash
# Replaces the database of ForgeArrAI with a dump that is already on this
# machine. The dump is first restored into a temporary database and checked
# there, and the current database is backed up; only then is it replaced.
# It needs db-lib.sh next to it: copy both to the VM and run it as root.
#
# Usage: restore-db.sh --root R --dump D [--locale L]
#
#   --root    deployment root, with shared/.env
#   --dump    dump made by pg_dump in the custom (-Fc) or tar format; it is
#             never deleted. If its group or others have any permission on it,
#             that permission is removed
#   --locale  locale of the new database, used only when the dump does not give
#             one of the libc provider
#
# The database and the user come from DATABASE_URL of <root>/shared/.env, which
# must point to the PostgreSQL of this machine, and the schema from
# FORGEARRAI_DB_SCHEMA (default: forgearrai). The three names must match
# ^[a-z_][a-z0-9_]{0,62}$. The file is parsed, never sourced.
#
# It stops the service, restores the dump into forgearrai_restore_<timestamp>,
# checks that the schema and the goose table with applied migrations are there,
# backs the current database up into <root>/backups/ (directory 700, file 600),
# drops it and renames the temporary one. A failure before the drop removes the
# temporary database and starts the service again, with the old database.
# On success the service is left stopped: install.sh starts it.
#
# Limits:
#   - The replacement is not atomic: DROP DATABASE and the rename are separate
#     statements. If the script is killed or the machine fails between them,
#     there is no database under the old name; the checked copy is the
#     temporary database, and the old data is in the backup.
#   - After the replacement nothing is undone, not even if the installation that
#     follows fails. Going back means restoring the backup.
#   - What other clients write after the backup is lost: the drop disconnects
#     them. Only the service is stopped.
#   - Settings and permissions of the database itself (ALTER DATABASE, GRANT ON
#     DATABASE) are not copied to the new one.
#   - Backups are never removed.
#
# Sourcing the file only defines its functions.

# Variables used by the database functions of db-lib.sh. They are declared here,
# before db-lib.sh is loaded, so that loading it only defines functions.
SCRIPT_NAME=restore-db.sh
DEFAULT_SCHEMA=forgearrai
DB_NAME=""
DB_USER=""
DB_PORT=""
DB_SCHEMA=""
BACKUP=""

# The database functions (DATABASE_URL, PostgreSQL clients, backup) are in
# db-lib.sh, next to this script. With bash -s there is no file path, and the
# current directory must not be searched (it runs as root), so that case stops.
if [[ -z "${BASH_SOURCE[0]:-}" ]]; then
  echo "restore-db.sh: read from stdin; run this file from its path, with db-lib.sh next to it" >&2
  exit 1
fi
SCRIPT_DIR="$(dirname "${BASH_SOURCE[0]}")"
if [[ ! -f "$SCRIPT_DIR/db-lib.sh" ]]; then
  echo "restore-db.sh: db-lib.sh must be next to restore-db.sh (it is not in $SCRIPT_DIR); copy both files and run this file" >&2
  exit 1
fi
# shellcheck source=scripts/deploy/remote/db-lib.sh
source "$SCRIPT_DIR/db-lib.sh"

SERVICE=forgearrai
# The table where goose records the applied migrations.
GOOSE_TABLE=goose_db_version
# Set by read_dump_settings.
DUMP_ENCODING=""
DUMP_COLLATE=""
DUMP_CTYPE=""

# A closed output (a lost SSH session) must not stop the script halfway.
log() {
  echo "==> $*" >&2 || true
}

die() {
  echo "restore-db.sh: $*" >&2 || true
  exit 1
}

usage() {
  die "usage: restore-db.sh --root R --dump D [--locale L]"
}

valid_locale() {
  local LC_ALL=C
  [[ "$1" =~ ^[A-Za-z0-9][A-Za-z0-9_.@-]{0,63}$ ]]
}

valid_encoding() {
  local LC_ALL=C
  [[ "$1" =~ ^[A-Z][A-Z0-9_]{0,31}$ ]]
}

# read_dump_settings <sql>: from the SQL of pg_restore --create --schema-only,
# sets DUMP_ENCODING, DUMP_COLLATE and DUMP_CTYPE, each empty if unknown.
read_dump_settings() {
  local line client_encoding="" create="" provider="" q="'"
  DUMP_ENCODING="" DUMP_COLLATE="" DUMP_CTYPE=""
  while IFS= read -r line; do
    if [[ "$line" =~ ^SET\ client_encoding\ =\ \'([^\']*)\'\;$ ]]; then
      client_encoding="${BASH_REMATCH[1]}"
    elif [[ "$line" == "CREATE "* ]]; then
      # CREATE DATABASE comes before any other CREATE. Later lines are not
      # read: the body of a function could look like one.
      [[ "$line" != "CREATE DATABASE "* ]] || create="$line"
      break
    fi
  done <<<"$1"
  local re=" ENCODING = $q([^$q]*)$q"
  [[ ! "$create" =~ $re ]] || DUMP_ENCODING="${BASH_REMATCH[1]}"
  DUMP_ENCODING="${DUMP_ENCODING:-$client_encoding}"
  re=" LOCALE_PROVIDER = ([a-z]+)"
  [[ ! "$create" =~ $re ]] || provider="${BASH_REMATCH[1]}"
  # With another provider the libc settings alone would change the collation.
  [[ -z "$provider" || "$provider" == libc ]] || return 0
  re=" LOCALE = $q([^$q]*)$q"
  if [[ "$create" =~ $re ]]; then
    DUMP_COLLATE="${BASH_REMATCH[1]}"
    DUMP_CTYPE="${BASH_REMATCH[1]}"
  fi
  re=" LC_COLLATE = $q([^$q]*)$q"
  [[ ! "$create" =~ $re ]] || DUMP_COLLATE="${BASH_REMATCH[1]}"
  re=" LC_CTYPE = $q([^$q]*)$q"
  [[ ! "$create" =~ $re ]] || DUMP_CTYPE="${BASH_REMATCH[1]}"
}

# State of the run, read by on_exit.
PHASE=""   # empty: nothing to undo; stopped: the old database is untouched;
           # replacing: it is being dropped and replaced
TMP_DB=""  # the temporary database, from just before its creation
PARTIAL="" # the backup, while it is incomplete

# on_exit puts things back after a failure.
on_exit() {
  local status=$?
  set +e
  trap '' INT TERM HUP PIPE
  [[ -z "$PARTIAL" ]] || rm -f -- "$PARTIAL"
  case "$PHASE" in
    stopped)
      complain "the database $DB_NAME has not been replaced"
      if [[ -n "$TMP_DB" ]]; then
        log "removing the temporary database $TMP_DB"
        sql postgres "DROP DATABASE IF EXISTS \"$TMP_DB\" WITH (FORCE)" >/dev/null \
          || complain "WARNING: could not remove it; do it with: sudo -u postgres psql ${DB_PORT:+-p $DB_PORT }-c 'DROP DATABASE \"$TMP_DB\"'"
      fi
      log "starting $SERVICE again, with the old database"
      systemctl reset-failed "$SERVICE" >/dev/null 2>&1
      systemctl start "$SERVICE" \
        || complain "WARNING: could not start $SERVICE; see: journalctl -u $SERVICE"
      ;;
    replacing)
      local psql="sudo -u postgres psql ${DB_PORT:+-p $DB_PORT }-d postgres"
      complain "THE REPLACEMENT DID NOT FINISH. $SERVICE is left stopped and nothing else is removed.
The checked copy of the dump is the database $TMP_DB; the old data is in $BACKUP
Look at the databases with: $psql -c '\\l'
To finish the replacement (run the first command only if $DB_NAME still exists):
  $psql -c 'DROP DATABASE \"$DB_NAME\" WITH (FORCE)'
  $psql -c 'ALTER DATABASE \"$TMP_DB\" RENAME TO \"$DB_NAME\"'
  sudo systemctl start $SERVICE"
      ;;
  esac
  exit "$status"
}

# restrict_dump <dump>: takes the dump away from its group and others.
restrict_dump() {
  local mode
  mode="$(stat -L -c %a -- "$1")" || { log "WARNING: cannot read the permissions of $1"; return 0; }
  (((8#$mode & 8#077) != 0)) || return 0
  if chmod go-rwx -- "$1"; then
    log "the dump had mode $mode; removed the permissions of its group and others"
  else
    log "WARNING: the dump has mode $mode, and its permissions cannot be changed"
  fi
}

# create_temporary_database <dump> <fallback locale> <name>
create_temporary_database() {
  local dump="$1" locale="$2" name="$3" text collate ctype
  text="$(pg_restore --create --schema-only -f - < "$dump")" || die "pg_restore cannot read the dump"
  read_dump_settings "$text"
  valid_encoding "$DUMP_ENCODING" || die "cannot find the encoding of the dump"
  collate="$DUMP_COLLATE"
  ctype="$DUMP_CTYPE"
  if ! valid_locale "$collate" || ! valid_locale "$ctype"; then
    [[ -n "$locale" ]] || die "the dump does not give a usable libc locale; pass one with --locale
(with deploy.sh, set DEPLOY_DB_LOCALE), for example en_US.UTF-8. locale -a lists those of the VM."
    collate="$locale"
    ctype="$locale"
  fi
  local found
  found="$(sql postgres "SELECT 1 FROM pg_database WHERE datname = '$name'")" || die "cannot query PostgreSQL"
  [[ -z "$found" ]] || die "the database $name already exists; it is not touched. Run the script again."
  log "creating the temporary database $name (encoding $DUMP_ENCODING, collate $collate, ctype $ctype)"
  # Set before the creation: the trap of a signal runs as soon as psql returns,
  # and psql can be interrupted after the server has created the database. The
  # name was free, so on_exit does not remove a database that was already there.
  TMP_DB="$name"
  sql postgres "CREATE DATABASE \"$name\" WITH OWNER = \"$DB_USER\" TEMPLATE = template0 ENCODING = '$DUMP_ENCODING' LC_COLLATE = '$collate' LC_CTYPE = '$ctype'" >/dev/null \
    || die "cannot create the temporary database $name.
If the VM lacks the locale, generate it there (dpkg-reconfigure locales) and restart PostgreSQL."
}

# check_restored: the temporary database has the schema, and in it the goose
# table with applied migrations.
check_restored() {
  local found
  found="$(sql "$TMP_DB" "SELECT 1 FROM pg_namespace WHERE nspname = '$DB_SCHEMA'")" \
    || die "cannot check the restored database"
  [[ "$found" == 1 ]] || die "the restored database has no schema $DB_SCHEMA"
  found="$(sql "$TMP_DB" "SELECT 1 FROM pg_tables WHERE schemaname = '$DB_SCHEMA' AND tablename = '$GOOSE_TABLE'")" \
    || die "cannot check the restored database"
  [[ "$found" == 1 ]] || die "the restored database has no table $DB_SCHEMA.$GOOSE_TABLE"
  # Version 0 is the row that goose adds when it creates the table.
  found="$(sql "$TMP_DB" "SELECT count(*) FROM \"$DB_SCHEMA\".$GOOSE_TABLE WHERE version_id > 0 AND is_applied")" \
    || die "cannot check the migrations of the restored database"
  [[ "$found" =~ ^[1-9][0-9]*$ ]] || die "the restored database has no applied migration in $DB_SCHEMA.$GOOSE_TABLE"
  log "the restored database has the schema $DB_SCHEMA and $found applied migrations"
}

# replace_database drops the current database and renames the temporary one. A
# failure that leaves the old one in place keeps PHASE=stopped, so on_exit goes
# back; otherwise nothing is removed.
replace_database() {
  local state
  log "replacing the database $DB_NAME. This is not atomic: the drop and the rename are separate
steps. If they are interrupted, the checked copy is $TMP_DB and the old data is in $BACKUP"
  # Signals wait: the commands inherit that they are ignored.
  trap '' INT TERM HUP
  PHASE=replacing
  if ! sql postgres "DROP DATABASE \"$DB_NAME\" WITH (FORCE)" >/dev/null; then
    # datconnlimit -2 marks a database that a broken drop has left unusable.
    state="$(sql postgres "SELECT CASE WHEN datconnlimit = -2 THEN 'invalid' ELSE 'intact' END FROM pg_database WHERE datname = '$DB_NAME'")" \
      || die "cannot drop the database $DB_NAME, nor find out in which state it is"
    if [[ "$state" == intact ]]; then
      PHASE=stopped
      die "cannot drop the database $DB_NAME"
    fi
    [[ -z "$state" ]] || die "the drop of the database $DB_NAME failed and left it unusable"
    log "WARNING: the drop reported an error, but the database $DB_NAME is gone; going on"
  fi
  sql postgres "ALTER DATABASE \"$TMP_DB\" RENAME TO \"$DB_NAME\"" >/dev/null \
    || die "cannot rename $TMP_DB to $DB_NAME"
  PHASE=""
  TMP_DB=""
}

main() {
  local root="" dump="" locale=""
  while [[ $# -gt 0 ]]; do
    case "$1" in
      --root | --dump | --locale)
        [[ $# -ge 2 && -n "$2" ]] || die "$1 needs a value"
        case "$1" in
          --root) root="$2" ;;
          --dump) dump="$2" ;;
          --locale) locale="$2" ;;
        esac
        shift 2
        ;;
      *) usage ;;
    esac
  done
  [[ -n "$root" && -n "$dump" ]] || usage

  # Preflight: the service is not stopped until all of this holds.
  [[ "$root" == /* ]] || die "--root must be an absolute path"
  root="${root%/}"
  [[ -z "$locale" ]] || valid_locale "$locale" || die "invalid --locale"
  [[ -f "$dump" ]] || die "dump not found: $dump (it must be a file already on this machine)"
  [[ -r "$dump" ]] || die "cannot read the dump $dump"
  [[ -s "$dump" ]] || die "the dump $dump is empty"
  # Absolute, as the clients run from /.
  [[ "$dump" == /* ]] || dump="$PWD/$dump"
  local env_file="$root/shared/.env" backups="$root/backups" command
  [[ -f "$env_file" && -r "$env_file" ]] || die "missing or unreadable $env_file"
  # Before any SQL: these names go into the statements.
  load_database_config "$env_file" || exit 1
  [[ "$(id -u)" == 0 ]] || die "must run as root"
  for command in systemctl runuser psql pg_dump pg_restore; do
    command -v "$command" >/dev/null 2>&1 || die "$command is not installed"
  done
  systemctl cat "$SERVICE" >/dev/null 2>&1 || die "the systemd service $SERVICE is not installed"
  [[ ! -L "$backups" && (-d "$backups" || ! -e "$backups") ]] || die "$backups must be a directory"
  local found
  found="$(sql postgres "SELECT 1 FROM pg_roles WHERE rolname = '$DB_USER'")" || die "cannot query PostgreSQL"
  [[ "$found" == 1 ]] || die "the PostgreSQL role $DB_USER does not exist"
  found="$(sql postgres "SELECT 1 FROM pg_database WHERE datname = '$DB_NAME'")" || die "cannot query PostgreSQL"
  [[ "$found" == 1 ]] || die "the database $DB_NAME does not exist (prepare the VM with bootstrap.sh)"

  trap on_exit EXIT
  trap 'exit 129' HUP
  trap 'exit 130' INT
  trap 'exit 143' TERM
  trap '' PIPE

  local stamp
  stamp="$(date -u +%Y%m%d%H%M%S)" || die "cannot get the time"

  log "stopping $SERVICE"
  # Set first: a failed or interrupted stop may have stopped it.
  PHASE=stopped
  systemctl stop "$SERVICE" || die "cannot stop $SERVICE"

  pg_restore --list < "$dump" >/dev/null \
    || die "pg_restore cannot read $dump (it must be a dump in the custom or tar format, made by
a pg_dump that is not newer than the pg_restore of this machine)"
  restrict_dump "$dump"
  create_temporary_database "$dump" "$locale" "forgearrai_restore_$stamp"
  log "restoring the dump into $TMP_DB"
  # Through stdin: the shell, as root, opens a dump that postgres may not read.
  as_postgres pg_restore --no-owner --role="$DB_USER" --exit-on-error -d "$TMP_DB" < "$dump" \
    || die "pg_restore failed"
  check_restored
  backup_database "$backups" "$DB_NAME-$stamp.dump"
  replace_database

  log "the database $DB_NAME has been replaced with the dump $dump, which is kept
The old database is in $BACKUP
Nothing undoes this restore, not even a failed installation. To go back, restore that backup
(deploy.sh --restore-db with DEPLOY_DB_DUMP=$BACKUP).
$SERVICE is left stopped: install.sh starts it (or: sudo systemctl start $SERVICE)."
}

# Run main unless the file is being sourced. BASH_SOURCE is empty with bash -s.
if [[ "${BASH_SOURCE[0]:-$0}" == "$0" ]]; then
  set -euo pipefail
  main "$@"
fi
