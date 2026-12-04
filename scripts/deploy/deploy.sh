#!/usr/bin/env bash
# Deploys ForgeArrAI to the test or the production VM with one command: preliminary checks, tests,
# build, copy, installation (remote/install.sh) and result.
#
# Usage: scripts/deploy/deploy.sh --env test|prod [options]
#
#   --env test|prod   required: the environment to act on. Its configuration is
#                     scripts/deploy/<env>.env, and the VM must be marked with the
#                     same environment (shared/environment, written by --bootstrap)
#   --confirm <host>  needed in prod when there is no terminal to ask in: it must
#                     be exactly DEPLOY_HOST. In a terminal, prod asks for the
#                     host instead. test never asks
#   --skip-tests      do not run the tests (not valid in prod)
#   --skip-build      deploy the newest package of dist/; runs no tests either
#                     (not valid in prod)
#   --tarball <file>  deploy that package; implies --skip-build (not valid in
#                     prod: there, only --rollback takes a package already built)
#   --rollback <file> install a package already built, to go back to an older
#                     version, in either environment. It prints the version and
#                     the commit of the package before the confirmation, and
#                     runs no tests and no git checks. The database and its
#                     migrations are NOT touched: an older version may not work
#                     with a database that is already migrated. Not valid with
#                     --skip-tests, --skip-build, --tarball, --restore-db or
#                     --bootstrap
#   --bootstrap       prepare the VM (remote/bootstrap.sh), mark it with --env
#                     and stop: no tests, build or installation
#   --restore-db      replace the database of the VM with the dump of
#                     DEPLOY_DB_DUMP (remote/restore-db.sh) before the
#                     installation; not valid with --bootstrap. The replacement
#                     is not atomic and is not undone if the installation fails
#                     (see the limits in remote/restore-db.sh)
#   --backup-db       copy the database on the VM into <root>/backups/ (file
#                     predeploy-<UTC>-<old>-to-<new>.dump, remote/backup-db.sh)
#                     with the service stopped and before the new version is
#                     activated; if the copy fails nothing is installed. Without
#                     it a warning says that no copy is made. Not valid with
#                     --bootstrap or --restore-db (the latter makes its own
#                     backup of the database it replaces)
#   -h, --help        print this help
#
# Configuration: exported variables, or else scripts/deploy/<env>.env (see
# test.env.example and prod.env.example; it is parsed, never sourced).
#
#   DEPLOY_HOST        required: host name, IP address or ssh alias of the VM
#   DEPLOY_USER        required: user with sudo without a password
#   DEPLOY_PORT        SSH port (22)
#   DEPLOY_SSH_KEY     path of a private key file for ssh -i
#   DEPLOY_SSH_PUBKEY  path of a public key file: use only that identity of the
#                      ssh agent. Not valid with DEPLOY_SSH_KEY
#   DEPLOY_ROOT        deployment root on the VM (/opt/forgearrai)
#   DEPLOY_APP_PORT    HTTP port of the server on the VM (28100)
#   DEPLOY_PUBLIC_URL  outside URL of the VM (http://<host>:<app port>)
#   DEPLOY_DB_DUMP     with --restore-db, required: absolute path on the VM of a
#                      dump (pg_dump -Fc or -Ft) already there; never deleted
#   DEPLOY_DB_LOCALE   with --restore-db: locale of the new database, when the
#                      dump does not give one
#   DEPLOY_LOCK_TIMEOUT seconds to wait for the VM to confirm the lock (30)
#
# Without DEPLOY_SSH_KEY a running ssh agent with an identity is needed. The
# agent is forwarded to the VM (ssh -A).
#
# Needs on this machine: ssh, ssh-add, scp (rsync is optional), and go and npm
# for the tests and the build. On the VM: Debian or Ubuntu with systemd, and
# sudo without a password for DEPLOY_USER. The guide is doc/despliegue.md.
#
# In prod, a build is only made from the branch main with a clean working tree
# (nothing uncommitted, nothing untracked) and a version without -SNAPSHOT, and
# only after all the tests have passed, including the database ones
# (run-tests.sh --require-db: DATABASE_URL is needed, and it must not be the
# database of the platform or the one of DEPLOY_HOST). prod refuses
# --restore-db, --skip-tests, --skip-build and --tarball (without --rollback)
# with status 2, before connecting.
#
# Before any change, it prints the target: environment, user@host:port, root, URL
# and action. It refuses to go on if the VM is marked with another environment.
#
# Lock: right after checking the access, and before anything is changed (marker
# check, bootstrap, tests, copy, restoration, installation: --rollback too), it
# takes a lock on the VM. It keeps an ssh session open that runs
# sudo flock -n /run/lock/forgearrai-deploy.lock, and writes who holds it to
# /run/lock/forgearrai-deploy.info. If another run holds it, it prints that and
# exits with 1 at once. The lock is freed when this script ends, fails, is
# interrupted or killed, or loses the connection. The VM needs flock (util-linux).
#
# It exits with 0 on success, 2 on wrong arguments and 1 on any other failure.
set -euo pipefail

# shellcheck source=scripts/deploy/lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
ROOT="$(root)"
SCRIPTS="$ROOT/scripts/deploy"

# usage prints the comment at the top of this file.
usage() {
  local line
  {
    read -r line # the shebang
    while IFS= read -r line && [[ "$line" == \#* ]]; do
      line="${line#\#}"
      printf '%s\n' "${line# }"
    done
  } < "$SCRIPTS/deploy.sh"
}

# bad_args <message>: explains a wrong command line and exits with status 2.
bad_args() {
  {
    echo "deploy.sh: $1"
    echo
    usage
  } >&2
  exit 2
}

skip_tests=""
skip_build=""
tarball=""
bootstrap=""
restore_db=""
backup_db=""
environment=""
confirm=""
rollback=""
package_info=""
skip_build_flag=""
tarball_flag=""

parse_args() {
  while [[ $# -gt 0 ]]; do
    case "$1" in
      --skip-tests) skip_tests=1 ;;
      --skip-build) skip_build=1 skip_build_flag=1 ;;
      --tarball)
        [[ $# -ge 2 && -n "$2" && "$2" != -* ]] || bad_args "--tarball needs a file"
        tarball="$2"
        skip_build=1
        tarball_flag=1
        shift
        ;;
      --env)
        [[ $# -ge 2 && ( "$2" == test || "$2" == prod ) ]] || bad_args "--env needs test or prod"
        environment="$2"
        shift
        ;;
      --confirm)
        [[ $# -ge 2 && -n "$2" && "$2" != -* ]] || bad_args "--confirm needs the host"
        confirm="$2"
        shift
        ;;
      --rollback)
        [[ $# -ge 2 && -n "$2" && "$2" != -* ]] || bad_args "--rollback needs a package file"
        rollback=1
        tarball="$2"
        skip_build=1
        shift
        ;;
      --bootstrap) bootstrap=1 ;;
      --restore-db) restore_db=1 ;;
      --backup-db) backup_db=1 ;;
      -h | --help)
        usage
        exit 0
        ;;
      *) bad_args "unknown argument: $1" ;;
    esac
    shift
  done
  [[ -n "$environment" ]] || bad_args "--env test|prod is required"
  [[ -z "$bootstrap" || -z "$restore_db" ]] || bad_args "--restore-db cannot be used with --bootstrap"
  [[ -z "$bootstrap" || -z "$backup_db" ]] || bad_args "--backup-db cannot be used with --bootstrap"
  [[ -z "$restore_db" || -z "$backup_db" ]] || bad_args "--backup-db cannot be used with --restore-db (restore-db.sh already backs up the database it replaces)"
  if [[ -n "$rollback" ]]; then
    [[ -z "$skip_tests" && -z "$skip_build_flag" && -z "$tarball_flag" && -z "$restore_db" && -z "$bootstrap" ]] \
      || bad_args "--rollback cannot be used with --skip-tests, --skip-build, --tarball, --restore-db or --bootstrap"
  fi
  if [[ "$environment" == prod ]]; then
    [[ -z "$restore_db" ]] || bad_args "--restore-db is not allowed in prod"
    [[ -z "$skip_tests" ]] || bad_args "--skip-tests is not allowed in prod"
    [[ -z "$skip_build_flag" ]] || bad_args "--skip-build is not allowed in prod"
    [[ -z "$tarball_flag" ]] || bad_args "--tarball is not allowed in prod; use --rollback <package> for a package already built"
  fi
}

# expand_home <path>: replaces a leading ~/, which no shell has expanded when
# the value comes from the configuration file.
expand_home() {
  local path="$1" prefix='~/'
  if [[ "$path" == "$prefix"* ]]; then
    path="$HOME/${path#"$prefix"}"
  fi
  printf '%s\n' "$path"
}

# load_config reads and checks the configuration. Values are matched against a
# pattern before any other use, in particular before arithmetic, which would run
# commands hidden in them.
load_config() {
  load_env_file "$SCRIPTS/$environment.env"

  local missing=()
  [[ -n "${DEPLOY_HOST:-}" ]] || missing+=(DEPLOY_HOST)
  [[ -n "${DEPLOY_USER:-}" ]] || missing+=(DEPLOY_USER)
  [[ ${#missing[@]} -eq 0 ]] || die "missing configuration: ${missing[*]}
Either export the variables, or copy scripts/deploy/$environment.env.example to
scripts/deploy/$environment.env and set them there."

  DEPLOY_PORT="${DEPLOY_PORT:-22}"
  DEPLOY_ROOT="${DEPLOY_ROOT:-/opt/forgearrai}"
  DEPLOY_APP_PORT="${DEPLOY_APP_PORT:-28100}"
  DEPLOY_SSH_KEY="$(expand_home "${DEPLOY_SSH_KEY:-}")"
  DEPLOY_SSH_PUBKEY="$(expand_home "${DEPLOY_SSH_PUBKEY:-}")"

  # Neither may start with -, which ssh would take as an option.
  [[ "$DEPLOY_HOST" =~ ^[A-Za-z0-9_][A-Za-z0-9._-]*$ || "$DEPLOY_HOST" =~ ^[0-9A-Fa-f]*:[0-9A-Fa-f:.]+$ ]] \
    || die "invalid DEPLOY_HOST: it must be a host name or an IP address, without user, port or brackets"
  [[ "$DEPLOY_USER" =~ ^[A-Za-z0-9_][A-Za-z0-9._-]*$ ]] || die "invalid DEPLOY_USER"
  local name
  for name in DEPLOY_PORT DEPLOY_APP_PORT; do
    [[ "${!name}" =~ ^[1-9][0-9]{0,4}$ ]] && ((${!name} <= 65535)) \
      || die "invalid $name: it must be a port number"
  done
  # The same rule as bootstrap.sh.
  [[ "$DEPLOY_ROOT" =~ ^/[A-Za-z0-9._/+-]+$ ]] \
    || die "invalid DEPLOY_ROOT: it must be an absolute path other than /, with only letters, digits and . _ + - /"

  # An IPv6 address goes between brackets in URLs and in copy destinations.
  host_part="$DEPLOY_HOST"
  [[ "$DEPLOY_HOST" != *:* ]] || host_part="[$DEPLOY_HOST]"
  public_url="${DEPLOY_PUBLIC_URL:-http://$host_part:$DEPLOY_APP_PORT}"
  [[ "$public_url" =~ ^https?://[^[:space:]]+$ ]] \
    || die "invalid DEPLOY_PUBLIC_URL (it must start with http:// or https:// and have no spaces)"
}

# check_restore_config checks the configuration of --restore-db.
check_restore_config() {
  [[ -n "${DEPLOY_DB_DUMP:-}" ]] || die "--restore-db needs DEPLOY_DB_DUMP: the path on the VM of a dump already there"
  # Absolute: the directory of the remote command is not a choice of the caller.
  [[ "$DEPLOY_DB_DUMP" == /* ]] || die "invalid DEPLOY_DB_DUMP: it must be an absolute path on the VM"
  # The same rule as restore-db.sh.
  [[ -z "${DEPLOY_DB_LOCALE:-}" || "$DEPLOY_DB_LOCALE" =~ ^[A-Za-z0-9][A-Za-z0-9_.@-]{0,63}$ ]] \
    || die "invalid DEPLOY_DB_LOCALE: it must be a locale name, such as en_US.UTF-8"
}

# describe_action prints what this run would do.
describe_action() {
  if [[ -n "$bootstrap" ]]; then
    echo "prepare the VM and mark it as $environment (bootstrap)"
    return
  fi
  local text="deploy"
  if [[ -n "$rollback" ]]; then
    text="roll back to the package $tarball (no tests, no git checks; database untouched)"
  elif [[ -n "$tarball" ]]; then
    text+=" the package $tarball"
  elif [[ -n "$skip_build" ]]; then
    text+=" the newest package of dist/"
  elif [[ -n "$skip_tests" ]]; then
    text+=": build and install, without tests"
  else
    text+=": tests, build and install"
  fi
  [[ -z "$restore_db" ]] || text+=", replacing the database with $DEPLOY_DB_DUMP"
  [[ -z "$backup_db" ]] || text+=", with a database backup"
  echo "$text"
}

# print_target prints the target of this run. It runs before any command that
# touches the VM.
print_target() {
  echo "Target:"
  echo "  environment: $environment"
  echo "  VM:          $DEPLOY_USER@$DEPLOY_HOST:$DEPLOY_PORT"
  echo "  root:        $DEPLOY_ROOT"
  echo "  URL:         $public_url"
  echo "  action:      $(describe_action)"
  [[ -z "$package_info" ]] || echo "$package_info"
}

# confirm_target: in prod, nothing goes on unless the host is typed in a
# terminal, or given with --confirm. test never asks.
confirm_target() {
  [[ "$environment" == prod ]] || return 0
  if [[ -n "$confirm" ]]; then
    [[ "$confirm" == "$DEPLOY_HOST" ]] \
      || die "--confirm $confirm is not DEPLOY_HOST ($DEPLOY_HOST); nothing was changed"
    return 0
  fi
  [[ -t 0 && -t 2 ]] || die "this is PRODUCTION and there is no terminal to ask in.
Confirm with --confirm $DEPLOY_HOST; nothing was changed."
  local answer=""
  printf 'This is PRODUCTION. Type the host (%s) to go on: ' "$DEPLOY_HOST" >&2
  IFS= read -r answer || answer=""
  [[ "$answer" == "$DEPLOY_HOST" ]] || die "not confirmed; nothing was changed"
}

# check_git_state: in prod, a build only comes from main, with a clean tree and
# a version that is not a SNAPSHOT. It runs before anything is built.
check_git_state() {
  [[ "$environment" == prod && -z "$bootstrap" && -z "$skip_build" ]] || return 0
  local branch status version
  branch="$(git -C "$ROOT" symbolic-ref --short HEAD 2>/dev/null)" \
    || die "prod: cannot tell the git branch (detached HEAD?); nothing was built or deployed"
  [[ "$branch" == main ]] || die "prod is only deployed from main, and this is '$branch'; nothing was built or deployed"
  status="$(git -C "$ROOT" status --porcelain)" || die "prod: git status failed; nothing was built or deployed"
  [[ -z "$status" ]] || die "prod needs a clean working tree (nothing uncommitted or untracked); nothing was built or deployed.
$status"
  version="$("$SCRIPTS/version.sh")" || die "prod: cannot compute the version"
  [[ "$version" != *-SNAPSHOT* ]] || die "prod: the version $version is a SNAPSHOT; nothing was built or deployed"
}

# read_package_info: with --rollback, reads the version and the commit of the
# package (select_package has checked that it is readable).
read_package_info() {
  [[ -n "$rollback" ]] || return 0
  local text version commit
  text="$(tar -xzOf "$package" --wildcards '*/VERSION.txt' 2>/dev/null)" \
    || die "--rollback: $package has no VERSION.txt; it is not a package of this platform"
  version="$(sed -n 's/^version: //p' <<<"$text" | head -n 1)"
  commit="$(sed -n 's/^commit: //p' <<<"$text" | head -n 1)"
  [[ -n "$version" ]] || die "--rollback: the VERSION.txt of $package has no version"
  package_info="  package:     ${package##*/}
  version:     $version
  commit:      ${commit:-unknown}
  WARNING:     the database and its migrations are NOT touched; an older version
               may not work with a database that is already migrated"
}

# check_keys checks the local side of the authentication.
check_keys() {
  [[ -z "$DEPLOY_SSH_KEY" || -z "$DEPLOY_SSH_PUBKEY" ]] \
    || die "set only one of DEPLOY_SSH_KEY and DEPLOY_SSH_PUBKEY"
  local name
  for name in DEPLOY_SSH_KEY DEPLOY_SSH_PUBKEY; do
    [[ -z "${!name}" ]] || [[ -f "${!name}" && -r "${!name}" ]] \
      || die "$name: cannot read the file ${!name}"
  done
  if [[ -z "$DEPLOY_SSH_KEY" ]]; then
    ssh-add -l >/dev/null 2>&1 || die "the ssh agent is not reachable or has no identities.
Load your key with ssh-add (in a dev container, check that the agent is forwarded;
ssh-add -l must list it), or set DEPLOY_SSH_KEY."
  fi
}

# select_package sets package to the file to deploy when nothing is built.
select_package() {
  if [[ -n "$tarball" ]]; then
    [[ -f "$tarball" && -r "$tarball" ]] || die "--tarball: cannot read the file $tarball"
    # Absolute, so rsync and scp never take a colon in it for a remote host.
    package="$(CDPATH="" cd -- "$(dirname -- "$tarball")" && pwd -P)/${tarball##*/}"
    return
  fi
  local file
  for file in "$ROOT"/dist/forgearrai-*.tar.gz; do
    [[ -f "$file" ]] || continue
    [[ -n "$package" && ! "$file" -nt "$package" ]] || package="$file"
  done
  [[ -n "$package" ]] || die "--skip-build: there is no package in $ROOT/dist; run without --skip-build"
}

# remote <word>...: runs a command on the VM.
remote() {
  ssh "${SSH_OPTS[@]}" -- "$DEPLOY_USER@$DEPLOY_HOST" "$(remote_q "$@")" </dev/null
}

# check_vm checks the access to the VM and sets arch to its GOARCH.
check_vm() {
  log "checking the access to $DEPLOY_USER@$DEPLOY_HOST"
  remote true || die "cannot connect with ssh to $DEPLOY_USER@$DEPLOY_HOST, port $DEPLOY_PORT.
Check DEPLOY_HOST, DEPLOY_USER, DEPLOY_PORT and the key (see the message of ssh above).
BatchMode is on, so ssh never asks for a password or a passphrase."
  remote sudo -n true || die "$DEPLOY_USER cannot use sudo without a password on the VM.
Allow it there, for example with a NOPASSWD rule added with visudo."
  local machine
  machine="$(remote uname -m)" || die "cannot get the architecture of the VM"
  case "$machine" in
    x86_64 | amd64) arch=amd64 ;;
    aarch64 | arm64) arch=arm64 ;;
    *) die "unsupported architecture of the VM: '$machine' (supported: x86_64 and aarch64)" ;;
  esac
}

# check_marker checks that the VM is marked with the environment of --env. It
# only reads. With --bootstrap, a VM without marker (or without root) is the
# case it is there to fix.
check_marker() {
  local state
  # sudo: shared/ is not open to the login user.
  state="$(remote sudo -n sh -c 'if [ -f "$1/shared/environment" ]; then printf "marker:"; cat "$1/shared/environment"; elif [ -e "$1" ]; then echo no-marker; else echo no-root; fi' sh "$DEPLOY_ROOT")" \
    || die "cannot read the environment marker of the VM"
  state="${state%"${state##*[![:space:]]}"}"
  case "$state" in
    marker:"$environment") ;;
    marker:*)
      die "the VM is marked as '${state#marker:}' ($DEPLOY_ROOT/shared/environment), not as '$environment'.
Check DEPLOY_HOST and DEPLOY_ROOT in scripts/deploy/$environment.env; nothing was changed."
      ;;
    no-marker)
      [[ -n "$bootstrap" ]] || die "$DEPLOY_ROOT exists on the VM but has no environment marker.
If this really is the $environment VM, mark it with: scripts/deploy/deploy.sh --bootstrap --env $environment"
      ;;
    no-root)
      [[ -n "$bootstrap" ]] || die "$DEPLOY_ROOT does not exist on the VM.
Prepare it with: scripts/deploy/deploy.sh --bootstrap --env $environment"
      ;;
    *) die "unexpected answer about the environment marker of the VM: $state" ;;
  esac
}

remote_tmp=""

# The lock is kept by an ssh session that stays open for the whole run: on the
# VM, flock holds the lock for as long as its command (a cat that reads the
# stdin of the session) lives. When this script ends, fails, is killed or loses
# the connection, that stdin reaches EOF and the lock is released by itself.
LOCK_FILE=/run/lock/forgearrai-deploy.lock
LOCK_INFO=/run/lock/forgearrai-deploy.info
LOCK_BUSY=75
lock_pid=""
lock_in=""
lock_out=""

# lock_holder prints who takes the lock, on one line with only safe characters
# (the VM shell parses it).
lock_holder() {
  local who host action="deploy"
  who="${USER:-$(id -un 2>/dev/null || echo unknown)}"
  host="$(hostname 2>/dev/null || echo unknown)"
  who="${who//[^A-Za-z0-9._-]/_}"
  host="${host//[^A-Za-z0-9._-]/_}"
  if [[ -n "$bootstrap" ]]; then
    action=bootstrap
  elif [[ -n "$rollback" ]]; then
    action=rollback
  elif [[ -n "$restore_db" ]]; then
    action=deploy+restore-db
  fi
  printf '%s@%s pid %s env=%s action=%s since %s\n' "$who" "$host" "$$" "$environment" "$action" "$(date -u +%Y-%m-%dT%H:%M:%SZ)"
}

# acquire_lock takes the lock of the VM, or exits with status 1 if somebody
# else has it. It runs before anything is copied or changed.
acquire_lock() {
  local timeout="${DEPLOY_LOCK_TIMEOUT:-30}"
  [[ "$timeout" =~ ^[1-9][0-9]{0,3}$ ]] || die "invalid DEPLOY_LOCK_TIMEOUT: it must be a number of seconds"
  log "taking the deployment lock of the VM"
  # shellcheck disable=SC2016 # it is for the shell of the VM
  local script='printf "%s\n" "$1" > '"$LOCK_INFO"'; echo LOCKED; exec cat >/dev/null'
  local command
  command="$(remote_q sudo -n flock -n -E "$LOCK_BUSY" "$LOCK_FILE" sh -c "$script" sh "$(lock_holder)")"
  # The keep-alive makes ssh notice a dead connection, and so ends the session.
  coproc LOCK { exec ssh "${SSH_OPTS[@]}" -o ServerAliveInterval=15 -o ServerAliveCountMax=3 -- "$DEPLOY_USER@$DEPLOY_HOST" "$command"; }
  # bash unsets LOCK_PID and LOCK when the session has already ended (for
  # instance, a VM that closes it at once), so read them with defaults.
  lock_pid="${LOCK_PID:-}"
  lock_out="${LOCK[0]:-}"
  lock_in="${LOCK[1]:-}"

  local line="" rc=0
  while true; do
    IFS= read -r -t "$timeout" -u "$lock_out" line || {
      rc=$?
      break
    }
    [[ "$line" != LOCKED ]] || break
  done
  [[ "$rc" -ne 0 ]] || return 0

  local status=0
  if [[ "$rc" -gt 128 ]]; then
    # The session is alive but said nothing: the VM is not answering.
    release_lock
    die "the VM did not confirm the lock in $timeout seconds; nothing was changed"
  fi
  # EOF: the session ended, and its status tells why.
  if [[ -n "$lock_pid" ]]; then
    wait "$lock_pid" || status=$?
  fi
  lock_pid=""
  release_lock
  if [[ "$status" -eq "$LOCK_BUSY" ]]; then
    local holder
    holder="$(remote sudo -n cat "$LOCK_INFO" 2>/dev/null | head -n 1)" || holder=""
    die "another deployment is running on $DEPLOY_HOST; nothing was changed.
Held by: ${holder:-unknown (no information in $LOCK_INFO)}
The lock is released when that deployment ends, fails or is interrupted. Wait, and try again."
  fi
  die "cannot take the deployment lock on the VM (status $status; see above); nothing was changed.
It needs flock (package util-linux) and sudo without a password."
}

# release_lock closes the stdin of the lock session, which frees the lock on
# the VM, and waits for the session to end. It is safe to call more than once.
release_lock() {
  [[ -n "$lock_in" ]] || return 0
  local pid="$lock_pid" i
  exec {lock_in}>&-
  lock_in=""
  lock_pid=""
  if [[ -n "$pid" ]]; then
    for ((i = 0; i < 100; i++)); do
      kill -0 "$pid" 2>/dev/null || break
      sleep 0.1
    done
    if kill -0 "$pid" 2>/dev/null; then
      kill "$pid" 2>/dev/null || true
    fi
    wait "$pid" 2>/dev/null || true
  fi
  exec {lock_out}<&-
  lock_out=""
}

# cleanup removes the temporary directory of the VM, once.
cleanup() {
  [[ -n "$remote_tmp" ]] || return 0
  local dir="$remote_tmp"
  remote_tmp=""
  remote rm -rf -- "$dir" || log "WARNING: could not remove $dir on the VM"
}

# on_exit runs when the script ends, for any reason: it removes the temporary
# directory of the VM and only then frees the lock.
on_exit() {
  cleanup
  release_lock
}

# copy_to_vm <file>...: creates remote_tmp and copies the files into it.
copy_to_vm() {
  local dir
  dir="$(remote mktemp -d /tmp/forgearrai-deploy.XXXXXXXX)" || die "cannot create a temporary directory on the VM"
  # It goes unquoted in the destination of the copy, and is removed later.
  [[ "$dir" =~ ^/tmp/forgearrai-deploy\.[A-Za-z0-9]+$ ]] \
    || die "unexpected output of mktemp on the VM (does the shell of $DEPLOY_USER print text on login?): $dir"
  remote_tmp="$dir"
  local destination="$DEPLOY_USER@$host_part:$remote_tmp/"
  log "copying to the VM"
  if command -v rsync >/dev/null 2>&1 && remote command -v rsync >/dev/null; then
    # -L, as scp does: without it rsync skips a symlink and still exits with 0.
    # The copy keeps the name of the link.
    rsync -L --progress -e "$(rsync_rsh ssh "${SSH_OPTS[@]}")" -- "$@" "$destination" || die "rsync failed"
  else
    scp "${SCP_OPTS[@]}" -- "$@" "$destination" || die "scp failed"
  fi
}

run_bootstrap() {
  copy_to_vm "$SCRIPTS/remote/bootstrap.sh" "$SCRIPTS/remote/env.template" "$SCRIPTS/remote/forgearrai.service"
  log "preparing the VM"
  remote sudo -n bash "$remote_tmp/bootstrap.sh" --root "$DEPLOY_ROOT" --environment "$environment" --public-url "$public_url" \
    --template "$remote_tmp/env.template" --unit "$remote_tmp/forgearrai.service" \
    || die "bootstrap.sh failed on the VM (see above)"
  cleanup
  echo "The VM is ready. Deploy with: scripts/deploy/deploy.sh --env $environment"
}

# run_restore_db runs remote/restore-db.sh, which is already in remote_tmp.
run_restore_db() {
  local args=(--root "$DEPLOY_ROOT" --dump "$DEPLOY_DB_DUMP")
  [[ -z "${DEPLOY_DB_LOCALE:-}" ]] || args+=(--locale "$DEPLOY_DB_LOCALE")
  log "restoring the database"
  remote sudo -n bash "$remote_tmp/restore-db.sh" "${args[@]}" \
    || die "restore-db.sh failed on the VM (see above); nothing was installed"
}

# run_install runs remote/install.sh, which is already in remote_tmp. With
# --backup-db it passes --backup and keeps the path of the copy that install.sh
# reports, even when the installation fails.
run_install() {
  local cmd=(sudo -n bash "$remote_tmp/install.sh" "$remote_tmp/${package##*/}" --root "$DEPLOY_ROOT")
  if [[ -z "$backup_db" ]]; then
    remote "${cmd[@]}"
    return
  fi
  local out status=0 line
  out="$(mktemp)" || die "cannot create a temporary file"
  remote "${cmd[@]}" --backup 2>&1 | tee "$out" >&2 || status=1
  # Only a path inside the backups directory of the root is believed.
  while IFS= read -r line; do
    [[ "$line" == "${DEPLOY_ROOT%/}/backups/predeploy-"* ]] && backup_path="$line"
  done < <(sed -n 's/^Database backup: //p' "$out")
  rm -f "$out"
  return "$status"
}

# print_result <version>
print_result() {
  local tunnel=(ssh -N -L "$DEPLOY_APP_PORT:127.0.0.1:$DEPLOY_APP_PORT" -p "$DEPLOY_PORT")
  if [[ -n "$DEPLOY_SSH_KEY" ]]; then
    tunnel+=(-i "$DEPLOY_SSH_KEY")
  elif [[ -n "$DEPLOY_SSH_PUBKEY" ]]; then
    tunnel+=(-i "$DEPLOY_SSH_PUBKEY" -o IdentitiesOnly=yes)
  fi
  tunnel+=("$DEPLOY_USER@$DEPLOY_HOST")
  echo "Deployed version: $1"
  [[ -z "$backup_path" ]] || echo "Database backup: $backup_path"
  echo "URL: $public_url"
  # Quoted to be pasted in a local shell.
  echo "Tunnel: $(remote_q "${tunnel[@]}")"
  echo "  then open http://127.0.0.1:$DEPLOY_APP_PORT"
}

main() {
  parse_args "$@"

  # Preliminary checks: the local ones first, then those that need the VM.
  load_config
  [[ -z "$restore_db" ]] || check_restore_config
  check_keys
  if [[ -z "$bootstrap" && -n "$skip_build" ]]; then
    select_package
  fi
  read_package_info
  print_target
  confirm_target
  check_git_state
  build_ssh_opts
  check_vm
  # Before the marker check, the bootstrap, the copy, the restoration and the
  # installation: all of them, and --rollback, run with the lock held.
  trap on_exit EXIT
  trap 'exit 130' INT
  trap 'exit 143' TERM
  trap 'exit 129' HUP
  acquire_lock
  check_marker

  if [[ -n "$bootstrap" ]]; then
    run_bootstrap
    return
  fi

  if [[ -z "$skip_build" ]]; then
    if [[ -z "$skip_tests" ]]; then
      log "running the tests"
      local test_args=()
      [[ "$environment" != prod ]] || test_args=(--require-db)
      DEPLOY_HOST="$DEPLOY_HOST" "$SCRIPTS/run-tests.sh" ${test_args[@]+"${test_args[@]}"} || die "the tests failed; nothing was built or deployed"
    fi
    local output
    output="$(GOARCH="$arch" "$SCRIPTS/build-package.sh")" || die "the build failed; nothing was deployed"
    # The path of the package, relative to the root, is the last line.
    package="$ROOT/${output##*$'\n'}"
    [[ -f "$package" ]] || die "the build did not produce a package: $package"
  fi

  local files=("$package" "$SCRIPTS/remote/install.sh")
  [[ -z "$restore_db" && -z "$backup_db" ]] || files+=("$SCRIPTS/remote/db-lib.sh")
  [[ -z "$restore_db" ]] || files+=("$SCRIPTS/remote/restore-db.sh")
  [[ -z "$backup_db" ]] || files+=("$SCRIPTS/remote/backup-db.sh")
  log "deploying ${package##*/}"
  copy_to_vm "${files[@]}"
  [[ -z "$restore_db" ]] || run_restore_db
  local restored_note=""
  [[ -z "$restore_db" ]] || restored_note="
The database has already been replaced with the dump, and that is not undone. If the installation
did not get to start the service, it is still stopped."
  [[ -n "$backup_db" ]] || log "WARNING: no database backup will be made (use --backup-db)"
  log "installing on the VM"
  local backup_note=""
  run_install || {
    [[ -z "$backup_path" ]] || backup_note="
Database backup made before the installation (kept on the VM): $backup_path
To restore it, see the section 'Vuelta atrás' of doc/despliegue.md."
    die "the installation failed on the VM (see above).
If $DEPLOY_ROOT or the service is missing, prepare the VM with: scripts/deploy/deploy.sh --bootstrap --env $environment$restored_note$backup_note"
  }

  cleanup
  local version
  # install.sh has already checked the package.
  version="$(tar -xzOf "$package" --wildcards '*/VERSION.txt' | sed -n 's/^version: //p')" || version=""
  print_result "${version:-unknown}"
}

# Shared by the functions above.
package=""
backup_path=""
arch=""
host_part=""
public_url=""

main "$@"
