package circuit

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

// Only the steps under the selection are held back when the budget of the
// unit is spent: a step whose model the flow fixes (a reviewer) still runs.
func TestHoldForBudgetOnlyHoldsSelectionSteps(t *testing.T) {
	steps := agentStep("impl", "") + "," + agentStep("rev", `, "model": "opus", "after": ["impl"]`)
	tk := flowExecutionOf(t, steps, "", contracts.ExecutionTask{ID: "a", Selection: budgetSel(true, false)})
	tk.view.Flow = &contracts.ExecutionFlowView{Stage: string(workflowdef.StageTask)}
	step := func(id string) workflowdef.Step {
		s, _, ok := tk.flow.def.Step(id)
		require.True(t, ok)
		return s
	}
	tk.attempts = append(tk.attempts, &attempt{task: "a", kind: "agent", output: json.RawMessage(`{"cost_usd":2.995,"duration_ms":1000}`)})
	assert.False(t, tk.holdForBudget(step("rev"), nil), "a fixed model is not governed by the budget")
	assert.Nil(t, tk.view.Pause)
	assert.True(t, tk.holdForBudget(step("impl"), &feedback{from: "tests", max: 2, testedCommit: "c1", diagnostics: "FAIL"}), "less than a cent left")
	require.NotNil(t, tk.view.Pause)
	require.NotNil(t, tk.view.Pause.Budget)
	assert.Equal(t, &contracts.BudgetResume{From: "tests", Max: 2, TestedCommit: "c1", Diagnostics: "FAIL"}, tk.view.Pause.Budget.Resume)
	assert.Equal(t, "a", tk.view.Pause.Task)
}

func TestSameModel(t *testing.T) {
	assert.True(t, sameModel("claude-haiku-5-5", "claude-haiku-5-5"))
	assert.True(t, sameModel("claude-haiku-5-5-20261001", "claude-haiku-5-5"))
	assert.True(t, sameModel("claude-sonnet-5-5[1m]", "claude-sonnet-5-5"))
	assert.False(t, sameModel("claude-haiku-5-5", "claude-haiku-5"), "not a prefix of another id")
	assert.False(t, sameModel("claude-haiku-5-5", ""))
}
