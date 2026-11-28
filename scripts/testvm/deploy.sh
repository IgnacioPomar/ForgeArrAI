#!/usr/bin/env bash
# Deploys ForgeArrAI to the test VM with one command: preliminary checks, tests,
# build, copy, installation (remote/install.sh) and result.
#
# Usage: scripts/testvm/deploy.sh [options]
#
#   --skip-tests      do not run the tests
#   --skip-build      deploy the newest package of dist/; runs no tests either
#   --tarball <file>  deploy that package; implies --skip-build
#   --bootstrap       prepare the VM (remote/bootstrap.sh) and stop: no tests,
#                     build or installation
#   --restore-db      replace the database of the VM with the dump of
#                     TESTVM_DB_DUMP (remote/restore-db.sh) before the
#                     installation; not valid with --bootstrap. The replacement
#                     is not atomic and is not undone if the installation fails
#                     (see the limits in remote/restore-db.sh)
#   -h, --help        print this help
#
# Configuration: exported variables, or else scripts/testvm/.env (see
# .env.example; it is parsed, never sourced).
#
#   TESTVM_HOST        required: host name, IP address or ssh alias of the VM
#   TESTVM_USER        required: user with sudo without a password
#   TESTVM_PORT        SSH port (22)
#   TESTVM_SSH_KEY     path of a private key file for ssh -i
#   TESTVM_SSH_PUBKEY  path of a public key file: use only that identity of the
#                      ssh agent. Not valid with TESTVM_SSH_KEY
#   TESTVM_ROOT        deployment root on the VM (/opt/forgearrai)
#   TESTVM_APP_PORT    HTTP port of the server on the VM (28100)
#   TESTVM_PUBLIC_URL  outside URL of the VM (http://<host>:<app port>)
#   TESTVM_DB_DUMP     with --restore-db, required: absolute path on the VM of a
#                      dump (pg_dump -Fc or -Ft) already there; never deleted
#   TESTVM_DB_LOCALE   with --restore-db: locale of the new database, when the
#                      dump does not give one
#
# Without TESTVM_SSH_KEY a running ssh agent with an identity is needed. The
# agent is forwarded to the VM (ssh -A).
#
# Needs on this machine: ssh, ssh-add, scp (rsync is optional), and go and npm
# for the tests and the build. On the VM: Debian or Ubuntu with systemd, and
# sudo without a password for TESTVM_USER. The guide is doc/despliegue_vm_test.md.
#
# It exits with 0 on success, 2 on wrong arguments and 1 on any other failure.
set -euo pipefail

# shellcheck source=scripts/testvm/lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
ROOT="$(root)"
SCRIPTS="$ROOT/scripts/testvm"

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

parse_args() {
  while [[ $# -gt 0 ]]; do
    case "$1" in
      --skip-tests) skip_tests=1 ;;
      --skip-build) skip_build=1 ;;
      --tarball)
        [[ $# -ge 2 && -n "$2" && "$2" != -* ]] || bad_args "--tarball needs a file"
        tarball="$2"
        skip_build=1
        shift
        ;;
      --bootstrap) bootstrap=1 ;;
      --restore-db) restore_db=1 ;;
      -h | --help)
        usage
        exit 0
        ;;
      *) bad_args "unknown argument: $1" ;;
    esac
    shift
  done
  [[ -z "$bootstrap" || -z "$restore_db" ]] || bad_args "--restore-db cannot be used with --bootstrap"
}

# expand_home <path>: replaces a leading ~/, which no shell has expanded when
# the value comes from .env.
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
  load_env_file "$SCRIPTS/.env"

  local missing=()
  [[ -n "${TESTVM_HOST:-}" ]] || missing+=(TESTVM_HOST)
  [[ -n "${TESTVM_USER:-}" ]] || missing+=(TESTVM_USER)
  [[ ${#missing[@]} -eq 0 ]] || die "missing configuration: ${missing[*]}
Either export the variables, or copy scripts/testvm/.env.example to
scripts/testvm/.env and set them there."

  TESTVM_PORT="${TESTVM_PORT:-22}"
  TESTVM_ROOT="${TESTVM_ROOT:-/opt/forgearrai}"
  TESTVM_APP_PORT="${TESTVM_APP_PORT:-28100}"
  TESTVM_SSH_KEY="$(expand_home "${TESTVM_SSH_KEY:-}")"
  TESTVM_SSH_PUBKEY="$(expand_home "${TESTVM_SSH_PUBKEY:-}")"

  # Neither may start with -, which ssh would take as an option.
  [[ "$TESTVM_HOST" =~ ^[A-Za-z0-9_][A-Za-z0-9._-]*$ || "$TESTVM_HOST" =~ ^[0-9A-Fa-f]*:[0-9A-Fa-f:.]+$ ]] \
    || die "invalid TESTVM_HOST: it must be a host name or an IP address, without user, port or brackets"
  [[ "$TESTVM_USER" =~ ^[A-Za-z0-9_][A-Za-z0-9._-]*$ ]] || die "invalid TESTVM_USER"
  local name
  for name in TESTVM_PORT TESTVM_APP_PORT; do
    [[ "${!name}" =~ ^[1-9][0-9]{0,4}$ ]] && ((${!name} <= 65535)) \
      || die "invalid $name: it must be a port number"
  done
  # The same rule as bootstrap.sh.
  [[ "$TESTVM_ROOT" =~ ^/[A-Za-z0-9._/+-]+$ ]] \
    || die "invalid TESTVM_ROOT: it must be an absolute path other than /, with only letters, digits and . _ + - /"

  # An IPv6 address goes between brackets in URLs and in copy destinations.
  host_part="$TESTVM_HOST"
  [[ "$TESTVM_HOST" != *:* ]] || host_part="[$TESTVM_HOST]"
  public_url="${TESTVM_PUBLIC_URL:-http://$host_part:$TESTVM_APP_PORT}"
  [[ "$public_url" =~ ^https?://[^[:space:]]+$ ]] \
    || die "invalid TESTVM_PUBLIC_URL (it must start with http:// or https:// and have no spaces)"
}

# check_restore_config checks the configuration of --restore-db.
check_restore_config() {
  [[ -n "${TESTVM_DB_DUMP:-}" ]] || die "--restore-db needs TESTVM_DB_DUMP: the path on the VM of a dump already there"
  # Absolute: the directory of the remote command is not a choice of the caller.
  [[ "$TESTVM_DB_DUMP" == /* ]] || die "invalid TESTVM_DB_DUMP: it must be an absolute path on the VM"
  # The same rule as restore-db.sh.
  [[ -z "${TESTVM_DB_LOCALE:-}" || "$TESTVM_DB_LOCALE" =~ ^[A-Za-z0-9][A-Za-z0-9_.@-]{0,63}$ ]] \
    || die "invalid TESTVM_DB_LOCALE: it must be a locale name, such as en_US.UTF-8"
}

# check_keys checks the local side of the authentication.
check_keys() {
  [[ -z "$TESTVM_SSH_KEY" || -z "$TESTVM_SSH_PUBKEY" ]] \
    || die "set only one of TESTVM_SSH_KEY and TESTVM_SSH_PUBKEY"
  local name
  for name in TESTVM_SSH_KEY TESTVM_SSH_PUBKEY; do
    [[ -z "${!name}" ]] || [[ -f "${!name}" && -r "${!name}" ]] \
      || die "$name: cannot read the file ${!name}"
  done
  if [[ -z "$TESTVM_SSH_KEY" ]]; then
    ssh-add -l >/dev/null 2>&1 || die "the ssh agent is not reachable or has no identities.
Load your key with ssh-add (in a dev container, check that the agent is forwarded;
ssh-add -l must list it), or set TESTVM_SSH_KEY."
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
  ssh "${SSH_OPTS[@]}" -- "$TESTVM_USER@$TESTVM_HOST" "$(remote_q "$@")" </dev/null
}

# check_vm checks the access to the VM and sets arch to its GOARCH.
check_vm() {
  log "checking the access to $TESTVM_USER@$TESTVM_HOST"
  remote true || die "cannot connect with ssh to $TESTVM_USER@$TESTVM_HOST, port $TESTVM_PORT.
Check TESTVM_HOST, TESTVM_USER, TESTVM_PORT and the key (see the message of ssh above).
BatchMode is on, so ssh never asks for a password or a passphrase."
  remote sudo -n true || die "$TESTVM_USER cannot use sudo without a password on the VM.
Allow it there, for example with a NOPASSWD rule added with visudo."
  local machine
  machine="$(remote uname -m)" || die "cannot get the architecture of the VM"
  case "$machine" in
    x86_64 | amd64) arch=amd64 ;;
    aarch64 | arm64) arch=arm64 ;;
    *) die "unsupported architecture of the VM: '$machine' (supported: x86_64 and aarch64)" ;;
  esac
}

remote_tmp=""

# cleanup removes the temporary directory of the VM, once.
cleanup() {
  [[ -n "$remote_tmp" ]] || return 0
  local dir="$remote_tmp"
  remote_tmp=""
  remote rm -rf -- "$dir" || log "WARNING: could not remove $dir on the VM"
}

# copy_to_vm <file>...: creates remote_tmp and copies the files into it.
copy_to_vm() {
  local dir
  dir="$(remote mktemp -d /tmp/forgearrai-deploy.XXXXXXXX)" || die "cannot create a temporary directory on the VM"
  # It goes unquoted in the destination of the copy, and is removed later.
  [[ "$dir" =~ ^/tmp/forgearrai-deploy\.[A-Za-z0-9]+$ ]] \
    || die "unexpected output of mktemp on the VM (does the shell of $TESTVM_USER print text on login?): $dir"
  remote_tmp="$dir"
  local destination="$TESTVM_USER@$host_part:$remote_tmp/"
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
  remote sudo -n bash "$remote_tmp/bootstrap.sh" --root "$TESTVM_ROOT" --public-url "$public_url" \
    --template "$remote_tmp/env.template" --unit "$remote_tmp/forgearrai.service" \
    || die "bootstrap.sh failed on the VM (see above)"
  cleanup
  echo "The VM is ready. Deploy with: scripts/testvm/deploy.sh"
}

# run_restore_db runs remote/restore-db.sh, which is already in remote_tmp.
run_restore_db() {
  local args=(--root "$TESTVM_ROOT" --dump "$TESTVM_DB_DUMP")
  [[ -z "${TESTVM_DB_LOCALE:-}" ]] || args+=(--locale "$TESTVM_DB_LOCALE")
  log "restoring the database"
  remote sudo -n bash "$remote_tmp/restore-db.sh" "${args[@]}" \
    || die "restore-db.sh failed on the VM (see above); nothing was installed"
}

# print_result <version>
print_result() {
  local tunnel=(ssh -N -L "$TESTVM_APP_PORT:127.0.0.1:$TESTVM_APP_PORT" -p "$TESTVM_PORT")
  if [[ -n "$TESTVM_SSH_KEY" ]]; then
    tunnel+=(-i "$TESTVM_SSH_KEY")
  elif [[ -n "$TESTVM_SSH_PUBKEY" ]]; then
    tunnel+=(-i "$TESTVM_SSH_PUBKEY" -o IdentitiesOnly=yes)
  fi
  tunnel+=("$TESTVM_USER@$TESTVM_HOST")
  echo "Deployed version: $1"
  echo "URL: $public_url"
  # Quoted to be pasted in a local shell.
  echo "Tunnel: $(remote_q "${tunnel[@]}")"
  echo "  then open http://127.0.0.1:$TESTVM_APP_PORT"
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
  build_ssh_opts
  check_vm

  trap cleanup EXIT
  if [[ -n "$bootstrap" ]]; then
    run_bootstrap
    return
  fi

  if [[ -z "$skip_build" ]]; then
    if [[ -z "$skip_tests" ]]; then
      log "running the tests"
      "$SCRIPTS/run-tests.sh" || die "the tests failed; nothing was built or deployed"
    fi
    local output
    output="$(GOARCH="$arch" "$SCRIPTS/build-package.sh")" || die "the build failed; nothing was deployed"
    # The path of the package, relative to the root, is the last line.
    package="$ROOT/${output##*$'\n'}"
    [[ -f "$package" ]] || die "the build did not produce a package: $package"
  fi

  local files=("$package" "$SCRIPTS/remote/install.sh")
  [[ -z "$restore_db" ]] || files+=("$SCRIPTS/remote/restore-db.sh")
  log "deploying ${package##*/}"
  copy_to_vm "${files[@]}"
  [[ -z "$restore_db" ]] || run_restore_db
  local restored_note=""
  [[ -z "$restore_db" ]] || restored_note="
The database has already been replaced with the dump, and that is not undone. If the installation
did not get to start the service, it is still stopped."
  log "installing on the VM"
  remote sudo -n bash "$remote_tmp/install.sh" "$remote_tmp/${package##*/}" --root "$TESTVM_ROOT" \
    || die "the installation failed on the VM (see above).
If $TESTVM_ROOT or the service is missing, prepare the VM with: scripts/testvm/deploy.sh --bootstrap$restored_note"

  cleanup
  local version
  # install.sh has already checked the package.
  version="$(tar -xzOf "$package" --wildcards '*/VERSION.txt' | sed -n 's/^version: //p')" || version=""
  print_result "${version:-unknown}"
}

# Shared by the functions above.
package=""
arch=""
host_part=""
public_url=""

main "$@"
