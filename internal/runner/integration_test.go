package runner

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/pkg/contracts"
)

// readyStory is an idea of task T-1 ready to integrate into target on r: its
// branch forge/idea starts at the tip of target and has a commit per file.
type readyStory struct {
	r            runnerRepo
	target, base string
	tip          string
}

// newReadyStory creates the branch target (from main when it does not exist)
// and the branch of the idea on it, with files committed in order.
func newReadyStory(t *testing.T, r runnerRepo, target string, files ...[2]string) readyStory {
	t.Helper()
	if !hasRef(r, "refs/heads/"+target) {
		mustGit(t, r.clone, "branch", target, "main")
	}
	base := mustGit(t, r.clone, "rev-parse", target)
	dir := filepath.Join(t.TempDir(), "idea")
	mustGit(t, r.clone, "worktree", "add", "-q", "-b", "forge/idea", dir, target)
	tip := base
	for _, f := range files {
		tip = commitFile(t, dir, f[0], f[1])
	}
	mustGit(t, r.clone, "worktree", "remove", dir)
	return readyStory{r: r, target: target, base: base, tip: tip}
}

// moveTarget commits files on the target, as someone else would.
func (i readyStory) moveTarget(t *testing.T, files ...[2]string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "target")
	mustGit(t, i.r.clone, "worktree", "add", "-q", "--detach", dir, i.target)
	tip := ""
	for _, f := range files {
		tip = commitFile(t, dir, f[0], f[1])
	}
	mustGit(t, i.r.clone, "update-ref", "refs/heads/"+i.target, tip)
	mustGit(t, i.r.clone, "worktree", "remove", "--force", dir)
	return tip
}

func (i readyStory) ws() *contracts.Workspace {
	return &contracts.Workspace{RepoURL: i.r.url, Branch: "forge/idea", BaseRef: i.target, StoryBranch: true, StoryBaseSHA: i.base}
}

func (i readyStory) spec(op string) contracts.IntegrationPrepareSpec {
	return contracts.IntegrationPrepareSpec{OperationID: op, StoryID: "I-1", StoryBranch: "forge/idea", StoryTip: i.tip, Target: i.target,
		CandidateRef: "refs/heads/forge/integrations/" + op, Title: "Merge branch 'forge/idea' into " + i.target}
}

func runPrepare(t *testing.T, r runnerRepo, ws *contracts.Workspace, spec contracts.IntegrationPrepareSpec) (contracts.IntegrationPrepareOutput, error) {
	t.Helper()
	w := &Worker{cfg: Config{Workdir: r.workdir, RepoRoot: r.clone}, hub: NewHub()}
	return w.runIntegrationPrepare(context.Background(), &contracts.RunnerAction{Kind: contracts.KindIntegrationPrepare, ExecutionID: "T-1",
		StepID: "integration", Workspace: ws, IntegrationPrepare: &spec}, slog.New(slog.DiscardHandler))
}

func prepareStory(t *testing.T, i readyStory, op string) contracts.IntegrationPrepareOutput {
	t.Helper()
	out, err := runPrepare(t, i.r, i.ws(), i.spec(op))
	require.NoError(t, err)
	return out
}

func (r runnerRepo) candidateDir(op string) string {
	return filepath.Join(r.workdir, "executions", "T-1", "integrations", op, "candidate")
}

// The candidate is always a merge commit of two parents, the target first
// and the idea second, even when the target did not move and a fast-forward
// was possible: its tree is then the one of the idea. It lives on
// forge/integrations/<op>, in a worktree of its own; the target, the idea
// and origin do not move. Whatever the name of the target.
func TestPrepareMergesTheStoryIntoACandidateOfTwoParents(t *testing.T) {
	for _, target := range []string{"main", "master", "production"} {
		t.Run(target, func(t *testing.T) {
			r := newRunnerRepo(t)
			i := newReadyStory(t, r, target, [2]string{"sub.txt", "sub\n"}, [2]string{"cli.txt", "cli\n"})
			origin := mustGit(t, r.origin, "rev-parse", "main")

			out := prepareStory(t, i, "IO-1")
			require.Equal(t, contracts.OutcomePrepared, out.Outcome, out.Reason+"\n"+out.Diagnostics)
			assert.Equal(t, "refs/heads/forge/integrations/IO-1", out.CandidateRef)
			assert.Equal(t, out.Candidate, mustGit(t, r.clone, "rev-parse", "forge/integrations/IO-1"))
			assert.Equal(t, out.Candidate+" "+i.base+" "+i.tip, mustGit(t, r.clone, "rev-list", "--parents", "-n", "1", out.Candidate),
				"first parent the target, second the idea, although a fast-forward was possible")
			assert.True(t, out.FastForward)
			assert.Equal(t, i.base, out.TargetTip)
			assert.Equal(t, i.tip, out.StoryTip)
			assert.Equal(t, i.base, out.MergeBase)
			assert.Equal(t, mustGit(t, r.clone, "rev-parse", i.tip+"^{tree}"), out.CandidateTree, "the tree of the idea")
			assert.Equal(t, out.StoryTree, out.CandidateTree)
			assert.Equal(t, mustGit(t, r.clone, "rev-parse", i.base+"^{tree}"), out.TargetTree)
			assert.Equal(t, "Merge branch 'forge/idea' into "+target+"\n\nForge-Story: I-1\nForge-Operation: IO-1\nForge-Story-Branch: forge/idea\n"+
				"Forge-Story-Tip: "+i.tip+"\nForge-Target: "+target+"\nForge-Target-Tip: "+i.base, mustGit(t, r.clone, "log", "-1", "--format=%B", out.Candidate))

			assert.Empty(t, out.Worktree)
			assert.Equal(t, []string{r.candidateDir("IO-1")}, out.Cleaned, "the worktree of the merge is removed once it is committed")
			assert.NoDirExists(t, r.candidateDir("IO-1"))
			assert.NotContains(t, mustGit(t, r.clone, "worktree", "list", "--porcelain"), "forge/integrations/IO-1", "the candidate is checked out nowhere")
			assert.Equal(t, "IO-1", mustGit(t, r.clone, "config", "branch.forge/integrations/IO-1.forge-operation"))
			assert.Equal(t, i.base, mustGit(t, r.clone, "rev-parse", target), "the target does not move")
			assert.Equal(t, i.tip, mustGit(t, r.clone, "rev-parse", "forge/idea"), "nor the idea")
			assert.Equal(t, origin, mustGit(t, r.origin, "rev-parse", "main"), "nothing is pushed")

			again := prepareStory(t, i, "IO-1")
			require.Equal(t, contracts.OutcomePrepared, again.Outcome)
			assert.Equal(t, out.Candidate, again.Candidate, "a repeated preparation reuses the candidate")
		})
	}
}

// A target that moved since the idea started is merged with it: the
// candidate has both changes, a tree of its own, and the merge base is where
// the idea started. A preparation repeated after the target moved again
// prepares a new candidate on the new tip, on the same branch.
func TestPrepareMergesOnATargetThatMoved(t *testing.T) {
	r := newRunnerRepo(t)
	i := newReadyStory(t, r, "main", [2]string{"sub.txt", "sub\n"})
	moved := i.moveTarget(t, [2]string{"other.txt", "other\n"})

	out := prepareStory(t, i, "IO-1")
	require.Equal(t, contracts.OutcomePrepared, out.Outcome, out.Reason+"\n"+out.Diagnostics)
	assert.False(t, out.FastForward)
	assert.Equal(t, moved, out.TargetTip)
	assert.Equal(t, i.base, out.MergeBase)
	assert.Equal(t, out.Candidate+" "+moved+" "+i.tip, mustGit(t, r.clone, "rev-list", "--parents", "-n", "1", out.Candidate))
	assert.NotEqual(t, out.StoryTree, out.CandidateTree)
	assert.NotEqual(t, out.TargetTree, out.CandidateTree)
	assert.Equal(t, "other.txt\nsub.txt", mustGit(t, r.clone, "diff", "--name-only", i.base, out.Candidate))
	assert.Equal(t, moved, mustGit(t, r.clone, "rev-parse", "main"))

	again := i.moveTarget(t, [2]string{"third.txt", "third\n"})
	next := prepareStory(t, i, "IO-1")
	require.Equal(t, contracts.OutcomePrepared, next.Outcome, next.Reason)
	assert.Equal(t, again, next.TargetTip)
	assert.NotEqual(t, out.Candidate, next.Candidate)
	assert.Equal(t, next.Candidate, mustGit(t, r.clone, "rev-parse", "forge/integrations/IO-1"))
	assert.Equal(t, next.Candidate+" "+again+" "+i.tip, mustGit(t, r.clone, "rev-list", "--parents", "-n", "1", next.Candidate))
}

// An idea that adds nothing to the target has nothing to integrate: when it
// is already contained in it, and when its merge leaves the tree of the
// target as it was (the same change reached the target another way). No
// candidate is left behind.
func TestPrepareWithoutChangesLeavesNoCandidate(t *testing.T) {
	t.Run("contained", func(t *testing.T) {
		r := newRunnerRepo(t)
		i := newReadyStory(t, r, "main", [2]string{"sub.txt", "sub\n"})
		mustGit(t, r.clone, "update-ref", "refs/heads/main", i.tip)

		out := prepareStory(t, i, "IO-1")
		assert.Equal(t, contracts.OutcomeNoChanges, out.Outcome)
		assert.Contains(t, out.Reason, "ya está contenida en main")
		assert.Empty(t, out.Candidate)
		assert.False(t, hasRef(r, "refs/heads/forge/integrations/IO-1"))
		assert.NoDirExists(t, r.candidateDir("IO-1"))
	})
	t.Run("same tree", func(t *testing.T) {
		r := newRunnerRepo(t)
		i := newReadyStory(t, r, "main", [2]string{"sub.txt", "sub\n"})
		// The same change, reached through other commits.
		moved := i.moveTarget(t, [2]string{"sub.txt", "draft\n"}, [2]string{"sub.txt", "sub\n"})

		out := prepareStory(t, i, "IO-1")
		assert.Equal(t, contracts.OutcomeNoChanges, out.Outcome, out.Reason+"\n"+out.Diagnostics)
		assert.Contains(t, out.Reason, "deja su árbol como estaba")
		assert.Empty(t, out.Candidate)
		assert.Equal(t, moved, out.TargetTip)
		assert.False(t, hasRef(r, "refs/heads/forge/integrations/IO-1"), "the candidate branch is removed")
		assert.NoDirExists(t, r.candidateDir("IO-1"), "and so is its worktree")
		assert.Contains(t, out.Cleaned, "refs/heads/forge/integrations/IO-1")
		assert.Equal(t, moved, mustGit(t, r.clone, "rev-parse", "main"))
	})
}

// A merge in conflict is left in the worktree of the candidate, in the
// middle of the merge, for whoever resolves it: each unmerged path is
// reported with its kind (text, binary, modify/delete, renames, add/add).
// Nothing is committed and nothing moves; a repeated preparation reports the
// same conflicts without touching them.
func TestPrepareLeavesAMergeInConflictForItsResolution(t *testing.T) {
	r := newRunnerRepo(t)
	seed := filepath.Join(t.TempDir(), "seed")
	mustGit(t, r.clone, "worktree", "add", "-q", "--detach", seed, "main")
	write := func(dir, name, content string) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644))
	}
	write(seed, "text.txt", "a\nb\nc\n")
	write(seed, "del.txt", "keep\n")
	write(seed, "rr.txt", "renamed\n")
	write(seed, "bin.dat", "\x00\x01bin")
	mustGit(t, seed, "add", "-A")
	mustGit(t, seed, "commit", "-q", "-m", "seed")
	mustGit(t, r.clone, "update-ref", "refs/heads/main", mustGit(t, seed, "rev-parse", "HEAD"))
	mustGit(t, r.clone, "worktree", "remove", "--force", seed)

	i := newReadyStory(t, r, "main")
	storyDir := filepath.Join(t.TempDir(), "idea")
	mustGit(t, r.clone, "worktree", "add", "-q", storyDir, "forge/idea")
	write(storyDir, "text.txt", "a\nIDEA\nc\n")
	write(storyDir, "bin.dat", "\x00\x02idea")
	write(storyDir, "aa.txt", "idea\n")
	mustGit(t, storyDir, "rm", "-q", "del.txt")
	mustGit(t, storyDir, "mv", "rr.txt", "rr_idea.txt")
	mustGit(t, storyDir, "add", "-A")
	mustGit(t, storyDir, "commit", "-q", "-m", "idea")
	i.tip = mustGit(t, storyDir, "rev-parse", "HEAD")
	mustGit(t, r.clone, "worktree", "remove", storyDir)

	targetDir := filepath.Join(t.TempDir(), "target")
	mustGit(t, r.clone, "worktree", "add", "-q", "--detach", targetDir, "main")
	write(targetDir, "text.txt", "a\nMAIN\nc\n")
	write(targetDir, "bin.dat", "\x00\x03main")
	write(targetDir, "aa.txt", "main\n")
	write(targetDir, "del.txt", "keep, changed\n")
	mustGit(t, targetDir, "mv", "rr.txt", "rr_main.txt")
	mustGit(t, targetDir, "add", "-A")
	mustGit(t, targetDir, "commit", "-q", "-m", "main")
	moved := mustGit(t, targetDir, "rev-parse", "HEAD")
	mustGit(t, r.clone, "update-ref", "refs/heads/main", moved)
	mustGit(t, r.clone, "worktree", "remove", "--force", targetDir)

	out := prepareStory(t, i, "IO-1")
	require.Equal(t, contracts.OutcomeConflicts, out.Outcome, out.Reason+"\n"+out.Diagnostics)
	assert.Equal(t, []contracts.IntegrationConflict{
		{Path: "aa.txt", Kind: contracts.ConflictAddAdd, Code: "AA"},
		{Path: "bin.dat", Kind: contracts.ConflictBinary, Code: "UU"},
		{Path: "del.txt", Kind: contracts.ConflictModifyDelete, Code: "UD"},
		{Path: "rr.txt", Kind: contracts.ConflictRename, Code: "DD"},
		{Path: "rr_idea.txt", Kind: contracts.ConflictRename, Code: "UA"},
		{Path: "rr_main.txt", Kind: contracts.ConflictRename, Code: "AU"},
		{Path: "text.txt", Kind: contracts.ConflictContent, Code: "UU"},
	}, out.Conflicts)
	assert.Contains(t, out.Reason, "7 conflictos")
	assert.Contains(t, out.Diagnostics, "CONFLICT (content): Merge conflict in text.txt")
	assert.Empty(t, out.Candidate, "nothing is committed")
	assert.Equal(t, moved, out.TargetTip)
	assert.Equal(t, r.candidateDir("IO-1"), out.Worktree)
	assert.Equal(t, i.tip, mustGit(t, out.Worktree, "rev-parse", "MERGE_HEAD"), "the merge is left in the middle")
	assert.Equal(t, moved, mustGit(t, r.clone, "rev-parse", "forge/integrations/IO-1"))
	assert.Contains(t, mustGit(t, out.Worktree, "show", ":1:text.txt")+"\n", "b\n", "base, ours and theirs are in the index")
	assert.Equal(t, moved, mustGit(t, r.clone, "rev-parse", "main"), "the target does not move")
	assert.Equal(t, i.tip, mustGit(t, r.clone, "rev-parse", "forge/idea"))

	again := prepareStory(t, i, "IO-1")
	assert.Equal(t, contracts.OutcomeConflicts, again.Outcome)
	assert.Equal(t, out.Conflicts, again.Conflicts)
	assert.Equal(t, i.tip, mustGit(t, out.Worktree, "rev-parse", "MERGE_HEAD"), "untouched")
}

// What is not a conflict is an operational error, with the diagnostic of
// git and nothing left behind: a target that is not a branch, a merge git
// refuses (unrelated histories). An idea that moved is told apart, and
// nothing is touched.
func TestPrepareTellsOperationalErrorsFromConflicts(t *testing.T) {
	t.Run("no target", func(t *testing.T) {
		r := newRunnerRepo(t)
		i := newReadyStory(t, r, "main", [2]string{"sub.txt", "sub\n"})
		spec := i.spec("IO-1")
		spec.Target = "release"
		out, err := runPrepare(t, r, i.ws(), spec)
		require.NoError(t, err)
		assert.Equal(t, contracts.OutcomeOperationalError, out.Outcome)
		assert.Contains(t, out.Reason, "el destino release no es una rama")
		assert.False(t, hasRef(r, "refs/heads/forge/integrations/IO-1"))
	})
	t.Run("unrelated histories", func(t *testing.T) {
		r := newRunnerRepo(t)
		i := newReadyStory(t, r, "main", [2]string{"sub.txt", "sub\n"})
		orphan := filepath.Join(t.TempDir(), "orphan")
		mustGit(t, r.clone, "worktree", "add", "-q", "--detach", orphan, "main")
		mustGit(t, orphan, "checkout", "-q", "--orphan", "lonely")
		mustGit(t, orphan, "rm", "-rfq", ".")
		commitFile(t, orphan, "alone.txt", "alone\n")
		mustGit(t, r.clone, "worktree", "remove", orphan)
		spec := i.spec("IO-1")
		spec.Target = "lonely"
		out, err := runPrepare(t, r, i.ws(), spec)
		require.NoError(t, err)
		assert.Equal(t, contracts.OutcomeOperationalError, out.Outcome)
		assert.Contains(t, out.Reason, "git no pudo fusionar")
		assert.Contains(t, out.Diagnostics, "unrelated histories")
		assert.Empty(t, out.Conflicts)
		assert.False(t, hasRef(r, "refs/heads/forge/integrations/IO-1"), "the candidate branch is removed")
		assert.NoDirExists(t, r.candidateDir("IO-1"), "and so is its worktree")
	})
	t.Run("idea moved", func(t *testing.T) {
		r := newRunnerRepo(t)
		i := newReadyStory(t, r, "main", [2]string{"sub.txt", "sub\n"})
		spec := i.spec("IO-1")
		spec.StoryTip = i.base
		out, err := runPrepare(t, r, i.ws(), spec)
		require.NoError(t, err)
		assert.Equal(t, contracts.OutcomeStoryMoved, out.Outcome)
		assert.Equal(t, i.tip, out.StoryTip)
		assert.False(t, hasRef(r, "refs/heads/forge/integrations/IO-1"))
	})
	t.Run("invalid spec", func(t *testing.T) {
		r := newRunnerRepo(t)
		i := newReadyStory(t, r, "main", [2]string{"sub.txt", "sub\n"})
		for _, mutate := range []func(*contracts.IntegrationPrepareSpec){
			func(s *contracts.IntegrationPrepareSpec) { s.CandidateRef = "refs/heads/main" },
			func(s *contracts.IntegrationPrepareSpec) { s.OperationID = "../x" },
			func(s *contracts.IntegrationPrepareSpec) { s.Title = "two\nlines" },
			func(s *contracts.IntegrationPrepareSpec) { s.Target = "HEAD" },
		} {
			spec := i.spec("IO-1")
			mutate(&spec)
			_, err := runPrepare(t, r, i.ws(), spec)
			var dErr *deliveryError
			require.True(t, errors.As(err, &dErr), "%v", err)
			assert.Equal(t, "unsupported_action", dErr.kind)
		}
	})
}

// The checks of the integration gate run in a worktree of their own,
// detached at the candidate, guarded: the candidate branch, the idea and the
// target must not move.
func TestIntegrationChecksRunDetachedAtTheCandidate(t *testing.T) {
	r := newRunnerRepo(t)
	i := newReadyStory(t, r, "main", [2]string{"sub.txt", "sub\n"})
	i.moveTarget(t, [2]string{"other.txt", "other\n"})
	out := prepareStory(t, i, "IO-1")
	require.Equal(t, contracts.OutcomePrepared, out.Outcome)

	ws := i.ws()
	ws.Integration = &contracts.WorkspaceIntegration{OperationID: "IO-1", CandidateBranch: "forge/integrations/IO-1", Candidate: out.Candidate}
	w := &Worker{cfg: Config{Workdir: r.workdir, RepoRoot: r.clone}, hub: NewHub()}
	run := func(command ...string) contracts.ToolOutput {
		return w.runTool(context.Background(), &contracts.RunnerAction{ID: "W-1", Attempt: 1, Kind: "tool", ExecutionID: "T-1", StepID: "tests",
			Workspace: ws, Tool: &contracts.ToolSpec{Command: command, Evaluator: contracts.EvaluatorExitCode, TargetCommit: out.Candidate}},
			&eventSink{wake: make(chan struct{}, 1)})
	}
	tool := run("sh", "-c", "test -f sub.txt && test -f other.txt")
	require.Equal(t, contracts.OutcomeTestsPassed, tool.Outcome, tool.Diagnostic)
	assert.Equal(t, out.Candidate, tool.TargetCommit)
	assert.Equal(t, out.CandidateTree, tool.TargetTree)
	check := filepath.Join(r.workdir, "executions", "T-1", "integrations", "IO-1", "check")
	assert.Equal(t, out.Candidate, mustGit(t, check, "rev-parse", "HEAD"))
	_, err := git(context.Background(), check, "symbolic-ref", "-q", "HEAD")
	assert.Error(t, err, "detached")

	moved := run("git", "update-ref", "refs/heads/forge/integrations/IO-1", "main")
	assert.Equal(t, contracts.OutcomeExecutionError, moved.Outcome)
	assert.Equal(t, "refs_moved", moved.Classification)
	assert.Equal(t, out.Candidate, mustGit(t, r.clone, "rev-parse", "forge/integrations/IO-1"), "restored")

	ws.Integration.CandidateBranch = "main"
	wrong := run("true")
	assert.Equal(t, contracts.OutcomeExecutionError, wrong.Outcome)
	assert.True(t, strings.Contains(wrong.Diagnostic, "candidate branch"), wrong.Diagnostic)
}

// The merge commit of the candidate is the platform's: the hooks of the
// repository do not run on it (the gate checks the candidate).
func TestPrepareIgnoresTheHooksOfTheRepository(t *testing.T) {
	r := newRunnerRepo(t)
	i := newReadyStory(t, r, "main", [2]string{"sub.txt", "sub\n"})
	hooks := filepath.Join(mustGit(t, r.clone, "rev-parse", "--path-format=absolute", "--git-common-dir"), "hooks")
	require.NoError(t, os.MkdirAll(hooks, 0o755))
	for _, hook := range []string{"pre-commit", "commit-msg", "pre-merge-commit"} {
		require.NoError(t, os.WriteFile(filepath.Join(hooks, hook), []byte("#!/bin/sh\nexit 1\n"), 0o755))
	}
	out := prepareStory(t, i, "IO-1")
	require.Equal(t, contracts.OutcomePrepared, out.Outcome, out.Reason+"\n"+out.Diagnostics)
}
