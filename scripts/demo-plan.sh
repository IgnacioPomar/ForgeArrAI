#!/usr/bin/env bash
# Starts the "idea → plan → review" phase locally: PostgreSQL-backed server
# with the web UI, and a runner with Claude Code (planner) and Codex
# (reviewer). Open http://localhost:$PORT and write an idea; a demo
# repository is created at /tmp/forge-demo to plan against.
#
# Environment:
#   DATABASE_URL  PostgreSQL (the devcontainer sets it); SCHEMA isolates the demo
#   SCHEMA        schema to use (default: public)
#   PORT          server port (default: 8080)
#   WORKDIR       runner workdir (default: /tmp/forge-runner)
#   CLAUDE_BIN, CODEX_BIN   override the CLIs (default: PATH, then VS Code extensions)
#   CODEX_ARGS    sandbox options for codex (default: --sandbox read-only)
#   API_TOKEN     if set, the UI asks for it
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
port="${PORT:-8080}"
workdir="${WORKDIR:-/tmp/forge-runner}"
logs="$workdir/demo-logs"
db="${DATABASE_URL:?DATABASE_URL is required}"
if [[ -n "${SCHEMA:-}" ]]; then
  psql "$db" -qc "CREATE SCHEMA IF NOT EXISTS ${SCHEMA}"
  sep='?'; [[ "$db" == *\?* ]] && sep='&'
  db="${db}${sep}search_path=${SCHEMA}"
fi

cd "$root"
mkdir -p bin "$logs"
go build -o bin/server ./cmd/server
go build -o bin/runner ./cmd/runner
(cd web && { [[ -d node_modules/vue ]] || npm install --no-audit --no-fund; } && npm run build >/dev/null)
repo="$(scripts/demo-repo.sh /tmp/forge-demo)"

runner_args=(--server "http://localhost:$port" --id runner-local --workdir "$workdir")
[[ -n "${CLAUDE_BIN:-}" ]] && runner_args+=(--claude-bin "$CLAUDE_BIN")
[[ -n "${CODEX_BIN:-}" ]] && runner_args+=(--codex-bin "$CODEX_BIN")
runner_args+=(--codex-args "${CODEX_ARGS:---sandbox read-only}")

FORGE_API_TOKEN="${API_TOKEN:-}" bin/server --listen ":$port" --database-url "$db" --web-dir web/dist >"$logs/server.log" 2>&1 &
server_pid=$!
trap 'kill $runner_pid $server_pid 2>/dev/null; wait 2>/dev/null' EXIT
for _ in $(seq 100); do curl -sf "http://localhost:$port/healthz" >/dev/null && break; sleep 0.1; done
bin/runner worker "${runner_args[@]}" >"$logs/worker.log" 2>&1 &
runner_pid=$!

echo "UI:        http://localhost:$port"
echo "demo repo: $repo (use it as repository path, branch main)"
echo "logs:      $logs  ·  terminal viewer: bin/runner watch --workdir $workdir"
echo "Ctrl+C to stop"
wait
