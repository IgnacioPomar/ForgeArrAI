package runner

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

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
	if ws == nil {
		return "", fmt.Errorf("action has no workspace")
	}
	dir := filepath.Join(workdir, "tasks", taskID, "worktree")
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		return dir, nil
	}
	repo, remote, err := sourceRepo(ctx, workdir, ws)
	if err != nil {
		return "", err
	}
	// An action without repository works on the one the runner runs in.
	if repo == "" {
		top, err := git(ctx, ".", "rev-parse", "--show-toplevel")
		if err != nil {
			return "", fmt.Errorf("the action names no repository and the runner is not inside one: %w", err)
		}
		repo = top
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return "", err
	}
	base := ws.BaseRef
	if base == "" {
		base = "HEAD"
	}
	if remote {
		base = remoteRef(ctx, repo, base)
	}
	if _, err := git(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+ws.Branch); err == nil {
		_, err = git(ctx, repo, "worktree", "add", dir, ws.Branch)
		return dir, err
	}
	_, err = git(ctx, repo, "worktree", "add", "-b", ws.Branch, dir, base)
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

// prepareReadOnly returns the checkout for a planning action: a detached
// worktree of BaseRef resolved to a commit or, without repository, an empty
// scratch directory. The directory is stable per idea because Claude Code
// keys resumable sessions by working directory. base is the commit checked
// out; head is the current tip of the workspace branch, to detect a base
// that became stale.
func prepareReadOnly(ctx context.Context, workdir, ideaID string, ws *contracts.Workspace) (dir, base, head string, err error) {
	root := filepath.Join(workdir, "ideas", ideaID)
	var repo string
	var remote bool
	if ws != nil {
		if repo, remote, err = sourceRepo(ctx, workdir, ws); err != nil {
			return "", "", "", err
		}
	}
	if repo == "" {
		dir = filepath.Join(root, "scratch")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", "", "", err
		}
		return dir, "", "", checkReadOnly(ctx, dir, "")
	}
	ref := ws.BaseRef
	if ref == "" {
		ref = "HEAD"
	}
	branchRef := "refs/heads/" + ws.Branch
	if remote {
		ref = remoteRef(ctx, repo, ref)
		branchRef = "refs/remotes/origin/" + ws.Branch
	}
	if base, err = git(ctx, repo, "rev-parse", "--verify", "--quiet", ref+"^{commit}"); err != nil {
		return "", "", "", fmt.Errorf("cannot resolve %q in %s: %w", ref, repo, err)
	}
	if ws.Branch != "" {
		head, _ = git(ctx, repo, "rev-parse", "--verify", "--quiet", branchRef)
	}
	dir = filepath.Join(root, "checkout")
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		if err := os.MkdirAll(root, 0o755); err != nil {
			return "", "", "", err
		}
		if _, err := git(ctx, repo, "worktree", "add", "--detach", dir, base); err != nil {
			return "", "", "", err
		}
	} else if cur, err := headCommit(ctx, dir); err != nil {
		return "", "", "", err
	} else if cur != base {
		if dirty, err := dirtyFiles(ctx, dir); err != nil || dirty != "" {
			return "", "", "", fmt.Errorf("planning checkout has local changes:\n%s", dirty)
		}
		if _, err := git(ctx, dir, "checkout", "--quiet", "--detach", base); err != nil {
			return "", "", "", err
		}
	}
	return dir, base, head, checkReadOnly(ctx, dir, base)
}

// checkReadOnly verifies that a planning checkout is untouched: still at
// base with no changes, or an empty scratch directory when base is empty.
func checkReadOnly(ctx context.Context, dir, base string) error {
	if base == "" {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		if len(entries) > 0 {
			names := make([]string, 0, len(entries))
			for _, e := range entries {
				names = append(names, e.Name())
			}
			return fmt.Errorf("scratch directory is not empty: %s", strings.Join(names, ", "))
		}
		return nil
	}
	head, err := headCommit(ctx, dir)
	if err != nil {
		return err
	}
	if head != base {
		return fmt.Errorf("checkout moved from %s to %s", short(base), short(head))
	}
	if dirty, err := dirtyFiles(ctx, dir); err != nil || dirty != "" {
		return fmt.Errorf("checkout has changes:\n%s", dirty)
	}
	return nil
}

// cloneLocks serializes the clone and fetches of each remote repository
// within the runner.
var cloneLocks sync.Map

// sourceRepo returns the local repository of a workspace: RepoPath, or a
// bare clone of RepoURL kept in the workdir and fetched on every call
// (remote is then true and the remote branches are refs/remotes/origin/*),
// or "" when the workspace names no repository.
func sourceRepo(ctx context.Context, workdir string, ws *contracts.Workspace) (repo string, remote bool, err error) {
	if ws.RepoPath != "" || ws.RepoURL == "" {
		return ws.RepoPath, false, nil
	}
	sum := sha256.Sum256([]byte(ws.RepoURL))
	dir := filepath.Join(workdir, "repos", hex.EncodeToString(sum[:8])+".git")
	mu, _ := cloneLocks.LoadOrStore(dir, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	defer mu.(*sync.Mutex).Unlock()
	if _, err := os.Stat(filepath.Join(dir, "HEAD")); err != nil {
		if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
			return "", false, err
		}
		if _, err := git(ctx, filepath.Dir(dir), "clone", "--quiet", "--bare", ws.RepoURL, dir); err != nil {
			return "", false, fmt.Errorf("clone %s: %w", ws.RepoURL, err)
		}
		// Remote branches go to refs/remotes/origin so fetches never touch
		// the task branches created here.
		if _, err := git(ctx, dir, "config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*"); err != nil {
			return "", false, err
		}
	}
	if _, err := git(ctx, dir, "fetch", "--quiet", "--prune", "origin"); err != nil {
		return "", false, fmt.Errorf("fetch %s: %w", ws.RepoURL, err)
	}
	return dir, true, nil
}

// remoteRef maps a branch name of a cloned repository to its remote branch;
// other refs (commits, HEAD) are returned unchanged.
func remoteRef(ctx context.Context, repo, ref string) string {
	if ref == "" || ref == "HEAD" {
		return ref
	}
	if _, err := git(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+ref); err == nil {
		return "refs/remotes/origin/" + ref
	}
	return ref
}
