package runner

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"dor/pkg/contracts"
)

// runIntegrate brings a delivered task into its base branch in the runner
// repository, without AI and without pushing. A single commit is rebased on
// the local base branch, which then moves forward only by fast-forward; the
// task branch and worktree are removed. Several commits, or anything that
// prevents the commit mode (conflict, dirty tree, a base that is not a
// branch, a base that keeps moving), leave the task branch in the repository
// with the reason. Only real problems (an unreadable repository, a worktree
// that is not the delivery) are failures.
func (w *Worker) runIntegrate(ctx context.Context, action *contracts.RunnerAction, log *slog.Logger) (contracts.IntegrateOutput, error) {
	spec, ws := action.Integrate, action.Workspace
	if ws == nil {
		return contracts.IntegrateOutput{}, &deliveryError{"workspace", "action has no workspace"}
	}
	repo, err := taskRepo(ctx, w.cfg.RepoRoot, ws)
	if err != nil {
		return contracts.IntegrateOutput{}, workspaceError(err)
	}
	if repo, err = mainWorktree(ctx, repo); err != nil {
		return contracts.IntegrateOutput{}, workspaceError(err)
	}
	// Without its worktree and branch there is nothing left to integrate:
	// creating them again would start from the base.
	dir := filepath.Join(w.cfg.Workdir, "tasks", action.TaskID, "worktree")
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		if _, err := git(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+ws.Branch); err != nil {
			return contracts.IntegrateOutput{}, &deliveryError{"workspace", fmt.Sprintf("task branch %s not found in %s", ws.Branch, repo)}
		}
	}
	if dir, err = ensureWorktree(ctx, w.cfg.Workdir, w.cfg.RepoRoot, action.TaskID, ws); err != nil {
		return contracts.IntegrateOutput{}, workspaceError(err)
	}
	head, err := headCommit(ctx, dir)
	if err != nil {
		return contracts.IntegrateOutput{}, workspaceError(err)
	}
	if spec.Commit != "" && !sameCommit(head, spec.Commit) {
		return contracts.IntegrateOutput{}, &deliveryError{"workspace", fmt.Sprintf("worktree HEAD %s is not the commit to integrate %s", head, spec.Commit)}
	}
	if dirty, err := dirtyFiles(ctx, dir); err != nil || dirty != "" {
		return contracts.IntegrateOutput{}, &deliveryError{"workspace", "worktree has uncommitted changes:\n" + dirty}
	}

	in := integration{repo: repo, dir: dir, branch: ws.Branch, base: strings.TrimPrefix(spec.TargetBranch, "refs/heads/")}
	out, err := in.run(ctx)
	if err != nil {
		return out, workspaceError(err)
	}
	out.Reason = unitsReason(out, spec.Units)
	if spec.Units > 0 && out.Commits != spec.Units {
		log.Warn("the task branch does not have one commit per unit", "branch", ws.Branch, "commits", out.Commits, "units", spec.Units)
	}
	// The task branch stays (branch mode) or is already on the base (commit
	// mode): the worktree is no longer needed.
	if _, err := git(ctx, repo, "worktree", "remove", dir); err != nil {
		log.Warn("task worktree not removed", "dir", dir, "error", err)
	}
	if out.Mode == contracts.IntegrateModeCommit {
		if _, err := git(ctx, repo, "update-ref", "-d", "refs/heads/"+ws.Branch, out.Commit); err != nil {
			log.Warn("task branch not deleted", "branch", ws.Branch, "error", err)
		}
	}
	w.hub.Line(PanelTools, integrationLine(out))
	return out, nil
}

// unitsReason explains the branch mode of a task with several units of
// development, and a number of commits that is not one per unit.
func unitsReason(out contracts.IntegrateOutput, units int) string {
	reason := out.Reason
	if units > 1 && out.Mode == contracts.IntegrateModeBranch && reason == "" {
		reason = fmt.Sprintf("%d unidades de desarrollo, un commit por unidad: la rama queda pendiente de integrar a mano", units)
	}
	if units > 0 && out.Commits != units {
		if reason != "" {
			reason += "; "
		}
		reason += fmt.Sprintf("aviso: %d commits para %d unidades", out.Commits, units)
	}
	return reason
}

func integrationLine(out contracts.IntegrateOutput) string {
	if out.Mode == contracts.IntegrateModeCommit {
		return fmt.Sprintf("✔ integrado en la rama base local como %s (sin push)", short(out.Commit))
	}
	line := fmt.Sprintf("✔ rama %s con %d commits (sin push)", out.Branch, out.Commits)
	if out.Reason != "" {
		line += ": " + out.Reason
	}
	return line
}

// integration is one integrate action: the task worktree dir on branch, to
// be integrated into the local branch base of repo.
type integration struct {
	repo, dir, branch, base string
}

func (in integration) run(ctx context.Context) (contracts.IntegrateOutput, error) {
	head, err := headCommit(ctx, in.dir)
	if err != nil {
		return contracts.IntegrateOutput{}, err
	}
	out := contracts.IntegrateOutput{Outcome: contracts.OutcomeIntegrated, Mode: contracts.IntegrateModeBranch, Branch: in.branch, Commit: head}
	asBranch := func(reason string) (contracts.IntegrateOutput, error) {
		out.Reason = reason
		if tip, err := headCommit(ctx, in.dir); err == nil {
			out.Commit = tip
		}
		return out, nil
	}

	baseRef, remoteBase, ok, err := in.baseRefs(ctx)
	if err != nil {
		return out, err
	}
	if !ok {
		return asBranch(fmt.Sprintf("la base %q no es una rama", in.base))
	}
	// The task commits: those of the branch on neither the local base nor
	// the remote one it may have started from.
	count := []string{"rev-list", "--count", "HEAD", "^" + baseRef}
	if remoteBase != "" {
		count = append(count, "^"+remoteBase)
	}
	n, err := git(ctx, in.dir, count...)
	if err != nil {
		return out, err
	}
	if out.Commits, err = strconv.Atoi(n); err != nil {
		return out, fmt.Errorf("rev-list --count: %q", n)
	}
	switch {
	case out.Commits == 0:
		return asBranch("sin commits")
	case out.Commits > 1:
		return asBranch("")
	}
	if _, err := git(ctx, in.dir, "rev-parse", "--verify", "--quiet", "HEAD^2"); err == nil {
		return asBranch("el commit es un merge")
	}

	// One retry when the base moves between the rebase and its update.
	var reason string
	for range 2 {
		old, err := git(ctx, in.repo, "rev-parse", "--verify", "--quiet", baseRef)
		if err != nil {
			return out, err
		}
		if _, err := git(ctx, in.dir, "rebase", "--quiet", "--onto", old, "HEAD~1"); err != nil {
			_, _ = git(ctx, in.dir, "rebase", "--abort")
			return asBranch(fmt.Sprintf("conflicto al rebasar sobre %s", in.base))
		}
		next, err := headCommit(ctx, in.dir)
		if err != nil {
			return out, err
		}
		moved, why, err := in.advance(ctx, old, next)
		if err != nil {
			return out, err
		}
		if why == "" {
			out.Mode, out.Commit, out.Reason = contracts.IntegrateModeCommit, next, ""
			return out, nil
		}
		reason = why
		if !moved {
			break
		}
	}
	return asBranch(reason)
}

// baseRefs resolves the base: the local branch, created from the remote one
// when it does not exist yet. remote is the remote branch, if any. ok is
// false when the base is not a branch (HEAD, a commit, a tag).
func (in integration) baseRefs(ctx context.Context) (local, remote string, ok bool, err error) {
	if in.base == "" || in.base == "HEAD" {
		return "", "", false, nil
	}
	local = "refs/heads/" + in.base
	if _, err := git(ctx, in.repo, "check-ref-format", local); err != nil {
		return "", "", false, nil
	}
	if sha, err := git(ctx, in.repo, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+in.base); err == nil {
		remote = "refs/remotes/origin/" + in.base
		if _, err := git(ctx, in.repo, "rev-parse", "--verify", "--quiet", local); err != nil {
			// The empty old value only creates the branch if it is absent.
			if _, err := git(ctx, in.repo, "update-ref", local, sha, ""); err != nil {
				return "", "", false, err
			}
		}
	}
	if _, err := git(ctx, in.repo, "rev-parse", "--verify", "--quiet", local); err != nil {
		return "", "", false, nil
	}
	return local, remote, true, nil
}

// advance moves the base from old to next by fast-forward: with merge
// --ff-only in the worktree that has it checked out (only if that tree is
// clean), or atomically with update-ref otherwise. why says why it did not
// move; moved reports that the base was no longer old (worth a retry).
func (in integration) advance(ctx context.Context, old, next string) (moved bool, why string, err error) {
	local := "refs/heads/" + in.base
	tree, err := in.checkedOut(ctx, local)
	if err != nil {
		return false, "", err
	}
	if tree != "" {
		// Untracked files do not block a fast-forward unless it would
		// overwrite them, and then merge refuses.
		dirty, err := git(ctx, tree, "status", "--porcelain", "--untracked-files=no")
		if err != nil {
			return false, "", err
		}
		if dirty != "" {
			return false, fmt.Sprintf("%s está desprotegida en %s con cambios sin confirmar", in.base, tree), nil
		}
		if cur, err := headCommit(ctx, tree); err != nil {
			return false, "", err
		} else if cur != old {
			return true, fmt.Sprintf("%s se movió durante la integración", in.base), nil
		}
		if _, err := git(ctx, tree, "merge", "--quiet", "--ff-only", next); err != nil {
			return in.movedSince(ctx, local, old, fmt.Sprintf("no se pudo avanzar %s en %s: %v", in.base, tree, err))
		}
		return false, "", nil
	}
	if _, err := git(ctx, in.repo, "update-ref", local, next, old); err != nil {
		return in.movedSince(ctx, local, old, fmt.Sprintf("no se pudo avanzar %s: %v", in.base, err))
	}
	return false, "", nil
}

func (in integration) movedSince(ctx context.Context, ref, old, why string) (bool, string, error) {
	cur, err := git(ctx, in.repo, "rev-parse", "--verify", "--quiet", ref)
	if err != nil {
		return false, "", err
	}
	if cur != old {
		return true, fmt.Sprintf("%s se movió durante la integración", in.base), nil
	}
	return false, why, nil
}

// checkedOut returns the worktree that has ref checked out, or "".
func (in integration) checkedOut(ctx context.Context, ref string) (string, error) {
	list, err := git(ctx, in.repo, "worktree", "list", "--porcelain")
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
