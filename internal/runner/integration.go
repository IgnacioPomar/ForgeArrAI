package runner

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"dor/internal/gitname"
	"dor/pkg/contracts"
)

// runIntegrationPrepare prepares the candidate of the integration of an
// story into its target branch, without AI and without pushing (see
// IntegrationPrepareSpec): the candidate branch forge/integrations/<op> is
// created at the tip of the target and, in its own worktree, receives the
// merge --no-ff of the story, always a merge commit of two parents. Neither
// the target nor the story move. A story already contained in the target, or
// whose merge leaves the tree of the target as it was, has nothing to
// integrate; a merge that stops on conflicts is left in the worktree, with
// the conflicts in its index, for whoever resolves them; any other problem
// is an operational error with the diagnostic of git, and what the attempt
// created is removed. Only an action that cannot be run as it was asked (an
// invalid spec, a repository it cannot read, a worktree that is not the
// candidate's) is a failure.
func (w *Worker) runIntegrationPrepare(ctx context.Context, action *contracts.RunnerAction, log *slog.Logger) (contracts.IntegrationPrepareOutput, error) {
	spec, ws := action.IntegrationPrepare, action.Workspace
	if err := checkIntegrationSpec(spec, ws); err != nil {
		return contracts.IntegrationPrepareOutput{}, err
	}
	repo, err := integrationRepo(ctx, w.cfg.RepoRoot, ws)
	if err != nil {
		return contracts.IntegrationPrepareOutput{}, workspaceError(err)
	}
	dir := integrationDir(w.cfg.Workdir, action.ExecutionID, spec.OperationID)
	m := candidateMerge{repo: repo, spec: spec, executionID: action.ExecutionID,
		dir: filepath.Join(dir, "candidate"), checkDir: filepath.Join(dir, "check")}
	out, err := m.prepare(ctx)
	if err != nil {
		return out, workspaceError(err)
	}
	for _, warning := range out.Warnings {
		log.Warn("the preparation of the integration left something behind", "operation", spec.OperationID, "warning", warning)
	}
	w.hub.Line(PanelTools, integrationPrepareLine(spec, out))
	return out, nil
}

// checkIntegrationSpec rejects an integration_prepare action that lacks what
// it needs. The candidate branch is the one of the operation, and the title
// the first and only line of the merge commit.
func checkIntegrationSpec(spec *contracts.IntegrationPrepareSpec, ws *contracts.Workspace) error {
	unsupported := func(format string, args ...any) error {
		return &deliveryError{"unsupported_action", fmt.Sprintf(format, args...)}
	}
	switch {
	case spec == nil:
		return unsupported("integration_prepare without its spec")
	case ws == nil:
		return unsupported("integration_prepare without a workspace")
	case spec.OperationID == "" || spec.StoryTip == "":
		return unsupported("integration_prepare without operation or story tip")
	case gitname.IntegrationRef(spec.OperationID) == "" || spec.CandidateRef != gitname.IntegrationRef(spec.OperationID):
		return unsupported("the candidate ref %q is not the one of the operation %q", spec.CandidateRef, spec.OperationID)
	case !gitname.Valid(spec.StoryBranch) || !gitname.Valid(spec.Target) || spec.Target == "HEAD":
		return unsupported("integration_prepare with an invalid story branch %q or target %q", spec.StoryBranch, spec.Target)
	case strings.TrimSpace(spec.Title) == "" || strings.ContainsAny(spec.Title, "\r\n"):
		return unsupported("the title of the integration must be one line that is not empty: %q", spec.Title)
	}
	return nil
}

// integrationDir is where the worktrees of the integration operation op of a
// task live: candidate, on the candidate branch, and check, detached at the
// candidate for the checks of its gate.
func integrationDir(workdir, executionID, op string) string {
	return filepath.Join(executionDir(workdir, executionID), "integrations", op)
}

// candidateMerge is one integration_prepare action on repo: the worktree of
// the candidate branch, and the one where the checks of its gate run.
type candidateMerge struct {
	repo, executionID string
	spec              *contracts.IntegrationPrepareSpec
	dir, checkDir     string
}

// branch is the candidate branch, without refs/heads/.
func (m candidateMerge) branch() string {
	return strings.TrimPrefix(m.spec.CandidateRef, "refs/heads/")
}

// prepare creates the candidate and leaves the target and the story where
// they are. Repeated for the same operation, it reuses the candidate while
// it is the merge of the same tips, and reports again the conflicts of a
// merge left in the middle.
func (m candidateMerge) prepare(ctx context.Context) (contracts.IntegrationPrepareOutput, error) {
	out := contracts.IntegrationPrepareOutput{CandidateRef: m.spec.CandidateRef}
	story, err := git(ctx, m.repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+m.spec.StoryBranch)
	if err != nil {
		return m.fail(ctx, out, fmt.Sprintf("la rama de la historia %s no está en %s", m.spec.StoryBranch, m.repo), ""), nil
	}
	out.StoryTip = story
	if !sameCommit(story, m.spec.StoryTip) {
		out.Outcome = contracts.OutcomeStoryMoved
		out.Reason = fmt.Sprintf("la rama de la historia %s está en %s, no en su punta lista para integrar %s: no se toca", m.spec.StoryBranch, short(story), short(m.spec.StoryTip))
		return out, nil
	}
	target, why, err := m.target(ctx)
	if err != nil {
		return out, err
	}
	if why != "" {
		return m.fail(ctx, out, why, ""), nil
	}
	if out.TargetTip, err = git(ctx, m.repo, "rev-parse", "--verify", target); err != nil {
		return out, err
	}
	if out.StoryTree, err = treeOf(ctx, m.repo, story); err != nil {
		return out, err
	}
	if out.TargetTree, err = treeOf(ctx, m.repo, out.TargetTip); err != nil {
		return out, err
	}
	if ancestorOf(ctx, m.repo, story, out.TargetTip) {
		out.Outcome = contracts.OutcomeNoChanges
		out.Reason = fmt.Sprintf("la historia en %s ya está contenida en %s (%s): no hay nada que integrar", short(story), m.spec.Target, short(out.TargetTip))
		m.discard(ctx, &out)
		return out, nil
	}
	out.MergeBase, _ = git(ctx, m.repo, "merge-base", out.TargetTip, story)
	out.FastForward = ancestorOf(ctx, m.repo, out.TargetTip, story)

	if candidate, ok := m.existing(ctx, out.TargetTip, story); ok {
		return m.prepared(ctx, out, candidate)
	}
	conflicts, err := m.candidateAt(ctx, out.TargetTip, story)
	if err != nil {
		return out, err
	}
	if len(conflicts) > 0 {
		// A merge an earlier attempt left in conflict: reported again,
		// untouched.
		return m.conflicted(out, conflicts, ""), nil
	}
	return m.merge(ctx, out, story)
}

// target resolves the local target branch, created from the remote one the
// story may have started from when it does not exist yet. why says why the
// target cannot be integrated into.
func (m candidateMerge) target(ctx context.Context) (ref, why string, err error) {
	local := "refs/heads/" + m.spec.Target
	if _, err := git(ctx, m.repo, "check-ref-format", local); err != nil {
		return "", fmt.Sprintf("el destino %q no es un nombre de rama", m.spec.Target), nil
	}
	if _, err := git(ctx, m.repo, "rev-parse", "--verify", "--quiet", local); err == nil {
		return local, "", nil
	}
	if sha, err := git(ctx, m.repo, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+m.spec.Target); err == nil {
		// The empty old value only creates the branch if it is absent.
		if _, err := git(ctx, m.repo, "update-ref", local, sha, ""); err != nil {
			return "", "", err
		}
		return local, "", nil
	}
	return "", fmt.Sprintf("el destino %s no es una rama de %s", m.spec.Target, m.repo), nil
}

// existing returns the candidate an earlier attempt of the operation
// prepared for the same tips: the candidate branch at a merge commit whose
// parents are exactly the target tip and the story tip, with its worktree, if
// it has one, clean at it.
func (m candidateMerge) existing(ctx context.Context, targetTip, story string) (string, bool) {
	cur, err := git(ctx, m.repo, "rev-parse", "--verify", "--quiet", m.spec.CandidateRef)
	if err != nil {
		return "", false
	}
	parents, err := git(ctx, m.repo, "rev-list", "--parents", "-n", "1", cur)
	if err != nil || parents != strings.Join([]string{cur, targetTip, story}, " ") {
		return "", false
	}
	if _, err := os.Stat(filepath.Join(m.dir, ".git")); err == nil {
		head, herr := headCommit(ctx, m.dir)
		dirty, derr := dirtyFiles(ctx, m.dir)
		if herr != nil || derr != nil || head != cur || dirty != "" {
			return "", false
		}
	}
	return cur, true
}

// candidateAt puts the candidate branch at the target tip, checked out clean
// in the worktree of the candidate: created atomically the first time,
// taken back to the tip when an earlier attempt left it elsewhere (what its
// worktree held is kept under refs/forge/abandoned/<task>/ first). A merge
// of the same tips left in conflict by an earlier attempt is not touched:
// its conflicts are returned.
func (m candidateMerge) candidateAt(ctx context.Context, targetTip, story string) ([]contracts.IntegrationConflict, error) {
	ref, branch := m.spec.CandidateRef, m.branch()
	cur, _ := git(ctx, m.repo, "rev-parse", "--verify", "--quiet", ref)
	if _, err := os.Stat(filepath.Join(m.dir, ".git")); err == nil {
		if same, err := sameRepo(ctx, m.dir, m.repo); err != nil || !same {
			return nil, fmt.Errorf("the candidate worktree %s does not belong to %s: remove it by hand", m.dir, m.repo)
		}
		if head, _ := git(ctx, m.dir, "symbolic-ref", "--short", "-q", "HEAD"); head != branch {
			return nil, fmt.Errorf("the candidate worktree %s is on %q, not on the candidate branch %s: put it back or remove it by hand", m.dir, head, branch)
		}
		if merging, _ := git(ctx, m.dir, "rev-parse", "--verify", "--quiet", "MERGE_HEAD"); merging != "" {
			if merging == story && cur == targetTip {
				if conflicts, err := unmergedPaths(ctx, m.dir); err == nil && len(conflicts) > 0 {
					return conflicts, nil
				}
			}
			_, _ = git(ctx, m.dir, "merge", "--abort")
		}
		if head, _ := headCommit(ctx, m.dir); head != targetTip || dirtyOrUnknown(ctx, m.dir) {
			discardAltered(m.dir, m.executionID, targetTip)
			if head, err := headCommit(ctx, m.dir); err != nil || head != targetTip || dirtyOrUnknown(ctx, m.dir) {
				return nil, fmt.Errorf("the candidate worktree %s could not be taken back to %s", m.dir, short(targetTip))
			}
		}
	} else {
		switch cur {
		case "":
			if _, err := git(ctx, m.repo, "update-ref", ref, targetTip, ""); err != nil {
				return nil, err
			}
		case targetTip:
		default:
			// A candidate of other tips: the branch belongs to the
			// operation, it is moved with compare-and-swap.
			if _, err := git(ctx, m.repo, "update-ref", ref, targetTip, cur); err != nil {
				return nil, err
			}
		}
		if err := os.MkdirAll(filepath.Dir(m.dir), 0o755); err != nil {
			return nil, err
		}
		// A worktree of the branch whose directory is gone still holds it.
		_, _ = git(ctx, m.repo, "worktree", "prune")
		if _, err := git(ctx, m.repo, "worktree", "add", "--quiet", m.dir, branch); err != nil {
			return nil, err
		}
	}
	return nil, setBranchConfig(ctx, m.repo, branch, map[string]string{forgeExecutionKey: m.executionID, forgeOperationKey: m.spec.OperationID})
}

// merge runs the merge --no-ff of the story on the candidate branch, at the
// target tip, without committing, and tells its outcome (without hooks,
// rerere or signing: the platform makes the commit, the gate checks it): a merge in
// conflict is left as it is, a merge that git refuses for another reason
// is an operational error, and a merge that changes nothing is no change.
// Otherwise the merge commit is the candidate.
func (m candidateMerge) merge(ctx context.Context, out contracts.IntegrationPrepareOutput, story string) (contracts.IntegrationPrepareOutput, error) {
	said, err := gitCombined(ctx, m.dir, "-c", "rerere.enabled=false", "-c", "merge.conflictStyle=diff3", "-c", "core.hooksPath=/dev/null",
		"merge", "--no-ff", "--no-commit", "--no-edit", story)
	if err != nil {
		if conflicts, cerr := unmergedPaths(ctx, m.dir); cerr == nil && len(conflicts) > 0 {
			return m.conflicted(out, conflicts, conflictLines(said)), nil
		}
		return m.fail(ctx, out, fmt.Sprintf("git no pudo fusionar %s en %s", m.spec.StoryBranch, m.spec.Target), tail(said, 4096)), nil
	}
	if merging, _ := git(ctx, m.dir, "rev-parse", "--verify", "--quiet", "MERGE_HEAD"); merging != story {
		return m.fail(ctx, out, fmt.Sprintf("git no dejó en curso el merge de %s en %s", short(story), m.spec.Target), tail(said, 4096)), nil
	}
	tree, err := git(ctx, m.dir, "write-tree")
	if err != nil {
		return m.fail(ctx, out, "no se pudo escribir el árbol del merge", err.Error()), nil
	}
	if tree == out.TargetTree {
		_, _ = git(ctx, m.dir, "merge", "--abort")
		out.Outcome = contracts.OutcomeNoChanges
		out.Reason = fmt.Sprintf("el merge de la historia en %s deja su árbol como estaba (%s): no hay nada que integrar", m.spec.Target, short(tree))
		m.discard(ctx, &out)
		return out, nil
	}
	if _, err := gitInput(ctx, m.dir, nil, m.message(out), "-c", "commit.gpgSign=false", "-c", "core.hooksPath=/dev/null",
		"commit", "--quiet", "--no-verify", "--cleanup=verbatim", "-F", "-"); err != nil {
		return m.fail(ctx, out, "no se pudo crear el commit de merge de la candidata", err.Error()), nil
	}
	candidate, err := headCommit(ctx, m.dir)
	if err != nil {
		return out, err
	}
	if got, err := treeOf(ctx, m.dir, candidate); err != nil || got != tree {
		return out, fmt.Errorf("the merge commit %s does not have the merged tree %s", short(candidate), short(tree))
	}
	return m.prepared(ctx, out, candidate)
}

// prepared reports candidate, which must be a merge of exactly the target
// tip (first parent) and the story tip (second) on the candidate branch. The
// worktree where the merge was made is no longer needed and is removed:
// the candidate branch is then checked out nowhere, so the guard of the
// checks of its gate can put it back if one of them moved it.
func (m candidateMerge) prepared(ctx context.Context, out contracts.IntegrationPrepareOutput, candidate string) (contracts.IntegrationPrepareOutput, error) {
	parents, err := git(ctx, m.repo, "rev-list", "--parents", "-n", "1", candidate)
	if err != nil {
		return out, err
	}
	if parents != strings.Join([]string{candidate, out.TargetTip, out.StoryTip}, " ") {
		return out, fmt.Errorf("the candidate %s is not the merge of %s and %s: its parents are %q", short(candidate), short(out.TargetTip), short(out.StoryTip), parents)
	}
	if tip, err := git(ctx, m.repo, "rev-parse", "--verify", "--quiet", m.spec.CandidateRef); err != nil || tip != candidate {
		return out, fmt.Errorf("the candidate branch %s is not at the candidate %s", m.branch(), short(candidate))
	}
	if out.CandidateTree, err = treeOf(ctx, m.repo, candidate); err != nil {
		return out, err
	}
	removed, warning := removeOwnWorktree(ctx, m.repo, m.dir, m.executionID)
	if removed {
		out.Cleaned = append(out.Cleaned, m.dir)
		_, _ = git(ctx, m.repo, "worktree", "prune")
	}
	if warning != "" {
		out.Warnings = append(out.Warnings, warning)
	}
	out.Outcome, out.Candidate = contracts.OutcomePrepared, candidate
	return out, nil
}

// conflicted reports a merge that stopped on conflicts, left in the
// worktree of the candidate.
func (m candidateMerge) conflicted(out contracts.IntegrationPrepareOutput, conflicts []contracts.IntegrationConflict, said string) contracts.IntegrationPrepareOutput {
	out.Outcome, out.Conflicts, out.Worktree, out.Diagnostics = contracts.OutcomeConflicts, conflicts, m.dir, said
	paths := make([]string, 0, len(conflicts))
	for _, c := range conflicts {
		paths = append(paths, c.Path+" ("+c.Kind+")")
	}
	out.Reason = fmt.Sprintf("el merge de %s en %s se detuvo con %d conflictos: %s", m.spec.StoryBranch, m.spec.Target, len(conflicts), strings.Join(paths, ", "))
	return out
}

// fail reports an operational error: the candidate branch and its
// worktrees, as far as the attempt created them, are removed.
func (m candidateMerge) fail(ctx context.Context, out contracts.IntegrationPrepareOutput, reason, diagnostics string) contracts.IntegrationPrepareOutput {
	out.Outcome, out.Reason, out.Diagnostics = contracts.OutcomeOperationalError, reason, diagnostics
	m.discard(ctx, &out)
	return out
}

// message is the message of the merge commit: the title as it is, one line,
// and the trailers that tie it to the story, the operation and the tips it
// merges.
func (m candidateMerge) message(out contracts.IntegrationPrepareOutput) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(m.spec.Title) + "\n\n")
	for _, t := range [][2]string{
		{"Forge-Story", m.spec.StoryID}, {"Forge-Operation", m.spec.OperationID}, {"Forge-Story-Branch", m.spec.StoryBranch},
		{"Forge-Story-Tip", out.StoryTip}, {"Forge-Target", m.spec.Target}, {"Forge-Target-Tip", out.TargetTip},
	} {
		if t[1] != "" {
			fmt.Fprintf(&b, "%s: %s\n", t[0], t[1])
		}
	}
	return b.String()
}

// discard removes the worktrees of the operation and its candidate branch,
// which only the operation uses (see discardOperation). What a worktree held
// uncommitted is listed in a warning and kept under
// refs/forge/abandoned/<task>/ first; what is not the operation's to remove
// is left.
func (m candidateMerge) discard(ctx context.Context, out *contracts.IntegrationPrepareOutput) {
	cleaned, warnings := discardOperation(ctx, operationFiles{repo: m.repo, executionID: m.executionID, op: m.spec.OperationID, dir: filepath.Dir(m.dir),
		candidateRef: m.spec.CandidateRef, target: m.spec.Target, story: m.spec.StoryBranch})
	out.Cleaned, out.Warnings = append(out.Cleaned, cleaned...), append(out.Warnings, warnings...)
}

// removeOwnWorktree removes the worktree dir of repo, if there is one and it
// belongs to the repository. Its uncommitted changes are listed in the
// warning and kept under refs/forge/abandoned/<task>/ before.
func removeOwnWorktree(ctx context.Context, repo, dir, executionID string) (removed bool, warning string) {
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		return false, ""
	}
	if same, err := sameRepo(ctx, dir, repo); err != nil || !same {
		return false, fmt.Sprintf("%s no pertenece a %s: se deja como está", dir, repo)
	}
	if dirty, err := dirtyFiles(ctx, dir); err == nil && dirty != "" {
		warning = fmt.Sprintf("%s tenía cambios sin confirmar, guardados en refs/forge/abandoned/%s/:\n%s", dir, executionID, dirty)
		if head, err := headCommit(ctx, dir); err == nil {
			if saved, err := saveAltered(ctx, dir, head); err == nil {
				_, _ = git(ctx, dir, "update-ref", "refs/forge/abandoned/"+executionID+"/"+saved, saved)
			}
		}
	}
	if _, err := git(ctx, repo, "worktree", "remove", "--force", dir); err != nil {
		return false, strings.TrimSpace(warning + "\n" + fmt.Sprintf("%s no se pudo quitar: %v", dir, err))
	}
	return true, warning
}

// unmergedPaths lists the conflicts left in the index of the worktree dir,
// by path, with their kind.
func unmergedPaths(ctx context.Context, dir string) ([]contracts.IntegrationConflict, error) {
	status, err := git(ctx, dir, "status", "--porcelain=v2", "-z", "--untracked-files=no")
	if err != nil {
		return nil, err
	}
	var out []contracts.IntegrationConflict
	tokens := strings.Split(status, "\x00")
	for i := 0; i < len(tokens); i++ {
		switch tok := tokens[i]; {
		case strings.HasPrefix(tok, "2 "):
			i++ // the original path of a rename or copy follows
		case strings.HasPrefix(tok, "u "):
			// u <XY> <sub> <m1> <m2> <m3> <mW> <h1> <h2> <h3> <path>
			f := strings.SplitN(tok, " ", 11)
			if len(f) != 11 {
				continue
			}
			out = append(out, contracts.IntegrationConflict{Path: f[10], Code: f[1], Kind: conflictKind(ctx, dir, f[1], f[8], f[9])})
		}
	}
	return out, nil
}

// conflictKind classifies an unmerged path by its XY code and, for one both
// sides changed or added, by whether its versions are binary.
func conflictKind(ctx context.Context, dir, code, ours, theirs string) string {
	switch code {
	case "UU", "AA":
		if binaryBlob(ctx, dir, ours) || binaryBlob(ctx, dir, theirs) {
			return contracts.ConflictBinary
		}
		if code == "AA" {
			return contracts.ConflictAddAdd
		}
		return contracts.ConflictContent
	case "UD", "DU":
		return contracts.ConflictModifyDelete
	}
	return contracts.ConflictRename // AU, UA, DD
}

// binaryBlob tells a binary blob the way git does: a NUL byte in its first
// 8000 bytes.
func binaryBlob(ctx context.Context, dir, sha string) bool {
	if strings.Trim(sha, "0") == "" {
		return false
	}
	content, err := git(ctx, dir, "cat-file", "blob", sha)
	if err != nil {
		return false
	}
	return strings.IndexByte(content[:min(len(content), 8000)], 0) >= 0
}

// conflictLines keeps the lines of the output of a merge that tell a
// conflict.
func conflictLines(said string) string {
	var keep []string
	for _, line := range strings.Split(said, "\n") {
		if strings.HasPrefix(line, "CONFLICT") || strings.HasPrefix(line, "warning:") {
			keep = append(keep, line)
		}
	}
	return strings.Join(keep, "\n")
}

// ancestorOf reports whether a is an ancestor of (or is) b.
func ancestorOf(ctx context.Context, repo, a, b string) bool {
	_, err := git(ctx, repo, "merge-base", "--is-ancestor", a, b)
	return err == nil
}

// dirtyOrUnknown reports a worktree with uncommitted changes, or whose state
// cannot be read.
func dirtyOrUnknown(ctx context.Context, dir string) bool {
	dirty, err := dirtyFiles(ctx, dir)
	return err != nil || dirty != ""
}

// gitCombined runs a git command in dir and returns what it wrote to stdout
// and stderr, trimmed, whether it failed or not.
func gitCombined(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var b bytes.Buffer
	cmd.Stdout, cmd.Stderr = &b, &b
	err := cmd.Run()
	if err != nil {
		err = fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(b.String()), err
}

// integrationPrepareLine is the panel line of an integration_prepare action.
func integrationPrepareLine(spec *contracts.IntegrationPrepareSpec, out contracts.IntegrationPrepareOutput) string {
	switch out.Outcome {
	case contracts.OutcomePrepared:
		return fmt.Sprintf("✔ candidata %s: merge %s de %s en %s (%s), pendiente de comprobar; %s no se mueve (sin push)",
			short(out.Candidate), strings.TrimPrefix(spec.CandidateRef, "refs/heads/"), spec.StoryBranch, spec.Target, short(out.TargetTip), spec.Target)
	case contracts.OutcomeNoChanges:
		return "✔ integración sin cambios: " + out.Reason
	case contracts.OutcomeConflicts:
		return "✖ integración en conflicto: " + out.Reason
	}
	return "✖ integración no preparada: " + out.Reason
}

// forgeOperationKey, under branch.<name>., marks the candidate branch with
// the integration operation it belongs to.
const forgeOperationKey = "forge-operation"

// integrationRepo is the main worktree of the repository of an action of
// the integration of a story, where its branches and worktrees live.
func integrationRepo(ctx context.Context, repoRoot string, ws *contracts.Workspace) (string, error) {
	repo, err := executionRepo(ctx, repoRoot, ws)
	if err != nil {
		return "", err
	}
	return mainWorktree(ctx, repo)
}

// runIntegrationPublish publishes the checked candidate of an integration
// operation into its target branch, without AI and without pushing (see
// IntegrationPublishSpec). The target advances from the tip the candidate
// was merged on to exactly the candidate, with compare-and-swap
// (advanceBranch), only while the target, the branch of the story and the
// candidate branch are where the candidate was checked: when one moved
// nothing is published (stale), unless the target already contains the story
// some other way (no changes). A target checked out with uncommitted changes
// blocks it, touching nothing. A target that already holds the candidate is
// integrated without publishing again, so repeating it is harmless (an
// earlier attempt whose result was lost). Once the operation ends, its
// candidate branch and worktrees are removed: the merge, if it was
// published, is in the target. Only an action that cannot be run as it was
// asked (an invalid spec, a candidate that is not the merge of its tips) is
// a failure.
func (w *Worker) runIntegrationPublish(ctx context.Context, action *contracts.RunnerAction, log *slog.Logger) (contracts.IntegrationPublishOutput, error) {
	spec, ws := action.IntegrationPublish, action.Workspace
	if err := checkPublishIntegrationSpec(spec, ws); err != nil {
		return contracts.IntegrationPublishOutput{}, err
	}
	repo, err := integrationRepo(ctx, w.cfg.RepoRoot, ws)
	if err != nil {
		return contracts.IntegrationPublishOutput{}, workspaceError(err)
	}
	p := candidatePublication{repo: repo, executionID: action.ExecutionID, spec: spec, dir: integrationDir(w.cfg.Workdir, action.ExecutionID, spec.OperationID)}
	out, err := p.publish(ctx)
	if err != nil {
		return out, workspaceError(err)
	}
	for _, warning := range out.Warnings {
		log.Warn("the publication of the integration left something behind", "operation", spec.OperationID, "warning", warning)
	}
	w.hub.Line(PanelTools, integrationPublishLine(spec, out))
	return out, nil
}

// checkPublishIntegrationSpec rejects an integration_publish action that
// lacks what it needs.
func checkPublishIntegrationSpec(spec *contracts.IntegrationPublishSpec, ws *contracts.Workspace) error {
	unsupported := func(format string, args ...any) error {
		return &deliveryError{"unsupported_action", fmt.Sprintf(format, args...)}
	}
	switch {
	case spec == nil:
		return unsupported("integration_publish without its spec")
	case ws == nil:
		return unsupported("integration_publish without a workspace")
	case spec.OperationID == "" || spec.Candidate == "" || spec.StoryTip == "" || spec.TargetTip == "":
		return unsupported("integration_publish without operation, candidate, story tip or target tip")
	case gitname.IntegrationRef(spec.OperationID) == "" || spec.CandidateRef != gitname.IntegrationRef(spec.OperationID):
		return unsupported("the candidate ref %q is not the one of the operation %q", spec.CandidateRef, spec.OperationID)
	case !gitname.Valid(spec.StoryBranch) || !gitname.Valid(spec.Target) || spec.Target == "HEAD":
		return unsupported("integration_publish with an invalid story branch %q or target %q", spec.StoryBranch, spec.Target)
	}
	return nil
}

// candidatePublication is one integration_publish action on repo; dir is
// where the worktrees of the operation live (integrationDir).
type candidatePublication struct {
	repo, executionID string
	spec              *contracts.IntegrationPublishSpec
	dir               string
}

// publish advances the target to the candidate if nothing moved since it was
// checked, and finds out what an earlier attempt did.
func (p candidatePublication) publish(ctx context.Context) (contracts.IntegrationPublishOutput, error) {
	out := contracts.IntegrationPublishOutput{Candidate: p.spec.Candidate}
	candidate, targetTip, storyTip, err := p.resolve(ctx)
	if err != nil {
		return out, err
	}
	out.Candidate = candidate
	target := "refs/heads/" + p.spec.Target
	tip, err := git(ctx, p.repo, "rev-parse", "--verify", "--quiet", target)
	if err != nil {
		return p.stale(ctx, out, fmt.Sprintf("el destino %s ya no es una rama de %s: la candidata no se publica", p.spec.Target, p.repo)), nil
	}
	out.TargetTip = tip
	out.StoryTip, _ = git(ctx, p.repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+p.spec.StoryBranch)
	if ancestorOf(ctx, p.repo, candidate, tip) {
		// An earlier attempt advanced it and its result was lost: it is
		// not published again.
		out.Outcome, out.AlreadyIntegrated = contracts.OutcomeIntegrated, true
		return p.finish(ctx, out), nil
	}
	switch {
	case tip != targetTip && ancestorOf(ctx, p.repo, storyTip, tip):
		out.Outcome = contracts.OutcomeNoChanges
		out.Reason = fmt.Sprintf("%s se movió de %s a %s, que ya contiene la historia en %s: no queda nada que integrar", p.spec.Target, short(targetTip), short(tip), short(storyTip))
		return p.finish(ctx, out), nil
	case tip != targetTip:
		return p.stale(ctx, out, fmt.Sprintf("el destino %s se movió de %s a %s desde que se preparó la candidata %s: hay que regenerarla",
			p.spec.Target, short(targetTip), short(tip), short(candidate))), nil
	case out.StoryTip != storyTip:
		return p.stale(ctx, out, fmt.Sprintf("la rama de la historia %s %s, no en la punta %s que fusiona la candidata: hay que regenerarla",
			p.spec.StoryBranch, refAt(out.StoryTip), short(storyTip))), nil
	}
	if cur, _ := git(ctx, p.repo, "rev-parse", "--verify", "--quiet", p.spec.CandidateRef); cur != candidate {
		if !p.repointCandidate(ctx, cur, candidate, targetTip, storyTip) {
			return p.stale(ctx, out, fmt.Sprintf("la rama candidata %s %s, no en la candidata comprobada %s: hay que regenerarla",
				strings.TrimPrefix(p.spec.CandidateRef, "refs/heads/"), refAt(cur), short(candidate))), nil
		}
		out.Warnings = append(out.Warnings, fmt.Sprintf("la rama candidata %s estaba %s y se llevó a la resolución aceptada %s",
			strings.TrimPrefix(p.spec.CandidateRef, "refs/heads/"), refAt(cur), short(candidate)))
	}
	moved, why, err := advanceBranch(ctx, p.repo, p.spec.Target, targetTip, candidate)
	switch {
	case err != nil:
		return out, err
	case moved:
		now, err := git(ctx, p.repo, "rev-parse", "--verify", "--quiet", target)
		if err != nil {
			return out, err
		}
		out.TargetTip = now
		if ancestorOf(ctx, p.repo, candidate, now) {
			out.Outcome = contracts.OutcomeIntegrated
			return p.finish(ctx, out), nil
		}
		return p.stale(ctx, out, fmt.Sprintf("el destino %s se movió a %s mientras avanzaba a la candidata %s: hay que regenerarla", p.spec.Target, short(now), short(candidate))), nil
	case why != "":
		out.Outcome, out.Reason = contracts.OutcomeBlocked, why+": no se toca nada; la candidata sigue lista para publicarse"
		return out, nil
	}
	if now, err := git(ctx, p.repo, "rev-parse", "--verify", "--quiet", target); err != nil || now != candidate {
		return out, fmt.Errorf("the target %s is at %q after advancing it to the candidate %s", p.spec.Target, now, short(candidate))
	}
	out.Outcome, out.TargetTip = contracts.OutcomeIntegrated, candidate
	return p.finish(ctx, out), nil
}

// repointCandidate puts the candidate branch at candidate when a person
// accepted a resolution (spec.RepointCandidateRef) and the branch stands at
// another state of the operation: the target tip, where the resolver leaves
// it to start an attempt, or the merge of the same tips another attempt
// committed. The branch moves with compare-and-swap, once the worktree of the
// candidate (which may hold the merge in progress of another attempt) is
// removed. It reports whether the branch is at candidate now.
func (p candidatePublication) repointCandidate(ctx context.Context, cur, candidate, targetTip, storyTip string) bool {
	if !p.spec.RepointCandidateRef || cur == "" {
		return false
	}
	return repointCandidateRef(ctx, p.repo, p.executionID, filepath.Join(p.dir, "candidate"), p.spec.CandidateRef, cur, candidate, targetTip, storyTip) == nil
}

// repointCandidateRef moves the candidate branch ref from cur to candidate
// with compare-and-swap, after removing the worktree dir of the candidate.
// cur may be empty (the branch is created), the target tip, or a merge of the
// same two tips: anything else is not a state of the operation and stays.
func repointCandidateRef(ctx context.Context, repo, executionID, dir, ref, cur, candidate, targetTip, storyTip string) error {
	if cur != "" && cur != targetTip {
		parents, err := git(ctx, repo, "rev-list", "--parents", "-n", "1", cur)
		if err != nil || parents != strings.Join([]string{cur, targetTip, storyTip}, " ") {
			return fmt.Errorf("la rama candidata %s está en %s, que no es un estado de la operación", strings.TrimPrefix(ref, "refs/heads/"), short(cur))
		}
	}
	if removed, _ := removeOwnWorktree(ctx, repo, dir, executionID); removed {
		_, _ = git(ctx, repo, "worktree", "prune")
	}
	// An empty old value only creates the branch if it is absent.
	_, err := git(ctx, repo, "update-ref", ref, candidate, cur)
	return err
}

// resolve finds the candidate and the tips it merges, as full shas. The
// candidate must be the merge commit of exactly those tips, the target
// first: what the integration gate checked.
func (p candidatePublication) resolve(ctx context.Context) (candidate, targetTip, storyTip string, err error) {
	invalid := func(format string, args ...any) error {
		return &deliveryError{"publish_invalid", fmt.Sprintf(format, args...)}
	}
	for _, c := range []struct {
		sha  string
		into *string
	}{{p.spec.Candidate, &candidate}, {p.spec.TargetTip, &targetTip}, {p.spec.StoryTip, &storyTip}} {
		if *c.into, err = git(ctx, p.repo, "rev-parse", "--verify", "--quiet", c.sha+"^{commit}"); err != nil {
			return "", "", "", invalid("the commit %s of the integration %s is not in %s", c.sha, p.spec.OperationID, p.repo)
		}
	}
	parents, err := git(ctx, p.repo, "rev-list", "--parents", "-n", "1", candidate)
	if err != nil {
		return "", "", "", err
	}
	if parents != strings.Join([]string{candidate, targetTip, storyTip}, " ") {
		return "", "", "", invalid("the candidate %s is not the merge of %s and %s: its parents are %q", short(candidate), short(targetTip), short(storyTip), parents)
	}
	return candidate, targetTip, storyTip, nil
}

// stale reports a candidate that is no longer what would be published:
// nothing is published, and the operation, which ends, leaves nothing
// behind.
func (p candidatePublication) stale(ctx context.Context, out contracts.IntegrationPublishOutput, reason string) contracts.IntegrationPublishOutput {
	out.Outcome, out.Reason = contracts.OutcomeStale, reason
	return p.finish(ctx, out)
}

// finish removes what the operation left once it ended: its worktrees and
// its candidate branch, which only the operation uses.
func (p candidatePublication) finish(ctx context.Context, out contracts.IntegrationPublishOutput) contracts.IntegrationPublishOutput {
	cleaned, warnings := discardOperation(ctx, operationFiles{repo: p.repo, executionID: p.executionID, op: p.spec.OperationID, dir: p.dir,
		candidateRef: p.spec.CandidateRef, target: p.spec.Target, story: p.spec.StoryBranch, known: []string{p.spec.Candidate}})
	out.Cleaned, out.Warnings = append(out.Cleaned, cleaned...), append(out.Warnings, warnings...)
	return out
}

// runIntegrationCancel removes what a cancelled integration operation left
// in the repository (see IntegrationCancelSpec): its worktrees, after
// keeping their uncommitted changes under refs/forge/abandoned/<task>/, and
// its candidate branch when nothing that is not the operation's would be
// lost. Neither the target nor the branch of the story is touched; what is not
// the operation's to remove is left, with a warning. Repeating it finds
// nothing left to remove.
func (w *Worker) runIntegrationCancel(ctx context.Context, action *contracts.RunnerAction, log *slog.Logger) (contracts.IntegrationCancelOutput, error) {
	spec, ws := action.IntegrationCancel, action.Workspace
	if err := checkCancelIntegrationSpec(spec, ws); err != nil {
		return contracts.IntegrationCancelOutput{}, err
	}
	repo, err := integrationRepo(ctx, w.cfg.RepoRoot, ws)
	if err != nil {
		return contracts.IntegrationCancelOutput{}, workspaceError(err)
	}
	out := contracts.IntegrationCancelOutput{Outcome: contracts.OutcomeCancelled}
	out.Cleaned, out.Warnings = discardOperation(ctx, operationFiles{repo: repo, executionID: action.ExecutionID, op: spec.OperationID,
		dir: integrationDir(w.cfg.Workdir, action.ExecutionID, spec.OperationID), candidateRef: spec.CandidateRef, target: spec.Target,
		story: spec.StoryBranch, known: []string{spec.Candidate}})
	for _, warning := range out.Warnings {
		log.Warn("the cancellation of the integration left something behind", "operation", spec.OperationID, "warning", warning)
	}
	w.hub.Line(PanelTools, integrationCancelLine(spec, out))
	return out, nil
}

// checkCancelIntegrationSpec rejects an integration_cancel action that lacks
// what it needs.
func checkCancelIntegrationSpec(spec *contracts.IntegrationCancelSpec, ws *contracts.Workspace) error {
	unsupported := func(format string, args ...any) error {
		return &deliveryError{"unsupported_action", fmt.Sprintf(format, args...)}
	}
	switch {
	case spec == nil:
		return unsupported("integration_cancel without its spec")
	case ws == nil:
		return unsupported("integration_cancel without a workspace")
	case gitname.IntegrationRef(spec.OperationID) == "" || spec.CandidateRef != gitname.IntegrationRef(spec.OperationID):
		return unsupported("the candidate ref %q is not the one of the operation %q", spec.CandidateRef, spec.OperationID)
	case !gitname.Valid(spec.StoryBranch) || !gitname.Valid(spec.Target) || spec.Target == "HEAD":
		return unsupported("integration_cancel with an invalid story branch %q or target %q", spec.StoryBranch, spec.Target)
	}
	return nil
}

// operationFiles is what an integration operation op of a task leaves in
// repo: its worktrees under dir (candidate, check) and its candidate branch
// candidateRef. target and story are the branches whose commits are never
// lost by removing it, and known the commits of the candidate the platform
// knows.
type operationFiles struct {
	repo, executionID, op, dir string
	candidateRef               string
	target, story              string
	known                      []string
}

// discardOperation removes the worktrees of the operation and its candidate
// branch (see dropCandidateBranch). What a worktree held uncommitted is
// listed in a warning and kept under refs/forge/abandoned/<task>/ first;
// what is not the operation's to remove is left, with a warning.
func discardOperation(ctx context.Context, f operationFiles) (cleaned, warnings []string) {
	for _, dir := range []string{filepath.Join(f.dir, "check"), filepath.Join(f.dir, "candidate")} {
		removed, warning := removeOwnWorktree(ctx, f.repo, dir, f.executionID)
		if removed {
			cleaned = append(cleaned, dir)
		}
		if warning != "" {
			warnings = append(warnings, warning)
		}
	}
	_ = os.Remove(f.dir) // only once it is empty
	_, _ = git(ctx, f.repo, "worktree", "prune")
	removed, warning := dropCandidateBranch(ctx, f)
	if removed != "" {
		cleaned = append(cleaned, removed)
	}
	if warning != "" {
		warnings = append(warnings, warning)
	}
	return cleaned, warnings
}

// dropCandidateBranch removes the candidate branch of the operation when
// nothing of others would be lost with it: its tip is a commit the platform
// knows as the candidate, a commit the operation made (it carries its
// Forge-Operation trailer), or one already in the target or in the branch of
// the story. A candidate branch checked out somewhere, or that holds commits
// that are not the operation's, is left.
func dropCandidateBranch(ctx context.Context, f operationFiles) (removed, warning string) {
	tip, err := git(ctx, f.repo, "rev-parse", "--verify", "--quiet", f.candidateRef)
	if err != nil {
		return "", ""
	}
	branch := strings.TrimPrefix(f.candidateRef, "refs/heads/")
	if tree, _ := checkedOutAt(ctx, f.repo, f.candidateRef); tree != "" {
		return "", fmt.Sprintf("la rama candidata %s está desprotegida en %s: se deja", branch, tree)
	}
	if !operationOwns(ctx, f, tip) {
		return "", fmt.Sprintf("la rama candidata %s está en %s, con commits que no son de la operación %s: se deja", branch, short(tip), f.op)
	}
	if _, err := git(ctx, f.repo, "update-ref", "-d", f.candidateRef, tip); err != nil {
		return "", fmt.Sprintf("la rama candidata %s no se borró: %v", branch, err)
	}
	_, _ = git(ctx, f.repo, "config", "--remove-section", "branch."+branch)
	return f.candidateRef, ""
}

// operationOwns reports whether removing tip from the candidate branch loses
// nothing that is not the operation's (see dropCandidateBranch).
func operationOwns(ctx context.Context, f operationFiles, tip string) bool {
	for _, k := range f.known {
		if sameCommit(tip, k) {
			return true
		}
	}
	if op, err := git(ctx, f.repo, "log", "-1", "--format=%(trailers:key=Forge-Operation,valueonly)", tip); err == nil && strings.TrimSpace(op) == f.op {
		return true
	}
	for _, b := range []string{f.target, f.story} {
		if b != "" && ancestorOf(ctx, f.repo, tip, "refs/heads/"+b) {
			return true
		}
	}
	return false
}

// integrationPublishLine is the panel line of an integration_publish action.
func integrationPublishLine(spec *contracts.IntegrationPublishSpec, out contracts.IntegrationPublishOutput) string {
	switch out.Outcome {
	case contracts.OutcomeIntegrated:
		if out.AlreadyIntegrated {
			return fmt.Sprintf("✔ %s ya contenía la candidata %s: integración completada sin volver a publicar (sin push)", spec.Target, short(out.Candidate))
		}
		return fmt.Sprintf("✔ %s avanzó a la candidata %s, merge de %s (sin push)", spec.Target, short(out.Candidate), spec.StoryBranch)
	case contracts.OutcomeNoChanges:
		return "✔ integración sin cambios: " + out.Reason
	case contracts.OutcomeBlocked:
		return "✖ integración bloqueada: " + out.Reason
	}
	return "✖ candidata obsoleta, no se publica: " + out.Reason
}

// integrationCancelLine is the panel line of an integration_cancel action.
func integrationCancelLine(spec *contracts.IntegrationCancelSpec, out contracts.IntegrationCancelOutput) string {
	line := fmt.Sprintf("✔ integración %s cancelada: %d elementos eliminados", spec.OperationID, len(out.Cleaned))
	if len(out.Warnings) > 0 {
		line += fmt.Sprintf(", %d avisos", len(out.Warnings))
	}
	return line
}

// refAt says where a branch whose tip is sha is.
func refAt(sha string) string {
	if sha == "" {
		return "ya no existe"
	}
	return "está en " + short(sha)
}
