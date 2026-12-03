#!/usr/bin/env bash
# Tests the arguments, the preliminary checks and the flow of
# scripts/deploy/deploy.sh in a temporary copy, with stubs of ssh, ssh-add,
# rsync, scp, run-tests.sh and build-package.sh. Nothing reaches any VM.
# Usage: scripts/deploy/tests/deploy_args_test.sh
set -uo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

REPO="$TMP/repo"
VM="$REPO/scripts/deploy"
STUBS="$TMP/stubs"
CALLS="$TMP/calls"
mkdir -p "$VM" "$STUBS" "$TMP/home/.ssh"
cp "$HERE/../lib.sh" "$HERE/../deploy.sh" "$HERE/../version.sh" "$VM/"
cp -R "$HERE/../remote" "$VM/remote"

# make_package <path> <version>
make_package() {
  local dir="$TMP/pkg/forgearrai-$2"
  mkdir -p "$dir" "$(dirname "$1")"
  printf "version: %s\ncommit: c0ffee%s\n" "$2" "$2" > "$dir/VERSION.txt"
  tar -C "$TMP/pkg" -czf "$1" "forgearrai-$2"
}
make_package "$TMP/built.tar.gz" 9.9.built

cat > "$VM/run-tests.sh" <<'STUB'
#!/usr/bin/env bash
echo "run-tests" >> "$CALLS"
exit "${STUB_TESTS:-0}"
STUB
cat > "$VM/build-package.sh" <<'STUB'
#!/usr/bin/env bash
echo "build GOARCH=${GOARCH:-}" >> "$CALLS"
[[ "${STUB_BUILD:-0}" == 0 ]] || exit "$STUB_BUILD"
mkdir -p "$STUB_REPO/dist"
cp "$STUB_BUILT" "$STUB_REPO/dist/forgearrai-9.9.built.tar.gz"
echo "noise before the result"
echo "dist/forgearrai-9.9.built.tar.gz"
STUB
# The command of the VM is the last argument.
cat > "$STUBS/ssh" <<'STUB'
#!/usr/bin/env bash
command="${!#}"
echo "ssh $command" >> "$CALLS"
printf '%s ' "$@" >> "$CALLS.ssh-args"
echo >> "$CALLS.ssh-args"
case "$command" in
  true) exit "${STUB_CONNECT:-0}" ;;
  "sudo -n true") exit "${STUB_SUDO:-0}" ;;
  "sudo -n flock "*)
    # The lock session: it stays until its stdin ends, as on the VM.
    [[ "${STUB_LOCK:-0}" == 0 ]] || exit "$STUB_LOCK"
    echo LOCKED
    cat >/dev/null
    exit 0
    ;;
  "sudo -n cat "*) echo "${STUB_LOCK_INFO-someone@elsewhere pid 1 env=test action=deploy since now}" ;;
  "sudo -n sh -c "*) echo "${STUB_VM_STATE-marker:test}"; exit "${STUB_MARKER_EXIT:-0}" ;;
  "uname -m") echo "${STUB_MACHINE:-x86_64}" ;;
  "mktemp -d "*) echo "${STUB_MKTEMP:-/tmp/forgearrai-deploy.AbC123}" ;;
  "command -v rsync") exit "${STUB_REMOTE_RSYNC:-0}" ;;
  "sudo -n bash "*/restore-db.sh" "*) exit "${STUB_RESTORE:-0}" ;;
  "sudo -n bash "*)
    [[ -z "${STUB_INSTALL_OUT:-}" ]] || printf "%s\n" "$STUB_INSTALL_OUT" >&2
    exit "${STUB_REMOTE_SCRIPT:-0}"
    ;;
  "rm -rf "*) exit "${STUB_RM:-0}" ;;
  *) exit 99 ;;
esac
STUB
cat > "$STUBS/ssh-add" <<'STUB'
#!/usr/bin/env bash
exit "${STUB_AGENT:-0}"
STUB
# Besides the call, each copy command records its arguments, one per line. With
# STUB_COPY_DIR, the rsync stub runs the real rsync with the same arguments, but
# into that local directory instead of the VM.
REAL_RSYNC="$(command -v rsync || true)"
for cmd in rsync scp; do
  cat > "$STUBS/$cmd" <<'STUB'
#!/usr/bin/env bash
echo "${0##*/} $*" >> "$CALLS"
printf '%s\n' "$@" > "$CALLS.${0##*/}-args"
if [[ "${0##*/}" == rsync && -n "${STUB_COPY_DIR:-}" ]]; then
  exec "$STUB_REAL_RSYNC" "${@:1:$#-1}" "$STUB_COPY_DIR/"
fi
exit "${STUB_COPY:-0}"
STUB
done
chmod +x "$STUBS"/* "$VM"/*.sh

# The stub repository is a real one, on main with a clean tree: prod checks it.
git -C "$REPO" init -q -b main
printf '1.0\n' > "$REPO/VERSION"
printf 'dist/\nscripts/deploy/*.env\n' > "$REPO/.gitignore"
git_commit() {
  git -C "$REPO" add -A
  git -C "$REPO" -c user.name=t -c user.email=t@example.test -c core.hooksPath=/dev/null commit -q --no-verify --allow-empty -m "$1"
}
git_commit first

fail=0
check() { # check <name> <condition-exit-status> [detail]
  if [[ "$2" -eq 0 ]]; then
    echo "ok   - $1"
  else
    echo "FAIL - $1: ${3:-}"
    fail=1
  fi
}

# deploy [VAR=value...] [-- argument...]: runs deploy.sh with only the given
# variables; sets status, output and calls.
deploy() {
  local vars=()
  while [[ $# -gt 0 && "$1" != -- ]]; do
    vars+=("$1")
    shift
  done
  [[ $# -eq 0 ]] || shift
  : > "$CALLS"
  : > "$CALLS.ssh-args"
  rm -f "$CALLS.rsync-args" "$CALLS.scp-args"
  local envargs=(--env test) arg
  for arg in "$@"; do
    [[ "$arg" != --env ]] || envargs=()
  done
  output="$(cd "$TMP" && env -i PATH="$STUBS:$PATH" HOME="$TMP/home" CALLS="$CALLS" \
    STUB_REPO="$REPO" STUB_BUILT="$TMP/built.tar.gz" "${vars[@]}" "$VM/deploy.sh" "${envargs[@]}" "$@" 2>&1)"
  status=$?
  calls="$(cat "$CALLS")"
}
CONFIG=(DEPLOY_HOST=vm.example.test DEPLOY_USER=deployer)

# has <text>: some call contains the text.
has() { [[ "$calls" == *"$1"* ]]; }
# line_of <text>: the number of the first call that contains the text.
line_of() { grep -nF -- "$1" "$CALLS" | head -n 1 | cut -d: -f1; }
detail() { printf 'status %s, calls:\n%s\noutput:\n%s' "$status" "$calls" "$output"; }

# The lock of the VM.
for mode in "" --bootstrap --restore-db "--rollback $TMP/built.tar.gz"; do
  # shellcheck disable=SC2086 # the mode is one or two words
  deploy "${CONFIG[@]}" STUB_LOCK=75 DEPLOY_DB_DUMP=/srv/x.dump -- $mode
  [[ $status -eq 1 && "$output" == *"another deployment is running"* && "$output" == *"someone@elsewhere pid 1"* \
    && "$calls" == *"ssh sudo -n cat /run/lock/forgearrai-deploy.info"* ]] \
    && ! has run-tests && ! has "build GOARCH" && ! has "ssh mktemp" && ! has rsync && ! has scp \
    && ! has "ssh sudo -n bash" && ! has "ssh sudo -n sh -c"
  check "a lock held by another run stops '${mode:-deploy}' before it changes anything, and names the holder" $? "$(detail)"
done
deploy "${CONFIG[@]}" STUB_LOCK=75 STUB_LOCK_INFO= -- --skip-tests
[[ $status -eq 1 && "$output" == *"another deployment is running"* && "$output" == *"unknown"* ]]
check "a lock without information still stops the run" $? "$(detail)"
deploy "${CONFIG[@]}" STUB_LOCK=127
[[ $status -eq 1 && "$output" == *"cannot take the deployment lock"* && "$output" == *"flock"* ]] \
  && ! has run-tests && ! has "ssh mktemp"
check "a failure of flock other than a busy lock is reported as such" $? "$(detail)"
deploy "${CONFIG[@]}" DEPLOY_LOCK_TIMEOUT=0
[[ $status -eq 1 && "$output" == *"invalid DEPLOY_LOCK_TIMEOUT"* ]]
check "an invalid DEPLOY_LOCK_TIMEOUT is rejected" $? "$(detail)"

# Arguments.
deploy "${CONFIG[@]}" -- --nope
[[ $status -eq 2 && -z "$calls" && "$output" == *"unknown argument: --nope"* && "$output" == *"Usage:"* ]]
check "an unknown argument shows the help and exits with 2" $? "$(detail)"
deploy "${CONFIG[@]}" -- stray
[[ $status -eq 2 && -z "$calls" ]]
check "a stray word is an unknown argument" $? "$(detail)"
for flag in -h --help; do
  deploy -- "$flag"
  [[ $status -eq 0 && -z "$calls" && "$output" == *"Usage:"* && "$output" == *DEPLOY_SSH_PUBKEY* \
    && "$output" != *"set -euo"* && "$output" != *"/usr/bin/env"* ]]
  check "$flag prints the header, without configuration" $? "$(detail)"
done
for order in "--restore-db --bootstrap" "--bootstrap --restore-db"; do
  # shellcheck disable=SC2086
  deploy "${CONFIG[@]}" -- $order
  [[ $status -ne 0 && -z "$calls" && "$output" == *"cannot be used with --bootstrap"* ]]
  check "$order is an error" $? "$(detail)"
done
deploy "${CONFIG[@]}" -- --tarball
[[ $status -eq 2 && -z "$calls" ]]
check "--tarball without a file is an error" $? "$(detail)"
deploy "${CONFIG[@]}" -- --tarball --skip-tests
[[ $status -eq 2 && -z "$calls" ]]
check "--tarball does not take an option as its file" $? "$(detail)"

# Configuration.
for missing in DEPLOY_HOST DEPLOY_USER; do
  vars=()
  for var in "${CONFIG[@]}"; do
    [[ "$var" == "$missing="* ]] || vars+=("$var")
  done
  deploy "${vars[@]}"
  [[ $status -ne 0 && -z "$calls" && "$output" == *"$missing"* && "$output" == *"test.env.example"* ]]
  check "fails before anything without $missing, saying what to do" $? "$(detail)"
done

printf 'DEPLOY_HOST=file.example.test\nDEPLOY_USER="fileuser"\nDEPLOY_PORT=$(touch %s/pwned)\n' "$TMP" > "$VM/test.env"
deploy
[[ $status -ne 0 && -z "$calls" && "$output" == *"invalid DEPLOY_PORT"* && ! -e "$TMP/pwned" ]]
check "a command in .env is neither run nor accepted" $? "$(detail)"
deploy DEPLOY_PORT=2200 DEPLOY_HOST=env.example.test
[[ $status -eq 0 && ! -e "$TMP/pwned" ]] && grep -qF -- '-p 2200 ' "$CALLS.ssh-args" \
  && grep -qF 'fileuser@env.example.test' "$CALLS.ssh-args" && ! grep -qF 'file.example.test ' "$CALLS.ssh-args"
check "reads test.env, and exported variables win" $? "$(detail)"
rm "$VM/test.env"

# shellcheck disable=SC2016
for bad in 'DEPLOY_HOST=-oProxyCommand=x' 'DEPLOY_HOST=user@host' 'DEPLOY_USER=-l' 'DEPLOY_USER=a b' \
  'DEPLOY_PORT=0' 'DEPLOY_PORT=65536' 'DEPLOY_APP_PORT=a[$(echo)]' 'DEPLOY_ROOT=relative' \
  'DEPLOY_ROOT=/a b' 'DEPLOY_PUBLIC_URL=ftp://x'; do
  deploy "${CONFIG[@]}" "$bad"
  [[ $status -eq 1 && -z "$calls" && "$output" == *"invalid ${bad%%=*}"* ]]
  check "rejects $bad" $? "$(detail)"
done

# Keys and agent.
deploy "${CONFIG[@]}" STUB_AGENT=2
[[ $status -ne 0 && -z "$calls" && "$output" == *ssh-add* ]]
check "without a key, needs identities in the agent" $? "$(detail)"
deploy "${CONFIG[@]}" DEPLOY_SSH_KEY="$TMP/nokey"
[[ $status -ne 0 && -z "$calls" && "$output" == *"DEPLOY_SSH_KEY: cannot read"* ]]
check "fails on a missing key file" $? "$(detail)"
deploy "${CONFIG[@]}" DEPLOY_SSH_PUBKEY="$TMP/nokey.pub"
[[ $status -ne 0 && -z "$calls" && "$output" == *"DEPLOY_SSH_PUBKEY: cannot read"* ]]
check "fails on a missing public key file" $? "$(detail)"
touch "$TMP/home/.ssh/id" "$TMP/home/.ssh/id.pub"
deploy "${CONFIG[@]}" DEPLOY_SSH_KEY="$TMP/home/.ssh/id" DEPLOY_SSH_PUBKEY="$TMP/home/.ssh/id.pub"
[[ $status -ne 0 && -z "$calls" && "$output" == *"only one"* ]]
check "rejects both kinds of key" $? "$(detail)"
deploy "${CONFIG[@]}" DEPLOY_SSH_KEY='~/.ssh/id' STUB_AGENT=2
[[ $status -eq 0 ]] && grep -qF -- "-i $TMP/home/.ssh/id " "$CALLS.ssh-args" \
  && [[ "$output" == *"-i $TMP/home/.ssh/id deployer@vm.example.test"* ]]
check "a key file needs no agent; expands ~/" $? "$(detail)"
deploy "${CONFIG[@]}" DEPLOY_SSH_PUBKEY="$TMP/home/.ssh/id.pub" STUB_AGENT=1
[[ $status -ne 0 && -z "$calls" ]]
check "a public key needs the agent" $? "$(detail)"

# Checks on the VM.
for failure in STUB_CONNECT=255 STUB_SUDO=1 STUB_MACHINE=mips; do
  deploy "${CONFIG[@]}" "$failure"
  [[ $status -ne 0 ]] && ! has run-tests && ! has build && ! has mktemp && ! has rsync
  check "stops before the tests with $failure" $? "$(detail)"
done

# The full flow.
rm -rf "$REPO/dist"
deploy "${CONFIG[@]}"
order=""
previous=0
for step in "ssh true" "ssh sudo -n true" "ssh uname -m" "ssh sudo -n flock -n -E 75 /run/lock/forgearrai-deploy.lock" "ssh sudo -n sh -c" run-tests "build GOARCH=amd64" "ssh mktemp -d" \
  "rsync -L --progress" "install.sh /tmp/forgearrai-deploy.AbC123/forgearrai-9.9.built.tar.gz --root /opt/forgearrai" \
  "ssh rm -rf -- /tmp/forgearrai-deploy.AbC123"; do
  number="$(line_of "$step")"
  [[ -n "$number" ]] && ((number > previous)) || order+=" [$step]"
  previous="${number:-$previous}"
done
[[ $status -eq 0 && -z "$order" ]]
check "runs every step in order" $? "out of order:$order; $(detail)"
has "ssh sudo -n bash /tmp/forgearrai-deploy.AbC123/install.sh "
check "installs with sudo bash install.sh" $? "$(detail)"
has "$REPO/dist/forgearrai-9.9.built.tar.gz $VM/remote/install.sh deployer@vm.example.test:/tmp/forgearrai-deploy.AbC123/"
check "copies the package and install.sh" $? "$(detail)"
[[ "$(grep -c 'ssh rm -rf' "$CALLS")" == 1 ]]
check "removes the temporary directory once" $? "$(detail)"
[[ "$output" == *"Deployed version: 9.9.built"* && "$output" == *"URL: http://vm.example.test:28100"* \
  && "$output" == *"Tunnel: ssh -N -L 28100:127.0.0.1:28100 -p 22 deployer@vm.example.test"* ]]
check "prints the version, the URL and the tunnel command" $? "$(detail)"

deploy "${CONFIG[@]}" STUB_MACHINE=aarch64
[[ $status -eq 0 ]] && has "build GOARCH=arm64"
check "builds for the architecture of the VM" $? "$(detail)"

deploy "${CONFIG[@]}" STUB_REMOTE_RSYNC=1
[[ $status -eq 0 ]] && has "scp -P 22 " && ! grep -q '^rsync ' "$CALLS"
check "uses scp when the VM has no rsync" $? "$(detail)"

deploy "${CONFIG[@]}" -- --skip-tests
[[ $status -eq 0 ]] && ! has run-tests && has "build GOARCH"
check "--skip-tests builds without tests" $? "$(detail)"

deploy "${CONFIG[@]}" STUB_TESTS=1
[[ $status -ne 0 && "$(tail -n 1 "$CALLS")" == run-tests && "$(grep -c "^ssh " "$CALLS")" == 5 ]]
check "failing tests: no build, and only the checks reached the VM" $? "$(detail)"

deploy "${CONFIG[@]}" STUB_BUILD=1
[[ $status -ne 0 ]] && ! has mktemp && ! has rsync
check "a failing build copies nothing" $? "$(detail)"

for failure in STUB_COPY=1 STUB_REMOTE_SCRIPT=1; do
  deploy "${CONFIG[@]}" "$failure"
  [[ $status -eq 1 && "$output" != *"Deployed version"* ]] && has "ssh rm -rf -- /tmp/forgearrai-deploy.AbC123"
  check "cleans up and fails with $failure" $? "$(detail)"
done

deploy "${CONFIG[@]}" STUB_RM=1
[[ $status -eq 0 && "$output" == *"WARNING: could not remove"* && "$output" == *"Deployed version"* ]]
check "a failing cleanup only warns" $? "$(detail)"

deploy "${CONFIG[@]}" STUB_MKTEMP='/tmp/x; reboot'
[[ $status -ne 0 ]] && ! has rsync && ! has "rm -rf" && ! has "sudo -n bash"
check "rejects an unexpected temporary directory" $? "$(detail)"

# The copy gets the same SSH options as the commands: rsync through -e, scp as
# its own arguments.
spaced_key="$TMP/home/key dir/id"
mkdir -p "$(dirname "$spaced_key")"
touch "$spaced_key" "$spaced_key.pub"
common=(-o BatchMode=yes -o ConnectTimeout=10 -o StrictHostKeyChecking=accept-new)
for kind in DEPLOY_SSH_KEY DEPLOY_SSH_PUBKEY; do
  if [[ "$kind" == DEPLOY_SSH_KEY ]]; then
    key=(-i "$spaced_key")
  else
    key=(-i "$spaced_key.pub" -o IdentitiesOnly=yes)
  fi
  vars=("${CONFIG[@]}" DEPLOY_PORT=2222 "$kind=${key[1]}")

  deploy "${vars[@]}"
  # The word after -e, quoted as rsync reads it.
  got="$(grep -x -A1 -e '-e' "$CALLS.rsync-args" 2>/dev/null | sed -n 2p)"
  want="$(printf "'%s' " ssh -p 2222 "${common[@]}" "${key[@]}" -A)"
  [[ $status -eq 0 && "$got" == "${want% }" ]]
  check "rsync connects with the SSH options, with $kind" $? "-e is '$got', want '${want% }'; $(detail)"

  deploy "${vars[@]}" STUB_REMOTE_RSYNC=1
  # Everything before --, which is followed by the files.
  got="$(sed '/^--$/,$d' "$CALLS.scp-args" 2>/dev/null)"
  want="$(printf '%s\n' -P 2222 "${common[@]}" "${key[@]}")"
  [[ $status -eq 0 && "$got" == "$want" ]]
  check "scp connects with the SSH options, with $kind" $? "options '$got', want '$want'; $(detail)"
done

# --skip-build and --tarball.
rm -rf "$REPO/dist"
deploy "${CONFIG[@]}" -- --skip-build
[[ $status -ne 0 && -z "$calls" && "$output" == *"no package"* ]]
check "--skip-build without a package fails before contacting the VM" $? "$(detail)"
make_package "$REPO/dist/forgearrai-1.0.newest.tar.gz" 1.0.newest
make_package "$REPO/dist/forgearrai-1.0.zolder.tar.gz" 1.0.zolder
touch -d '2020-01-01' "$REPO/dist/forgearrai-1.0.zolder.tar.gz"
deploy "${CONFIG[@]}" -- --skip-build
[[ $status -eq 0 && "$output" == *"Deployed version: 1.0.newest"* ]] && ! has run-tests && ! has "build "
check "--skip-build deploys the newest package, without tests or build" $? "$(detail)"

make_package "$TMP/given dir/forgearrai-2.0.given.tar.gz" 2.0.given
deploy "${CONFIG[@]}" -- --tarball "given dir/forgearrai-2.0.given.tar.gz"
[[ $status -eq 0 && "$output" == *"Deployed version: 2.0.given"* ]] && ! has run-tests && ! has "build " \
  && has "$TMP/given dir/forgearrai-2.0.given.tar.gz "
check "--tarball implies --skip-build" $? "$(detail)"
deploy "${CONFIG[@]}" -- --tarball missing.tar.gz
[[ $status -ne 0 && -z "$calls" ]]
check "a missing --tarball fails before contacting the VM" $? "$(detail)"

# A package that is a symlink, given with --tarball or found in dist/, reaches
# the VM as a file with the name of the link. Only the real rsync shows it.
if [[ -n "$REAL_RSYNC" ]]; then
  make_package "$TMP/targets/forgearrai-3.0.linked.tar.gz" 3.0.linked
  ln -s targets/forgearrai-3.0.linked.tar.gz "$TMP/latest.tar.gz"
  rm -rf "$REPO/dist"
  mkdir -p "$REPO/dist"
  ln -s "$TMP/targets/forgearrai-3.0.linked.tar.gz" "$REPO/dist/forgearrai-latest.tar.gz"
  for source in --tarball --skip-build; do
    if [[ "$source" == --tarball ]]; then
      args=(--tarball latest.tar.gz)
      copied=latest.tar.gz
    else
      args=(--skip-build)
      copied=forgearrai-latest.tar.gz
    fi
    rm -rf "$TMP/vm-copy"
    mkdir "$TMP/vm-copy"
    deploy "${CONFIG[@]}" STUB_REAL_RSYNC="$REAL_RSYNC" STUB_COPY_DIR="$TMP/vm-copy" -- "${args[@]}"
    [[ $status -eq 0 && -f "$TMP/vm-copy/$copied" && ! -L "$TMP/vm-copy/$copied" ]] \
      && cmp -s "$TMP/targets/forgearrai-3.0.linked.tar.gz" "$TMP/vm-copy/$copied" \
      && has "ssh sudo -n bash /tmp/forgearrai-deploy.AbC123/install.sh /tmp/forgearrai-deploy.AbC123/$copied "
    check "rsync copies the content of a symlinked package, with $source" $? \
      "copied: $(ls -l "$TMP/vm-copy"); $(detail)"
  done
else
  echo "skip - symlinked packages (rsync not found)"
fi

# --bootstrap.
deploy "${CONFIG[@]}" -- --bootstrap
[[ $status -eq 0 ]] && ! has run-tests && ! has "build " && ! has install.sh \
  && has "$VM/remote/bootstrap.sh $VM/remote/env.template $VM/remote/forgearrai.service deployer@" \
  && has "ssh sudo -n bash /tmp/forgearrai-deploy.AbC123/bootstrap.sh --root /opt/forgearrai --environment test --public-url http://vm.example.test:28100 --template /tmp/forgearrai-deploy.AbC123/env.template --unit /tmp/forgearrai-deploy.AbC123/forgearrai.service" \
  && has "ssh rm -rf"
check "--bootstrap copies its three files, runs bootstrap.sh and stops" $? "$(detail)"
deploy "${CONFIG[@]}" STUB_REMOTE_SCRIPT=1 -- --bootstrap
[[ $status -eq 1 ]] && has "ssh rm -rf"
check "a failing bootstrap fails and cleans up" $? "$(detail)"

# What goes to the shell of the VM is escaped.
url="http://x/\$(touch\${IFS}$TMP/injected);a&b"
deploy "${CONFIG[@]}" DEPLOY_PUBLIC_URL="$url" -- --bootstrap
remote_line="$(sed -n 's/^ssh \(sudo -n bash .*\)/\1/p' "$CALLS")"
back="$(bash -c "printf '%s\n' $remote_line")"
[[ $status -eq 0 && ! -e "$TMP/injected" ]] && grep -qxF -- "$url" <<<"$back"
check "values sent with ssh are escaped" $? "line '$remote_line'"

# IPv6 hosts take brackets in the URL and in the destination of the copy.
deploy DEPLOY_HOST=2001:db8::1 DEPLOY_USER=deployer
[[ $status -eq 0 && "$output" == *"URL: http://[2001:db8::1]:28100"* ]] && has "deployer@[2001:db8::1]:/tmp/"
check "brackets an IPv6 host" $? "$(detail)"

# --restore-db.
deploy "${CONFIG[@]}" -- --restore-db
[[ $status -eq 1 && -z "$calls" && "$output" == *"needs DEPLOY_DB_DUMP"* ]]
check "--restore-db without DEPLOY_DB_DUMP fails before anything" $? "$(detail)"
deploy "${CONFIG[@]}" DEPLOY_DB_DUMP=dumps/a.dump -- --restore-db
[[ $status -eq 1 && -z "$calls" && "$output" == *"invalid DEPLOY_DB_DUMP"* ]]
check "--restore-db needs an absolute DEPLOY_DB_DUMP" $? "$(detail)"
RESTORE=("${CONFIG[@]}" DEPLOY_DB_DUMP=/srv/dumps/a.dump)
deploy "${RESTORE[@]}" DEPLOY_DB_LOCALE='C; reboot' -- --restore-db
[[ $status -eq 1 && -z "$calls" && "$output" == *"invalid DEPLOY_DB_LOCALE"* ]]
check "--restore-db rejects an unsafe DEPLOY_DB_LOCALE" $? "$(detail)"
deploy "${RESTORE[@]}" -- --restore-db
restore="$(line_of "sudo -n bash /tmp/forgearrai-deploy.AbC123/restore-db.sh --root /opt/forgearrai --dump /srv/dumps/a.dump")"
install="$(line_of "sudo -n bash /tmp/forgearrai-deploy.AbC123/install.sh")"
[[ $status -eq 0 && -n "$restore" && -n "$install" ]] && ((restore < install)) \
  && has "$VM/remote/restore-db.sh deployer@" && ! has --locale
check "--restore-db copies and runs restore-db.sh before the installation" $? "$(detail)"
[[ $status -eq 0 ]] && has "$VM/remote/db-lib.sh $VM/remote/restore-db.sh deployer@"
check "--restore-db copies db-lib.sh next to restore-db.sh" $? "$(detail)"
deploy "${CONFIG[@]}"
[[ $status -eq 0 ]] && ! has db-lib.sh && ! has restore-db.sh
check "without --restore-db it does not copy db-lib.sh or restore-db.sh" $? "$(detail)"
spaced_dump="/srv/my dumps/\$(touch\${IFS}$TMP/injected-dump).dump"
deploy "${CONFIG[@]}" DEPLOY_DB_DUMP="$spaced_dump" DEPLOY_DB_LOCALE=es_ES.UTF-8 -- --restore-db
remote_line="$(sed -n 's/^ssh \(sudo -n bash .*restore-db\.sh .*\)/\1/p' "$CALLS")"
back="$(bash -c "printf '%s\n' $remote_line")"
[[ $status -eq 0 && ! -e "$TMP/injected-dump" ]] && grep -qxF -- "$spaced_dump" <<<"$back" \
  && [[ "$back" == *$'--locale\nes_ES.UTF-8' ]]
check "--restore-db passes the dump, escaped, and the locale" $? "line '$remote_line'"
deploy "${CONFIG[@]}" DEPLOY_DB_DUMP=relative
[[ $status -eq 0 ]] && ! has restore-db
check "without --restore-db nothing is restored, whatever DEPLOY_DB_DUMP says" $? "$(detail)"
deploy "${RESTORE[@]}" STUB_RESTORE=1 -- --restore-db
[[ $status -eq 1 && "$output" == *"restore-db.sh failed"* && "$output" != *"Deployed version"* ]] \
  && has "ssh sudo -n bash /tmp/forgearrai-deploy.AbC123/restore-db.sh " \
  && ! has "sudo -n bash /tmp/forgearrai-deploy.AbC123/install.sh" \
  && has "ssh rm -rf -- /tmp/forgearrai-deploy.AbC123"
check "a failing restore-db.sh stops before the installation and cleans up" $? "$(detail)"
deploy "${RESTORE[@]}" STUB_REMOTE_SCRIPT=1 -- --restore-db
[[ $status -eq 1 && "$output" == *"installation failed"* && "$output" == *"already been replaced"* ]]
check "a failing installation after a restore says the database was replaced" $? "$(detail)"

# --backup-db.
BK=/opt/forgearrai/backups/predeploy-20260102T030405Z-none-to-9.9.built.dump
deploy "${CONFIG[@]}" STUB_INSTALL_OUT="Database backup: $BK" -- --backup-db
install="$(line_of "sudo -n bash /tmp/forgearrai-deploy.AbC123/install.sh")"
[[ $status -eq 0 && -n "$install" ]] && has "--root /opt/forgearrai --backup" \
  && has "$VM/remote/db-lib.sh $VM/remote/backup-db.sh deployer@" && ! has restore-db.sh \
  && [[ "$output" != *"no database backup will be made"* && "$output" == *"Database backup: $BK"* ]]
check "--backup-db copies backup-db.sh and db-lib.sh, passes --backup and shows the path" $? "$(detail)"
deploy "${CONFIG[@]}" STUB_INSTALL_OUT="Database backup: $BK" STUB_REMOTE_SCRIPT=1 -- --backup-db
[[ $status -eq 1 && "$output" == *"installation failed"* && "$output" == *"kept on the VM): $BK"* \
  && "$output" == *"Vuelta atrás"* ]]
check "a failed installation after a backup still shows the path of the copy" $? "$(detail)"
deploy "${CONFIG[@]}" STUB_INSTALL_OUT="Database backup: /etc/passwd" -- --backup-db
[[ $status -eq 0 && "$(grep -c "^Database backup:" <<<"$output")" == 1 ]]
check "a path outside the backups directory is not believed" $? "$(detail)"
# install.sh strips the trailing slash of the root; the path is still shown.
deploy "${CONFIG[@]}" DEPLOY_ROOT=/opt/forgearrai/ STUB_INSTALL_OUT="Database backup: $BK" -- --backup-db
[[ $status -eq 0 && "$(grep -cxF "Database backup: $BK" <<<"$output")" == 2 ]]
check "a DEPLOY_ROOT ending in / still shows the path in the result" $? "$(detail)"
deploy "${CONFIG[@]}" DEPLOY_ROOT=/opt/forgearrai/ STUB_INSTALL_OUT="Database backup: $BK" STUB_REMOTE_SCRIPT=1 -- --backup-db
[[ $status -eq 1 && "$output" == *"kept on the VM): $BK"* ]]
check "a DEPLOY_ROOT ending in / still shows the path when the installation fails" $? "$(detail)"
deploy "${CONFIG[@]}"
install="$(line_of "sudo -n bash /tmp/forgearrai-deploy.AbC123/install.sh")"
[[ $status -eq 0 && "$output" == *"WARNING: no database backup will be made (use --backup-db)"* ]] \
  && ! has --backup && ! has backup-db.sh && ! has db-lib.sh && [[ "$output" != *"Database backup:"* ]]
check "without --backup-db it warns, copies no backup script and passes no --backup" $? "$(detail)"
deploy "${CONFIG[@]}" -- --bootstrap --backup-db
[[ $status -eq 2 && -z "$calls" && "$output" == *"--backup-db cannot be used with --bootstrap"* ]]
check "--backup-db cannot be used with --bootstrap" $? "$(detail)"
deploy "${RESTORE[@]}" -- --restore-db --backup-db
[[ $status -eq 2 && -z "$calls" && "$output" == *"--backup-db cannot be used with --restore-db"* ]]
check "--backup-db cannot be used with --restore-db" $? "$(detail)"

# Environments.
deploy "${CONFIG[@]}" -- --skip-tests
[[ $status -eq 0 ]]
check "the default of the helper is --env test" $? "$(detail)"
output="$(cd "$TMP" && env -i PATH="$STUBS:$PATH" HOME="$TMP/home" CALLS="$CALLS" "${CONFIG[@]}" "$VM/deploy.sh" 2>&1)"
status=$?
[[ $status -eq 2 && "$output" == *"--env test|prod is required"* && "$output" == *"Usage:"* ]]
check "without --env, exits with 2" $? "status $status: $output"
for bad in "--env" "--env dev" "--env prod2" "--env ../x"; do
  # shellcheck disable=SC2086
  output="$(cd "$TMP" && env -i PATH="$STUBS:$PATH" HOME="$TMP/home" CALLS="$CALLS" "${CONFIG[@]}" "$VM/deploy.sh" $bad 2>&1)"
  status=$?
  [[ $status -eq 2 ]]
  check "'$bad' exits with 2" $? "status $status: $output"
done
output="$(cd "$TMP" && env -i PATH="$STUBS:$PATH" HOME="$TMP/home" "$VM/deploy.sh" --help 2>&1)"
[[ "$output" == *"--env test|prod"* && "$output" == *"--confirm"* ]]
check "--help does not need --env" $? "$output"

# Each environment reads its own file.
printf 'DEPLOY_HOST=test.example.test\nDEPLOY_USER=tester\n' > "$VM/test.env"
printf 'DEPLOY_HOST=prod.example.test\nDEPLOY_USER=producer\nDEPLOY_ROOT=/srv/prod\n' > "$VM/prod.env"
deploy STUB_VM_STATE=marker:test -- --skip-tests
[[ $status -eq 0 ]] && grep -qF 'tester@test.example.test' "$CALLS.ssh-args" && ! grep -qF 'prod.example.test' "$CALLS.ssh-args"
check "--env test reads test.env only" $? "$(detail)"
deploy STUB_VM_STATE=marker:prod -- --env prod --confirm prod.example.test --rollback "$TMP/built.tar.gz"
[[ $status -eq 0 ]] && grep -qF 'producer@prod.example.test' "$CALLS.ssh-args" && ! grep -qF 'test.example.test' "$CALLS.ssh-args" \
  && has "sh /srv/prod" && [[ "$output" == *"environment: prod"* && "$output" == *"root:        /srv/prod"* ]]
check "--env prod reads prod.env only, without touching test.env" $? "$(detail)"
rm "$VM/prod.env" "$VM/test.env"
deploy -- --env prod --confirm vm.example.test
[[ $status -eq 1 && -z "$calls" && "$output" == *"prod.env.example"* ]]
check "prod does not read test.env (missing configuration says prod.env)" $? "$(detail)"

# The target summary comes before any command on the VM.
deploy "${CONFIG[@]}" -- --skip-tests
[[ $status -eq 0 && "$output" == "Target:"* && "$output" == *"environment: test"* \
  && "$output" == *"VM:          deployer@vm.example.test:22"* && "$output" == *"root:        /opt/forgearrai"* \
  && "$output" == *"URL:         http://vm.example.test:28100"* && "$output" == *"action:      deploy: build and install, without tests"* ]]
check "prints the target: environment, VM, root, URL and action" $? "$(detail)"
[[ "$output" == *"Target:"*"checking the access"* ]]
check "the target is printed before the first command on the VM" $? "$(detail)"

# Confirmation in prod.
PROD=("${CONFIG[@]}" STUB_VM_STATE=marker:prod)
deploy "${PROD[@]}" -- --env prod
[[ $status -eq 1 && -z "$calls" && "$output" == *"Target:"* && "$output" == *"--confirm vm.example.test"* ]]
check "prod without a terminal and without --confirm changes nothing" $? "$(detail)"
deploy "${PROD[@]}" -- --env prod --confirm other.example.test
[[ $status -eq 1 && -z "$calls" && "$output" == *"is not DEPLOY_HOST"* ]]
check "prod with a --confirm that is not the host changes nothing" $? "$(detail)"
deploy "${PROD[@]}" -- --env prod --confirm vm.example.test --bootstrap
[[ $status -eq 0 ]] && has "--environment prod"
check "prod with --confirm <host> goes on" $? "$(detail)"
deploy "${CONFIG[@]}" -- --confirm
[[ $status -eq 2 && -z "$calls" ]]
check "--confirm needs a value" $? "$(detail)"
deploy "${CONFIG[@]}" -- --confirm other.example.test
[[ $status -eq 0 ]]
check "test never asks for confirmation" $? "$(detail)"
if command -v script >/dev/null 2>&1; then
  ask() { # ask <answer>: runs prod in a pseudo terminal
    : > "$CALLS"
    out="$(cd "$TMP" && printf '%s\n' "$1" | script -qec "env -i PATH=$STUBS:$PATH HOME=$TMP/home CALLS=$CALLS STUB_REPO=$REPO STUB_BUILT=$TMP/built.tar.gz STUB_VM_STATE=marker:prod DEPLOY_HOST=vm.example.test DEPLOY_USER=deployer $VM/deploy.sh --env prod --rollback $TMP/built.tar.gz" /dev/null 2>&1)"
    calls="$(cat "$CALLS")"
  }
  ask "wrong.example.test"
  [[ -z "$calls" && "$out" == *"not confirmed"* ]]
  check "in a terminal, a wrong answer changes nothing" $? "calls '$calls'; $out"
  ask "vm.example.test"
  [[ -n "$calls" && "$out" == *"Deployed version"* ]]
  check "in a terminal, typing the host goes on" $? "calls '$calls'; $out"
else
  echo "skip - terminal confirmation (script not found)"
fi

# The marker of the VM.
deploy "${CONFIG[@]}" STUB_VM_STATE=marker:prod
[[ $status -eq 1 && "$output" == *"marked as 'prod'"* ]] && ! has run-tests && ! has mktemp && ! has "bash "
check "a VM marked prod is refused with --env test" $? "$(detail)"
deploy "${PROD[@]}" STUB_VM_STATE=marker:test -- --env prod --confirm vm.example.test
[[ $status -eq 1 && "$output" == *"marked as 'test'"* ]] && ! has run-tests && ! has mktemp && ! has "bash "
check "a VM marked test is refused with --env prod" $? "$(detail)"
deploy "${CONFIG[@]}" STUB_VM_STATE=marker:prod -- --bootstrap
[[ $status -eq 1 ]] && ! has mktemp && ! has "bash "
check "--bootstrap does not remark a VM of another environment" $? "$(detail)"
deploy "${CONFIG[@]}" STUB_VM_STATE=no-marker
[[ $status -eq 1 && "$output" == *"--bootstrap --env test"* ]] && ! has run-tests && ! has mktemp && ! has "bash "
check "a root without marker asks for --bootstrap --env" $? "$(detail)"
deploy "${CONFIG[@]}" STUB_VM_STATE=no-root
[[ $status -eq 1 && "$output" == *"--bootstrap --env test"* ]] && ! has run-tests && ! has mktemp
check "a missing root asks for --bootstrap --env" $? "$(detail)"
deploy "${CONFIG[@]}" STUB_VM_STATE=no-marker -- --bootstrap
[[ $status -eq 0 ]] && has "bootstrap.sh --root /opt/forgearrai --environment test"
check "--bootstrap works on a root without marker" $? "$(detail)"
deploy "${CONFIG[@]}" STUB_VM_STATE=no-root -- --bootstrap
[[ $status -eq 0 ]]
check "--bootstrap works without a root" $? "$(detail)"
deploy "${CONFIG[@]}" STUB_VM_STATE=garbage
[[ $status -eq 1 ]] && ! has mktemp
check "an unexpected answer about the marker is refused" $? "$(detail)"
deploy "${CONFIG[@]}" STUB_MARKER_EXIT=1
[[ $status -eq 1 ]] && ! has mktemp
check "a failing read of the marker is refused" $? "$(detail)"

# Production: the arguments that are refused, before connecting.
rm -rf "$REPO/dist"
for flags in "--restore-db" "--skip-tests" "--skip-build" "--tarball $TMP/built.tar.gz"; do
  # shellcheck disable=SC2086
  deploy "${PROD[@]}" DEPLOY_DB_DUMP=/tmp/x.dump -- --env prod --confirm vm.example.test $flags
  [[ $status -eq 2 && -z "$calls" && "$output" == *"not allowed in prod"* && "$output" != *"Target:"* ]]
  check "prod with $flags exits with 2 without connecting" $? "$(detail)"
done
deploy "${PROD[@]}" -- --env prod --confirm vm.example.test --tarball "$TMP/built.tar.gz" --skip-tests --skip-build
[[ $status -eq 2 && -z "$calls" ]]
check "prod with several shortcuts exits with 2" $? "$(detail)"
deploy "${CONFIG[@]}" -- --skip-tests --tarball "$TMP/built.tar.gz"
[[ $status -eq 0 ]] && ! has run-tests && ! has "build "
check "test keeps --skip-tests and --tarball" $? "$(detail)"

# Production: git state.
PRODRUN=(--env prod --confirm vm.example.test)
deploy "${PROD[@]}" -- "${PRODRUN[@]}"
[[ $status -eq 0 && "$output" == *"Deployed version: 9.9.built"* ]] \
  && [[ "$(grep -c . "$CALLS")" -gt 0 ]] && has "run-tests" && has "build GOARCH=amd64"
check "prod from main with a clean tree tests, builds and deploys" $? "$(detail)"
deploy "${PROD[@]}" -- "${PRODRUN[@]}"
[[ "$(line_of run-tests)" -lt "$(line_of 'build GOARCH')" ]]
check "prod runs the tests before the build" $? "$(detail)"

git -C "$REPO" checkout -q -b feature
deploy "${PROD[@]}" -- "${PRODRUN[@]}"
[[ $status -eq 1 && "$output" == *"only deployed from main"* && "$output" == *"'feature'"* ]] \
  && ! has run-tests && ! has "build " && ! has mktemp
check "prod from another branch builds and deploys nothing" $? "$(detail)"
deploy "${PROD[@]}" -- "${PRODRUN[@]}" --bootstrap
[[ $status -eq 0 ]]
check "--bootstrap in prod does not need main" $? "$(detail)"
git -C "$REPO" checkout -q --detach
deploy "${PROD[@]}" -- "${PRODRUN[@]}"
[[ $status -eq 1 && "$output" == *"cannot tell the git branch"* ]] && ! has run-tests && ! has mktemp
check "prod with a detached HEAD builds and deploys nothing" $? "$(detail)"
git -C "$REPO" checkout -q main

echo changed >> "$REPO/VERSION.tmp"
deploy "${PROD[@]}" -- "${PRODRUN[@]}"
[[ $status -eq 1 && "$output" == *"clean working tree"* && "$output" == *"VERSION.tmp"* ]] && ! has run-tests && ! has "build " && ! has mktemp
check "prod with an untracked file builds and deploys nothing" $? "$(detail)"
rm "$REPO/VERSION.tmp"
echo 1.1 > "$REPO/VERSION"
deploy "${PROD[@]}" -- "${PRODRUN[@]}"
[[ $status -eq 1 && "$output" == *"clean working tree"* ]] && ! has run-tests && ! has "build " && ! has mktemp
check "prod with uncommitted changes builds and deploys nothing" $? "$(detail)"
deploy "${CONFIG[@]}"
[[ $status -eq 0 ]] && has run-tests
check "test does not check the branch or the tree" $? "$(detail)"
git -C "$REPO" checkout -q -- VERSION

# Production: the tests, with the database.
cat > "$VM/run-tests.sh" <<'STUB'
#!/usr/bin/env bash
echo "run-tests args=[$*] DEPLOY_HOST=${DEPLOY_HOST:-}" >> "$CALLS"
exit "${STUB_TESTS:-0}"
STUB
git_commit "run-tests stub that records its arguments"
deploy "${PROD[@]}" -- "${PRODRUN[@]}"
[[ $status -eq 0 ]] && has "run-tests args=[--require-db] DEPLOY_HOST=vm.example.test"
check "prod always runs the tests with --require-db and DEPLOY_HOST" $? "$(detail)"
deploy "${CONFIG[@]}"
[[ $status -eq 0 ]] && has "run-tests args=[] "
check "test runs the tests without --require-db" $? "$(detail)"
deploy "${PROD[@]}" STUB_TESTS=1 -- "${PRODRUN[@]}"
[[ $status -eq 1 && "$output" == *"tests failed"* ]] && ! has "build " && ! has mktemp && ! has "bash "
check "prod with a failing test builds and deploys nothing" $? "$(detail)"

# Rollback.
deploy "${PROD[@]}" -- "${PRODRUN[@]}" --rollback "$TMP/built.tar.gz"
[[ $status -eq 0 && "$output" == *"version:     9.9.built"* && "$output" == *"commit:      c0ffee9.9.built"* \
  && "$output" == *"NOT touched"* && "$output" == *"Deployed version: 9.9.built"* ]] \
  && ! has run-tests && ! has "build " && has "install.sh /tmp/forgearrai-deploy.AbC123/built.tar.gz"
check "--rollback shows version, commit and the database warning, and installs without tests" $? "$(detail)"
[[ "$output" == *"version:     9.9.built"*"Deployed version"* ]]
check "--rollback shows the package before the installation" $? "$(detail)"
git -C "$REPO" checkout -q -b old
echo dirty > "$REPO/untracked"
deploy "${PROD[@]}" -- "${PRODRUN[@]}" --rollback "$TMP/built.tar.gz"
[[ $status -eq 0 ]]
check "--rollback ignores the branch and the state of the tree" $? "$(detail)"
rm "$REPO/untracked"
git -C "$REPO" checkout -q main
deploy "${PROD[@]}" -- --env prod --rollback "$TMP/built.tar.gz"
[[ $status -eq 1 && -z "$calls" && "$output" == *"Target:"* && "$output" == *"version:     9.9.built"* ]]
check "--rollback in prod shows the package and still asks for confirmation" $? "$(detail)"
deploy "${CONFIG[@]}" -- --rollback "$TMP/built.tar.gz"
[[ $status -eq 0 && "$output" == *"commit:      c0ffee9.9.built"* ]] && ! has run-tests && ! has "build "
check "--rollback works in test" $? "$(detail)"
printf 'not a package' > "$TMP/bad.tar.gz"
deploy "${CONFIG[@]}" -- --rollback "$TMP/bad.tar.gz"
[[ $status -eq 1 && -z "$calls" && "$output" == *"VERSION.txt"* ]]
check "--rollback with a file that is not a package fails before connecting" $? "$(detail)"
deploy "${CONFIG[@]}" -- --rollback "$TMP/missing.tar.gz"
[[ $status -ne 0 && -z "$calls" ]]
check "--rollback with a missing file fails before connecting" $? "$(detail)"
deploy "${CONFIG[@]}" -- --rollback
[[ $status -eq 2 && -z "$calls" ]]
check "--rollback needs a file" $? "$(detail)"
for flags in --skip-tests --skip-build "--tarball $TMP/built.tar.gz" --restore-db --bootstrap; do
  # shellcheck disable=SC2086
  deploy "${CONFIG[@]}" DEPLOY_DB_DUMP=/tmp/x.dump -- --rollback "$TMP/built.tar.gz" $flags
  [[ $status -eq 2 && -z "$calls" && "$output" == *"--rollback cannot be used"* ]]
  check "--rollback with $flags exits with 2" $? "$(detail)"
done

exit "$fail"
