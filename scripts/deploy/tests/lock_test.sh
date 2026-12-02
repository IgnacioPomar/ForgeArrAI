#!/usr/bin/env bash
# Tests the lock of scripts/deploy/deploy.sh against simultaneous deployments,
# with real runs of deploy.sh in a temporary copy. The ssh stub runs the command
# of the VM here, with /run/lock replaced by a temporary directory, so the real
# flock is used. Nothing reaches any VM.
# Usage: scripts/deploy/tests/lock_test.sh
set -uo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
TMP="$(mktemp -d)"
REPO="$TMP/repo"
VM="$REPO/scripts/deploy"
STUBS="$TMP/stubs"
LOCKDIR="$TMP/run-lock"
RELEASE="$TMP/release"
STARTED="$TMP/started"
BYSELF=()

cleanup() {
  touch "$RELEASE"
  local pid
  for pid in ${BYSELF[@]+"${BYSELF[@]}"}; do
    kill -9 -- "-$pid" 2>/dev/null
  done
  rm -rf "$TMP"
}
trap cleanup EXIT

mkdir -p "$VM" "$STUBS" "$LOCKDIR" "$TMP/home/.ssh"
cp "$HERE/../lib.sh" "$HERE/../deploy.sh" "$HERE/../version.sh" "$VM/"
cp -R "$HERE/../remote" "$VM/remote"

mkdir -p "$TMP/pkg/forgearrai-9.9.built"
printf 'version: 9.9.built\ncommit: c0ffee\n' > "$TMP/pkg/forgearrai-9.9.built/VERSION.txt"
tar -C "$TMP/pkg" -czf "$TMP/built.tar.gz" forgearrai-9.9.built

# With HOLD, the tests wait here until RELEASE exists: a deployment "in progress".
cat > "$VM/run-tests.sh" <<'STUB'
#!/usr/bin/env bash
[[ -z "${HOLD:-}" ]] || touch "$STARTED"
[[ -z "${HOLD:-}" ]] || while [[ ! -e "$RELEASE" ]]; do sleep 0.1; done
[[ -z "${STUB_TESTS_FAIL:-}" ]] || exit 1
STUB
cat > "$VM/build-package.sh" <<'STUB'
#!/usr/bin/env bash
mkdir -p "$STUB_REPO/dist"
cp "$STUB_BUILT" "$STUB_REPO/dist/forgearrai-9.9.built.tar.gz"
echo "dist/forgearrai-9.9.built.tar.gz"
STUB
cat > "$STUBS/ssh" <<'STUB'
#!/usr/bin/env bash
command="${!#}"
echo "ssh $command" >> "$CALLS"
case "$command" in
  true | "sudo -n true") exit 0 ;;
  "sudo -n sh -c "*) echo "marker:test" ;;
  "uname -m") echo x86_64 ;;
  "mktemp -d "*) echo /tmp/forgearrai-deploy.AbC123 ;;
  "command -v rsync") exit 1 ;;
  "sudo -n flock "* | "sudo -n cat "*)
    [[ -z "${STUB_LOCK_HANG:-}" ]] || exec sleep 60
    # The VM runs it as root, with its own /run/lock.
    command="${command#sudo -n }"
    eval "${command//\/run\/lock\//$LOCKDIR/}"
    ;;
  "sudo -n bash "*) exit "${STUB_INSTALL_FAIL:-0}" ;;
  "rm -rf "*) exit 0 ;;
  *) exit 99 ;;
esac
STUB
cat > "$STUBS/ssh-add" <<'STUB'
#!/usr/bin/env bash
exit 0
STUB
for cmd in rsync scp; do
  cat > "$STUBS/$cmd" <<'STUB'
#!/usr/bin/env bash
echo "${0##*/} $*" >> "$CALLS"
STUB
done
chmod +x "$STUBS"/* "$VM"/*.sh

git -C "$REPO" init -q -b main
printf 'dist/\nscripts/deploy/*.env\n' > "$REPO/.gitignore"
git -C "$REPO" add -A
git -C "$REPO" -c user.name=t -c user.email=t@example.test -c core.hooksPath=/dev/null commit -q --no-verify -m first

fail=0
check() { # check <name> <condition-exit-status> [detail]
  if [[ "$2" -eq 0 ]]; then
    echo "ok   - $1"
  else
    echo "FAIL - $1: ${3:-}"
    fail=1
  fi
}

# start_deploy <calls-file> [VAR=value...] [-- argument...]: runs deploy.sh in
# its own process group, and sets pid. The output goes to <calls-file>.out.
start_deploy() {
  local calls="$1" vars=()
  shift
  while [[ $# -gt 0 && "$1" != -- ]]; do
    vars+=("$1")
    shift
  done
  [[ $# -eq 0 ]] || shift
  : > "$calls"
  (cd "$TMP" && exec setsid env -i PATH="$STUBS:$PATH" HOME="$TMP/home" CALLS="$calls" LOCKDIR="$LOCKDIR" \
    RELEASE="$RELEASE" STARTED="$STARTED" STUB_REPO="$REPO" STUB_BUILT="$TMP/built.tar.gz" \
    DEPLOY_HOST=vm.example.test DEPLOY_USER=deployer ${vars[@]+"${vars[@]}"} \
    "$VM/deploy.sh" --env test "$@" > "$calls.out" 2>&1) &
  pid=$!
  BYSELF+=("$pid")
}

# wait_for <command...>: waits up to 20 seconds for the command to succeed.
wait_for() {
  local i
  for ((i = 0; i < 200; i++)); do
    "$@" 2>/dev/null && return 0
    sleep 0.1
  done
  return 1
}

# run_deploy <calls-file> [VAR=value...] [-- argument...]: runs it to the end;
# sets status and output.
run_deploy() {
  start_deploy "$@"
  local waited="$pid"
  wait "$waited"
  status=$?
  output="$(cat "$1.out")"
}

# hold: starts a deployment that stays in the tests until RELEASE exists.
hold() {
  rm -f "$RELEASE" "$STARTED"
  start_deploy "$TMP/calls.first" HOLD=1
  first="$pid"
  wait_for test -e "$STARTED"
}
# finish_first: lets it end, and waits for it.
finish_first() {
  touch "$RELEASE"
  wait "$first" 2>/dev/null
  first_status=$?
}

# A second deployment while the first one is running.
hold
check "the first deployment gets to its tests with the lock" $? "$(cat "$TMP/calls.first" "$TMP/calls.first.out")"
info_before="$(cat "$LOCKDIR/forgearrai-deploy.info" 2>/dev/null)"
[[ "$info_before" == *"pid $first "* && "$info_before" == *"env=test"* && "$info_before" == *"action=deploy"* ]]
check "the lock records who holds it" $? "$info_before"

run_deploy "$TMP/calls.second"
[[ $status -eq 1 && "$output" == *"another deployment is running"* && "$output" == *"pid $first "* ]]
check "a second deployment fails with 1 and names the holder" $? "status $status: $output"
! grep -qE 'mktemp|rsync|scp|sudo -n bash|rm -rf|sudo -n sh -c' "$TMP/calls.second"
check "the second deployment touched nothing on the VM" $? "$(cat "$TMP/calls.second")"
[[ ! -d "$REPO/dist" || -z "$(ls "$REPO/dist")" ]]
check "the second deployment built nothing" $? "$(ls "$REPO/dist" 2>&1)"
[[ "$(cat "$LOCKDIR/forgearrai-deploy.info")" == "$info_before" ]]
check "the information of the lock is still the one of the holder" $? "$(cat "$LOCKDIR/forgearrai-deploy.info")"

# The lock covers every mode.
for mode in --bootstrap --restore-db "--rollback $TMP/built.tar.gz"; do
  # shellcheck disable=SC2086 # the mode is one or two words
  run_deploy "$TMP/calls.mode" DEPLOY_DB_DUMP=/srv/x.dump -- $mode
  [[ $status -eq 1 && "$output" == *"another deployment is running"* ]] \
    && ! grep -qE 'mktemp|rsync|scp|sudo -n bash|rm -rf|sudo -n sh -c' "$TMP/calls.mode"
  check "$mode stops while another deployment has the lock" $? "status $status: $output"
done

finish_first
[[ $first_status -eq 0 ]]
check "the first deployment ends well" $? "status $first_status: $(cat "$TMP/calls.first.out")"
run_deploy "$TMP/calls.third"
[[ $status -eq 0 && "$output" == *"Deployed version: 9.9.built"* ]]
check "when the first one ends, another deployment can take the lock" $? "status $status: $output"

# Killed without any chance to clean up.
hold
kill -9 "$first"
wait "$first" 2>/dev/null
second_status=1
for _ in 1 2 3 4 5 6 7 8 9 10; do
  start_deploy "$TMP/calls.after-kill"
  second="$pid"
  wait "$second"
  second_status=$?
  [[ $second_status -ne 1 ]] || ! grep -q "another deployment is running" "$TMP/calls.after-kill.out" || { sleep 1; continue; }
  break
done
touch "$RELEASE"
[[ $second_status -eq 0 ]]
check "after kill -9 of the first one, another deployment can take the lock" $? "status $second_status: $(cat "$TMP/calls.after-kill.out")"

# Interrupted: SIGTERM only to deploy.sh (not to its group), so the trap itself
# must free the lock. bash serves the signal once the tests, which run in the
# foreground, end: they are released right after the signal.
hold
kill -TERM "$first"
touch "$RELEASE"
wait "$first" 2>/dev/null
first_status=$?
[[ $first_status -eq 143 ]] && ! grep -qE 'mktemp|rsync|scp|sudo -n bash' "$TMP/calls.first"
check "SIGTERM makes deploy.sh exit with 143 without going on" $? "status $first_status: $(cat "$TMP/calls.first" "$TMP/calls.first.out")"
run_deploy "$TMP/calls.after-term"
[[ $status -eq 0 ]]
check "after SIGTERM, another deployment can take the lock" $? "status $status: $output"

# Interrupted as Ctrl-C does it: the signal reaches the whole group.
hold
kill -TERM -- "-$first"
wait "$first" 2>/dev/null
run_deploy "$TMP/calls.after-group"
[[ $status -eq 0 ]]
check "after a signal to the whole group, another deployment can take the lock" $? "status $status: $output"

# The connection is cut: the ssh session dies with everything it runs on the VM
# (the stub runs it here), and deploy.sh goes on without a lock session.
kill_tree() { # kill_tree <pid>
  local child
  for child in $(pgrep -P "$1"); do kill_tree "$child"; done
  kill -9 "$1" 2>/dev/null
}
hold
ssh_pid="$(pgrep -g "$first" -f 'stubs/ssh .*flock' | head -n 1)"
[[ -n "$ssh_pid" ]]
check "the ssh session of the lock is found" $? "no ssh stub in group $first: $(ps -eo pid,pgid,cmd | grep "$first" | head)"
kill_tree "$ssh_pid"
wait_for flock -n "$LOCKDIR/forgearrai-deploy.lock" true
run_deploy "$TMP/calls.after-cut"
[[ $status -eq 0 ]]
check "after the connection is cut, another deployment can take the lock" $? "status $status: $output"
finish_first
[[ $first_status -eq 0 ]]
check "the run that lost its connection still ends without trouble" $? "status $first_status: $(cat "$TMP/calls.first.out")"

# A run that fails after it took the lock.
rm -f "$RELEASE" "$STARTED"
run_deploy "$TMP/calls.fails" STUB_TESTS_FAIL=1
[[ $status -eq 1 && "$output" == *"the tests failed"* ]] && grep -q 'sudo -n flock' "$TMP/calls.fails"
check "a run whose tests fail, with the lock taken, exits with 1" $? "status $status: $output"
run_deploy "$TMP/calls.after-fail"
[[ $status -eq 0 ]]
check "after the tests fail, another deployment can take the lock" $? "status $status: $output"
run_deploy "$TMP/calls.install-fails" STUB_INSTALL_FAIL=1
[[ $status -eq 1 && "$output" == *"the installation failed"* ]] && grep -q 'rm -rf' "$TMP/calls.install-fails"
check "a run whose installation fails, with the lock taken, exits with 1 and cleans up" $? "status $status: $output"
run_deploy "$TMP/calls.after-install-fail"
[[ $status -eq 0 ]]
check "after the installation fails, another deployment can take the lock" $? "status $status: $output"

# A VM that does not answer.
start=$SECONDS
run_deploy "$TMP/calls.hang" STUB_LOCK_HANG=1 DEPLOY_LOCK_TIMEOUT=1
[[ $status -eq 1 && "$output" == *"did not confirm the lock in 1 seconds"* ]] && ((SECONDS - start < 30))
check "no answer from the VM in time fails with 1" $? "status $status after $((SECONDS - start))s: $output"
! grep -qE 'mktemp|rsync|scp|sudo -n bash|rm -rf' "$TMP/calls.hang"
check "and nothing was changed" $? "$(cat "$TMP/calls.hang")"

exit "$fail"
