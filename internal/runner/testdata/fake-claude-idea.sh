#!/usr/bin/env bash
# Fake Claude Code CLI for the end-to-end tests of an idea: the conflict
# resolver (whose prompt starts "You are the conflict resolver" or says so)
# runs as fake-resolver.sh, every other agent as fake-claude.sh.
set -euo pipefail
here="$(dirname "$0")"
args=("$@")
for ((i = 0; i < ${#args[@]}; i++)); do
  if [[ "${args[i]}" == "-p" && "${args[i+1]:-}" == *"conflict resolver"* ]]; then
    exec "$here/fake-resolver.sh" "$@"
  fi
done
exec "$here/fake-claude.sh" "$@"
