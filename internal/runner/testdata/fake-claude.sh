#!/usr/bin/env bash
# Fake Claude Code CLI for tests. It accepts the arguments the runner passes
# (-p [PROMPT, else on stdin] --output-format stream-json --verbose --session-id|--resume ID
# [--model M] [--effort E | --settings JSON]) and emits a minimal stream-json
# transcript.
#   first intervention: commits a broken Sum (a - b)
#   resumed correction: commits the right Sum (a + b)
#   unit k > 1 ("Current task k/N", or "Current unit k/N" from the old prompts, in the prompt): adds unitk.go in two
#   commits (which the runner squashes into one on the branch of a task)
# FAKE_CLAUDE_MODE=no-commit makes it end without delivering; =ask / =redesign
# make it stop with a needs_human handoff (questions / redesign_request); so
# does a first run whose prompt has FAKE_ASK (the reply resumes it normally).
# A prompt with FAKE_REVIEW is an adversary: it reports a blocker (and a nit)
# the first time, nothing afterwards, and never commits; the correction whose
# prompt has FAKE_FIX_FINDINGS adds review.go. FAKE_CLAUDE_PROMPT_LOG, when
# set, receives every prompt.
# FAKE_CLAUDE_ARGS_LOG, when set, receives one line per run with the
# arguments other than the prompt.
# FAKE_CLAUDE_NO_EFFORT=1 hides --effort from --help.
# FAKE_CLAUDE_NO_ENFORCE=1 hides --max-budget-usd and --disallowedTools from
# --help. FAKE_CLAUDE_SLEEP=<seconds> waits before doing anything (a time
# limit); FAKE_CLAUDE_MODE=over-budget ends with error_max_budget_usd;
# FAKE_CLAUDE_MODEL_USAGE=<json> is the modelUsage of the result event.
# FAKE_CLAUDE_USAGE=<json> is the usage of the result events.
# FAKE_CLAUDE_COST=<usd> is the total_cost_usd of the result events.
# FAKE_CLAUDE_MODE=crash ends with an error and no result event.
# FAKE_CLAUDE_DIRTY=1 leaves wip.txt uncommitted before anything else (the
# work in progress of a run cut at a limit).
# FAKE_CLAUDE_DELEGATE="Task Read Agent" emits a tool_use event for each
# tool named (the delegation tools launch subagents).
# FAKE_CLAUDE_SUBAGENT_MODELS="m1 m2" emits an event of a subagent (with
# parent_tool_use_id) answering with each model, after one of the main agent.
# FAKE_CLAUDE_MOVE_REF=<ref> makes an implementation also point ref at the
# commit it delivers, as an agent that touches branches it must not.
set -euo pipefail

if [[ "${1:-}" == "--help" ]]; then
  echo "Usage: claude [options] [prompt]"
  echo "  --model <model>     Model for the current session"
  if [[ "${FAKE_CLAUDE_NO_EFFORT:-}" != "1" ]]; then
    echo "  --effort <level>    Effort level for the current session (low, medium, high, xhigh, max)"
  fi
  if [[ "${FAKE_CLAUDE_NO_ENFORCE:-}" != "1" ]]; then
    echo "  --max-budget-usd <amount>  Maximum dollar amount to spend on API calls"
    echo "  --disallowedTools, --disallowed-tools <tools...>  Tools to deny"
  fi
  echo "  --settings <file-or-json>  Additional settings"
  exit 0
fi

session="" resume=0 prompt="" logged=()
while [[ $# -gt 0 ]]; do
  case "$1" in
    --session-id) session="$2"; logged+=("$1" "$2"); shift 2 ;;
    --resume) session="$2"; resume=1; logged+=("$1" "$2"); shift 2 ;;
    -p) shift; if [[ $# -gt 0 && "$1" != -* ]]; then prompt="$1"; shift; else prompt="$(cat)"; fi ;;
    --output-format) shift 2 ;;
    --model|--effort|--settings|--max-budget-usd|--disallowedTools) logged+=("$1" "$2"); shift 2 ;;
    *) shift ;;
  esac
done
if [[ -n "${FAKE_CLAUDE_ARGS_LOG:-}" ]]; then
  echo "${logged[*]}" >> "$FAKE_CLAUDE_ARGS_LOG"
fi

if [[ -n "${FAKE_CLAUDE_PROMPT_LOG:-}" ]]; then
  printf '%s\n=====\n' "$prompt" >> "$FAKE_CLAUDE_PROMPT_LOG"
fi
echo "{\"type\":\"system\",\"subtype\":\"init\",\"session_id\":\"$session\",\"model\":\"fake\"}"
if [[ "${FAKE_CLAUDE_DIRTY:-}" == "1" ]]; then
  echo "partial work" > wip.txt
fi
if [[ -n "${FAKE_CLAUDE_DELEGATE:-}" ]]; then
  for tool in $FAKE_CLAUDE_DELEGATE; do
    echo "{\"type\":\"assistant\",\"message\":{\"content\":[{\"type\":\"tool_use\",\"name\":\"$tool\",\"input\":{\"description\":\"sub\"}}]}}"
  done
fi
if [[ -n "${FAKE_CLAUDE_SUBAGENT_MODELS:-}" ]]; then
  echo "{\"type\":\"assistant\",\"message\":{\"model\":\"main-model\",\"content\":[]}}"
  for model in $FAKE_CLAUDE_SUBAGENT_MODELS; do
    echo "{\"type\":\"assistant\",\"parent_tool_use_id\":\"toolu_1\",\"message\":{\"model\":\"$model\",\"content\":[{\"type\":\"text\",\"text\":\"sub\"}]}}"
  done
fi
if [[ -n "${FAKE_CLAUDE_SLEEP:-}" ]]; then
  sleep "$FAKE_CLAUDE_SLEEP"
fi
usage=""
if [[ -n "${FAKE_CLAUDE_MODEL_USAGE:-}" ]]; then
  usage=",\"modelUsage\":$FAKE_CLAUDE_MODEL_USAGE"
fi
if [[ -n "${FAKE_CLAUDE_USAGE:-}" ]]; then
  usage="$usage,\"usage\":$FAKE_CLAUDE_USAGE"
fi
if [[ -n "${FAKE_CLAUDE_COST:-}" ]]; then
  usage="$usage,\"total_cost_usd\":$FAKE_CLAUDE_COST"
fi
if [[ "${FAKE_CLAUDE_MODE:-}" == "crash" ]]; then
  echo "authentication failed" >&2
  exit 1
fi
if [[ "${FAKE_CLAUDE_MODE:-}" == "over-budget" ]]; then
  echo "{\"type\":\"result\",\"subtype\":\"error_max_budget_usd\",\"is_error\":true,\"num_turns\":3,\"total_cost_usd\":0.5,\"session_id\":\"$session\"$usage}"
  exit 1
fi

if [[ "${FAKE_CLAUDE_MODE:-}" == "no-commit" ]]; then
  echo "{\"type\":\"result\",\"subtype\":\"success\",\"is_error\":false,\"num_turns\":1,\"session_id\":\"$session\"$usage}"
  exit 0
fi


result="{\"type\":\"result\",\"subtype\":\"success\",\"is_error\":false,\"num_turns\":1,\"session_id\":\"$session\"$usage}"

# Stops to ask a person, without committing.
if [[ "${FAKE_CLAUDE_MODE:-}" == "ask" || ( $resume -eq 0 && "$prompt" == *FAKE_ASK* ) ]]; then
  printf '{"outcome":"needs_human","summary":"waiting for an answer","commit":"%s","questions":["Which storage?","Which port?"]}\n' "$(git rev-parse HEAD)" > "$FORGE_HANDOFF_PATH"
  echo "$result"
  exit 0
fi
if [[ "${FAKE_CLAUDE_MODE:-}" == "redesign" ]]; then
  printf '{"outcome":"needs_human","summary":"cannot continue","commit":"%s","redesign_request":{"reason":"the plan needs a queue","proposal":"add a queue unit first"}}\n' "$(git rev-parse HEAD)" > "$FORGE_HANDOFF_PATH"
  echo "$result"
  exit 0
fi

# Adversary ("FAKE_REVIEW" in the prompt): reports a blocker the first time and
# nothing afterwards; it never commits.
if [[ "$prompt" == *FAKE_REVIEW* ]]; then
  counter="$(dirname "$FORGE_HANDOFF_PATH")/review-count"
  n=$(( $(cat "$counter" 2>/dev/null || echo 0) + 1 ))
  echo "$n" > "$counter"
  findings='[]'
  if [[ $n -eq 1 ]]; then
    findings='[{"severity":"blocker","title":"FAKE_FIX_FINDINGS missing review file","file":"sum.go"},{"severity":"nit","title":"naming"}]'
  fi
  printf '{"summary":"review %s","commit":"%s","files_changed":[],"notes":"","findings":%s}\n' "$n" "$(git rev-parse HEAD)" "$findings" > "$FORGE_HANDOFF_PATH"
  echo "$result"
  exit 0
fi

# Correction of the findings: adds a file instead of touching Sum again.
if [[ $resume -eq 1 && "$prompt" == *FAKE_FIX_FINDINGS* ]]; then
  printf 'package demo\n' > review.go
  git add review.go
  git commit -q -m "address review"
  printf '{"summary":"addressed the review","commit":"%s","files_changed":["review.go"],"notes":""}\n' "$(git rev-parse HEAD)" > "$FORGE_HANDOFF_PATH"
  echo "$result"
  exit 0
fi

unit=1
if [[ "$prompt" =~ Current\ (unit|task)\ ([0-9]+)/ ]]; then
  unit="${BASH_REMATCH[2]}"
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
if [[ -n "${FAKE_CLAUDE_MOVE_REF:-}" ]]; then
  git update-ref "$FAKE_CLAUDE_MOVE_REF" "$commit"
fi
printf '{"summary":"%s","commit":"%s","files_changed":%s,"notes":""}\n' "$summary" "$commit" "$files" > "$FORGE_HANDOFF_PATH"
echo "{\"type\":\"result\",\"subtype\":\"success\",\"is_error\":false,\"num_turns\":2,\"total_cost_usd\":0.01,\"session_id\":\"$session\"$usage}"
