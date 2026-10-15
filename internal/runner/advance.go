package runner

import (
	"context"
	"fmt"
	"strings"
)

// advanceBranch moves the local branch of repo from old to next by
// fast-forward, with compare-and-swap: with merge --ff-only in the worktree
// that has it checked out (only if that tree is clean and its HEAD is old),
// or atomically with update-ref otherwise. It is how the runner moves a
// branch it does not own: the base of an integration, the branch of an idea
// when a unit is published. why says why it did not move; moved reports that
// the branch was no longer at old, and then it is left as it is.
func advanceBranch(ctx context.Context, repo, branch, old, next string) (moved bool, why string, err error) {
	local := "refs/heads/" + branch
	tree, err := checkedOutAt(ctx, repo, local)
	if err != nil {
		return false, "", err
	}
	if tree != "" {
		if why, err := branchBlocked(ctx, repo, branch); err != nil || why != "" {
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

// branchBlocked says why branch cannot move: it is checked out in a tree
// with uncommitted changes. Untracked files do not block a fast-forward
// unless it would overwrite them, and then merge refuses.
func branchBlocked(ctx context.Context, repo, branch string) (string, error) {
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
	return "", nil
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
