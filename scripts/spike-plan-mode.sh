#!/usr/bin/env bash
# Spike of the "idea → plan → adversarial review" phase, without the server.
# Reproduces the headless mechanics the runner relies on (findings in
# doc/handoffs/spike_plan_mode.md):
#   1. Claude Code in plan mode with --json-schema: round 1 (questions).
#   2. The same session resumed with answers, using a subagent: round 2.
#   3. Codex exec reviewing the plan with --output-schema.
#
# Environment:
#   CLAUDE_BIN    Claude Code executable (default: PATH, then the VS Code extension)
#   CODEX_BIN     Codex executable (default: PATH, then the VS Code extension)
#   MODEL         planner model (default: haiku; the phase uses claude-opus-5-5)
#   CODEX_ARGS    sandbox arguments for codex (default: --sandbox read-only).
#                 In a container without user namespaces the read-only sandbox
#                 cannot run commands; see the spike notes.
#   OUT           output directory (default: a new temp dir)
#   SKIP_CODEX=1  stop after the Claude rounds
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
out="${OUT:-$(mktemp -d /tmp/forge-spike.XXXXXX)}"
model="${MODEL:-haiku}"

claude_bin="${CLAUDE_BIN:-$(command -v claude || true)}"
[[ -n "$claude_bin" ]] || claude_bin="$(ls -d "$HOME"/.vscode-server/extensions/anthropic.claude-code-*/resources/native-binary/claude 2>/dev/null | tail -1 || true)"
codex_bin="${CODEX_BIN:-$(command -v codex || true)}"
[[ -n "$codex_bin" ]] || codex_bin="$(ls -d "$HOME"/.vscode-server/extensions/openai.chatgpt-*/bin/linux-x86_64/codex 2>/dev/null | tail -1 || true)"
[[ -x "$claude_bin" ]] || { echo "Claude Code not found; set CLAUDE_BIN" >&2; exit 1; }
command -v jq >/dev/null || { echo "jq is required" >&2; exit 1; }

repo="$out/repo"
mkdir -p "$repo"
(
  cd "$repo"
  git init -q -b main
  printf 'module demo\n\ngo 1.26\n' > go.mod
  printf 'package demo\n\nfunc Sum(a, b int) int { return a + b }\n' > sum.go
  git add . && git -c commit.gpgsign=false -c core.hooksPath=/dev/null commit -qm init
)
schema="$(cat "$root/internal/planning/prompts/plan_output.schema.json")"
system="$(cat "$root/internal/planning/prompts/planMode.md")"

last_result() { jq -cs '[.[] | select(.type == "result")] | last' "$1"; }

echo "== round 1: plan mode, structured output ($model)"
(cd "$repo" && "$claude_bin" -p "## Idea (version 1)

Add a Sub(a, b) function and a small CLI that prints Sum and Sub of two numbers." \
  --output-format stream-json --verbose --model "$model" --permission-mode plan \
  --disallowedTools Edit Write NotebookEdit --append-system-prompt "$system" \
  --json-schema "$schema" --max-budget-usd 1 </dev/null >"$out/round1.jsonl")
r1="$(last_result "$out/round1.jsonl")"
session="$(jq -r .session_id <<<"$r1")"
jq '{subtype, session_id, status: .structured_output.status, questions: [.structured_output.questions[]?.id], cost: .total_cost_usd, models: (.modelUsage | keys)}' <<<"$r1"
test -z "$(git -C "$repo" status --porcelain)" || { echo "worktree modified in plan mode" >&2; exit 1; }

echo "== round 2: resume $session with answers and a subagent"
(cd "$repo" && "$claude_bin" -p "## Answers
Take the recommended option for every question. Before finishing, use the Explore subagent to double-check the repository layout. Then return the final plan with status plan_ready." \
  --resume "$session" --output-format stream-json --verbose --model "$model" --permission-mode plan \
  --disallowedTools Edit Write NotebookEdit --append-system-prompt "$system" \
  --json-schema "$schema" --max-budget-usd 1 </dev/null >"$out/round2.jsonl")
r2="$(last_result "$out/round2.jsonl")"
jq '{subtype, session_id, status: .structured_output.status, cost: .total_cost_usd, subagents: .subagent_stats.by_type}' <<<"$r2"
echo "result events in round 2: $(jq -s '[.[] | select(.type == "result")] | length' "$out/round2.jsonl")"
echo "subagent launches:"
jq -c 'select(.type == "assistant") | .message.content[]? | select(.type == "tool_use" and .name == "Agent") | {id, subagent_type: .input.subagent_type, description: .input.description}' "$out/round2.jsonl"
jq -c 'select((.tool_use_result | type) == "object" and .tool_use_result.resolvedModel != null) | {agent: .tool_use_result.agentId, model: .tool_use_result.resolvedModel}' "$out/round2.jsonl"
jq -r '.structured_output.plan_markdown' <<<"$r2" >"$out/plan.md"
test -z "$(git -C "$repo" status --porcelain)" || { echo "worktree modified in plan mode" >&2; exit 1; }

if [[ "${SKIP_CODEX:-}" == 1 ]]; then echo "outputs in $out"; exit 0; fi
[[ -x "$codex_bin" ]] || { echo "Codex not found; set CODEX_BIN or SKIP_CODEX=1" >&2; exit 1; }
echo "== adversarial review with codex"
read -r -a codex_args <<<"${CODEX_ARGS:---sandbox read-only}"
(cd "$repo" && "$codex_bin" exec --json "${codex_args[@]}" --skip-git-repo-check --ephemeral \
  --output-schema "$root/internal/planning/prompts/review_output.schema.json" -o "$out/review.json" \
  "$(cat "$root/internal/planning/prompts/reviewMode.md")" <"$out/plan.md" >"$out/codex.jsonl")
jq -c 'select(.type == "thread.started" or .type == "turn.completed")' "$out/codex.jsonl"
jq '{summary, findings: [.findings[] | {severity, title}]}' "$out/review.json"
test -z "$(git -C "$repo" status --porcelain)" || { echo "worktree modified by the reviewer" >&2; exit 1; }
echo "outputs in $out"
