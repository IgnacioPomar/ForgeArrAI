#!/usr/bin/env bash
# Activates a ForgeArrAI package on this machine and checks that it starts.
# Self-contained: copy it to the VM next to the package and run it as root.
# Needs systemd (systemctl, journalctl), curl, sha256sum, and the unit and
# shared/.env that bootstrap.sh creates. The package must contain web/dist,
# bin/server, which must report the version of its VERSION.txt, and
# bin/runner-linux-amd64 (the runner the server offers), which must match
# bin/runner-linux-amd64.sha256 and, on an x86_64 machine, report that version
# too.
#
# Usage: install.sh <tarball> --root R [--backup] [--health-url U]
#                   [--timeout 180] [--interval 5] [--stability 20]
#
#   --root        deployment root, with releases/, shared/.env and current
#   --backup      copy the database with backup-db.sh (next to this script,
#                 with db-lib.sh) once the service is stopped and before the
#                 release is switched; if the copy fails nothing is installed
#                 and the service is started again
#   --health-url  default: http://127.0.0.1:<SERVER_API_PORT>/healthz
#   --timeout     seconds to wait for /healthz to answer 200 "ok"
#   --interval    seconds between checks
#   --stability   seconds the service must then stay active with the same PID
#
# From the stop on it ignores SIGPIPE, so a lost SSH session does not stop it
# halfway. If it ends (failure, INT, TERM or HUP) before asking for the start of
# the installation, it starts the service again.
#
# It exits with 0 only when both checks pass. It never rolls back: on failure it
# prints the logs of the service and the command that goes back to the previous
# version.
set -euo pipefail

SERVICE=forgearrai

log() {
  echo "==> $*" >&2 || true
}

die() {
  echo "install.sh: $*" >&2 || true
  exit 1
}

usage() {
  die "usage: install.sh <tarball> --root R [--backup] [--health-url U] [--timeout 180] [--interval 5] [--stability 20]"
}

tarball=""
root=""
health_url=""
timeout=180
interval=5
stability=20
backup=""
while [[ $# -gt 0 ]]; do
  case "$1" in
    --backup)
      backup=1
      shift
      ;;
    --root | --health-url | --timeout | --interval | --stability)
      [[ $# -ge 2 && -n "$2" ]] || die "$1 needs a value"
      case "$1" in
        --root) root="$2" ;;
        --health-url) health_url="$2" ;;
        --timeout) timeout="$2" ;;
        --interval) interval="$2" ;;
        --stability) stability="$2" ;;
      esac
      shift 2
      ;;
    -*) usage ;;
    *)
      [[ -z "$tarball" ]] || usage
      tarball="$1"
      shift
      ;;
  esac
done
[[ -n "$tarball" && -n "$root" ]] || usage
[[ "$timeout" =~ ^(0|[1-9][0-9]*)$ ]] || die "--timeout must be a number of seconds"
[[ "$interval" =~ ^[1-9][0-9]*$ ]] || die "--interval must be a positive number of seconds"
[[ "$stability" =~ ^(0|[1-9][0-9]*)$ ]] || die "--stability must be a number of seconds"
[[ "$root" == /* ]] || die "--root must be an absolute path"
root="${root%/}"
releases="$root/releases"
current="$root/current"
env_file="$root/shared/.env"

# port_from_env prints SERVER_API_PORT of the environment file. The file is
# parsed, never sourced. Without a value it prints the default of the server.
port_from_env() {
  local line value=""
  while IFS= read -r line || [[ -n "$line" ]]; do
    if [[ "$line" =~ ^[[:space:]]*SERVER_API_PORT=(.*)$ ]]; then
      value="${BASH_REMATCH[1]}"
    fi
  done < "$env_file"
  value="${value#"${value%%[![:space:]]*}"}"
  value="${value%"${value##*[![:space:]]}"}"
  if [[ "$value" =~ ^\"(.*)\"$ || "$value" =~ ^\'(.*)\'$ ]]; then
    value="${BASH_REMATCH[1]}"
  fi
  echo "${value:-8080}"
}

# Preflight: nothing is stopped or changed until all of this holds.
[[ "$(id -u)" == 0 ]] || die "must run as root"
[[ -f "$tarball" ]] || die "package not found: $tarball"
[[ -d "$releases" ]] || die "missing directory $releases"
[[ -f "$env_file" ]] || die "missing $env_file"
command -v curl >/dev/null 2>&1 || die "curl is not installed"
command -v sha256sum >/dev/null 2>&1 || die "sha256sum is not installed"
script_dir="$(dirname "${BASH_SOURCE[0]}")"
if [[ -n "$backup" ]]; then
  [[ -f "$script_dir/backup-db.sh" && -f "$script_dir/db-lib.sh" ]] \
    || die "--backup needs backup-db.sh and db-lib.sh next to install.sh (in $script_dir)"
fi
systemctl cat "$SERVICE" >/dev/null 2>&1 || die "the systemd service $SERVICE is not installed"
[[ -L "$current" || ! -e "$current" ]] || die "$current exists and is not a symlink"
if [[ -z "$health_url" ]]; then
  port="$(port_from_env)"
  [[ "$port" =~ ^[1-9][0-9]{0,4}$ ]] && ((port <= 65535)) || die "invalid SERVER_API_PORT in $env_file"
  health_url="http://127.0.0.1:$port/healthz"
fi

# Staging lives in releases/, so the final move is a rename on one filesystem.
staging="$(mktemp -d "$releases/.staging.XXXXXXXX")"
trap 'rm -rf "$staging"' EXIT
mkdir "$staging/unpack"
tar -xzf "$tarball" -C "$staging/unpack" --no-same-owner || die "cannot unpack $tarball"

shopt -s nullglob dotglob
entries=("$staging/unpack"/*)
shopt -u nullglob dotglob
[[ ${#entries[@]} -eq 1 && -d "${entries[0]}" && ! -L "${entries[0]}" ]] \
  || die "invalid package: it must hold a single directory"
package="${entries[0]}"
[[ -f "$package/VERSION.txt" ]] || die "invalid package: missing VERSION.txt"
version="$(sed -n 's/^version: //p' "$package/VERSION.txt")"
# The version names a directory under releases/.
[[ "$version" =~ ^[0-9A-Za-z][0-9A-Za-z.+_-]*$ ]] || die "invalid package: bad version in VERSION.txt"
[[ "${package##*/}" == "forgearrai-$version" ]] \
  || die "invalid package: its directory is not forgearrai-$version"
[[ -f "$package/web/dist/index.html" ]] || die "invalid package: missing web/dist/index.html"
[[ -f "$package/bin/server" && -x "$package/bin/server" ]] \
  || die "invalid package: missing executable bin/server"
runner="$package/bin/runner-linux-amd64"
[[ -f "$runner" && -x "$runner" ]] \
  || die "invalid package: missing executable bin/runner-linux-amd64"
[[ -f "$runner.sha256" ]] || die "invalid package: missing bin/runner-linux-amd64.sha256"
# Only the hash is read: the file name that follows it is not trusted.
expected=""
read -r expected _ < "$runner.sha256" || true
actual="$(sha256sum < "$runner")" || die "cannot compute the sha256 of bin/runner-linux-amd64"
[[ "$expected" == "${actual%% *}" ]] \
  || die "invalid package: bin/runner-linux-amd64 does not match its sha256"
# The service user must be able to read the release, whatever the umask.
chmod -R u=rwX,go=rX "$package"
reported="$("$package/bin/server" --version)" || die "invalid package: bin/server --version failed"
[[ "$reported" == "$version" ]] \
  || die "invalid package: bin/server is version '$reported', VERSION.txt says '$version'"
# The runner is amd64 even for an arm64 server, which cannot run it.
machine="$(uname -m)" || die "uname -m failed"
if [[ "$machine" == x86_64 ]]; then
  reported="$("$runner" version)" || die "invalid package: bin/runner-linux-amd64 version failed"
  [[ "$reported" == "$version" ]] \
    || die "invalid package: bin/runner-linux-amd64 is version '$reported', VERSION.txt says '$version'"
fi

release="$releases/$version"
previous=""
rollback_note="there is no previous version"
if [[ -L "$current" ]]; then
  previous="$(readlink "$current")"
  if [[ ! -d "$current" ]]; then
    rollback_note="the previous target of current ($previous) does not exist"
    previous=""
  elif [[ "$current" -ef "$release" ]]; then
    rollback_note="the previous version was $version too, and its files have been replaced"
    previous=""
  fi
fi

# The name of the release that current points to, for the name of the backup.
previous_name=none
if [[ -L "$current" ]]; then
  previous_name="$(basename "$(readlink "$current")")"
  [[ "$previous_name" =~ ^[0-9A-Za-z][0-9A-Za-z.+_-]*$ ]] || previous_name=unknown
fi
# The path of the copy of the database, once made.
backup_file=""

# unit_property prints a property of the service, or nothing if it cannot.
unit_property() {
  systemctl show -p "$1" --value "$SERVICE" 2>/dev/null || true
}

# restart_service starts the service and warns if it does not stay active.
restart_service() {
  systemctl reset-failed "$SERVICE" >/dev/null 2>&1 || true
  systemctl start "$SERVICE" || true
  local state
  state="$(unit_property ActiveState)"
  [[ "$state" == active ]] || log "WARNING: $SERVICE is not active (state '${state:-unknown}'); see: journalctl -u $SERVICE"
}

# Set from just before the stop until the start of the installation has been
# asked for: leaving in between must not leave the service stopped.
stopped=""

# on_exit runs when the script ends, for any reason, once the service is going
# to be stopped.
on_exit() {
  set +e
  trap '' INT TERM HUP PIPE
  if [[ -n "$stopped" ]]; then
    # A reinstall interrupted between its two moves: put the old release back.
    [[ ! -e "$staging/replaced" || -e "$release" ]] || mv -T "$staging/replaced" "$release"
    rm -f "$current.tmp"
    log "starting $SERVICE again, so that it is not left stopped"
    restart_service
  fi
  rm -rf "$staging"
}

# fail_deploy reports why the deployment failed and how to go back, and exits.
fail_deploy() {
  set +e # a lost output must not cut the report short
  {
    echo "install.sh: deployment of $version failed: $1"
    if [[ -n "$backup_file" ]]; then
      echo "Database backup (made before the installation, kept): $backup_file"
      echo "To restore it, see the section 'Vuelta atrás' of doc/despliegue.md."
    fi
    echo "--- last 50 log lines of $SERVICE ---"
    journalctl -u "$SERVICE" -n 50 --no-pager 2>&1 || echo "(journalctl failed)"
    echo "---"
    if [[ -n "$previous" ]]; then
      echo "No rollback was done. To go back to the previous version, run:"
      printf '  sudo ln -sfn %q %q && sudo mv -T %q %q && sudo systemctl reset-failed %s && sudo systemctl restart %s\n' \
        "$previous" "$current.tmp" "$current.tmp" "$current" "$SERVICE" "$SERVICE"
      echo "WARNING: the rollback does not undo the database migrations applied by $version."
    else
      echo "No rollback command: $rollback_note."
    fi
  } >&2
  exit 1
}

# A lost output (a closed SSH session) must not kill the script while the
# service is stopped: writes fail instead, and log tolerates that. A signal ends
# the script through on_exit, which starts the service again.
trap '' PIPE
trap on_exit EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

log "stopping $SERVICE"
# Set first: a failed or interrupted stop may have stopped it.
stopped=1
systemctl stop "$SERVICE" || fail_deploy "cannot stop the service"

if [[ -n "$backup" ]]; then
  log "backing up the database"
  if ! backup_file="$(bash "$script_dir/backup-db.sh" --root "$root" --label "$previous_name-to-$version")" \
    || [[ -z "$backup_file" ]]; then
    backup_file=""
    log "the database backup failed; starting $SERVICE again"
    restart_service
    stopped=""
    die "the database backup failed: nothing was installed (no se ha instalado nada); current is unchanged"
  fi
  echo "Database backup: $backup_file" >&2 || true
fi

log "installing $release"
if [[ -e "$release" ]]; then
  log "replacing the installed release $version"
  # The old copy is removed with the staging directory.
  mv -T "$release" "$staging/replaced" || fail_deploy "cannot remove the old $release"
fi
mv -T "$package" "$release" || fail_deploy "cannot move the package to $release"
# A rename over the old link, so current always points to some release.
ln -sfn "releases/$version" "$current.tmp" || fail_deploy "cannot create $current.tmp"
mv -T "$current.tmp" "$current" || fail_deploy "cannot update $current"

log "starting $SERVICE"
# Clears an earlier failed state and its start limit.
systemctl reset-failed "$SERVICE" || log "WARNING: systemctl reset-failed failed"
started=0
systemctl start "$SERVICE" || started=$?
stopped=""
((started == 0)) || fail_deploy "cannot start the service"

# Phase 1: wait until /healthz answers 200 with the body "ok".
log "waiting up to ${timeout}s for $health_url"
deadline=$((SECONDS + timeout))
while true; do
  [[ "$(unit_property ActiveState)" != failed ]] || fail_deploy "the service entered the failed state"
  rm -f "$staging/health"
  status="$(curl -s --noproxy '*' --max-time 5 -o "$staging/health" -w '%{http_code}' "$health_url")" || status=000
  if [[ "$status" == 200 && "$(cat "$staging/health" 2>/dev/null)" == ok ]]; then
    break
  fi
  ((SECONDS < deadline)) \
    || fail_deploy "/healthz did not answer 200 'ok' within ${timeout}s (last HTTP status $status)"
  sleep "$interval"
done

# Phase 2: the same process must stay active; a new PID means it restarted.
log "healthy; checking stability for ${stability}s"
pid="$(unit_property MainPID)"
[[ "$pid" =~ ^[1-9][0-9]*$ ]] || fail_deploy "the service has no main process"
elapsed=0
while true; do
  state="$(unit_property ActiveState)"
  [[ "$state" == active ]] || fail_deploy "the service is not active (state '$state')"
  now="$(unit_property MainPID)"
  [[ "$now" == "$pid" ]] \
    || fail_deploy "the service restarted: MainPID changed from $pid to '$now'"
  ((elapsed < stability)) || break
  step=$((stability - elapsed < interval ? stability - elapsed : interval))
  sleep "$step"
  elapsed=$((elapsed + step))
done

log "deployed $version (previous: ${previous:-none})"
