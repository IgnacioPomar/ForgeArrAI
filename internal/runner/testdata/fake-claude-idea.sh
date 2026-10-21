#!/usr/bin/env bash
# Fake Claude Code CLI for the end-to-end tests of an idea: the conflict
# resolver (whose prompt starts "You are the conflict resolver" or says so)
# runs as fake-resolver.sh, every other agent as fake-claude.sh. The prompt
# arrives on stdin; it is read here to choose and handed on to the fake.
set -euo pipefail
here="$(dirname "$0")"
prompt="$(cat)"
if [[ "$prompt" == *"conflict resolver"* ]]; then
  exec "$here/fake-resolver.sh" "$@" <<<"$prompt"
fi
exec "$here/fake-claude.sh" "$@" <<<"$prompt"
