package runner

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"

	"dor/internal/gitname"
	"dor/pkg/contracts"
)

// runMergeTask merges the branch of a Task with Subtasks into the branch of
// the story with a merge --no-ff, without AI and without pushing (see
// MergeTaskSpec). Like a publication it has two phases. Prepare computes the
// merge with git merge-tree and commits it with commit-tree on the expected
// tip of the story, so it needs no worktree and moves nothing; advance moves
// the story to the candidate with compare-and-swap (advanceBranch) and then
// keeps the tip of the Task under its private ref and removes its branch and
// worktrees. Both can be repeated: the candidate is the same commit every
// time the same tips are merged, so a story already at it is merged. A story
// that moved or cannot move and a merge in conflict are outcomes and touch
// nothing; only real problems (an unreadable repository, a branch of the Task
// that is not at its approved tip, a candidate that is not the merge) are
// failures.
func (w *Worker) runMergeTask(ctx context.Context, action *contracts.RunnerAction, log *slog.Logger) (contracts.MergeTaskOutput, error) {
	spec, ws := action.MergeTask, action.Workspace
	if err := checkMergeSpec(spec, ws); err != nil {
		return contracts.MergeTaskOutput{}, err
	}
	repo, err := integrationRepo(ctx, w.cfg.RepoRoot, ws)
	if err != nil {
		return contracts.MergeTaskOutput{}, workspaceError(err)
	}
	tasks := taskDir(w.cfg.Workdir, action.ExecutionID, ws.Task.Index)
	m := mergeOp{repo: repo, spec: spec, executionID: action.ExecutionID,
		taskDir: filepath.Join(tasks, "worktree"), candidateDir: filepath.Join(tasks, "publish")}
	var out contracts.MergeTaskOutput
	if spec.Phase == contracts.PublishAdvance {
		out, err = m.advance(ctx)
	} else {
		out, err = m.prepare(ctx)
	}
	if err != nil {
		return out, workspaceError(err)
	}
	for _, warning := range out.Warnings {
		log.Warn("the merge of the task left something behind", "task", spec.TaskID, "warning", warning)
	}
	w.hub.Line(PanelTools, mergeLine(spec, out))
	return out, nil
}

// checkMergeSpec rejects a merge_task action that lacks what it needs. The
// title is the first and only line of the commit.
func checkMergeSpec(spec *contracts.MergeTaskSpec, ws *contracts.Workspace) error {
	unsupported := func(format string, args ...any) error {
		return &deliveryError{"unsupported_action", fmt.Sprintf(format, args...)}
	}
	switch {
	case spec == nil:
		return unsupported("merge_task without its spec")
	case ws == nil || ws.Task == nil:
		return unsupported("merge_task without the workspace of its task")
	case spec.Phase != contracts.PublishPrepare && spec.Phase != contracts.PublishAdvance:
		return unsupported("unknown merge_task phase %q", spec.Phase)
	case spec.Phase == contracts.PublishAdvance && spec.Candidate == "":
		return unsupported("advance without candidate")
	case spec.OperationID == "" || spec.TaskID == "" || spec.ExpectedTip == "" || spec.SourceTip == "":
		return unsupported("merge_task without operation, task, expected tip or source tip")
	case !gitname.Valid(spec.StoryBranch) || !gitname.Valid(spec.TaskBranch) || spec.StoryBranch == spec.TaskBranch:
		return unsupported("merge_task with an invalid story branch %q or task branch %q", spec.StoryBranch, spec.TaskBranch)
	case !strings.HasPrefix(spec.PrivateRef, gitname.HiddenPrefix):
		return unsupported("the private ref %q is not under %s", spec.PrivateRef, gitname.HiddenPrefix)
	case strings.TrimSpace(spec.Title) == "" || strings.ContainsAny(spec.Title, "\r\n"):
		return unsupported("the title of the task must be one line that is not empty: %q", spec.Title)
	}
	return nil
}

// mergeOp is one merge_task action on repo: the worktree of the Task (none
// when its Subtasks worked on branches of their own) and the one of its
// candidate, where the checks of the gate ran.
type mergeOp struct {
	repo, executionID     string
	spec                  *contracts.MergeTaskSpec
	taskDir, candidateDir string
}

// resolve finds the tip of the Task and the expected tip of the story. The
// branch of the Task, while it exists, must still be at the approved tip; it
// is gone once an earlier attempt merged it.
func (m mergeOp) resolve(ctx context.Context) (sources, error) {
	var s sources
	var err error
	if s.source, err = git(ctx, m.repo, "rev-parse", "--verify", m.spec.SourceTip+"^{commit}"); err != nil {
		return s, invalidPublication("the tip of the task %s is not in %s", m.spec.SourceTip, m.repo)
	}
	if tip, err := git(ctx, m.repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+m.spec.TaskBranch); err == nil && tip != s.source {
		return s, invalidPublication("the branch of the task %s is at %s, not at its approved tip %s", m.spec.TaskBranch, short(tip), short(s.source))
	}
	if s.expected, err = git(ctx, m.repo, "rev-parse", "--verify", m.spec.ExpectedTip+"^{commit}"); err != nil {
		return s, invalidPublication("the published tip of the historia %s is not in %s", m.spec.ExpectedTip, m.repo)
	}
	if _, err := git(ctx, m.repo, "merge-base", s.expected, s.source); err != nil {
		return s, invalidPublication("the task %s at %s has no history in common with the historia at %s", m.spec.TaskBranch, short(s.source), short(s.expected))
	}
	if s.sourceTree, err = treeOf(ctx, m.repo, s.source); err != nil {
		return s, err
	}
	s.expectedTree, err = treeOf(ctx, m.repo, s.expected)
	return s, err
}

func (m mergeOp) storyTip(ctx context.Context) (string, error) {
	tip, err := git(ctx, m.repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+m.spec.StoryBranch)
	if err != nil {
		return "", invalidPublication("the branch of the historia %s is not in %s", m.spec.StoryBranch, m.repo)
	}
	return tip, nil
}

// merge computes the candidate: the merge --no-ff of the Task on the expected
// tip. A merge in conflict has no candidate and returns its conflicts.
func (m mergeOp) merge(ctx context.Context, s sources) (candidate, tree string, conflicts []contracts.IntegrationConflict, err error) {
	if tree, conflicts, err = mergeTree(ctx, m.repo, s.expected, s.source); err != nil || len(conflicts) > 0 {
		return "", "", conflicts, err
	}
	who, err := git(ctx, m.repo, "log", "-1", "--date=raw", "--format=%an%x00%ae%x00%ad%x00%cn%x00%ce%x00%cd", s.source)
	if err != nil {
		return "", "", nil, err
	}
	f := strings.Split(who, "\x00")
	if len(f) != 6 {
		return "", "", nil, fmt.Errorf("cannot read the author of %s: %q", s.source, who)
	}
	env := []string{"GIT_AUTHOR_NAME=" + f[0], "GIT_AUTHOR_EMAIL=" + f[1], "GIT_AUTHOR_DATE=" + f[2],
		"GIT_COMMITTER_NAME=" + f[3], "GIT_COMMITTER_EMAIL=" + f[4], "GIT_COMMITTER_DATE=" + f[5]}
	candidate, err = gitInput(ctx, m.repo, env, mergeMessage(m.spec, s.source), "commit-tree", "--no-gpg-sign", "-p", s.expected, "-p", s.source, "-F", "-", tree)
	return candidate, tree, nil, err
}

// mergeMessage is the message of the merge of a Task: its title as it is,
// one line, and the trailers that tie it to the story, the task, the
// operation and the private tip it comes from.
func mergeMessage(spec *contracts.MergeTaskSpec, source string) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(spec.Title) + "\n\n")
	for _, t := range [][2]string{
		{"Forge-Story", spec.StoryID}, {"Forge-Task", spec.TaskID}, {"Forge-Operation", spec.OperationID},
		{"Forge-Source-Branch", spec.TaskBranch}, {"Forge-Source-Tip", source},
	} {
		if t[1] != "" {
			fmt.Fprintf(&b, "%s: %s\n", t[0], t[1])
		}
	}
	return b.String()
}

// prepare creates the candidate and leaves the story where it is. A Task
// that leaves the tree of the story as it was has nothing to merge: no
// commit is created and it ends at once. A story already at the candidate
// was merged by an earlier attempt whose result was lost.
func (m mergeOp) prepare(ctx context.Context) (contracts.MergeTaskOutput, error) {
	s, err := m.resolve(ctx)
	if err != nil {
		return contracts.MergeTaskOutput{}, err
	}
	out := contracts.MergeTaskOutput{SourceTree: s.sourceTree}
	tip, err := m.storyTip(ctx)
	if err != nil {
		return out, err
	}
	if s.sourceTree == s.expectedTree {
		if tip != s.expected {
			return m.moved(out, s, tip), nil
		}
		out.Outcome, out.StoryTip = contracts.OutcomeNoChanges, tip
		out.Reason = fmt.Sprintf("la Task deja el árbol de la historia como estaba en %s (%s): no hay nada que fusionar", short(s.expected), short(s.expectedTree))
		return m.finish(ctx, out, s)
	}
	candidate, tree, conflicts, err := m.merge(ctx, s)
	if err != nil {
		return out, err
	}
	if len(conflicts) > 0 {
		if tip != s.expected {
			return m.moved(out, s, tip), nil
		}
		out.Outcome, out.StoryTip, out.Conflicts = contracts.OutcomeConflicts, tip, conflicts
		out.Reason = fmt.Sprintf("fusionar %s en %s se detiene en %d archivo(s) en conflicto: no se toca nada", m.spec.TaskBranch, m.spec.StoryBranch, len(conflicts))
		return out, nil
	}
	out.Candidate, out.CandidateTree = candidate, tree
	switch tip {
	case candidate:
		out.Outcome, out.StoryTip, out.Checkpoint = contracts.OutcomeMerged, tip, contracts.CheckpointRefAdvanced
		return m.finish(ctx, out, s)
	case s.expected:
		out.Outcome, out.StoryTip, out.Checkpoint = contracts.OutcomePrepared, tip, contracts.CheckpointCandidateCreated
		return out, nil
	}
	return m.moved(out, s, tip), nil
}

// advance moves the story from the expected tip to the candidate, which must
// be exactly the merge prepare creates for the Task.
func (m mergeOp) advance(ctx context.Context) (contracts.MergeTaskOutput, error) {
	s, err := m.resolve(ctx)
	if err != nil {
		return contracts.MergeTaskOutput{}, err
	}
	out := contracts.MergeTaskOutput{SourceTree: s.sourceTree}
	if s.sourceTree == s.expectedTree {
		return out, invalidPublication("the task %s changes nothing on %s: there is no merge to advance to", short(s.source), short(s.expected))
	}
	candidate, tree, conflicts, err := m.merge(ctx, s)
	if err != nil {
		return out, err
	}
	if len(conflicts) > 0 {
		return out, invalidPublication("the merge of %s into %s stops on %d conflicting file(s): there is no candidate to advance to", short(s.source), short(s.expected), len(conflicts))
	}
	out.Candidate, out.CandidateTree = candidate, tree
	if !sameCommit(candidate, m.spec.Candidate) {
		return out, invalidPublication("the candidate %s is not the merge %s of %s on %s", short(m.spec.Candidate), short(candidate), short(s.source), short(s.expected))
	}
	tip, err := m.storyTip(ctx)
	if err != nil {
		return out, err
	}
	switch tip {
	case candidate:
		// Advanced by an earlier attempt whose result was lost.
	case s.expected:
		moved, why, err := advanceBranch(ctx, m.repo, m.spec.StoryBranch, s.expected, candidate)
		switch {
		case err != nil:
			return out, err
		case moved:
			now, err := m.storyTip(ctx)
			if err != nil {
				return out, err
			}
			return m.moved(out, s, now), nil
		case why != "":
			out.Outcome, out.StoryTip, out.Reason = contracts.OutcomeBlocked, s.expected, why
			return out, nil
		}
	default:
		return m.moved(out, s, tip), nil
	}
	out.Outcome, out.StoryTip, out.Checkpoint = contracts.OutcomeMerged, candidate, contracts.CheckpointRefAdvanced
	return m.finish(ctx, out, s)
}

// moved reports a story that is neither at the expected tip nor at the
// candidate: nothing is touched.
func (m mergeOp) moved(out contracts.MergeTaskOutput, s sources, tip string) contracts.MergeTaskOutput {
	out.Outcome, out.StoryTip = contracts.OutcomeStoryMoved, tip
	out.Reason = fmt.Sprintf("la rama de la historia %s está en %s, no en su punta publicada %s: no se toca", m.spec.StoryBranch, short(tip), short(s.expected))
	return out
}

// finish ends a merge that merged the Task or found nothing to merge, like
// the end of a publication: the tip of the Task is kept under the private
// ref, then the worktrees of the Task and its branch are removed. A cleanup
// that fails once the story is at the merge is reported in the result.
func (m mergeOp) finish(ctx context.Context, out contracts.MergeTaskOutput, s sources) (contracts.MergeTaskOutput, error) {
	p := publication{repo: m.repo, executionID: m.executionID, taskDir: m.taskDir, candidateDir: m.candidateDir,
		spec: &contracts.PublishTaskSpec{PrivateRef: m.spec.PrivateRef, TaskBranch: m.spec.TaskBranch}}
	done, err := p.finish(ctx, contracts.PublishTaskOutput{}, s)
	out.PrivateRef, out.Cleaned, out.Warnings = done.PrivateRef, done.Cleaned, done.Warnings
	switch {
	case err == nil:
		out.Checkpoint = contracts.CheckpointCompleted
	case out.Checkpoint == contracts.CheckpointRefAdvanced:
		// The story is at the merge: that is a result, not a failure, and
		// only a result reaches the server (a failed action carries no
		// output). It records ref_advanced and repeats the action, which
		// does only the cleanup.
		out.Reason = fmt.Sprintf("la historia ya está en el merge, pero la limpieza de la Task falló: %v", err)
		out.Warnings = append(out.Warnings, out.Reason)
		return out, nil
	}
	return out, err
}

// mergeLine is the panel line of a merge_task action.
func mergeLine(spec *contracts.MergeTaskSpec, out contracts.MergeTaskOutput) string {
	switch out.Outcome {
	case contracts.OutcomePrepared:
		return fmt.Sprintf("✔ Task %s fusionada en %s sobre %s, pendiente de comprobar", spec.TaskID, short(out.Candidate), short(spec.ExpectedTip))
	case contracts.OutcomeMerged:
		if out.Checkpoint != contracts.CheckpointCompleted {
			return fmt.Sprintf("⚠ Task %s fusionada en %s como %s, pero la limpieza falló: %s", spec.TaskID, spec.StoryBranch, short(out.Candidate), out.Reason)
		}
		return fmt.Sprintf("✔ Task %s fusionada en %s como %s (sin push); rama %s eliminada", spec.TaskID, spec.StoryBranch, short(out.Candidate), spec.TaskBranch)
	case contracts.OutcomeNoChanges:
		return fmt.Sprintf("✔ Task %s sin cambios: %s", spec.TaskID, out.Reason)
	}
	return fmt.Sprintf("✖ Task %s no fusionada (%s): %s", spec.TaskID, out.Outcome, out.Reason)
}
