package runner

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/pkg/contracts"
)

// isolateGit keeps the developer configuration (signing, hooks) out of the
// test repositories.
func isolateGit(t *testing.T) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.com")
}

func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := git(context.Background(), dir, args...)
	require.NoError(t, err)
	return out
}

// commitFile writes name with content in dir and commits it.
func commitFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644))
	mustGit(t, dir, "add", name)
	mustGit(t, dir, "commit", "-q", "-m", "change "+name)
	return mustGit(t, dir, "rev-parse", "HEAD")
}

// runnerRepo is a bare origin and the clone the runner runs in.
type runnerRepo struct {
	origin, clone, url, workdir string
}

func newRunnerRepo(t *testing.T) runnerRepo {
	t.Helper()
	isolateGit(t)
	seed := t.TempDir()
	mustGit(t, seed, "init", "-q", "-b", "main")
	commitFile(t, seed, "a.txt", "one\n")
	root := t.TempDir()
	origin := filepath.Join(root, "origin.git")
	clone := filepath.Join(root, "clone")
	mustGit(t, root, "clone", "-q", "--bare", seed, origin)
	mustGit(t, root, "clone", "-q", origin, clone)
	return runnerRepo{origin: origin, clone: clone, url: "file://" + origin, workdir: t.TempDir()}
}

func (r runnerRepo) ws(execution string) *contracts.Workspace {
	return &contracts.Workspace{RepoURL: r.url, Branch: "forge/" + execution, BaseRef: "main"}
}

func TestEnsureWorktreeDefaultsToTheRepositoryTheRunnerRunsIn(t *testing.T) {
	isolateGit(t) // the commit below must not depend on the global git configuration (signing)
	ctx := context.Background()
	repo := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q"},
		{"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "init"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		require.NoError(t, cmd.Run())
	}
	t.Chdir(repo)

	workdir := t.TempDir()
	dir, err := ensureWorktree(ctx, workdir, "", "T-1", &contracts.Workspace{Branch: "forge/T-1", BaseRef: "HEAD"})
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(workdir, "executions", "T-1", "worktree"), dir)
	branch, err := git(ctx, dir, "rev-parse", "--abbrev-ref", "HEAD")
	require.NoError(t, err)
	assert.Equal(t, "forge/T-1", branch)

	// Outside any repository there is nothing to default to.
	t.Chdir(t.TempDir())
	_, err = ensureWorktree(ctx, workdir, "", "T-2", &contracts.Workspace{Branch: "forge/T-2"})
	assert.Error(t, err)
}

func TestWorkspaceFromRepositoryURLUsesTheRunnerRepository(t *testing.T) {
	ctx := context.Background()
	r := newRunnerRepo(t)
	main := mustGit(t, r.clone, "rev-parse", "HEAD")

	// The runner may run in a linked worktree: the main one is used.
	linked := filepath.Join(t.TempDir(), "linked")
	mustGit(t, r.clone, "worktree", "add", "-q", "--detach", linked)

	// Someone pushes to origin: the fetch brings it to origin/main.
	other := filepath.Join(t.TempDir(), "other")
	mustGit(t, r.clone, "clone", "-q", r.origin, other)
	pushed := commitFile(t, other, "b.txt", "pushed\n")
	mustGit(t, other, "push", "-q", "origin", "main")

	dir, err := ensureWorktree(ctx, r.workdir, linked, "T-1", r.ws("T-1"))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(r.workdir, "executions", "T-1", "worktree"), dir)
	head, err := headCommit(ctx, dir)
	require.NoError(t, err)
	assert.Equal(t, pushed, head, "the task starts from the fetched remote branch")
	same, err := sameRepo(ctx, dir, r.clone)
	require.NoError(t, err)
	assert.True(t, same, "the worktree is linked to the runner repository")
	assert.Equal(t, main, mustGit(t, r.clone, "rev-parse", "refs/heads/main"), "the local base is not touched")
	assert.Equal(t, head, mustGit(t, r.clone, "rev-parse", "refs/heads/forge/T-1"))

	// The planning checkout is a worktree of the same repository.
	commitFile(t, other, "c.txt", "newer\n")
	mustGit(t, other, "push", "-q", "origin", "main")
	newer := mustGit(t, other, "rev-parse", "HEAD")
	ro, base, branchHead, err := prepareReadOnly(ctx, r.workdir, linked, "I-1", &contracts.Workspace{RepoURL: r.url, Branch: "main", BaseRef: "main", ReadOnly: true})
	require.NoError(t, err)
	assert.Equal(t, newer, base)
	assert.Equal(t, newer, branchHead)
	assert.NoError(t, checkReadOnly(ctx, ro, base))
	same, err = sameRepo(ctx, ro, r.clone)
	require.NoError(t, err)
	assert.True(t, same)

	// A restart reuses the worktree.
	again, err := ensureWorktree(ctx, r.workdir, r.clone, "T-1", r.ws("T-1"))
	require.NoError(t, err)
	assert.Equal(t, dir, again)
}

func TestWorkspaceRejectsAnotherOrigin(t *testing.T) {
	ctx := context.Background()
	r := newRunnerRepo(t)
	ws := &contracts.Workspace{RepoURL: "https://user:secret@git.example.com/org/other.git", Branch: "forge/T-1", BaseRef: "main"}

	_, err := ensureWorktree(ctx, r.workdir, r.clone, "T-1", ws)
	var dErr *deliveryError
	require.True(t, errors.As(err, &dErr), "got %v", err)
	assert.Equal(t, "repo_mismatch", dErr.kind)
	assert.Contains(t, dErr.msg, "git.example.com/org/other.git")
	assert.NotContains(t, dErr.msg, "secret", "URLs are sanitized")
	assert.Equal(t, dErr, workspaceError(err), "the kind survives, so the failure is not retried")
	assert.NoDirExists(t, filepath.Join(r.workdir, "executions", "T-1"), "nothing is created")

	_, _, _, err = prepareReadOnly(ctx, r.workdir, r.clone, "I-1", ws)
	require.True(t, errors.As(err, &dErr))
	assert.Equal(t, "repo_mismatch", dErr.kind)

	// A repository without origin does not match either.
	mustGit(t, r.clone, "remote", "remove", "origin")
	_, err = ensureWorktree(ctx, r.workdir, r.clone, "T-1", r.ws("T-1"))
	require.True(t, errors.As(err, &dErr))
	assert.Equal(t, "repo_mismatch", dErr.kind)
}

func TestWorkspaceOutsideARepository(t *testing.T) {
	ctx := context.Background()
	r := newRunnerRepo(t)
	for _, root := range []string{"", t.TempDir()} {
		_, err := ensureWorktree(ctx, r.workdir, root, "T-1", r.ws("T-1"))
		var dErr *deliveryError
		require.True(t, errors.As(err, &dErr), "root %q: %v", root, err)
		assert.Equal(t, "repo_mismatch", dErr.kind)
	}
}

func TestWorkspaceLeftByAnOlderRunner(t *testing.T) {
	ctx := context.Background()
	r := newRunnerRepo(t)
	// The clone of an older runner, with a task worktree and a planning
	// checkout in the workdir.
	old := filepath.Join(r.workdir, "repos", "old.git")
	mustGit(t, r.workdir, "clone", "-q", "--bare", r.origin, old)
	execution := filepath.Join(r.workdir, "executions", "T-1", "worktree")
	mustGit(t, old, "worktree", "add", "-q", "-b", "forge/T-1", execution, "main")
	checkout := filepath.Join(r.workdir, "stories", "I-1", "checkout")
	mustGit(t, old, "worktree", "add", "-q", "--detach", checkout, "main")

	// The task worktree may hold work: error, nothing removed.
	_, err := ensureWorktree(ctx, r.workdir, r.clone, "T-1", r.ws("T-1"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not belong")
	assert.FileExists(t, filepath.Join(execution, "a.txt"))

	// A clean planning checkout is recreated in the runner repository.
	ro, _, _, err := prepareReadOnly(ctx, r.workdir, r.clone, "I-1", &contracts.Workspace{RepoURL: r.url, BaseRef: "main", ReadOnly: true})
	require.NoError(t, err)
	assert.Equal(t, checkout, ro)
	same, err := sameRepo(ctx, ro, r.clone)
	require.NoError(t, err)
	assert.True(t, same)
	assert.NotContains(t, mustGit(t, old, "worktree", "list"), checkout, "pruned from the old clone")

	// One with changes is an error.
	storyCheckout := filepath.Join(r.workdir, "stories", "I-2", "checkout")
	mustGit(t, old, "worktree", "add", "-q", "--detach", storyCheckout, "main")
	require.NoError(t, os.WriteFile(filepath.Join(storyCheckout, "a.txt"), []byte("edited\n"), 0o644))
	_, _, _, err = prepareReadOnly(ctx, r.workdir, r.clone, "I-2", &contracts.Workspace{RepoURL: r.url, BaseRef: "main", ReadOnly: true})
	require.Error(t, err)
	assert.FileExists(t, filepath.Join(storyCheckout, "a.txt"))
}

// A unit replanned after a redesign starts over on the last green commit:
// the abandoned commits stay reachable, uncommitted changes go.
func TestResetWorktreeKeepsTheAbandonedCommits(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	mustGit(t, dir, "init", "-q", "-b", "main")
	green := commitFile(t, dir, "a.txt", "one\n")
	wip := commitFile(t, dir, "b.txt", "two\n")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "c.txt"), []byte("draft\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("edited\n"), 0o644))

	require.NoError(t, resetWorktree(context.Background(), dir, "T-1", green))
	assert.Equal(t, green, mustGit(t, dir, "rev-parse", "HEAD"))
	assert.Empty(t, mustGit(t, dir, "status", "--porcelain"))
	assert.Equal(t, wip, mustGit(t, dir, "rev-parse", "refs/forge/abandoned/T-1/"+wip))

	// Already there: nothing to keep.
	require.NoError(t, resetWorktree(context.Background(), dir, "T-1", green))
	assert.Equal(t, green, mustGit(t, dir, "rev-parse", "HEAD"))
}

// Two tasks asking for the same branch get distinct ones, and the branch
// already there is never moved.
func TestCreateRefAtomicTakesTheNextFreeName(t *testing.T) {
	r := newRunnerRepo(t)
	ctx := context.Background()
	first := mustGit(t, r.clone, "rev-parse", "HEAD")
	second := commitFile(t, r.clone, "b.txt", "two\n")

	name, err := createRefAtomic(ctx, r.clone, "forge/idea", first)
	require.NoError(t, err)
	assert.Equal(t, "forge/idea", name)

	name, err = createRefAtomic(ctx, r.clone, "forge/idea", second)
	require.NoError(t, err)
	assert.Equal(t, "forge/idea_2", name)

	name, err = createRefAtomic(ctx, r.clone, "forge/idea", second)
	require.NoError(t, err)
	assert.Equal(t, "forge/idea_3", name)

	assert.Equal(t, first, mustGit(t, r.clone, "rev-parse", "refs/heads/forge/idea"))
	assert.Equal(t, second, mustGit(t, r.clone, "rev-parse", "refs/heads/forge/idea_2"))
	assert.Equal(t, second, mustGit(t, r.clone, "rev-parse", "refs/heads/forge/idea_3"))
}

// A failure that is not a name collision is returned and creates nothing.
func TestCreateRefAtomicReturnsOtherFailures(t *testing.T) {
	r := newRunnerRepo(t)
	ctx := context.Background()
	_, err := createRefAtomic(ctx, r.clone, "forge/idea", "0000000000000000000000000000000000000001")
	require.Error(t, err)
	_, err = git(ctx, r.clone, "rev-parse", "--verify", "--quiet", "refs/heads/forge/idea")
	assert.Error(t, err)

	_, err = createRefAtomic(ctx, r.clone, "forge/bad name", mustGit(t, r.clone, "rev-parse", "HEAD"))
	assert.Error(t, err)
}

// The branch of an idea starts at the exact tip of whichever branch is the
// target, whatever its name, and the target is not touched.
func TestEnsureExecutionWorktreeCreatesTheStoryBranchFromTheTarget(t *testing.T) {
	for _, target := range []string{"main", "master", "production"} {
		t.Run(target, func(t *testing.T) {
			r := newRunnerRepo(t)
			ctx := context.Background()
			if target != "main" {
				mustGit(t, r.clone, "branch", target)
			}
			// The branch checked out in the clone is another one, ahead of
			// the target: the idea must not start from it.
			mustGit(t, r.clone, "checkout", "-q", "-b", "elsewhere")
			commitFile(t, r.clone, "x.txt", "x\n")
			tip := mustGit(t, r.clone, "rev-parse", target)
			dirty := filepath.Join(r.clone, "a.txt")
			require.NoError(t, os.WriteFile(dirty, []byte("local edit\n"), 0o644))

			ws := &contracts.Workspace{RepoPath: r.clone, Branch: "forge/idea", BaseRef: target, StoryBranch: true}
			dir, created, err := ensureExecutionWorktree(ctx, r.workdir, "", "T-1", ws)
			require.NoError(t, err)
			require.NotNil(t, created)
			assert.Equal(t, contracts.StoryBranchCreated{Name: "forge/idea", Target: target, BaseSHA: tip}, *created)

			assert.Equal(t, tip, mustGit(t, r.clone, "rev-parse", "refs/heads/forge/idea"))
			assert.Equal(t, tip, mustGit(t, dir, "rev-parse", "HEAD"))
			assert.Equal(t, "forge/idea", mustGit(t, dir, "symbolic-ref", "--short", "HEAD"))
			assert.Equal(t, tip, mustGit(t, r.clone, "rev-parse", target), "the target did not move")
			assert.Equal(t, "elsewhere", mustGit(t, r.clone, "symbolic-ref", "--short", "HEAD"))
			content, err := os.ReadFile(dirty)
			require.NoError(t, err)
			assert.Equal(t, "local edit\n", string(content), "the checkout of the repository was not touched")
		})
	}
}

// With a remote repository the target is the branch of origin, not a
// stale local one.
func TestEnsureExecutionWorktreeCreatesTheStoryBranchFromTheRemoteTarget(t *testing.T) {
	r := newRunnerRepo(t)
	ctx := context.Background()
	other := t.TempDir()
	mustGit(t, other, "clone", "-q", r.origin, ".")
	tip := commitFile(t, other, "n.txt", "new\n")
	mustGit(t, other, "push", "-q", "origin", "HEAD:main")

	ws := r.ws("idea")
	ws.StoryBranch = true
	_, created, err := ensureExecutionWorktree(ctx, r.workdir, r.clone, "T-1", ws)
	require.NoError(t, err)
	require.NotNil(t, created)
	assert.Equal(t, tip, created.BaseSHA)
	assert.Equal(t, "main", created.Target)
	assert.Equal(t, tip, mustGit(t, r.clone, "rev-parse", "refs/heads/forge/idea"))
}

// A target of HEAD is reported as the branch it names.
func TestEnsureExecutionWorktreeNamesTheTargetOfHEAD(t *testing.T) {
	r := newRunnerRepo(t)
	ws := &contracts.Workspace{RepoPath: r.clone, Branch: "forge/idea", BaseRef: "HEAD", StoryBranch: true}
	_, created, err := ensureExecutionWorktree(context.Background(), r.workdir, "", "T-1", ws)
	require.NoError(t, err)
	require.NotNil(t, created)
	assert.Equal(t, "main", created.Target)
}

// A branch that already exists is never taken: the idea gets the next free
// name and reports it.
func TestEnsureExecutionWorktreeDoesNotTakeAnExistingBranch(t *testing.T) {
	r := newRunnerRepo(t)
	ctx := context.Background()
	mustGit(t, r.clone, "branch", "forge/idea")
	taken := commitFile(t, r.clone, "x.txt", "x\n")
	mustGit(t, r.clone, "branch", "-f", "forge/idea", taken)
	mustGit(t, r.clone, "checkout", "-q", "-b", "other", "main~0")

	ws := &contracts.Workspace{RepoPath: r.clone, Branch: "forge/idea", BaseRef: "main", StoryBranch: true}
	dir, created, err := ensureExecutionWorktree(ctx, r.workdir, "", "T-1", ws)
	require.NoError(t, err)
	require.NotNil(t, created)
	assert.Equal(t, "forge/idea_2", created.Name)
	assert.Equal(t, taken, mustGit(t, r.clone, "rev-parse", "refs/heads/forge/idea"), "the existing branch did not move")
	assert.Equal(t, "forge/idea_2", mustGit(t, dir, "symbolic-ref", "--short", "HEAD"))
}

// The report is repeated until the server has it, and the branch is only
// reused afterwards.
func TestEnsureExecutionWorktreeRepeatsTheReportUntilRecorded(t *testing.T) {
	r := newRunnerRepo(t)
	ctx := context.Background()
	ws := &contracts.Workspace{RepoPath: r.clone, Branch: "forge/idea", BaseRef: "main", StoryBranch: true}
	dir, first, err := ensureExecutionWorktree(ctx, r.workdir, "", "T-1", ws)
	require.NoError(t, err)
	require.NotNil(t, first)

	// The agent moved the branch on: the base reported does not change.
	commitFile(t, dir, "work.txt", "work\n")
	dir2, again, err := ensureExecutionWorktree(ctx, r.workdir, "", "T-1", ws)
	require.NoError(t, err)
	assert.Equal(t, dir, dir2)
	assert.Equal(t, first, again)

	ws.StoryBaseSHA = first.BaseSHA
	_, recorded, err := ensureExecutionWorktree(ctx, r.workdir, "", "T-1", ws)
	require.NoError(t, err)
	assert.Nil(t, recorded)

	// The worktree is lost but the branch is there: it is taken as it is.
	mustGit(t, r.clone, "worktree", "remove", "--force", dir)
	head := mustGit(t, r.clone, "rev-parse", "refs/heads/forge/idea")
	dir3, recorded, err := ensureExecutionWorktree(ctx, r.workdir, "", "T-1", ws)
	require.NoError(t, err)
	assert.Nil(t, recorded)
	assert.Equal(t, head, mustGit(t, dir3, "rev-parse", "HEAD"))
	assert.Equal(t, "forge/idea", mustGit(t, dir3, "symbolic-ref", "--short", "HEAD"))
}

// A task without an idea branch creates its branch as before, and reports
// nothing.
func TestEnsureExecutionWorktreeLegacyReportsNothing(t *testing.T) {
	r := newRunnerRepo(t)
	_, created, err := ensureExecutionWorktree(context.Background(), r.workdir, r.clone, "T-1", r.ws("legacy"))
	require.NoError(t, err)
	assert.Nil(t, created)
}

// Forge integrates into the local branch and never pushes, so origin/main is
// left behind: what starts from the repository must start from the local tip.
func TestWorkspaceStartsFromTheLocalBranchWhenItIsAheadOfOrigin(t *testing.T) {
	ctx := context.Background()
	r := newRunnerRepo(t)
	behind := mustGit(t, r.clone, "rev-parse", "refs/remotes/origin/main")
	local := commitFile(t, r.clone, "integrated.txt", "an earlier idea\n")
	require.NotEqual(t, behind, local)

	// The task branch is taken from the local tip.
	_, created, err := ensureExecutionWorktree(ctx, r.workdir, r.clone, "T-1", &contracts.Workspace{RepoURL: r.url, Branch: "forge/idea", BaseRef: "main", StoryBranch: true})
	require.NoError(t, err)
	require.NotNil(t, created)
	assert.Equal(t, local, created.BaseSHA, "the branch of the idea does not start from origin/main")
	assert.Equal(t, behind, mustGit(t, r.clone, "rev-parse", "refs/remotes/origin/main"), "nothing is pushed")

	// So does the read-only checkout of planning.
	_, base, head, err := prepareReadOnly(ctx, r.workdir, r.clone, "I-1", &contracts.Workspace{RepoURL: r.url, Branch: "main", BaseRef: "main", ReadOnly: true})
	require.NoError(t, err)
	assert.Equal(t, local, base)
	assert.Equal(t, local, head)

	// A local branch that diverged from the remote one still wins.
	other := filepath.Join(t.TempDir(), "other")
	mustGit(t, r.clone, "clone", "-q", r.origin, other)
	commitFile(t, other, "pushed.txt", "pushed\n")
	mustGit(t, other, "push", "-q", "origin", "main")
	mustGit(t, r.clone, "fetch", "-q", "origin")
	assert.Equal(t, "refs/heads/main", remoteRef(ctx, r.clone, "main"))
}

func TestTheBranchOfAnStoryIsNotCreatedWhereThePlanWasNotWrittenAgainst(t *testing.T) {
	ctx := context.Background()
	r := newRunnerRepo(t)
	planned := mustGit(t, r.clone, "rev-parse", "HEAD")
	moved := commitFile(t, r.clone, "later.txt", "another idea integrated\n")
	ws := &contracts.Workspace{RepoURL: r.url, Branch: "forge/idea", BaseRef: "main", StoryBranch: true, StoryExpectedBase: planned}

	_, created, err := ensureExecutionWorktree(ctx, r.workdir, r.clone, "T-1", ws)
	require.Error(t, err)
	assert.Nil(t, created)
	assert.Contains(t, err.Error(), "base_moved")
	assert.Contains(t, err.Error(), short(planned))
	assert.Contains(t, err.Error(), short(moved))
	_, err = git(ctx, r.clone, "rev-parse", "--verify", "--quiet", "refs/heads/forge/idea")
	assert.Error(t, err, "no branch is left behind")

	// Accepting the change, or a base that did not move, creates it.
	ws.StoryExpectedBase = ""
	_, created, err = ensureExecutionWorktree(ctx, r.workdir, r.clone, "T-1", ws)
	require.NoError(t, err)
	assert.Equal(t, moved, created.BaseSHA)
	ws2 := &contracts.Workspace{RepoURL: r.url, Branch: "forge/idea2", BaseRef: "main", StoryBranch: true, StoryExpectedBase: moved}
	_, created, err = ensureExecutionWorktree(ctx, r.workdir, r.clone, "T-2", ws2)
	require.NoError(t, err)
	assert.Equal(t, moved, created.BaseSHA)
}
