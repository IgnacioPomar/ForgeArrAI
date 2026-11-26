package runner

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/pkg/contracts"
)

// storyTask is a unit of the idea task T-1 the runner prepared on r: its
// recorded workspace, its worktree and the tip it was approved at.
type storyTask struct {
	ws        *contracts.Workspace
	dir, base string
	tip       string
}

// startTask creates, as the first action of unit index would, its branch
// and worktree at the published tip base of the idea (the branch of the idea
// too, for the first unit), and commits files in it in order.
func startTask(t *testing.T, r runnerRepo, index int, id, base string, files ...[2]string) storyTask {
	t.Helper()
	ws := r.taskWS(index, id)
	if index > 1 {
		ws.StoryBaseSHA, ws.Task.Base = mustGit(t, r.clone, "rev-parse", "main"), base
	}
	tw, err := prepareExecutionWorkspace(context.Background(), r.workdir, "", "T-1", ws)
	require.NoError(t, err)
	ws.StoryBaseSHA, ws.Task.Base, ws.Task.Branch = mustGit(t, r.clone, "rev-parse", "main"), base, tw.branch
	u := storyTask{ws: ws, dir: tw.dir, base: base, tip: base}
	for _, f := range files {
		u.tip = commitFile(t, tw.dir, f[0], f[1])
	}
	return u
}

// spec is the publication of u titled title, in phase.
func (u storyTask) spec(phase, title string) contracts.PublishTaskSpec {
	op := "PU-" + u.ws.Task.ID
	return contracts.PublishTaskSpec{Phase: phase, OperationID: op, StoryID: "I-1", TaskID: u.ws.Task.ID, Title: title, StoryBranch: "forge/idea",
		ExpectedTip: u.base, TaskBranch: u.ws.Task.Branch, SourceTip: u.tip, PrivateRef: "refs/forge/stories/I-1/tasks/" + op}
}

func runPublish(t *testing.T, r runnerRepo, ws *contracts.Workspace, spec contracts.PublishTaskSpec) (contracts.PublishTaskOutput, error) {
	t.Helper()
	w := &Worker{cfg: Config{Workdir: r.workdir, RepoRoot: r.clone}, hub: NewHub()}
	return w.runPublishTask(context.Background(), &contracts.RunnerAction{Kind: contracts.KindPublishTask, ExecutionID: "T-1", StepID: "publish",
		Workspace: ws, PublishTask: &spec}, slog.New(slog.DiscardHandler))
}

func publish(t *testing.T, r runnerRepo, u storyTask, title string) (prepared, published contracts.PublishTaskOutput) {
	t.Helper()
	prepared, err := runPublish(t, r, u.ws, u.spec(contracts.PublishPrepare, title))
	require.NoError(t, err)
	require.Equal(t, contracts.OutcomePrepared, prepared.Outcome, prepared.Reason)
	adv := u.spec(contracts.PublishAdvance, title)
	adv.Candidate = prepared.Candidate
	published, err = runPublish(t, r, u.ws, adv)
	require.NoError(t, err)
	require.Equal(t, contracts.OutcomePublished, published.Outcome, published.Reason)
	return prepared, published
}

func isAncestor(r runnerRepo, a, b string) bool {
	_, err := git(context.Background(), r.clone, "merge-base", "--is-ancestor", a, b)
	return err == nil
}

// Each unit is published as one commit on the idea, titled with the unit,
// whose only parent is the published tip and whose tree is the tip of the
// unit; its private commits are not ancestors of the idea. Prepare moves
// nothing; advance moves the idea and removes the branch and the worktree of
// the unit, its tip kept under the private ref. The target never moves and
// nothing is pushed.
func TestPublishSquashesEachTaskIntoOneCommitOnTheStory(t *testing.T) {
	r := newRunnerRepo(t)
	main := mustGit(t, r.clone, "rev-parse", "main")
	first := startTask(t, r, 1, "sub", main, [2]string{"sub.txt", "sub\n"}, [2]string{"sub.txt", "sub, fixed\n"})

	prepared, err := runPublish(t, r, first.ws, first.spec(contracts.PublishPrepare, "Add Sub"))
	require.NoError(t, err)
	require.Equal(t, contracts.OutcomePrepared, prepared.Outcome)
	assert.Equal(t, main, prepared.StoryTip)
	assert.Equal(t, main, mustGit(t, r.clone, "rev-parse", "forge/idea"), "prepare moves nothing")
	assert.Equal(t, first.tip, mustGit(t, r.clone, "rev-parse", first.ws.Task.Branch))
	assert.Equal(t, main+"", mustGit(t, r.clone, "rev-parse", prepared.Candidate+"^"), "one parent: the published tip")
	assert.Equal(t, mustGit(t, r.clone, "rev-parse", first.tip+"^{tree}"), prepared.CandidateTree)
	assert.Equal(t, prepared.CandidateTree, prepared.SourceTree)
	assert.Equal(t, prepared.CandidateTree, mustGit(t, r.clone, "rev-parse", prepared.Candidate+"^{tree}"))
	assert.Equal(t, "Add Sub\n\nForge-Story: I-1\nForge-Task: sub\nForge-Operation: PU-sub\nForge-Source-Branch: "+first.ws.Task.Branch+
		"\nForge-Source-Tip: "+first.tip, mustGit(t, r.clone, "log", "-1", "--format=%B", prepared.Candidate))
	assert.Equal(t, mustGit(t, r.clone, "log", "-1", "--format=%an <%ae> %ad", first.tip), mustGit(t, r.clone, "log", "-1", "--format=%an <%ae> %ad", prepared.Candidate))

	adv := first.spec(contracts.PublishAdvance, "Add Sub")
	adv.Candidate = prepared.Candidate
	published, err := runPublish(t, r, first.ws, adv)
	require.NoError(t, err)
	require.Equal(t, contracts.OutcomePublished, published.Outcome)
	assert.Equal(t, prepared.Candidate, published.Candidate)
	assert.Equal(t, prepared.Candidate, published.StoryTip)
	assert.Equal(t, prepared.Candidate, mustGit(t, r.clone, "rev-parse", "forge/idea"))
	assert.Equal(t, "refs/forge/stories/I-1/tasks/PU-sub", published.PrivateRef)
	assert.Equal(t, first.tip, mustGit(t, r.clone, "rev-parse", "refs/forge/stories/I-1/tasks/PU-sub"), "the private tip is kept")
	assert.False(t, hasRef(r, "refs/heads/"+first.ws.Task.Branch), "the branch of the unit is gone")
	assert.NoDirExists(t, first.dir, "and so is its worktree")
	assert.Equal(t, []string{first.dir, "refs/heads/" + first.ws.Task.Branch}, published.Cleaned)
	assert.Empty(t, published.Warnings)
	_, err = git(context.Background(), r.clone, "config", "--get-regexp", `^branch\.`+first.ws.Task.Branch+`\.`)
	assert.Error(t, err, "nor its configuration")

	second := startTask(t, r, 2, "cli", published.Candidate, [2]string{"cli.txt", "cli\n"})
	_, last := publish(t, r, second, "Add the CLI")
	assert.Equal(t, []string{"Add the CLI", "Add Sub"}, strings.Split(mustGit(t, r.clone, "log", "--format=%s", "main..forge/idea"), "\n"), "one commit per unit")
	for _, c := range strings.Split(mustGit(t, r.clone, "rev-list", "--parents", "main..forge/idea"), "\n") {
		assert.Len(t, strings.Fields(c), 2, "no merges: %s", c)
	}
	assert.False(t, isAncestor(r, first.tip, "forge/idea"), "the private commits of a unit are not in the idea")
	assert.False(t, isAncestor(r, second.tip, "forge/idea"))
	assert.Equal(t, "sub, fixed\n", mustGit(t, r.clone, "show", last.Candidate+":sub.txt")+"\n")
	assert.Equal(t, main, mustGit(t, r.clone, "rev-parse", "main"), "the target does not move")
	assert.Equal(t, main, mustGit(t, r.origin, "rev-parse", "main"), "nothing is pushed")
	assert.Empty(t, mustGit(t, r.clone, "branch", "--list", "agent_*"))
}

// Publishing the same tip again is the same publication: prepare gives the
// same commit, and once the idea is there both phases report it published
// and finish what was left (here, after a crash right after the idea moved:
// the branch and the worktree of the unit were still there).
func TestPublishCanBeRepeatedAndRecoversAfterACrash(t *testing.T) {
	r := newRunnerRepo(t)
	main := mustGit(t, r.clone, "rev-parse", "main")
	u := startTask(t, r, 1, "sub", main, [2]string{"sub.txt", "sub\n"})
	once, err := runPublish(t, r, u.ws, u.spec(contracts.PublishPrepare, "Add Sub"))
	require.NoError(t, err)
	twice, err := runPublish(t, r, u.ws, u.spec(contracts.PublishPrepare, "Add Sub"))
	require.NoError(t, err)
	assert.Equal(t, once.Candidate, twice.Candidate, "the same tip gives the same commit")

	// The idea advanced but the runner stopped before it cleaned up.
	mustGit(t, r.clone, "update-ref", "refs/heads/forge/idea", once.Candidate, main)
	for _, phase := range []string{contracts.PublishAdvance, contracts.PublishPrepare, contracts.PublishAdvance} {
		spec := u.spec(phase, "Add Sub")
		spec.Candidate = once.Candidate
		out, err := runPublish(t, r, u.ws, spec)
		require.NoError(t, err, phase)
		assert.Equal(t, contracts.OutcomePublished, out.Outcome, phase)
		assert.Equal(t, once.Candidate, out.Candidate, phase)
		assert.Equal(t, once.Candidate, mustGit(t, r.clone, "rev-parse", "forge/idea"))
	}
	assert.False(t, hasRef(r, "refs/heads/"+u.ws.Task.Branch))
	assert.NoDirExists(t, u.dir)
	assert.Equal(t, u.tip, mustGit(t, r.clone, "rev-parse", "refs/forge/stories/I-1/tasks/PU-sub"))
	assert.Equal(t, "1", mustGit(t, r.clone, "rev-list", "--count", "main..forge/idea"), "published once")
}

// A unit whose changes cancel out has nothing to publish: no commit is
// created, the idea stays where it was, and its branch and worktree go.
func TestPublishWithoutChangesCreatesNoCommit(t *testing.T) {
	r := newRunnerRepo(t)
	main := mustGit(t, r.clone, "rev-parse", "main")
	u := startTask(t, r, 1, "sub", main, [2]string{"a.txt", "two\n"}, [2]string{"a.txt", "one\n"})
	out, err := runPublish(t, r, u.ws, u.spec(contracts.PublishPrepare, "Add Sub"))
	require.NoError(t, err)
	assert.Equal(t, contracts.OutcomeNoChanges, out.Outcome)
	assert.Empty(t, out.Candidate)
	assert.Contains(t, out.Reason, "no hay nada que publicar")
	assert.Equal(t, main, out.StoryTip)
	assert.Equal(t, main, mustGit(t, r.clone, "rev-parse", "forge/idea"))
	assert.False(t, hasRef(r, "refs/heads/"+u.ws.Task.Branch))
	assert.NoDirExists(t, u.dir)
	assert.Equal(t, u.tip, mustGit(t, r.clone, "rev-parse", "refs/forge/stories/I-1/tasks/PU-sub"))

	again, err := runPublish(t, r, u.ws, u.spec(contracts.PublishPrepare, "Add Sub"))
	require.NoError(t, err)
	assert.Equal(t, contracts.OutcomeNoChanges, again.Outcome, "repeating it changes nothing")
}

// An idea that is not at its published tip is left as it is, and so is the
// unit: nothing is published.
func TestPublishLeavesAnStoryThatMoved(t *testing.T) {
	r := newRunnerRepo(t)
	main := mustGit(t, r.clone, "rev-parse", "main")
	u := startTask(t, r, 1, "sub", main, [2]string{"sub.txt", "sub\n"})
	prepared, err := runPublish(t, r, u.ws, u.spec(contracts.PublishPrepare, "Add Sub"))
	require.NoError(t, err)

	other := mustGit(t, r.clone, "commit-tree", "-p", main, "-m", "by hand", mustGit(t, r.clone, "rev-parse", main+"^{tree}"))
	mustGit(t, r.clone, "update-ref", "refs/heads/forge/idea", other, main)
	for _, phase := range []string{contracts.PublishAdvance, contracts.PublishPrepare} {
		spec := u.spec(phase, "Add Sub")
		spec.Candidate = prepared.Candidate
		out, err := runPublish(t, r, u.ws, spec)
		require.NoError(t, err, phase)
		assert.Equal(t, contracts.OutcomeStoryMoved, out.Outcome, phase)
		assert.Equal(t, other, out.StoryTip)
		assert.Contains(t, out.Reason, "no en su punta publicada")
	}
	assert.Equal(t, other, mustGit(t, r.clone, "rev-parse", "forge/idea"))
	assert.Equal(t, u.tip, mustGit(t, r.clone, "rev-parse", u.ws.Task.Branch), "the unit is kept")
	assert.DirExists(t, u.dir)
	assert.False(t, hasRef(r, "refs/forge/stories/I-1/tasks/PU-sub"))
}

// The idea checked out where someone works advances there by fast-forward
// when that tree is clean, and is left as it is when it has changes.
func TestPublishIntoACheckedOutStory(t *testing.T) {
	r := newRunnerRepo(t)
	main := mustGit(t, r.clone, "rev-parse", "main")
	u := startTask(t, r, 1, "sub", main, [2]string{"sub.txt", "sub\n"})
	checkout := filepath.Join(t.TempDir(), "idea")
	mustGit(t, r.clone, "worktree", "add", checkout, "forge/idea")
	require.NoError(t, os.WriteFile(filepath.Join(checkout, "a.txt"), []byte("local edit\n"), 0o644))

	prepared, err := runPublish(t, r, u.ws, u.spec(contracts.PublishPrepare, "Add Sub"))
	require.NoError(t, err)
	adv := u.spec(contracts.PublishAdvance, "Add Sub")
	adv.Candidate = prepared.Candidate
	out, err := runPublish(t, r, u.ws, adv)
	require.NoError(t, err)
	assert.Equal(t, contracts.OutcomeBlocked, out.Outcome)
	assert.Contains(t, out.Reason, "cambios sin confirmar")
	assert.Equal(t, main, mustGit(t, r.clone, "rev-parse", "forge/idea"))
	assert.DirExists(t, u.dir, "nothing is cleaned")

	mustGit(t, checkout, "checkout", "--", "a.txt")
	out, err = runPublish(t, r, u.ws, adv)
	require.NoError(t, err)
	assert.Equal(t, contracts.OutcomePublished, out.Outcome)
	assert.Equal(t, prepared.Candidate, mustGit(t, checkout, "rev-parse", "HEAD"))
	assert.FileExists(t, filepath.Join(checkout, "sub.txt"), "the checkout moved with its files")
}

// What is not the approved squash of a unit that starts at the published
// tip of the idea is refused.
func TestPublishRefusesWhatIsNotTheApprovedTask(t *testing.T) {
	r := newRunnerRepo(t)
	main := mustGit(t, r.clone, "rev-parse", "main")
	u := startTask(t, r, 1, "sub", main, [2]string{"sub.txt", "sub\n"})
	invalidKind := func(err error) string {
		var dErr *deliveryError
		require.ErrorAs(t, err, &dErr)
		return dErr.kind
	}

	moved := u.spec(contracts.PublishPrepare, "Add Sub")
	moved.SourceTip = main
	_, err := runPublish(t, r, u.ws, moved)
	assert.Equal(t, "publish_invalid", invalidKind(err), "the branch of the unit is not at the approved tip")

	unrelated := mustGit(t, r.clone, "commit-tree", "-m", "orphan", mustGit(t, r.clone, "rev-parse", main+"^{tree}"))
	mustGit(t, r.clone, "update-ref", "refs/heads/"+u.ws.Task.Branch, unrelated, u.tip)
	off := u.spec(contracts.PublishPrepare, "Add Sub")
	off.SourceTip = unrelated
	_, err = runPublish(t, r, u.ws, off)
	assert.Equal(t, "publish_invalid", invalidKind(err), "the unit does not start at the published tip")
	mustGit(t, r.clone, "update-ref", "refs/heads/"+u.ws.Task.Branch, u.tip, unrelated)

	prepared, err := runPublish(t, r, u.ws, u.spec(contracts.PublishPrepare, "Add Sub"))
	require.NoError(t, err)
	forged := u.spec(contracts.PublishAdvance, "Add Sub")
	forged.Candidate = u.tip
	_, err = runPublish(t, r, u.ws, forged)
	assert.Equal(t, "publish_invalid", invalidKind(err), "the candidate is not the squash")
	assert.Equal(t, main, mustGit(t, r.clone, "rev-parse", "forge/idea"))
	assert.NotEmpty(t, prepared.Candidate)

	for name, mutate := range map[string]func(*contracts.PublishTaskSpec){
		"a title of two lines":    func(s *contracts.PublishTaskSpec) { s.Title = "Add\nSub" },
		"an empty title":          func(s *contracts.PublishTaskSpec) { s.Title = "  " },
		"an unknown phase":        func(s *contracts.PublishTaskSpec) { s.Phase = "merge" },
		"advance, no candidate":   func(s *contracts.PublishTaskSpec) { s.Phase = contracts.PublishAdvance },
		"a ref out of refs/forge": func(s *contracts.PublishTaskSpec) { s.PrivateRef = "refs/heads/keep" },
	} {
		spec := u.spec(contracts.PublishPrepare, "Add Sub")
		mutate(&spec)
		_, err := runPublish(t, r, u.ws, spec)
		require.Error(t, err, name)
		assert.Equal(t, "unsupported_action", invalidKind(err), name)
	}
}

// The checks of the gate run in a worktree of the candidate, detached, that
// the advance removes; changes left in the worktree of the unit are kept
// aside before it goes, and reported.
func TestCandidateWorktreeAndCleanup(t *testing.T) {
	r := newRunnerRepo(t)
	ctx := context.Background()
	main := mustGit(t, r.clone, "rev-parse", "main")
	u := startTask(t, r, 1, "sub", main, [2]string{"sub.txt", "sub\n"})
	prepared, err := runPublish(t, r, u.ws, u.spec(contracts.PublishPrepare, "Add Sub"))
	require.NoError(t, err)

	ws := *u.ws
	task := *ws.Task
	task.Candidate, ws.Task = prepared.Candidate, &task
	tw, err := prepareExecutionWorkspace(ctx, r.workdir, "", "T-1", &ws)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(r.workdir, "executions", "T-1", "tasks", "1", "publish"), tw.dir)
	assert.Equal(t, prepared.Candidate, mustGit(t, tw.dir, "rev-parse", "HEAD"))
	_, err = git(ctx, tw.dir, "symbolic-ref", "-q", "HEAD")
	assert.Error(t, err, "detached: no branch is checked out there")
	require.NotNil(t, tw.guard, "the checks must not touch the branches")
	assert.Equal(t, u.tip, mustGit(t, u.dir, "rev-parse", "HEAD"), "the worktree of the unit is not touched")
	again, err := prepareExecutionWorkspace(ctx, r.workdir, "", "T-1", &ws)
	require.NoError(t, err)
	assert.Equal(t, tw.dir, again.dir, "reused")
	mustGit(t, tw.dir, "update-ref", "refs/heads/forge/idea", prepared.Candidate, main)
	assert.ErrorContains(t, tw.guard.check(), "refs/heads/forge/idea moved")
	assert.Equal(t, main, mustGit(t, r.clone, "rev-parse", "forge/idea"), "restored")

	require.NoError(t, os.WriteFile(filepath.Join(u.dir, "stray.txt"), []byte("left behind\n"), 0o644))
	adv := u.spec(contracts.PublishAdvance, "Add Sub")
	adv.Candidate = prepared.Candidate
	out, err := runPublish(t, r, u.ws, adv)
	require.NoError(t, err)
	assert.Equal(t, contracts.OutcomePublished, out.Outcome)
	assert.Equal(t, []string{tw.dir, u.dir, "refs/heads/" + u.ws.Task.Branch}, out.Cleaned)
	assert.NoDirExists(t, tw.dir)
	assert.NoDirExists(t, u.dir)
	require.Len(t, out.Warnings, 1)
	assert.Contains(t, out.Warnings[0], "stray.txt")
	saved := false
	for _, kept := range strings.Fields(mustGit(t, r.clone, "for-each-ref", "--format=%(objectname)", "refs/forge/abandoned/T-1/")) {
		if body, err := git(ctx, r.clone, "show", kept+":stray.txt"); err == nil {
			saved = body == "left behind"
		}
	}
	assert.True(t, saved, "the change left in the worktree of the unit is kept aside")
	assert.NotContains(t, mustGit(t, r.clone, "worktree", "list", "--porcelain"), filepath.Join("T-1", "tasks"))
}

// A check of the gate runs on the candidate itself and reports it, with its
// tree; one that moves a branch it must not is an execution error and the
// branch is put back.
func TestCheckOfTheGateRunsOnTheCandidate(t *testing.T) {
	r := newRunnerRepo(t)
	main := mustGit(t, r.clone, "rev-parse", "main")
	u := startTask(t, r, 1, "sub", main, [2]string{"sub.txt", "sub\n"})
	prepared, err := runPublish(t, r, u.ws, u.spec(contracts.PublishPrepare, "Add Sub"))
	require.NoError(t, err)
	ws := *u.ws
	task := *ws.Task
	task.Candidate, ws.Task = prepared.Candidate, &task
	w := &Worker{cfg: Config{Workdir: r.workdir, RepoRoot: r.clone}, hub: NewHub()}
	check := func(command string) contracts.ToolOutput {
		return w.runTool(context.Background(), &contracts.RunnerAction{ID: "W-check", Attempt: 1, Kind: "tool", ExecutionID: "T-1", StepID: "tests", Workspace: &ws,
			Tool: &contracts.ToolSpec{Command: []string{"sh", "-c", command}, Evaluator: contracts.EvaluatorExitCode, TargetCommit: prepared.Candidate}},
			&eventSink{wake: make(chan struct{}, 1)})
	}

	out := check("grep -q sub sub.txt && test -z \"$(git status --porcelain)\"")
	require.Equal(t, contracts.OutcomeTestsPassed, out.Outcome, out.Diagnostic)
	assert.Equal(t, prepared.Candidate, out.TargetCommit)
	assert.Equal(t, prepared.CandidateTree, out.TargetTree)

	out = check("git update-ref refs/heads/forge/idea HEAD")
	assert.Equal(t, contracts.OutcomeExecutionError, out.Outcome)
	assert.Equal(t, "refs_moved", out.Classification)
	assert.Equal(t, main, mustGit(t, r.clone, "rev-parse", "forge/idea"))
}

// The steps of the final stage work, like a unit, on a branch of their own
// that starts at the published tip of the idea; what they change is
// published into it as one more squash commit, titled for the repair.
func TestTheRepairOfTheFinalStageIsPublishedLikeATask(t *testing.T) {
	r := newRunnerRepo(t)
	main := mustGit(t, r.clone, "rev-parse", "main")
	first := startTask(t, r, 1, "sub", main, [2]string{"sub.txt", "sub\n"})
	_, published := publish(t, r, first, "Add Sub")

	repair := startTask(t, r, 2, contracts.FinalTaskID, published.Candidate, [2]string{"sub.txt", "sub, repaired\n"}, [2]string{"fix.txt", "fix\n"})
	_, last := publish(t, r, repair, "Reparación final de la idea")

	assert.Equal(t, []string{"Reparación final de la idea", "Add Sub"}, strings.Split(mustGit(t, r.clone, "log", "--format=%s", "main..forge/idea"), "\n"))
	assert.Equal(t, published.Candidate, mustGit(t, r.clone, "rev-parse", last.Candidate+"^"), "on the tip the first unit published")
	assert.Contains(t, mustGit(t, r.clone, "log", "-1", "--format=%B", last.Candidate), "Forge-Task: final\n")
	assert.Equal(t, main, mustGit(t, r.clone, "rev-parse", "main"), "the target never moves")
	assert.False(t, hasRef(r, "refs/heads/"+repair.ws.Task.Branch))
	assert.NoDirExists(t, repair.dir)
}

// legacyCandidate is the squash of u as a runner of before the agile
// vocabulary created it: the same commit with the trailers Forge-Idea and
// Forge-Unit.
func legacyCandidate(t *testing.T, r runnerRepo, u storyTask, title string) string {
	t.Helper()
	spec := u.spec(contracts.PublishPrepare, title)
	p := publication{repo: r.clone, spec: &spec}
	s, err := p.resolve(context.Background())
	require.NoError(t, err)
	old, err := p.squash(context.Background(), s, true)
	require.NoError(t, err)
	current, err := p.squash(context.Background(), s, false)
	require.NoError(t, err)
	require.NotEqual(t, current, old, "the trailers are part of the commit")
	require.Contains(t, mustGit(t, r.clone, "log", "-1", "--format=%B", old), "Forge-Idea: I-1\nForge-Unit: sub\n")
	return old
}

// A publication prepared by a runner that wrote Forge-Idea and Forge-Unit is
// advanced by the one that writes Forge-Story and Forge-Task: the candidate
// is the same squash with the old trailers, and it is published as it is.
func TestPublishAdvancesACandidatePreparedWithTheOldTrailers(t *testing.T) {
	r := newRunnerRepo(t)
	main := mustGit(t, r.clone, "rev-parse", "main")
	u := startTask(t, r, 1, "sub", main, [2]string{"sub.txt", "sub\n"})
	old := legacyCandidate(t, r, u, "Add Sub")

	spec := u.spec(contracts.PublishAdvance, "Add Sub")
	spec.Candidate = old
	out, err := runPublish(t, r, u.ws, spec)
	require.NoError(t, err)
	require.Equal(t, contracts.OutcomePublished, out.Outcome, out.Reason)
	assert.Equal(t, old, out.Candidate)
	assert.Equal(t, old, mustGit(t, r.clone, "rev-parse", "forge/idea"))
	assert.False(t, hasRef(r, "refs/heads/"+u.ws.Task.Branch))
	assert.Equal(t, u.tip, mustGit(t, r.clone, "rev-parse", "refs/forge/stories/I-1/tasks/PU-sub"))

	// A candidate that is neither of the two squashes is still refused.
	other := startTask(t, r, 2, "cli", old, [2]string{"cli.txt", "cli\n"})
	bad := other.spec(contracts.PublishAdvance, "Add the CLI")
	bad.Candidate = old
	_, err = runPublish(t, r, other.ws, bad)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is not the squash")
}

// The idea is already at the squash with the old trailers, as an earlier
// attempt whose result was lost left it: both phases report it published, with
// that commit.
func TestPublishRecognisesAStoryAlreadyAtTheOldSquash(t *testing.T) {
	r := newRunnerRepo(t)
	main := mustGit(t, r.clone, "rev-parse", "main")
	u := startTask(t, r, 1, "sub", main, [2]string{"sub.txt", "sub\n"})
	old := legacyCandidate(t, r, u, "Add Sub")
	mustGit(t, r.clone, "update-ref", "refs/heads/forge/idea", old, main)

	for _, phase := range []string{contracts.PublishAdvance, contracts.PublishPrepare, contracts.PublishAdvance} {
		spec := u.spec(phase, "Add Sub")
		spec.Candidate = old
		out, err := runPublish(t, r, u.ws, spec)
		require.NoError(t, err, phase)
		assert.Equal(t, contracts.OutcomePublished, out.Outcome, phase+": "+out.Reason)
		assert.Equal(t, old, out.Candidate, phase)
		assert.Equal(t, old, out.StoryTip, phase)
	}
	assert.Equal(t, old, mustGit(t, r.clone, "rev-parse", "forge/idea"))
	assert.Equal(t, "1", mustGit(t, r.clone, "rev-list", "--count", "main..forge/idea"), "published once")
	assert.False(t, hasRef(r, "refs/heads/"+u.ws.Task.Branch))
}
