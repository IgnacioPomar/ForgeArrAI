# Helpers shared by the local scripts of scripts/testvm/. Source it, do not run it.
# shellcheck shell=bash

# log prints a message to stderr, so stdout stays free for results.
log() {
  echo "==> $*" >&2
}

# die prints an error to stderr and exits with status 1.
die() {
  echo "${0##*/}: $*" >&2
  exit 1
}

# root prints the absolute path of the repository root.
root() {
  (cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd -P)
}
