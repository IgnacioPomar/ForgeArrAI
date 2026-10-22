package runner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"strings"

	"dor/internal/gitname"
	"dor/pkg/contracts"
)

// runSyncTarget brings the target branch into the branch of the story before a
// correction task starts, without AI and without pushing (see
// SyncTargetSpec). The merge is computed with git merge-tree and committed
// with commit-tree, so it needs no worktree; the story moves with
// compare-and-swap (advanceBranch) from the expected tip, and the target
// never moves. A merge that stops on conflicts, a story that moved and a
// branch that cannot move are outcomes; only an action that cannot be run as
// it was asked is a failure.
func (w *Worker) runSyncTarget(ctx context.Context, action *contracts.RunnerAction, log *slog.Logger) (contracts.SyncTargetOutput, error) {
	spec, ws := action.SyncTarget, action.Workspace
	if err := checkSyncSpec(spec, ws); err != nil {
		return contracts.SyncTargetOutput{}, err
	}
	repo, err := integrationRepo(ctx, w.cfg.RepoRoot, ws)
	if err != nil {
		return contracts.SyncTargetOutput{}, workspaceError(err)
	}
	out, err := (syncOp{repo: repo, spec: spec}).run(ctx)
	if err != nil {
		return out, workspaceError(err)
	}
	for _, warning := range out.Warnings {
		log.Warn("the sync of the target left something behind", "operation", spec.OperationID, "warning", warning)
	}
	w.hub.Line(PanelTools, syncLine(spec, out))
	return out, nil
}

func checkSyncSpec(spec *contracts.SyncTargetSpec, ws *contracts.Workspace) error {
	unsupported := func(format string, args ...any) error {
		return &deliveryError{"unsupported_action", fmt.Sprintf(format, args...)}
	}
	switch {
	case spec == nil:
		return unsupported("sync_target without its spec")
	case ws == nil:
		return unsupported("sync_target without a workspace")
	case spec.OperationID == "" || spec.ExpectedTip == "":
		return unsupported("sync_target without operation or expected tip")
	case !gitname.Valid(spec.StoryBranch) || !gitname.Valid(spec.Target):
		return unsupported("sync_target with an invalid story branch %q or target %q", spec.StoryBranch, spec.Target)
	case spec.StoryBranch == spec.Target:
		return unsupported("sync_target of the branch %q into itself", spec.Target)
	}
	return nil
}

// syncOp is one sync_target action on repo.
type syncOp struct {
	repo string
	spec *contracts.SyncTargetSpec
}

func (s syncOp) run(ctx context.Context) (contracts.SyncTargetOutput, error) {
	var out contracts.SyncTargetOutput
	tip, err := git(ctx, s.repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+s.spec.StoryBranch)
	if err != nil {
		return out, invalidPublication("the branch of the historia %s is not in %s", s.spec.StoryBranch, s.repo)
	}
	targetTip, err := git(ctx, s.repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+s.spec.Target)
	if err != nil {
		return out, invalidPublication("the target branch %s is not in %s", s.spec.Target, s.repo)
	}
	out.StoryTip, out.TargetTip = tip, targetTip
	expected, err := git(ctx, s.repo, "rev-parse", "--verify", s.spec.ExpectedTip+"^{commit}")
	if err != nil {
		return out, invalidPublication("the published tip of the historia %s is not in %s", s.spec.ExpectedTip, s.repo)
	}
	if tip != expected {
		if s.syncedBy(ctx, tip, expected) {
			// An earlier attempt whose result was lost.
			return s.synced(ctx, out, tip)
		}
		out.Outcome = contracts.OutcomeStoryMoved
		out.Reason = fmt.Sprintf("la rama de la historia %s está en %s, no en su punta publicada %s: no se toca", s.spec.StoryBranch, short(tip), short(expected))
		return out, nil
	}
	if _, err := git(ctx, s.repo, "merge-base", "--is-ancestor", targetTip, tip); err == nil {
		if out.StoryTree, err = treeOf(ctx, s.repo, tip); err != nil {
			return out, err
		}
		out.Outcome = contracts.OutcomeNoChanges
		out.Reason = fmt.Sprintf("la rama de la historia ya contiene %s en %s: no hay nada que traer", s.spec.Target, short(targetTip))
		return out, nil
	}
	tree, conflicts, err := mergeTree(ctx, s.repo, tip, targetTip)
	if err != nil {
		return out, err
	}
	if len(conflicts) > 0 {
		out.Outcome, out.Conflicts = contracts.OutcomeConflicts, conflicts
		out.Reason = fmt.Sprintf("traer %s a %s se detiene en %d archivo(s) en conflicto: no se toca nada", s.spec.Target, s.spec.StoryBranch, len(conflicts))
		return out, nil
	}
	candidate, err := s.commit(ctx, tip, targetTip, tree)
	if err != nil {
		return out, err
	}
	moved, why, err := advanceBranch(ctx, s.repo, s.spec.StoryBranch, tip, candidate)
	switch {
	case err != nil:
		return out, err
	case moved:
		now, _ := git(ctx, s.repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+s.spec.StoryBranch)
		if now == candidate {
			break // moved there by an earlier attempt
		}
		out.Outcome, out.StoryTip, out.Reason = contracts.OutcomeStoryMoved, now, why
		return out, nil
	case why != "":
		out.Outcome, out.Reason = contracts.OutcomeBlocked, why
		return out, nil
	}
	return s.synced(ctx, out, candidate)
}

// synced completes the output of a story that is at the merge commit.
func (s syncOp) synced(ctx context.Context, out contracts.SyncTargetOutput, candidate string) (contracts.SyncTargetOutput, error) {
	tree, err := treeOf(ctx, s.repo, candidate)
	if err != nil {
		return out, err
	}
	out.Outcome, out.Candidate, out.CandidateTree, out.StoryTip, out.StoryTree = contracts.OutcomeSynced, candidate, tree, candidate, tree
	if parents, err := git(ctx, s.repo, "rev-list", "--parents", "-n", "1", candidate); err == nil {
		if f := strings.Fields(parents); len(f) == 3 {
			out.TargetTip = f[2]
		}
	}
	return out, nil
}

// syncedBy reports whether tip is the merge commit an earlier attempt of this
// operation made on expected: its first parent is expected and it carries the
// trailer of the operation.
func (s syncOp) syncedBy(ctx context.Context, tip, expected string) bool {
	parents, err := git(ctx, s.repo, "rev-list", "--parents", "-n", "1", tip)
	if err != nil {
		return false
	}
	if f := strings.Fields(parents); len(f) != 3 || f[1] != expected {
		return false
	}
	body, err := git(ctx, s.repo, "log", "-1", "--format=%B", tip)
	return err == nil && strings.Contains(body, "Forge-Operation: "+s.spec.OperationID+"\n")
}

// commit creates the merge commit: tree, parents (the story, then the target)
// and the message. The author and the dates are those of the tip of the
// story, and it is never signed, so the same tips give the same commit.
func (s syncOp) commit(ctx context.Context, tip, targetTip, tree string) (string, error) {
	who, err := git(ctx, s.repo, "log", "-1", "--date=raw", "--format=%an%x00%ae%x00%ad%x00%cn%x00%ce%x00%cd", tip)
	if err != nil {
		return "", err
	}
	f := strings.Split(who, "\x00")
	if len(f) != 6 {
		return "", fmt.Errorf("cannot read the author of %s: %q", tip, who)
	}
	env := []string{"GIT_AUTHOR_NAME=" + f[0], "GIT_AUTHOR_EMAIL=" + f[1], "GIT_AUTHOR_DATE=" + f[2],
		"GIT_COMMITTER_NAME=" + f[3], "GIT_COMMITTER_EMAIL=" + f[4], "GIT_COMMITTER_DATE=" + f[5]}
	var b strings.Builder
	fmt.Fprintf(&b, "Merge branch '%s' into %s\n\n", s.spec.Target, s.spec.StoryBranch)
	for _, t := range [][2]string{
		{"Forge-Story", s.spec.StoryID}, {"Forge-Operation", s.spec.OperationID},
		{"Forge-Sync-Target", s.spec.Target}, {"Forge-Target-Tip", targetTip},
	} {
		if t[1] != "" {
			fmt.Fprintf(&b, "%s: %s\n", t[0], t[1])
		}
	}
	return gitInput(ctx, s.repo, env, b.String(), "commit-tree", "--no-gpg-sign", "-p", tip, "-p", targetTip, "-F", "-", tree)
}

// mergeTree merges theirs into ours without touching any worktree: the tree
// of a clean merge, or the paths that stop it.
func mergeTree(ctx context.Context, repo, ours, theirs string) (tree string, conflicts []contracts.IntegrationConflict, err error) {
	cmd := exec.CommandContext(ctx, "git", "merge-tree", "--write-tree", "--no-messages", "--name-only", ours, theirs)
	cmd.Dir = repo
	raw, runErr := cmd.Output()
	var exit *exec.ExitError
	if runErr != nil && !(errors.As(runErr, &exit) && exit.ExitCode() == 1) {
		return "", nil, fmt.Errorf("git merge-tree %s %s: %w", short(ours), short(theirs), runErr)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if lines[0] == "" {
		return "", nil, fmt.Errorf("git merge-tree %s %s wrote no tree", short(ours), short(theirs))
	}
	if runErr == nil {
		return lines[0], nil, nil
	}
	for _, path := range lines[1:] {
		if path = strings.TrimSpace(path); path != "" {
			conflicts = append(conflicts, contracts.IntegrationConflict{Path: path, Kind: "content", Code: "UU"})
		}
	}
	if len(conflicts) == 0 {
		conflicts = append(conflicts, contracts.IntegrationConflict{Path: "(sin nombre)", Kind: "content", Code: "UU"})
	}
	return lines[0], conflicts, nil
}

// syncLine is the panel line of a sync_target action.
func syncLine(spec *contracts.SyncTargetSpec, out contracts.SyncTargetOutput) string {
	switch out.Outcome {
	case contracts.OutcomeSynced:
		return fmt.Sprintf("✔ %s traído a %s: merge %s (destino en %s)", spec.Target, spec.StoryBranch, short(out.Candidate), short(out.TargetTip))
	case contracts.OutcomeNoChanges:
		return "✔ sin cambios: " + out.Reason
	}
	return "✖ sincronización no hecha (" + out.Outcome + "): " + out.Reason
}
