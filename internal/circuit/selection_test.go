package circuit_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/pkg/contracts"
)

var enforcingCaps = []string{contracts.CapabilityBudgetCap, contracts.CapabilityDisallowTools, contracts.CapabilityEffort}

// readySnapshot is the snapshot of a unit the policy assigned model and
// effort to.
func readySnapshot(model, effort, complexity string) *contracts.SelectionSnapshot {
	return &contracts.SelectionSnapshot{
		TaskSelection: contracts.TaskSelection{
			PolicyVersion: 1, Total: 1, Model: model, Effort: effort, Status: contracts.SelectionReady,
			Budget: contracts.TaskBudget{MaxCostUSD: 1, MaxMinutes: 20},
		},
		BudgetEnforce: true, Thresholds: []float64{0.5, 0.8, 1}, Complexity: complexity,
	}
}

// The snapshot pinned in a unit is what it runs with: its model, effort and
// complexity win over the rest of the request, the agent steps whose model
// the flow fixes are recorded as overrides, and a unit without a snapshot
// (a task that predates the policy) is shown as legacy, unchanged. The
// snapshot survives a restart.
func TestSelectionSnapshotIsPinnedAtCreation(t *testing.T) {
	ctx := context.Background()
	c, q := setup(t)
	store := circuit.NewMemStore()
	require.NoError(t, c.Restore(ctx, store))
	req := flowExecution(testFlow)
	req.Tasks[0].Model, req.Tasks[0].Effort, req.Tasks[0].Complexity = "opus", "high", "high"
	req.Tasks[0].Selection = readySnapshot("haiku", "low", "low")
	req.Tasks[1].Model, req.Tasks[1].Effort = "haiku", "medium"
	execution, err := c.Create(ctx, req)
	require.NoError(t, err)

	sub, cli := execution.Tasks[0], execution.Tasks[1]
	assert.Equal(t, "haiku", sub.Model, "the model of the snapshot, not the copy in the request")
	assert.Equal(t, "low", sub.Effort)
	assert.False(t, sub.Legacy)
	require.NotNil(t, sub.Selection)
	assert.Equal(t, 1, sub.Selection.PolicyVersion)
	assert.Equal(t, []contracts.StepModelOverride{{Step: "style", Model: "haiku"}}, sub.Selection.StepOverrides,
		"the style step fixes its model; implement and adversary take the selection")
	assert.True(t, cli.Legacy, "no snapshot: legacy")
	assert.Nil(t, cli.Selection)
	assert.Equal(t, "haiku", cli.Model)
	assert.Equal(t, "medium", cli.Effort)

	lease, action := claimFor(t, q, "r1", append(caps("opus", "haiku"), enforcingCaps...))
	require.Equal(t, "implement", action.StepID, lease.WorkItemID)
	assert.Equal(t, "haiku", action.Agent.Model)
	assert.Equal(t, "low", action.Agent.Effort)

	restarted := circuit.New(q, func() time.Time { return t0 })
	require.NoError(t, restarted.Restore(ctx, store))
	got, err := restarted.Get(ctx, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, sub.Selection, got.Tasks[0].Selection)
	assert.True(t, got.Tasks[1].Legacy)
}

// A unit of the policy runs with a ready selection or not at all; a legacy
// snapshot (a plan run as planned) keeps the model and effort planned.
func TestSelectionSnapshotThatCannotRunIsRefused(t *testing.T) {
	ctx := context.Background()
	c, _ := setup(t)
	for _, status := range []string{contracts.SelectionUnscored, contracts.SelectionInvalid, contracts.SelectionExceptionPending, contracts.SelectionExceptionRejected} {
		req := taskExecution(3)
		req.Tasks[0].Selection = readySnapshot("haiku", "low", "low")
		req.Tasks[0].Selection.Status = status
		_, err := c.Create(ctx, req)
		require.ErrorIs(t, err, circuit.ErrInvalid, status)
		assert.Contains(t, err.Error(), "unit 1 (sub): its selection is "+status)
	}
	req := taskExecution(3)
	req.Tasks[0].Selection = readySnapshot("", "low", "low")
	_, err := c.Create(ctx, req)
	require.ErrorIs(t, err, circuit.ErrInvalid)

	req = taskExecution(3)
	req.Tasks[0].Selection = &contracts.SelectionSnapshot{TaskSelection: contracts.TaskSelection{Status: contracts.SelectionLegacy}, Legacy: true}
	execution, err := c.Create(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, "haiku", execution.Tasks[0].Model)
	assert.Equal(t, "low", execution.Tasks[0].Effort)
	assert.True(t, execution.Tasks[0].Legacy)
	assert.NotNil(t, execution.Tasks[0].Selection)
}
