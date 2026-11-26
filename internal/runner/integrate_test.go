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
func deliver(t *testing.T, r runnerRepo, execution string, files ...string) (dir, head string) {
	t.Helper()
	dir, err := ensureWorktree(context.Background(), r.workdir, r.clone, execution, r.ws(execution))
	require.NoError(t, err)
	for _, f := range files {
		head = commitFile(t, dir, f, "from "+execution+"\n")
	}
	return dir, head
}

func integrate(t *testing.T, r runnerRepo, execution, commit string) contracts.IntegrateOutput {
	t.Helper()
	w := &Worker{cfg: Config{Workdir: r.workdir, RepoRoot: r.clone}, hub: NewHub()}
	out, err := w.runIntegrate(context.Background(), &contracts.RunnerAction{
		Kind: contracts.KindIntegrate, ExecutionID: execution, StepID: "integrate", Workspace: r.ws(execution),
		Integrate: &contracts.IntegrateSpec{TargetBranch: "main", Commit: commit},
	}, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	assert.Equal(t, contracts.OutcomeIntegrated, out.Outcome)
	assert.NoDirExists(t, filepath.Join(r.workdir, "executions", execution, "worktree"), "the task worktree is removed")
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
		ExecutionID: "T-1", Workspace: r.ws("T-1"),
		Integrate: &contracts.IntegrateSpec{TargetBranch: "main", Commit: "0123456789abcdef"},
	}, slog.New(slog.DiscardHandler))
	var dErr *deliveryError
	require.ErrorAs(t, err, &dErr)
	assert.Equal(t, "workspace", dErr.kind)
}

func runPhase(t *testing.T, r runnerRepo, execution string, spec contracts.IntegrateSpec) (contracts.IntegrateOutput, error) {
	t.Helper()
	spec.TargetBranch = "main"
	w := &Worker{cfg: Config{Workdir: r.workdir, RepoRoot: r.clone}, hub: NewHub()}
	return w.runIntegrate(context.Background(), &contracts.RunnerAction{
		Kind: contracts.KindIntegrate, ExecutionID: execution, StepID: "integrate", Workspace: r.ws(execution), Integrate: &spec,
	}, slog.New(slog.DiscardHandler))
}

func prepare(t *testing.T, r runnerRepo, execution, commit string) contracts.IntegrateOutput {
	t.Helper()
	out, err := runPhase(t, r, execution, contracts.IntegrateSpec{Phase: contracts.IntegratePrepare, Commit: commit})
	require.NoError(t, err)
	return out
}

func advance(t *testing.T, r runnerRepo, execution string, prepared contracts.IntegrateOutput) contracts.IntegrateOutput {
	t.Helper()
	out, err := runPhase(t, r, execution, contracts.IntegrateSpec{Phase: contracts.IntegrateAdvance, Commit: prepared.Candidate, Candidate: prepared.Candidate, ExpectedBase: prepared.BaseTip})
	require.NoError(t, err)
	return out
}

func worktreeOf(r runnerRepo, execution string) string {
	return filepath.Join(r.workdir, "executions", execution, "worktree")
}

func TestPrepareRebasesWithoutMovingTheBase(t *testing.T) {
	r := newRunnerRepo(t)
	_, head := deliver(t, r, "T-1", "feature.txt")
	moved := commitFile(t, r.clone, "local.txt", "local work\n")

	out := prepare(t, r, "T-1", head)
	assert.Equal(t, contracts.OutcomePrepared, out.Outcome)
	assert.Equal(t, contracts.IntegrateModeCommit, out.Mode)
	assert.NotEqual(t, head, out.Candidate, "rebased on the moved base")
	assert.Equal(t, out.Candidate, out.Commit)
	assert.Equal(t, moved, out.BaseTip)
	assert.Equal(t, moved, mustGit(t, r.clone, "rev-parse", "main"), "the base does not move")
	assert.NoFileExists(t, filepath.Join(r.clone, "feature.txt"))
	assert.Equal(t, out.Candidate, mustGit(t, r.clone, "rev-parse", "refs/heads/forge/T-1"), "the candidate is the tip of the task branch")
	assert.Equal(t, out.Candidate, mustGit(t, worktreeOf(r, "T-1"), "rev-parse", "HEAD"), "the worktree stays on the candidate, to check it")
	assert.Equal(t, moved, mustGit(t, worktreeOf(r, "T-1"), "rev-parse", "HEAD~1"))
	assert.NotEmpty(t, out.PatchID)
	assert.Equal(t, out.CommitPatchID, out.PatchID, "a clean rebase keeps the patch-id")
}

func TestPrepareOnAnUnmovedBaseKeepsTheCommit(t *testing.T) {
	r := newRunnerRepo(t)
	main := mustGit(t, r.clone, "rev-parse", "main")
	_, head := deliver(t, r, "T-1", "feature.txt")

	out := prepare(t, r, "T-1", head)
	assert.Equal(t, contracts.OutcomePrepared, out.Outcome)
	assert.Equal(t, head, out.Candidate)
	assert.Equal(t, main, out.BaseTip)
	assert.Equal(t, main, mustGit(t, r.clone, "rev-parse", "main"))
}

func TestPreparePatchIDChangesWithTheContext(t *testing.T) {
	r := newRunnerRepo(t)
	lines := "1\n2\n3\n4\n5\n6\n7\n8\n9\n"
	commitFile(t, r.clone, "n.txt", lines)
	mustGit(t, r.clone, "push", "-q", "origin", "main")
	dir, err := ensureWorktree(context.Background(), r.workdir, r.clone, "T-1", r.ws("T-1"))
	require.NoError(t, err)
	head := commitFile(t, dir, "n.txt", "1\n2\n3\n4\nfive\n6\n7\n8\n9\n")
	// A change in the context of the hunk rebases cleanly but changes it.
	commitFile(t, r.clone, "n.txt", "1\ntwo\n3\n4\n5\n6\n7\n8\n9\n")

	out := prepare(t, r, "T-1", head)
	assert.Equal(t, contracts.OutcomePrepared, out.Outcome)
	assert.NotEmpty(t, out.PatchID)
	assert.NotEqual(t, out.CommitPatchID, out.PatchID)
}

func TestPrepareKeepsTheBranchModes(t *testing.T) {
	t.Run("several commits", func(t *testing.T) {
		r := newRunnerRepo(t)
		main := mustGit(t, r.clone, "rev-parse", "main")
		_, head := deliver(t, r, "T-1", "one.txt", "two.txt")

		out := prepare(t, r, "T-1", head)
		assert.Equal(t, contracts.OutcomeIntegrated, out.Outcome)
		assert.Equal(t, contracts.IntegrateModeBranch, out.Mode)
		assert.Equal(t, 2, out.Commits)
		assert.Empty(t, out.Candidate)
		assert.Equal(t, main, mustGit(t, r.clone, "rev-parse", "main"))
		assert.Equal(t, head, mustGit(t, r.clone, "rev-parse", "refs/heads/forge/T-1"))
		assert.NoDirExists(t, worktreeOf(r, "T-1"), "the branch mode is final")
	})
	t.Run("conflict", func(t *testing.T) {
		r := newRunnerRepo(t)
		_, head := deliver(t, r, "T-1", "a.txt")
		moved := commitFile(t, r.clone, "a.txt", "conflicting\n")

		out := prepare(t, r, "T-1", head)
		assert.Equal(t, contracts.IntegrateModeBranch, out.Mode)
		assert.Contains(t, out.Reason, "conflicto")
		assert.Equal(t, moved, mustGit(t, r.clone, "rev-parse", "main"))
		assert.Equal(t, head, mustGit(t, r.clone, "rev-parse", "refs/heads/forge/T-1"))
	})
	t.Run("dirty base", func(t *testing.T) {
		r := newRunnerRepo(t)
		_, head := deliver(t, r, "T-1", "feature.txt")
		require.NoError(t, os.WriteFile(filepath.Join(r.clone, "a.txt"), []byte("uncommitted\n"), 0o644))

		out := prepare(t, r, "T-1", head)
		assert.Equal(t, contracts.IntegrateModeBranch, out.Mode)
		assert.Contains(t, out.Reason, "cambios sin confirmar")
	})
}

func TestAdvanceFastForwardsACleanCheckedOutBase(t *testing.T) {
	r := newRunnerRepo(t)
	_, head := deliver(t, r, "T-1", "feature.txt")
	moved := commitFile(t, r.clone, "local.txt", "local work\n")
	prepared := prepare(t, r, "T-1", head)

	out := advance(t, r, "T-1", prepared)
	assert.Equal(t, contracts.OutcomeIntegrated, out.Outcome)
	assert.Equal(t, contracts.IntegrateModeCommit, out.Mode)
	assert.False(t, out.Moved)
	assert.Equal(t, prepared.Candidate, out.Commit)
	assert.Equal(t, prepared.Candidate, mustGit(t, r.clone, "rev-parse", "main"))
	assert.Equal(t, moved, mustGit(t, r.clone, "rev-parse", "main~1"))
	assert.FileExists(t, filepath.Join(r.clone, "feature.txt"), "the checked out main moved with its files")
	assert.Empty(t, mustGit(t, r.clone, "status", "--porcelain"))
	assert.NoDirExists(t, worktreeOf(r, "T-1"))
	assert.False(t, hasRef(r, "refs/heads/forge/T-1"))
}

func TestAdvanceUpdatesABaseNotCheckedOut(t *testing.T) {
	r := newRunnerRepo(t)
	mustGit(t, r.clone, "checkout", "-q", "-b", "elsewhere")
	_, head := deliver(t, r, "T-1", "feature.txt")
	prepared := prepare(t, r, "T-1", head)

	out := advance(t, r, "T-1", prepared)
	assert.Equal(t, contracts.IntegrateModeCommit, out.Mode)
	assert.Equal(t, head, mustGit(t, r.clone, "rev-parse", "main"))
	assert.Equal(t, "elsewhere", mustGit(t, r.clone, "rev-parse", "--abbrev-ref", "HEAD"))
}

func TestAdvanceLeavesABaseThatMoved(t *testing.T) {
	for name, checkedOut := range map[string]bool{"checked out": true, "not checked out": false} {
		t.Run(name, func(t *testing.T) {
			r := newRunnerRepo(t)
			if !checkedOut {
				mustGit(t, r.clone, "checkout", "-q", "-b", "elsewhere")
			}
			_, head := deliver(t, r, "T-1", "feature.txt")
			prepared := prepare(t, r, "T-1", head)
			// The base moves while the candidate is being checked.
			other := t.TempDir()
			mustGit(t, r.clone, "worktree", "add", "-q", "--detach", other, "main")
			mustGit(t, other, "checkout", "-q", "-B", "tmp")
			moved := commitFile(t, other, "local.txt", "local work\n")
			mustGit(t, r.clone, "update-ref", "refs/heads/main", moved, prepared.BaseTip)
			if checkedOut {
				mustGit(t, r.clone, "reset", "-q", "--hard", "main")
			}

			out := advance(t, r, "T-1", prepared)
			assert.Equal(t, contracts.OutcomeBaseMoved, out.Outcome)
			assert.True(t, out.Moved)
			assert.Equal(t, moved, out.BaseTip)
			assert.Equal(t, prepared.Candidate, out.Candidate)
			assert.Equal(t, moved, mustGit(t, r.clone, "rev-parse", "main"), "the base is not overwritten")
			assert.Equal(t, prepared.Candidate, mustGit(t, r.clone, "rev-parse", "refs/heads/forge/T-1"), "nothing is rebased again")
			assert.DirExists(t, worktreeOf(r, "T-1"), "the candidate is kept to prepare it again")

			again := prepare(t, r, "T-1", prepared.Candidate)
			assert.Equal(t, contracts.OutcomePrepared, again.Outcome)
			assert.Equal(t, moved, again.BaseTip)
			assert.Equal(t, prepared.PatchID, again.PatchID)
		})
	}
}

func TestAdvanceRejectsACandidateOffTheExpectedBase(t *testing.T) {
	r := newRunnerRepo(t)
	main := mustGit(t, r.clone, "rev-parse", "main")
	_, head := deliver(t, r, "T-1", "one.txt", "two.txt")

	_, err := runPhase(t, r, "T-1", contracts.IntegrateSpec{Phase: contracts.IntegrateAdvance, Commit: head, Candidate: head, ExpectedBase: main})
	var dErr *deliveryError
	require.ErrorAs(t, err, &dErr)
	assert.Equal(t, "workspace", dErr.kind)
	assert.Equal(t, main, mustGit(t, r.clone, "rev-parse", "main"), "update-ref would not have checked the fast-forward")
}

func TestIntegrateRejectsAnInvalidPhase(t *testing.T) {
	r := newRunnerRepo(t)
	_, head := deliver(t, r, "T-1", "feature.txt")
	for _, spec := range []contracts.IntegrateSpec{
		{Phase: "squash", Commit: head},
		{Phase: contracts.IntegrateAdvance, Commit: head},
	} {
		_, err := runPhase(t, r, "T-1", spec)
		var dErr *deliveryError
		require.ErrorAs(t, err, &dErr, spec.Phase)
		assert.Equal(t, "unsupported_action", dErr.kind)
	}
}
