package runner

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/pkg/contracts"
)

// runToolIn runs command as the tool step "fmt" of task in the worktree of r.
func runToolIn(t *testing.T, r runnerRepo, execution, target string, commit bool, command ...string) contracts.ToolOutput {
	t.Helper()
	w := &Worker{cfg: Config{Workdir: r.workdir, RepoRoot: r.clone}, hub: NewHub()}
	sink := &eventSink{wake: make(chan struct{}, 1)}
	return w.runTool(context.Background(), &contracts.RunnerAction{
		ID: "W-" + execution, Attempt: 1, Kind: "tool", ExecutionID: execution, StepID: "fmt", Workspace: r.ws(execution),
		Tool: &contracts.ToolSpec{Command: command, Evaluator: contracts.EvaluatorExitCode, TargetCommit: target, Commit: commit},
	}, sink)
}

// A tool that modifies the tree and commits reports the commit it created; one
// that changes nothing reports none.
func TestToolCommitsWhatItChanged(t *testing.T) {
	r := newRunnerRepo(t)
	dir, head := deliver(t, r, "T-1", "one.txt")

	out := runToolIn(t, r, "T-1", head, true, "sh", "-c", "echo formatted >> one.txt; echo new > created.txt")
	require.Equal(t, contracts.OutcomeTestsPassed, out.Outcome, out.Diagnostic)
	assert.Equal(t, head, out.TargetCommit)
	assert.Equal(t, mustGit(t, dir, "rev-parse", head+"^{tree}"), out.TargetTree, "it reports the tree it tested")
	assert.NotEmpty(t, out.Commit)
	assert.Equal(t, mustGit(t, dir, "rev-parse", "HEAD"), out.Commit)
	assert.Equal(t, head, mustGit(t, dir, "rev-parse", "HEAD~1"))
	assert.Equal(t, "chore(fmt): sh -c echo formatted >> one.txt; echo new > created.txt", mustGit(t, dir, "log", "-1", "--format=%s"))
	assert.Equal(t, "created.txt\none.txt", mustGit(t, dir, "diff", "--name-only", head, "HEAD"))
	assert.Empty(t, mustGit(t, dir, "status", "--porcelain"))

	again := runToolIn(t, r, "T-1", out.Commit, true, "true")
	assert.Equal(t, contracts.OutcomeTestsPassed, again.Outcome)
	assert.Empty(t, again.Commit, "nothing changed, nothing to commit")
}

// A tool that does not commit leaves its changes alone (the next step finds the
// tree dirty, as before), and one that is asked to commit but fails leaves the
// tree as it found it.
func TestFailingToolThatCommitsLeavesTheTreeClean(t *testing.T) {
	r := newRunnerRepo(t)
	dir, head := deliver(t, r, "T-2", "one.txt")

	out := runToolIn(t, r, "T-2", head, true, "sh", "-c", "echo broken >> one.txt; echo junk > junk.txt; exit 3")
	assert.Equal(t, contracts.OutcomeTestsFailed, out.Outcome)
	assert.Equal(t, 3, out.ExitCode)
	assert.Empty(t, out.Commit)
	assert.Equal(t, head, mustGit(t, dir, "rev-parse", "HEAD"))
	assert.Empty(t, mustGit(t, dir, "status", "--porcelain"), "the changes of the failed tool are discarded")

	out = runToolIn(t, r, "T-2", head, false, "sh", "-c", "echo kept >> one.txt")
	assert.Equal(t, contracts.OutcomeTestsPassed, out.Outcome)
	assert.Empty(t, out.Commit)
	assert.NotEmpty(t, mustGit(t, dir, "status", "--porcelain"))
}

// In the unit stage what the tool commits joins the commit of the unit.
func TestToolCommitIsSquashedIntoTheTask(t *testing.T) {
	r := newRunnerRepo(t)
	dir, _ := deliver(t, r, "T-3")
	base := mustGit(t, dir, "rev-parse", "HEAD")
	task := commitFile(t, dir, "unit.txt", "u\n")

	w := &Worker{cfg: Config{Workdir: r.workdir, RepoRoot: r.clone}, hub: NewHub()}
	out := w.runTool(context.Background(), &contracts.RunnerAction{
		ID: "W-3", Attempt: 1, Kind: "tool", ExecutionID: "T-3", StepID: "fmt", Workspace: r.ws("T-3"),
		Tool: &contracts.ToolSpec{Command: []string{"sh", "-c", "echo x >> unit.txt"}, Evaluator: contracts.EvaluatorExitCode, TargetCommit: task, Commit: true, TaskBase: base},
	}, &eventSink{wake: make(chan struct{}, 1)})
	require.Equal(t, contracts.OutcomeTestsPassed, out.Outcome, out.Diagnostic)
	assert.Equal(t, mustGit(t, dir, "rev-parse", "HEAD"), out.Commit)
	assert.NotEqual(t, task, out.Commit)
	assert.Equal(t, base, mustGit(t, dir, "rev-parse", "HEAD~1"), "still one commit on top of the base")
	assert.Equal(t, "change unit.txt", mustGit(t, dir, "log", "-1", "--format=%s"))
}

// A modifying tool that fails leaving changes: the runner saves the state
// under refs/forge/abandoned, takes the tree back to the target and says so.
func TestFailingModifierReportsAndSavesWhatItLeft(t *testing.T) {
	r := newRunnerRepo(t)
	dir, head := deliver(t, r, "T-3", "one.txt")

	out := runToolIn(t, r, "T-3", head, true, "sh", "-c", "echo broken >> one.txt; echo junk > junk.txt; exit 3")
	assert.True(t, out.TreeChanged)
	assert.True(t, out.Discarded)
	assert.Equal(t, head, mustGit(t, dir, "rev-parse", "HEAD"))
	assert.Empty(t, mustGit(t, dir, "status", "--porcelain"))
	refs := mustGit(t, dir, "for-each-ref", "--format=%(refname)", "refs/forge/abandoned/T-3/")
	require.NotEmpty(t, refs)
	saved := mustGit(t, dir, "rev-parse", refs)
	assert.Contains(t, mustGit(t, dir, "show", saved+":junk.txt"), "junk")

	// A failure that changed nothing reports no change.
	out = runToolIn(t, r, "T-3", head, true, "sh", "-c", "exit 3")
	assert.False(t, out.TreeChanged)
	assert.False(t, out.Discarded)
}
