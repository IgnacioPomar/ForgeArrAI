package runner

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"dor/internal/gitname"
	"dor/pkg/contracts"
)

// runCleanupStory removes from the local copy what an archived story no
// longer needs (see CleanupStorySpec), without AI and without touching any
// target: the worktrees of its tasks and its planning checkout (what they
// held uncommitted is listed first), the candidate branches of its
// integrations that hold only what the operation made, the agent_ branches
// of its tasks, its hidden refs, and its branches (and those of its legacy
// tasks) once they are contained in their target; a branch of the story that
// is not is kept. What is not the story's is left, with a warning, and so is
// a branch checked out somewhere else. Repeating it finds nothing left to
// remove. Only an action that cannot be run as it was asked is a failure:
// a removal that fails is reported in Errors.
func (w *Worker) runCleanupStory(ctx context.Context, action *contracts.RunnerAction, log *slog.Logger) (contracts.CleanupStoryOutput, error) {
	spec, ws := action.CleanupStory, action.Workspace
	if err := checkCleanupSpec(spec, ws); err != nil {
		return contracts.CleanupStoryOutput{}, err
	}
	repo, err := integrationRepo(ctx, w.cfg.RepoRoot, ws)
	if err != nil {
		return contracts.CleanupStoryOutput{}, workspaceError(err)
	}
	c := &storyCleanup{repo: repo, workdir: w.cfg.Workdir, spec: spec, out: contracts.CleanupStoryOutput{Outcome: contracts.OutcomeCleaned}}
	c.worktrees(ctx)
	c.candidates(ctx)
	c.taskBranches(ctx)
	c.hiddenRefs(ctx)
	c.branches(ctx)
	for _, warning := range c.out.Warnings {
		log.Warn("the cleanup of the story left something behind", "story", spec.StoryID, "warning", warning)
	}
	for _, e := range c.out.Errors {
		log.Error("the cleanup of the story could not remove something", "story", spec.StoryID, "error", e)
	}
	w.hub.Line(PanelTools, cleanupLine(spec, c.out))
	return c.out, nil
}

// checkCleanupSpec rejects a cleanup_story action that lacks what it needs,
// or names something that cannot be the story's.
func checkCleanupSpec(spec *contracts.CleanupStorySpec, ws *contracts.Workspace) error {
	unsupported := func(format string, args ...any) error {
		return &deliveryError{"unsupported_action", fmt.Sprintf(format, args...)}
	}
	switch {
	case spec == nil:
		return unsupported("cleanup_story without its spec")
	case ws == nil:
		return unsupported("cleanup_story without a workspace")
	case gitname.StoryTaskRef(spec.StoryID, "x") == "":
		return unsupported("cleanup_story with an invalid story id %q", spec.StoryID)
	}
	for _, t := range spec.Executions {
		if gitname.AbandonedRef(t, "x") == "" {
			return unsupported("cleanup_story with an invalid execution id %q", t)
		}
	}
	for _, b := range spec.Branches {
		if !gitname.Valid(b.Name) || (b.Target != "" && !gitname.Valid(b.Target)) {
			return unsupported("cleanup_story with an invalid branch %q or target %q", b.Name, b.Target)
		}
	}
	for _, b := range spec.TaskBranches {
		if !gitname.Valid(b) || !(strings.HasPrefix(b, "agent_") || (strings.HasPrefix(b, gitname.Prefix) && strings.Contains(b, gitname.TaskBranchSep))) {
			return unsupported("cleanup_story with %q, which is not the branch of a task", b)
		}
	}
	for _, k := range spec.Candidates {
		if gitname.IntegrationRef(k.OperationID) == "" || k.Ref != gitname.IntegrationRef(k.OperationID) {
			return unsupported("the candidate ref %q is not the one of the operation %q", k.Ref, k.OperationID)
		}
	}
	return nil
}

// storyCleanup is one run of the cleanup of a story in repo.
type storyCleanup struct {
	repo, workdir string
	spec          *contracts.CleanupStorySpec
	out           contracts.CleanupStoryOutput
}

func (c *storyCleanup) cleaned(format string, args ...any) {
	c.out.Cleaned = append(c.out.Cleaned, fmt.Sprintf(format, args...))
}

func (c *storyCleanup) kept(format string, args ...any) {
	c.out.Kept = append(c.out.Kept, fmt.Sprintf(format, args...))
}

func (c *storyCleanup) warn(format string, args ...any) {
	c.out.Warnings = append(c.out.Warnings, fmt.Sprintf(format, args...))
}

func (c *storyCleanup) fail(format string, args ...any) {
	c.out.Errors = append(c.out.Errors, fmt.Sprintf(format, args...))
}

// roots are the directories of the runner that only the story uses: those of
// its tasks and its planning directory.
func (c *storyCleanup) roots() []string {
	roots := storyDirs(c.workdir, c.spec.StoryID)
	for _, t := range c.spec.Executions {
		roots = append(roots, executionDirs(c.workdir, t)...)
	}
	return roots
}

// worktrees removes the worktrees of repo that live under the roots of the
// story, listing first what they held uncommitted, then prunes what git
// still records of worktrees gone and the directories left empty. A
// checkout found there that repo does not know (of another repository) is
// left.
func (c *storyCleanup) worktrees(ctx context.Context) {
	roots := c.roots()
	list, err := git(ctx, c.repo, "worktree", "list", "--porcelain")
	if err != nil {
		c.fail("no se pudieron listar los worktrees de %s: %v", c.repo, err)
		return
	}
	removed := map[string]bool{}
	for _, line := range strings.Split(list, "\n") {
		dir, ok := strings.CutPrefix(line, "worktree ")
		if !ok || !under(dir, roots) {
			continue
		}
		if _, err := os.Stat(dir); err != nil {
			continue // gone: pruned below
		}
		if dirty, err := dirtyFiles(ctx, dir); err != nil {
			c.warn("no se pudo leer el estado de %s antes de quitarlo: %v", dir, err)
		} else if dirty != "" {
			c.warn("%s tenía cambios sin confirmar, que se pierden al quitarlo:\n%s", dir, dirty)
		}
		if _, err := git(ctx, c.repo, "worktree", "remove", "--force", "--force", dir); err != nil {
			c.fail("el worktree %s no se pudo quitar: %v", dir, err)
			continue
		}
		removed[dir] = true
		c.cleaned("worktree %s", dir)
	}
	// The instructions files of its Tasks are the runner's own.
	for _, dir := range storyDirs(c.workdir, c.spec.StoryID) {
		if path := filepath.Join(dir, "instructions"); c.spec.StoryID != "" && isDir(path) {
			if err := os.RemoveAll(path); err != nil {
				c.warn("no se pudo quitar %s: %v", path, err)
			}
		}
	}
	if _, err := git(ctx, c.repo, "worktree", "prune"); err != nil {
		c.warn("git worktree prune falló: %v", err)
	}
	for _, root := range roots {
		c.foreignCheckouts(root)
		removeEmptyDirs(root)
	}
}

// foreignCheckouts warns of the checkouts left under root: they are not
// worktrees of the repository, so they are not the story's to remove.
func (c *storyCleanup) foreignCheckouts(root string) {
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Name() == ".git" {
			c.warn("%s no es un worktree de %s: se deja como está", filepath.Dir(path), c.repo)
			if d.IsDir() {
				return filepath.SkipDir
			}
		}
		return nil
	})
}

// under reports whether dir is one of roots or lies inside one.
func under(dir string, roots []string) bool {
	dir = realPath(dir)
	for _, root := range roots {
		root = realPath(root)
		if rel, err := filepath.Rel(root, dir); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// realPath is path with its symbolic links resolved, as git records the
// paths of worktrees; path itself when it cannot be resolved.
func realPath(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	// A path that no longer exists: resolve its closest existing parent.
	if parent := filepath.Dir(path); parent != path {
		return filepath.Join(realPath(parent), filepath.Base(path))
	}
	return path
}

// removeEmptyDirs removes the directories under root (root included) that
// hold nothing, deepest first. Files are never removed.
func removeEmptyDirs(root string) {
	var dirs []string
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			dirs = append(dirs, path)
		}
		return nil
	})
	for i := len(dirs) - 1; i >= 0; i-- {
		_ = os.Remove(dirs[i]) // fails, as wanted, when it is not empty
	}
}

// candidates removes the candidate branches of the integration operations
// of the story when what they hold is the operation's (dropCandidateBranch).
func (c *storyCleanup) candidates(ctx context.Context) {
	for _, k := range c.spec.Candidates {
		tip, err := git(ctx, c.repo, "rev-parse", "--verify", "--quiet", k.Ref)
		if err != nil {
			continue // already gone
		}
		var known []string
		if k.Candidate != "" {
			known = []string{k.Candidate}
		}
		removed, warning := dropCandidateBranch(ctx, operationFiles{repo: c.repo, op: k.OperationID, candidateRef: k.Ref,
			target: k.Target, story: k.StoryBranch, known: known})
		if removed != "" {
			c.cleaned("rama %s (en %s)", strings.TrimPrefix(k.Ref, "refs/heads/"), short(tip))
			c.out.RemovedBranches = append(c.out.RemovedBranches, strings.TrimPrefix(k.Ref, "refs/heads/"))
		}
		if warning != "" {
			c.warn("%s", warning)
		}
	}
}

// taskBranches removes the agent_ branches of the tasks of the story, and the
// branches of its Tasks with Subtasks that were never merged: those
// the platform recorded and those the runner created for its tasks (marked
// with the execution and the task). A branch marked as another task's, or
// checked out somewhere, is left. Its tip stays in the report.
func (c *storyCleanup) taskBranches(ctx context.Context) {
	names := slices.Clone(c.spec.TaskBranches)
	for _, t := range c.spec.Executions {
		for _, name := range branchesWith(ctx, c.repo, forgeExecutionKey, t) {
			task, _ := git(ctx, c.repo, "config", "--get", "branch."+name+"."+forgeTaskKey)
			parent, _ := git(ctx, c.repo, "config", "--get", "branch."+name+"."+forgeParentKey)
			if (task != "" && strings.HasPrefix(name, "agent_")) || parent != "" {
				names = append(names, name)
			}
		}
	}
	slices.Sort(names)
	for _, name := range slices.Compact(names) {
		if !strings.HasPrefix(name, "agent_") {
			// Only the branch the runner created for a Task of this story's
			// executions, marked as such; the name alone says nothing.
			owner, _ := git(ctx, c.repo, "config", "--get", "branch."+name+"."+forgeExecutionKey)
			if parent, _ := git(ctx, c.repo, "config", "--get", "branch."+name+"."+forgeParentKey); parent == "" || !slices.Contains(c.spec.Executions, owner) {
				if _, err := git(ctx, c.repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+name); err == nil {
					c.warn("la rama %s no está marcada como rama de una Task de esta historia: se deja", name)
				}
				continue
			}
		}
		if owner, _ := git(ctx, c.repo, "config", "--get", "branch."+name+"."+forgeExecutionKey); owner != "" && !slices.Contains(c.spec.Executions, owner) {
			c.warn("la rama %s es de la ejecución %s, no de esta historia: se deja", name, owner)
			continue
		}
		c.dropBranch(ctx, name, "")
	}
}

// dropBranch removes the branch name with its configuration, with
// compare-and-swap on the tip it read, unless it is checked out somewhere.
// why completes the line of the report.
func (c *storyCleanup) dropBranch(ctx context.Context, name, why string) {
	ref := "refs/heads/" + name
	tip, err := git(ctx, c.repo, "rev-parse", "--verify", "--quiet", ref)
	if err != nil {
		return // already gone
	}
	if tree, _ := checkedOutAt(ctx, c.repo, ref); tree != "" {
		c.warn("la rama %s (en %s) está desprotegida en %s: se deja", name, short(tip), tree)
		return
	}
	if _, err := git(ctx, c.repo, "update-ref", "-d", ref, tip); err != nil {
		c.fail("la rama %s no se pudo borrar: %v", name, err)
		return
	}
	_, _ = git(ctx, c.repo, "config", "--remove-section", "branch."+name)
	c.cleaned("rama %s (en %s)%s", name, short(tip), why)
	c.out.RemovedBranches = append(c.out.RemovedBranches, name)
}

// hiddenRefs removes the refs the platform kept for the story
// (refs/forge/stories/<story>/, and refs/forge/ideas/<story>/ from before) and its executions (refs/forge/abandoned/<task>/).
// Their commits stay named in the report.
func (c *storyCleanup) hiddenRefs(ctx context.Context) {
	prefixes := gitname.StoryRefPrefixes(c.spec.StoryID)
	for _, t := range c.spec.Executions {
		prefixes = append(prefixes, gitname.HiddenPrefix+"abandoned/"+t+"/")
	}
	for _, prefix := range prefixes {
		list, err := git(ctx, c.repo, "for-each-ref", "--format=%(objectname) %(refname)", prefix)
		if err != nil {
			c.fail("no se pudieron listar las referencias %s: %v", prefix, err)
			continue
		}
		for _, line := range strings.Split(list, "\n") {
			sha, ref, ok := strings.Cut(line, " ")
			if !ok {
				continue
			}
			if _, err := git(ctx, c.repo, "update-ref", "-d", ref, sha); err != nil {
				c.fail("la referencia %s no se pudo borrar: %v", ref, err)
				continue
			}
			c.cleaned("referencia %s (en %s)", ref, short(sha))
		}
	}
}

// branches removes each branch of the story, and of its legacy tasks, that
// is contained in its target; one that is not keeps the work of the story
// and is kept. Also the branch of the story the runner created for a task
// and the platform never recorded. A branch that is a target, that is
// marked as another task's, or that is checked out somewhere is left.
func (c *storyCleanup) branches(ctx context.Context) {
	list := slices.Clone(c.spec.Branches)
	for _, t := range c.spec.Executions {
		if created := findStoryRef(ctx, c.repo, t); created != nil {
			list = append(list, contracts.CleanupBranch{Name: created.Name, Target: created.Target})
		}
	}
	targets := map[string]bool{}
	for _, b := range list {
		targets[b.Target] = true
	}
	seen := map[string]bool{}
	for _, b := range list {
		if seen[b.Name] {
			continue
		}
		seen[b.Name] = true
		ref := "refs/heads/" + b.Name
		tip, err := git(ctx, c.repo, "rev-parse", "--verify", "--quiet", ref)
		if err != nil {
			continue // already gone
		}
		if targets[b.Name] {
			c.warn("la rama %s es el destino de una rama de la historia: no se toca", b.Name)
			continue
		}
		if owner, _ := git(ctx, c.repo, "config", "--get", "branch."+b.Name+"."+forgeExecutionKey); owner != "" && !slices.Contains(c.spec.Executions, owner) {
			c.warn("la rama %s es de la ejecución %s, no de esta historia: se deja", b.Name, owner)
			continue
		}
		target := c.resolveTarget(ctx, b.Target)
		switch {
		case target == "":
			c.kept("rama %s (en %s): no se encuentra su destino %q, se conserva", b.Name, short(tip), b.Target)
		case !ancestorOf(ctx, c.repo, tip, target):
			c.kept("rama %s (en %s): no está integrada en %s, se conserva", b.Name, short(tip), b.Target)
		default:
			c.dropBranch(ctx, b.Name, ", contenida en "+b.Target)
		}
	}
}

// resolveTarget is the ref of the target branch of a branch of the story: the
// local branch (HEAD: the one checked out in repo), or the remote one of a
// clone; "" when there is none.
func (c *storyCleanup) resolveTarget(ctx context.Context, target string) string {
	if target == "" || target == "HEAD" {
		head, err := git(ctx, c.repo, "symbolic-ref", "-q", "HEAD")
		if err != nil || head == "" {
			return ""
		}
		return head
	}
	for _, ref := range []string{"refs/heads/" + target, "refs/remotes/origin/" + target} {
		if _, err := git(ctx, c.repo, "rev-parse", "--verify", "--quiet", ref+"^{commit}"); err == nil {
			return ref
		}
	}
	return ""
}

// cleanupLine is the panel line of a cleanup_story action.
func cleanupLine(spec *contracts.CleanupStorySpec, out contracts.CleanupStoryOutput) string {
	line := fmt.Sprintf("✔ limpieza de la historia %s: %d elementos eliminados, %d conservados", spec.StoryID, len(out.Cleaned), len(out.Kept))
	if len(out.Warnings) > 0 {
		line += fmt.Sprintf(", %d avisos", len(out.Warnings))
	}
	if len(out.Errors) > 0 {
		line = "✖" + strings.TrimPrefix(line, "✔") + fmt.Sprintf(", %d errores", len(out.Errors))
	}
	return line
}
