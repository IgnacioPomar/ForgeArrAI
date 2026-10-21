#!/usr/bin/env bash
# Fake Claude Code CLI as the conflict resolver, for tests. It accepts the
# arguments the runner passes (see fake-claude.sh) and, in the worktree of
# the candidate, does what FAKE_RESOLVE says:
#   theirs    takes the version of the idea of every unmerged path (git rm
#             when the idea deleted it), stages it and explains each one
#   ours      the same with the version of the target
#   unstaged  resolves, then changes a resolved file without staging it
#   markers   stages the files with their conflict markers
#   commit    resolves and commits (as it must not)
#   outside   resolves and also changes extra.txt (justified when
#             FAKE_JUSTIFY=1)
#   silent    resolves and explains nothing
#   ask       stops with a question
#   sleep     sleeps 30 seconds
#   move      resolves and moves the branch FAKE_TARGET to the target tip
# FAKE_EXPLAIN lists the paths it explains (default: the unmerged ones).
# FAKE_CLAUDE_PROMPT_LOG receives every prompt and FAKE_CLAUDE_ARGS_LOG the
# other arguments, one line per run.
set -euo pipefail

session="" prompt="" logged=()
while [[ $# -gt 0 ]]; do
  case "$1" in
    --session-id|--resume) session="$2"; logged+=("$1" "$2"); shift 2 ;;
    -p) shift; if [[ $# -gt 0 && "$1" != -* ]]; then prompt="$1"; shift; else prompt="$(cat)"; fi ;;
    --output-format) shift 2 ;;
    --model|--effort|--settings) logged+=("$1" "$2"); shift 2 ;;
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
result="{\"type\":\"result\",\"subtype\":\"success\",\"is_error\":false,\"num_turns\":1,\"total_cost_usd\":0.02,\"usage\":{\"input_tokens\":11,\"output_tokens\":7},\"session_id\":\"$session\"}"

mode="${FAKE_RESOLVE:-theirs}"
conflicted="$(git diff --name-only --diff-filter=U)"
explain="${FAKE_EXPLAIN:-$conflicted}"

if [[ "$mode" == "ask" ]]; then
  printf '{"outcome":"needs_human","summary":"both change the timeout","questions":["Which timeout wins, 10s or 30s?"]}\n' > "$FORGE_HANDOFF_PATH"
  echo "$result"
  exit 0
fi
if [[ "$mode" == "sleep" ]]; then
  sleep 30
fi

side="--theirs"; stage=3
if [[ "$mode" == "ours" ]]; then side="--ours"; stage=2; fi
for p in $conflicted; do
  if [[ "$mode" == "markers" ]]; then
    git add -- "$p"
  elif git cat-file -e ":$stage:$p" 2>/dev/null; then
    git checkout "$side" -- "$p"
    git add -- "$p"
  else
    git rm -q -- "$p"
  fi
done

outside='[]'
case "$mode" in
  unstaged)
    for p in $conflicted; do echo "changed after staging" >> "$p"; break; done ;;
  commit)
    git -c core.hooksPath=/dev/null commit -q --no-edit ;;
  outside)
    echo "extra" > extra.txt
    git add extra.txt
    if [[ "${FAKE_JUSTIFY:-}" == "1" ]]; then
      outside='[{"path":"extra.txt","justification":"the merge needs it to build"}]'
    fi ;;
  move)
    git update-ref "refs/heads/$FAKE_TARGET" "$(git rev-parse HEAD)" ;;
esac

resolutions=""
if [[ "$mode" != "silent" ]]; then
  for p in $explain; do
    resolutions+="${resolutions:+,}{\"path\":\"$p\",\"decision\":\"${side#--}\",\"justification\":\"the idea supersedes it\"}"
  done
fi
printf '{"summary":"took %s","resolutions":[%s],"outside_changes":%s}\n' "${side#--}" "$resolutions" "$outside" > "$FORGE_HANDOFF_PATH"
echo "$result"
