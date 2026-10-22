#!/usr/bin/env bash
# Runs the server -> runner -> agent -> tests circuit against a demo repo.
# Watch it from another terminal with:  bin/runner watch --workdir "$WORKDIR"
#
# Environment:
#   CLAUDE_BIN   Claude Code executable (default: claude in PATH, then the
#                binary bundled with the VS Code extension)
#   WORKDIR      runner workdir (default: /tmp/forge-runner)
#   PORT         server port (default: $SERVER_API_PORT, then 8080)
#   SCENARIO     simple (default) or correction: the platform runs an extra
#                acceptance test kept outside the repo, forcing a correction
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
workdir="${WORKDIR:-/tmp/forge-runner}"
port="${SERVER_API_PORT:-${PORT:-8080}}"
logs="$workdir/demo-logs"
scenario="${SCENARIO:-simple}"
test_command='["go","test","-json","-count=1","./..."]'
if [[ "$scenario" == "correction" ]]; then
  test_command='["/tmp/forge-demo-platform/run-tests.sh"]'
fi

claude_bin="${CLAUDE_BIN:-$(command -v claude || true)}"
if [[ -z "$claude_bin" ]]; then
  claude_bin="$(ls -d "$HOME"/.vscode-server/extensions/anthropic.claude-code-*/resources/native-binary/claude 2>/dev/null | tail -1 || true)"
fi
[[ -x "$claude_bin" ]] || { echo "Claude Code not found; set CLAUDE_BIN" >&2; exit 1; }

cd "$root"
mkdir -p bin "$logs"
go build -o bin/server ./cmd/server
go build -o bin/runner ./cmd/runner
repo="$(scripts/demo-repo.sh /tmp/forge-demo "$scenario")"
rm -rf "$workdir/tasks"

bin/server --listen ":$port" >"$logs/server.log" 2>&1 &
server_pid=$!
bin/runner worker --server "http://localhost:$port" --id runner-local --workdir "$workdir" --require-project=false --claude-bin "$claude_bin" >"$logs/worker.log" 2>&1 &
worker_pid=$!
trap 'kill $worker_pid 2>/dev/null; wait $worker_pid 2>/dev/null; kill $server_pid 2>/dev/null' EXIT

for _ in $(seq 50); do curl -sf "http://localhost:$port/healthz" >/dev/null && break; sleep 0.1; done

spec='Implement Reverse in textutil.go so that it reverses the characters (Unicode code points) of a string. Keep the tests unchanged.'
task=$(curl -sf -X POST "http://localhost:$port/api/v1/executions" -H 'Content-Type: application/json' -d "$(cat <<JSON
{"repo_path":"$repo","spec":"$spec","test_command":$test_command,"evaluator":"go-test-json","max_corrections":3,"timeout_seconds":300}
JSON
)")
id=$(sed -E 's/.*"id":"([^"]+)".*/\1/' <<<"$task")
echo "task $id created — watch it with: bin/runner watch --workdir $workdir"
echo "logs: $logs"

while :; do
  view=$(curl -sf "http://localhost:$port/api/v1/executions/$id")
  status=$(sed -E 's/^\{"id":"[^"]+","status":"([^"]+)".*/\1/' <<<"$view")
  case "$status" in
    IMPLEMENTING|TESTING|CORRECTING) sleep 2 ;;
    *) break ;;
  esac
done
echo "final status: $status"
if command -v jq >/dev/null; then jq . <<<"$view"; else echo "$view"; fi
echo "worktree: $workdir/tasks/$id/worktree"
