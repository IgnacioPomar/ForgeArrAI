package circuit

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/workflowdef"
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
	def, err := workflowdef.Parse([]byte(`{"schema_version": 3, "policy": "untested", "checks": {}, "unit": [` + unit + `], "final": [` + final + `], "tools": {}}`))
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
	tk.view.Flow = &contracts.TaskFlowView{Stage: string(workflowdef.StageFinal)}
	require.Nil(t, tk.unit())
	assert.Empty(t, tk.enforcementCapabilities("impl", false), "the last unit is legacy")

	last.Selection = enforcedSel()
	tk = flowTaskOf(t, agentStep("impl", ""), "", contracts.TaskUnit{ID: "a"}, last)
	tk.view.Flow = &contracts.TaskFlowView{Stage: string(workflowdef.StageFinal)}
	assert.Equal(t, wantCaps, tk.enforcementCapabilities("impl", false))
}

func budgetSel(enforce, subagents bool) *contracts.SelectionSnapshot {
	return &contracts.SelectionSnapshot{
		UnitSelection: contracts.UnitSelection{Model: "haiku", Effort: "low", Budget: contracts.UnitBudget{MaxCostUSD: 3, MaxMinutes: 40}, Delegation: contracts.PolicyDelegation{AllowSubagents: subagents}, Status: contracts.SelectionReady},
		BudgetEnforce: enforce,
	}
}

// The limits bind only the steps that take the model of the selection, and
// only the controls the snapshot enables.
func TestUnitEnforcementOnlyBindsSelectionSteps(t *testing.T) {
	steps := agentStep("impl", "") + "," + agentStep("rev", `, "model": "opus", "after": ["impl"]`) + "," +
		agentStep("cx", `, "model_by_complexity": {"high": "opus"}, "after": ["rev"]`) + "," +
		agentStep("lo", `, "model_by_complexity": {"low": "opus"}, "after": ["cx"]`)
	unit := contracts.TaskUnit{ID: "a", Complexity: "high", Selection: budgetSel(true, false)}
	tk := flowTaskOf(t, steps, "", unit)
	step := func(id string) workflowdef.Step {
		s, _, ok := tk.flow.def.Step(id)
		require.True(t, ok)
		return s
	}
	bound := &contracts.AgentEnforcement{MaxBudgetUSD: 3, TimeoutSeconds: 2400, DisallowedTools: []string{"Task", "Agent"}}
	assert.Equal(t, bound, tk.unitEnforcement(step("impl"), 0), "a step on the unit model is bound")
	assert.Nil(t, tk.unitEnforcement(step("rev"), 0), "a fixed model is exempt")
	assert.Nil(t, tk.unitEnforcement(step("cx"), 0), "model_by_complexity covering the unit is exempt")
	assert.Equal(t, bound, tk.unitEnforcement(step("lo"), 0), "model_by_complexity not covering it falls to the unit")

	// Budget not enforced: no cap and no limit, only the ban if subagents are off.
	tk.req.Units[0].Selection = budgetSel(false, false)
	assert.Equal(t, &contracts.AgentEnforcement{DisallowedTools: []string{"Task", "Agent"}}, tk.unitEnforcement(step("impl"), 0))
	tk.req.Units[0].Selection = budgetSel(false, true)
	assert.Equal(t, &contracts.AgentEnforcement{}, tk.unitEnforcement(step("impl"), 0), "nothing to impose")

	// Legacy and no snapshot.
	tk.req.Units[0].Selection = &contracts.SelectionSnapshot{Legacy: true, BudgetEnforce: true}
	assert.Nil(t, tk.unitEnforcement(step("impl"), 0))
	tk.req.Units[0].Selection = nil
	assert.Nil(t, tk.unitEnforcement(step("impl"), 0))
}

// The cap of an invocation is the balance the earlier ones of the unit left:
// the cost and time of deliveries and of failed runs; a run killed before it
// reported a cost counts the cap it had; other units and tools do not count.
func TestUnitEnforcementGivesTheBalanceOfTheUnit(t *testing.T) {
	unit := contracts.TaskUnit{ID: "a", Selection: budgetSel(true, true)}
	other := contracts.TaskUnit{ID: "b", Selection: budgetSel(true, true)}
	tk := flowTaskOf(t, agentStep("impl", ""), "", unit, other)
	step, _, _ := tk.flow.def.Step("impl")
	assert.Equal(t, &contracts.AgentEnforcement{MaxBudgetUSD: 3, TimeoutSeconds: 2400}, tk.unitEnforcement(step, 0), "nothing spent")

	add := func(unitID, kind, output string) {
		tk.executions = append(tk.executions, &execution{unit: unitID, kind: kind, output: json.RawMessage(output)})
	}
	add("a", "agent", `{"outcome":"delivered","cost_usd":0.75,"duration_ms":300000}`) // a delivery
	add("a", "agent", `{"cost_usd":0.5,"cost_cap_usd":2.25,"duration_ms":120000}`)    // a cut run that reported
	add("a", "agent", `{"cost_cap_usd":0.5,"duration_ms":60000}`)                     // killed: counts its cap
	add("a", "tool", `{"outcome":"tests_failed","cost_usd":9,"duration_ms":9999999}`) // not an agent
	add("b", "agent", `{"cost_usd":9,"duration_ms":9999999}`)                         // another unit
	add("a", "agent", `not json`)                                                     // unreadable: ignored
	got := tk.unitEnforcement(step, 0)
	assert.InDelta(t, 3-0.75-0.5-0.5, got.MaxBudgetUSD, 1e-9)
	assert.Equal(t, 40*60-300-120-60, got.TimeoutSeconds)

	// A spent balance still yields the minimum cap and limit, never none.
	add("a", "agent", `{"cost_usd":5,"duration_ms":9999999}`)
	got = tk.unitEnforcement(step, 0)
	assert.Equal(t, 0.01, got.MaxBudgetUSD)
	assert.Equal(t, 1, got.TimeoutSeconds)
}
