#!/usr/bin/env bash
# Copies the database of ForgeArrAI into <root>/backups/ before a deployment.
# It needs db-lib.sh next to it: copy both to the VM and run it as root.
# install.sh --backup runs it with the service stopped.
#
# Usage: backup-db.sh --root R --label L
#
#   --root   deployment root, with shared/.env
#   --label  text for the name of the file: letters, digits and . + _ -
#
# It writes <root>/backups/predeploy-<UTC timestamp>-<label>.dump with pg_dump
# in the custom format (directory 700, file 600), first as <file>.partial and
# renamed once pg_restore --list can read it. It never overwrites a file, and it
# removes the partial one on failure. The database and the user come from
# DATABASE_URL of <root>/shared/.env (see db-lib.sh); the file is parsed, never
# sourced. It does not stop or start the service.
#
# It prints the path of the copy as the only line of standard output; the rest
# goes to standard error. Backups are never removed.

# Variables used by the database functions of db-lib.sh (declared before it is
# loaded, so that loading it only defines functions).
SCRIPT_NAME=backup-db.sh
DEFAULT_SCHEMA=forgearrai
DB_NAME=""
DB_USER=""
DB_PORT=""
DB_SCHEMA=""
BACKUP=""
PARTIAL=""

log() {
  echo "==> $*" >&2 || true
}

die() {
  echo "backup-db.sh: $*" >&2 || true
  exit 1
}

# With bash -s there is no file path, and the current directory must not be
# searched (it runs as root).
if [[ -z "${BASH_SOURCE[0]:-}" ]]; then
  echo "backup-db.sh: read from stdin; run this file from its path, with db-lib.sh next to it" >&2
  exit 1
fi
SCRIPT_DIR="$(dirname "${BASH_SOURCE[0]}")"
if [[ ! -f "$SCRIPT_DIR/db-lib.sh" ]]; then
  echo "backup-db.sh: db-lib.sh must be next to backup-db.sh (it is not in $SCRIPT_DIR); copy both files and run this file" >&2
  exit 1
fi
# shellcheck source=scripts/deploy/remote/db-lib.sh
source "$SCRIPT_DIR/db-lib.sh"

usage() {
  die "usage: backup-db.sh --root R --label L"
}

# on_exit removes the incomplete dump after a failure or a signal.
on_exit() {
  trap '' INT TERM HUP PIPE
  [[ -z "$PARTIAL" ]] || rm -f -- "$PARTIAL"
}

main() {
  local root="" label=""
  while [[ $# -gt 0 ]]; do
    case "$1" in
      --root | --label)
        [[ $# -ge 2 && -n "$2" ]] || die "$1 needs a value"
        case "$1" in
          --root) root="$2" ;;
          --label) label="$2" ;;
        esac
        shift 2
        ;;
      *) usage ;;
    esac
  done
  [[ -n "$root" && -n "$label" ]] || usage
  [[ "$root" == /* ]] || die "--root must be an absolute path"
  root="${root%/}"
  local LC_ALL=C
  [[ "$label" =~ ^[0-9A-Za-z][0-9A-Za-z.+_-]{0,200}$ ]] || die "invalid --label (letters, digits and . + _ - only)"
  local env_file="$root/shared/.env" backups="$root/backups"
  [[ -f "$env_file" ]] || die "missing $env_file"

  load_database_config "$env_file" || exit 1
  [[ "$(id -u)" == 0 ]] || die "must run as root"
  local command
  for command in runuser psql pg_dump pg_restore; do
    command -v "$command" >/dev/null 2>&1 || die "$command is not installed"
  done
  [[ ! -L "$backups" && (-d "$backups" || ! -e "$backups") ]] || die "$backups must be a directory"
  local found
  found="$(sql postgres "SELECT 1 FROM pg_database WHERE datname = '$DB_NAME'")" || die "cannot query PostgreSQL"
  [[ "$found" == 1 ]] || die "the database $DB_NAME does not exist (prepare the VM with bootstrap.sh)"

  trap on_exit EXIT
  trap 'exit 129' HUP
  trap 'exit 130' INT
  trap 'exit 143' TERM
  trap '' PIPE

  local stamp
  stamp="$(date -u +%Y%m%dT%H%M%SZ)" || die "cannot get the time"
  backup_database "$backups" "predeploy-$stamp-$label.dump"
  printf '%s\n' "$BACKUP"
}

# Run main unless the file is being sourced. BASH_SOURCE is empty with bash -s.
if [[ "${BASH_SOURCE[0]:-$0}" == "$0" ]]; then
  set -euo pipefail
  main "$@"
fi
