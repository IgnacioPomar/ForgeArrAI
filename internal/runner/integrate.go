package runner

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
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
// branch, a base that moved), leave the task branch in the repository with
// the reason. Only real problems (an unreadable repository, a worktree that
// is not the delivery) are failures.
//
// A checked integration splits it in two phases (see IntegratePrepare): the
// prepared candidate stays on the task branch, in its worktree, to be
// checked there, and advance only moves the base if it did not move since.
func (w *Worker) runIntegrate(ctx context.Context, action *contracts.RunnerAction, log *slog.Logger) (contracts.IntegrateOutput, error) {
	spec, ws := action.Integrate, action.Workspace
	if ws == nil {
		return contracts.IntegrateOutput{}, &deliveryError{"workspace", "action has no workspace"}
	}
	want := spec.Commit
	switch spec.Phase {
	case "", contracts.IntegratePrepare:
	case contracts.IntegrateAdvance:
		if spec.Candidate == "" || spec.ExpectedBase == "" {
			return contracts.IntegrateOutput{}, &deliveryError{"unsupported_action", "advance without candidate or expected base"}
		}
		want = spec.Candidate
	default:
		return contracts.IntegrateOutput{}, &deliveryError{"unsupported_action", fmt.Sprintf("unknown integrate phase %q", spec.Phase)}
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
	if want != "" && !sameCommit(head, want) {
		return contracts.IntegrateOutput{}, &deliveryError{"workspace", fmt.Sprintf("worktree HEAD %s is not the commit to integrate %s", head, want)}
	}
	if dirty, err := dirtyFiles(ctx, dir); err != nil || dirty != "" {
		return contracts.IntegrateOutput{}, &deliveryError{"workspace", "worktree has uncommitted changes:\n" + dirty}
	}

	in := integration{repo: repo, dir: dir, branch: ws.Branch, base: strings.TrimPrefix(spec.TargetBranch, "refs/heads/")}
	var out contracts.IntegrateOutput
	switch spec.Phase {
	case contracts.IntegratePrepare:
		out, err = in.prepare(ctx)
	case contracts.IntegrateAdvance:
		out, err = in.advanceTo(ctx, spec.ExpectedBase, head)
	default:
		out, err = in.run(ctx)
	}
	if err != nil {
		return out, workspaceError(err)
	}
	if out.Moved {
		w.hub.Line(PanelTools, integrationLine(out))
		return out, nil
	}
	out.Reason = unitsReason(out, spec.Units)
	if spec.Units > 0 && out.Commits != spec.Units {
		log.Warn("the task branch does not have one commit per unit", "branch", ws.Branch, "commits", out.Commits, "units", spec.Units)
	}
	if out.Outcome == contracts.OutcomeIntegrated {
		// The task branch stays (branch mode) or is already on the base
		// (commit mode): the worktree is no longer needed. A prepared
		// candidate keeps both, to be checked and then advanced.
		if _, err := git(ctx, repo, "worktree", "remove", dir); err != nil {
			log.Warn("task worktree not removed", "dir", dir, "error", err)
		}
		if out.Mode == contracts.IntegrateModeCommit {
			if _, err := git(ctx, repo, "update-ref", "-d", "refs/heads/"+ws.Branch, out.Commit); err != nil {
				log.Warn("task branch not deleted", "branch", ws.Branch, "error", err)
			}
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
	switch {
	case out.Moved:
		return fmt.Sprintf("✖ la base se movió a %s: el candidato %s no se integra (sin push)", short(out.BaseTip), short(out.Candidate))
	case out.Outcome == contracts.OutcomePrepared:
		return fmt.Sprintf("✔ candidato %s preparado sobre %s, pendiente de comprobar", short(out.Candidate), short(out.BaseTip))
	case out.Mode == contracts.IntegrateModeCommit:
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

// run is the one-shot integration: prepare and advance right away, with no
// checks in between. A base that moves in between leaves the branch.
func (in integration) run(ctx context.Context) (contracts.IntegrateOutput, error) {
	out, err := in.prepare(ctx)
	if err != nil || out.Outcome != contracts.OutcomePrepared {
		return out, err
	}
	adv, err := in.advanceTo(ctx, out.BaseTip, out.Candidate)
	if err != nil {
		return adv, err
	}
	if adv.Moved {
		adv.Outcome, adv.Mode, adv.Moved, adv.BaseTip = contracts.OutcomeIntegrated, contracts.IntegrateModeBranch, false, ""
	}
	return adv, nil
}

// prepare rebases the single commit of the task branch on the current tip
// of the base, in the task worktree, and leaves the base where it is. The
// result is the candidate (the same commit when the base did not move) and
// the tip it is on, or the branch mode with the reason when the task cannot
// be integrated as one commit.
func (in integration) prepare(ctx context.Context) (contracts.IntegrateOutput, error) {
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
	// A base that cannot move is known now: checking a candidate for it
	// would be in vain.
	if why, err := in.blocked(ctx); err != nil || why != "" {
		if err != nil {
			return out, err
		}
		return asBranch(why)
	}

	tip, err := git(ctx, in.repo, "rev-parse", "--verify", "--quiet", baseRef)
	if err != nil {
		return out, err
	}
	parent, err := git(ctx, in.dir, "rev-parse", "HEAD~1")
	if err != nil {
		return out, err
	}
	if parent != tip {
		if _, err := git(ctx, in.dir, "rebase", "--quiet", "--onto", tip, "HEAD~1"); err != nil {
			_, _ = git(ctx, in.dir, "rebase", "--abort")
			return asBranch(fmt.Sprintf("conflicto al rebasar sobre %s", in.base))
		}
	}
	candidate, err := headCommit(ctx, in.dir)
	if err != nil {
		return out, err
	}
	if out.PatchID, err = patchID(ctx, in.dir, candidate); err != nil {
		return out, err
	}
	if out.CommitPatchID, err = patchID(ctx, in.dir, head); err != nil {
		return out, err
	}
	out.Outcome, out.Mode, out.Reason = contracts.OutcomePrepared, contracts.IntegrateModeCommit, ""
	out.Commit, out.Candidate, out.BaseTip = candidate, candidate, tip
	return out, nil
}

// advanceTo moves the base from expected to candidate, a single commit on
// top of expected, with compare-and-swap: a base that is no longer at
// expected is left untouched (Moved), and nothing is rebased again.
func (in integration) advanceTo(ctx context.Context, expected, candidate string) (contracts.IntegrateOutput, error) {
	out := contracts.IntegrateOutput{Outcome: contracts.OutcomeIntegrated, Mode: contracts.IntegrateModeBranch, Branch: in.branch, Commit: candidate, Candidate: candidate, Commits: 1}
	local, _, ok, err := in.baseRefs(ctx)
	if err != nil {
		return out, err
	}
	if !ok {
		return out, fmt.Errorf("la base %q no es una rama", in.base)
	}
	// update-ref does not check that the move is a fast-forward: the
	// candidate must be exactly one commit on the expected tip.
	parents, err := git(ctx, in.repo, "rev-list", "--parents", "-n", "1", candidate)
	if err != nil {
		return out, err
	}
	if fields := strings.Fields(parents); len(fields) != 2 || fields[1] != expected {
		return out, fmt.Errorf("el candidato %s no es un único commit sobre %s", short(candidate), short(expected))
	}
	moved, why, err := in.advance(ctx, expected, candidate)
	if err != nil {
		return out, err
	}
	switch {
	case why == "":
		out.Mode, out.BaseTip = contracts.IntegrateModeCommit, candidate
	case moved:
		out.Outcome, out.Mode, out.Moved, out.Reason = contracts.OutcomeBaseMoved, "", true, why
		if out.BaseTip, err = git(ctx, in.repo, "rev-parse", "--verify", "--quiet", local); err != nil {
			return out, err
		}
	default:
		out.Reason = why
	}
	return out, nil
}

// patchID is the git patch-id --stable of commit: the same for the same
// change whatever its parent, empty for a commit without changes.
func patchID(ctx context.Context, dir, commit string) (string, error) {
	diff, err := git(ctx, dir, "diff-tree", "-p", "--no-color", "--full-index", "--no-commit-id", commit)
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, "git", "patch-id", "--stable")
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(diff + "\n")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git patch-id --stable: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	id, _, _ := strings.Cut(strings.TrimSpace(stdout.String()), " ")
	return id, nil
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

// blocked says why the base cannot move: it is checked out in a tree with
// uncommitted changes. Untracked files do not block a fast-forward unless
// it would overwrite them, and then merge refuses.
func (in integration) blocked(ctx context.Context) (string, error) {
	tree, err := in.checkedOut(ctx, "refs/heads/"+in.base)
	if err != nil || tree == "" {
		return "", err
	}
	dirty, err := git(ctx, tree, "status", "--porcelain", "--untracked-files=no")
	if err != nil {
		return "", err
	}
	if dirty != "" {
		return fmt.Sprintf("%s está desprotegida en %s con cambios sin confirmar", in.base, tree), nil
	}
	return "", nil
}

// advance moves the base from old to next by fast-forward: with merge
// --ff-only in the worktree that has it checked out (only if that tree is
// clean and its HEAD is old), or atomically with update-ref otherwise. why
// says why it did not move; moved reports that the base was no longer old.
func (in integration) advance(ctx context.Context, old, next string) (moved bool, why string, err error) {
	local := "refs/heads/" + in.base
	tree, err := in.checkedOut(ctx, local)
	if err != nil {
		return false, "", err
	}
	if tree != "" {
		if why, err := in.blocked(ctx); err != nil || why != "" {
			return false, why, err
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
