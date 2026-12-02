#!/usr/bin/env bash
# Prepares a Debian or Ubuntu VM to run ForgeArrAI as a native binary under
# systemd, with PostgreSQL on the same machine. It is safe to run again: it only
# creates what is missing, and it never overwrites <root>/shared/.env nor
# changes a password. It does not start the service (see install.sh) and does
# not set up TLS or a firewall.
# Self-contained: copy it to the VM with its two files and run it as root.
#
# Usage: bootstrap.sh --root R --environment test|prod --public-url U
#                     --template env.template --unit forgearrai.service
#
#   --root        deployment root, with releases/ and shared/.env
#   --environment environment of this VM, test or prod. It is written to
#                 shared/environment (mode 644, owner root), which deploy.sh
#                 checks before it deploys. A different value already there is
#                 an error
#   --public-url  http(s) URL at which the VM is reached from outside
#   --template    template of shared/.env
#   --unit        template of the systemd unit
#
# FORGE_SYSTEMD_RUNTIME_DIR and FORGE_UNIT_DIR replace /run/systemd/system and
# /etc/systemd/system; only the tests set them.
#
# Sourcing the file only defines its functions.

SERVICE=forgearrai
SERVICE_USER=forgearrai
DB_ROLE=forgearrai
DB_NAME=forgearrai
MIN_POSTGRES=14
# The markers that the template of shared/.env must have.
ENV_MARKERS=(DATABASE_URL FORGE_API_TOKEN FORGE_API_READ_TOKEN FORGE_RUNNER_TOKEN FORGE_PUBLIC_URL)

log() {
  echo "==> $*" >&2
}

die() {
  echo "bootstrap.sh: $*" >&2
  exit 1
}

usage() {
  die "usage: bootstrap.sh --root R --environment test|prod --public-url U --template env.template --unit forgearrai.service"
}

# complain reports why a function is about to return an error.
complain() {
  echo "bootstrap.sh: $*" >&2
}

# valid_public_url <url>
valid_public_url() {
  [[ "$1" =~ ^https?://[^[:space:]]+$ ]]
}

# is_comment <line> of an environment file.
is_comment() {
  [[ "$1" =~ ^[[:space:]]*[#\;] ]]
}

# check_template <template>: every marker of ENV_MARKERS is on some setting, and
# no setting has any other marker. Comment lines are ignored.
check_template() {
  local template="$1" line rest name settings=""
  [[ -f "$template" && -r "$template" ]] || { complain "cannot read the template $template"; return 1; }
  while IFS= read -r line || [[ -n "$line" ]]; do
    is_comment "$line" || settings+="$line"$'\n'
  done < "$template"
  rest="$settings"
  for name in "${ENV_MARKERS[@]}"; do
    [[ "$settings" == *"@$name@"* ]] || { complain "the template $template lacks the marker @$name@"; return 1; }
    rest="${rest//"@$name@"/}"
  done
  if [[ "$rest" =~ @[A-Z0-9_]+@ ]]; then
    complain "the template $template has a marker that cannot be replaced: ${BASH_REMATCH[0]}"
    return 1
  fi
}

# render_env <template> <dest> <public-url> <database-url> <api-token>
#            <api-read-token> <runner-token>
# Creates dest, with mode 600, from the template. It fails without writing
# anything if dest exists, the URL is invalid, a value is empty or the template
# is not valid. It runs no external command with a value as argument.
render_env() {
  [[ $# -eq 7 ]] || { complain "render_env needs 7 arguments"; return 1; }
  local template="$1" dest="$2" line name i content=""
  # In the order of ENV_MARKERS. The public URL, the only value that does not
  # come from this script, is replaced last, so its text is never expanded.
  local values=("$4" "$5" "$6" "$7" "$3")
  [[ ! -e "$dest" && ! -L "$dest" ]] || { complain "$dest already exists; it is never overwritten"; return 1; }
  valid_public_url "$3" || { complain "invalid public URL (it must start with http:// or https:// and have no spaces)"; return 1; }
  for i in "${!ENV_MARKERS[@]}"; do
    [[ -n "${values[i]}" ]] || { complain "empty value for @${ENV_MARKERS[i]}@"; return 1; }
  done
  check_template "$template" || return 1
  while IFS= read -r line || [[ -n "$line" ]]; do
    if ! is_comment "$line"; then
      for i in "${!ENV_MARKERS[@]}"; do
        name="${ENV_MARKERS[i]}"
        # The quotes keep an & of the value from standing for the match.
        line="${line//"@$name@"/"${values[i]}"}"
      done
    fi
    content+="$line"$'\n'
  done < "$template"
  # noclobber makes the creation fail if dest has appeared in the meantime.
  (
    umask 077
    set -o noclobber
    printf '%s' "$content" > "$dest"
  ) || { complain "cannot create $dest"; return 1; }
  chmod 600 "$dest"
}

# render_unit <template> <root>: prints the unit with @ROOT@ replaced.
render_unit() {
  local template="$1" root="$2" line content=""
  [[ -f "$template" && -r "$template" ]] || { complain "cannot read the unit $template"; return 1; }
  while IFS= read -r line || [[ -n "$line" ]]; do
    content+="${line//@ROOT@/"$root"}"$'\n'
  done < "$template"
  if [[ "$content" =~ @[A-Z0-9_]+@ ]]; then
    complain "the unit $template has a marker that cannot be replaced: ${BASH_REMATCH[0]}"
    return 1
  fi
  printf '%s' "$content"
}

# sql <statement>: runs it as the PostgreSQL superuser and prints the rows. The
# statement goes through stdin, so it never shows in the process list.
sql() {
  # From /, which the postgres user can always enter.
  (cd / && runuser -u postgres -- psql -X -q -t -A -v ON_ERROR_STOP=1 -d postgres <<<"$1")
}

# new_secret prints 32 random bytes in hexadecimal.
new_secret() {
  local secret
  secret="$(openssl rand -hex 32)" || return 1
  [[ "$secret" =~ ^[0-9a-f]{64}$ ]] || return 1
  echo "$secret"
}

install_packages() {
  log "installing PostgreSQL, curl and ca-certificates"
  export DEBIAN_FRONTEND=noninteractive
  apt-get update || die "apt-get update failed"
  apt-get install -y postgresql curl ca-certificates || die "apt-get install failed"
  apt-get install -y rsync || log "WARNING: rsync, which is optional, could not be installed"
  command -v openssl >/dev/null 2>&1 || die "openssl is not installed"
}

# check_postgres starts PostgreSQL and checks its version.
check_postgres() {
  local number="" attempt
  systemctl enable --now postgresql || die "cannot start PostgreSQL"
  for ((attempt = 0; attempt < 30; attempt++)); do
    number="$(sql 'SHOW server_version_num' 2>/dev/null)" && break
    sleep 1
  done
  [[ "$number" =~ ^[0-9]+$ ]] || {
    sql 'SHOW server_version_num' >&2 || true
    die "PostgreSQL does not answer"
  }
  ((number >= MIN_POSTGRES * 10000)) \
    || die "PostgreSQL $MIN_POSTGRES or later is needed; this server is $((number / 10000))"
}

ensure_user() {
  local shell
  if ! getent group "$SERVICE_USER" >/dev/null; then
    groupadd --system "$SERVICE_USER" || die "cannot create the group $SERVICE_USER"
  fi
  if ! getent passwd "$SERVICE_USER" >/dev/null; then
    log "creating the system user $SERVICE_USER"
    useradd --system --gid "$SERVICE_USER" --no-create-home --home-dir "$1" \
      --shell /usr/sbin/nologin "$SERVICE_USER" || die "cannot create the user $SERVICE_USER"
  else
    shell="$(getent passwd "$SERVICE_USER" | cut -d: -f7)"
    [[ "$shell" == */nologin || "$shell" == */false ]] \
      || log "WARNING: the user $SERVICE_USER already exists with the login shell $shell; it is not changed"
  fi
}

# check_reachable <root>: the service runs as SERVICE_USER, so that user must be
# able to enter releases/ and shared/, through the root and all its parents.
check_reachable() {
  local dir
  for dir in "$1/releases" "$1/shared"; do
    runuser -u "$SERVICE_USER" -- test -x "$dir" \
      || die "the user $SERVICE_USER cannot reach $dir, so the service could not use the root $1.
The root and each of its parent directories need search (x) permission for that user;
check them with: namei -l $dir
The permissions of existing directories are not changed. Fix them, or use another --root
(not one under a private home directory), and run this script again."
  done
}

main() {
  local root="" environment="" public_url="" template="" unit=""
  while [[ $# -gt 0 ]]; do
    case "$1" in
      --root | --environment | --public-url | --template | --unit)
        [[ $# -ge 2 && -n "$2" ]] || die "$1 needs a value"
        case "$1" in
          --root) root="$2" ;;
          --environment) environment="$2" ;;
          --public-url) public_url="$2" ;;
          --template) template="$2" ;;
          --unit) unit="$2" ;;
        esac
        shift 2
        ;;
      *) usage ;;
    esac
  done
  [[ -n "$root" && -n "$environment" && -n "$public_url" && -n "$template" && -n "$unit" ]] || usage

  # Preflight: nothing is installed or changed until all of this holds.
  root="${root%/}"
  # The root is written in the unit, where spaces and % have a meaning.
  [[ "$root" =~ ^/[A-Za-z0-9._/+-]+$ ]] \
    || die "--root must be an absolute path other than /, with only letters, digits and . _ + - /"
  [[ "$environment" == test || "$environment" == prod ]] || die "invalid --environment: it must be test or prod"
  valid_public_url "$public_url" \
    || die "invalid --public-url (it must start with http:// or https:// and have no spaces)"
  check_template "$template" || exit 1
  local unit_content
  unit_content="$(render_unit "$unit" "$root")" || exit 1
  [[ "$(id -u)" == 0 ]] || die "must run as root"
  command -v apt-get >/dev/null 2>&1 \
    || die "apt-get not found: only Debian, Ubuntu and their derivatives are supported"
  command -v systemctl >/dev/null 2>&1 || die "systemctl not found: the VM must use systemd"
  # deploy.sh takes its lock against simultaneous deployments with flock.
  command -v flock >/dev/null 2>&1 || die "flock not found: install util-linux, which deploy.sh needs for its lock"
  [[ -d "${FORGE_SYSTEMD_RUNTIME_DIR:-/run/systemd/system}" ]] \
    || die "systemd is not running on this machine"
  local env_file="$root/shared/.env" has_env=""
  if [[ -e "$env_file" || -L "$env_file" ]]; then
    [[ -f "$env_file" ]] || die "$env_file exists and is not a file"
    has_env=1
  fi

  local marker="$root/shared/environment" current=""
  if [[ -e "$marker" || -L "$marker" ]]; then
    [[ -f "$marker" && ! -L "$marker" ]] || die "$marker exists and is not a regular file"
    current="$(<"$marker")" || die "cannot read $marker"
    [[ "$current" == "$environment" ]] \
      || die "this VM is marked as '$current' in $marker, not '$environment'. Nothing was changed.
If the marker is wrong, fix it by hand on the VM, and run this script again."
  fi

  umask 022
  install_packages
  check_postgres

  # The password of the role is only known through shared/.env: with just one
  # of the two there is no way to go on without changing one of them.
  local role db
  role="$(sql "SELECT 1 FROM pg_roles WHERE rolname = '$DB_ROLE'")" || die "cannot query the PostgreSQL roles"
  if [[ -z "$has_env" && -n "$role" ]]; then
    die "the PostgreSQL role $DB_ROLE exists but $env_file does not, and passwords are never changed. Either:
  - restore the previous $env_file, and run this script again; or
  - if the role is of no use (its password is lost), replace it. If the database $DB_NAME does not exist:
      sudo -u postgres psql -c 'DROP ROLE $DB_ROLE'
    and run this script again.
    If the database $DB_NAME exists, a role without login holds it, with its schemas and tables,
    while the role is replaced. This keeps the data:
    1. Before running this script again:
      sudo -u postgres psql -v ON_ERROR_STOP=1 -d $DB_NAME -c 'CREATE ROLE ${DB_ROLE}_hold NOLOGIN; REASSIGN OWNED BY $DB_ROLE TO ${DB_ROLE}_hold; DROP ROLE $DB_ROLE;'
    2. Run this script again. It warns that the database belongs to ${DB_ROLE}_hold.
    3. After it succeeds, and before deploying, give everything to the new role:
      sudo -u postgres psql -v ON_ERROR_STOP=1 -d $DB_NAME -c 'REASSIGN OWNED BY ${DB_ROLE}_hold TO $DB_ROLE; DROP ROLE ${DB_ROLE}_hold;'
    Do not use ALTER DATABASE for step 3: the schemas and tables would not be given back."
  fi
  if [[ -n "$has_env" && -z "$role" ]]; then
    die "$env_file exists but the PostgreSQL role $DB_ROLE does not, and the file is never overwritten. Either:
  - create the role with the password of DATABASE_URL in that file (sudo -u postgres psql, then
    CREATE ROLE $DB_ROLE LOGIN; and \\password $DB_ROLE), and run this script again; or
  - move the file away to generate a new one, and run this script again."
  fi

  ensure_user "$root"
  [[ -d "$root" ]] || install -d -m 755 "$root" || die "cannot create $root"
  install -d -m 750 -o root -g "$SERVICE_USER" "$root/releases" "$root/shared" \
    || die "cannot create the directories of $root"
  check_reachable "$root"

  if [[ -z "$current" ]]; then
    log "marking the VM as $environment ($marker)"
    # Written whole and then renamed, so a half-written marker never exists.
    printf '%s\n' "$environment" > "$marker.tmp" && chmod 644 "$marker.tmp" && mv -f "$marker.tmp" "$marker" \
      || die "cannot create $marker"
  fi

  # Not local: the trap runs after main returns.
  STAGING=""
  trap '[[ -z "$STAGING" ]] || rm -rf "$STAGING"' EXIT

  if [[ -z "$has_env" ]]; then
    local port password api_token read_token runner_token
    port="$(sql 'SHOW port')" || die "cannot query the PostgreSQL port"
    [[ "$port" =~ ^[0-9]+$ ]] || die "unexpected PostgreSQL port"
    password="$(new_secret)" && api_token="$(new_secret)" && read_token="$(new_secret)" \
      && runner_token="$(new_secret)" || die "cannot generate the secrets"
    # The file is complete before the role exists, so a failure to write it
    # leaves no role with a password that nobody knows.
    STAGING="$(mktemp -d "$root/shared/.bootstrap.XXXXXXXX")" || die "cannot create a temporary directory"
    render_env "$template" "$STAGING/env" "$public_url" \
      "postgres://$DB_ROLE:$password@127.0.0.1:$port/$DB_NAME?sslmode=disable" \
      "$api_token" "$read_token" "$runner_token" || exit 1
    chown "$SERVICE_USER:$SERVICE_USER" "$STAGING/env" || die "cannot change the owner of the new .env"
    log "creating the PostgreSQL role $DB_ROLE"
    # The settings keep the statement, which has the password, out of the logs.
    sql "SET log_statement = 'none';
SET log_min_error_statement = 'panic';
SET log_min_duration_statement = -1;
CREATE ROLE $DB_ROLE LOGIN PASSWORD '$password';" >/dev/null || die "cannot create the role $DB_ROLE"
    # A hard link, unlike mv, never replaces an existing file.
    ln "$STAGING/env" "$env_file" \
      || die "cannot create $env_file; remove the role with: sudo -u postgres psql -c 'DROP ROLE $DB_ROLE'"
    log "created $env_file"
  else
    log "keeping the existing $env_file (--public-url and --template are not applied to it)"
    local mode
    mode="$(stat -L -c '%a %U' "$env_file")" || die "cannot inspect $env_file"
    [[ "$mode" == "600 $SERVICE_USER" ]] \
      || log "WARNING: $env_file has mode and owner '$mode' instead of '600 $SERVICE_USER'; it is not changed"
  fi

  db="$(sql "SELECT 1 FROM pg_database WHERE datname = '$DB_NAME'")" || die "cannot query the PostgreSQL databases"
  if [[ -z "$db" ]]; then
    log "creating the database $DB_NAME"
    sql "CREATE DATABASE $DB_NAME OWNER $DB_ROLE" >/dev/null || die "cannot create the database $DB_NAME"
  else
    local owner
    owner="$(sql "SELECT pg_get_userbyid(datdba) FROM pg_database WHERE datname = '$DB_NAME'")" \
      || die "cannot query the owner of the database $DB_NAME"
    [[ "$owner" == "$DB_ROLE" ]] \
      || log "WARNING: the database $DB_NAME belongs to $owner, not to $DB_ROLE; it is not changed"
  fi

  local unit_dir="${FORGE_UNIT_DIR:-/etc/systemd/system}"
  log "installing $unit_dir/$SERVICE.service"
  [[ -n "$STAGING" ]] || STAGING="$(mktemp -d)" || die "cannot create a temporary directory"
  printf '%s\n' "$unit_content" > "$STAGING/unit" || die "cannot write the unit"
  install -m 644 "$STAGING/unit" "$unit_dir/$SERVICE.service" || die "cannot install the unit"
  systemctl daemon-reload || die "systemctl daemon-reload failed"
  systemctl enable "$SERVICE" || die "cannot enable the service $SERVICE"

  log "the VM is ready; the service is enabled but has not been started"
  log "the secrets are in $env_file; read them on the VM with: sudo cat $env_file"
}

# Run main unless the file is being sourced. BASH_SOURCE is empty with bash -s.
if [[ "${BASH_SOURCE[0]:-$0}" == "$0" ]]; then
  set -euo pipefail
  main "$@"
fi
