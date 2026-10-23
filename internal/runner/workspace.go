package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"dor/internal/gitname"
	"dor/pkg/contracts"
	"dor/pkg/gitremote"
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

// workspaceError keeps a typed error (repo_mismatch) and types any other
// problem preparing the workspace as "workspace".
func workspaceError(err error) error {
	var dErr *deliveryError
	if errors.As(err, &dErr) {
		return dErr
	}
	return &deliveryError{"workspace", err.Error()}
}

// ensureWorktree returns the task worktree, creating it on the task branch
// from BaseRef the first time. A runner restart reuses the existing one if
// it belongs to the repository of the workspace; a worktree of another
// repository (e.g. of a clone made by an older runner) is an error and is
// left untouched, since it may hold work.
func ensureWorktree(ctx context.Context, workdir, repoRoot, executionID string, ws *contracts.Workspace) (string, error) {
	dir, _, err := ensureExecutionWorktree(ctx, workdir, repoRoot, executionID, ws)
	return dir, err
}

// ensureExecutionWorktree is ensureWorktree that also returns the branch of the
// story the runner created for the task, for as long as the server has not
// recorded it (Workspace.StoryBaseSHA): see createStoryBranch.
func ensureExecutionWorktree(ctx context.Context, workdir, repoRoot, executionID string, ws *contracts.Workspace) (string, *contracts.StoryBranchCreated, error) {
	if ws == nil {
		return "", nil, fmt.Errorf("action has no workspace")
	}
	dir := filepath.Join(executionDir(workdir, executionID), "worktree")
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		repo, err := executionRepo(ctx, repoRoot, ws)
		if err != nil {
			return "", nil, err
		}
		if same, err := sameRepo(ctx, dir, repo); err != nil || !same {
			return "", nil, fmt.Errorf("task worktree %s does not belong to %s (left by an older runner?): integrate or remove it by hand", dir, repo)
		}
		if ws.StoryBranch && ws.StoryBaseSHA == "" {
			// The branch was created by an earlier action whose report
			// the server did not receive: report it again.
			return dir, recordedStoryBranch(ctx, dir), nil
		}
		return dir, nil, nil
	}
	repo, remote, err := sourceRepo(ctx, repoRoot, ws)
	if err != nil {
		return "", nil, err
	}
	if repo == "" {
		if repo, err = executionRepo(ctx, repoRoot, ws); err != nil {
			return "", nil, err
		}
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return "", nil, err
	}
	base := ws.BaseRef
	if base == "" {
		base = "HEAD"
	}
	target := base
	if remote {
		base = remoteRef(ctx, repo, base)
	}
	if ws.StoryBranch && ws.StoryBaseSHA == "" {
		created, err := createStoryBranch(ctx, repo, dir, executionID, ws.Branch, base, target, ws.StoryExpectedBase)
		return dir, created, err
	}
	if _, err := git(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+ws.Branch); err == nil {
		_, err = git(ctx, repo, "worktree", "add", dir, ws.Branch)
		return dir, nil, err
	}
	_, err = git(ctx, repo, "worktree", "add", "-b", ws.Branch, dir, base)
	return dir, nil, err
}

// createStoryBranch creates the branch of a story at the exact commit base
// resolves to, atomically and without touching base or the branch checked
// out in repo, and puts its worktree in dir. What the server needs to
// record (effective name, target, base commit) is kept in the configuration
// of the branch, which git removes with it, so that the report can be
// repeated until the server has it.
func createStoryBranch(ctx context.Context, repo, dir, executionID, branch, base, target, expected string) (*contracts.StoryBranchCreated, error) {
	created, err := createStoryRef(ctx, repo, executionID, branch, base, target, expected)
	if err != nil {
		return nil, err
	}
	if _, err := git(ctx, repo, "worktree", "add", dir, created.Name); err != nil {
		// Nothing else uses the branch yet: do not leave it behind.
		dropBranch(ctx, repo, created.Name, created.BaseSHA)
		return nil, err
	}
	return created, nil
}

// createStoryRef is createStoryBranch without a worktree: the branch of an
// story whose tasks work on branches of their own is never checked out. The
// branch is also marked with the task, so that a runner that lost the
// report finds it again (findIdeaBranch). expected, when not empty, is the
// commit the plan the story implements was written against: if the base is
// no longer there the branch is not created, so that a person decides
// whether to plan again or to go on from the new base.
func createStoryRef(ctx context.Context, repo, executionID, branch, base, target, expected string) (*contracts.StoryBranchCreated, error) {
	sha, err := git(ctx, repo, "rev-parse", "--verify", base+"^{commit}")
	if err != nil {
		return nil, fmt.Errorf("the base %s of the story branch does not resolve to a commit: %w", base, err)
	}
	if expected != "" && !sameCommit(sha, expected) {
		return nil, &deliveryError{"base_moved", fmt.Sprintf("the base %s moved from %s, the commit the plan was written against, to %s: plan again, or execute accepting the change", target, short(expected), short(sha))}
	}
	if target == "HEAD" {
		if head, err := git(ctx, repo, "symbolic-ref", "--short", "-q", "HEAD"); err == nil && head != "" {
			target = head
		}
	}
	name, err := createRefAtomic(ctx, repo, branch, sha)
	if err != nil {
		return nil, err
	}
	if err := setBranchConfig(ctx, repo, name, map[string]string{storyBaseKey: sha, storyTargetKey: target, forgeExecutionKey: executionID}); err != nil {
		dropBranch(ctx, repo, name, sha)
		return nil, err
	}
	return &contracts.StoryBranchCreated{Name: name, Target: target, BaseSHA: sha}, nil
}

// setBranchConfig sets keys under branch.<name>. in the configuration of
// repo.
func setBranchConfig(ctx context.Context, repo, name string, keys map[string]string) error {
	for key, value := range keys {
		if _, err := git(ctx, repo, "config", "branch."+name+"."+key, value); err != nil {
			return err
		}
	}
	return nil
}

// dropBranch removes a branch the runner just created and nothing uses yet,
// only while it is still at sha, with its configuration.
func dropBranch(ctx context.Context, repo, name, sha string) {
	if _, err := git(ctx, repo, "update-ref", "-d", "refs/heads/"+name, sha); err == nil {
		_, _ = git(ctx, repo, "config", "--remove-section", "branch."+name)
	}
}

// Keys, under branch.<name>., where the runner keeps what it reports of the
// branches it creates: the commit and target a story branch started from,
// the commit a task branch started from (forge-base too), the task and the
// task they belong to.
const (
	storyBaseKey      = "forge-base"
	storyTargetKey    = "forge-target"
	forgeExecutionKey = "forge-task"
	forgeTaskKey      = "forge-unit"
	// forgeParentKey marks the branch of a Task with Subtasks (the branch
	// the Subtasks are published into) with the Task it belongs to.
	forgeParentKey = "forge-parent-task"
)

// recordedStoryBranch reads back what createStoryBranch kept for the branch
// checked out in dir; nil if it is not a branch of a story.
func recordedStoryBranch(ctx context.Context, dir string) *contracts.StoryBranchCreated {
	name, err := git(ctx, dir, "symbolic-ref", "--short", "-q", "HEAD")
	if err != nil || name == "" {
		return nil
	}
	return recordedStoryRef(ctx, dir, name)
}

// recordedStoryRef reads back what createStoryRef kept for the branch name of
// repo; nil if it is not a branch of a story.
func recordedStoryRef(ctx context.Context, repo, name string) *contracts.StoryBranchCreated {
	sha, err := git(ctx, repo, "config", "--get", "branch."+name+"."+storyBaseKey)
	if err != nil || sha == "" {
		return nil
	}
	target, _ := git(ctx, repo, "config", "--get", "branch."+name+"."+storyTargetKey)
	return &contracts.StoryBranchCreated{Name: name, Target: target, BaseSHA: sha}
}

// executionRepo returns the repository the task worktrees hang from, without
// fetching: the one of the workspace or, when it names none, the one the
// runner runs in.
func executionRepo(ctx context.Context, repoRoot string, ws *contracts.Workspace) (string, error) {
	repo, _, err := resolveRepo(ctx, repoRoot, ws)
	if err != nil || repo != "" {
		return repo, err
	}
	// An action without repository works on the one the runner runs in.
	top, err := git(ctx, ".", "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("the action names no repository and the runner is not inside one: %w", err)
	}
	return top, nil
}

func headCommit(ctx context.Context, dir string) (string, error) {
	return git(ctx, dir, "rev-parse", "HEAD")
}

// treeOf returns the git tree of commit.
func treeOf(ctx context.Context, dir, commit string) (string, error) {
	return git(ctx, dir, "rev-parse", commit+"^{tree}")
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
// scratch directory. The directory is stable per story because Claude Code
// keys resumable sessions by working directory. base is the commit checked
// out; head is the current tip of the workspace branch, to detect a base
// that became stale. A clean checkout of another repository (the clone of
// an older runner) is recreated.
func prepareReadOnly(ctx context.Context, workdir, repoRoot, storyID string, ws *contracts.Workspace) (dir, base, head string, err error) {
	root := storyDir(workdir, storyID)
	var repo string
	var remote bool
	if ws != nil {
		if repo, remote, err = sourceRepo(ctx, repoRoot, ws); err != nil {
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
		if tip, ok := branchTip(ctx, repo, ws.Branch); ok {
			branchRef = tip
		}
	}
	if base, err = git(ctx, repo, "rev-parse", "--verify", "--quiet", ref+"^{commit}"); err != nil {
		return "", "", "", fmt.Errorf("cannot resolve %q in %s: %w", ref, repo, err)
	}
	if ws.Branch != "" {
		head, _ = git(ctx, repo, "rev-parse", "--verify", "--quiet", branchRef)
	}
	dir = filepath.Join(root, "checkout")
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		if same, _ := sameRepo(ctx, dir, repo); !same {
			if err := dropForeignCheckout(ctx, dir); err != nil {
				return "", "", "", err
			}
		}
	}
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

// dropForeignCheckout removes a planning checkout that belongs to another
// repository, provided it has no changes, and prunes it from that
// repository if it still exists.
func dropForeignCheckout(ctx context.Context, dir string) error {
	dirty, err := dirtyFiles(ctx, dir)
	if err != nil || dirty != "" {
		return fmt.Errorf("planning checkout %s belongs to another repository and has local changes (or cannot be read): remove it by hand\n%s", dir, dirty)
	}
	old, _ := commonDir(ctx, dir)
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if old != "" {
		if _, err := os.Stat(old); err == nil {
			_, _ = git(ctx, old, "worktree", "prune")
		}
	}
	return nil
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

// cloneLocks serializes the fetches of each repository within the runner.
var cloneLocks sync.Map

// sourceRepo returns the local repository of a workspace: RepoPath; or, for
// RepoURL, the main working tree of the repository the runner runs in
// (repoRoot), after checking that its origin is RepoURL and fetching it
// (remote is then true and the remote branches are refs/remotes/origin/*);
// or "" when the workspace names no repository.
func sourceRepo(ctx context.Context, repoRoot string, ws *contracts.Workspace) (repo string, remote bool, err error) {
	repo, remote, err = resolveRepo(ctx, repoRoot, ws)
	if err != nil || !remote {
		return repo, remote, err
	}
	mu, _ := cloneLocks.LoadOrStore(repo, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	defer mu.(*sync.Mutex).Unlock()
	if _, err := git(ctx, repo, "fetch", "--quiet", "--prune", "origin"); err != nil {
		return "", false, fmt.Errorf("fetch %s: %w", gitremote.Sanitize(ws.RepoURL), err)
	}
	return repo, true, nil
}

// resolveRepo is sourceRepo without the fetch. A runner outside a
// repository, or whose origin is not RepoURL, gets a repo_mismatch error.
func resolveRepo(ctx context.Context, repoRoot string, ws *contracts.Workspace) (repo string, remote bool, err error) {
	if ws.RepoPath != "" || ws.RepoURL == "" {
		return ws.RepoPath, false, nil
	}
	want := gitremote.Sanitize(ws.RepoURL)
	if repoRoot == "" {
		return "", false, &deliveryError{"repo_mismatch", fmt.Sprintf("the runner is not inside a git repository: it cannot work on %s", want)}
	}
	root, err := mainWorktree(ctx, repoRoot)
	if err != nil {
		return "", false, &deliveryError{"repo_mismatch", fmt.Sprintf("the runner directory %s is not a git repository: %v", repoRoot, err)}
	}
	origin, err := git(ctx, root, "remote", "get-url", "origin")
	if err != nil {
		return "", false, &deliveryError{"repo_mismatch", fmt.Sprintf("the repository %s has no origin: it should be %s", root, want)}
	}
	if key := gitremote.Key(origin); key == "" || key != gitremote.Key(ws.RepoURL) {
		return "", false, &deliveryError{"repo_mismatch", fmt.Sprintf("origin %s of %s is not %s", gitremote.Sanitize(origin), root, want)}
	}
	return root, true, nil
}

// mainWorktree returns the main working tree of the repository dir belongs
// to (the repository itself when it is bare), so that a runner started in a
// linked worktree also works on the main one.
func mainWorktree(ctx context.Context, dir string) (string, error) {
	common, err := commonDir(ctx, dir)
	if err != nil {
		return "", err
	}
	bare, err := git(ctx, common, "rev-parse", "--is-bare-repository")
	if err != nil {
		return "", err
	}
	if bare == "true" {
		return common, nil
	}
	return filepath.Dir(common), nil
}

// commonDir is the absolute git directory shared by every worktree of the
// repository dir belongs to, with symbolic links resolved.
func commonDir(ctx context.Context, dir string) (string, error) {
	common, err := git(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(common); err == nil {
		common = real
	}
	return filepath.Clean(common), nil
}

// sameRepo reports whether the worktree dir belongs to repo.
func sameRepo(ctx context.Context, dir, repo string) (bool, error) {
	a, err := commonDir(ctx, dir)
	if err != nil {
		return false, err
	}
	b, err := commonDir(ctx, repo)
	if err != nil {
		return false, err
	}
	return a == b, nil
}

// remoteRef maps a branch name of a cloned repository to the ref work should
// start from; other refs (commits, HEAD) are returned unchanged. See
// branchTip.
func remoteRef(ctx context.Context, repo, ref string) string {
	if ref == "" || ref == "HEAD" {
		return ref
	}
	if tip, ok := branchTip(ctx, repo, ref); ok {
		return tip
	}
	return ref
}

// branchTip is the ref holding the tip a branch of a cloned repository has
// to be taken from: the local branch, which is where Forge integrates and
// never pushes, unless it is strictly behind the remote one (someone pushed
// and the local branch was not updated), in which case the remote branch.
// A local branch that is ahead of or has diverged from the remote one wins:
// the integrations of Forge live there, and starting from origin would make
// every new story miss them. ok is false when neither exists.
func branchTip(ctx context.Context, repo, name string) (ref string, ok bool) {
	local, remote := "refs/heads/"+name, "refs/remotes/origin/"+name
	_, errLocal := git(ctx, repo, "rev-parse", "--verify", "--quiet", local)
	_, errRemote := git(ctx, repo, "rev-parse", "--verify", "--quiet", remote)
	switch {
	case errLocal != nil && errRemote != nil:
		return "", false
	case errLocal != nil:
		return remote, true
	case errRemote != nil:
		return local, true
	}
	if _, err := git(ctx, repo, "merge-base", "--is-ancestor", local, remote); err == nil {
		return remote, true
	}
	return local, true
}

// resetWorktree takes the task worktree back to commit before a task
// replanned after a redesign starts over: the commits past it stay under
// refs/forge/abandoned/<task>/<head>, uncommitted changes are dropped. With a
// branch per story it is the worktree of the task, on its own branch, that
// goes back to the published tip of the story; the branch of the story is
// never touched.
func resetWorktree(ctx context.Context, dir, executionID, commit string) error {
	head, err := headCommit(ctx, dir)
	if err != nil {
		return err
	}
	if !sameCommit(head, commit) {
		if _, err := git(ctx, dir, "update-ref", "refs/forge/abandoned/"+executionID+"/"+head, head); err != nil {
			return err
		}
	}
	if _, err := git(ctx, dir, "reset", "--hard", "--quiet", commit); err != nil {
		return err
	}
	_, err = git(ctx, dir, "clean", "-fdq")
	return err
}

// maxBranchAttempts bounds the suffixes createRefAtomic tries.
const maxBranchAttempts = 100

// createRefAtomic creates the branch name in repo at sha, or name_2,
// name_3… when a branch of that name already exists, and returns the name
// created. The creation is one update-ref whose old value is empty, which
// git only accepts when the ref does not exist yet, so a branch is never
// moved by accident. A failure that is not a name collision is returned.
func createRefAtomic(ctx context.Context, repo, name, sha string) (string, error) {
	if !gitname.Valid(name) {
		return "", fmt.Errorf("invalid branch name %q", name)
	}
	for n := 1; n <= maxBranchAttempts; n++ {
		candidate := name
		if n > 1 {
			candidate = fmt.Sprintf("%s_%d", name, n)
		}
		_, err := git(ctx, repo, "update-ref", "refs/heads/"+candidate, sha, "")
		if err == nil {
			return candidate, nil
		}
		// The name is free when it does not resolve: the failure is then
		// something else (a bad sha, a locked repository) and not a collision.
		if _, lookup := git(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+candidate); lookup != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("no free branch name for %s in %d attempts", name, maxBranchAttempts)
}
