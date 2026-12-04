#!/usr/bin/env bash
# Tests scripts/deploy/version.sh against temporary repositories.
# Usage: scripts/deploy/tests/version_test.sh
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
SCRIPT="$HERE/../version.sh"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

fail=0
check() { # check <name> <condition-exit-status> <detail>
  if [[ "$2" -eq 0 ]]; then
    echo "ok   - $1"
  else
    echo "FAIL - $1: $3"
    fail=1
  fi
}

# Builds a repo at $1 with the script and VERSION 0.1; commits when $2 is "commit".
make_repo() {
  local dir="$1"
  mkdir -p "$dir/scripts/deploy"
  cp "$SCRIPT" "$dir/scripts/deploy/version.sh"
  printf '0.1\n' > "$dir/VERSION"
  git -C "$dir" init -q
  git -C "$dir" add -A
  GIT_AUTHOR_DATE="2026-03-04T12:00:00Z" GIT_COMMITTER_DATE="2026-03-04T12:00:00Z" \
    git -C "$dir" -c core.hooksPath=/dev/null -c user.name=test -c user.email=test@example.invalid commit -q -m init
}

VERSION_RE='^[0-9]+\.[0-9]+\.[0-9]{8}(-SNAPSHOT)?\+[0-9a-f]{8}$'

# Clean tree.
clean="$TMP/clean"
make_repo "$clean"
out="$("$clean/scripts/deploy/version.sh")"
sha8="$(git -C "$clean" rev-parse HEAD | cut -c1-8)"
[[ "$out" =~ $VERSION_RE && "$out" != *SNAPSHOT* ]]; check "clean tree matches format without SNAPSHOT" $? "got '$out'"
[[ "$out" == "0.1.20260304+$sha8" ]]; check "clean tree uses HEAD commit date and sha8" $? "got '$out', want 0.1.20260304+$sha8"

# Dirty tree (untracked file).
dirty="$TMP/dirty"
make_repo "$dirty"
echo change > "$dirty/untracked.txt"
out="$("$dirty/scripts/deploy/version.sh")"
[[ "$out" == "0.1.20260304-SNAPSHOT+$sha8" ]]; check "dirty tree adds -SNAPSHOT before +" $? "got '$out'"

# Dirty tree (modified tracked file).
modified="$TMP/modified"
make_repo "$modified"
echo '# change' >> "$modified/scripts/deploy/version.sh"
out="$("$modified/scripts/deploy/version.sh")"
[[ "$out" == *-SNAPSHOT+* ]]; check "modified tracked file adds -SNAPSHOT" $? "got '$out'"

# No git.
nogit="$TMP/nogit"
mkdir -p "$nogit/scripts/deploy"
cp "$SCRIPT" "$nogit/scripts/deploy/version.sh"
printf '0.1\n' > "$nogit/VERSION"
out="$("$nogit/scripts/deploy/version.sh")"
today="$(date -u +%Y%m%d)"
[[ "$out" == "0.1.$today-SNAPSHOT+nogit" ]]; check "without git is a snapshot with today's date" $? "got '$out'"

# Checkout nested inside another repository: its top level is not ROOT.
outer="$TMP/outer"
make_repo "$outer"
inner="$outer/nested"
mkdir -p "$inner/scripts/deploy"
cp "$SCRIPT" "$inner/scripts/deploy/version.sh"
printf '0.1\n' > "$inner/VERSION"
out="$("$inner/scripts/deploy/version.sh")"
[[ "$out" == "0.1.$today-SNAPSHOT+nogit" ]]; check "nested checkout inside a repo is treated as no git" $? "got '$out'"

# Repository initialised without any commit: HEAD does not resolve.
empty="$TMP/empty"
mkdir -p "$empty/scripts/deploy"
cp "$SCRIPT" "$empty/scripts/deploy/version.sh"
printf '0.1\n' > "$empty/VERSION"
git -C "$empty" init -q
out="$("$empty/scripts/deploy/version.sh")"
[[ "$out" == "0.1.$today-SNAPSHOT+nogit" ]]; check "repo without commits is treated as no git" $? "got '$out'"

# VERSION with comment lines: they are ignored.
commented="$TMP/commented"
make_repo "$commented"
printf '# comentario\n0.1\n' > "$commented/VERSION"
out="$("$commented/scripts/deploy/version.sh")"
[[ "$out" == 0.1.20260304-SNAPSHOT+* ]]; check "comment lines in VERSION are ignored" $? "got '$out'"

# VERSION with only comments is rejected.
onlycomments="$TMP/onlycomments"
make_repo "$onlycomments"
printf '# solo comentario\n' > "$onlycomments/VERSION"
if "$onlycomments/scripts/deploy/version.sh" >/dev/null 2>&1; then
  check "VERSION without MAJOR.MINOR is rejected" 1 "script succeeded"
else
  check "VERSION without MAJOR.MINOR is rejected" 0 ""
fi

# Invalid VERSION.
bad="$TMP/bad"
make_repo "$bad"
printf '1.2.3\n' > "$bad/VERSION"
if "$bad/scripts/deploy/version.sh" >/dev/null 2>&1; then
  check "invalid VERSION is rejected" 1 "script succeeded"
else
  check "invalid VERSION is rejected" 0 ""
fi

exit "$fail"
