#!/usr/bin/env bash
# Fake Claude Code CLI for tests. It accepts the arguments the runner passes
# (-p PROMPT --output-format stream-json --verbose --session-id|--resume ID)
# and emits a minimal stream-json transcript.
#   first intervention: commits a broken Sum (a - b)
#   resumed correction: commits the right Sum (a + b)
# FAKE_CLAUDE_MODE=no-commit makes it end without delivering.
set -euo pipefail

session="" resume=0
while [[ $# -gt 0 ]]; do
  case "$1" in
    --session-id) session="$2"; shift 2 ;;
    --resume) session="$2"; resume=1; shift 2 ;;
    -p|--output-format) shift 2 ;;
    *) shift ;;
  esac
done

echo "{\"type\":\"system\",\"subtype\":\"init\",\"session_id\":\"$session\",\"model\":\"fake\"}"

if [[ "${FAKE_CLAUDE_MODE:-}" == "no-commit" ]]; then
  echo "{\"type\":\"result\",\"subtype\":\"success\",\"is_error\":false,\"num_turns\":1,\"session_id\":\"$session\"}"
  exit 0
fi

if [[ $resume -eq 0 ]]; then
  op="-"; summary="first implementation of Sum"
else
  op="+"; summary="fixed Sum after failing tests"
fi
printf 'package demo\n\nfunc Sum(a, b int) int { return a %s b }\n' "$op" > sum.go
echo "{\"type\":\"assistant\",\"message\":{\"content\":[{\"type\":\"text\",\"text\":\"Writing sum.go\"},{\"type\":\"tool_use\",\"name\":\"Write\",\"input\":{\"file_path\":\"sum.go\"}}]}}"
git add sum.go
git commit -q -m "$summary"
commit=$(git rev-parse HEAD)
printf '{"summary":"%s","commit":"%s","files_changed":["sum.go"],"notes":""}\n' "$summary" "$commit" > "$FORGE_HANDOFF_PATH"
echo "{\"type\":\"result\",\"subtype\":\"success\",\"is_error\":false,\"num_turns\":2,\"total_cost_usd\":0,\"session_id\":\"$session\"}"
