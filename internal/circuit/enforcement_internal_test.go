package circuit

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/workflow"
	"dor/pkg/contracts"
)

func enforcedSel() *contracts.SelectionSnapshot {
	return &contracts.SelectionSnapshot{
		UnitSelection: contracts.UnitSelection{Model: "haiku", Effort: "low", Budget: contracts.UnitBudget{MaxCostUSD: 1}, Status: contracts.SelectionReady},
		BudgetEnforce: true,
	}
}

const wantCaps = "budget_cap,disallow_tools,effort"

func flowTaskOf(t *testing.T, unit, final string, units ...contracts.TaskUnit) *task {
	t.Helper()
	def, err := workflow.Parse([]byte(`{"schema_version": 3, "policy": "untested", "checks": {}, "unit": [` + unit + `], "final": [` + final + `], "tools": {}}`))
	require.NoError(t, err)
	tk := &task{flow: &flowRun{def: def}, req: contracts.CreateTaskRequest{Model: "haiku", Units: units}}
	for _, u := range units {
		tk.view.Units = append(tk.view.Units, contracts.TaskUnitView{ID: u.ID})
	}
	return tk
}

func agentStep(id, extra string) string {
	return `{"id": "` + id + `", "kind": "agent", "prompt": "p@1"` + extra + `}`
}

func TestEnforcementOnlyBindsStepsThatUseTheSelection(t *testing.T) {
	unit := contracts.TaskUnit{ID: "a", Complexity: "high", Selection: enforcedSel()}

	cases := []struct {
		name        string
		unitSteps   string
		final       string
		first       bool
		step        string
		wantEnforce bool
	}{
		{"model unit by default", agentStep("impl", ""), "", true, "impl", true},
		{"explicit model is exempt", agentStep("impl", `, "model": "opus"`), "", true, "impl", false},
		{"mix: first item needs the unit step", agentStep("impl", "") + "," + agentStep("rev", `, "model": "opus", "after": ["impl"]`), "", true, "impl", true},
		{"mix: fixed step item is exempt", agentStep("impl", "") + "," + agentStep("rev", `, "model": "opus", "after": ["impl"]`), "", false, "rev", false},
		{"mix: unit step item is bound", agentStep("impl", "") + "," + agentStep("rev", `, "model": "opus", "after": ["impl"]`), "", false, "impl", true},
		{"model_by_complexity covering the unit is exempt", agentStep("impl", `, "model_by_complexity": {"high": "opus"}`), "", true, "impl", false},
		{"model_by_complexity not covering it falls to unit", agentStep("impl", `, "model_by_complexity": {"low": "opus"}`), "", true, "impl", true},
		{"final stage agent is exempt", agentStep("impl", `, "model": "opus"`), agentStep("audit", ""), false, "audit", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tk := flowTaskOf(t, c.unitSteps, c.final, unit)
			got := tk.enforcementCapabilities(c.step, c.first)
			if c.wantEnforce {
				assert.Equal(t, wantCaps, got)
			} else {
				assert.Empty(t, got)
			}
		})
	}
}

// A unit step run again on an integration candidate (no current unit) takes
// its capabilities from the last unit, as its model does.
func TestEnforcementOnIntegrationCandidateUsesLastUnit(t *testing.T) {
	first := contracts.TaskUnit{ID: "a", Selection: enforcedSel()}
	last := contracts.TaskUnit{ID: "b"}
	tk := flowTaskOf(t, agentStep("impl", ""), "", first, last)
	tk.view.CurrentUnit = 0 // stale
	tk.view.Flow = &contracts.TaskFlowView{Stage: string(workflow.StageFinal)}
	require.Nil(t, tk.unit())
	assert.Empty(t, tk.enforcementCapabilities("impl", false), "the last unit is legacy")

	last.Selection = enforcedSel()
	tk = flowTaskOf(t, agentStep("impl", ""), "", contracts.TaskUnit{ID: "a"}, last)
	tk.view.Flow = &contracts.TaskFlowView{Stage: string(workflow.StageFinal)}
	assert.Equal(t, wantCaps, tk.enforcementCapabilities("impl", false))
}
