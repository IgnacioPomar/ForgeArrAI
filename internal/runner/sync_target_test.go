package runner

import (
	"context"
	"log/slog"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/pkg/contracts"
)

func (i readyStory) syncSpec(op string) contracts.SyncTargetSpec {
	return contracts.SyncTargetSpec{OperationID: op, StoryID: "I-1", StoryBranch: "forge/idea", ExpectedTip: i.tip, Target: i.target}
}

func runSync(t *testing.T, i readyStory, spec contracts.SyncTargetSpec) (contracts.SyncTargetOutput, error) {
	t.Helper()
	w := &Worker{cfg: Config{Workdir: i.r.workdir, RepoRoot: i.r.clone}, hub: NewHub()}
	return w.runSyncTarget(context.Background(), &contracts.RunnerAction{Kind: contracts.KindSyncTarget, ExecutionID: "T-1", StepID: "sync_target",
		Workspace: i.ws(), SyncTarget: &spec}, slog.New(slog.DiscardHandler))
}

// A target that moved is merged into the idea: a commit of two parents, the
// idea first and the target second, with both changes, and the idea moves to
// it while the target stays. Repeating it (an earlier result lost) finds the
// idea at the same commit.
func TestSyncBringsTheTargetIntoTheStory(t *testing.T) {
	r := newRunnerRepo(t)
	i := newReadyStory(t, r, "main", [2]string{"sub.txt", "sub\n"})
	targetTip := i.moveTarget(t, [2]string{"other.txt", "other\n"})

	out, err := runSync(t, i, i.syncSpec("SY-1"))
	require.NoError(t, err)
	require.Equal(t, contracts.OutcomeSynced, out.Outcome, out.Reason)
	assert.Equal(t, out.Candidate+" "+i.tip+" "+targetTip, mustGit(t, r.clone, "rev-list", "--parents", "-n", "1", out.Candidate))
	assert.Equal(t, out.Candidate, mustGit(t, r.clone, "rev-parse", "forge/idea"), "the idea moved to the merge")
	assert.Equal(t, targetTip, mustGit(t, r.clone, "rev-parse", "main"), "the target did not move")
	assert.Equal(t, out.Candidate, out.StoryTip)
	assert.Equal(t, targetTip, out.TargetTip)
	assert.Equal(t, mustGit(t, r.clone, "rev-parse", out.Candidate+"^{tree}"), out.CandidateTree)
	assert.Equal(t, "Merge branch 'main' into forge/idea\n\nForge-Story: I-1\nForge-Operation: SY-1\nForge-Sync-Target: main\nForge-Target-Tip: "+targetTip,
		mustGit(t, r.clone, "log", "-1", "--format=%B", out.Candidate))
	files := mustGit(t, r.clone, "ls-tree", "--name-only", out.Candidate)
	assert.Contains(t, files, "sub.txt")
	assert.Contains(t, files, "other.txt")

	again, err := runSync(t, i, i.syncSpec("SY-1"))
	require.NoError(t, err)
	assert.Equal(t, contracts.OutcomeSynced, again.Outcome, "an earlier attempt of the same operation")
	assert.Equal(t, out.Candidate, again.Candidate)
	assert.Equal(t, out.Candidate, mustGit(t, r.clone, "rev-parse", "forge/idea"))

	other, err := runSync(t, i, i.syncSpec("SY-2"))
	require.NoError(t, err)
	assert.Equal(t, contracts.OutcomeStoryMoved, other.Outcome, "another operation does not own that merge")
}

// The merge is signed by whoever wrote the tip of the idea, with its dates,
// and not signed at all: the same tips always give the same commit.
func TestSyncIsDeterministic(t *testing.T) {
	r := newRunnerRepo(t)
	i := newReadyStory(t, r, "main", [2]string{"sub.txt", "sub\n"})
	i.moveTarget(t, [2]string{"other.txt", "other\n"})
	format := "%an|%ae|%ad|%cn|%ce|%cd|%G?"
	want := mustGit(t, r.clone, "log", "-1", "--date=raw", "--format="+format, i.tip)
	out, err := runSync(t, i, i.syncSpec("SY-1"))
	require.NoError(t, err)
	require.Equal(t, contracts.OutcomeSynced, out.Outcome)
	assert.Equal(t, want, mustGit(t, r.clone, "log", "-1", "--date=raw", "--format="+format, out.Candidate))
}

// An idea that already contains the target has nothing to bring.
func TestSyncWithNothingToBring(t *testing.T) {
	r := newRunnerRepo(t)
	i := newReadyStory(t, r, "main", [2]string{"sub.txt", "sub\n"})
	out, err := runSync(t, i, i.syncSpec("SY-1"))
	require.NoError(t, err)
	assert.Equal(t, contracts.OutcomeNoChanges, out.Outcome)
	assert.Equal(t, i.tip, mustGit(t, r.clone, "rev-parse", "forge/idea"))
	assert.Equal(t, mustGit(t, r.clone, "rev-parse", i.tip+"^{tree}"), out.StoryTree)
}

// A merge that stops on a conflict touches nothing and names the paths.
func TestSyncInConflictTouchesNothing(t *testing.T) {
	r := newRunnerRepo(t)
	i := newReadyStory(t, r, "main", [2]string{"a.txt", "idea\n"})
	targetTip := i.moveTarget(t, [2]string{"a.txt", "target\n"})
	out, err := runSync(t, i, i.syncSpec("SY-1"))
	require.NoError(t, err)
	assert.Equal(t, contracts.OutcomeConflicts, out.Outcome)
	require.Len(t, out.Conflicts, 1)
	assert.Equal(t, "a.txt", out.Conflicts[0].Path)
	assert.Equal(t, i.tip, mustGit(t, r.clone, "rev-parse", "forge/idea"))
	assert.Equal(t, targetTip, mustGit(t, r.clone, "rev-parse", "main"))
}

// An idea that is not where the caller saw it is left as it is, and a spec
// that does not name what it needs is refused.
func TestSyncPreconditions(t *testing.T) {
	r := newRunnerRepo(t)
	i := newReadyStory(t, r, "main", [2]string{"sub.txt", "sub\n"})
	i.moveTarget(t, [2]string{"other.txt", "other\n"})
	spec := i.syncSpec("SY-1")
	spec.ExpectedTip = mustGit(t, r.clone, "rev-parse", "main")
	out, err := runSync(t, i, spec)
	require.NoError(t, err)
	assert.Equal(t, contracts.OutcomeStoryMoved, out.Outcome)
	assert.Equal(t, i.tip, mustGit(t, r.clone, "rev-parse", "forge/idea"))

	for _, bad := range []contracts.SyncTargetSpec{
		{StoryBranch: "forge/idea", ExpectedTip: i.tip, Target: "main"},
		{OperationID: "SY-1", StoryBranch: "forge/idea", Target: "main"},
		{OperationID: "SY-1", StoryBranch: "main", ExpectedTip: i.tip, Target: "main"},
		{OperationID: "SY-1", StoryBranch: "forge/idea", ExpectedTip: i.tip, Target: "nope"},
	} {
		_, err := runSync(t, i, bad)
		assert.Error(t, err, "%+v", bad)
	}
}

// An idea checked out with uncommitted changes cannot move.
func TestSyncBlockedByAnOpenStory(t *testing.T) {
	r := newRunnerRepo(t)
	i := newReadyStory(t, r, "main", [2]string{"sub.txt", "sub\n"})
	i.moveTarget(t, [2]string{"other.txt", "other\n"})
	mustGit(t, r.clone, "checkout", "-q", "forge/idea")
	require.NoError(t, osWrite(r.clone+"/sub.txt", "dirty\n"))
	out, err := runSync(t, i, i.syncSpec("SY-1"))
	require.NoError(t, err)
	assert.Equal(t, contracts.OutcomeBlocked, out.Outcome, out.Reason)
	assert.Equal(t, i.tip, mustGit(t, r.clone, "rev-parse", "forge/idea"))
}

func osWrite(path, content string) error { return writeTestFile(path, content) }

func writeTestFile(path, content string) error { return os.WriteFile(path, []byte(content), 0o644) }
