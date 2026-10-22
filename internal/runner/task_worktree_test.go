package runner

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/pkg/contracts"
)

var agentBranch = regexp.MustCompile(`^agent_\d{8}T\d{6}(_\d+)?$`)

// taskWS is the workspace of unit index/id of an idea task on r.clone.
func (r runnerRepo) taskWS(index int, id string) *contracts.Workspace {
	return &contracts.Workspace{RepoPath: r.clone, Branch: "forge/idea", BaseRef: "main", StoryBranch: true,
		Task: &contracts.WorkspaceTask{Index: index, ID: id}}
}

// The first unit creates the branch of the idea, never checked out, and its
// own branch with a worktree of its own; the next unit starts from the
// published tip of the idea, without the commits of the first one.
func TestTaskWorktreesStartAtThePublishedTipOfTheStory(t *testing.T) {
	r := newRunnerRepo(t)
	ctx := context.Background()
	main := mustGit(t, r.clone, "rev-parse", "main")

	tw, err := prepareExecutionWorkspace(ctx, r.workdir, "", "T-1", r.taskWS(1, "sub"))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(r.workdir, "executions", "T-1", "tasks", "1", "worktree"), tw.dir)
	assert.True(t, tw.task())
	require.NotNil(t, tw.storyBranch)
	assert.Equal(t, contracts.StoryBranchCreated{Name: "forge/idea", Target: "main", BaseSHA: main}, *tw.storyBranch)
	require.NotNil(t, tw.taskBranch)
	assert.Regexp(t, agentBranch, tw.taskBranch.Name)
	assert.Equal(t, main, tw.taskBranch.BaseSHA)
	assert.Equal(t, tw.taskBranch.Name, tw.branch)
	assert.Equal(t, tw.branch, mustGit(t, tw.dir, "symbolic-ref", "--short", "HEAD"))
	assert.Equal(t, main, mustGit(t, tw.dir, "rev-parse", "HEAD"))
	assert.Equal(t, main, mustGit(t, r.clone, "rev-parse", "refs/heads/forge/idea"))
	assert.NotContains(t, checkedOutBranches(ctx, r.clone), "refs/heads/forge/idea", "the branch of the idea is never checked out")
	assert.NoDirExists(t, filepath.Join(r.workdir, "executions", "T-1", "worktree"), "no worktree of the task")

	private := commitFile(t, tw.dir, "sub.txt", "sub\n")
	second := r.taskWS(2, "cli")
	second.StoryBaseSHA, second.Task.Base = main, main
	tw2, err := prepareExecutionWorkspace(ctx, r.workdir, "", "T-1", second)
	require.NoError(t, err)
	assert.Nil(t, tw2.storyBranch, "already recorded")
	require.NotNil(t, tw2.taskBranch)
	assert.Regexp(t, agentBranch, tw2.taskBranch.Name)
	assert.NotEqual(t, tw.branch, tw2.branch)
	assert.Equal(t, main, mustGit(t, tw2.dir, "rev-parse", "HEAD"))
	_, err = git(ctx, tw2.dir, "merge-base", "--is-ancestor", private, "HEAD")
	assert.Error(t, err, "the commits of a unit are private to its branch")
	assert.Equal(t, private, mustGit(t, r.clone, "rev-parse", "refs/heads/"+tw.branch), "the first unit keeps its commits")
	assert.Equal(t, main, mustGit(t, r.clone, "rev-parse", "main"), "the target did not move")
}

// The branches are reported until the server has them; then the worktree is
// only reused, or checked out again on its branch if it was lost.
func TestTaskWorktreeRepeatsTheReportsUntilRecorded(t *testing.T) {
	r := newRunnerRepo(t)
	ctx := context.Background()
	ws := r.taskWS(1, "sub")
	first, err := prepareExecutionWorkspace(ctx, r.workdir, "", "T-1", ws)
	require.NoError(t, err)
	work := commitFile(t, first.dir, "sub.txt", "sub\n")

	again, err := prepareExecutionWorkspace(ctx, r.workdir, "", "T-1", ws)
	require.NoError(t, err)
	assert.Equal(t, first.dir, again.dir)
	assert.Equal(t, first.storyBranch, again.storyBranch)
	assert.Equal(t, first.taskBranch, again.taskBranch)
	assert.Equal(t, work, mustGit(t, again.dir, "rev-parse", "HEAD"))

	ws.StoryBaseSHA, ws.Task.Branch = first.storyBranch.BaseSHA, first.branch
	recorded, err := prepareExecutionWorkspace(ctx, r.workdir, "", "T-1", ws)
	require.NoError(t, err)
	assert.Nil(t, recorded.storyBranch)
	assert.Nil(t, recorded.taskBranch)

	mustGit(t, r.clone, "worktree", "remove", "--force", first.dir)
	lost, err := prepareExecutionWorkspace(ctx, r.workdir, "", "T-1", ws)
	require.NoError(t, err)
	assert.Equal(t, work, mustGit(t, lost.dir, "rev-parse", "HEAD"))
	assert.Equal(t, first.branch, mustGit(t, lost.dir, "symbolic-ref", "--short", "HEAD"))

	mustGit(t, lost.dir, "checkout", "-q", "-b", "elsewhere")
	_, err = prepareExecutionWorkspace(ctx, r.workdir, "", "T-1", ws)
	assert.ErrorContains(t, err, "not on the branch of the unit")
}

// A unit is not created on a branch of the idea that moved away from the
// tip the server published.
func TestTaskWorktreeRefusesAnStoryAwayFromItsPublishedTip(t *testing.T) {
	r := newRunnerRepo(t)
	ctx := context.Background()
	main := mustGit(t, r.clone, "rev-parse", "main")
	_, err := prepareExecutionWorkspace(ctx, r.workdir, "", "T-1", r.taskWS(1, "sub"))
	require.NoError(t, err)
	mustGit(t, r.clone, "branch", "-f", "forge/idea", commitFile(t, r.clone, "x.txt", "x\n"))

	ws := r.taskWS(2, "cli")
	ws.StoryBaseSHA, ws.Task.Base = main, main
	_, err = prepareExecutionWorkspace(ctx, r.workdir, "", "T-1", ws)
	assert.ErrorContains(t, err, "not at its published tip")
}

// The worktree left by a unit replaced in a redesign is retired: its branch
// keeps its commits, what it held uncommitted is saved, and the new unit
// gets a branch of its own.
func TestTaskWorktreeOfAReplannedTaskIsRetired(t *testing.T) {
	r := newRunnerRepo(t)
	ctx := context.Background()
	main := mustGit(t, r.clone, "rev-parse", "main")
	old, err := prepareExecutionWorkspace(ctx, r.workdir, "", "T-1", r.taskWS(1, "sub"))
	require.NoError(t, err)
	wip := commitFile(t, old.dir, "sub.txt", "sub\n")
	require.NoError(t, os.WriteFile(filepath.Join(old.dir, "draft.txt"), []byte("draft\n"), 0o644))

	ws := r.taskWS(1, "queue")
	ws.StoryBaseSHA, ws.Task.Base = main, main
	tw, err := prepareExecutionWorkspace(ctx, r.workdir, "", "T-1", ws)
	require.NoError(t, err)
	assert.Equal(t, old.dir, tw.dir)
	require.NotNil(t, tw.taskBranch)
	assert.NotEqual(t, old.branch, tw.branch)
	assert.Equal(t, main, mustGit(t, tw.dir, "rev-parse", "HEAD"))
	assert.NoFileExists(t, filepath.Join(tw.dir, "draft.txt"))
	assert.Equal(t, wip, mustGit(t, r.clone, "rev-parse", "refs/heads/"+old.branch), "the old branch keeps its commits")
	assert.NotEmpty(t, mustGit(t, r.clone, "for-each-ref", "refs/forge/abandoned/T-1/"), "the draft is saved")
}

// What a unit must not touch is put back and reported: the branch of the
// idea, the remote-tracking branches, the remotes and the branch checked out
// in its worktree. A target checked out where a person works is reported
// and left as it is.
func TestGuardRefsRestoresWhatTheTaskMustNotTouch(t *testing.T) {
	r := newRunnerRepo(t)
	ctx := context.Background()
	main := mustGit(t, r.clone, "rev-parse", "main")
	originMain := mustGit(t, r.clone, "rev-parse", "refs/remotes/origin/main")
	tw, err := prepareExecutionWorkspace(ctx, r.workdir, "", "T-1", r.taskWS(1, "sub"))
	require.NoError(t, err)

	commitFile(t, tw.dir, "sub.txt", "sub\n")
	require.NoError(t, tw.guard.check(), "committing on the branch of the unit is its work")

	moved := commitFile(t, tw.dir, "more.txt", "more\n")
	mustGit(t, tw.dir, "update-ref", "refs/heads/forge/idea", moved)
	mustGit(t, tw.dir, "update-ref", "refs/remotes/origin/main", moved)
	mustGit(t, tw.dir, "update-ref", "refs/remotes/origin/pushed", moved)
	mustGit(t, tw.dir, "remote", "set-url", "origin", "/elsewhere")
	err = tw.guard.check()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "refs/heads/forge/idea moved")
	assert.Contains(t, err.Error(), "refs/remotes/origin/pushed moved from nothing")
	assert.Contains(t, err.Error(), "configuration of the remotes changed")
	assert.Equal(t, main, mustGit(t, r.clone, "rev-parse", "refs/heads/forge/idea"), "restored")
	assert.Equal(t, originMain, mustGit(t, r.clone, "rev-parse", "refs/remotes/origin/main"), "restored")
	_, err = git(ctx, r.clone, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/pushed")
	assert.Error(t, err, "removed")
	assert.Equal(t, moved, mustGit(t, r.clone, "rev-parse", "refs/forge/abandoned/T-1/"+moved), "the moved tip is kept")

	mustGit(t, tw.dir, "remote", "set-url", "origin", r.origin)
	tw, err = prepareExecutionWorkspace(ctx, r.workdir, "", "T-1", r.taskWS(1, "sub"))
	require.NoError(t, err)
	mustGit(t, tw.dir, "update-ref", "refs/heads/main", moved)
	mustGit(t, tw.dir, "checkout", "-q", "--detach")
	err = tw.guard.check()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "refs/heads/main moved")
	assert.Contains(t, err.Error(), "left as it is: it is checked out in")
	assert.Contains(t, err.Error(), "not on the branch of the unit")
	assert.Equal(t, moved, mustGit(t, r.clone, "rev-parse", "main"), "the checkout of a person is not changed under them")
}

// A target branch that is not checked out is restored like the idea.
func TestGuardRefsRestoresATargetNotCheckedOut(t *testing.T) {
	r := newRunnerRepo(t)
	ctx := context.Background()
	mustGit(t, r.clone, "checkout", "-q", "-b", "elsewhere")
	main := mustGit(t, r.clone, "rev-parse", "main")
	tw, err := prepareExecutionWorkspace(ctx, r.workdir, "", "T-1", r.taskWS(1, "sub"))
	require.NoError(t, err)
	moved := commitFile(t, tw.dir, "sub.txt", "sub\n")
	mustGit(t, tw.dir, "update-ref", "refs/heads/main", moved)
	err = tw.guard.check()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "refs/heads/main moved")
	assert.Equal(t, main, mustGit(t, r.clone, "rev-parse", "main"))
}

// A unit replanned after a redesign that keeps its id works on the branch it
// had: the server does not know it as new (nothing is reported), and the
// reset to the published tip of the idea takes the branch back, keeping what
// it held under refs/forge/abandoned/<task>/ and leaving the squashes of the
// idea alone.
func TestReplannedTaskWithTheSameIdTakesItsBranchBackToTheTip(t *testing.T) {
	r := newRunnerRepo(t)
	ctx := context.Background()
	main := mustGit(t, r.clone, "rev-parse", "main")
	first, err := prepareExecutionWorkspace(ctx, r.workdir, "", "T-1", r.taskWS(1, "sub"))
	require.NoError(t, err)
	// The unit was published: the idea holds its squash, the branch is gone.
	squash := commitFile(t, first.dir, "sub.txt", "sub\n")
	mustGit(t, r.clone, "update-ref", "refs/heads/forge/idea", squash)
	mustGit(t, first.dir, "checkout", "-q", "--detach")
	mustGit(t, r.clone, "worktree", "remove", "--force", first.dir)
	mustGit(t, r.clone, "branch", "-D", first.branch)

	ws := r.taskWS(2, "cli")
	ws.StoryBaseSHA, ws.Task.Base = main, squash
	old, err := prepareExecutionWorkspace(ctx, r.workdir, "", "T-1", ws)
	require.NoError(t, err)
	wip := commitFile(t, old.dir, "cli.txt", "wip\n")
	require.NoError(t, os.WriteFile(filepath.Join(old.dir, "draft.txt"), []byte("draft\n"), 0o644))

	// The redesign replans "cli": the server asks for no branch (it clears
	// the one it knew) and the runner finds its own.
	tw, err := prepareExecutionWorkspace(ctx, r.workdir, "", "T-1", ws)
	require.NoError(t, err)
	assert.Equal(t, old.branch, tw.branch, "the branch of the unit is taken again")
	require.NotNil(t, tw.taskBranch, "reported again, as the server may have discarded it")
	assert.Equal(t, squash, tw.taskBranch.BaseSHA)

	require.NoError(t, resetWorktree(ctx, tw.dir, "T-1", squash))
	assert.Equal(t, squash, mustGit(t, tw.dir, "rev-parse", "HEAD"))
	assert.Equal(t, squash, mustGit(t, r.clone, "rev-parse", "refs/heads/"+tw.branch))
	assert.Equal(t, squash, mustGit(t, r.clone, "rev-parse", "refs/heads/forge/idea"), "the squashes of the idea are not touched")
	assert.Equal(t, wip, mustGit(t, r.clone, "rev-parse", "refs/forge/abandoned/T-1/"+wip), "the abandoned work stays reachable")
	assert.NoFileExists(t, filepath.Join(tw.dir, "cli.txt"))
	assert.NoFileExists(t, filepath.Join(tw.dir, "draft.txt"))
	require.NoError(t, tw.guard.check())
}
