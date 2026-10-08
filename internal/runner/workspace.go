package runner

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"dor/pkg/contracts"
)

// git runs a git command in dir and returns its trimmed stdout.
func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), nil
}

// ensureWorktree returns the task worktree, creating it on the task branch
// from BaseRef the first time. A runner restart reuses the existing one.
func ensureWorktree(ctx context.Context, workdir, taskID string, ws *contracts.Workspace) (string, error) {
	if ws == nil || ws.RepoPath == "" {
		return "", fmt.Errorf("action has no workspace")
	}
	dir := filepath.Join(workdir, "tasks", taskID, "worktree")
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		return dir, nil
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return "", err
	}
	base := ws.BaseRef
	if base == "" {
		base = "HEAD"
	}
	if _, err := git(ctx, ws.RepoPath, "rev-parse", "--verify", "--quiet", "refs/heads/"+ws.Branch); err == nil {
		_, err = git(ctx, ws.RepoPath, "worktree", "add", dir, ws.Branch)
		return dir, err
	}
	_, err := git(ctx, ws.RepoPath, "worktree", "add", "-b", ws.Branch, dir, base)
	return dir, err
}

func headCommit(ctx context.Context, dir string) (string, error) {
	return git(ctx, dir, "rev-parse", "HEAD")
}

// dirtyFiles lists uncommitted changes, including untracked files.
func dirtyFiles(ctx context.Context, dir string) (string, error) {
	return git(ctx, dir, "status", "--porcelain")
}

// sameCommit compares a full sha with a possibly abbreviated one.
func sameCommit(full, other string) bool {
	return len(other) >= 7 && strings.HasPrefix(full, other)
}
