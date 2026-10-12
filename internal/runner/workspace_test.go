package runner

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/pkg/contracts"
)

func TestEnsureWorktreeDefaultsToTheRepositoryTheRunnerRunsIn(t *testing.T) {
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
	dir, err := ensureWorktree(ctx, workdir, "T-1", &contracts.Workspace{Branch: "forge/T-1", BaseRef: "HEAD"})
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(workdir, "tasks", "T-1", "worktree"), dir)
	branch, err := git(ctx, dir, "rev-parse", "--abbrev-ref", "HEAD")
	require.NoError(t, err)
	assert.Equal(t, "forge/T-1", branch)

	// Outside any repository there is nothing to default to.
	t.Chdir(t.TempDir())
	_, err = ensureWorktree(ctx, workdir, "T-2", &contracts.Workspace{Branch: "forge/T-2"})
	assert.Error(t, err)
}

func TestWorkspaceFromRepositoryURL(t *testing.T) {
	ctx := context.Background()
	origin := t.TempDir()
	run := func(dir string, args ...string) string {
		t.Helper()
		out, err := git(ctx, dir, append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		require.NoError(t, err)
		return out
	}
	run(origin, "init", "-q", "-b", "main")
	run(origin, "commit", "-q", "--allow-empty", "-m", "init")
	run(origin, "checkout", "-q", "-b", "trunk")
	run(origin, "commit", "-q", "--allow-empty", "-m", "on trunk")
	trunk := run(origin, "rev-parse", "HEAD")
	run(origin, "checkout", "-q", "main")
	url := "file://" + origin

	workdir := t.TempDir()
	dir, err := ensureWorktree(ctx, workdir, "T-1", &contracts.Workspace{RepoURL: url, Branch: "forge/T-1", BaseRef: "trunk"})
	require.NoError(t, err)
	head, err := headCommit(ctx, dir)
	require.NoError(t, err)
	assert.Equal(t, trunk, head, "the task starts from the remote default branch")
	run(dir, "commit", "-q", "--allow-empty", "-m", "work")

	// New remote commits arrive with the next fetch and never touch the
	// task branches.
	run(origin, "checkout", "-q", "trunk")
	run(origin, "commit", "-q", "--allow-empty", "-m", "more")
	newer := run(origin, "rev-parse", "HEAD")
	ro, base, branchHead, err := prepareReadOnly(ctx, workdir, "I-1", &contracts.Workspace{RepoURL: url, Branch: "trunk", BaseRef: "trunk", ReadOnly: true})
	require.NoError(t, err)
	assert.Equal(t, newer, base)
	assert.Equal(t, newer, branchHead)
	assert.NoError(t, checkReadOnly(ctx, ro, base))
	task, err := git(ctx, dir, "rev-parse", "HEAD")
	require.NoError(t, err)
	assert.NotEqual(t, newer, task)
	assert.NotEqual(t, trunk, task)
}
