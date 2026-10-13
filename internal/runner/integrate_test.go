package runner

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/pkg/contracts"
)

// deliver creates the task worktree of r and commits each file in it.
func deliver(t *testing.T, r runnerRepo, task string, files ...string) (dir, head string) {
	t.Helper()
	dir, err := ensureWorktree(context.Background(), r.workdir, r.clone, task, r.ws(task))
	require.NoError(t, err)
	for _, f := range files {
		head = commitFile(t, dir, f, "from "+task+"\n")
	}
	return dir, head
}

func integrate(t *testing.T, r runnerRepo, task, commit string) contracts.IntegrateOutput {
	t.Helper()
	w := &Worker{cfg: Config{Workdir: r.workdir, RepoRoot: r.clone}, hub: NewHub()}
	out, err := w.runIntegrate(context.Background(), &contracts.RunnerAction{
		Kind: contracts.KindIntegrate, TaskID: task, StepID: "integrate", Workspace: r.ws(task),
		Integrate: &contracts.IntegrateSpec{TargetBranch: "main", Commit: commit},
	}, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	assert.Equal(t, contracts.OutcomeIntegrated, out.Outcome)
	assert.NoDirExists(t, filepath.Join(r.workdir, "tasks", task, "worktree"), "the task worktree is removed")
	return out
}

func hasRef(r runnerRepo, ref string) bool {
	_, err := git(context.Background(), r.clone, "rev-parse", "--verify", "--quiet", ref)
	return err == nil
}

func TestIntegrateFastForwardsASingleCommit(t *testing.T) {
	r := newRunnerRepo(t)
	_, head := deliver(t, r, "T-1", "feature.txt")

	out := integrate(t, r, "T-1", head)
	assert.Equal(t, contracts.IntegrateModeCommit, out.Mode)
	assert.Equal(t, head, out.Commit, "nothing to rebase: the same commit")
	assert.Equal(t, 1, out.Commits)
	assert.Equal(t, head, mustGit(t, r.clone, "rev-parse", "main"))
	assert.FileExists(t, filepath.Join(r.clone, "feature.txt"), "the checked out main moved with its files")
	assert.False(t, hasRef(r, "refs/heads/forge/T-1"), "the task branch is deleted")
	assert.NotEqual(t, head, mustGit(t, r.origin, "rev-parse", "main"), "nothing is pushed")
}

func TestIntegrateRebasesOnAMovedBase(t *testing.T) {
	r := newRunnerRepo(t)
	_, head := deliver(t, r, "T-1", "feature.txt")
	moved := commitFile(t, r.clone, "local.txt", "local work\n")

	out := integrate(t, r, "T-1", head)
	assert.Equal(t, contracts.IntegrateModeCommit, out.Mode)
	assert.NotEqual(t, head, out.Commit)
	assert.Equal(t, out.Commit, mustGit(t, r.clone, "rev-parse", "main"))
	assert.Equal(t, moved, mustGit(t, r.clone, "rev-parse", "main~1"))
	assert.FileExists(t, filepath.Join(r.clone, "feature.txt"))
	assert.False(t, hasRef(r, "refs/heads/forge/T-1"))
}

func TestIntegrateFallsBackToBranchOnConflict(t *testing.T) {
	r := newRunnerRepo(t)
	_, head := deliver(t, r, "T-1", "a.txt")
	moved := commitFile(t, r.clone, "a.txt", "conflicting\n")

	out := integrate(t, r, "T-1", head)
	assert.Equal(t, contracts.IntegrateModeBranch, out.Mode)
	assert.Contains(t, out.Reason, "conflicto")
	assert.Equal(t, head, out.Commit)
	assert.Equal(t, "forge/T-1", out.Branch)
	assert.Equal(t, moved, mustGit(t, r.clone, "rev-parse", "main"), "main is not touched")
	assert.Equal(t, head, mustGit(t, r.clone, "rev-parse", "refs/heads/forge/T-1"), "the branch stays as delivered")
}

func TestIntegrateLeavesSeveralCommitsAsABranch(t *testing.T) {
	r := newRunnerRepo(t)
	main := mustGit(t, r.clone, "rev-parse", "main")
	_, head := deliver(t, r, "T-1", "one.txt", "two.txt")

	out := integrate(t, r, "T-1", head)
	assert.Equal(t, contracts.IntegrateModeBranch, out.Mode)
	assert.Equal(t, 2, out.Commits)
	assert.Empty(t, out.Reason)
	assert.Equal(t, head, out.Commit)
	assert.Equal(t, main, mustGit(t, r.clone, "rev-parse", "main"))
	assert.Equal(t, head, mustGit(t, r.clone, "rev-parse", "refs/heads/forge/T-1"))
}

func TestIntegrateNeverTouchesADirtyBase(t *testing.T) {
	r := newRunnerRepo(t)
	main := mustGit(t, r.clone, "rev-parse", "main")
	_, head := deliver(t, r, "T-1", "feature.txt")
	require.NoError(t, os.WriteFile(filepath.Join(r.clone, "a.txt"), []byte("uncommitted\n"), 0o644))

	out := integrate(t, r, "T-1", head)
	assert.Equal(t, contracts.IntegrateModeBranch, out.Mode)
	assert.Contains(t, out.Reason, "cambios sin confirmar")
	assert.Equal(t, main, mustGit(t, r.clone, "rev-parse", "main"))
	assert.True(t, hasRef(r, "refs/heads/forge/T-1"))
	content, err := os.ReadFile(filepath.Join(r.clone, "a.txt"))
	require.NoError(t, err)
	assert.Equal(t, "uncommitted\n", string(content))
}

func TestIntegrateUpdatesABaseNotCheckedOut(t *testing.T) {
	r := newRunnerRepo(t)
	mustGit(t, r.clone, "checkout", "-q", "-b", "elsewhere")
	// Changes in the tree of another branch do not matter.
	require.NoError(t, os.WriteFile(filepath.Join(r.clone, "a.txt"), []byte("uncommitted\n"), 0o644))
	_, head := deliver(t, r, "T-1", "feature.txt")

	out := integrate(t, r, "T-1", head)
	assert.Equal(t, contracts.IntegrateModeCommit, out.Mode)
	assert.Equal(t, head, mustGit(t, r.clone, "rev-parse", "main"))
	assert.Equal(t, "elsewhere", mustGit(t, r.clone, "rev-parse", "--abbrev-ref", "HEAD"))
	assert.False(t, hasRef(r, "refs/heads/forge/T-1"))
}

func TestIntegrateWithoutCommits(t *testing.T) {
	r := newRunnerRepo(t)
	_, err := ensureWorktree(context.Background(), r.workdir, r.clone, "T-1", r.ws("T-1"))
	require.NoError(t, err)

	out := integrate(t, r, "T-1", "")
	assert.Equal(t, contracts.IntegrateModeBranch, out.Mode)
	assert.Equal(t, 0, out.Commits)
	assert.Equal(t, "sin commits", out.Reason)
}

func TestIntegrateRejectsAnotherCommit(t *testing.T) {
	r := newRunnerRepo(t)
	deliver(t, r, "T-1", "feature.txt")
	w := &Worker{cfg: Config{Workdir: r.workdir, RepoRoot: r.clone}, hub: NewHub()}
	_, err := w.runIntegrate(context.Background(), &contracts.RunnerAction{
		TaskID: "T-1", Workspace: r.ws("T-1"),
		Integrate: &contracts.IntegrateSpec{TargetBranch: "main", Commit: "0123456789abcdef"},
	}, slog.New(slog.DiscardHandler))
	var dErr *deliveryError
	require.ErrorAs(t, err, &dErr)
	assert.Equal(t, "workspace", dErr.kind)
}
