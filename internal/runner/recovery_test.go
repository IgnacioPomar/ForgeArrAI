package runner

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"dor/pkg/contracts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Validation must preserve all three kinds of partial work before invoking
// any CLI. An absent CLI makes accidental invocation observable.
func TestRecoveryPreservesPartialWorkOnIncompatibleBranch(t *testing.T) {
	r := newRunnerRepo(t)
	ctx := context.Background()
	ws := r.ws("T-recovery")
	dir, err := ensureWorktree(ctx, r.workdir, r.clone, "T-recovery", ws)
	require.NoError(t, err)
	base := mustGit(t, dir, "rev-parse", "HEAD")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("staged\n"), 0644))
	mustGit(t, dir, "add", "a.txt")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("unstaged\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "new.txt"), []byte("untracked\n"), 0644))
	before := mustGit(t, dir, "status", "--porcelain")
	mustGit(t, dir, "checkout", "-b", "unexpected")
	w := &Worker{cfg: Config{Workdir: r.workdir, RepoRoot: r.clone, ClaudeBin: "/missing-cli"}}
	_, err = w.runAgent(ctx, &contracts.RunnerAction{ExecutionID: "T-recovery", Workspace: ws, InputGitCommit: base, Agent: &contracts.AgentSpec{Recovery: true, Resume: true}}, nil)
	require.ErrorContains(t, err, "another branch")
	assert.Equal(t, before, mustGit(t, dir, "status", "--porcelain"))
	assert.Equal(t, base, mustGit(t, dir, "rev-parse", "HEAD"))
	assert.Equal(t, "staged", mustGit(t, dir, "show", ":a.txt"))
	raw, e := os.ReadFile(filepath.Join(dir, "a.txt"))
	require.NoError(t, e)
	assert.Equal(t, "unstaged\n", string(raw))
	raw, e = os.ReadFile(filepath.Join(dir, "new.txt"))
	require.NoError(t, e)
	assert.Equal(t, "untracked\n", string(raw))
}
func TestRecoveryRequiresOriginalWorktree(t *testing.T) {
	w := &Worker{cfg: Config{Workdir: t.TempDir()}}
	_, err := w.runAgent(context.Background(), &contracts.RunnerAction{ExecutionID: "missing", Agent: &contracts.AgentSpec{Recovery: true}}, nil)
	require.ErrorContains(t, err, "original worktree")
}
func TestUsageLimitIsNotMissingSession(t *testing.T) {
	msg := "You've hit your session limit · resets 11:40am (UTC)"
	assert.True(t, temporaryUsageLimit(msg))
	assert.False(t, missingAgentSession(msg))
	assert.True(t, missingAgentSession("No conversation found with session ID: abc"))
	assert.False(t, missingAgentSession("network error"))
}

func TestRecoveryUsesPartialWorkAndFallsBackOnlyForMissingSession(t *testing.T) {
	for _, lifecycle := range []string{"legacy", "unit-branch"} {
		t.Run(lifecycle, func(t *testing.T) {
			for _, mode := range []string{"resume", "missing", "limit"} {
				t.Run(mode, func(t *testing.T) {
					r := newRunnerRepo(t)
					ctx := context.Background()
					ws := r.ws("T-recovery")
					var task *contracts.AgentTask
					if lifecycle == "unit-branch" {
						ws = r.taskWS(1, "current")
						task = &contracts.AgentTask{ID: "current", Index: 1, Total: 2, Title: "Current unit", Spec: "finish preserved work"}
					}
					tw, err := prepareExecutionWorkspace(ctx, r.workdir, r.clone, "T-recovery", ws)
					require.NoError(t, err)
					dir := tw.dir
					originalBranch := tw.branch
					storyTip := mustGit(t, r.clone, "rev-parse", ws.Branch)
					targetTip := mustGit(t, r.clone, "rev-parse", "main")
					base := mustGit(t, dir, "rev-parse", "HEAD")
					require.NoError(t, os.WriteFile(filepath.Join(dir, "partial.txt"), []byte("keep staged"), 0644))
					mustGit(t, dir, "add", "partial.txt")
					require.NoError(t, os.WriteFile(filepath.Join(dir, "partial.txt"), []byte("keep unstaged"), 0644))
					require.NoError(t, os.WriteFile(filepath.Join(dir, "new.txt"), []byte("keep untracked"), 0644))
					t.Setenv("RECOVERY_TEST_MODE", mode)
					calls := filepath.Join(t.TempDir(), "calls")
					t.Setenv("RECOVERY_TEST_CALLS", calls)
					cli := filepath.Join(t.TempDir(), "fake-agent")
					require.NoError(t, os.WriteFile(cli, []byte(`#!/bin/sh
printf '%s\n' "$*" >> "$RECOVERY_TEST_CALLS"
cat >> "$RECOVERY_TEST_CALLS" # the prompt arrives on stdin
case "$*" in
  *--resume*)
    if [ "$RECOVERY_TEST_MODE" = missing ]; then
      echo 'No conversation found with session ID: old' >&2
      exit 1
    fi
    if [ "$RECOVERY_TEST_MODE" = limit ]; then
      echo "You've hit your session limit · resets 11:40am (UTC)" >&2
      exit 1
    fi
    ;;
esac
[ "$(git show :partial.txt)" = 'keep staged' ] || exit 2
[ "$(cat partial.txt)" = 'keep unstaged' ] || exit 3
[ "$(cat new.txt)" = 'keep untracked' ] || exit 4
git add partial.txt new.txt
git commit -qm 'finish preserved work'
printf '{"summary":"recovered","commit":"%s"}' "$(git rev-parse HEAD)" > "$FORGE_HANDOFF_PATH"
printf '{"type":"result","subtype":"success","session_id":"recovered","total_cost_usd":0.25,"num_turns":1}\n'
`), 0755))
					w := &Worker{cfg: Config{Workdir: r.workdir, RepoRoot: r.clone, ClaudeBin: cli}, hub: NewHub()}
					sink := &eventSink{}
					out, err := w.runAgent(ctx, &contracts.RunnerAction{ID: "retry", ExecutionID: "T-recovery", Attempt: 1, Workspace: ws, InputGitCommit: base, Agent: &contracts.AgentSpec{Spec: "finish current unit", Task: task, TaskBase: base, SessionID: "old", Recovery: true, Resume: true}}, sink)
					assert.Equal(t, originalBranch, mustGit(t, dir, "symbolic-ref", "--short", "HEAD"))
					assert.Equal(t, targetTip, mustGit(t, r.clone, "rev-parse", "main"))
					if lifecycle == "unit-branch" {
						assert.Equal(t, storyTip, mustGit(t, r.clone, "rev-parse", ws.Branch), "recovery leaves publication to the publication cycle")
						assert.NoDirExists(t, filepath.Join(r.workdir, "executions", "T-recovery", "worktree"))
					}
					log, e := os.ReadFile(calls)
					require.NoError(t, e)
					if mode == "limit" {
						require.ErrorContains(t, err, "provider_usage_limit")
						assert.NotContains(t, string(log), "--session-id")
						assert.Equal(t, base, mustGit(t, dir, "rev-parse", "HEAD"))
						assert.Equal(t, "keep staged", mustGit(t, dir, "show", ":partial.txt"))
						return
					}
					require.NoError(t, err)
					assert.Equal(t, contracts.OutcomeDelivered, out.Outcome)
					assert.Equal(t, "keep unstaged", mustGit(t, dir, "show", "HEAD:partial.txt"))
					assert.Equal(t, "keep untracked", mustGit(t, dir, "show", "HEAD:new.txt"))
					assert.Contains(t, string(log), "RECOVERY of failed execution")
					assert.Contains(t, string(log), "partial.txt")
					if mode == "missing" {
						assert.Contains(t, string(log), "--session-id")
					} else {
						assert.NotContains(t, string(log), "--session-id")
					}
				})
			}
		})
	}
}

// A timed-out invocation may already have committed all the required work.
// Recovery must still validate a fresh handoff and a clean worktree.
func TestRecoveryDeliversPreservedCommit(t *testing.T) {
	for _, lifecycle := range []string{"legacy", "unit-branch"} {
		t.Run(lifecycle, func(t *testing.T) {
			for _, mode := range []string{"valid", "no-progress", "dirty", "bad-handoff", "empty-summary", "missing-handoff", "normal"} {
				t.Run(mode, func(t *testing.T) {
					r := newRunnerRepo(t)
					ctx := context.Background()
					ws := r.ws("T-recovery")
					task := &contracts.AgentTask{ID: "current", Index: 1, Total: 2}
					if lifecycle == "unit-branch" {
						ws = r.taskWS(1, "current")
					}
					tw, err := prepareExecutionWorkspace(ctx, r.workdir, r.clone, "T-recovery", ws)
					require.NoError(t, err)
					base := mustGit(t, tw.dir, "rev-parse", "HEAD")
					if mode != "no-progress" {
						require.NoError(t, os.WriteFile(filepath.Join(tw.dir, "finished.txt"), []byte("finished\n"), 0644))
						mustGit(t, tw.dir, "add", "finished.txt")
						mustGit(t, tw.dir, "commit", "-qm", "preserved implementation")
					}
					head := mustGit(t, tw.dir, "rev-parse", "HEAD")
					t.Setenv("RECOVERY_DELIVERY_MODE", mode)
					cli := filepath.Join(t.TempDir(), "agent")
					require.NoError(t, os.WriteFile(cli, []byte(`#!/bin/sh
case "$RECOVERY_DELIVERY_MODE" in
 dirty) echo dirty > untracked.txt ;;
esac
if [ "$RECOVERY_DELIVERY_MODE" != missing-handoff ]; then
 commit=$(git rev-parse HEAD)
 [ "$RECOVERY_DELIVERY_MODE" != bad-handoff ] || commit=invalid
 summary="verified preserved work"
 [ "$RECOVERY_DELIVERY_MODE" != empty-summary ] || summary="  "
 printf '{"summary":"%s","commit":"%s"}' "$summary" "$commit" > "$FORGE_HANDOFF_PATH"
fi
printf '{"type":"result","subtype":"success","session_id":"recovered","num_turns":1}\n'
`), 0755))
					w := &Worker{cfg: Config{Workdir: r.workdir, RepoRoot: r.clone, ClaudeBin: cli}, hub: NewHub()}
					spec := &contracts.AgentSpec{Task: task, TaskBase: base, SessionID: "old", Recovery: mode != "normal", Resume: true}
					sink := &eventSink{}
					out, err := w.runAgent(ctx, &contracts.RunnerAction{ID: "retry", ExecutionID: "T-recovery", Attempt: 1, Workspace: ws, InputGitCommit: base, Agent: spec}, sink)
					require.NotEmpty(t, sink.pending)
					last := sink.pending[len(sink.pending)-1]
					assert.Equal(t, "runner", last.Stream)
					var event map[string]any
					require.NoError(t, json.Unmarshal([]byte(last.Line), &event))
					if mode == "valid" {
						assert.Equal(t, "accepted", event["delivery_status"])
						assert.Equal(t, head, event["commit"])
						require.NoError(t, err)
						assert.Equal(t, contracts.OutcomeDelivered, out.Outcome)
						assert.Equal(t, head, out.Commit)
						assert.Equal(t, base, out.TaskBase)
					} else {
						want := map[string]string{"no-progress": "did not create a new commit", "normal": "did not create a new commit", "dirty": "uncommitted changes", "bad-handoff": "handoff needs a summary and commit", "empty-summary": "handoff needs a summary and commit", "missing-handoff": "handoff not written"}
						require.ErrorContains(t, err, want[mode])
						assert.Equal(t, "rejected", event["delivery_status"])
						assert.Equal(t, "agent_delivery_invalid", event["error_kind"])
						assert.Contains(t, event["msg"], want[mode])
					}
					assert.Equal(t, head, mustGit(t, tw.dir, "rev-parse", "HEAD"))
				})
			}
		})
	}
}
