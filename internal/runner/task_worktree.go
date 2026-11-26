package runner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"dor/internal/gitname"
	"dor/pkg/contracts"
)

// executionWorkspace is where an agent or tool action of a task runs: the task
// worktree or, with a branch per story, the worktree of the task. It carries
// the branches the runner created and still has to report, and the guard of
// the refs the action must not touch.
type executionWorkspace struct {
	dir string
	// branch is the branch checked out in dir.
	branch      string
	storyBranch *contracts.StoryBranchCreated
	taskBranch  *contracts.TaskBranchCreated
	// guard is set in the worktree of a task: see guardRefs.
	guard *refGuard
	// integration is set in the worktree where the checks of the
	// integration gate run on the candidate of a story.
	integration bool
}

// task reports whether the action runs in the worktree of a task, on a
// branch of its own whose commits are not squashed (or in the worktree of
// its candidate, while it is published).
func (tw *executionWorkspace) task() bool { return tw.guard != nil && !tw.integration }

// prepareExecutionWorkspace returns the workspace of an agent or tool action: the
// worktree of the task with a branch per story, the worktree of the candidate
// of an integration for the checks of its gate, the task worktree
// otherwise.
func prepareExecutionWorkspace(ctx context.Context, workdir, repoRoot, executionID string, ws *contracts.Workspace) (*executionWorkspace, error) {
	if ws != nil && ws.Integration != nil {
		return ensureIntegrationCheckWorktree(ctx, workdir, repoRoot, executionID, ws)
	}
	if ws != nil && ws.StoryBranch && ws.Task != nil && ws.Task.Candidate != "" {
		return ensureCandidateWorktree(ctx, workdir, repoRoot, executionID, ws)
	}
	if ws != nil && ws.StoryBranch && ws.Task != nil {
		return ensureTaskWorktree(ctx, workdir, repoRoot, executionID, ws)
	}
	dir, created, err := ensureExecutionWorktree(ctx, workdir, repoRoot, executionID, ws)
	if err != nil {
		return nil, err
	}
	branch := ws.Branch
	if created != nil {
		branch = created.Name
	}
	return &executionWorkspace{dir: dir, branch: branch, storyBranch: created}, nil
}

// ensureTaskWorktree returns the worktree of the task ws.Task of a task with
// a branch per story, <workdir>/tasks/<task>/units/<n>/worktree, on the branch
// of the task. The first action of the task creates the branch of the story
// (without a worktree: it is never checked out) and the first action of each
// task creates its branch agent_<yyyymmddThhmmss> at the published tip of the
// story; both are reported until the server has recorded them. The refs the
// task must not touch are guarded from here on.
func ensureTaskWorktree(ctx context.Context, workdir, repoRoot, executionID string, ws *contracts.Workspace) (*executionWorkspace, error) {
	repo, err := executionRepo(ctx, repoRoot, ws)
	if err != nil {
		return nil, err
	}
	tw := &executionWorkspace{dir: filepath.Join(taskDir(workdir, executionID, ws.Task.Index), "worktree")}
	story := ws.Branch
	if ws.StoryBaseSHA == "" {
		if tw.storyBranch, err = ensureStoryRef(ctx, repoRoot, executionID, ws); err != nil {
			return nil, err
		}
		story = tw.storyBranch.Name
	} else if _, err := git(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+story); err != nil {
		return nil, fmt.Errorf("the branch of the historia %s is gone from %s", story, repo)
	}
	// A Subtask starts from the branch of its Task, which is the one it is
	// published into; the story is still guarded.
	from, branches := story, []string{story}
	if parent := ws.Task.ParentBranch; parent != "" {
		from, branches = parent, append(branches, parent)
	}
	if tw.branch, tw.taskBranch, err = ensureTaskBranch(ctx, repo, tw.dir, executionID, from, ws.Task); err != nil {
		return nil, err
	}
	if target := targetBranch(ctx, repo, ws.BaseRef); target != "" {
		branches = append(branches, target)
	}
	if tw.guard, err = guardRefs(ctx, repo, tw.dir, tw.branch, executionID, branches...); err != nil {
		return nil, err
	}
	return tw, nil
}

// ensureCandidateWorktree returns the worktree where the checks of the
// publish_unit gate run on the squashed candidate of the task ws.Task:
// <workdir>/tasks/<task>/units/<n>/publish, detached at the candidate, so
// that neither the branch of the task nor the one of the story is checked out
// there. One left at another candidate by an earlier preparation is
// replaced. The checks must not touch the branches of the story, of the task
// or the target either.
func ensureCandidateWorktree(ctx context.Context, workdir, repoRoot, executionID string, ws *contracts.Workspace) (*executionWorkspace, error) {
	repo, err := executionRepo(ctx, repoRoot, ws)
	if err != nil {
		return nil, err
	}
	candidate, err := git(ctx, repo, "rev-parse", "--verify", ws.Task.Candidate+"^{commit}")
	if err != nil {
		return nil, fmt.Errorf("the candidate %s of task %s is not in %s", ws.Task.Candidate, ws.Task.ID, repo)
	}
	dir := filepath.Join(taskDir(workdir, executionID, ws.Task.Index), "publish")
	if err := ensureDetachedWorktree(ctx, repo, dir, candidate, executionID); err != nil {
		return nil, err
	}
	branches := []string{ws.Branch}
	if ws.Task.ParentBranch != "" {
		branches = append(branches, ws.Task.ParentBranch)
	}
	if ws.Task.Branch != "" {
		branches = append(branches, ws.Task.Branch)
	}
	if target := targetBranch(ctx, repo, ws.BaseRef); target != "" {
		branches = append(branches, target)
	}
	tw := &executionWorkspace{dir: dir}
	if tw.guard, err = guardRefs(ctx, repo, dir, "", executionID, branches...); err != nil {
		return nil, err
	}
	return tw, nil
}

// ensureIntegrationCheckWorktree returns the worktree where the checks of
// the integration gate of a story run on its candidate ws.Integration:
// <workdir>/tasks/<task>/integrations/<op>/check, detached at the candidate,
// which must still be the tip of the candidate branch. Neither the candidate
// branch, nor the branch of the story, nor the target may move.
func ensureIntegrationCheckWorktree(ctx context.Context, workdir, repoRoot, executionID string, ws *contracts.Workspace) (*executionWorkspace, error) {
	in := ws.Integration
	if ref := gitname.IntegrationRef(in.OperationID); ref == "" || ref != "refs/heads/"+in.CandidateBranch {
		return nil, &deliveryError{"unsupported_action", fmt.Sprintf("the candidate branch %q is not the one of the integration %q", in.CandidateBranch, in.OperationID)}
	}
	repo, err := executionRepo(ctx, repoRoot, ws)
	if err != nil {
		return nil, err
	}
	candidate, err := git(ctx, repo, "rev-parse", "--verify", in.Candidate+"^{commit}")
	if err != nil {
		return nil, fmt.Errorf("the candidate %s of the integration %s is not in %s", in.Candidate, in.OperationID, repo)
	}
	if tip, err := git(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+in.CandidateBranch); err != nil || (tip != candidate && !ownStateOf(ctx, repo, tip, candidate)) {
		return nil, fmt.Errorf("the candidate branch %s is at %q, not at the candidate %s", in.CandidateBranch, tip, short(candidate))
	}
	dir := filepath.Join(integrationDir(workdir, executionID, in.OperationID), "check")
	if err := ensureDetachedWorktree(ctx, repo, dir, candidate, executionID); err != nil {
		return nil, err
	}
	branches := []string{ws.Branch, in.CandidateBranch}
	if target := targetBranch(ctx, repo, ws.BaseRef); target != "" && target != ws.Branch {
		branches = append(branches, target)
	}
	tw := &executionWorkspace{dir: dir, integration: true}
	if tw.guard, err = guardRefs(ctx, repo, dir, "", executionID, branches...); err != nil {
		return nil, err
	}
	return tw, nil
}

// ensureDetachedWorktree puts in dir a worktree of repo detached at commit,
// where checks run on a commit no branch checked out holds. One left at
// another commit by an earlier preparation is replaced (what it held is
// kept under refs/forge/abandoned/<task>/); one of another repository is an
// error and is left as it is.
func ensureDetachedWorktree(ctx context.Context, repo, dir, commit, executionID string) error {
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		if same, err := sameRepo(ctx, dir, repo); err != nil || !same {
			return fmt.Errorf("candidate worktree %s does not belong to %s: remove it by hand", dir, repo)
		}
		if head, _ := headCommit(ctx, dir); head != commit {
			if err := retireWorktree(ctx, repo, dir, executionID); err != nil {
				return err
			}
		}
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
			return err
		}
		if _, err := git(ctx, repo, "worktree", "add", "--detach", dir, commit); err != nil {
			return err
		}
	}
	return nil
}

// ensureStoryRef returns the branch of the story the runner created for the
// task, creating it from the exact tip of the target the first time (see
// createStoryRef). The repository is fetched only then: it is the only time
// the tip of the target matters.
func ensureStoryRef(ctx context.Context, repoRoot, executionID string, ws *contracts.Workspace) (*contracts.StoryBranchCreated, error) {
	repo, remote, err := sourceRepo(ctx, repoRoot, ws)
	if err != nil {
		return nil, err
	}
	if repo == "" {
		if repo, err = executionRepo(ctx, repoRoot, ws); err != nil {
			return nil, err
		}
	}
	if created := findStoryRef(ctx, repo, executionID); created != nil {
		// Created by an earlier action whose report the server did not
		// receive: report it again.
		return created, nil
	}
	base := ws.BaseRef
	if base == "" {
		base = "HEAD"
	}
	target := base
	if remote {
		base = remoteRef(ctx, repo, base)
	}
	return createStoryRef(ctx, repo, executionID, ws.Branch, base, target, ws.StoryExpectedBase)
}

// findStoryRef returns what createStoryRef kept of the branch of the story of
// executionID that still exists in repo, nil if there is none.
func findStoryRef(ctx context.Context, repo, executionID string) *contracts.StoryBranchCreated {
	for _, name := range branchesWith(ctx, repo, forgeExecutionKey, executionID) {
		if created := recordedStoryRef(ctx, repo, name); created != nil {
			return created
		}
	}
	return nil
}

// branchesWith lists the branches of repo whose configuration sets key to
// value and that exist.
func branchesWith(ctx context.Context, repo, key, value string) []string {
	out, err := git(ctx, repo, "config", "--get-regexp", `^branch\..*\.`+key+`$`)
	if err != nil {
		return nil // none
	}
	var names []string
	for _, line := range strings.Split(out, "\n") {
		k, v, _ := strings.Cut(line, " ")
		name, ok := strings.CutSuffix(strings.TrimPrefix(k, "branch."), "."+key)
		if !ok || v != value {
			continue
		}
		if _, err := git(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+name); err == nil {
			names = append(names, name)
		}
	}
	return names
}

// ensureTaskBranch puts the worktree of task u in dir on the branch of the
// task and returns the branch, with what to report when the server has not
// recorded it yet:
//   - a worktree of the task is reused; it must be on the branch recorded;
//   - a worktree left by a task replanned since is retired: what it held
//     stays on its branch and under refs/forge/abandoned/<task>/;
//   - a recorded branch whose worktree was lost is checked out as it is;
//   - otherwise the branch is created at u.Base, which must be the tip of
//     the branch it starts from: the one of the story, or the one of the
//     Task for a Subtask (its tip when u.Base is empty).
func ensureTaskBranch(ctx context.Context, repo, dir, executionID, from string, u *contracts.WorkspaceTask) (string, *contracts.TaskBranchCreated, error) {
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		if same, err := sameRepo(ctx, dir, repo); err != nil || !same {
			return "", nil, fmt.Errorf("task worktree %s does not belong to %s: remove it by hand", dir, repo)
		}
		head, _ := git(ctx, dir, "symbolic-ref", "--short", "-q", "HEAD")
		owner, _ := git(ctx, repo, "config", "--get", "branch."+head+"."+forgeTaskKey)
		switch {
		case u.Branch != "" && head != u.Branch:
			return "", nil, fmt.Errorf("task worktree %s is on %q, not on the branch of the task %s: put it back by hand", dir, head, u.Branch)
		case u.Branch != "":
			return head, nil, nil
		case head != "" && owner == u.ID:
			base, _ := git(ctx, repo, "config", "--get", "branch."+head+"."+storyBaseKey)
			return head, &contracts.TaskBranchCreated{Name: head, BaseSHA: base}, nil
		}
		if err := retireWorktree(ctx, repo, dir, executionID); err != nil {
			return "", nil, err
		}
	} else if u.Branch != "" {
		if _, err := git(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+u.Branch); err != nil {
			return "", nil, fmt.Errorf("the branch of the task %s is gone from %s", u.Branch, repo)
		}
		if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
			return "", nil, err
		}
		_, err := git(ctx, repo, "worktree", "add", dir, u.Branch)
		return u.Branch, nil, err
	}

	tip, err := git(ctx, repo, "rev-parse", "--verify", "refs/heads/"+from)
	if err != nil {
		return "", nil, fmt.Errorf("the branch %s the task starts from does not resolve: %w", from, err)
	}
	if u.Base != "" && !sameCommit(tip, u.Base) {
		return "", nil, fmt.Errorf("the branch %s the task starts from is at %s, not at its published tip %s", from, short(tip), short(u.Base))
	}
	name, err := createRefAtomic(ctx, repo, gitname.AgentBranchName(time.Now()), tip)
	if err != nil {
		return "", nil, err
	}
	if err := setBranchConfig(ctx, repo, name, map[string]string{storyBaseKey: tip, forgeExecutionKey: executionID, forgeTaskKey: u.ID}); err != nil {
		dropBranch(ctx, repo, name, tip)
		return "", nil, err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		dropBranch(ctx, repo, name, tip)
		return "", nil, err
	}
	if _, err := git(ctx, repo, "worktree", "add", dir, name); err != nil {
		dropBranch(ctx, repo, name, tip)
		return "", nil, err
	}
	return name, &contracts.TaskBranchCreated{Name: name, BaseSHA: tip}, nil
}

// retireWorktree removes the worktree dir of a task that no longer runs, or
// a worktree of checks left at another candidate. Its branch, if any, is
// kept as it is, and what it held uncommitted is first saved
// under refs/forge/abandoned/<task>/ (see discardAltered).
func retireWorktree(ctx context.Context, repo, dir, executionID string) error {
	if head, err := headCommit(ctx, dir); err == nil {
		discardAltered(dir, executionID, head)
	}
	if _, err := git(ctx, repo, "worktree", "remove", "--force", dir); err != nil {
		return fmt.Errorf("retire the worktree %s: %w", dir, err)
	}
	return nil
}

// targetBranch is the branch ref names in repo (HEAD: the branch checked
// out there), "" when it is not a branch.
func targetBranch(ctx context.Context, repo, ref string) string {
	if ref == "" || ref == "HEAD" {
		head, _ := git(ctx, repo, "symbolic-ref", "--short", "-q", "HEAD")
		return head
	}
	if _, err := git(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+ref); err == nil {
		return ref
	}
	return ""
}

// refGuard is what an action in the worktree of a task must leave as it
// found it: the branch of the story and the target branch, every
// remote-tracking branch, the configuration of the remotes, and the branch
// of the task checked out in its worktree. The agents run without
// restrictions, so it is checked after each of them (check).
type refGuard struct {
	repo, dir, branch, executionID string
	branches                       []string
	refs                           map[string]string // ref -> sha
	remotes                        string
}

// guardRefs takes the state check compares with.
func guardRefs(ctx context.Context, repo, dir, branch, executionID string, branches ...string) (*refGuard, error) {
	g := &refGuard{repo: repo, dir: dir, branch: branch, executionID: executionID, branches: branches}
	var err error
	if g.refs, err = g.snapshot(ctx); err != nil {
		return nil, err
	}
	g.remotes = remoteConfig(ctx, repo)
	return g, nil
}

func (g *refGuard) snapshot(ctx context.Context) (map[string]string, error) {
	args := []string{"for-each-ref", "--format=%(refname) %(objectname)", "refs/remotes/"}
	for _, b := range g.branches {
		args = append(args, "refs/heads/"+b)
	}
	out, err := git(ctx, g.repo, args...)
	if err != nil {
		return nil, err
	}
	refs := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if ref, sha, ok := strings.Cut(line, " "); ok {
			refs[ref] = sha
		}
	}
	for _, b := range g.branches {
		// A guarded branch matches itself, not what hangs below its name.
		for ref := range refs {
			if strings.HasPrefix(ref, "refs/heads/"+b+"/") {
				delete(refs, ref)
			}
		}
	}
	return refs, nil
}

// remoteConfig is the configuration of the remotes of repo.
func remoteConfig(ctx context.Context, repo string) string {
	out, _ := git(ctx, repo, "config", "--get-regexp", `^remote\.`)
	return out
}

// check compares the refs with the state taken by guardRefs and restores
// those that changed with a compare-and-swap: a branch moved is kept under
// refs/forge/abandoned/<task>/ first, and one checked out in a worktree is
// left as it is, not to change the files of whoever works there. It returns
// what changed, nil when nothing did. It is independent of the context of
// the action, which may be the reason it stopped.
func (g *refGuard) check() error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	after, err := g.snapshot(ctx)
	if err != nil {
		return fmt.Errorf("cannot read the refs to check them: %v", err)
	}
	var problems []string
	if head, _ := git(ctx, g.dir, "symbolic-ref", "--short", "-q", "HEAD"); head != g.branch {
		problems = append(problems, fmt.Sprintf("the worktree is on %q, not on the branch of the task %s", head, g.branch))
	}
	refs := make([]string, 0, len(g.refs)+len(after))
	for ref := range g.refs {
		refs = append(refs, ref)
	}
	for ref := range after {
		if _, ok := g.refs[ref]; !ok {
			refs = append(refs, ref)
		}
	}
	slices.Sort(refs)
	checkedOut := checkedOutBranches(ctx, g.repo)
	for _, ref := range refs {
		old, now := g.refs[ref], after[ref]
		if old == now {
			continue
		}
		msg := fmt.Sprintf("%s moved from %s to %s", ref, describe(old), describe(now))
		if where, ok := checkedOut[ref]; ok {
			problems = append(problems, msg+fmt.Sprintf(" (left as it is: it is checked out in %s)", where))
			continue
		}
		if err := g.restore(ctx, ref, old, now); err != nil {
			problems = append(problems, msg+fmt.Sprintf(" (could not restore it: %v)", err))
			continue
		}
		problems = append(problems, msg+" (restored)")
	}
	if remotes := remoteConfig(ctx, g.repo); remotes != g.remotes {
		problems = append(problems, "the configuration of the remotes changed (restore it by hand):\n"+remotes)
	}
	if len(problems) == 0 {
		return nil
	}
	return fmt.Errorf("refs the task must not touch changed:\n- %s", strings.Join(problems, "\n- "))
}

// restore puts ref back from now to old (absent when empty), keeping a
// branch tip it drops under refs/forge/abandoned/<task>/.
func (g *refGuard) restore(ctx context.Context, ref, old, now string) error {
	if now != "" && strings.HasPrefix(ref, "refs/heads/") {
		if keep := gitname.AbandonedRef(g.executionID, now); keep != "" {
			if _, err := git(ctx, g.repo, "update-ref", keep, now); err != nil {
				return err
			}
		}
	}
	var err error
	switch {
	case old == "":
		_, err = git(ctx, g.repo, "update-ref", "-d", ref, now)
	case now == "":
		_, err = git(ctx, g.repo, "update-ref", ref, old, "")
	default:
		_, err = git(ctx, g.repo, "update-ref", ref, old, now)
	}
	return err
}

// checkedOutBranches maps every branch checked out in a worktree of repo to
// the worktree.
func checkedOutBranches(ctx context.Context, repo string) map[string]string {
	out, _ := git(ctx, repo, "worktree", "list", "--porcelain")
	branches := map[string]string{}
	path := ""
	for _, line := range strings.Split(out, "\n") {
		if p, ok := strings.CutPrefix(line, "worktree "); ok {
			path = p
		} else if ref, ok := strings.CutPrefix(line, "branch "); ok {
			branches[ref] = path
		}
	}
	return branches
}

func describe(sha string) string {
	if sha == "" {
		return "nothing"
	}
	return short(sha)
}

// ownStateOf reports whether tip is another state of the operation that made
// candidate: the first parent of the merge (the target tip, where a later
// resolver attempt leaves the branch) or another merge of the same two tips.
// A person may have accepted an earlier attempt, and the publication moves the
// branch to it (IntegrationPublishSpec.RepointCandidateRef); the guard keeps
// the branch where it is meanwhile.
func ownStateOf(ctx context.Context, repo, tip, candidate string) bool {
	cp, err := git(ctx, repo, "rev-list", "--parents", "-n", "1", candidate)
	f := strings.Fields(cp)
	if err != nil || len(f) != 3 || tip == "" {
		return false
	}
	if tip == f[1] {
		return true
	}
	tp, err := git(ctx, repo, "rev-list", "--parents", "-n", "1", tip)
	g := strings.Fields(tp)
	return err == nil && len(g) == 3 && g[1] == f[1] && g[2] == f[2]
}
