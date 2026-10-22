package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/pkg/contracts"
)

// conflictedStory is an idea whose merge into main stops on a conflict in
// a.txt (the target says "main", the idea "idea"; the base "one"), the idea
// also adding b.txt: the integration IO-1 is prepared, its merge left in the
// worktree of the candidate.
func conflictedStory(t *testing.T) (readyStory, contracts.IntegrationPrepareOutput) {
	t.Helper()
	r := newRunnerRepo(t)
	i := newReadyStory(t, r, "main", [2]string{"a.txt", "idea\n"}, [2]string{"b.txt", "b\n"})
	i.moveTarget(t, [2]string{"a.txt", "main\n"})
	out := prepareStory(t, i, "IO-1")
	require.Equal(t, contracts.OutcomeConflicts, out.Outcome, out.Reason)
	return i, out
}

// resolveSpec is attempt n of the resolver on the merge prepare left.
func resolveSpec(i readyStory, prep contracts.IntegrationPrepareOutput, n int) contracts.ResolveConflictsSpec {
	return contracts.ResolveConflictsSpec{OperationID: "IO-1", StoryID: "I-1", Strategy: contracts.IntegrationStrategyMergeNoFF, StoryBranch: "forge/idea",
		StoryTip: prep.StoryTip, Target: i.target, TargetTip: prep.TargetTip, MergeBase: prep.MergeBase, CandidateRef: prep.CandidateRef,
		Title: "Merge branch 'forge/idea' into main", Conflicts: prep.Conflicts, Attempt: n, MaxAttempts: 3, TimeoutSeconds: 60,
		Role: contracts.RoleConflictResolver, Model: "sonnet", SessionID: "0000000" + string(rune('0'+n)) + "-0000-4000-8000-000000000000",
		Prompt: "Resolve the merge.\n\n{{merge_context}}\nHandoff: {{handoff_path}}", PromptRef: "conflict-resolver@1", PromptSha256: "sha-cr",
		Spec: "the plan"}
}

// runResolve runs the attempt spec with the fake resolver doing mode.
func runResolve(t *testing.T, i readyStory, spec contracts.ResolveConflictsSpec, mode string) contracts.ResolveConflictsOutput {
	t.Helper()
	t.Setenv("FAKE_RESOLVE", mode)
	fake, err := filepath.Abs("testdata/fake-resolver.sh")
	require.NoError(t, err)
	w := &Worker{cfg: Config{Workdir: i.r.workdir, RepoRoot: i.r.clone, ClaudeBin: fake}, hub: NewHub()}
	out, err := w.runResolveConflicts(context.Background(), &contracts.RunnerAction{ID: "wi-" + spec.SessionID[:8], Kind: contracts.KindResolveConflicts,
		ExecutionID: "T-1", StepID: "resolve_conflicts", Attempt: 1, Workspace: i.ws(), ResolveConflicts: &spec}, nil)
	require.NoError(t, err)
	return out
}

// The resolver edits the files and the index; the runner verifies the
// resolution and makes the merge commit itself: two parents (the target,
// then the idea), the title and trailers of the candidate and those of the
// resolver, on the candidate branch, whose worktree is then removed. The
// agent runs with the model and session of the spec and a prompt with the
// merge context (git status, base, ours and theirs). Neither the target
// nor the idea moves, and nothing is pushed.
func TestTheRunnerCommitsAResolutionThatHolds(t *testing.T) {
	i, prep := conflictedStory(t)
	prompts, args := filepath.Join(t.TempDir(), "prompts"), filepath.Join(t.TempDir(), "args")
	t.Setenv("FAKE_CLAUDE_PROMPT_LOG", prompts)
	t.Setenv("FAKE_CLAUDE_ARGS_LOG", args)
	origin := mustGit(t, i.r.origin, "rev-parse", "main")
	spec := resolveSpec(i, prep, 1)

	out := runResolve(t, i, spec, "theirs")
	require.Equal(t, contracts.OutcomeResolved, out.Outcome, out.Reason+"\n"+out.Diagnostics)
	assert.Equal(t, out.Candidate+" "+prep.TargetTip+" "+prep.StoryTip, mustGit(t, i.r.clone, "rev-list", "--parents", "-n", "1", out.Candidate))
	assert.Equal(t, out.Candidate, mustGit(t, i.r.clone, "rev-parse", "forge/integrations/IO-1"))
	assert.Equal(t, mustGit(t, i.r.clone, "rev-parse", out.Candidate+"^{tree}"), out.CandidateTree)
	assert.Equal(t, "idea", mustGit(t, i.r.clone, "show", out.Candidate+":a.txt"))
	assert.Equal(t, "b", mustGit(t, i.r.clone, "show", out.Candidate+":b.txt"), "what merged on its own is kept")
	assert.Equal(t, "Merge branch 'forge/idea' into main\n\nForge-Story: I-1\nForge-Operation: IO-1\nForge-Story-Branch: forge/idea\n"+
		"Forge-Story-Tip: "+prep.StoryTip+"\nForge-Target: main\nForge-Target-Tip: "+prep.TargetTip+"\nForge-Conflicts-Resolved-By: conflict-resolver\n"+
		"Forge-Resolver-Model: sonnet\nForge-Resolver-Prompt: conflict-resolver@1", mustGit(t, i.r.clone, "log", "-1", "--format=%B", out.Candidate))
	assert.Equal(t, []string{"a.txt"}, out.Conflicted)
	assert.Equal(t, []string{"a.txt"}, out.ChangedPaths)
	assert.Empty(t, out.OutsidePaths)
	assert.NotEmpty(t, out.AutoMergeTree)
	assert.Equal(t, []contracts.ConflictResolution{{Path: "a.txt", Decision: "theirs", Justification: "the idea supersedes it"}}, out.Resolutions)
	assert.Equal(t, "took theirs", out.Summary)
	assert.Equal(t, "sonnet", out.Model)
	assert.Equal(t, "conflict-resolver@1", out.PromptRef)
	assert.Equal(t, spec.SessionID, out.SessionID)
	require.NotNil(t, out.Invocation)
	assert.Equal(t, "claude", out.Invocation.Family)
	assert.Equal(t, spec.SessionID, out.Invocation.SessionID)
	assert.Equal(t, contracts.PromptSentFull, out.Invocation.PromptSent)
	assert.False(t, out.Invocation.Fallback)
	assert.FileExists(t, out.LogsRef)
	assert.JSONEq(t, `{"input_tokens":11,"output_tokens":7}`, string(out.Usage))
	assert.Equal(t, []string{i.r.candidateDir("IO-1")}, out.Cleaned)
	assert.NoDirExists(t, i.r.candidateDir("IO-1"))

	assert.Equal(t, prep.TargetTip, mustGit(t, i.r.clone, "rev-parse", "main"), "the target does not move")
	assert.Equal(t, prep.StoryTip, mustGit(t, i.r.clone, "rev-parse", "forge/idea"))
	assert.Equal(t, origin, mustGit(t, i.r.origin, "rev-parse", "main"), "nothing is pushed")

	logged, err := os.ReadFile(args)
	require.NoError(t, err)
	assert.Equal(t, "--session-id "+spec.SessionID+" --model sonnet\n", string(logged))
	prompt, err := os.ReadFile(prompts)
	require.NoError(t, err)
	assert.Contains(t, string(prompt), "Resolve the merge.\n\n### git status --short\n\n```\nUU a.txt")
	assert.Contains(t, string(prompt), "### a.txt (content, UU)")
	assert.Contains(t, string(prompt), "- base (merge base), git show :1:a.txt:\n\n```\none\n```")
	assert.Contains(t, string(prompt), "- ours (main), git show :2:a.txt:\n\n```\nmain\n```")
	assert.Contains(t, string(prompt), "- theirs (forge/idea), git show :3:a.txt:\n\n```\nidea\n```")
	assert.Contains(t, string(prompt), "Handoff: "+filepath.Join(i.r.workdir, "executions", "T-1", "handoff-resolve-IO-1-1-a1.json"))
}

// What the runner cannot commit is rejected with the reason, the target and
// the idea where they were: conflicts left, a resolution not all staged,
// markers, a commit of the agent, changes it does not explain, refs it
// moved (put back). The merge stays for the next attempt, which redoes it
// when the agent concluded it.
func TestTheRunnerRejectsAResolutionThatDoesNotHold(t *testing.T) {
	cases := []struct {
		mode, reason string
	}{
		{"unstaged", "the resolution is not all staged"},
		{"markers", "conflict markers are left in a.txt"},
		{"commit", "the resolver must not commit"},
		{"silent", "the handoff does not explain the resolution of a.txt"},
		{"move", "the resolver touched refs it must not touch"},
	}
	for _, tc := range cases {
		t.Run(tc.mode, func(t *testing.T) {
			i, prep := conflictedStory(t)
			t.Setenv("FAKE_TARGET", "forge/idea")
			out := runResolve(t, i, resolveSpec(i, prep, 1), tc.mode)
			assert.Equal(t, contracts.OutcomeResolutionRejected, out.Outcome)
			assert.Contains(t, out.Reason, tc.reason, out.Diagnostics)
			assert.Empty(t, out.Candidate)
			assert.Equal(t, prep.TargetTip, mustGit(t, i.r.clone, "rev-parse", "main"), "the target is where it was")
			assert.Equal(t, prep.StoryTip, mustGit(t, i.r.clone, "rev-parse", "forge/idea"))
			assert.DirExists(t, i.r.candidateDir("IO-1"), "the worktree is left for the next attempt")
			if tc.mode == "move" {
				assert.Contains(t, out.Diagnostics, "refs/heads/forge/idea moved")
				assert.Contains(t, out.Diagnostics, "(restored)")
			}
			if tc.mode != "commit" {
				assert.Equal(t, prep.StoryTip, mustGit(t, i.r.candidateDir("IO-1"), "rev-parse", "MERGE_HEAD"), "the merge is in progress")
				return
			}
			again := runResolve(t, i, resolveSpec(i, prep, 2), "theirs")
			require.Equal(t, contracts.OutcomeResolved, again.Outcome, again.Reason)
			assert.Equal(t, again.Candidate+" "+prep.TargetTip+" "+prep.StoryTip, mustGit(t, i.r.clone, "rev-list", "--parents", "-n", "1", again.Candidate))
		})
	}
}

// A change outside the conflicts that the resolver does not justify does not
// reject a resolution that holds: it is reported (the gate tests it and an
// adversary reviews it).
func TestAnUnjustifiedChangeOutsideTheConflictsIsOnlyReported(t *testing.T) {
	i, prep := conflictedStory(t)
	out := runResolve(t, i, resolveSpec(i, prep, 1), "outside")
	require.Equal(t, contracts.OutcomeResolved, out.Outcome, out.Reason)
	assert.Equal(t, []string{"extra.txt"}, out.OutsidePaths)
	assert.Empty(t, out.OutsideChanges)
	assert.Equal(t, []string{"el resolutor cambió, sin justificarlo, rutas fuera de los conflictos: extra.txt"}, out.Warnings)
	assert.Equal(t, "extra", mustGit(t, i.r.clone, "show", out.Candidate+":extra.txt"))
}

// A change outside the conflicts is accepted when the resolver justifies it,
// and reported apart.
func TestAJustifiedChangeOutsideTheConflicts(t *testing.T) {
	i, prep := conflictedStory(t)
	t.Setenv("FAKE_JUSTIFY", "1")
	out := runResolve(t, i, resolveSpec(i, prep, 1), "outside")
	require.Equal(t, contracts.OutcomeResolved, out.Outcome, out.Reason)
	assert.Equal(t, []string{"a.txt", "extra.txt"}, out.ChangedPaths)
	assert.Equal(t, []string{"extra.txt"}, out.OutsidePaths)
	assert.Equal(t, []contracts.ConflictResolution{{Path: "extra.txt", Justification: "the merge needs it to build"}}, out.OutsideChanges)
	assert.Equal(t, "extra", mustGit(t, i.r.clone, "show", out.Candidate+":extra.txt"))
}

// A resolution that keeps only the target drops the idea: it is rejected.
func TestAResolutionThatDropsTheStoryIsRejected(t *testing.T) {
	r := newRunnerRepo(t)
	i := newReadyStory(t, r, "main", [2]string{"a.txt", "idea\n"})
	i.moveTarget(t, [2]string{"a.txt", "main\n"})
	prep := prepareStory(t, i, "IO-1")
	require.Equal(t, contracts.OutcomeConflicts, prep.Outcome)
	out := runResolve(t, i, resolveSpec(i, prep, 1), "ours")
	assert.Equal(t, contracts.OutcomeResolutionRejected, out.Outcome)
	assert.Contains(t, out.Reason, "drops everything the story adds")
}

// A question of the resolver stops the attempt: the merge is left as it is
// for the person and the next attempt.
func TestTheResolverAsksAPerson(t *testing.T) {
	i, prep := conflictedStory(t)
	out := runResolve(t, i, resolveSpec(i, prep, 1), "ask")
	assert.Equal(t, contracts.OutcomeNeedsHuman, out.Outcome)
	require.NotNil(t, out.NeedsHuman)
	assert.Equal(t, []string{"Which timeout wins, 10s or 30s?"}, out.NeedsHuman.Questions)
	assert.Equal(t, prep.StoryTip, mustGit(t, i.r.candidateDir("IO-1"), "rev-parse", "MERGE_HEAD"))
	assert.Equal(t, "UU a.txt\nA  b.txt", mustGit(t, i.r.candidateDir("IO-1"), "status", "--short", "--untracked-files=no"))
}

// An attempt that does not finish within its time limit is stopped and
// rejected.
func TestTheResolverHasATimeLimit(t *testing.T) {
	i, prep := conflictedStory(t)
	spec := resolveSpec(i, prep, 1)
	spec.TimeoutSeconds = 1
	out := runResolve(t, i, spec, "sleep")
	assert.Equal(t, contracts.OutcomeResolutionRejected, out.Outcome)
	assert.Contains(t, out.Reason, "did not finish within its time limit (1s)")
	assert.Equal(t, prep.TargetTip, mustGit(t, i.r.clone, "rev-parse", "forge/integrations/IO-1"), "nothing was committed")
}

// A resolution the gate rejected is corrected: the merge is made again and
// the worktree holds that resolution, staged, for the agent; the rejected
// one is kept under a hidden ref until the idea is archived.
func TestAResolutionIsCorrectedFromThePreviousOne(t *testing.T) {
	i, prep := conflictedStory(t)
	first := runResolve(t, i, resolveSpec(i, prep, 1), "theirs")
	require.Equal(t, contracts.OutcomeResolved, first.Outcome, first.Reason)
	prompts := filepath.Join(t.TempDir(), "prompts")
	t.Setenv("FAKE_CLAUDE_PROMPT_LOG", prompts)
	t.Setenv("FAKE_EXPLAIN", "a.txt")

	spec := resolveSpec(i, prep, 2)
	spec.PreviousCandidate, spec.Diagnostics = first.Candidate, "check unit-tests failed on the resolved candidate"
	out := runResolve(t, i, spec, "theirs")
	require.Equal(t, contracts.OutcomeResolved, out.Outcome, out.Reason+"\n"+out.Diagnostics)
	assert.Equal(t, first.CandidateTree, out.CandidateTree, "it started from the previous resolution")
	assert.Equal(t, out.Candidate+" "+prep.TargetTip+" "+prep.StoryTip, mustGit(t, i.r.clone, "rev-list", "--parents", "-n", "1", out.Candidate))
	assert.Equal(t, first.Candidate, mustGit(t, i.r.clone, "rev-parse", "refs/forge/abandoned/T-1/"+first.Candidate))
	prompt, err := os.ReadFile(prompts)
	require.NoError(t, err)
	assert.Contains(t, string(prompt), "No path is unmerged: the worktree holds, staged, the resolution of an earlier attempt to correct.")
	assert.Contains(t, string(prompt), "M  a.txt")
	assert.True(t, strings.Contains(string(prompt), "### git status --short"))
}

// The resolver works only on the candidate of its operation.
func TestTheResolverChecksItsSpec(t *testing.T) {
	i, prep := conflictedStory(t)
	spec := resolveSpec(i, prep, 1)
	spec.CandidateRef = "refs/heads/main"
	w := &Worker{cfg: Config{Workdir: i.r.workdir, RepoRoot: i.r.clone}, hub: NewHub()}
	_, err := w.runResolveConflicts(context.Background(), &contracts.RunnerAction{Kind: contracts.KindResolveConflicts, ExecutionID: "T-1",
		Workspace: i.ws(), ResolveConflicts: &spec}, nil)
	var de *deliveryError
	require.ErrorAs(t, err, &de)
	assert.Equal(t, "unsupported_action", de.kind)
}

// The invocation registers its prompt on the sink and the estimate counts
// the stream that goes through it: what worker.go publishes as `estimate`.
func TestTheResolverFeedsTheTokenEstimate(t *testing.T) {
	i, prep := conflictedStory(t)
	spec := resolveSpec(i, prep, 1)
	t.Setenv("FAKE_RESOLVE", "theirs")
	fake, err := filepath.Abs("testdata/fake-resolver.sh")
	require.NoError(t, err)
	w := &Worker{cfg: Config{Workdir: i.r.workdir, RepoRoot: i.r.clone, ClaudeBin: fake}, hub: NewHub()}
	sink := newBareSink()
	_, err = w.runResolveConflicts(context.Background(), &contracts.RunnerAction{ID: "wi-est", Kind: contracts.KindResolveConflicts,
		ExecutionID: "T-1", StepID: "resolve_conflicts", Attempt: 1, Workspace: i.ws(), ResolveConflicts: &spec}, sink)
	require.NoError(t, err)
	e := sink.Estimate()
	require.NotNil(t, e)
	assert.Equal(t, contracts.TokenEstimateMethod, e.Method)
	assert.Positive(t, e.InputTokens)
}
