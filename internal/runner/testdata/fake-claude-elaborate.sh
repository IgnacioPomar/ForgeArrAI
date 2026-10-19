#!/usr/bin/env bash
# Fake Claude Code CLI for elaboration turns, for tests. It answers with the
# structured output of the elaboration schema.
#   reply_md names how the turn ran: "turn resume=<0|1> model=<model>"; a
#   prompt that mentions "REDACTA" also returns a draft.
# FAKE_ELAB_MODE:
#   resume-fails  --resume exits with an error before loading the session
#   invalid-once  the first output lacks structured output; the repair is valid
#   invalid-kind  a reference of an unknown kind, also in the repair
#   write         modifies the checkout (read-only violation)
#   slow          sleeps 30s before answering (for cancellation)
# FAKE_ELAB_LOG, if set, gets one line per invocation: mode resume session model
set -euo pipefail

session="" resume=0 model="" mode="" system=""
while [[ $# -gt 0 ]]; do
  case "$1" in
    --session-id) session="$2"; shift 2 ;;
    --resume) session="$2"; resume=1; shift 2 ;;
    -p|--print) shift ;;
    --model) model="$2"; shift 2 ;;
    --permission-mode) mode="$2"; shift 2 ;;
    --append-system-prompt) system="$2"; shift 2 ;;
    --output-format|--json-schema|--max-budget-usd|--disallowedTools) shift 2 ;;
    *) shift ;;
  esac
done
[[ "$mode" == plan ]] || { echo "fake-claude-elaborate: expected --permission-mode plan" >&2; exit 2; }
prompt="$(cat)" # the runner sends the prompt on stdin
fake="${FAKE_ELAB_MODE:-}"
echo "$fake $resume $session $model" >> "${FAKE_ELAB_LOG:-/dev/null}"

if [[ "$fake" == resume-fails && $resume -eq 1 ]]; then
  echo "No conversation found with session ID: $session" >&2
  exit 1
fi
[[ "$fake" == slow ]] && sleep 30
[[ "$fake" == write ]] && echo "oops" > written-by-elaborator.txt

emit() { printf '%s\n' "$1"; }
emit "{\"type\":\"system\",\"subtype\":\"init\",\"session_id\":\"$session\",\"model\":\"$model\",\"permissionMode\":\"plan\"}"
emit '{"type":"assistant","parent_tool_use_id":null,"message":{"model":"'"$model"'","content":[{"type":"tool_use","id":"toolu_r0","name":"Read","input":{"file_path":"sum.go"}}]}}'

draft=null
[[ "$prompt" == *REDACTA* ]] && draft='"# Sub\n\nAdd Sub(a, b int) int to package demo."'
kind=code
[[ "$fake" == invalid-kind ]] && kind=video
output='{"reply_md":"turn resume='"$resume"' model='"$model"'","references":[{"kind":"'"$kind"'","path":"sum.go","lines":"1-3","note":"Sum lives here"}],"verification":{"status":"verified","note":"read sum.go"},"classification":{"confirmed":["Sum exists"],"suggestions":[],"open_questions":["Which package?"]},"draft_md":'"$draft"'}'
if [[ "$fake" == invalid-once && "$prompt" != *"rejected by the platform"* ]]; then
  output=null
fi
emit '{"type":"assistant","parent_tool_use_id":null,"message":{"model":"'"$model"'","content":[{"type":"tool_use","id":"toolu_so","name":"StructuredOutput","input":{}}]}}'
emit "{\"type\":\"result\",\"subtype\":\"success\",\"is_error\":false,\"num_turns\":2,\"total_cost_usd\":0.1,\"duration_ms\":800,\"session_id\":\"$session\",\"usage\":{\"output_tokens\":50},\"modelUsage\":{\"claude-haiku-5-5\":{\"costUSD\":0.01},\"$model\":{\"costUSD\":0.09}},\"structured_output\":$output}"
