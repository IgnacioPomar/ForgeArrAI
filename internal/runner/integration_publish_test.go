package runner

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/pkg/contracts"
)

// publishSpec publishes the candidate prep of the operation op.
func (i readyStory) publishSpec(op string, prep contracts.IntegrationPrepareOutput) contracts.IntegrationPublishSpec {
	return contracts.IntegrationPublishSpec{OperationID: op, StoryID: "I-1", StoryBranch: "forge/idea", StoryTip: prep.StoryTip, Target: i.target,
		TargetTip: prep.TargetTip, CandidateRef: prep.CandidateRef, Candidate: prep.Candidate}
}

func runIntegrationPublishAction(t *testing.T, r runnerRepo, ws *contracts.Workspace, spec contracts.IntegrationPublishSpec) (contracts.IntegrationPublishOutput, error) {
	t.Helper()
	w := &Worker{cfg: Config{Workdir: r.workdir, RepoRoot: r.clone}, hub: NewHub()}
	return w.runIntegrationPublish(context.Background(), &contracts.RunnerAction{Kind: contracts.KindIntegrationPublish, ExecutionID: "T-1",
		StepID: "integration_publish", Workspace: ws, IntegrationPublish: &spec}, slog.New(slog.DiscardHandler))
}

func publishStory(t *testing.T, i readyStory, spec contracts.IntegrationPublishSpec) contracts.IntegrationPublishOutput {
	t.Helper()
	out, err := runIntegrationPublishAction(t, i.r, i.ws(), spec)
	require.NoError(t, err)
	return out
}

func runCancel(t *testing.T, i readyStory, spec contracts.IntegrationCancelSpec) contracts.IntegrationCancelOutput {
	t.Helper()
	w := &Worker{cfg: Config{Workdir: i.r.workdir, RepoRoot: i.r.clone}, hub: NewHub()}
	out, err := w.runIntegrationCancel(context.Background(), &contracts.RunnerAction{Kind: contracts.KindIntegrationCancel, ExecutionID: "T-1",
		StepID: "integration_cancel", Workspace: i.ws(), IntegrationCancel: &spec}, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	return out
}

func (i readyStory) cancelSpec(op, candidate string) contracts.IntegrationCancelSpec {
	return contracts.IntegrationCancelSpec{OperationID: op, StoryID: "I-1", StoryBranch: "forge/idea", Target: i.target,
		CandidateRef: "refs/heads/forge/integrations/" + op, Candidate: candidate}
}

func (r runnerRepo) integrationDir(op string) string {
	return filepath.Join(r.workdir, "executions", "T-1", "integrations", op)
}

// preparedStory prepares the integration of i as IO-1 and requires a candidate.
func preparedStory(t *testing.T, i readyStory) contracts.IntegrationPrepareOutput {
	t.Helper()
	prep := prepareStory(t, i, "IO-1")
	require.Equal(t, contracts.OutcomePrepared, prep.Outcome, prep.Reason+"\n"+prep.Diagnostics)
	return prep
}

// Publishing advances the target to exactly the candidate, the merge commit
// of two parents the gate checked: by fast-forward in the worktree that has
// it checked out (main, in the clone) or atomically when it is checked out
// nowhere. The idea and origin do not move, and the candidate branch and the
// worktrees of the operation are gone. Published again, the target already
// holds the candidate: it is integrated without publishing again.
func TestPublishAdvancesTheTargetToTheCandidate(t *testing.T) {
	for _, target := range []string{"main", "master", "production"} {
		t.Run(target, func(t *testing.T) {
			r := newRunnerRepo(t)
			i := newReadyStory(t, r, target, [2]string{"sub.txt", "sub\n"}, [2]string{"cli.txt", "cli\n"})
			origin := mustGit(t, r.origin, "rev-parse", "main")
			prep := preparedStory(t, i)

			out := publishStory(t, i, i.publishSpec("IO-1", prep))
			require.Equal(t, contracts.OutcomeIntegrated, out.Outcome, out.Reason)
			assert.False(t, out.AlreadyIntegrated)
			assert.Equal(t, prep.Candidate, out.Candidate)
			assert.Equal(t, prep.Candidate, out.TargetTip)
			assert.Equal(t, prep.Candidate, mustGit(t, r.clone, "rev-parse", target), "the target is at exactly the candidate")
			assert.Equal(t, prep.Candidate+" "+i.base+" "+i.tip, mustGit(t, r.clone, "rev-list", "--parents", "-n", "1", target), "a merge of two parents")
			assert.Equal(t, prep.Candidate+"\n"+i.base, mustGit(t, r.clone, "rev-list", "--first-parent", "-n", "2", target))
			assert.Equal(t, i.tip, mustGit(t, r.clone, "rev-parse", "forge/idea"), "the idea does not move")
			assert.Equal(t, i.tip, out.StoryTip)
			assert.Equal(t, origin, mustGit(t, r.origin, "rev-parse", "main"), "nothing is pushed")
			if target == "main" {
				assert.FileExists(t, filepath.Join(r.clone, "sub.txt"), "the worktree of the target follows it")
				assert.Empty(t, mustGit(t, r.clone, "status", "--porcelain"))
			}
			assert.False(t, hasRef(r, "refs/heads/forge/integrations/IO-1"), "the candidate branch is gone")
			assert.Contains(t, out.Cleaned, "refs/heads/forge/integrations/IO-1")
			_, err := git(context.Background(), r.clone, "config", "--get-regexp", "^branch\\.forge/integrations/IO-1\\.")
			assert.Error(t, err, "and its configuration")
			assert.NoDirExists(t, r.integrationDir("IO-1"))
			assert.Empty(t, out.Warnings)

			again := publishStory(t, i, i.publishSpec("IO-1", prep))
			assert.Equal(t, contracts.OutcomeIntegrated, again.Outcome, again.Reason)
			assert.True(t, again.AlreadyIntegrated, "published again, nothing is published twice")
			assert.Equal(t, prep.Candidate, mustGit(t, r.clone, "rev-parse", target))
			assert.Empty(t, again.Cleaned)
		})
	}
}

// A target checked out with uncommitted changes cannot advance: nothing is
// touched and the candidate stays, ready to be published once the worktree
// is clean.
func TestPublishIsBlockedByATargetWithLocalChanges(t *testing.T) {
	r := newRunnerRepo(t)
	i := newReadyStory(t, r, "main", [2]string{"sub.txt", "sub\n"})
	prep := preparedStory(t, i)
	require.NoError(t, os.WriteFile(filepath.Join(r.clone, "a.txt"), []byte("local change\n"), 0o644))

	out := publishStory(t, i, i.publishSpec("IO-1", prep))
	assert.Equal(t, contracts.OutcomeBlocked, out.Outcome)
	assert.Contains(t, out.Reason, "cambios sin confirmar")
	assert.Equal(t, i.base, mustGit(t, r.clone, "rev-parse", "main"), "the target did not move")
	assert.Equal(t, "local change\n", readFile(t, filepath.Join(r.clone, "a.txt")), "the local change is untouched")
	assert.Equal(t, prep.Candidate, mustGit(t, r.clone, "rev-parse", "forge/integrations/IO-1"), "the candidate stays")
	assert.Empty(t, out.Cleaned)

	mustGit(t, r.clone, "checkout", "--", "a.txt")
	out = publishStory(t, i, i.publishSpec("IO-1", prep))
	assert.Equal(t, contracts.OutcomeIntegrated, out.Outcome, out.Reason)
	assert.Equal(t, prep.Candidate, mustGit(t, r.clone, "rev-parse", "main"))
}

// A candidate is only published while it is what the gate checked: when the
// target, the idea or the candidate branch moved, nothing moves (stale) and
// the operation, which ends, leaves nothing behind. A target that moved but
// already contains the idea has nothing left to integrate.
func TestPublishOfACandidateThatNoLongerHolds(t *testing.T) {
	t.Run("target moved", func(t *testing.T) {
		r := newRunnerRepo(t)
		i := newReadyStory(t, r, "main", [2]string{"sub.txt", "sub\n"})
		prep := preparedStory(t, i)
		moved := i.moveTarget(t, [2]string{"other.txt", "other\n"})

		out := publishStory(t, i, i.publishSpec("IO-1", prep))
		assert.Equal(t, contracts.OutcomeStale, out.Outcome)
		assert.Contains(t, out.Reason, "el destino main se movió")
		assert.Equal(t, moved, out.TargetTip)
		assert.Equal(t, moved, mustGit(t, r.clone, "rev-parse", "main"), "the target is untouched")
		assert.False(t, hasRef(r, "refs/heads/forge/integrations/IO-1"), "the stale candidate is removed")
	})
	t.Run("idea moved", func(t *testing.T) {
		r := newRunnerRepo(t)
		i := newReadyStory(t, r, "main", [2]string{"sub.txt", "sub\n"})
		prep := preparedStory(t, i)
		dir := filepath.Join(t.TempDir(), "idea")
		mustGit(t, r.clone, "worktree", "add", "-q", dir, "forge/idea")
		later := commitFile(t, dir, "late.txt", "late\n")
		mustGit(t, r.clone, "worktree", "remove", dir)

		out := publishStory(t, i, i.publishSpec("IO-1", prep))
		assert.Equal(t, contracts.OutcomeStale, out.Outcome)
		assert.Contains(t, out.Reason, "la rama de la historia forge/idea está en "+short(later))
		assert.Equal(t, i.base, mustGit(t, r.clone, "rev-parse", "main"))
		assert.Equal(t, later, mustGit(t, r.clone, "rev-parse", "forge/idea"), "the idea is untouched")
	})
	t.Run("candidate branch moved", func(t *testing.T) {
		r := newRunnerRepo(t)
		i := newReadyStory(t, r, "main", [2]string{"sub.txt", "sub\n"})
		prep := preparedStory(t, i)
		mustGit(t, r.clone, "update-ref", "refs/heads/forge/integrations/IO-1", i.base)

		out := publishStory(t, i, i.publishSpec("IO-1", prep))
		assert.Equal(t, contracts.OutcomeStale, out.Outcome)
		assert.Contains(t, out.Reason, "la rama candidata forge/integrations/IO-1 está en")
		assert.Equal(t, i.base, mustGit(t, r.clone, "rev-parse", "main"))
	})
	t.Run("target already contains the idea", func(t *testing.T) {
		r := newRunnerRepo(t)
		i := newReadyStory(t, r, "main", [2]string{"sub.txt", "sub\n"})
		prep := preparedStory(t, i)
		mustGit(t, r.clone, "merge", "-q", "--ff-only", "forge/idea") // someone merged it by hand

		out := publishStory(t, i, i.publishSpec("IO-1", prep))
		assert.Equal(t, contracts.OutcomeNoChanges, out.Outcome, out.Reason)
		assert.Contains(t, out.Reason, "ya contiene la historia")
		assert.Equal(t, i.tip, mustGit(t, r.clone, "rev-parse", "main"), "the target is untouched")
		assert.False(t, hasRef(r, "refs/heads/forge/integrations/IO-1"))
	})
}

// A crash after the target advanced, before the platform heard of it, is
// completed by publishing again: the target already holds the candidate,
// even once others committed on top of it, and nothing is published twice.
func TestPublishCompletesWhatACrashLeft(t *testing.T) {
	r := newRunnerRepo(t)
	i := newReadyStory(t, r, "master", [2]string{"sub.txt", "sub\n"})
	prep := preparedStory(t, i)
	mustGit(t, r.clone, "update-ref", "refs/heads/master", prep.Candidate, i.base) // the attempt that crashed
	later := i.moveTarget(t, [2]string{"after.txt", "after\n"})

	out := publishStory(t, i, i.publishSpec("IO-1", prep))
	assert.Equal(t, contracts.OutcomeIntegrated, out.Outcome, out.Reason)
	assert.True(t, out.AlreadyIntegrated)
	assert.Equal(t, later, out.TargetTip)
	assert.Equal(t, later, mustGit(t, r.clone, "rev-parse", "master"), "nothing is published again")
	assert.False(t, hasRef(r, "refs/heads/forge/integrations/IO-1"))
}

// Only the merge of the tips the gate checked is published, and an action
// without what it needs is refused.
func TestPublishRefusesWhatWasNotChecked(t *testing.T) {
	r := newRunnerRepo(t)
	i := newReadyStory(t, r, "main", [2]string{"sub.txt", "sub\n"})
	prep := preparedStory(t, i)
	spec := i.publishSpec("IO-1", prep)
	spec.TargetTip = i.tip
	_, err := runIntegrationPublishAction(t, r, i.ws(), spec)
	var dErr *deliveryError
	require.True(t, errors.As(err, &dErr), "%v", err)
	assert.Equal(t, "publish_invalid", dErr.kind)
	assert.Equal(t, i.base, mustGit(t, r.clone, "rev-parse", "main"))

	for _, mutate := range []func(*contracts.IntegrationPublishSpec){
		func(s *contracts.IntegrationPublishSpec) { s.CandidateRef = "refs/heads/main" },
		func(s *contracts.IntegrationPublishSpec) { s.Candidate = "" },
		func(s *contracts.IntegrationPublishSpec) { s.TargetTip = "" },
		func(s *contracts.IntegrationPublishSpec) { s.Target = "HEAD" },
	} {
		spec := i.publishSpec("IO-1", prep)
		mutate(&spec)
		_, err := runIntegrationPublishAction(t, r, i.ws(), spec)
		require.True(t, errors.As(err, &dErr), "%v", err)
		assert.Equal(t, "unsupported_action", dErr.kind)
	}
	assert.Equal(t, i.base, mustGit(t, r.clone, "rev-parse", "main"))
}

// Cancelling removes the candidate branch and the worktrees of the
// operation; the target and the idea are not touched. Repeated, it finds
// nothing to remove.
func TestCancelRemovesTheCandidate(t *testing.T) {
	r := newRunnerRepo(t)
	i := newReadyStory(t, r, "main", [2]string{"sub.txt", "sub\n"})
	prep := preparedStory(t, i)

	out := runCancel(t, i, i.cancelSpec("IO-1", prep.Candidate))
	assert.Equal(t, contracts.OutcomeCancelled, out.Outcome)
	assert.Equal(t, []string{"refs/heads/forge/integrations/IO-1"}, out.Cleaned)
	assert.Empty(t, out.Warnings)
	assert.False(t, hasRef(r, "refs/heads/forge/integrations/IO-1"))
	assert.NoDirExists(t, r.integrationDir("IO-1"))
	assert.Equal(t, i.base, mustGit(t, r.clone, "rev-parse", "main"))
	assert.Equal(t, i.tip, mustGit(t, r.clone, "rev-parse", "forge/idea"))

	again := runCancel(t, i, i.cancelSpec("IO-1", prep.Candidate))
	assert.Empty(t, again.Cleaned)
	assert.Empty(t, again.Warnings)
}

// A merge in conflict being resolved is cancelled too: what its worktree
// held is kept under refs/forge/abandoned/<task>/ and listed before it is
// removed, and so is the candidate branch, which holds nothing of others.
// A candidate branch with commits that are not the operation's is left.
func TestCancelKeepsWhatIsNotTheOperations(t *testing.T) {
	t.Run("merge in conflict", func(t *testing.T) {
		r := newRunnerRepo(t)
		i := newReadyStory(t, r, "main", [2]string{"a.txt", "idea\n"})
		i.moveTarget(t, [2]string{"a.txt", "target\n"})
		prep := prepareStory(t, i, "IO-1")
		require.Equal(t, contracts.OutcomeConflicts, prep.Outcome, prep.Reason)
		require.NoError(t, os.WriteFile(filepath.Join(prep.Worktree, "a.txt"), []byte("half resolved\n"), 0o644))

		out := runCancel(t, i, i.cancelSpec("IO-1", ""))
		assert.Equal(t, []string{prep.Worktree, "refs/heads/forge/integrations/IO-1"}, out.Cleaned)
		require.Len(t, out.Warnings, 1)
		assert.Contains(t, out.Warnings[0], "a.txt")
		assert.Contains(t, out.Warnings[0], "refs/forge/abandoned/T-1/")
		saved := mustGit(t, r.clone, "for-each-ref", "--format=%(objectname)", "refs/forge/abandoned/T-1/")
		require.NotEmpty(t, saved)
		assert.Equal(t, "half resolved", mustGit(t, r.clone, "show", saved+":a.txt"), "the work in the worktree is kept")
		assert.NoDirExists(t, prep.Worktree)
		assert.False(t, hasRef(r, "refs/heads/forge/integrations/IO-1"))
		assert.Equal(t, i.tip, mustGit(t, r.clone, "rev-parse", "forge/idea"))
	})
	t.Run("commits of others on the candidate branch", func(t *testing.T) {
		r := newRunnerRepo(t)
		i := newReadyStory(t, r, "main", [2]string{"sub.txt", "sub\n"})
		prep := preparedStory(t, i)
		dir := filepath.Join(t.TempDir(), "other")
		mustGit(t, r.clone, "worktree", "add", "-q", dir, "forge/integrations/IO-1")
		theirs := commitFile(t, dir, "theirs.txt", "theirs\n")
		mustGit(t, r.clone, "worktree", "remove", dir)

		out := runCancel(t, i, i.cancelSpec("IO-1", prep.Candidate))
		assert.Empty(t, out.Cleaned)
		require.Len(t, out.Warnings, 1)
		assert.Contains(t, out.Warnings[0], "con commits que no son de la operación IO-1")
		assert.Equal(t, theirs, mustGit(t, r.clone, "rev-parse", "forge/integrations/IO-1"), "the branch is left as it is")
	})
	t.Run("candidate unknown to the platform", func(t *testing.T) {
		r := newRunnerRepo(t)
		i := newReadyStory(t, r, "main", [2]string{"sub.txt", "sub\n"})
		prep := preparedStory(t, i)
		// Cancelled before the result of the preparation arrived: the merge
		// commit is recognized by its trailer.
		out := runCancel(t, i, i.cancelSpec("IO-1", ""))
		assert.Equal(t, []string{"refs/heads/forge/integrations/IO-1"}, out.Cleaned)
		assert.False(t, hasRef(r, "refs/heads/forge/integrations/IO-1"))
		assert.Equal(t, "IO-1", mustGit(t, r.clone, "log", "-1", "--format=%(trailers:key=Forge-Operation,valueonly)", prep.Candidate))
		assert.Equal(t, i.base, mustGit(t, r.clone, "rev-parse", "main"))
		assert.Equal(t, i.tip, mustGit(t, r.clone, "rev-parse", "forge/idea"))
	})
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(b)
}

// F3.pause (accept an earlier attempt): a person accepted a resolution whose
// attempt is not the one the candidate branch holds. The publication moves
// the branch to the accepted candidate (compare-and-swap, only from a state
// of the operation: the target tip or another merge of the same tips) and
// publishes it; without the flag, or from anywhere else, nothing moves.
func TestPublishOfAnAcceptedResolutionRepointsTheCandidateBranch(t *testing.T) {
	const ref = "refs/heads/forge/integrations/IO-1"
	accepted := func(i readyStory, prep contracts.IntegrationPrepareOutput) contracts.IntegrationPublishSpec {
		spec := i.publishSpec("IO-1", prep)
		spec.RepointCandidateRef = true
		return spec
	}
	t.Run("the branch stands at the target tip", func(t *testing.T) {
		r := newRunnerRepo(t)
		i := newReadyStory(t, r, "main", [2]string{"sub.txt", "sub\n"})
		prep := preparedStory(t, i)
		mustGit(t, r.clone, "update-ref", ref, prep.TargetTip) // a later attempt started from the target tip

		out := publishStory(t, i, accepted(i, prep))
		assert.Equal(t, contracts.OutcomeIntegrated, out.Outcome, out.Reason)
		assert.Equal(t, prep.Candidate, mustGit(t, r.clone, "rev-parse", "main"))
		assert.NotEmpty(t, out.Warnings)
	})
	t.Run("the branch holds another resolution of the same tips", func(t *testing.T) {
		r := newRunnerRepo(t)
		i := newReadyStory(t, r, "main", [2]string{"sub.txt", "sub\n"})
		prep := preparedStory(t, i)
		other := mustGit(t, r.clone, "commit-tree", prep.CandidateTree, "-p", prep.TargetTip, "-p", prep.StoryTip, "-m", "another attempt")
		require.NotEqual(t, prep.Candidate, other)
		mustGit(t, r.clone, "update-ref", ref, other)

		out := publishStory(t, i, accepted(i, prep))
		assert.Equal(t, contracts.OutcomeIntegrated, out.Outcome, out.Reason)
		assert.Equal(t, prep.Candidate, mustGit(t, r.clone, "rev-parse", "main"))
	})
	t.Run("without the flag the branch must hold the candidate", func(t *testing.T) {
		r := newRunnerRepo(t)
		i := newReadyStory(t, r, "main", [2]string{"sub.txt", "sub\n"})
		prep := preparedStory(t, i)
		mustGit(t, r.clone, "update-ref", ref, prep.TargetTip)

		out := publishStory(t, i, i.publishSpec("IO-1", prep))
		assert.Equal(t, contracts.OutcomeStale, out.Outcome)
		assert.Equal(t, prep.TargetTip, mustGit(t, r.clone, "rev-parse", "main"))
	})
	t.Run("a branch moved to anything else is still stale", func(t *testing.T) {
		r := newRunnerRepo(t)
		i := newReadyStory(t, r, "main", [2]string{"sub.txt", "sub\n"})
		prep := preparedStory(t, i)
		mustGit(t, r.clone, "update-ref", ref, prep.StoryTip) // not a state of the operation

		out := publishStory(t, i, accepted(i, prep))
		assert.Equal(t, contracts.OutcomeStale, out.Outcome)
		assert.Contains(t, out.Reason, "la rama candidata forge/integrations/IO-1 está en")
		assert.Equal(t, prep.TargetTip, mustGit(t, r.clone, "rev-parse", "main"))
	})
}
