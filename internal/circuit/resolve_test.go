package circuit_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/internal/work"
	"dor/internal/workflow"
	"dor/pkg/contracts"
)

// resolverPrompt is the pinned prompt of the conflict resolver of the tests.
var resolverPrompt = &contracts.PinnedPrompt{Ref: "conflict-resolver@1", Sha256: "sha-cr",
	Content: "Resolve on {{branch}} into {{target}} ({{target_tip}} + {{idea_tip}}, base {{merge_base}}, {{strategy}}), attempt {{attempt}}/{{max_attempts}}:\n" +
		"{{conflicts}}\n{{merge_context}}\n{{human_decisions}}{{diagnostics}}Handoff: {{handoff_path}}"}

// resolverCaps can run the resolver, whose model is sonnet.
var resolverCaps = append(caps("opus", "haiku", "sonnet"), contracts.CapabilityImplement)

// conflictsTask is a task of the idea I-1 ready to integrate into main, with
// the flow def and the resolver fixed in it (sonnet, conflict-resolver@1),
// whose integration IO-1 stopped on conflicts (main at m4in).
func conflictsTask(t *testing.T, def string, conflicts ...contracts.IntegrationConflict) (*circuit.Circuit, *work.Queue, *fakePublications, *fakeIntegrations, string) {
	t.Helper()
	c, q := setup(t)
	return conflictsTaskOn(t, c, q, def, conflicts...)
}

// conflictsTaskOn is conflictsTask on the circuit c of the queue q.
func conflictsTaskOn(t *testing.T, c *circuit.Circuit, q *work.Queue, def string, conflicts ...contracts.IntegrationConflict) (*circuit.Circuit, *work.Queue, *fakePublications, *fakeIntegrations, string) {
	t.Helper()
	pubs, ins := &fakePublications{}, &fakeIntegrations{}
	c.SetPublications(pubs)
	c.SetIntegrations(ins)
	req := finalizeTask(def)
	req.ConflictResolver = &contracts.AgentRole{Role: contracts.RoleConflictResolver, Model: "sonnet", Prompt: resolverPrompt}
	task, err := c.Create(context.Background(), req)
	require.NoError(t, err)
	implementUnit(t, c, q, "c1", "agent_1", "b4se", "t1")
	if strings.Contains(def, `"review"`) {
		step(t, c, q, "review", func(a contracts.RunnerAction) any { return delivered("c1", a.Agent.SessionID) })
	}
	publishPhase(t, c, q, contracts.PublishPrepare, prepared1("s1", "t1", "b4se"))
	publishPhase(t, c, q, contracts.PublishAdvance, publishedAt("s1", "t1"))
	systemTests(t, c, q, "s1", nil)
	require.Equal(t, contracts.TaskDelivered, get(t, c, task.ID).Status)
	if len(conflicts) == 0 {
		conflicts = []contracts.IntegrationConflict{{Path: "a.go", Kind: contracts.ConflictContent, Code: "UU"}}
	}
	prepareIO1(t, c, task.ID)
	preparation(t, c, q, contracts.IntegrationPrepareOutput{Outcome: contracts.OutcomeConflicts, CandidateRef: "refs/heads/forge/integrations/IO-1",
		IdeaTip: "s1", IdeaTree: "t1", TargetTip: "m4in", MergeBase: "b4se", Worktree: "/w/candidate", Reason: "conflictos", Conflicts: conflicts})
	pubs.acquired, pubs.released, ins.records = nil, nil, nil
	return c, q, pubs, ins, task.ID
}

// reviewOnlyInTheUnits is integrationFlow(true) with an integration gate that
// does not declare the review: a resolution is reviewed all the same.
func reviewOnlyInTheUnits() string {
	return strings.Replace(integrationFlow(true), `"unit": [`,
		`"gates": {"integration": {"check_types": ["unit", "system"], "skip_if_tree_tested": true}},
  "unit": [`, 1)
}

// resolverRun claims the next item, which must be an attempt of the
// resolver, and completes it with out.
func resolverRun(t *testing.T, c *circuit.Circuit, q *work.Queue, out func(*contracts.ResolveConflictsSpec) contracts.ResolveConflictsOutput) contracts.RunnerAction {
	t.Helper()
	lease, action := claimFor(t, q, "r1", resolverCaps)
	require.Equal(t, contracts.KindResolveConflicts, lease.Kind, lease.WorkItemID)
	require.NotNil(t, action.ResolveConflicts)
	complete(t, c, q, lease, out(action.ResolveConflicts))
	return action
}

func resolvedAt(candidate, tree string) func(*contracts.ResolveConflictsSpec) contracts.ResolveConflictsOutput {
	return func(s *contracts.ResolveConflictsSpec) contracts.ResolveConflictsOutput {
		return contracts.ResolveConflictsOutput{Outcome: contracts.OutcomeResolved, Candidate: candidate, CandidateTree: tree, TargetTip: s.TargetTip,
			IdeaTip: s.IdeaTip, Model: s.Model, PromptRef: s.PromptRef, SessionID: s.SessionID, Conflicted: []string{"a.go"}, ChangedPaths: []string{"a.go"},
			Resolutions: []contracts.ConflictResolution{{Path: "a.go", Decision: "both", Justification: "keeps the flag of main and the command of the idea"}},
			Summary:     "both sides kept"}
	}
}

func rejected(reason string) func(*contracts.ResolveConflictsSpec) contracts.ResolveConflictsOutput {
	return func(s *contracts.ResolveConflictsSpec) contracts.ResolveConflictsOutput {
		return contracts.ResolveConflictsOutput{Outcome: contracts.OutcomeResolutionRejected, Reason: reason, Model: s.Model, SessionID: s.SessionID}
	}
}

func noWorkFor(t *testing.T, q *work.Queue) {
	t.Helper()
	_, err := q.ClaimFor(context.Background(), "r1", resolverCaps)
	require.ErrorIs(t, err, work.ErrNoWork)
}

func integrationSteps(view contracts.TaskView) []string {
	var out []string
	for _, e := range eventsOf(view, contracts.EventIntegration) {
		out = append(out, e.Reason)
	}
	return out
}

// A merge in conflict goes to the conflict resolver, with the model and the
// prompt fixed in the task (only a runner that runs that model takes it), in
// the worktree of the candidate, with the merge, the plan and the budget of
// its attempt. The resolution it commits is the candidate: the gate checks
// it, never reusing evidence of the idea (its tree is another one), and an
// adversary reviews it although the gate does not declare reviews, knowing
// what it reviews. The merge report records the attempt, its model and its
// prompt.
func TestConflictsAreResolvedByTheResolverAndReviewed(t *testing.T) {
	c, q, pubs, ins, id := conflictsTask(t, reviewOnlyInTheUnits())
	view := get(t, c, id)
	in := view.IdeaIntegration
	assert.Equal(t, contracts.IntegrationOpResolving, in.Status)
	require.NotNil(t, in.Resolution)
	r := in.Resolution
	assert.Equal(t, contracts.RoleConflictResolver, r.Role)
	assert.Equal(t, "sonnet", r.Model)
	assert.Equal(t, "conflict-resolver@1", r.PromptRef)
	assert.Equal(t, "sha-cr", r.PromptSha256)
	assert.Equal(t, 3, r.MaxAttempts)
	assert.Positive(t, r.TimeoutSeconds)
	assert.Greater(t, r.BudgetSeconds, r.TimeoutSeconds)
	require.Len(t, r.Attempts, 1)
	assert.Equal(t, "sonnet", r.Attempts[0].Model)
	assert.Equal(t, "conflict-resolver@1", r.Attempts[0].PromptRef)
	assert.Nil(t, r.Attempts[0].EndedAt)
	_, err := q.ClaimFor(context.Background(), "r1", caps("opus", "haiku"))
	assert.ErrorIs(t, err, work.ErrNoWork, "only a runner that runs the model of the resolver takes it")

	action := resolverRun(t, c, q, resolvedAt("r1c", "t3"))
	spec := action.ResolveConflicts
	assert.Equal(t, "IO-1", spec.OperationID)
	assert.Equal(t, contracts.IntegrationStrategyMergeNoFF, spec.Strategy)
	assert.Equal(t, "forge/the_idea", spec.IdeaBranch)
	assert.Equal(t, "s1", spec.IdeaTip)
	assert.Equal(t, "main", spec.Target)
	assert.Equal(t, "m4in", spec.TargetTip)
	assert.Equal(t, "b4se", spec.MergeBase)
	assert.Equal(t, "refs/heads/forge/integrations/IO-1", spec.CandidateRef)
	assert.Equal(t, "Merge branch 'forge/the_idea' into main", spec.Title)
	assert.Equal(t, []contracts.IntegrationConflict{{Path: "a.go", Kind: contracts.ConflictContent, Code: "UU"}}, spec.Conflicts)
	assert.Equal(t, 1, spec.Attempt)
	assert.Equal(t, 3, spec.MaxAttempts)
	assert.Equal(t, r.TimeoutSeconds, spec.TimeoutSeconds)
	assert.Equal(t, "sonnet", spec.Model)
	assert.Equal(t, r.Attempts[0].SessionID, spec.SessionID)
	assert.NotEmpty(t, spec.SessionID)
	assert.Equal(t, "conflict-resolver@1", spec.PromptRef)
	assert.Equal(t, "sha-cr", spec.PromptSha256)
	assert.NotEmpty(t, spec.Spec, "the plan")
	assert.Empty(t, spec.PreviousCandidate)
	assert.Contains(t, spec.Prompt, "Resolve on forge/the_idea into main (m4in + s1, base b4se, merge_no_ff), attempt 1/3:\n- a.go (content, UU)")
	assert.Contains(t, spec.Prompt, "{{merge_context}}", "the runner fills it")
	assert.Contains(t, spec.Prompt, "Handoff: {{handoff_path}}")
	assert.Equal(t, "main", action.Workspace.BaseRef)
	assert.Nil(t, action.Workspace.Integration, "it works in the worktree of the candidate, not in the one of its checks")

	view = get(t, c, id)
	in = view.IdeaIntegration
	assert.Equal(t, contracts.IntegrationOpPreparing, in.Status)
	assert.Equal(t, contracts.CheckpointCandidateCreated, in.Checkpoint)
	assert.Equal(t, "r1c", in.Candidate)
	assert.Equal(t, "t3", in.CandidateTree)
	assert.True(t, in.Resolution.Resolved)
	assert.Equal(t, "r1c", in.Resolution.Attempts[0].Candidate)
	assert.Equal(t, contracts.OutcomeResolved, in.Resolution.Attempts[0].Outcome)
	assert.NotNil(t, in.Resolution.Attempts[0].EndedAt)
	assert.Equal(t, []string{"a.go"}, in.Resolution.ChangedPaths)
	assert.Equal(t, "both sides kept", in.Resolution.Summary)

	step(t, c, q, circuit.StepTests, func(a contracts.RunnerAction) any {
		assert.Equal(t, "r1c", a.Tool.TargetCommit)
		return passedTree("r1c", "t3")
	})
	reviewer := step(t, c, q, "review", func(a contracts.RunnerAction) any { return delivered("r1c", a.Agent.SessionID) })
	assert.Contains(t, reviewer.Agent.Prompt, "## Conflict resolution under review")
	assert.Contains(t, reviewer.Agent.Prompt, "- a.go (content, UU)")
	assert.Contains(t, reviewer.Agent.Prompt, "keeps the flag of main")
	step(t, c, q, "system_tests", func(a contracts.RunnerAction) any { return passedTree("r1c", "t3") })

	view = get(t, c, id)
	in = view.IdeaIntegration
	assert.Equal(t, contracts.IntegrationOpReady, in.Status, in.Reason)
	assert.Equal(t, contracts.CheckpointChecked, in.Checkpoint)
	review := evidenceOf(t, view, "review", workflow.ScopeIntegration, "")
	assert.Equal(t, contracts.CheckPassed, review.Status)
	assert.Equal(t, "r1c", review.Commit)
	assert.NotContains(t, review.Diagnostics, "kept", "a resolved candidate is reviewed, never kept")
	assert.Equal(t, []string{contracts.ReasonConflicts, contracts.ReasonResolutionStarted, contracts.ReasonConflictsResolved, contracts.ReasonCandidateChecked},
		integrationSteps(view))
	assert.Equal(t, []string{"preparing/candidate_created", "ready/checked"}, ins.statuses())
	assert.Contains(t, pubs.released, "IB-1/IO-1")
	reports := integrationReports(pubs)
	last := reports[len(reports)-1].Content
	require.NotNil(t, last.Resolution)
	assert.Equal(t, "sonnet", last.Resolution.Attempts[0].Model)
	assert.Equal(t, "conflict-resolver@1", last.Resolution.Attempts[0].PromptRef)
	var ids []string
	for _, k := range last.Checks {
		ids = append(ids, k.ID)
	}
	assert.Equal(t, []string{"unit-tests", "review", "system"}, ids, "the report shows the review of the resolution")
	noWorkFor(t, q)
}

// A resolution the runner rejects goes back to the resolver with the reason,
// in a new attempt, until its budget of attempts is exhausted: the
// resolution then waits for a person, the lease of the branch of the idea
// given back. A retry renews the budget.
func TestARejectedResolutionIsRetriedUntilItsBudgetEnds(t *testing.T) {
	ctx := context.Background()
	c, q, pubs, _, id := conflictsTask(t, integrationFlow(true))
	resolverRun(t, c, q, rejected("1 path(s) are still unmerged: a.go"))
	second := resolverRun(t, c, q, rejected("conflict markers are left in a.go"))
	assert.Equal(t, 2, second.ResolveConflicts.Attempt)
	assert.Equal(t, "1 path(s) are still unmerged: a.go", second.ResolveConflicts.Diagnostics)
	assert.Contains(t, second.ResolveConflicts.Prompt, "## Why the previous attempt was not accepted\n\n```\n1 path(s) are still unmerged: a.go\n```")
	assert.Empty(t, second.ResolveConflicts.PreviousCandidate)
	resolverRun(t, c, q, rejected("the resolver did not finish within its time limit (30m0s)"))

	view := get(t, c, id)
	in := view.IdeaIntegration
	assert.Equal(t, contracts.IntegrationOpResolving, in.Status)
	require.NotNil(t, in.Resolution.Pause)
	assert.Equal(t, contracts.ResolutionPauseBudget, in.Resolution.Pause.Reason)
	assert.Contains(t, in.Reason, "used 3 attempts")
	assert.Contains(t, in.Reason, "time limit")
	assert.Len(t, in.Resolution.Attempts, 3)
	for _, a := range in.Resolution.Attempts {
		assert.Equal(t, contracts.OutcomeResolutionRejected, a.Outcome)
		assert.Equal(t, "sonnet", a.Model, "the model is fixed in every attempt")
	}
	assert.Equal(t, contracts.ReasonResolutionPaused, lastIntegrationEvent(t, view).Reason)
	assert.Equal(t, "IB-1/IO-1", pubs.released[len(pubs.released)-1])
	reports := integrationReports(pubs)
	assert.Equal(t, contracts.MergeOutcomePaused, reports[len(reports)-1].Content.Outcome)
	assert.False(t, reports[len(reports)-1].Final)
	noWorkFor(t, q)

	_, err := c.RespondIntegration(ctx, id, "IO-1", contracts.IntegrationResponse{Decision: contracts.ResolutionApprove})
	assert.ErrorIs(t, err, circuit.ErrInvalid, "there is no resolution to approve")
	_, err = c.RespondIntegration(ctx, id, "IO-2", contracts.IntegrationResponse{Decision: contracts.ResolutionRetry})
	assert.ErrorIs(t, err, circuit.ErrConflict, "not the operation of the idea")
	_, err = c.RespondIntegration(ctx, id, "IO-1", contracts.IntegrationResponse{Decision: "give up"})
	assert.ErrorIs(t, err, circuit.ErrInvalid)

	view, err = c.RespondIntegration(ctx, id, "IO-1", contracts.IntegrationResponse{Decision: " Retry ", By: "ana"})
	require.NoError(t, err)
	r := view.IdeaIntegration.Resolution
	assert.Nil(t, r.Pause)
	assert.Equal(t, 3, r.Since)
	require.Len(t, r.Decisions, 1)
	assert.Equal(t, contracts.ResolutionRetry, r.Decisions[0].Decision)
	assert.Equal(t, "ana", r.Decisions[0].By)
	assert.Equal(t, contracts.ResolutionPauseBudget, r.Decisions[0].Reason)
	fourth := resolverRun(t, c, q, resolvedAt("r4c", "t3"))
	assert.Equal(t, 1, fourth.ResolveConflicts.Attempt, "a new budget")
	_, err = c.RespondIntegration(ctx, id, "IO-1", contracts.IntegrationResponse{Decision: contracts.ResolutionRetry})
	assert.ErrorIs(t, err, circuit.ErrConflict, "the resolution is not waiting for a person")
}

// Binary conflicts wait for a person before any attempt; a question of the
// resolver pauses it too. A retry needs a decision, which the resolver
// follows from then on; cancelling gives up.
func TestBinaryConflictsAndQuestionsWaitForAPerson(t *testing.T) {
	ctx := context.Background()
	c, q, _, _, id := conflictsTask(t, integrationFlow(true),
		contracts.IntegrationConflict{Path: "a.go", Kind: contracts.ConflictContent, Code: "UU"},
		contracts.IntegrationConflict{Path: "logo.png", Kind: contracts.ConflictBinary, Code: "UU"})
	in := get(t, c, id).IdeaIntegration
	require.NotNil(t, in.Resolution.Pause)
	assert.Equal(t, contracts.ResolutionPauseBinary, in.Resolution.Pause.Reason)
	assert.Contains(t, in.Reason, "logo.png")
	assert.Empty(t, in.Resolution.Attempts, "no agent decides a binary conflict on its own")
	noWorkFor(t, q)

	_, err := c.RespondIntegration(ctx, id, "IO-1", contracts.IntegrationResponse{Decision: contracts.ResolutionRetry})
	assert.ErrorIs(t, err, circuit.ErrInvalid, "a retry of binary conflicts says which version wins")
	_, err = c.RespondIntegration(ctx, id, "IO-1", contracts.IntegrationResponse{Decision: contracts.ResolutionRetry, Note: "keep the logo of main"})
	require.NoError(t, err)

	first := resolverRun(t, c, q, func(s *contracts.ResolveConflictsSpec) contracts.ResolveConflictsOutput {
		return contracts.ResolveConflictsOutput{Outcome: contracts.OutcomeNeedsHuman, NeedsHuman: &contracts.NeedsHuman{Questions: []string{"Which timeout wins?"}}}
	})
	assert.Equal(t, []string{"keep the logo of main"}, first.ResolveConflicts.HumanDecisions)
	assert.Contains(t, first.ResolveConflicts.Prompt, "keep the logo of main")
	in = get(t, c, id).IdeaIntegration
	require.NotNil(t, in.Resolution.Pause)
	assert.Equal(t, contracts.ResolutionPauseAmbiguous, in.Resolution.Pause.Reason)
	assert.Equal(t, []string{"Which timeout wins?"}, in.Resolution.Pause.Questions)
	assert.Equal(t, contracts.OutcomeNeedsHuman, in.Resolution.Attempts[0].Outcome)
	noWorkFor(t, q)

	_, err = c.RespondIntegration(ctx, id, "IO-1", contracts.IntegrationResponse{Decision: contracts.ResolutionRetry, Answers: []string{" ", "the one of main"}})
	require.NoError(t, err)
	second := resolverRun(t, c, q, rejected("conflict markers are left in a.go"))
	assert.Equal(t, []string{"keep the logo of main", "the one of main"}, second.ResolveConflicts.HumanDecisions)
	assert.Equal(t, 1, second.ResolveConflicts.Attempt)

	view, err := c.CancelIntegration(ctx, id, "IO-1")
	require.NoError(t, err)
	assert.Equal(t, contracts.IntegrationOpCancelled, view.IdeaIntegration.Status)
	lease, _ := claimFor(t, q, "r1", resolverCaps)
	assert.Equal(t, contracts.KindIntegrationCancel, lease.Kind, "the running attempt is cancelled and the candidate removed")
}

// A check that fails on a resolved candidate sends it back to the
// resolver, which corrects that resolution (PreviousCandidate) with the
// diagnostic; the target never moved.
func TestAResolutionTheGateRejectsIsCorrected(t *testing.T) {
	c, q, _, _, id := conflictsTask(t, integrationFlow(true))
	resolverRun(t, c, q, resolvedAt("r1c", "t3"))
	step(t, c, q, circuit.StepTests, func(a contracts.RunnerAction) any {
		out := tested(contracts.OutcomeTestsFailed, "r1c")
		out.TargetTree = "t3"
		return out
	})
	view := get(t, c, id)
	in := view.IdeaIntegration
	assert.Equal(t, contracts.IntegrationOpResolving, in.Status)
	assert.Empty(t, in.Candidate)
	assert.False(t, in.Resolution.Resolved)
	assert.Equal(t, contracts.OutcomeResolutionRejected, in.Resolution.Attempts[0].Outcome)
	assert.Contains(t, in.Resolution.Attempts[0].Reason, "check unit-tests failed on the resolved candidate r1c")
	assert.Equal(t, contracts.CheckFailed, evidenceOf(t, view, "unit-tests", workflow.ScopeIntegration, "").Status)

	again := resolverRun(t, c, q, resolvedAt("r2c", "t4"))
	assert.Equal(t, "r1c", again.ResolveConflicts.PreviousCandidate)
	assert.Equal(t, 2, again.ResolveConflicts.Attempt)
	assert.Contains(t, again.ResolveConflicts.Diagnostics, "--- FAIL: TestSum")
	in = get(t, c, id).IdeaIntegration
	assert.Equal(t, "r2c", in.Candidate)
	assert.Equal(t, contracts.CheckpointCandidateCreated, in.Checkpoint)
	step(t, c, q, circuit.StepTests, func(a contracts.RunnerAction) any {
		assert.Equal(t, "r2c", a.Tool.TargetCommit, "the gate checks the new resolution")
		return passedTree("r2c", "t4")
	})
}

// A flow without a review cannot check a resolution with an adversary: it
// waits for a person, who approves it (the rest of the gate runs) or asks
// for it again.
func TestAResolutionWithoutAReviewWaitsForAnApproval(t *testing.T) {
	ctx := context.Background()
	c, q, _, _, id := conflictsTask(t, integrationFlow(false))
	resolverRun(t, c, q, resolvedAt("r1c", "t3"))
	in := get(t, c, id).IdeaIntegration
	assert.Equal(t, contracts.IntegrationOpResolving, in.Status)
	require.NotNil(t, in.Resolution.Pause)
	assert.Equal(t, contracts.ResolutionPauseNoReview, in.Resolution.Pause.Reason)
	assert.Equal(t, "r1c", in.Candidate, "the resolution is kept for the person")
	noWorkFor(t, q)

	view, err := c.RespondIntegration(ctx, id, "IO-1", contracts.IntegrationResponse{Decision: contracts.ResolutionApprove, By: "ana"})
	require.NoError(t, err)
	assert.True(t, view.IdeaIntegration.Resolution.ReviewApproved)
	assert.Equal(t, contracts.IntegrationOpPreparing, view.IdeaIntegration.Status)
	step(t, c, q, circuit.StepTests, func(a contracts.RunnerAction) any { return passedTree("r1c", "t3") })
	step(t, c, q, "system_tests", func(a contracts.RunnerAction) any { return passedTree("r1c", "t3") })
	assert.Equal(t, contracts.IntegrationOpReady, get(t, c, id).IdeaIntegration.Status)
}

// An attempt the runner could not run counts against the budget, and the
// next one runs; the result of an attempt the integration no longer awaits
// is ignored.
func TestAResolverThatFailsCountsAsAnAttempt(t *testing.T) {
	ctx := context.Background()
	c, q, _, _, id := conflictsTask(t, integrationFlow(true))
	lease, _ := claimFor(t, q, "r1", resolverCaps)
	sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt, ErrorKind: "workspace"}
	require.NoError(t, q.Fail(ctx, sub))
	require.NoError(t, c.FailureRecorded(ctx, sub, "the candidate worktree is on main"))
	in := get(t, c, id).IdeaIntegration
	require.Len(t, in.Resolution.Attempts, 2)
	assert.Equal(t, "failed", in.Resolution.Attempts[0].Outcome)
	assert.Contains(t, in.Resolution.Attempts[0].Reason, "the candidate worktree is on main")
	second := resolverRun(t, c, q, resolvedAt("r2c", "t3"))
	assert.Contains(t, second.ResolveConflicts.Diagnostics, "the candidate worktree is on main")
}

// A task created without a resolver uses the default of the circuit; without
// a pinned prompt the runner builds its own.
func TestTheDefaultResolver(t *testing.T) {
	c, q, _, _, id := readyTask(t, true)
	c.SetConflictResolver(contracts.AgentRole{Role: contracts.RoleConflictResolver, Model: "sonnet"})
	prepareIO1(t, c, id)
	preparation(t, c, q, contracts.IntegrationPrepareOutput{Outcome: contracts.OutcomeConflicts, CandidateRef: "refs/heads/forge/integrations/IO-1",
		IdeaTip: "s1", TargetTip: "m4in", Conflicts: []contracts.IntegrationConflict{{Path: "a.go", Kind: contracts.ConflictContent, Code: "UU"}}})
	action := resolverRun(t, c, q, rejected("no"))
	assert.Equal(t, "sonnet", action.ResolveConflicts.Model)
	assert.Empty(t, action.ResolveConflicts.Prompt)
	assert.Empty(t, action.ResolveConflicts.PromptRef)
}

// The budget of the resolver is also of time: once its attempts took it
// all, the resolution waits for a person, attempts left or not.
func TestTheResolverHasABudgetOfTime(t *testing.T) {
	now := t0
	q := work.New(work.NewMemStore(), func() time.Time { return now }, time.Hour)
	c := circuit.New(q, func() time.Time { return now })
	_, _, _, _, id := conflictsTaskOn(t, c, q, integrationFlow(true))
	now = now.Add(100 * time.Minute)
	resolverRun(t, c, q, rejected("the resolver did not finish within its time limit (30m0s)"))
	in := get(t, c, id).IdeaIntegration
	require.NotNil(t, in.Resolution.Pause)
	assert.Equal(t, contracts.ResolutionPauseBudget, in.Resolution.Pause.Reason)
	assert.Contains(t, in.Reason, "used its time (1h40m0s of 1h30m0s)")
	assert.Len(t, in.Resolution.Attempts, 1)
	noWorkFor(t, q)
}

// A resolution that merges and passes its tests but that the adversary objects
// to is corrected while the resolver has attempts; when it has none the
// candidate is kept and a person decides: accepts it (the other checks of the
// gate still run, the failed review stays failed in the evidence), asks for it
// again with a new budget, or cancels.
func TestAResolutionWithFindingsAndNoAttemptsLeftIsKeptForAPerson(t *testing.T) {
	ctx := context.Background()
	c, q, _, _, id := conflictsTask(t, integrationFlow(true))
	objects := func(a contracts.RunnerAction) any {
		out := delivered(a.Workspace.Integration.Candidate, a.Agent.SessionID)
		out.Findings = []contracts.Finding{{Severity: "blocker", Title: "adds code that neither parent has"}}
		return out
	}
	for n, cand := range []string{"r1c", "r2c", "r3c"} {
		resolverRun(t, c, q, resolvedAt(cand, "t"+string(rune('3'+n))))
		step(t, c, q, circuit.StepTests, func(a contracts.RunnerAction) any { return passedTree(cand, "t"+string(rune('3'+n))) })
		step(t, c, q, "review", objects)
	}
	in := get(t, c, id).IdeaIntegration
	assert.Equal(t, contracts.IntegrationOpResolving, in.Status)
	require.NotNil(t, in.Resolution.Pause)
	assert.Equal(t, contracts.ResolutionPauseFindings, in.Resolution.Pause.Reason)
	assert.Contains(t, in.Resolution.Pause.Message, "adds code that neither parent has")
	assert.Equal(t, "r3c", in.Candidate, "the resolution is kept for the person")
	assert.True(t, in.Resolution.Resolved)
	noWorkFor(t, q)

	view, err := c.RespondIntegration(ctx, id, "IO-1", contracts.IntegrationResponse{Decision: contracts.ResolutionApprove, By: "ana", Note: "el hallazgo es alcance, no un fallo"})
	require.NoError(t, err)
	in = view.IdeaIntegration
	assert.True(t, in.Resolution.ReviewApproved)
	assert.Equal(t, "r3c", in.Candidate)
	require.NotEmpty(t, in.Resolution.Decisions)
	assert.Equal(t, contracts.ResolutionPauseFindings, in.Resolution.Decisions[len(in.Resolution.Decisions)-1].Reason)
	step(t, c, q, "system_tests", func(a contracts.RunnerAction) any { return passedTree("r3c", "t5") })
	view = get(t, c, id)
	assert.Equal(t, contracts.IntegrationOpReady, view.IdeaIntegration.Status, view.IdeaIntegration.Reason)
	assert.Equal(t, contracts.CheckFailed, evidenceOf(t, view, "review", workflow.ScopeIntegration, "").Status, "the review stays failed in the evidence")
	noWorkFor(t, q)
}

// A person can also ask for the resolution again, with a new budget.
func TestAResolutionWithFindingsCanBeAskedAgain(t *testing.T) {
	ctx := context.Background()
	c, q, _, _, id := conflictsTask(t, integrationFlow(true))
	for n, cand := range []string{"r1c", "r2c", "r3c"} {
		resolverRun(t, c, q, resolvedAt(cand, "t"+string(rune('3'+n))))
		step(t, c, q, circuit.StepTests, func(a contracts.RunnerAction) any { return passedTree(cand, "t"+string(rune('3'+n))) })
		step(t, c, q, "review", func(a contracts.RunnerAction) any {
			out := delivered(cand, a.Agent.SessionID)
			out.Findings = []contracts.Finding{{Severity: "blocker", Title: "scope"}}
			return out
		})
	}
	require.Equal(t, contracts.ResolutionPauseFindings, get(t, c, id).IdeaIntegration.Resolution.Pause.Reason)
	_, err := c.RespondIntegration(ctx, id, "IO-1", contracts.IntegrationResponse{Decision: contracts.ResolutionRetry, Note: "no añadas nada que no sea del merge"})
	require.NoError(t, err)
	again := resolverRun(t, c, q, rejected("x"))
	assert.Equal(t, "r3c", again.ResolveConflicts.PreviousCandidate)
	assert.Equal(t, 1, again.ResolveConflicts.Attempt, "a new budget")
}
