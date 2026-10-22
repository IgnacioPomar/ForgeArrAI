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

// The agent spec of a unit carries what the runner imposes: the cost cap and
// the time limit of its budget and the ban on subagents. A legacy unit and a
// unit without a snapshot carry none.
func TestAgentSpecCarriesTheEnforcementOfTheSnapshot(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	req := taskExecution(3)
	req.Model = "haiku"
	req.Tasks = []contracts.ExecutionTask{
		{ID: "a", Title: "A", Spec: "a", Model: "haiku", Selection: &contracts.SelectionSnapshot{
			TaskSelection: contracts.TaskSelection{Model: "haiku", Effort: "low", Budget: contracts.TaskBudget{MaxCostUSD: 3, MaxMinutes: 40}, Status: contracts.SelectionReady},
			BudgetEnforce: true,
		}},
		{ID: "b", Title: "B", Spec: "b", Model: "haiku", Selection: &contracts.SelectionSnapshot{Legacy: true, BudgetEnforce: true}},
		{ID: "c", Title: "C", Spec: "c", Model: "haiku"},
	}
	_, err := c.Create(ctx, req)
	require.NoError(t, err)

	all := append(caps("haiku"), contracts.CapabilityBudgetCap, contracts.CapabilityDisallowTools, contracts.CapabilityEffort)
	for i, want := range []*contracts.AgentEnforcement{
		{MaxBudgetUSD: 3, TimeoutSeconds: 2400, DisallowedTools: []string{"Task", "Agent"}}, nil, nil,
	} {
		lease, action := claimFor(t, q, "r1", all)
		assert.Equal(t, want, action.Agent.Enforcement, "unit %d", i+1)
		complete(t, c, q, lease, delivered("c"+string(rune('1'+i)), action.Agent.SessionID))
		lease, _ = claimFor(t, q, "r1", all)
		complete(t, c, q, lease, tested(contracts.OutcomeTestsPassed, "c"+string(rune('1'+i))))
	}
}

// The metrics of an invocation that was cut reach the circuit as the output
// of the failed execution, next to the error kind.
func TestFailureMetricsAreKeptWithTheFailedExecution(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	execution, err := c.Create(ctx, devExecution(3))
	require.NoError(t, err)
	lease, _ := claim(t, q, "r1")

	cost, turns := 0.5, 3
	metrics, err := json.Marshal(contracts.FailureMetrics{CostUSD: &cost, DurationMS: 1200, NumTurns: &turns,
		ModelUsage: json.RawMessage(`{"claude-haiku-5-5":{"costUSD":0.5}}`), ModelsUsed: []string{"claude-haiku-5-5"}})
	require.NoError(t, err)
	sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: "r1", Attempt: lease.Attempt, ErrorKind: "budget_exhausted", Metrics: metrics}
	require.NoError(t, q.Fail(ctx, sub))
	require.NoError(t, c.FailureRecorded(ctx, sub, "cost cap"))

	got, err := c.Get(ctx, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, "budget_exhausted", got.Attempts[0].ErrorKind)
	var kept contracts.FailureMetrics
	require.NoError(t, json.Unmarshal(got.Attempts[0].Output, &kept))
	require.NotNil(t, kept.CostUSD)
	assert.Equal(t, 0.5, *kept.CostUSD)
	assert.Equal(t, []string{"claude-haiku-5-5"}, kept.ModelsUsed)
}

// The metrics of a failed run, stored by FailureRecorded, reduce the limits
// of the agent that retries it: the retry gets the balance, not the budget
// the failed run was launched with. A crash without a cost leaves the cost
// untouched; a run killed at the limit costs its cap, which leaves no balance:
// the task then waits for a person to extend the budget instead of retrying
// without one.
func TestRecoveryAfterAFailedRunGetsTheBalanceItLeft(t *testing.T) {
	for _, tc := range []struct {
		name    string
		metrics contracts.FailureMetrics
		wantUSD float64
		wantSec int
	}{
		{"reported cost", contracts.FailureMetrics{CostUSD: ptr(1.0), DurationMS: 600000}, 2, 1800},
		{"killed at the limit", contracts.FailureMetrics{CostCapUSD: 3, DurationMS: 120000}, 0, 0},
		{"crash without cost", contracts.FailureMetrics{DurationMS: 60000}, 3, 2340},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, q := setup(t)
			ctx := context.Background()
			req := taskExecution(3)
			req.Model = "haiku"
			req.Tasks = []contracts.ExecutionTask{{ID: "a", Title: "A", Spec: "a", Model: "haiku", Selection: &contracts.SelectionSnapshot{
				TaskSelection: contracts.TaskSelection{Model: "haiku", Effort: "low", Budget: contracts.TaskBudget{MaxCostUSD: 3, MaxMinutes: 40}, Status: contracts.SelectionReady},
				BudgetEnforce: true,
			}}}
			execution, err := c.Create(ctx, req)
			require.NoError(t, err)
			all := append(caps("haiku"), contracts.CapabilityBudgetCap, contracts.CapabilityDisallowTools, contracts.CapabilityEffort)
			lease, first := claimFor(t, q, "r1", all)
			require.NotNil(t, first.Agent.Enforcement)
			assert.Equal(t, 3.0, first.Agent.Enforcement.MaxBudgetUSD)
			assert.Equal(t, 2400, first.Agent.Enforcement.TimeoutSeconds)

			metrics, err := json.Marshal(tc.metrics)
			require.NoError(t, err)
			sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: "r1", Attempt: lease.Attempt, ErrorKind: "agent_failed", Metrics: metrics}
			require.NoError(t, q.Fail(ctx, sub))
			require.NoError(t, c.FailureRecorded(ctx, sub, "failed"))
			if tc.wantUSD == 0 {
				got, err := c.Get(ctx, execution.ID)
				require.NoError(t, err)
				assert.Equal(t, contracts.ExecutionWaitingHuman, got.Status)
				require.NotNil(t, got.Pause)
				require.NotNil(t, got.Pause.Budget)
				assert.Equal(t, contracts.BudgetCost, got.Pause.Budget.Dimension)
				require.NotNil(t, got.Pause.Budget.Failure, "the real error of the run is kept")
				assert.Equal(t, "agent_failed", got.Pause.Budget.Failure.ErrorKind)
				_, err = c.ResumeFailure(ctx, execution.ID, lease.WorkItemID)
				assert.ErrorIs(t, err, circuit.ErrConflict, "nothing to recover: the task waits for an extension")
				// The extension recovers the run with the new balance.
				_, err = c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionRetry, Budget: &contracts.BudgetExtension{ExtraUSD: 1}})
				require.NoError(t, err)
				_, retry := claimFor(t, q, "r1", all)
				require.True(t, retry.Agent.Recovery)
				assert.InDelta(t, 1.0, retry.Agent.Enforcement.MaxBudgetUSD, 1e-9)
				return
			}
			_, err = c.ResumeFailure(ctx, execution.ID, lease.WorkItemID)
			require.NoError(t, err)

			_, retry := claimFor(t, q, "r1", all)
			require.True(t, retry.Agent.Recovery)
			require.NotNil(t, retry.Agent.Enforcement)
			assert.InDelta(t, tc.wantUSD, retry.Agent.Enforcement.MaxBudgetUSD, 1e-9)
			assert.Equal(t, tc.wantSec, retry.Agent.Enforcement.TimeoutSeconds)
		})
	}
}

func ptr[T any](v T) *T { return &v }
