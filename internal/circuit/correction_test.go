package circuit_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/internal/work"
	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

func fixTask(n string) contracts.ExecutionTask {
	return contracts.ExecutionTask{ID: "fix-" + n, Title: "Corregir las pruebas", Spec: "Las pruebas fallan tras mezclar main"}
}

func correct(c *circuit.Circuit, id, op, task string) (contracts.ExecutionView, error) {
	return c.AppendCorrectionTask(context.Background(), id, circuit.CorrectionRequest{SyncOperation: op, Integration: "IO-1", Target: "main", Task: fixTask(task)})
}

// claimSync leases the sync of a correction, which must be the next item.
func claimSync(t *testing.T, q *work.Queue) (*work.Lease, contracts.SyncTargetSpec) {
	t.Helper()
	lease, action := claimFor(t, q, "r1", caps("opus", "haiku"))
	require.Equal(t, contracts.KindSyncTarget, lease.Kind, lease.WorkItemID)
	require.NotNil(t, action.SyncTarget)
	return lease, *action.SyncTarget
}

func synced(tip, tree, target string) contracts.SyncTargetOutput {
	return contracts.SyncTargetOutput{Outcome: contracts.OutcomeSynced, Candidate: tip, CandidateTree: tree, StoryTip: tip, StoryTree: tree, TargetTip: target}
}

// The target is merged into the branch of the idea first, under its lease;
// once the merge exists the unit is appended and the task goes back to the
// unit stage: the idea tip is the merge, the evidence of the final stage is
// stale, and the unit starts on the merge.
func TestCorrectionSyncsTheTargetThenStartsTheTask(t *testing.T) {
	c, q, pubs, _, id := readyExecution(t, false)
	view, err := correct(c, id, "SY-1", "1")
	require.NoError(t, err)
	require.NotNil(t, view.Sync)
	assert.Equal(t, contracts.SyncRunning, view.Sync.Status)
	assert.Equal(t, "s1", view.Sync.ExpectedTip)
	assert.Equal(t, contracts.ExecutionDelivered, view.Status, "the task is not touched until the merge exists")
	assert.Len(t, view.Tasks, 1)
	assert.Equal(t, []string{"IB-1/SY-1"}, pubs.acquired)

	lease, spec := claimSync(t, q)
	assert.Equal(t, contracts.SyncTargetSpec{OperationID: "SY-1", StoryID: "I-1", StoryBranch: view.Branch, ExpectedTip: "s1", Target: "main"}, spec)
	complete(t, c, q, lease, synced("y1", "ty", "t2"))

	view = get(t, c, id)
	assert.Equal(t, contracts.ExecutionImplementing, view.Status)
	assert.Equal(t, "y1", view.StoryTipSHA)
	assert.Equal(t, "ty", view.StoryTipTree)
	require.Len(t, view.Tasks, 2)
	assert.Equal(t, "fix-1", view.Tasks[1].ID)
	assert.Equal(t, 1, view.CurrentTask)
	assert.Equal(t, string(workflowdef.StageTask), view.Flow.Stage)
	assert.Nil(t, view.Finalization)
	require.NotNil(t, view.Sync)
	assert.Equal(t, contracts.SyncDone, view.Sync.Status)
	assert.True(t, view.Sync.Reopened)
	assert.Nil(t, view.Sync.PendingTask)
	assert.Equal(t, []circuit.SyncedStory{{StoryBranchID: "IB-1", ExecutionID: id, ExpectedTip: "s1", Tip: "y1"}}, pubs.synced)
	assert.Equal(t, []string{"IB-1/SY-1"}, pubs.released)
	events := eventsOf(view, contracts.EventCorrection)
	require.Len(t, events, 2)
	assert.Equal(t, contracts.ReasonCorrectionAsked, events[0].Reason)
	assert.Equal(t, contracts.ReasonCorrectionReopened, events[1].Reason)
	assert.Equal(t, "y1", events[1].NewCommit)

	last := pubs.reports[len(pubs.reports)-1]
	assert.True(t, last.Final)
	assert.Equal(t, contracts.MergeOpSyncTarget, last.Content.Operation)
	assert.Equal(t, contracts.MergeOutcomeSynced, last.Content.Outcome)
	assert.Equal(t, "y1", last.Content.SHAs.StoryTipAfter)

	// The unit starts on the merge, in a session of its own.
	step(t, c, q, circuit.StepImplement, func(a contracts.RunnerAction) any {
		require.NotNil(t, a.Agent)
		assert.Equal(t, "y1", a.Agent.TaskBase)
		require.NotNil(t, a.Workspace.Task)
		assert.Equal(t, "fix-1", a.Workspace.Task.ID)
		assert.Equal(t, "y1", a.Workspace.Task.Base)
		assert.Equal(t, 2, a.Workspace.Task.Index)
		require.NotNil(t, a.Agent.Task)
		assert.Equal(t, "Las pruebas fallan tras mezclar main", a.Agent.Task.Spec)
		return delivered("c2", a.Agent.SessionID)
	})
}

// A target the idea already contains gives nothing to merge: the unit starts
// on the tip as it is.
func TestCorrectionWithNothingToSync(t *testing.T) {
	c, q, pubs, _, id := readyExecution(t, false)
	_, err := correct(c, id, "SY-1", "1")
	require.NoError(t, err)
	lease, _ := claimSync(t, q)
	complete(t, c, q, lease, contracts.SyncTargetOutput{Outcome: contracts.OutcomeNoChanges, StoryTip: "s1", StoryTree: "t1", TargetTip: "b4se"})
	view := get(t, c, id)
	assert.Equal(t, contracts.ExecutionImplementing, view.Status)
	assert.Equal(t, "s1", view.StoryTipSHA)
	assert.Empty(t, pubs.synced, "the tip did not move: nothing to record")
	assert.Equal(t, contracts.MergeOutcomeNoChanges, pubs.reports[len(pubs.reports)-1].Content.Outcome)
}

// A merge in conflict, an idea that moved and a sync that fails leave the
// task as it was, with the lease given back and a report; a new correction
// can be asked afterwards.
func TestCorrectionThatCannotSyncLeavesTheExecutionAlone(t *testing.T) {
	cases := []struct {
		name   string
		out    contracts.SyncTargetOutput
		status string
	}{
		{"conflicts", contracts.SyncTargetOutput{Outcome: contracts.OutcomeConflicts, Reason: "se detiene en a.txt",
			Conflicts: []contracts.IntegrationConflict{{Path: "a.txt", Kind: "content"}}}, contracts.SyncConflicts},
		{"idea moved", contracts.SyncTargetOutput{Outcome: contracts.OutcomeStoryMoved, Reason: "la idea se movió"}, contracts.SyncFailed},
		{"blocked", contracts.SyncTargetOutput{Outcome: contracts.OutcomeBlocked, Reason: "está abierta con cambios"}, contracts.SyncFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, q, pubs, _, id := readyExecution(t, false)
			_, err := correct(c, id, "SY-1", "1")
			require.NoError(t, err)
			lease, _ := claimSync(t, q)
			complete(t, c, q, lease, tc.out)

			view := get(t, c, id)
			assert.Equal(t, contracts.ExecutionDelivered, view.Status)
			assert.Len(t, view.Tasks, 1)
			assert.Equal(t, "s1", view.StoryTipSHA)
			assert.NotNil(t, view.Finalization, "still finalized")
			assert.Equal(t, tc.status, view.Sync.Status)
			assert.Equal(t, tc.out.Reason, view.Sync.Reason)
			assert.Equal(t, tc.out.Conflicts, view.Sync.Conflicts)
			assert.False(t, view.Sync.Reopened)
			assert.Equal(t, []string{"IB-1/SY-1"}, pubs.released)
			last := pubs.reports[len(pubs.reports)-1]
			assert.True(t, last.Final)
			noWork(t, q)

			_, err = correct(c, id, "SY-2", "1")
			require.NoError(t, err, "a new correction can be asked")
			assert.Equal(t, "SY-2", get(t, c, id).Sync.OperationID)
		})
	}
	t.Run("the item fails", func(t *testing.T) {
		c, q, pubs, _, id := readyExecution(t, false)
		_, err := correct(c, id, "SY-1", "1")
		require.NoError(t, err)
		lease, _ := claimSync(t, q)
		sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: "r1", Attempt: lease.Attempt, ErrorKind: "workspace_error"}
		require.NoError(t, q.Fail(context.Background(), sub))
		require.NoError(t, c.FailureRecorded(context.Background(), sub, "git exploded"))
		view := get(t, c, id)
		assert.Equal(t, contracts.ExecutionDelivered, view.Status, "the task is not blocked")
		assert.Equal(t, contracts.SyncFailed, view.Sync.Status)
		assert.Contains(t, view.Sync.Reason, "workspace_error")
		assert.Equal(t, []string{"IB-1/SY-1"}, pubs.released)
	})
}

func TestCorrectionPreconditions(t *testing.T) {
	t.Run("a task that is not finished", func(t *testing.T) {
		c, _ := setup(t)
		_, err := correct(c, "T-none", "SY-1", "1")
		assert.ErrorIs(t, err, circuit.ErrNotFound)
	})
	t.Run("requests", func(t *testing.T) {
		c, _, _, _, id := readyExecution(t, false)
		for _, req := range []circuit.CorrectionRequest{
			{Target: "main", Task: fixTask("1")},
			{SyncOperation: "SY-1", Target: "main", Task: contracts.ExecutionTask{ID: "other", Title: "t", Spec: "s"}},
			{SyncOperation: "SY-1", Target: "main", Task: contracts.ExecutionTask{ID: "fix-1", Title: " ", Spec: "s"}},
			{SyncOperation: "SY-1", Target: "main", Task: contracts.ExecutionTask{ID: "fix-1", Title: "t"}},
			{SyncOperation: "SY-1", Target: "bad branch", Task: fixTask("1")},
		} {
			_, err := c.AppendCorrectionTask(context.Background(), id, req)
			assert.ErrorIs(t, err, circuit.ErrInvalid, "%+v", req)
		}
		assert.Nil(t, get(t, c, id).Sync)
	})
	t.Run("one sync at a time, the same one asked again answers the same", func(t *testing.T) {
		c, q, _, _, id := readyExecution(t, false)
		_, err := correct(c, id, "SY-1", "1")
		require.NoError(t, err)
		again, err := correct(c, id, "SY-1", "1")
		require.NoError(t, err)
		assert.Equal(t, "SY-1", again.Sync.OperationID)
		_, err = correct(c, id, "SY-2", "1")
		assert.ErrorIs(t, err, circuit.ErrConflict)
		claimSync(t, q)
		noWork(t, q)
	})
	t.Run("not while an integration is in flight", func(t *testing.T) {
		c, _, _, _, id := readyExecution(t, false)
		prepareIO1(t, c, id)
		_, err := correct(c, id, "SY-1", "1")
		assert.ErrorIs(t, err, circuit.ErrConflict)
	})
	t.Run("the branch of the idea is held", func(t *testing.T) {
		c, q, pubs, _, id := readyExecution(t, false)
		pubs.other = true
		_, err := correct(c, id, "SY-1", "1")
		assert.ErrorIs(t, err, circuit.ErrConflict)
		assert.Nil(t, get(t, c, id).Sync)
		noWork(t, q)
	})
	t.Run("a unit id that exists, and a limit", func(t *testing.T) {
		c, q, _, _, id := readyExecution(t, false)
		_, err := c.AppendCorrectionTask(context.Background(), id, circuit.CorrectionRequest{SyncOperation: "SY-1", Target: "main", Task: contracts.ExecutionTask{ID: "fix-1", Title: "t", Spec: "s"}})
		require.NoError(t, err)
		lease, _ := claimSync(t, q)
		complete(t, c, q, lease, synced("y1", "ty", "t2"))
		require.Len(t, get(t, c, id).Tasks, 2)
		assert.Equal(t, circuit.MaxCorrectionTasks, 3)
	})
}

// A correction survives a restart of the circuit: the sync that runs and the
// unit that waits for it are in the task.
func TestCorrectionSurvivesARestart(t *testing.T) {
	c, q, _, _, id := readyExecution(t, false)
	_, err := correct(c, id, "SY-1", "1")
	require.NoError(t, err)
	view := get(t, c, id)
	require.NotNil(t, view.Sync.PendingTask)
	assert.Equal(t, "fix-1", view.Sync.PendingTask.ID)
	lease, _ := claimSync(t, q)
	complete(t, c, q, lease, synced("y1", "ty", "t2"))
	assert.Equal(t, contracts.SyncDone, get(t, c, id).Sync.Status)
}

// The whole correction: the unit runs, is published on top of the merge, and
// the final stage runs again on the new tip (its system tests, whose evidence
// was on the old one, run once more) before the idea is ready again; a new
// integration can then be prepared on it, the failed one staying as it was.
func TestCorrectionRunsTheWholeCycleAndFinalizesAgain(t *testing.T) {
	c, q, pubs, _, id := readyExecution(t, false)
	prepareIO1(t, c, id)
	preparation(t, c, q, mergedAt("m4in", "t2"))
	step(t, c, q, circuit.StepTests, func(a contracts.RunnerAction) any { return tested(contracts.OutcomeTestsFailed, "m1") })
	require.Equal(t, contracts.IntegrationOpFailed, get(t, c, id).StoryIntegration.Status)
	finalizedBefore := len(pubs.finalized)

	_, err := correct(c, id, "SY-1", "1")
	require.NoError(t, err)
	lease, _ := claimSync(t, q)
	complete(t, c, q, lease, synced("y1", "ty", "m4in"))

	implementTask(t, c, q, "c2", "agent_2", "y1", "t3")
	publishPhase(t, c, q, contracts.PublishPrepare, prepared1("s2", "t3", "y1"))
	publishPhase(t, c, q, contracts.PublishAdvance, publishedAt("s2", "t3"))
	view := get(t, c, id)
	assert.Equal(t, "s2", view.StoryTipSHA)
	assert.Equal(t, string(workflowdef.StageFinal), view.Flow.Stage)
	assert.Equal(t, "done", view.Tasks[1].Status)
	assert.NotEmpty(t, view.Tasks[0].Steps, "the earlier unit keeps its copy")
	assert.NotEmpty(t, view.Tasks[1].Steps, "the correction unit fills its own when it closes")

	// The final stage runs its system tests again: the old evidence is stale.
	systemTests(t, c, q, "s2", nil)
	view = get(t, c, id)
	assert.Equal(t, contracts.ExecutionDelivered, view.Status, view.BlockedReason)
	require.NotNil(t, view.Finalization)
	assert.Equal(t, contracts.FinalizationDone, view.Finalization.Phase)
	assert.Equal(t, "s2", view.Finalization.Tip)
	assert.Greater(t, len(pubs.finalized), finalizedBefore, "the platform records the idea as ready again")
	assert.Equal(t, "s2", pubs.finalized[len(pubs.finalized)-1].Tip)
	noWork(t, q)

	// The failed integration stays as history; a new one is prepared on the new tip.
	assert.Equal(t, contracts.IntegrationOpFailed, view.StoryIntegration.Status)
	next, err := c.PrepareIntegration(context.Background(), id, circuit.IntegrationRequest{OperationID: "IO-2", Target: "main"})
	require.NoError(t, err)
	assert.Equal(t, "IO-2", next.StoryIntegration.OperationID)
	assert.Equal(t, "s2", next.StoryIntegration.StoryTip)
}

// A sync whose item ended but whose result was never applied (a restart lost
// it) does not block the person: a new correction supersedes it.
func TestCorrectionSupersedesASyncWhoseResultWasLost(t *testing.T) {
	c, q, pubs, _, id := readyExecution(t, false)
	_, err := correct(c, id, "SY-1", "1")
	require.NoError(t, err)
	lease, _ := claimSync(t, q)
	_, err = q.Complete(context.Background(), work.ResultSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt,
		InputGitCommit: lease.InputGitCommit, IdempotencyKey: "k", Output: []byte(`{"outcome":"synced"}`)})
	require.NoError(t, err) // stored, but the circuit never heard of it

	view, err := correct(c, id, "SY-2", "1")
	require.NoError(t, err)
	assert.Equal(t, "SY-2", view.Sync.OperationID)
	assert.Equal(t, contracts.SyncRunning, view.Sync.Status)
	assert.Contains(t, pubs.released, "IB-1/SY-1")
	lease2, _ := claimSync(t, q)
	complete(t, c, q, lease2, synced("y1", "ty", "t2"))
	assert.Equal(t, contracts.ExecutionImplementing, get(t, c, id).Status)
}

// fixWith is the correction unit fix-1 with a selection snapshot.
func fixWith(sel *contracts.SelectionSnapshot) contracts.ExecutionTask {
	u := fixTask("1")
	u.Model, u.Effort, u.Selection = "opus", "high", sel
	return u
}

// correctWith asks for the correction fixWith(sel) and completes its sync.
func correctWith(t *testing.T, c *circuit.Circuit, q *work.Queue, id string, sel *contracts.SelectionSnapshot) (contracts.ExecutionView, error) {
	t.Helper()
	_, err := c.AppendCorrectionTask(context.Background(), id, circuit.CorrectionRequest{SyncOperation: "SY-1", Integration: "IO-1", Target: "main", Task: fixWith(sel)})
	if err != nil {
		return contracts.ExecutionView{}, err
	}
	lease, _ := claimSync(t, q)
	complete(t, c, q, lease, synced("y1", "ty", "t2"))
	return get(t, c, id), nil
}

// The selection of a correction unit is pinned when the unit is appended, as
// for the units of a plan: the model and the effort of the snapshot win
// over the ones the unit was asked with, and the agent runs bound by its
// budget. (Scenario P1.default.)
func TestCorrectionTaskIsPinnedToItsSelection(t *testing.T) {
	c, q, _, _, id := readyExecution(t, false)
	sel := readySnapshot("haiku", "medium", "medium")
	sel.Budget = contracts.TaskBudget{MaxCostUSD: 3, MaxMinutes: 40}
	view, err := correctWith(t, c, q, id, sel)
	require.NoError(t, err)

	require.Len(t, view.Tasks, 2)
	u := view.Tasks[1]
	assert.Equal(t, "haiku", u.Model)
	assert.Equal(t, "medium", u.Effort)
	require.NotNil(t, u.Selection)
	assert.False(t, u.Legacy)
	assert.Equal(t, contracts.TaskBudget{MaxCostUSD: 3, MaxMinutes: 40}, u.Selection.Budget)
	require.NotNil(t, u.Budget)
	assert.True(t, u.Budget.Enforced)
	assert.Equal(t, 3.0, u.Budget.LimitUSD)
	assert.Equal(t, 40, u.Budget.LimitMinutes)

	lease, action := claimFor(t, q, "r1", append(caps("opus", "haiku"), enforcingCaps...))
	require.Equal(t, "agent", lease.Kind)
	assert.Equal(t, "haiku", action.Agent.Model)
	assert.Equal(t, "medium", action.Agent.Effort)
	require.NotNil(t, action.Agent.Enforcement)
	assert.InDelta(t, 3.0, action.Agent.Enforcement.MaxBudgetUSD, 1e-9)
	assert.Equal(t, 2400, action.Agent.Enforcement.TimeoutSeconds)
	assert.Equal(t, []string{"Task", "Agent"}, action.Agent.Enforcement.DisallowedTools)
}

// A selection that cannot run is refused before the sync is queued: the task
// is left as it was. (Scenario P1.default.)
func TestCorrectionWithASelectionThatCannotRunIsRefused(t *testing.T) {
	for name, edit := range map[string]func(s *contracts.SelectionSnapshot){
		"unscored":  func(s *contracts.SelectionSnapshot) { s.Status = contracts.SelectionUnscored },
		"exception": func(s *contracts.SelectionSnapshot) { s.Status = contracts.SelectionExceptionPending },
		"no model":  func(s *contracts.SelectionSnapshot) { s.Model = "" },
	} {
		t.Run(name, func(t *testing.T) {
			c, q, pubs, _, id := readyExecution(t, false)
			sel := readySnapshot("haiku", "medium", "medium")
			edit(sel)
			_, err := correctWith(t, c, q, id, sel)
			assert.ErrorIs(t, err, circuit.ErrInvalid)
			assert.Nil(t, get(t, c, id).Sync)
			assert.Empty(t, pubs.acquired, "the branch was not taken")
			noWork(t, q)
		})
	}
}

// A correction without a selection keeps the model and effort it was asked
// with, as before the policy. (Scenario P1.legacy.)
func TestCorrectionWithoutASelectionKeepsItsModelAndEffort(t *testing.T) {
	c, q, _, _, id := readyExecution(t, false)
	view, err := correctWith(t, c, q, id, nil)
	require.NoError(t, err)
	u := view.Tasks[1]
	assert.Equal(t, "opus", u.Model)
	assert.Equal(t, "high", u.Effort)
	assert.Nil(t, u.Selection)
	assert.True(t, u.Legacy)
	assert.False(t, u.Budget.Enforced)
}

// readyExecutionWithFeedback is readyExecution for a flow whose failed unit tests go
// back to the implementation.
func readyExecutionWithFeedback(t *testing.T) (*circuit.Circuit, *work.Queue, string) {
	t.Helper()
	c, q := setup(t)
	c.SetPublications(&fakePublications{})
	c.SetIntegrations(&fakeIntegrations{})
	flow := strings.Replace(finalizeFlow(false, ""), `"after": ["implement"], "check": "unit-tests"`,
		`"after": ["implement"], "check": "unit-tests", "on_fail": {"feedback_to": "implement", "max_attempts": 2}`, 1)
	execution, err := c.Create(context.Background(), finalizeExecution(flow))
	require.NoError(t, err)
	implementTask(t, c, q, "c1", "agent_1", "b4se", "t1")
	publishPhase(t, c, q, contracts.PublishPrepare, prepared1("s1", "t1", "b4se"))
	publishPhase(t, c, q, contracts.PublishAdvance, publishedAt("s1", "t1"))
	systemTests(t, c, q, "s1", nil)
	require.Equal(t, contracts.ExecutionDelivered, get(t, c, execution.ID).Status)
	return c, q, execution.ID
}

// The correction that spends its budget is cut: no invocation is launched
// without balance and the task waits for a person who extends it. It holds
// for the policy's snapshot and for the legacy one of an installation
// without a policy. (Scenarios P1.cut, P1.nopolicy.)
func TestCorrectionThatSpendsItsBudgetIsCut(t *testing.T) {
	policySnap := readySnapshot("haiku", "medium", "medium")
	legacySnap := &contracts.SelectionSnapshot{
		TaskSelection: contracts.TaskSelection{Model: "haiku", Effort: "medium", Budget: contracts.TaskBudget{MaxCostUSD: 1, MaxMinutes: 20}, Status: contracts.SelectionLegacy},
		BudgetEnforce: true, Legacy: true,
	}
	for name, sel := range map[string]*contracts.SelectionSnapshot{"policy": policySnap, "legacy with a budget": legacySnap} {
		t.Run(name, func(t *testing.T) {
			c, q, id := readyExecutionWithFeedback(t)
			_, err := correctWith(t, c, q, id, sel)
			require.NoError(t, err)
			all := append(caps("opus", "haiku"), contracts.CapabilityBudgetCap, contracts.CapabilityEffort, contracts.CapabilityDisallowTools)

			lease, action := claimFor(t, q, "r1", all)
			require.NotNil(t, action.Agent)
			require.NotNil(t, action.Agent.Enforcement)
			assert.InDelta(t, 1.0, action.Agent.Enforcement.MaxBudgetUSD, 1e-9)
			complete(t, c, q, lease, spending("c2", action.Agent.SessionID, 1.2, "haiku"))
			lease, _ = claimFor(t, q, "r1", all)
			complete(t, c, q, lease, tested(contracts.OutcomeTestsFailed, "c2"))

			view := get(t, c, id)
			assert.Equal(t, contracts.ExecutionWaitingHuman, view.Status, view.BlockedReason)
			require.NotNil(t, view.Pause)
			assert.Equal(t, contracts.PauseLimit, view.Pause.Reason)
			require.NotNil(t, view.Pause.Budget, view.BlockedReason)
			assert.Equal(t, contracts.BudgetCost, view.Pause.Budget.Dimension)
			assert.True(t, view.Tasks[1].Budget.Enforced)
			assert.True(t, view.Tasks[1].Budget.Exhausted)
			assert.Equal(t, "fix-1", view.Pause.Task)
			_, err = q.ClaimFor(context.Background(), "r1", all)
			assert.ErrorIs(t, err, work.ErrNoWork, "no invocation without balance")
		})
	}
}
