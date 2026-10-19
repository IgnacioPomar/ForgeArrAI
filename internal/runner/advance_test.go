package runner

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// advanceFixture is a repo with main checked out and a commit ahead on a side
// branch adding the given files; it returns the repo, main's tip and the
// side tip.
func advanceFixture(t *testing.T, files ...string) (repo, old, next string) {
	t.Helper()
	isolateGit(t)
	repo = t.TempDir()
	mustGit(t, repo, "init", "-q", "-b", "main")
	old = commitFile(t, repo, "a.txt", "one\n")
	mustGit(t, repo, "checkout", "-q", "-b", "side")
	for _, f := range files {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(repo, f)), 0o755))
		next = commitFile(t, repo, f, "from the idea\n")
	}
	mustGit(t, repo, "checkout", "-q", "main")
	return repo, old, next
}

// P2.block: an untracked file the publication would overwrite blocks it, is
// named in the reason, and nothing moves.
func TestAdvanceBranchIsBlockedByACollidingUntrackedFile(t *testing.T) {
	repo, old, next := advanceFixture(t, "new.go", "other.go")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "new.go"), []byte("mine\n"), 0o644))

	moved, why, err := advanceBranch(context.Background(), repo, "main", old, next)
	require.NoError(t, err)
	assert.False(t, moved)
	assert.Contains(t, why, "new.go")
	assert.Contains(t, why, "sin seguimiento")
	assert.NotContains(t, why, "other.go", "only the colliding files are named")
	assert.Equal(t, old, mustGit(t, repo, "rev-parse", "main"), "the branch did not move")
	raw, err := os.ReadFile(filepath.Join(repo, "new.go"))
	require.NoError(t, err)
	assert.Equal(t, "mine\n", string(raw))
}

// P2.block: more than collidingShown files are summarized.
func TestAdvanceBranchReasonCountsTheRestOfTheCollidingFiles(t *testing.T) {
	names := []string{"f1", "f2", "f3", "f4", "f5", "f6", "f7"}
	repo, old, next := advanceFixture(t, names...)
	for _, n := range names {
		require.NoError(t, os.WriteFile(filepath.Join(repo, n), []byte("mine\n"), 0o644))
	}
	_, why, err := advanceBranch(context.Background(), repo, "main", old, next)
	require.NoError(t, err)
	assert.Contains(t, why, "f1, f2, f3, f4, f5 y 2 más")
}

// P2.noblock: an untracked file that the publication does not touch does not
// block it.
func TestAdvanceBranchIgnoresAnUntrackedFileThatDoesNotCollide(t *testing.T) {
	repo, old, next := advanceFixture(t, "new.go")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "scratch.txt"), []byte("mine\n"), 0o644))

	moved, why, err := advanceBranch(context.Background(), repo, "main", old, next)
	require.NoError(t, err)
	assert.False(t, moved)
	assert.Empty(t, why)
	assert.Equal(t, next, mustGit(t, repo, "rev-parse", "main"))
}

// P2.block: an untracked file where the publication needs a directory, or an
// untracked file inside a directory the publication makes a file, collides.
func TestAdvanceBranchIsBlockedByAFileDirectoryCollision(t *testing.T) {
	repo, old, next := advanceFixture(t, "dir/x")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "dir"), []byte("mine\n"), 0o644))
	_, why, err := advanceBranch(context.Background(), repo, "main", old, next)
	require.NoError(t, err)
	assert.Contains(t, why, "sin seguimiento")
	assert.Contains(t, why, "dir")

	repo, old, next = advanceFixture(t, "dir")
	require.NoError(t, os.MkdirAll(filepath.Join(repo, "dir"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "dir", "y"), []byte("mine\n"), 0o644))
	_, why, err = advanceBranch(context.Background(), repo, "main", old, next)
	require.NoError(t, err)
	assert.Contains(t, why, "dir/y")
	assert.Equal(t, old, mustGit(t, repo, "rev-parse", "main"))
}
