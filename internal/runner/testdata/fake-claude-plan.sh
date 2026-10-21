#!/usr/bin/env bash
# Fake Claude Code CLI in plan mode, for tests. It mimics the stream-json the
# spike recorded (doc/handoffs/spike_plan_mode.md): a background Explore
# subagent, StructuredOutput and two result events, the last one with the
# structured output.
#   new session without answers in the prompt → needs_answers with a question
#   prompt with answers (resumed or stateless)   → plan_ready
# FAKE_PLAN_MODE:
#   resume-fails  --resume exits with an error before loading the session
#   invalid-once  the first output lacks structured output; the repair is valid
#   resume-empty  --resume ends with an error result without any assistant message
#   invalid-always every output lacks structured output (the repair fails too)
#   fail-repair   the first output is invalid and the repair turn exits with an error
#   modes may be combined, e.g. resume-fails+invalid-once
#   write         modifies the checkout (read-only violation)
#   slow          sleeps 30s before answering (for cancellation)
set -euo pipefail

session="" resume=0 prompt="" model="" mode=""
while [[ $# -gt 0 ]]; do
  case "$1" in
    --session-id) session="$2"; shift 2 ;;
    --resume) session="$2"; resume=1; shift 2 ;;
    -p|--print) shift ;;
    --model) model="$2"; shift 2 ;;
    --permission-mode) mode="$2"; shift 2 ;;
    --output-format|--append-system-prompt|--json-schema|--max-budget-usd|--disallowedTools) shift 2 ;;
    *) shift ;;
  esac
done
[[ "$mode" == plan ]] || { echo "fake-claude-plan: expected --permission-mode plan" >&2; exit 2; }
prompt="$(cat)" # the runner sends the prompt on stdin
fake="${FAKE_PLAN_MODE:-}"
echo "$fake $resume $session" >> "${FAKE_PLAN_LOG:-/dev/null}"

if [[ "$fake" == *resume-fails* && $resume -eq 1 && "$prompt" != *"rejected by the platform"* ]]; then
  echo "No conversation found with session ID: $session" >&2
  exit 1
fi
if [[ "$fake" == *resume-empty* && $resume -eq 1 && "$prompt" != *"rejected by the platform"* ]]; then
  printf '{"type":"result","subtype":"error_during_execution","is_error":true,"session_id":"%s","result":"nothing loaded"}\n' "$session"
  exit 0
fi
[[ "$fake" == *fail-repair* && "$prompt" == *"rejected by the platform"* ]] && { echo "repair failed" >&2; exit 1; }
[[ "$fake" == slow ]] && sleep 30
[[ "$fake" == write ]] && echo "oops" > written-by-planner.txt

emit() { printf '%s\n' "$1"; }
emit "{\"type\":\"system\",\"subtype\":\"init\",\"session_id\":\"$session\",\"model\":\"$model\",\"permissionMode\":\"plan\"}"
emit '{"type":"assistant","parent_tool_use_id":null,"message":{"model":"'"$model"'","content":[{"type":"tool_use","id":"toolu_agent1","name":"Agent","input":{"subagent_type":"Explore","description":"Map the repo","prompt":"List the files","run_in_background":true}}]}}'
emit '{"type":"user","parent_tool_use_id":null,"message":{"content":[{"type":"tool_result","tool_use_id":"toolu_agent1","content":"Async agent launched"}]},"tool_use_result":{"isAsync":true,"status":"async_launched","agentId":"a1","resolvedModel":"claude-haiku-5-5"}}'
emit '{"type":"system","subtype":"task_started","tool_use_id":"toolu_agent1","subagent_type":"Explore","is_backgrounded":true}'
emit '{"type":"assistant","parent_tool_use_id":"toolu_agent1","message":{"model":"claude-haiku-5-5","content":[{"type":"tool_use","id":"toolu_r1","name":"Read","input":{"file_path":"sum.go"}},{"type":"tool_use","id":"toolu_b1","name":"Bash","input":{"command":"git ls-files"}}]}}'
emit '{"type":"system","subtype":"task_progress","tool_use_id":"toolu_agent1","usage":{"total_tokens":1234,"tool_uses":2}}'

# assessment U C CO V: the scores of a unit; the server assigns its model.
assessment() {
  local f='{"points":%d,"reason":"r"}'
  printf '{"outcome":"done","acceptance_criteria":["tests pass"],"in_scope":[],"out_of_scope":[],"entry_points":[],"fixed_decisions":[],"open_questions":[],"scores":{"uncertainty":'"$f"',"coupling":'"$f"',"coordination":'"$f"',"verification":'"$f"'},"risk":{"level":"R1","reason":"local code","environment":"repo","permissions":"none","data_class":"none","reversibility":"revert","impact_scope":"demo"},"exception_request":null}' "$@"
}
sub_assessment=$(assessment 0 0 0 0)
cli_assessment=$(assessment 1 1 0 1)

if [[ "$fake" == invalid-always || "$fake" == fail-repair || ( "$fake" == *invalid-once* && "$prompt" != *"rejected by the platform"* ) ]]; then
  output=null
elif [[ "$prompt" == *"Answers to your questions"* || "$prompt" == *"Decisions of the user"* ]]; then
  output='{"status":"plan_ready","summary":"Final plan","plan_markdown":"# Plan\n\n1. Add Sub.\n2. Add the CLI.","questions":[],"assumptions":["int only"],"proposed_title":"Sub y CLI","proposed_branch":"sub_y_cli","units":[{"id":"sub","title":"Add Sub","goal":"Sub(a, b int) int in package demo","scope_md":"sum.go, sub_test.go","assessment":'"$sub_assessment"'},{"id":"calc_cli","title":"Add the calc CLI","goal":"cmd/calc prints Sum and Sub","scope_md":"cmd/calc/main.go","assessment":'"$cli_assessment"'}],"split_suggestions":[]}'
else
  output='{"status":"needs_answers","summary":"Draft plan","plan_markdown":"# Draft\n\n1. Add Sub.","questions":[{"id":"cli-input","text":"How does the CLI read numbers?","why":"Changes the parser","options":[{"id":"args","label":"Positional args","description":""},{"id":"flags","label":"Flags","description":""}],"recommended":"args","allow_free_text":true,"multi_select":false,"blocking":true}],"assumptions":[],"proposed_title":"","proposed_branch":"sub_cli","units":[{"id":"sub","title":"Add Sub","goal":"Sub in package demo","scope_md":"sum.go","assessment":'"$sub_assessment"'}],"split_suggestions":[{"title":"Web UI","body_md":"A web page for the calculator","reason":"unrelated to the CLI"}]}'
fi
emit '{"type":"assistant","parent_tool_use_id":null,"message":{"model":"'"$model"'","content":[{"type":"tool_use","id":"toolu_so","name":"StructuredOutput","input":{}}]}}'
emit "{\"type\":\"result\",\"subtype\":\"success\",\"is_error\":false,\"num_turns\":3,\"total_cost_usd\":0.25,\"duration_ms\":1000,\"session_id\":\"$session\",\"usage\":{\"output_tokens\":100},\"modelUsage\":{\"$model\":{\"costUSD\":0.2},\"claude-haiku-5-5\":{\"costUSD\":0.05}},\"structured_output\":$output}"
emit '{"type":"system","subtype":"task_notification","tool_use_id":"toolu_agent1","status":"completed","summary":"Only go.mod and sum.go"}'
emit "{\"type\":\"result\",\"subtype\":\"success\",\"is_error\":false,\"num_turns\":4,\"total_cost_usd\":0.3,\"duration_ms\":1500,\"session_id\":\"$session\",\"usage\":{\"output_tokens\":120},\"modelUsage\":{\"$model\":{\"costUSD\":0.25},\"claude-haiku-5-5\":{\"costUSD\":0.05}},\"structured_output\":$output}"
