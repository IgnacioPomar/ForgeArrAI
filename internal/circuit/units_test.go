package circuit_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/internal/work"
	"dor/pkg/contracts"
)

func unitTask(maxCorrections int) contracts.CreateTaskRequest {
	req := devTask(maxCorrections)
	req.Model = "opus"
	req.Integrate = true
	req.Units = []contracts.TaskUnit{
		{ID: "sub", Title: "Add Sub", Spec: "scope sub", Model: "haiku", Effort: "low"},
		{ID: "cli", Title: "Add the CLI", Spec: "scope cli", Effort: "high"},
		{ID: "docs", Title: "Docs", Spec: "scope docs", Model: "sonnet", Effort: "medium"},
	}
	return req
}

func caps(models ...string) []string {
	out := []string{contracts.CapabilityIntegrate, contracts.CapabilityIntegrateChecked, contracts.CapabilityIdeaBranches}
	for _, m := range models {
		out = append(out, contracts.ModelCapability(contracts.CapabilityImplement, m))
	}
	return out
}

func claimFor(t *testing.T, q *work.Queue, runnerID string, c []string) (*work.Lease, contracts.RunnerAction) {
	t.Helper()
	lease, err := q.ClaimFor(context.Background(), runnerID, c)
	require.NoError(t, err)
	var action contracts.RunnerAction
	require.NoError(t, json.Unmarshal(lease.Payload, &action))
	return lease, action
}

// Three units advance in order, each with its model, effort and session, on
// the runner that owns the worktree, from the green commit of the previous
// one; a correction in unit 2 keeps its model and does not restart unit 1.
func TestUnitsRunInSeriesWithTheirModel(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	task, err := c.Create(ctx, unitTask(3))
	require.NoError(t, err)
	require.Len(t, task.Units, 3)
	assert.Equal(t, contracts.UnitImplementing, task.Units[0].Status)
	assert.Equal(t, contracts.UnitPending, task.Units[1].Status)

	// The first item requires every model of the task.
	_, err = q.ClaimFor(ctx, "small", caps("haiku", "opus"))
	assert.ErrorIs(t, err, work.ErrNoWork)
	all := caps("haiku", "opus", "sonnet")
	lease, action := claimFor(t, q, "r1", all)
	assert.Equal(t, task.ID+"-u1-implement-r0", lease.WorkItemID)
	assert.Equal(t, "haiku", action.Agent.Model)
	assert.Equal(t, "low", action.Agent.Effort)
	require.NotNil(t, action.Agent.Unit)
	assert.Equal(t, contracts.AgentUnit{ID: "sub", Title: "Add Sub", Index: 1, Total: 3, Spec: "scope sub"}, *action.Agent.Unit)
	assert.Equal(t, "implement Sum", action.Agent.Spec)
	assert.Empty(t, action.Agent.UnitBase)
	session1 := action.Agent.SessionID
	out := delivered("c1", session1)
	out.UnitBase = "base0"
	complete(t, c, q, lease, out)
	lease, _ = claimFor(t, q, "r1", all)
	complete(t, c, q, lease, tested(contracts.OutcomeTestsPassed, "c1"))

	got, err := c.Get(ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.TaskImplementing, got.Status)
	assert.Equal(t, 1, got.CurrentUnit)
	assert.Equal(t, contracts.UnitDone, got.Units[0].Status)
	assert.Equal(t, "base0", got.Units[0].BaseCommit)
	assert.Equal(t, "c1", got.Units[0].Commit)

	// Unit 2: the task model, its own effort and a new session, only on r1.
	_, err = q.ClaimFor(ctx, "r2", all)
	assert.ErrorIs(t, err, work.ErrNoWork)
	lease, action = claimFor(t, q, "r1", all)
	assert.Equal(t, task.ID+"-u2-implement-r0", lease.WorkItemID)
	assert.Equal(t, "c1", lease.InputGitCommit)
	assert.Equal(t, "opus", action.Agent.Model)
	assert.Equal(t, "high", action.Agent.Effort)
	assert.Equal(t, "c1", action.Agent.UnitBase)
	assert.False(t, action.Agent.Resume)
	assert.NotEqual(t, session1, action.Agent.SessionID)
	assert.Equal(t, []contracts.UnitSummary{{ID: "sub", Title: "Add Sub", Commit: "c1", Summary: "done"}}, action.Agent.PreviousUnits)
	session2 := action.Agent.SessionID
	complete(t, c, q, lease, delivered("c2", session2))
	lease, _ = claimFor(t, q, "r1", all)
	complete(t, c, q, lease, tested(contracts.OutcomeTestsFailed, "c2"))

	lease, action = claimFor(t, q, "r1", all)
	assert.Equal(t, task.ID+"-u2-implement-r1", lease.WorkItemID, "the correction resumes the implement step")
	assert.Equal(t, "opus", action.Agent.Model)
	assert.Equal(t, "high", action.Agent.Effort)
	assert.True(t, action.Agent.Resume)
	assert.Equal(t, session2, action.Agent.SessionID)
	assert.Equal(t, "c1", action.Agent.UnitBase)
	got, _ = c.Get(ctx, task.ID)
	assert.Equal(t, contracts.UnitDone, got.Units[0].Status, "unit 1 is not restarted")
	assert.Equal(t, contracts.UnitCorrecting, got.Units[1].Status)
	complete(t, c, q, lease, delivered("c2b", session2))
	lease, _ = claimFor(t, q, "r1", all)
	complete(t, c, q, lease, tested(contracts.OutcomeTestsPassed, "c2b"))

	// Unit 3 starts from the corrected commit with Round back at 0.
	lease, action = claimFor(t, q, "r1", all)
	assert.Equal(t, task.ID+"-u3-implement-r0", lease.WorkItemID)
	assert.Equal(t, "sonnet", action.Agent.Model)
	assert.Equal(t, "medium", action.Agent.Effort)
	assert.Equal(t, "c2b", action.Agent.UnitBase)
	assert.Equal(t, 0, action.Round)
	assert.Len(t, action.Agent.PreviousUnits, 2)
	complete(t, c, q, lease, delivered("c3", action.Agent.SessionID))
	lease, _ = claimFor(t, q, "r1", all)
	complete(t, c, q, lease, tested(contracts.OutcomeTestsPassed, "c3"))

	lease, action = claimFor(t, q, "r1", all)
	assert.Equal(t, circuit.StepIntegrate, action.StepID)
	assert.Equal(t, 3, action.Integrate.Units)
	assert.Equal(t, "c3", action.Integrate.Commit)
	complete(t, c, q, lease, contracts.IntegrateOutput{Outcome: contracts.OutcomeIntegrated, Mode: contracts.IntegrateModeBranch, Branch: task.Branch, Commit: "c3", Commits: 3})

	got, _ = c.Get(ctx, task.ID)
	assert.Equal(t, contracts.TaskTestsGreen, got.Status)
	assert.Equal(t, contracts.IntegrateModeBranch, got.Integration.Mode)
	for _, u := range got.Units {
		assert.Equal(t, contracts.UnitDone, u.Status, u.ID)
	}
	assert.Equal(t, "sub", got.Executions[0].Unit)
	assert.Equal(t, "", got.Executions[len(got.Executions)-1].Unit, "integrate belongs to no unit")
}

// The correction limit applies to each unit; a failing unit pauses the task
// and keeps the earlier ones done.
func TestUnitCorrectionLimitIsPerUnit(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	task, err := c.Create(ctx, unitTask(1))
	require.NoError(t, err)
	all := caps("haiku", "opus", "sonnet")
	step := func(commit, outcome string) {
		lease, action := claimFor(t, q, "r1", all)
		complete(t, c, q, lease, delivered(commit, action.Agent.SessionID))
		lease, _ = claimFor(t, q, "r1", all)
		complete(t, c, q, lease, tested(outcome, commit))
	}
	step("c1", contracts.OutcomeTestsFailed)
	step("c1b", contracts.OutcomeTestsPassed) // unit 1 uses its one correction
	step("c2", contracts.OutcomeTestsFailed)
	got, _ := c.Get(ctx, task.ID)
	assert.Equal(t, contracts.TaskCorrecting, got.Status, "unit 2 has its own correction")
	step("c2b", contracts.OutcomeTestsFailed)

	got, _ = c.Get(ctx, task.ID)
	assert.Equal(t, contracts.TaskWaitingHuman, got.Status)
	assert.Contains(t, got.BlockedReason, "unit 2/3 (Add the CLI)")
	assert.Equal(t, contracts.UnitDone, got.Units[0].Status)
	assert.Equal(t, contracts.UnitWaiting, got.Units[1].Status)
	assert.Equal(t, contracts.UnitPending, got.Units[2].Status)
}

// Without tests each delivery ends its unit.
func TestUnitsWithoutTests(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	req := unitTask(3)
	req.TestCommand, req.Integrate = nil, false
	task, err := c.Create(ctx, req)
	require.NoError(t, err)
	for i, commit := range []string{"c1", "c2", "c3"} {
		lease, action := claim(t, q, "r1")
		assert.Equal(t, i+1, action.Agent.Unit.Index)
		complete(t, c, q, lease, delivered(commit, action.Agent.SessionID))
	}
	got, _ := c.Get(ctx, task.ID)
	assert.Equal(t, contracts.TaskDelivered, got.Status)
	assert.Equal(t, "c3", got.LastCommit)
}

// Without units the task behaves as before: one implementation, item ids
// without a unit and the task model.
func TestNoUnitsUnchanged(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	req := devTask(3)
	req.Model = "opus"
	task, err := c.Create(ctx, req)
	require.NoError(t, err)
	assert.Empty(t, task.Units)
	lease, action := claimFor(t, q, "r1", caps("opus"))
	assert.Equal(t, task.ID+"-implement-r0", lease.WorkItemID)
	assert.Nil(t, action.Agent.Unit)
	assert.Empty(t, action.Agent.Effort)
	assert.Equal(t, "opus", action.Agent.Model)
}

// A unit whose pinned selection needs enforcement is only claimed by a
// runner that announces those capabilities; legacy units need none.
func TestUnitSelectionRequiresEnforcementCapabilities(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	req := unitTask(3)
	req.Units = []contracts.TaskUnit{
		{ID: "sub", Title: "Add Sub", Spec: "scope sub", Model: "haiku", Effort: "low", Selection: &contracts.SelectionSnapshot{
			UnitSelection: contracts.UnitSelection{Model: "haiku", Effort: "low", Budget: contracts.UnitBudget{MaxCostUSD: 1}, Status: contracts.SelectionReady},
			BudgetEnforce: true,
		}},
		{ID: "cli", Title: "Add the CLI", Spec: "scope cli", Model: "haiku"},
	}
	req.Model = "haiku"
	_, err := c.Create(ctx, req)
	require.NoError(t, err)

	plain := caps("haiku")
	_, err = q.ClaimFor(ctx, "old", plain)
	assert.ErrorIs(t, err, work.ErrNoWork, "a runner without the capabilities is not assigned")

	enforcing := append(caps("haiku"), contracts.CapabilityBudgetCap, contracts.CapabilityDisallowTools, contracts.CapabilityEffort)
	_, action := claimFor(t, q, "r1", enforcing)
	assert.Equal(t, "haiku", action.Agent.Model)
}

func enforcedSelection() *contracts.SelectionSnapshot {
	return &contracts.SelectionSnapshot{
		UnitSelection: contracts.UnitSelection{Model: "haiku", Effort: "low", Budget: contracts.UnitBudget{MaxCostUSD: 1}, Status: contracts.SelectionReady},
		BudgetEnforce: true,
	}
}

// An announced-but-incomplete set is rejected: every required capability counts.
func TestIncompleteEnforcementCapabilitiesAreRejected(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	req := unitTask(3)
	req.Model = "haiku"
	req.Units = []contracts.TaskUnit{{ID: "sub", Title: "Add Sub", Spec: "s", Model: "haiku", Selection: enforcedSelection()}}
	_, err := c.Create(ctx, req)
	require.NoError(t, err)

	partial := append(caps("haiku"), contracts.CapabilityBudgetCap, contracts.CapabilityEffort)
	_, err = q.ClaimFor(ctx, "r1", partial)
	assert.ErrorIs(t, err, work.ErrNoWork, "disallow_tools is missing")
}

// Units without a selection (legacy) are claimable by any runner.
func TestLegacyUnitsNeedNoEnforcementCapabilities(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	req := unitTask(3)
	req.Model = "haiku"
	req.Units = []contracts.TaskUnit{
		{ID: "a", Title: "A", Spec: "a", Model: "haiku"},
		{ID: "b", Title: "B", Spec: "b", Model: "haiku", Selection: &contracts.SelectionSnapshot{Legacy: true, BudgetEnforce: true}},
	}
	_, err := c.Create(ctx, req)
	require.NoError(t, err)
	_, action := claimFor(t, q, "r1", caps("haiku"))
	assert.Equal(t, "haiku", action.Agent.Model)
}

// After the first item only the capabilities of the current unit count: the
// runner that owns the worktree runs a legacy unit 2 even if unit 1 needed
// enforcement.
func TestLaterItemsOnlyNeedTheCurrentUnitCapabilities(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	req := unitTask(3)
	req.Model = "haiku"
	req.Units = []contracts.TaskUnit{
		{ID: "a", Title: "A", Spec: "a", Model: "haiku", Selection: enforcedSelection()},
		{ID: "b", Title: "B", Spec: "b", Model: "haiku"},
	}
	task, err := c.Create(ctx, req)
	require.NoError(t, err)

	enforcing := append(caps("haiku"), contracts.CapabilityBudgetCap, contracts.CapabilityDisallowTools, contracts.CapabilityEffort)
	lease, action := claimFor(t, q, "r1", enforcing)
	complete(t, c, q, lease, delivered("c1", action.Agent.SessionID))
	lease, _ = claimFor(t, q, "r1", caps("haiku"))
	complete(t, c, q, lease, tested(contracts.OutcomeTestsPassed, "c1"))

	lease, _ = claimFor(t, q, "r1", caps("haiku"))
	assert.Equal(t, task.ID+"-u2-implement-r0", lease.WorkItemID)
}
