package runner

import (
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/gitname"
	"dor/pkg/contracts"
)

// bigTask is a Task with Subtasks of the story forge/idea (I-1, execution
// T-1) whose branch the runner created; index is the number its own
// directories (the candidate of its merge) have.
type bigTask struct {
	id, branch, base string
	index            int
}

func runCreateBranch(t *testing.T, r runnerRepo, ws *contracts.Workspace, spec contracts.CreateTaskBranchSpec) (contracts.CreateTaskBranchOutput, error) {
	t.Helper()
	w := &Worker{cfg: Config{Workdir: r.workdir, RepoRoot: r.clone}, hub: NewHub()}
	return w.runCreateTaskBranch(context.Background(), &contracts.RunnerAction{Kind: contracts.KindCreateTaskBranch, ExecutionID: "T-1",
		Workspace: ws, CreateTaskBranch: &spec}, slog.New(slog.DiscardHandler))
}

func runMerge(t *testing.T, r runnerRepo, ws *contracts.Workspace, spec contracts.MergeTaskSpec) (contracts.MergeTaskOutput, error) {
	t.Helper()
	w := &Worker{cfg: Config{Workdir: r.workdir, RepoRoot: r.clone}, hub: NewHub()}
	return w.runMergeTask(context.Background(), &contracts.RunnerAction{Kind: contracts.KindMergeTask, ExecutionID: "T-1", StepID: "merge",
		Workspace: ws, MergeTask: &spec}, slog.New(slog.DiscardHandler))
}

// startBigTask asks for the branch of the Task id as the first action of the
// execution would, when the branch of the story does not exist yet
// (first), or on the published tip base of the story.
func startBigTask(t *testing.T, r runnerRepo, index int, id, base string, first bool) bigTask {
	t.Helper()
	ws := r.taskWS(index, id)
	if !first {
		ws.StoryBaseSHA = mustGit(t, r.clone, "rev-parse", "main")
	}
	spec := contracts.CreateTaskBranchSpec{OperationID: "TB-" + id, StoryID: "I-1", TaskID: id, StoryBranch: "forge/idea",
		ExpectedTip: base, Branch: gitname.TaskBranchName("forge/idea", id)}
	out, err := runCreateBranch(t, r, ws, spec)
	require.NoError(t, err)
	require.Equal(t, contracts.OutcomeCreated, out.Outcome, out.Reason)
	return bigTask{id: id, branch: out.Branch, base: out.BaseSHA, index: index}
}

// subtask is a Subtask of b: its worktree on an agent_ branch that starts at
// the tip tip of the branch of the Task, with files committed in order.
func (b bigTask) subtask(t *testing.T, r runnerRepo, index int, id, tip string, files ...[2]string) storyTask {
	t.Helper()
	ws := r.taskWS(index, id)
	ws.StoryBaseSHA, ws.Task.Base, ws.Task.ParentBranch = mustGit(t, r.clone, "rev-parse", "main"), tip, b.branch
	tw, err := prepareExecutionWorkspace(context.Background(), r.workdir, "", "T-1", ws)
	require.NoError(t, err)
	ws.Task.Branch = tw.branch
	u := storyTask{ws: ws, dir: tw.dir, base: tip, tip: tip}
	for _, f := range files {
		u.tip = commitFile(t, tw.dir, f[0], f[1])
	}
	return u
}

// publishInto publishes the Subtask u into the branch of the Task b.
func (b bigTask) publishInto(t *testing.T, r runnerRepo, u storyTask, title string) contracts.PublishTaskOutput {
	t.Helper()
	spec := func(phase string) contracts.PublishTaskSpec {
		s := u.spec(phase, title)
		s.IntoBranch, s.ParentTaskID = b.branch, b.id
		return s
	}
	prepared, err := runPublish(t, r, u.ws, spec(contracts.PublishPrepare))
	require.NoError(t, err)
	require.Equal(t, contracts.OutcomePrepared, prepared.Outcome, prepared.Reason)
	adv := spec(contracts.PublishAdvance)
	adv.Candidate = prepared.Candidate
	published, err := runPublish(t, r, u.ws, adv)
	require.NoError(t, err)
	require.Equal(t, contracts.OutcomePublished, published.Outcome, published.Reason)
	return published
}

func (b bigTask) mergeSpec(phase, expected, source string) contracts.MergeTaskSpec {
	op := "MT-" + b.id
	return contracts.MergeTaskSpec{Phase: phase, OperationID: op, StoryID: "I-1", TaskID: b.id, Title: "Fusiona " + b.id, StoryBranch: "forge/idea",
		ExpectedTip: expected, TaskBranch: b.branch, SourceTip: source, PrivateRef: "refs/forge/stories/I-1/tasks/" + op}
}

// workspace is the workspace of an action of the Task once the server has
// recorded the branch of the story.
func (b bigTask) workspace(t *testing.T, r runnerRepo) *contracts.Workspace {
	t.Helper()
	ws := r.taskWS(b.index, b.id)
	ws.StoryBaseSHA = mustGit(t, r.clone, "rev-parse", "main")
	return ws
}

// A Task with two Subtasks and a simple Task: the branch of the Task starts
// at the tip of the story and is created once; each Subtask is a squash on
// it, whose parent is the previous one, and the story does not move; the
// merge of the Task is a merge --no-ff whose first parent is the story and
// whose second is the tip of the Task; the simple Task is then squashed on
// the merge as before.
func TestSubtasksAreSquashedIntoTheBranchOfTheirTaskAndTheTaskIsMergedNoFF(t *testing.T) {
	r := newRunnerRepo(t)
	ctx := context.Background()
	main := mustGit(t, r.clone, "rev-parse", "main")

	big := startBigTask(t, r, 3, "big", "", true)
	assert.Equal(t, "forge/idea-task-big", big.branch)
	assert.Equal(t, main, big.base)
	assert.Equal(t, main, mustGit(t, r.clone, "rev-parse", big.branch))
	assert.Equal(t, main, mustGit(t, r.clone, "rev-parse", "forge/idea"), "the story starts at the target")
	assert.Equal(t, "big", mustGit(t, r.clone, "config", "branch."+big.branch+".forge-parent-task"))
	assert.Equal(t, "T-1", mustGit(t, r.clone, "config", "branch."+big.branch+".forge-task"))
	again, err := runCreateBranch(t, r, r.taskWS(3, "big"), contracts.CreateTaskBranchSpec{OperationID: "TB-big", TaskID: "big", StoryBranch: "forge/idea",
		Branch: big.branch})
	require.NoError(t, err)
	assert.Equal(t, big.branch, again.Branch, "repeating it finds the branch")
	assert.Equal(t, main, again.BaseSHA)
	assert.Equal(t, []string{"forge/idea", big.branch, "main"}, branches(t, r), "no second branch")

	s1 := big.subtask(t, r, 1, "s1", main, [2]string{"s1.txt", "one\n"}, [2]string{"s1.txt", "one, fixed\n"})
	assert.Equal(t, main, mustGit(t, r.clone, "rev-parse", s1.tip+"~2"), "the Subtask starts at the tip of its Task")
	p1 := big.publishInto(t, r, s1, "Subtarea uno")
	assert.Equal(t, p1.Candidate, mustGit(t, r.clone, "rev-parse", big.branch), "the squash is on the branch of the Task")
	assert.Equal(t, main, mustGit(t, r.clone, "rev-parse", p1.Candidate+"^"))
	assert.Equal(t, main, mustGit(t, r.clone, "rev-parse", "forge/idea"), "the story does not move")
	assert.Equal(t, "Subtarea uno\n\nForge-Story: I-1\nForge-Task: s1\nForge-Parent-Task: big\nForge-Operation: PU-s1\nForge-Source-Branch: "+s1.ws.Task.Branch+
		"\nForge-Source-Tip: "+s1.tip, mustGit(t, r.clone, "log", "-1", "--format=%B", p1.Candidate))
	assert.False(t, hasRef(r, "refs/heads/"+s1.ws.Task.Branch))
	assert.NoDirExists(t, s1.dir)

	s2 := big.subtask(t, r, 2, "s2", p1.Candidate, [2]string{"s2.txt", "two\n"})
	assert.Equal(t, "one, fixed\n", mustGit(t, s2.dir, "show", "HEAD:s1.txt")+"\n", "the second Subtask sees the first")
	p2 := big.publishInto(t, r, s2, "Subtarea dos")
	assert.Equal(t, p1.Candidate, mustGit(t, r.clone, "rev-parse", p2.Candidate+"^"))
	assert.Equal(t, []string{"Subtarea dos", "Subtarea uno"}, lines(mustGit(t, r.clone, "log", "--format=%s", "main.."+big.branch)))

	// The checks of the merge run on its candidate, in a worktree of the Task.
	prepared, err := runMerge(t, r, big.workspace(t, r), big.mergeSpec(contracts.PublishPrepare, main, p2.Candidate))
	require.NoError(t, err)
	require.Equal(t, contracts.OutcomePrepared, prepared.Outcome, prepared.Reason)
	assert.Equal(t, main, mustGit(t, r.clone, "rev-parse", "forge/idea"), "prepare moves nothing")
	assert.Equal(t, contracts.CheckpointCandidateCreated, prepared.Checkpoint)
	assert.Equal(t, p2.Candidate, mustGit(t, r.clone, "rev-parse", big.branch))
	assert.Equal(t, main+" "+p2.Candidate, strings.Join(strings.Fields(mustGit(t, r.clone, "rev-list", "--parents", "-n", "1", prepared.Candidate))[1:], " "), "a merge: the story, then the Task")
	assert.Equal(t, prepared.SourceTree, prepared.CandidateTree, "the story did not move: the tree is the one already checked")
	assert.Equal(t, mustGit(t, r.clone, "rev-parse", p2.Candidate+"^{tree}"), prepared.CandidateTree)
	assert.Equal(t, "Fusiona big\n\nForge-Story: I-1\nForge-Task: big\nForge-Operation: MT-big\nForge-Source-Branch: "+big.branch+"\nForge-Source-Tip: "+p2.Candidate,
		mustGit(t, r.clone, "log", "-1", "--format=%B", prepared.Candidate))
	ws := big.workspace(t, r)
	ws.Task.Candidate, ws.Task.ParentBranch = prepared.Candidate, big.branch
	check, err := prepareExecutionWorkspace(ctx, r.workdir, "", "T-1", ws)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(r.workdir, "executions", "T-1", "tasks", "3", "publish"), check.dir)
	assert.Equal(t, prepared.Candidate, mustGit(t, check.dir, "rev-parse", "HEAD"))
	mustGit(t, check.dir, "update-ref", "refs/heads/"+big.branch, main, p2.Candidate)
	assert.ErrorContains(t, check.guard.check(), "refs/heads/"+big.branch+" moved", "the checks cannot move the branch of the Task")
	assert.Equal(t, p2.Candidate, mustGit(t, r.clone, "rev-parse", big.branch), "restored")

	adv := big.mergeSpec(contracts.PublishAdvance, main, p2.Candidate)
	adv.Candidate = prepared.Candidate
	merged, err := runMerge(t, r, big.workspace(t, r), adv)
	require.NoError(t, err)
	require.Equal(t, contracts.OutcomeMerged, merged.Outcome, merged.Reason)
	assert.Equal(t, prepared.Candidate, merged.StoryTip)
	assert.Equal(t, contracts.CheckpointCompleted, merged.Checkpoint)
	assert.Equal(t, prepared.Candidate, mustGit(t, r.clone, "rev-parse", "forge/idea"))
	assert.Equal(t, "refs/forge/stories/I-1/tasks/MT-big", merged.PrivateRef)
	assert.Equal(t, p2.Candidate, mustGit(t, r.clone, "rev-parse", merged.PrivateRef), "the tip of the Task is kept")
	assert.False(t, hasRef(r, "refs/heads/"+big.branch), "the branch of the Task is gone")
	_, err = git(ctx, r.clone, "config", "--get-regexp", `^branch\.`+big.branch+`\.`)
	assert.Error(t, err, "and its configuration")
	assert.NoDirExists(t, check.dir, "and the worktree of the candidate")
	assert.Contains(t, merged.Cleaned, check.dir)
	assert.Contains(t, merged.Cleaned, "refs/heads/"+big.branch)
	assert.Empty(t, merged.Warnings)
	assert.Equal(t, main, mustGit(t, r.clone, "rev-parse", "main"), "the target does not move")
	assert.Equal(t, main, mustGit(t, r.origin, "rev-parse", "main"), "nothing is pushed")

	simple := startTask(t, r, 4, "simple", merged.StoryTip, [2]string{"simple.txt", "simple\n"})
	_, last := publish(t, r, simple, "Tarea simple")
	assert.Equal(t, last.Candidate, mustGit(t, r.clone, "rev-parse", "forge/idea"))
	assert.Equal(t, prepared.Candidate, mustGit(t, r.clone, "rev-parse", last.Candidate+"^"), "the squash is on top of the merge")
	assert.Equal(t, []string{"Tarea simple", "Fusiona big"}, lines(mustGit(t, r.clone, "log", "--first-parent", "--format=%s", "main..forge/idea")))
	assert.Equal(t, []string{"Fusiona big"}, lines(mustGit(t, r.clone, "log", "--merges", "--format=%s", "main..forge/idea")), "the Task is the only merge")
	assert.Equal(t, []string{"Tarea simple", "Fusiona big", "Subtarea dos", "Subtarea uno"}, lines(mustGit(t, r.clone, "log", "--format=%s", "main..forge/idea")), "one commit per Subtask in the history")
	assert.False(t, isAncestor(r, s1.tip, "forge/idea"), "the private commits of a Subtask are not in the story")
	assert.Equal(t, []string{"forge/idea", "main"}, branches(t, r), "no branch left but the story and the target")
}

// moveStory commits file on the branch forge/idea without touching the
// worktrees of the test, as a correction (a sync with the target) would, and
// returns the new tip.
func moveStory(t *testing.T, r runnerRepo, name, content string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "move")
	mustGit(t, r.clone, "worktree", "add", "--detach", dir, "forge/idea")
	tip := commitFile(t, dir, name, content)
	mustGit(t, r.clone, "update-ref", "refs/heads/forge/idea", tip)
	mustGit(t, r.clone, "worktree", "remove", "--force", dir)
	return tip
}

// bigWithOneSubtask is a Task whose only Subtask wrote file with content,
// published into the branch of the Task; it returns the Task and its tip.
func bigWithOneSubtask(t *testing.T, r runnerRepo, file, content string) (bigTask, string) {
	t.Helper()
	main := mustGit(t, r.clone, "rev-parse", "main")
	big := startBigTask(t, r, 3, "big", "", true)
	s := big.subtask(t, r, 1, "s1", main, [2]string{file, content})
	return big, big.publishInto(t, r, s, "Subtarea").Candidate
}

// Preparing and advancing can be repeated: the candidate is the same commit,
// and once the story is at it both phases report the merge and finish what
// was left (here, after a crash right after the story moved).
func TestMergeTaskCanBeRepeatedAndRecoversAfterACrash(t *testing.T) {
	r := newRunnerRepo(t)
	main := mustGit(t, r.clone, "rev-parse", "main")
	big, tip := bigWithOneSubtask(t, r, "s1.txt", "one\n")

	first, err := runMerge(t, r, big.workspace(t, r), big.mergeSpec(contracts.PublishPrepare, main, tip))
	require.NoError(t, err)
	second, err := runMerge(t, r, big.workspace(t, r), big.mergeSpec(contracts.PublishPrepare, main, tip))
	require.NoError(t, err)
	assert.Equal(t, contracts.OutcomePrepared, second.Outcome)
	assert.Equal(t, first.Candidate, second.Candidate, "the same tips give the same commit")

	// The story moved to the candidate, and the runner died before cleaning up.
	mustGit(t, r.clone, "update-ref", "refs/heads/forge/idea", first.Candidate, main)
	assert.True(t, hasRef(r, "refs/heads/"+big.branch))
	prep, err := runMerge(t, r, big.workspace(t, r), big.mergeSpec(contracts.PublishPrepare, main, tip))
	require.NoError(t, err)
	assert.Equal(t, contracts.OutcomeMerged, prep.Outcome, "prepare finds the story merged")
	assert.Equal(t, contracts.CheckpointCompleted, prep.Checkpoint)
	assert.False(t, hasRef(r, "refs/heads/"+big.branch))
	assert.Equal(t, tip, mustGit(t, r.clone, "rev-parse", prep.PrivateRef))

	adv := big.mergeSpec(contracts.PublishAdvance, main, tip)
	adv.Candidate = first.Candidate
	again, err := runMerge(t, r, big.workspace(t, r), adv)
	require.NoError(t, err)
	assert.Equal(t, contracts.OutcomeMerged, again.Outcome, "and so does advance, with the branch already gone")
	assert.Equal(t, first.Candidate, again.StoryTip)
	assert.Equal(t, first.Candidate, mustGit(t, r.clone, "rev-parse", "forge/idea"))
}

// A story that is not at the expected tip is left as it is, with the branch of
// the Task; if the merge is still clean the candidate is on the new tip when
// the person asks for it there, and its tree is not the one already checked.
func TestMergeTaskLeavesAStoryThatMovedAndChecksTheResultingTree(t *testing.T) {
	r := newRunnerRepo(t)
	main := mustGit(t, r.clone, "rev-parse", "main")
	big, tip := bigWithOneSubtask(t, r, "s1.txt", "one\n")
	moved := moveStory(t, r, "other.txt", "other\n")

	stale, err := runMerge(t, r, big.workspace(t, r), big.mergeSpec(contracts.PublishPrepare, main, tip))
	require.NoError(t, err)
	assert.Equal(t, contracts.OutcomeStoryMoved, stale.Outcome)
	assert.Empty(t, stale.Checkpoint, "nothing moved on")
	assert.Equal(t, moved, stale.StoryTip)
	assert.Contains(t, stale.Reason, "no se toca")
	assert.True(t, hasRef(r, "refs/heads/"+big.branch), "the branch of the Task stays")
	assert.Equal(t, moved, mustGit(t, r.clone, "rev-parse", "forge/idea"))

	prepared, err := runMerge(t, r, big.workspace(t, r), big.mergeSpec(contracts.PublishPrepare, moved, tip))
	require.NoError(t, err)
	require.Equal(t, contracts.OutcomePrepared, prepared.Outcome, prepared.Reason)
	assert.Equal(t, moved, mustGit(t, r.clone, "rev-parse", prepared.Candidate+"^1"))
	assert.NotEqual(t, prepared.SourceTree, prepared.CandidateTree, "the story has what the Task does not: the evidence of the Task does not hold")
	assert.Equal(t, "one\n", mustGit(t, r.clone, "show", prepared.Candidate+":s1.txt")+"\n")
	assert.Equal(t, "other\n", mustGit(t, r.clone, "show", prepared.Candidate+":other.txt")+"\n")

	// advance with a candidate prepared on the old tip is refused: it is not this merge.
	adv := big.mergeSpec(contracts.PublishAdvance, moved, tip)
	adv.Candidate = stale.StoryTip
	_, err = runMerge(t, r, big.workspace(t, r), adv)
	assert.ErrorContains(t, err, "is not the merge")

	adv.Candidate = prepared.Candidate
	merged, err := runMerge(t, r, big.workspace(t, r), adv)
	require.NoError(t, err)
	assert.Equal(t, contracts.OutcomeMerged, merged.Outcome)

	// Once published, the story moving again is not the Task's business.
	next := moveStory(t, r, "later.txt", "later\n")
	late, err := runMerge(t, r, big.workspace(t, r), adv)
	require.NoError(t, err)
	assert.Equal(t, contracts.OutcomeStoryMoved, late.Outcome)
	assert.Equal(t, next, late.StoryTip)
}

// A merge in conflict touches nothing and lists the files.
func TestMergeTaskInConflictTouchesNothing(t *testing.T) {
	r := newRunnerRepo(t)
	big, tip := bigWithOneSubtask(t, r, "a.txt", "from the task\n")
	moved := moveStory(t, r, "a.txt", "from the story\n")

	out, err := runMerge(t, r, big.workspace(t, r), big.mergeSpec(contracts.PublishPrepare, moved, tip))
	require.NoError(t, err)
	assert.Equal(t, contracts.OutcomeConflicts, out.Outcome)
	assert.Empty(t, out.Checkpoint)
	assert.Equal(t, []contracts.IntegrationConflict{{Path: "a.txt", Kind: "content", Code: "UU"}}, out.Conflicts)
	assert.Empty(t, out.Candidate)
	assert.Equal(t, moved, mustGit(t, r.clone, "rev-parse", "forge/idea"))
	assert.Equal(t, tip, mustGit(t, r.clone, "rev-parse", big.branch), "the branch of the Task stays")
	assert.Empty(t, out.Cleaned)

	adv := big.mergeSpec(contracts.PublishAdvance, moved, tip)
	adv.Candidate = tip
	_, err = runMerge(t, r, big.workspace(t, r), adv)
	assert.ErrorContains(t, err, "conflicting")
}

// Subtasks that leave the tree of the story as it was have nothing to merge:
// no merge commit is made, and the branch of the Task is removed.
func TestMergeTaskWithoutChangesCreatesNoCommit(t *testing.T) {
	r := newRunnerRepo(t)
	main := mustGit(t, r.clone, "rev-parse", "main")
	big := startBigTask(t, r, 3, "big", "", true)
	s := big.subtask(t, r, 1, "s1", main)
	require.Equal(t, main, s.tip, "the Subtask commits nothing")
	tip := mustGit(t, r.clone, "rev-parse", big.branch)

	out, err := runMerge(t, r, big.workspace(t, r), big.mergeSpec(contracts.PublishPrepare, main, tip))
	require.NoError(t, err)
	assert.Equal(t, contracts.OutcomeNoChanges, out.Outcome)
	assert.Equal(t, contracts.CheckpointCompleted, out.Checkpoint)
	assert.Empty(t, out.Candidate)
	assert.Equal(t, main, mustGit(t, r.clone, "rev-parse", "forge/idea"))
	assert.False(t, hasRef(r, "refs/heads/"+big.branch))
	assert.Equal(t, main, mustGit(t, r.clone, "rev-parse", out.PrivateRef))
}

// The merge needs a spec it can run, and a Task branch that is where it was
// approved.
func TestMergeTaskRefusesWhatIsNotTheApprovedTask(t *testing.T) {
	r := newRunnerRepo(t)
	main := mustGit(t, r.clone, "rev-parse", "main")
	big, tip := bigWithOneSubtask(t, r, "s1.txt", "one\n")
	ws := big.workspace(t, r)

	for name, mutate := range map[string]func(*contracts.MergeTaskSpec){
		"phase":      func(s *contracts.MergeTaskSpec) { s.Phase = "merge" },
		"title":      func(s *contracts.MergeTaskSpec) { s.Title = "uno\ndos" },
		"candidate":  func(s *contracts.MergeTaskSpec) { s.Phase = contracts.PublishAdvance },
		"private":    func(s *contracts.MergeTaskSpec) { s.PrivateRef = "refs/heads/x" },
		"same":       func(s *contracts.MergeTaskSpec) { s.TaskBranch = s.StoryBranch },
		"no source":  func(s *contracts.MergeTaskSpec) { s.SourceTip = "" },
		"bad branch": func(s *contracts.MergeTaskSpec) { s.TaskBranch = "a b" },
	} {
		spec := big.mergeSpec(contracts.PublishPrepare, main, tip)
		mutate(&spec)
		_, err := runMerge(t, r, ws, spec)
		var de *deliveryError
		require.ErrorAs(t, err, &de, name)
		assert.Equal(t, "unsupported_action", de.kind, name)
	}

	_, err := runMerge(t, r, ws, big.mergeSpec(contracts.PublishPrepare, main, main))
	assert.ErrorContains(t, err, "not at its approved tip "+short(main), "the branch of the Task is not at the tip that was approved")
	extra := commitFileOn(t, r, big.branch, "x.txt", "x\n")
	_, err = runMerge(t, r, ws, big.mergeSpec(contracts.PublishPrepare, main, tip))
	assert.ErrorContains(t, err, "not at its approved tip "+short(tip))
	assert.Equal(t, extra, mustGit(t, r.clone, "rev-parse", big.branch))
}

// commitFileOn commits file on branch (not checked out anywhere) and returns
// the new tip.
func commitFileOn(t *testing.T, r runnerRepo, branch, name, content string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "on")
	mustGit(t, r.clone, "worktree", "add", "--detach", dir, branch)
	tip := commitFile(t, dir, name, content)
	mustGit(t, r.clone, "update-ref", "refs/heads/"+branch, tip)
	mustGit(t, r.clone, "worktree", "remove", "--force", dir)
	return tip
}

// The branch of the story is the one the Task was created from: a story that
// is not at the expected tip gets no branch, and the first Task of the
// execution creates the story itself and reports it.
func TestCreateTaskBranchOnAMovedStoryCreatesNothing(t *testing.T) {
	r := newRunnerRepo(t)
	main := mustGit(t, r.clone, "rev-parse", "main")
	first := startBigTask(t, r, 3, "first", "", true)
	moved := moveStory(t, r, "other.txt", "other\n")

	out, err := runCreateBranch(t, r, first.workspace(t, r), contracts.CreateTaskBranchSpec{OperationID: "TB-second", TaskID: "second",
		StoryBranch: "forge/idea", ExpectedTip: main, Branch: gitname.TaskBranchName("forge/idea", "second")})
	require.NoError(t, err)
	assert.Equal(t, contracts.OutcomeStoryMoved, out.Outcome)
	assert.Equal(t, moved, out.StoryTip)
	assert.False(t, hasRef(r, "refs/heads/forge/idea-task-second"))

	out, err = runCreateBranch(t, r, first.workspace(t, r), contracts.CreateTaskBranchSpec{OperationID: "TB-second", TaskID: "second",
		StoryBranch: "forge/idea", ExpectedTip: moved, Branch: gitname.TaskBranchName("forge/idea", "second")})
	require.NoError(t, err)
	require.Equal(t, contracts.OutcomeCreated, out.Outcome)
	assert.Equal(t, moved, out.BaseSHA)
	assert.Nil(t, out.StoryBranch, "the story was recorded")

	// The first action of an execution creates the story, and reports it.
	r2 := newRunnerRepo(t)
	out, err = runCreateBranch(t, r2, r2.taskWS(1, "big"), contracts.CreateTaskBranchSpec{OperationID: "TB-big", TaskID: "big",
		StoryBranch: "forge/idea", Branch: gitname.TaskBranchName("forge/idea", "big")})
	require.NoError(t, err)
	require.NotNil(t, out.StoryBranch)
	assert.Equal(t, contracts.StoryBranchCreated{Name: "forge/idea", Target: "main", BaseSHA: mustGit(t, r2.clone, "rev-parse", "main")}, *out.StoryBranch)

	_, err = runCreateBranch(t, r2, r2.workspaceNoStory(), contracts.CreateTaskBranchSpec{OperationID: "TB-x", TaskID: "x", StoryBranch: "forge/idea", Branch: "forge/idea-task-x"})
	var de *deliveryError
	require.ErrorAs(t, err, &de)
	assert.Equal(t, "unsupported_action", de.kind, "a story that exists needs the tip it is expected at")
}

func (r runnerRepo) workspaceNoStory() *contracts.Workspace {
	ws := r.taskWS(1, "x")
	ws.StoryBaseSHA = "recorded"
	return ws
}

// A Task branch that was never merged is removed with the rest of the story;
// its tip stays in the report, and a branch of another execution is left.
func TestCleanupRemovesTheBranchOfATaskThatWasNeverMerged(t *testing.T) {
	r := newRunnerRepo(t)
	main := mustGit(t, r.clone, "rev-parse", "main")
	big, tip := bigWithOneSubtask(t, r, "s1.txt", "one\n")
	mustGit(t, r.clone, "branch", "forge/idea-task-other", main)
	mustGit(t, r.clone, "config", "branch.forge/idea-task-other.forge-task", "T-9")
	mustGit(t, r.clone, "config", "branch.forge/idea-task-other.forge-parent-task", "other")
	assert.Equal(t, tip, mustGit(t, r.clone, "rev-parse", big.branch))

	out := runCleanup(t, r, contracts.CleanupStorySpec{OperationID: "CL-1", StoryID: "I-1", Executions: []string{"T-1"},
		Branches: []contracts.CleanupBranch{{Name: "forge/idea", Target: "main"}}})
	assert.NotContains(t, branches(t, r), big.branch)
	assert.Contains(t, out.RemovedBranches, big.branch)
	assert.Contains(t, out.Cleaned, "rama "+big.branch+" (en "+short(tip)+")")
	assert.Contains(t, branches(t, r), "forge/idea-task-other", "another execution's branch is left")
	_, err := git(context.Background(), r.clone, "config", "--get-regexp", `^branch\.`+big.branch+`\.`)
	assert.Error(t, err)

	// A name alone says nothing: a branch that looks like a Task branch but is
	// not marked as one of the story's executions is left, and one that is not
	// under forge/ is not even accepted.
	r = newRunnerRepo(t)
	main = mustGit(t, r.clone, "rev-parse", "main")
	mustGit(t, r.clone, "branch", "forge/fix-task-list", main)
	mustGit(t, r.clone, "branch", "forge/marked-task-x", main)
	mustGit(t, r.clone, "config", "branch.forge/marked-task-x.forge-task", "T-9")
	mustGit(t, r.clone, "config", "branch.forge/marked-task-x.forge-parent-task", "x")
	out = runCleanup(t, r, contracts.CleanupStorySpec{OperationID: "CL-3", StoryID: "I-1", Executions: []string{"T-1"},
		TaskBranches: []string{"forge/fix-task-list", "forge/marked-task-x"}})
	assert.Empty(t, out.RemovedBranches)
	assert.Contains(t, branches(t, r), "forge/fix-task-list")
	assert.Contains(t, branches(t, r), "forge/marked-task-x")
	assert.Contains(t, out.Warnings, "la rama forge/fix-task-list no está marcada como rama de una Task de esta historia: se deja")
	assert.Contains(t, out.Warnings, "la rama forge/marked-task-x no está marcada como rama de una Task de esta historia: se deja")
	mustGit(t, r.clone, "branch", "feature-task-1", main)
	w0 := &Worker{cfg: Config{Workdir: r.workdir, RepoRoot: r.clone}, hub: NewHub()}
	_, err = w0.runCleanupStory(context.Background(), &contracts.RunnerAction{Kind: contracts.KindCleanupStory, StoryID: "I-1",
		Workspace: &contracts.Workspace{RepoPath: r.clone}, CleanupStory: &contracts.CleanupStorySpec{StoryID: "I-1", TaskBranches: []string{"feature-task-1"}}}, slog.New(slog.DiscardHandler))
	assert.ErrorContains(t, err, "not the branch of a task")
	assert.Contains(t, branches(t, r), "feature-task-1")

	// Named by the platform, a Task branch is accepted too; any other is not.
	r = newRunnerRepo(t)
	big, _ = bigWithOneSubtask(t, r, "s1.txt", "one\n")
	out = runCleanup(t, r, contracts.CleanupStorySpec{OperationID: "CL-2", StoryID: "I-1", Executions: []string{"T-1"}, TaskBranches: []string{big.branch}})
	assert.Contains(t, out.RemovedBranches, big.branch)
	w := &Worker{cfg: Config{Workdir: r.workdir, RepoRoot: r.clone}, hub: NewHub()}
	_, err = w.runCleanupStory(context.Background(), &contracts.RunnerAction{Kind: contracts.KindCleanupStory, StoryID: "I-1",
		Workspace: &contracts.Workspace{RepoPath: r.clone}, CleanupStory: &contracts.CleanupStorySpec{StoryID: "I-1", TaskBranches: []string{"main"}}}, slog.New(slog.DiscardHandler))
	assert.ErrorContains(t, err, "not the branch of a task")
}

// When the story is already at the merge but the cleanup fails (the private
// ref holds another commit), the action does not fail: it is a result, which
// is what the worker publishes (a failed action carries no output), with
// the checkpoint ref_advanced and the problem in Reason and Warnings; once
// the ref is right, repeating it completes.
func TestMergeTaskReportsRefAdvancedAsAResultWhenTheCleanupFails(t *testing.T) {
	r := newRunnerRepo(t)
	main := mustGit(t, r.clone, "rev-parse", "main")
	big, tip := bigWithOneSubtask(t, r, "s1.txt", "one\n")
	prepared, err := runMerge(t, r, big.workspace(t, r), big.mergeSpec(contracts.PublishPrepare, main, tip))
	require.NoError(t, err)
	adv := big.mergeSpec(contracts.PublishAdvance, main, tip)
	adv.Candidate = prepared.Candidate
	mustGit(t, r.clone, "update-ref", adv.PrivateRef, main)

	out, err := runMerge(t, r, big.workspace(t, r), adv)
	require.NoError(t, err, "a result, so that the worker publishes it")
	assert.Equal(t, contracts.OutcomeMerged, out.Outcome)
	assert.Equal(t, contracts.CheckpointRefAdvanced, out.Checkpoint)
	assert.Contains(t, out.Reason, "private ref")
	assert.Equal(t, []string{out.Reason}, out.Warnings)
	assert.Equal(t, prepared.Candidate, out.Candidate)
	assert.Equal(t, prepared.Candidate, out.StoryTip)
	assert.Equal(t, prepared.Candidate, mustGit(t, r.clone, "rev-parse", "forge/idea"), "the story did move")
	assert.True(t, hasRef(r, "refs/heads/"+big.branch), "the cleanup did not run")

	// Prepare finds the story at the merge too, and reports the same checkpoint.
	again, err := runMerge(t, r, big.workspace(t, r), big.mergeSpec(contracts.PublishPrepare, main, tip))
	require.NoError(t, err)
	assert.Equal(t, contracts.OutcomeMerged, again.Outcome)
	assert.Equal(t, contracts.CheckpointRefAdvanced, again.Checkpoint)

	mustGit(t, r.clone, "update-ref", "-d", adv.PrivateRef)
	done, err := runMerge(t, r, big.workspace(t, r), adv)
	require.NoError(t, err)
	assert.Equal(t, contracts.OutcomeMerged, done.Outcome)
	assert.Equal(t, contracts.CheckpointCompleted, done.Checkpoint)
	assert.False(t, hasRef(r, "refs/heads/"+big.branch))
}
