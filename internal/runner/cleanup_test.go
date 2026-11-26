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

func runCleanup(t *testing.T, r runnerRepo, spec contracts.CleanupStorySpec) contracts.CleanupStoryOutput {
	t.Helper()
	w := &Worker{cfg: Config{Workdir: r.workdir, RepoRoot: r.clone}, hub: NewHub()}
	out, err := w.runCleanupStory(context.Background(), &contracts.RunnerAction{Kind: contracts.KindCleanupStory, StoryID: spec.StoryID,
		StepID: contracts.KindCleanupStory, Workspace: &contracts.Workspace{RepoPath: r.clone}, CleanupStory: &spec}, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	require.Equal(t, contracts.OutcomeCleaned, out.Outcome)
	return out
}

func lines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// branches lists the local branches of r.
func branches(t *testing.T, r runnerRepo) []string {
	t.Helper()
	return lines(mustGit(t, r.clone, "branch", "--format=%(refname:short)"))
}

// worktrees lists the worktrees of r besides the clone itself.
func worktrees(t *testing.T, r runnerRepo) []string {
	t.Helper()
	var out []string
	for _, line := range lines(mustGit(t, r.clone, "worktree", "list", "--porcelain")) {
		if dir, ok := strings.CutPrefix(line, "worktree "); ok && dir != realPath(r.clone) {
			out = append(out, dir)
		}
	}
	return out
}

// planningCheckout creates the planning checkout of the idea I-1 on r.
func planningCheckout(t *testing.T, r runnerRepo) string {
	t.Helper()
	dir, _, _, err := prepareReadOnly(context.Background(), r.workdir, r.clone, "I-1", &contracts.Workspace{RepoPath: r.clone, Branch: "main",
		BaseRef: "main", ReadOnly: true})
	require.NoError(t, err)
	return dir
}

// twoTaskStory publishes two units of the idea I-1 (task T-1) on forge/idea
// and returns the published tip.
func twoTaskStory(t *testing.T, r runnerRepo) string {
	t.Helper()
	main := mustGit(t, r.clone, "rev-parse", "main")
	first := startTask(t, r, 1, "U1", main, [2]string{"sub.txt", "sub\n"})
	_, published := publish(t, r, first, "Unidad uno")
	second := startTask(t, r, 2, "U2", published.StoryTip, [2]string{"cli.txt", "cli\n"})
	_, published = publish(t, r, second, "Unidad dos")
	return published.StoryTip
}

// After the integration, the cleanup leaves no trace of the idea in the
// local copy: no worktrees (of its units, its candidates or its planning
// checkout), no agent_ or candidate branches, no hidden refs, and the branch
// of the idea is gone too, as it is contained in its target. What a worktree
// held uncommitted is listed before it is removed. The history stays in the
// target: the merge and the squash of each unit. Repeating it does nothing.
func TestCleanupAfterTheIntegrationLeavesNoTrace(t *testing.T) {
	r := newRunnerRepo(t)
	checkout := planningCheckout(t, r)
	tip := twoTaskStory(t, r)
	// A unit that never got published, with uncommitted work.
	third := startTask(t, r, 3, "U3", tip, [2]string{"wip.txt", "wip\n"})
	require.NoError(t, os.WriteFile(filepath.Join(third.dir, "draft.txt"), []byte("draft\n"), 0o644))
	mustGit(t, r.clone, "update-ref", "refs/forge/abandoned/T-1/"+third.tip, third.tip)

	i := readyStory{r: r, target: "main", base: mustGit(t, r.clone, "rev-parse", "main"), tip: tip}
	stale := preparedStory(t, i) // IO-1, left behind
	prep := prepareStory(t, i, "IO-2")
	require.Equal(t, contracts.OutcomePrepared, prep.Outcome, prep.Reason)
	require.Equal(t, contracts.OutcomeIntegrated, publishStory(t, i, i.publishSpec("IO-2", prep)).Outcome)
	require.NotEmpty(t, worktrees(t, r))

	spec := contracts.CleanupStorySpec{OperationID: "CL-1", StoryID: "I-1", Executions: []string{"T-1"},
		Branches:     []contracts.CleanupBranch{{Name: "forge/idea", Target: "main"}},
		TaskBranches: []string{third.ws.Task.Branch},
		Candidates: []contracts.CleanupCandidate{
			{OperationID: "IO-1", Ref: "refs/heads/forge/integrations/IO-1", Candidate: stale.Candidate, StoryBranch: "forge/idea", Target: "main"},
			{OperationID: "IO-2", Ref: "refs/heads/forge/integrations/IO-2", Candidate: prep.Candidate, StoryBranch: "forge/idea", Target: "main"},
		}}
	out := runCleanup(t, r, spec)
	assert.Empty(t, out.Errors)
	assert.Equal(t, []string{"main"}, branches(t, r))
	assert.Empty(t, worktrees(t, r))
	assert.Empty(t, mustGit(t, r.clone, "for-each-ref", "refs/forge"))
	assert.NoDirExists(t, checkout)
	assert.NoDirExists(t, filepath.Join(r.workdir, "stories", "I-1"))
	assert.NoDirExists(t, filepath.Join(r.workdir, "executions", "T-1"), "only empty directories were left")
	assert.Equal(t, []string{"Merge branch 'forge/idea' into main", "Unidad dos", "Unidad uno"},
		lines(mustGit(t, r.clone, "log", "--topo-order", "--format=%s", "main^1..main")), "the history stays in the target")
	assert.Equal(t, prep.Candidate, mustGit(t, r.clone, "rev-parse", "main"), "the target is not touched")

	assert.Contains(t, out.Cleaned, "rama forge/idea (en "+short(tip)+"), contenida en main")
	assert.Contains(t, out.Cleaned, "rama "+third.ws.Task.Branch+" (en "+short(third.tip)+")")
	assert.Contains(t, out.Cleaned, "rama forge/integrations/IO-1 (en "+short(stale.Candidate)+")")
	assert.Contains(t, out.Cleaned, "worktree "+realPath(third.dir))
	assert.Contains(t, out.Cleaned, "referencia refs/forge/abandoned/T-1/"+third.tip+" (en "+short(third.tip)+")")
	assert.Contains(t, out.Cleaned, "referencia refs/forge/stories/I-1/tasks/PU-U1 (en "+short(mustGitAt(t, out, "PU-U1"))+")")
	assert.ElementsMatch(t, []string{"forge/integrations/IO-1", third.ws.Task.Branch, "forge/idea"}, out.RemovedBranches)
	assert.Empty(t, out.Kept)
	require.Len(t, out.Warnings, 1, out.Warnings)
	assert.Contains(t, out.Warnings[0], "cambios sin confirmar")
	assert.Contains(t, out.Warnings[0], "draft.txt", "the uncommitted files are listed before the worktree is removed")

	again := runCleanup(t, r, spec)
	assert.Empty(t, again.Cleaned, "repeating it finds nothing left")
	assert.Empty(t, again.Kept)
	assert.Empty(t, again.Warnings)
	assert.Empty(t, again.Errors)
}

// mustGitAt finds in what the cleanup removed the commit the private ref of
// the publication op was at.
func mustGitAt(t *testing.T, out contracts.CleanupStoryOutput, op string) string {
	t.Helper()
	for _, c := range out.Cleaned {
		if rest, ok := strings.CutPrefix(c, "referencia refs/forge/stories/I-1/tasks/"+op+" (en "); ok {
			return strings.TrimSuffix(rest, ")")
		}
	}
	t.Fatalf("the private ref of %s was not removed: %v", op, out.Cleaned)
	return ""
}

// An idea archived without integrating keeps only its branch: of every
// generation not contained in its target. One that is contained (it never
// got a commit) goes, like the worktrees, branches and refs of its units.
func TestCleanupOfAnStoryNotIntegratedKeepsOnlyItsBranch(t *testing.T) {
	r := newRunnerRepo(t)
	main := mustGit(t, r.clone, "rev-parse", "main")
	tip := twoTaskStory(t, r)
	third := startTask(t, r, 3, "U3", tip, [2]string{"wip.txt", "wip\n"})
	mustGit(t, r.clone, "branch", "forge/idea_2", tip)  // a superseded generation, with the work
	mustGit(t, r.clone, "branch", "forge/idea_3", main) // a generation that never got a commit

	out := runCleanup(t, r, contracts.CleanupStorySpec{OperationID: "CL-1", StoryID: "I-1", Executions: []string{"T-1"},
		Branches: []contracts.CleanupBranch{{Name: "forge/idea", Target: "main"}, {Name: "forge/idea_2", Target: "main"},
			{Name: "forge/idea_3", Target: "main"}}})
	assert.Empty(t, out.Errors)
	assert.Empty(t, out.Warnings)
	assert.ElementsMatch(t, []string{"forge/idea", "forge/idea_2", "main"}, branches(t, r))
	assert.Equal(t, tip, mustGit(t, r.clone, "rev-parse", "forge/idea"), "the branch of the idea is kept as it was")
	assert.Equal(t, main, mustGit(t, r.clone, "rev-parse", "main"))
	assert.Empty(t, worktrees(t, r))
	assert.Empty(t, mustGit(t, r.clone, "for-each-ref", "refs/forge"))
	assert.ElementsMatch(t, []string{third.ws.Task.Branch, "forge/idea_3"}, out.RemovedBranches,
		"the branch of the unit is found by its task, even if the platform did not list it")
	assert.Equal(t, []string{
		"rama forge/idea (en " + short(tip) + "): no está integrada en main, se conserva",
		"rama forge/idea_2 (en " + short(tip) + "): no está integrada en main, se conserva",
	}, out.Kept)
}

// The cleanup never touches what is not the idea's: the target, other
// branches, a branch of the idea checked out in a worktree of someone else,
// a unit branch of another task, the hidden refs and worktrees of other
// ideas and tasks, or a checkout of another repository left in its
// directories.
func TestCleanupLeavesWhatIsNotTheStories(t *testing.T) {
	r := newRunnerRepo(t)
	tip := twoTaskStory(t, r)
	main := mustGit(t, r.clone, "rev-parse", "main")
	mustGit(t, r.clone, "branch", "forge/other", tip)
	mustGit(t, r.clone, "branch", "agent_20260101T000000", tip)
	mustGit(t, r.clone, "config", "branch.agent_20260101T000000.forge-task", "T-9")
	mustGit(t, r.clone, "update-ref", "refs/forge/ideas/I-2/units/PU-x", tip)
	mustGit(t, r.clone, "update-ref", "refs/forge/abandoned/T-2/"+tip, tip)
	other, _ := deliver(t, r, "T-2", "other.txt")
	foreign := filepath.Join(r.workdir, "executions", "T-1", "foreign")
	mustGit(t, r.workdir, "init", "-q", foreign)
	mine := filepath.Join(t.TempDir(), "mine")
	mustGit(t, r.clone, "worktree", "add", "-q", mine, "forge/idea")

	out := runCleanup(t, r, contracts.CleanupStorySpec{OperationID: "CL-1", StoryID: "I-1", Executions: []string{"T-1"},
		Branches:     []contracts.CleanupBranch{{Name: "forge/idea", Target: "main"}, {Name: "main", Target: "main"}},
		TaskBranches: []string{"agent_20260101T000000"}})
	assert.Empty(t, out.Errors)
	assert.ElementsMatch(t, []string{"agent_20260101T000000", "forge/T-2", "forge/idea", "forge/other", "main"}, branches(t, r))
	assert.Equal(t, main, mustGit(t, r.clone, "rev-parse", "main"))
	assert.ElementsMatch(t, []string{realPath(other), realPath(mine)}, worktrees(t, r))
	assert.Equal(t, []string{"refs/forge/abandoned/T-2/" + tip, "refs/forge/ideas/I-2/units/PU-x"},
		lines(mustGit(t, r.clone, "for-each-ref", "--format=%(refname)", "refs/forge")))
	assert.DirExists(t, foreign)
	assert.Empty(t, out.RemovedBranches)
	assert.Contains(t, out.Warnings, "la rama agent_20260101T000000 es de la ejecución T-9, no de esta historia: se deja")
	assert.Contains(t, out.Warnings, "la rama main es el destino de una rama de la historia: no se toca")
	assert.Contains(t, out.Warnings, foreign+" no es un worktree de "+r.clone+": se deja como está")
	assert.Contains(t, strings.Join(out.Kept, "\n"), "rama forge/idea (en "+short(tip)+"): no está integrada en main")
}

// A branch of the idea contained in its target but checked out somewhere
// else is left.
func TestCleanupLeavesABranchCheckedOutElsewhere(t *testing.T) {
	r := newRunnerRepo(t)
	main := mustGit(t, r.clone, "rev-parse", "main")
	mustGit(t, r.clone, "branch", "forge/idea", main)
	mine := filepath.Join(t.TempDir(), "mine")
	mustGit(t, r.clone, "worktree", "add", "-q", mine, "forge/idea")

	out := runCleanup(t, r, contracts.CleanupStorySpec{OperationID: "CL-1", StoryID: "I-1", Executions: []string{"T-1"},
		Branches: []contracts.CleanupBranch{{Name: "forge/idea", Target: "main"}}})
	assert.ElementsMatch(t, []string{"forge/idea", "main"}, branches(t, r))
	assert.Equal(t, []string{"la rama forge/idea (en " + short(main) + ") está desprotegida en " + realPath(mine) + ": se deja"}, out.Warnings)
}

// A legacy task loses its worktree and its abandoned refs; its branch goes
// only once it is contained in its base (HEAD: the branch checked out in the
// repository).
func TestCleanupOfLegacyExecutions(t *testing.T) {
	r := newRunnerRepo(t)
	dir, head := deliver(t, r, "T-L", "feature.txt")
	mustGit(t, r.clone, "update-ref", "refs/forge/abandoned/T-L/"+head, head)
	merged, _ := deliver(t, r, "T-M", "merged.txt")
	mustGit(t, r.clone, "merge", "-q", "--ff-only", "forge/T-M")

	out := runCleanup(t, r, contracts.CleanupStorySpec{OperationID: "CL-1", StoryID: "I-1", Executions: []string{"T-L", "T-M"},
		Branches: []contracts.CleanupBranch{{Name: "forge/T-L", Target: "main"}, {Name: "forge/T-M", Target: "HEAD"}}})
	assert.Empty(t, out.Errors)
	assert.NoDirExists(t, dir)
	assert.NoDirExists(t, merged)
	assert.Empty(t, worktrees(t, r))
	assert.Empty(t, mustGit(t, r.clone, "for-each-ref", "refs/forge"))
	assert.ElementsMatch(t, []string{"forge/T-L", "main"}, branches(t, r))
	assert.Equal(t, head, mustGit(t, r.clone, "rev-parse", "forge/T-L"))
	assert.Equal(t, []string{"forge/T-M"}, out.RemovedBranches)
}

// What cannot be the idea's is refused before anything is touched.
func TestCleanupRefusesAnInvalidSpec(t *testing.T) {
	r := newRunnerRepo(t)
	w := &Worker{cfg: Config{Workdir: r.workdir, RepoRoot: r.clone}, hub: NewHub()}
	for name, spec := range map[string]contracts.CleanupStorySpec{
		"idea":      {StoryID: "../I-1"},
		"task":      {StoryID: "I-1", Executions: []string{"a/b"}},
		"unit":      {StoryID: "I-1", TaskBranches: []string{"main"}},
		"candidate": {StoryID: "I-1", Candidates: []contracts.CleanupCandidate{{OperationID: "IO-1", Ref: "refs/heads/main"}}},
		"branch":    {StoryID: "I-1", Branches: []contracts.CleanupBranch{{Name: "a..b", Target: "main"}}},
	} {
		_, err := w.runCleanupStory(context.Background(), &contracts.RunnerAction{Kind: contracts.KindCleanupStory,
			Workspace: &contracts.Workspace{RepoPath: r.clone}, CleanupStory: &spec}, slog.New(slog.DiscardHandler))
		var dErr *deliveryError
		require.ErrorAs(t, err, &dErr, name)
		assert.Equal(t, "unsupported_action", dErr.kind, name)
	}
}

// What a runner of before the agile vocabulary left (ideas/<idea>,
// tasks/<execution>/units/<n>, refs/forge/ideas/<idea>/units/<op>) is removed
// together with what the current one creates.
func TestCleanupRecognisesTheOldNames(t *testing.T) {
	r := newRunnerRepo(t)
	tip := mustGit(t, r.clone, "rev-parse", "main")
	mustGit(t, r.clone, "update-ref", "refs/forge/ideas/I-1/units/PU-old", tip)
	mustGit(t, r.clone, "update-ref", "refs/forge/stories/I-1/tasks/PU-new", tip)
	mustGit(t, r.clone, "update-ref", "refs/forge/ideas/I-2/units/PU-other", tip)
	for _, dir := range []string{
		filepath.Join(r.workdir, "ideas", "I-1", "scratch"),
		filepath.Join(r.workdir, "stories", "I-1", "instructions"),
		filepath.Join(r.workdir, "tasks", "T-1", "units", "1"),
		filepath.Join(r.workdir, "executions", "T-1", "tasks", "1"),
	} {
		require.NoError(t, os.MkdirAll(dir, 0o755))
	}

	out := runCleanup(t, r, contracts.CleanupStorySpec{OperationID: "CL-1", StoryID: "I-1", Executions: []string{"T-1"}})
	assert.Empty(t, out.Errors)
	assert.Contains(t, out.Cleaned, "referencia refs/forge/ideas/I-1/units/PU-old (en "+short(tip)+")")
	assert.Contains(t, out.Cleaned, "referencia refs/forge/stories/I-1/tasks/PU-new (en "+short(tip)+")")
	assert.Equal(t, []string{"refs/forge/ideas/I-2/units/PU-other"}, lines(mustGit(t, r.clone, "for-each-ref", "--format=%(refname)", "refs/forge")),
		"the references of another story stay")
}
