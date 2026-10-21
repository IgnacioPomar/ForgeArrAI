#!/usr/bin/env bash
# Fake `codex exec --json` for tests: reads the review input on stdin and
# writes two findings to the -o file. FAKE_CODEX_MODE=invalid writes a final
# message that does not match the schema.
set -euo pipefail
out="" model="" arg=""
while [[ $# -gt 0 ]]; do
  case "$1" in
    -o|--output-last-message) out="$2"; shift 2 ;;
    -m|--model) model="$2"; shift 2 ;;
    --output-schema|--sandbox|-s|-C|--cd) shift 2 ;;
    *) arg="$1"; shift ;;
  esac
done
input="$(cat)"
if [[ "${FAKE_CODEX_MODE:-}" == fail-repair && "$input" == *"rejected by the platform"* ]]; then echo "fake-codex: repair failed" >&2; exit 1; fi
if [[ "$arg" == *"last message of the conversation"* ]]; then
  mode="${FAKE_CODEX_MODE:-}"
  if [[ -n "${FAKE_CODEX_LOG:-}" ]]; then
    echo "elaborate model=$model" >> "$FAKE_CODEX_LOG"
    printf %s "$input" > "$FAKE_CODEX_LOG.$(wc -l < "$FAKE_CODEX_LOG")"
  fi
  [[ "$mode" == slow ]] && sleep 30
  [[ "$mode" == write ]] && echo oops > written-by-elaborator.txt
  echo '{"type":"thread.started","thread_id":"thread-elab"}'
  echo '{"type":"turn.completed","usage":{"input_tokens":10,"cached_input_tokens":0,"output_tokens":5}}'
  if [[ "$mode" == invalid || ( ( "$mode" == invalid-once || "$mode" == fail-repair ) && "$input" != *"rejected by the platform"* ) ]]; then
    echo 'not json' > "$out"
  else
    draft=null
    [[ "$input" == *REDACTA* ]] && draft='"# Sub"'
    cat > "$out" <<JSON
{"reply_md":"codex turn model=$model","references":[],"verification":{"status":"not_possible","note":"no sandbox"},"classification":{"confirmed":[],"suggestions":[],"open_questions":[]},"draft_md":$draft}
JSON
  fi
  exit 0
fi
[[ "$input" == *"# Plan to review"* ]] || { echo "fake-codex: no plan on stdin" >&2; exit 2; }
echo '{"type":"thread.started","thread_id":"thread-fake"}'
echo '{"type":"turn.started"}'
echo '{"type":"item.started","item":{"type":"command_execution","command":"cat sum.go"}}'
echo '{"type":"item.completed","item":{"type":"command_execution","command":"cat sum.go","exit_code":0}}'
if [[ "${FAKE_CODEX_MODE:-}" == invalid || ( ( "${FAKE_CODEX_MODE:-}" == invalid-once || "${FAKE_CODEX_MODE:-}" == fail-repair ) && "$input" != *"rejected by the platform"* ) ]]; then
  echo 'not json' > "$out"
else
  cat > "$out" <<'JSON'
{"summary":"Two gaps","findings":[{"id":"F1","severity":"major","plan_section":"Plan","title":"No tests for the CLI","detail":"The plan does not test the CLI.","suggestion":"Add a test."},{"id":"F2","severity":"minor","plan_section":"Plan","title":"Overflow","detail":"int overflow not handled.","suggestion":"Document it."}]}
JSON
fi
echo '{"type":"item.completed","item":{"type":"agent_message","text":"done"}}'
echo '{"type":"turn.completed","usage":{"input_tokens":100,"cached_input_tokens":0,"output_tokens":20}}'
