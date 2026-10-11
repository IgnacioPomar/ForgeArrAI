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
