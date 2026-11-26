package runner

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"
)

// advanceBranch moves the local branch of repo from old to next by
// fast-forward, with compare-and-swap: with merge --ff-only in the worktree
// that has it checked out (only if that tree is clean and its HEAD is old),
// or atomically with update-ref otherwise. It is how the runner moves a
// branch it does not own: the base of an integration, the branch of a story
// when a task is published. why says why it did not move; moved reports that
// the branch was no longer at old, and then it is left as it is.
func advanceBranch(ctx context.Context, repo, branch, old, next string) (moved bool, why string, err error) {
	local := "refs/heads/" + branch
	tree, err := checkedOutAt(ctx, repo, local)
	if err != nil {
		return false, "", err
	}
	if tree != "" {
		if why, err := branchBlocked(ctx, repo, branch, old, next); err != nil || why != "" {
			return false, why, err
		}
		if cur, err := headCommit(ctx, tree); err != nil {
			return false, "", err
		} else if cur != old {
			return true, fmt.Sprintf("%s se movió antes de avanzar", branch), nil
		}
		if _, err := git(ctx, tree, "merge", "--quiet", "--ff-only", next); err != nil {
			return movedSince(ctx, repo, branch, old, fmt.Sprintf("no se pudo avanzar %s en %s: %v", branch, tree, err))
		}
		return false, "", nil
	}
	if _, err := git(ctx, repo, "update-ref", local, next, old); err != nil {
		return movedSince(ctx, repo, branch, old, fmt.Sprintf("no se pudo avanzar %s: %v", branch, err))
	}
	return false, "", nil
}

// collidingShown is how many colliding files the reason names.
const collidingShown = 5

// branchBlocked says why branch cannot move: it is checked out in a tree
// with uncommitted changes, or (when old and next are given) the change from
// old to next would overwrite untracked files of that tree, which are named.
// Untracked files that do not collide do not block a fast-forward.
func branchBlocked(ctx context.Context, repo, branch, old, next string) (string, error) {
	tree, err := checkedOutAt(ctx, repo, "refs/heads/"+branch)
	if err != nil || tree == "" {
		return "", err
	}
	dirty, err := git(ctx, tree, "status", "--porcelain", "--untracked-files=no")
	if err != nil {
		return "", err
	}
	if dirty != "" {
		return fmt.Sprintf("%s está desprotegida en %s con cambios sin confirmar", branch, tree), nil
	}
	if old == "" || next == "" {
		return "", nil
	}
	colliding, err := collidingUntracked(ctx, tree, old, next)
	if err != nil || len(colliding) == 0 {
		return "", err
	}
	shown := colliding[:min(len(colliding), collidingShown)]
	more := ""
	if n := len(colliding) - len(shown); n > 0 {
		more = fmt.Sprintf(" y %d más", n)
	}
	return fmt.Sprintf("%s está desprotegida en %s con archivos sin seguimiento que la publicación sobrescribiría: %s%s",
		branch, tree, strings.Join(shown, ", "), more), nil
}

// collidingUntracked lists the untracked files of tree that the change from
// old to next touches.
func collidingUntracked(ctx context.Context, tree, old, next string) ([]string, error) {
	changed, err := git(ctx, tree, "diff", "--name-only", old, next)
	if err != nil {
		return nil, err
	}
	untracked, err := git(ctx, tree, "ls-files", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	if changed == "" || untracked == "" {
		return nil, nil
	}
	loose := map[string]bool{}
	for _, f := range strings.Split(untracked, "\n") {
		loose[f] = true
	}
	var out []string
	for _, f := range strings.Split(changed, "\n") {
		if hit := collisionWith(loose, f); hit != "" && !slices.Contains(out, hit) {
			out = append(out, hit)
		}
	}
	return out, nil
}

// collisionWith returns the untracked path that the changed path f would
// overwrite: f itself, an untracked file where f needs a directory
// (untracked "dir", f "dir/x"), or an untracked file under a path f makes a
// file (untracked "dir/y", f "dir").
func collisionWith(untracked map[string]bool, f string) string {
	if untracked[f] {
		return f
	}
	for dir := path.Dir(f); dir != "." && dir != "/"; dir = path.Dir(dir) {
		if untracked[dir] {
			return dir
		}
	}
	for u := range untracked {
		if strings.HasPrefix(u, f+"/") {
			return u
		}
	}
	return ""
}

// movedSince tells a branch that moved away from old from a failure to
// advance it, why.
func movedSince(ctx context.Context, repo, branch, old, why string) (bool, string, error) {
	cur, err := git(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	if err != nil {
		return false, "", err
	}
	if cur != old {
		return true, fmt.Sprintf("%s se movió antes de avanzar", branch), nil
	}
	return false, why, nil
}

// checkedOutAt returns the worktree of repo that has ref checked out, or "".
func checkedOutAt(ctx context.Context, repo, ref string) (string, error) {
	list, err := git(ctx, repo, "worktree", "list", "--porcelain")
	if err != nil {
		return "", err
	}
	var tree string
	for _, line := range strings.Split(list, "\n") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			tree = strings.TrimPrefix(line, "worktree ")
		case line == "branch "+ref:
			return tree, nil
		}
	}
	return "", nil
}
