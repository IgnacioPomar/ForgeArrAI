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

// runPublishTask publishes the approved branch of a task into the branch of
// the story, without AI and without pushing (see PublishTaskSpec). Prepare
// creates the candidate, one commit on the expected tip of the story with
// the tree of the task, and moves nothing; advance moves the story to it with
// compare-and-swap. Both can be repeated: the candidate is the same commit
// every time the same tip is published, so a story already at it is
// published, and once it is, the tip of the task is kept under its private
// ref and the branch and worktrees of the task are removed. A story that
// moved or cannot move is an outcome; only real problems (an unreadable
// repository, a task that does not start at the published tip, a candidate
// that is not its squash) are failures.
func (w *Worker) runPublishTask(ctx context.Context, action *contracts.RunnerAction, log *slog.Logger) (contracts.PublishTaskOutput, error) {
	spec, ws := action.PublishTask, action.Workspace
	if err := checkPublishSpec(spec, ws); err != nil {
		return contracts.PublishTaskOutput{}, err
	}
	repo, err := executionRepo(ctx, w.cfg.RepoRoot, ws)
	if err != nil {
		return contracts.PublishTaskOutput{}, workspaceError(err)
	}
	if repo, err = mainWorktree(ctx, repo); err != nil {
		return contracts.PublishTaskOutput{}, workspaceError(err)
	}
	tasks := taskDir(w.cfg.Workdir, action.ExecutionID, ws.Task.Index)
	p := publication{repo: repo, spec: spec, executionID: action.ExecutionID,
		taskDir: filepath.Join(tasks, "worktree"), candidateDir: filepath.Join(tasks, "publish")}
	var out contracts.PublishTaskOutput
	if spec.Phase == contracts.PublishAdvance {
		out, err = p.advance(ctx)
	} else {
		out, err = p.prepare(ctx)
	}
	if err != nil {
		return out, workspaceError(err)
	}
	for _, warning := range out.Warnings {
		log.Warn("publication of the task left something behind", "task", spec.TaskID, "warning", warning)
	}
	w.hub.Line(PanelTools, publicationLine(spec, out))
	return out, nil
}

// checkPublishSpec rejects a publish_task action that lacks what it needs.
// The title is the first and only line of the commit.
func checkPublishSpec(spec *contracts.PublishTaskSpec, ws *contracts.Workspace) error {
	unsupported := func(format string, args ...any) error {
		return &deliveryError{"unsupported_action", fmt.Sprintf(format, args...)}
	}
	switch {
	case spec == nil:
		return unsupported("publish_task without its spec")
	case ws == nil || ws.Task == nil:
		return unsupported("publish_task without the workspace of its task")
	case spec.Phase != contracts.PublishPrepare && spec.Phase != contracts.PublishAdvance:
		return unsupported("unknown publish_task phase %q", spec.Phase)
	case spec.Phase == contracts.PublishAdvance && spec.Candidate == "":
		return unsupported("advance without candidate")
	case spec.OperationID == "" || spec.TaskID == "" || spec.ExpectedTip == "" || spec.SourceTip == "":
		return unsupported("publish_task without operation, task, expected tip or source tip")
	case !gitname.Valid(spec.StoryBranch) || !gitname.Valid(spec.TaskBranch):
		return unsupported("publish_task with an invalid story branch %q or task branch %q", spec.StoryBranch, spec.TaskBranch)
	case spec.IntoBranch != "" && (!gitname.Valid(spec.IntoBranch) || spec.IntoBranch == spec.TaskBranch):
		return unsupported("publish_task with an invalid destination branch %q", spec.IntoBranch)
	case !strings.HasPrefix(spec.PrivateRef, gitname.HiddenPrefix):
		return unsupported("the private ref %q is not under %s", spec.PrivateRef, gitname.HiddenPrefix)
	case strings.TrimSpace(spec.Title) == "" || strings.ContainsAny(spec.Title, "\r\n"):
		return unsupported("the title of the task must be one line that is not empty: %q", spec.Title)
	}
	return nil
}

// publication is one publish_task action on repo: the worktree of the task
// and the one of its candidate, where the checks of the gate ran.
type publication struct {
	repo, executionID     string
	spec                  *contracts.PublishTaskSpec
	taskDir, candidateDir string
}

// sources are the commits of a publication, resolved to full shas, with
// their trees.
type sources struct {
	source, sourceTree     string
	expected, expectedTree string
}

// invalidPublication is a publication that cannot go on as it was asked.
func invalidPublication(format string, args ...any) error {
	return &deliveryError{"publish_invalid", fmt.Sprintf(format, args...)}
}

// resolve finds the tip of the task and the expected tip of the story. The
// branch of the task, while it exists, must still be at the approved tip;
// it is gone once an earlier attempt published it. The task must start at
// the expected tip: what it changes is then exactly its tree.
func (p publication) resolve(ctx context.Context) (sources, error) {
	var s sources
	var err error
	if s.source, err = git(ctx, p.repo, "rev-parse", "--verify", p.spec.SourceTip+"^{commit}"); err != nil {
		return s, invalidPublication("the tip of the task %s is not in %s", p.spec.SourceTip, p.repo)
	}
	if tip, err := git(ctx, p.repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+p.spec.TaskBranch); err == nil && tip != s.source {
		return s, invalidPublication("the branch of the task %s is at %s, not at its approved tip %s", p.spec.TaskBranch, short(tip), short(s.source))
	}
	if s.expected, err = git(ctx, p.repo, "rev-parse", "--verify", p.spec.ExpectedTip+"^{commit}"); err != nil {
		return s, invalidPublication("the published tip of the historia %s is not in %s", p.spec.ExpectedTip, p.repo)
	}
	if _, err := git(ctx, p.repo, "merge-base", "--is-ancestor", s.expected, s.source); err != nil {
		return s, invalidPublication("the task %s at %s does not start at the published tip of the historia %s", p.spec.TaskBranch, short(s.source), short(s.expected))
	}
	if s.sourceTree, err = treeOf(ctx, p.repo, s.source); err != nil {
		return s, err
	}
	s.expectedTree, err = treeOf(ctx, p.repo, s.expected)
	return s, err
}

// storyTip is the current tip of the branch of the story.
func (p publication) storyTip(ctx context.Context) (string, error) {
	tip, err := git(ctx, p.repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+p.spec.Destination())
	if err != nil {
		return "", invalidPublication("the branch of the historia %s is not in %s", p.spec.Destination(), p.repo)
	}
	return tip, nil
}

// prepare creates the candidate and leaves the story where it is. A task
// that leaves the tree of the story as it was has nothing to publish: no
// commit is created and it ends at once. A story already at the candidate
// was published by an earlier attempt whose result was lost.
func (p publication) prepare(ctx context.Context) (contracts.PublishTaskOutput, error) {
	s, err := p.resolve(ctx)
	if err != nil {
		return contracts.PublishTaskOutput{}, err
	}
	out := contracts.PublishTaskOutput{SourceTree: s.sourceTree}
	tip, err := p.storyTip(ctx)
	if err != nil {
		return out, err
	}
	if s.sourceTree == s.expectedTree {
		if tip != s.expected {
			return p.moved(out, s, tip), nil
		}
		out.Outcome, out.StoryTip = contracts.OutcomeNoChanges, tip
		out.Reason = fmt.Sprintf("la Task deja el árbol de la historia como estaba en %s (%s): no hay nada que publicar", short(s.expected), short(s.expectedTree))
		return p.finish(ctx, out, s)
	}
	if out.Candidate, err = p.squash(ctx, s, false); err != nil {
		return out, err
	}
	out.CandidateTree = s.sourceTree
	switch tip {
	case out.Candidate:
		out.Outcome, out.StoryTip = contracts.OutcomePublished, tip
		return p.finish(ctx, out, s)
	case s.expected:
		out.Outcome, out.StoryTip = contracts.OutcomePrepared, tip
		return out, nil
	}
	// The story may be at the squash an earlier runner published with the old
	// trailers (Forge-Idea, Forge-Unit), whose result was lost.
	if old, err := p.squash(ctx, s, true); err == nil && tip == old {
		out.Candidate, out.Outcome, out.StoryTip = old, contracts.OutcomePublished, tip
		return p.finish(ctx, out, s)
	}
	return p.moved(out, s, tip), nil
}

// advance moves the story from the expected tip to the candidate, which must
// be exactly the squash prepare creates for the task.
func (p publication) advance(ctx context.Context) (contracts.PublishTaskOutput, error) {
	s, err := p.resolve(ctx)
	if err != nil {
		return contracts.PublishTaskOutput{}, err
	}
	out := contracts.PublishTaskOutput{SourceTree: s.sourceTree, CandidateTree: s.sourceTree}
	if s.sourceTree == s.expectedTree {
		return out, invalidPublication("the task %s changes nothing on %s: there is no squash to advance to", short(s.source), short(s.expected))
	}
	if out.Candidate, err = p.squash(ctx, s, false); err != nil {
		return out, err
	}
	if !sameCommit(out.Candidate, p.spec.Candidate) {
		// The candidate was prepared before the trailers were renamed: it is
		// the same squash with the old ones, and it is published as it is.
		if old, err := p.squash(ctx, s, true); err == nil && sameCommit(old, p.spec.Candidate) {
			out.Candidate = old
		}
	}
	if !sameCommit(out.Candidate, p.spec.Candidate) {
		return out, invalidPublication("the candidate %s is not the squash %s of %s on %s", short(p.spec.Candidate), short(out.Candidate), short(s.source), short(s.expected))
	}
	tip, err := p.storyTip(ctx)
	if err != nil {
		return out, err
	}
	switch tip {
	case out.Candidate:
		// Advanced by an earlier attempt whose result was lost.
	case s.expected:
		moved, why, err := advanceBranch(ctx, p.repo, p.spec.Destination(), s.expected, out.Candidate)
		switch {
		case err != nil:
			return out, err
		case moved:
			now, err := p.storyTip(ctx)
			if err != nil {
				return out, err
			}
			return p.moved(out, s, now), nil
		case why != "":
			out.Outcome, out.StoryTip, out.Reason = contracts.OutcomeBlocked, s.expected, why
			return out, nil
		}
	default:
		return p.moved(out, s, tip), nil
	}
	out.Outcome, out.StoryTip = contracts.OutcomePublished, out.Candidate
	return p.finish(ctx, out, s)
}

// moved reports a story that is neither at the expected tip nor at the
// candidate: nothing is touched.
func (p publication) moved(out contracts.PublishTaskOutput, s sources, tip string) contracts.PublishTaskOutput {
	out.Outcome, out.StoryTip = contracts.OutcomeStoryMoved, tip
	out.Reason = fmt.Sprintf("la rama de la historia %s está en %s, no en su punta publicada %s: no se toca", p.spec.Destination(), short(tip), short(s.expected))
	return out
}

// squash creates the candidate: the tree of the task as one commit whose
// only parent is the expected tip, titled with the task and with the
// trailers of the publication. Its author and committer are those of the
// tip of the task, with their dates, so the same tip always gives the same
// commit; it is never signed, for the same reason. legacy gives it the
// trailers a runner of before the agile vocabulary wrote.
func (p publication) squash(ctx context.Context, s sources, legacy bool) (string, error) {
	who, err := git(ctx, p.repo, "log", "-1", "--date=raw", "--format=%an%x00%ae%x00%ad%x00%cn%x00%ce%x00%cd", s.source)
	if err != nil {
		return "", err
	}
	f := strings.Split(who, "\x00")
	if len(f) != 6 {
		return "", fmt.Errorf("cannot read the author of %s: %q", s.source, who)
	}
	env := []string{"GIT_AUTHOR_NAME=" + f[0], "GIT_AUTHOR_EMAIL=" + f[1], "GIT_AUTHOR_DATE=" + f[2],
		"GIT_COMMITTER_NAME=" + f[3], "GIT_COMMITTER_EMAIL=" + f[4], "GIT_COMMITTER_DATE=" + f[5]}
	return gitInput(ctx, p.repo, env, publishMessage(p.spec, s.source, legacy), "commit-tree", "--no-gpg-sign", "-p", s.expected, "-F", "-", s.sourceTree)
}

// publishMessage is the message of the squash of a task: its title as it
// is, one line without prefixes, and the trailers that tie it to the story,
// the task, the publication and the private tip it comes from.
// With legacy, the trailers are Forge-Idea and Forge-Unit: a candidate or a
// squash created before the rename keeps being recognised, as it is the same
// commit only with them.
func publishMessage(spec *contracts.PublishTaskSpec, source string, legacy bool) string {
	story, task := "Forge-Story", "Forge-Task"
	if legacy {
		story, task = "Forge-Idea", "Forge-Unit"
	}
	var b strings.Builder
	b.WriteString(strings.TrimSpace(spec.Title) + "\n\n")
	for _, t := range [][2]string{
		{story, spec.StoryID}, {task, spec.TaskID}, {"Forge-Parent-Task", spec.ParentTaskID}, {"Forge-Operation", spec.OperationID},
		{"Forge-Source-Branch", spec.TaskBranch}, {"Forge-Source-Tip", source},
	} {
		if t[1] != "" {
			fmt.Fprintf(&b, "%s: %s\n", t[0], t[1])
		}
	}
	return b.String()
}

// finish ends a publication that published the task or found nothing to
// publish: the tip of the task is kept under the private ref, then the
// worktrees of the task and its branch are removed. A worktree with changes
// is removed after saving them under refs/forge/abandoned/<task>/; what is
// not the task's to remove is left, with a warning.
func (p publication) finish(ctx context.Context, out contracts.PublishTaskOutput, s sources) (contracts.PublishTaskOutput, error) {
	ref := p.spec.PrivateRef
	switch cur, _ := git(ctx, p.repo, "rev-parse", "--verify", "--quiet", ref); cur {
	case s.source:
	case "":
		if _, err := git(ctx, p.repo, "update-ref", ref, s.source, ""); err != nil {
			return out, err
		}
	default:
		return out, invalidPublication("the private ref %s holds %s, not the tip of the task %s", ref, short(cur), short(s.source))
	}
	out.PrivateRef = ref
	for _, dir := range []string{p.candidateDir, p.taskDir} {
		removed, warning := p.removeWorktree(ctx, dir)
		if removed {
			out.Cleaned = append(out.Cleaned, dir)
		}
		if warning != "" {
			out.Warnings = append(out.Warnings, warning)
		}
	}
	_ = os.Remove(filepath.Dir(p.taskDir)) // only once it is empty
	branch := p.spec.TaskBranch
	if _, err := git(ctx, p.repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err == nil {
		// Only while it is still at the tip that was published.
		if _, err := git(ctx, p.repo, "update-ref", "-d", "refs/heads/"+branch, s.source); err != nil {
			out.Warnings = append(out.Warnings, fmt.Sprintf("la rama de la Task %s no se borró: %v", branch, err))
		} else {
			_, _ = git(ctx, p.repo, "config", "--remove-section", "branch."+branch)
			out.Cleaned = append(out.Cleaned, "refs/heads/"+branch)
		}
	}
	_, _ = git(ctx, p.repo, "worktree", "prune")
	return out, nil
}

// removeWorktree removes the worktree dir of the task, if there is one and
// it belongs to the repository. Its uncommitted changes are listed in the
// warning and kept under refs/forge/abandoned/<task>/ before.
func (p publication) removeWorktree(ctx context.Context, dir string) (removed bool, warning string) {
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		return false, ""
	}
	if same, err := sameRepo(ctx, dir, p.repo); err != nil || !same {
		return false, fmt.Sprintf("%s no pertenece a %s: se deja como está", dir, p.repo)
	}
	if dirty, err := dirtyFiles(ctx, dir); err == nil && dirty != "" {
		warning = fmt.Sprintf("%s tenía cambios sin confirmar, guardados en refs/forge/abandoned/%s/:\n%s", dir, p.executionID, dirty)
		if head, err := headCommit(ctx, dir); err == nil {
			if saved, err := saveAltered(ctx, dir, head); err == nil {
				_, _ = git(ctx, dir, "update-ref", "refs/forge/abandoned/"+p.executionID+"/"+saved, saved)
			}
		}
	}
	if _, err := git(ctx, p.repo, "worktree", "remove", "--force", dir); err != nil {
		return false, strings.TrimSpace(warning + "\n" + fmt.Sprintf("%s no se pudo quitar: %v", dir, err))
	}
	return true, warning
}

// publicationLine is the panel line of a publish_task action.
func publicationLine(spec *contracts.PublishTaskSpec, out contracts.PublishTaskOutput) string {
	switch out.Outcome {
	case contracts.OutcomePrepared:
		return fmt.Sprintf("✔ Task %s aplastada en %s sobre %s, pendiente de comprobar", spec.TaskID, short(out.Candidate), short(spec.ExpectedTip))
	case contracts.OutcomePublished:
		return fmt.Sprintf("✔ Task %s publicada en %s como %s (sin push); rama %s eliminada", spec.TaskID, spec.Destination(), short(out.Candidate), spec.TaskBranch)
	case contracts.OutcomeNoChanges:
		return fmt.Sprintf("✔ Task %s sin cambios: %s", spec.TaskID, out.Reason)
	}
	return fmt.Sprintf("✖ Task %s no publicada: %s", spec.TaskID, out.Reason)
}

// gitInput runs a git command in dir with extra environment and stdin and
// returns its trimmed stdout.
func gitInput(ctx context.Context, dir string, env []string, stdin string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), nil
}
