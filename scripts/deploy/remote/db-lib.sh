#!/usr/bin/env bash
# Database functions shared by the scripts of scripts/deploy/remote: parsing of
# DATABASE_URL and of the .env files, running PostgreSQL clients as the
# superuser, and backing a database up.
#
# Sourcing the file only defines functions: it assigns no variable, runs no
# command and writes no file. The variables the functions use (DB_NAME, DB_USER,
# DB_PORT, DB_SCHEMA, BACKUP, DEFAULT_SCHEMA) are declared by the script that
# loads this file, before loading it. That script must also define log and die
# (they print to standard error and exit with status 1, as in restore-db.sh).
# complain is defined here; it starts its messages with SCRIPT_NAME, which the
# loading script declares too.

# complain reports why a function is about to return an error.
complain() {
  echo "${SCRIPT_NAME:-db-lib.sh}: $*" >&2 || true
}

# valid_identifier <name>: a name that can go in SQL between quotes.
valid_identifier() {
  local LC_ALL=C
  [[ "$1" =~ ^[a-z_][a-z0-9_]{0,62}$ ]]
}

# env_value <file> <name>: prints the value of the last setting of name, without
# the quotes around it, or nothing. The file is parsed, never sourced.
env_value() {
  local file="$1" name="$2" line value=""
  while IFS= read -r line || [[ -n "$line" ]]; do
    line="${line%$'\r'}"
    if [[ "$line" =~ ^[[:space:]]*"$name"=(.*)$ ]]; then
      value="${BASH_REMATCH[1]}"
    fi
  done < "$file"
  value="${value#"${value%%[![:space:]]*}"}"
  value="${value%"${value##*[![:space:]]}"}"
  if [[ "$value" =~ ^\"(.*)\"$ || "$value" =~ ^\'(.*)\'$ ]]; then
    value="${BASH_REMATCH[1]}"
  fi
  printf '%s\n' "$value"
}

# parse_database_url <url>: sets DB_NAME, DB_USER and DB_PORT (empty without a
# port in the URL). No message shows any part of the URL, which has a password.
parse_database_url() {
  local url="$1" rest query="" authority path="" hostport host param
  DB_NAME="" DB_USER="" DB_PORT=""
  [[ "$url" =~ ^postgres(ql)?://(.*)$ ]] \
    || { complain "DATABASE_URL must be a postgres:// or postgresql:// URL"; return 1; }
  rest="${BASH_REMATCH[2]}"
  if [[ "$rest" == *\?* ]]; then
    query="${rest#*\?}"
    rest="${rest%%\?*}"
  fi
  authority="${rest%%/*}"
  [[ "$rest" != */* ]] || path="${rest#*/}"
  [[ "$authority" == *@* ]] || { complain "DATABASE_URL has no user"; return 1; }
  DB_USER="${authority%@*}"
  DB_USER="${DB_USER%%:*}"
  hostport="${authority##*@}"
  DB_NAME="$path"
  local bracketed='^\[([^]]*)\](:([0-9]+))?$' plain='^([^]:[]*)(:([0-9]+))?$'
  if [[ "$hostport" =~ $bracketed || "$hostport" =~ $plain ]]; then
    host="${BASH_REMATCH[1]}"
    DB_PORT="${BASH_REMATCH[3]}"
  else
    complain "cannot read the host and port of DATABASE_URL"
    return 1
  fi
  # The SQL runs on this machine: any other server would be the wrong target.
  case "$host" in
    "" | localhost | 127.0.0.1 | ::1) ;;
    *) complain "DATABASE_URL must point to the PostgreSQL of this machine (localhost, 127.0.0.1 or ::1)"; return 1 ;;
  esac
  # These parameters would make the server use another target than the one above.
  local params=()
  IFS='&' read -r -a params <<<"$query"
  for param in "${params[@]}"; do
    case "${param%%=*}" in
      host | hostaddr | port | dbname | database | user | service | *%*)
        complain "DATABASE_URL must not set the target in its query parameters"
        return 1
        ;;
    esac
  done
  valid_identifier "$DB_USER" \
    || { complain "unsafe user name in DATABASE_URL (it must match ^[a-z_][a-z0-9_]{0,62}\$)"; return 1; }
  valid_identifier "$DB_NAME" \
    || { complain "unsafe database name in DATABASE_URL (it must match ^[a-z_][a-z0-9_]{0,62}\$)"; return 1; }
  case "$DB_NAME" in
    postgres | template0 | template1)
      complain "DATABASE_URL names a system database, which is never replaced"
      return 1
      ;;
  esac
}

# load_database_config <env file>: sets DB_NAME, DB_USER, DB_PORT and DB_SCHEMA.
load_database_config() {
  local url
  url="$(env_value "$1" DATABASE_URL)"
  [[ -n "$url" ]] || { complain "$1 has no DATABASE_URL"; return 1; }
  parse_database_url "$url" || return 1
  DB_SCHEMA="$(env_value "$1" FORGEARRAI_DB_SCHEMA)"
  DB_SCHEMA="${DB_SCHEMA:-$DEFAULT_SCHEMA}"
  valid_identifier "$DB_SCHEMA" \
    || { complain "unsafe schema name in FORGEARRAI_DB_SCHEMA (it must match ^[a-z_][a-z0-9_]{0,62}\$)"; return 1; }
}

# as_postgres <command> <argument>...: runs a PostgreSQL client as the
# superuser, on the port of DATABASE_URL. It runs from /, which that user can
# always enter.
as_postgres() {
  local command="$1"
  shift
  local port=()
  [[ -z "$DB_PORT" ]] || port=(-p "$DB_PORT")
  (cd / && runuser -u postgres -- "$command" "${port[@]}" "$@")
}

# sql <database> <statement>: runs it and prints the rows.
sql() {
  as_postgres psql -X -q -t -A -v ON_ERROR_STOP=1 -d "$1" <<<"$2"
}

# backup_database <directory> <file name>: dumps DB_NAME into <directory>/<file
# name> (directory 700, file 600) and sets BACKUP to that path. PARTIAL holds the
# path while the dump is written, so the caller can remove it on failure.
backup_database() {
  local dir="$1" file
  file="$dir/$2"
  install -d -m 700 -o root -g root "$dir" || die "cannot prepare the directory $dir"
  [[ ! -e "$file" && ! -e "$file.partial" ]] || die "the backup $file already exists"
  log "backing up the database $DB_NAME into $file"
  PARTIAL="$file.partial"
  # The shell, as root, writes the file: postgres cannot enter the directory.
  (
    umask 077
    set -o noclobber
    as_postgres pg_dump -Fc -d "$DB_NAME" > "$PARTIAL"
  ) || die "the backup failed"
  chmod 600 "$PARTIAL" || die "cannot protect the backup"
  [[ -s "$PARTIAL" ]] && pg_restore --list < "$PARTIAL" >/dev/null || die "the backup is not a readable dump"
  mv -T "$PARTIAL" "$file" || die "cannot save the backup as $file"
  PARTIAL=""
  BACKUP="$file"
}
