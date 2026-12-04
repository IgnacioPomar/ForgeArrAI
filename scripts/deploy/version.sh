#!/usr/bin/env bash
# Prints the ForgeArrAI version as MAJOR.MINOR.YYYYMMDD[-SNAPSHOT]+<sha8>.
#
# Usage: scripts/deploy/version.sh
#
# MAJOR.MINOR is read from the VERSION file at the repository root. Lines that
# start with # are comments; the other content must be MAJOR.MINOR. An
# incompatible change between the runner and the server requires raising MAJOR
# (internal/version applies that rule).
# YYYYMMDD is the UTC date of the HEAD commit. -SNAPSHOT is appended when the
# working tree has uncommitted or untracked changes. Without git the output is
# MAJOR.MINOR.<today UTC>-SNAPSHOT+nogit.
# Requires GNU date for the commit date.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd -P)"

die() {
  echo "version.sh: $*" >&2
  exit 1
}

[[ -f "$ROOT/VERSION" ]] || die "missing $ROOT/VERSION"
# grep fails when VERSION holds only comments; that leaves base empty and the check below reports it.
base="$({ grep -v '^[[:space:]]*#' "$ROOT/VERSION" || true; } | tr -d '[:space:]')"
[[ "$base" =~ ^[0-9]+\.[0-9]+$ ]] || die "VERSION must be MAJOR.MINOR, got '$base'"

# A repository counts only when ROOT itself is its top level and HEAD exists,
# so a checkout nested inside another repository does not pick up its history.
is_repo=false
if command -v git >/dev/null 2>&1 \
  && top="$(git -C "$ROOT" rev-parse --show-toplevel 2>/dev/null)" \
  && [[ "$top" == "$ROOT" ]] \
  && git -C "$ROOT" rev-parse --verify -q HEAD >/dev/null 2>&1; then
  is_repo=true
fi

if [[ "$is_repo" == true ]]; then
  commit_epoch="$(git -C "$ROOT" log -1 --format=%ct HEAD)"
  date_part="$(date -u -d "@$commit_epoch" +%Y%m%d)"
  sha8="$(git -C "$ROOT" rev-parse HEAD | cut -c1-8)"
  snapshot=""
  if [[ -n "$(git -C "$ROOT" status --porcelain)" ]]; then
    snapshot="-SNAPSHOT"
  fi
  echo "$base.$date_part$snapshot+$sha8"
else
  echo "$base.$(date -u +%Y%m%d)-SNAPSHOT+nogit"
fi
