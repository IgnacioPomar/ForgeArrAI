#!/usr/bin/env bash
# Fake Claude Code CLI for tests. It accepts the arguments the runner passes
# (-p PROMPT --output-format stream-json --verbose --session-id|--resume ID
# [--model M] [--effort E | --settings JSON]) and emits a minimal stream-json
# transcript.
#   first intervention: commits a broken Sum (a - b)
#   resumed correction: commits the right Sum (a + b)
#   unit k > 1 ("Current unit k/N" in the prompt): adds unitk.go in two
#   commits, which the runner squashes into one
# FAKE_CLAUDE_MODE=no-commit makes it end without delivering.
# FAKE_CLAUDE_ARGS_LOG, when set, receives one line per run with the
# arguments other than the prompt.
# FAKE_CLAUDE_NO_EFFORT=1 hides --effort from --help.
set -euo pipefail

if [[ "${1:-}" == "--help" ]]; then
  echo "Usage: claude [options] [prompt]"
  echo "  --model <model>     Model for the current session"
  if [[ "${FAKE_CLAUDE_NO_EFFORT:-}" != "1" ]]; then
    echo "  --effort <level>    Effort level for the current session (low, medium, high, xhigh, max)"
  fi
  echo "  --settings <file-or-json>  Additional settings"
  exit 0
fi

session="" resume=0 prompt="" logged=()
while [[ $# -gt 0 ]]; do
  case "$1" in
    --session-id) session="$2"; logged+=("$1" "$2"); shift 2 ;;
    --resume) session="$2"; resume=1; logged+=("$1" "$2"); shift 2 ;;
    -p) prompt="$2"; shift 2 ;;
    --output-format) shift 2 ;;
    --model|--effort|--settings) logged+=("$1" "$2"); shift 2 ;;
    *) shift ;;
  esac
done
if [[ -n "${FAKE_CLAUDE_ARGS_LOG:-}" ]]; then
  echo "${logged[*]}" >> "$FAKE_CLAUDE_ARGS_LOG"
fi

echo "{\"type\":\"system\",\"subtype\":\"init\",\"session_id\":\"$session\",\"model\":\"fake\"}"

if [[ "${FAKE_CLAUDE_MODE:-}" == "no-commit" ]]; then
  echo "{\"type\":\"result\",\"subtype\":\"success\",\"is_error\":false,\"num_turns\":1,\"session_id\":\"$session\"}"
  exit 0
fi

unit=1
if [[ "$prompt" =~ Current\ unit\ ([0-9]+)/ ]]; then
  unit="${BASH_REMATCH[1]}"
fi

if [[ $unit -gt 1 && $resume -eq 0 ]]; then
  summary="unit $unit"
  printf 'package demo\n\nfunc Unit%s() int { return 0 }\n' "$unit" > "unit$unit.go"
  git add "unit$unit.go"
  git commit -q -m "unit $unit: add Unit$unit"
  printf 'package demo\n\nfunc Unit%s() int { return %s }\n' "$unit" "$unit" > "unit$unit.go"
  git add "unit$unit.go"
  git commit -q -m "unit $unit: return $unit"
  files="[\"unit$unit.go\"]"
else
  if [[ $resume -eq 0 ]]; then
    op="-"; summary="first implementation of Sum"
  else
    op="+"; summary="fixed Sum after failing tests"
  fi
  printf 'package demo\n\nfunc Sum(a, b int) int { return a %s b }\n' "$op" > sum.go
  echo "{\"type\":\"assistant\",\"message\":{\"content\":[{\"type\":\"text\",\"text\":\"Writing sum.go\"},{\"type\":\"tool_use\",\"name\":\"Write\",\"input\":{\"file_path\":\"sum.go\"}}]}}"
  git add sum.go
  git commit -q -m "$summary"
  files='["sum.go"]'
fi
commit=$(git rev-parse HEAD)
printf '{"summary":"%s","commit":"%s","files_changed":%s,"notes":""}\n' "$summary" "$commit" "$files" > "$FORGE_HANDOFF_PATH"
echo "{\"type\":\"result\",\"subtype\":\"success\",\"is_error\":false,\"num_turns\":2,\"total_cost_usd\":0.01,\"session_id\":\"$session\"}"
