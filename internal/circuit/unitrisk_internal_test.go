package circuit

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

func TestUnitSafetyWiring(t *testing.T) {
	sel := func(level string, checks ...string) *contracts.SelectionSnapshot {
		return &contracts.SelectionSnapshot{UnitSelection: contracts.UnitSelection{Risk: contracts.UnitRisk{Level: level}, RequiredChecks: checks}}
	}
	tk := flowTaskOf(t, agentStep("impl", ""), agentStep("fin", ""),
		contracts.TaskUnit{ID: "a", Selection: sel("R3", "negative_tests")},
		contracts.TaskUnit{ID: "b"}, // legacy: no snapshot
		contracts.TaskUnit{ID: "c", Selection: sel("R0")})
	tk.view.CurrentUnit = 0
	tk.view.Flow = &contracts.TaskFlowView{Stage: string(workflowdef.StageUnit)}

	assert.Equal(t, workflowdef.UnitSafety{Risk: "R3", Safeguards: []string{"negative_tests"}}, tk.unitSafety(0))
	assert.Equal(t, workflowdef.UnitSafety{}, tk.unitSafety(1), "a legacy unit has an unknown risk")
	assert.Equal(t, workflowdef.UnitSafety{}, tk.unitSafety(9))
	all := tk.unitSafeties()
	assert.Len(t, all, 3)
	assert.Equal(t, "R0", all[2].Risk)
	assert.Equal(t, tk.unitSafety(0), tk.currentSafety())
	assert.Equal(t, []workflowdef.UnitSafety{tk.unitSafety(0)}, tk.publishSafeties())

	tk.view.CurrentUnit = 1
	assert.Equal(t, workflowdef.UnitSafety{}, tk.currentSafety())
	assert.Equal(t, "", tk.evalState().UnitRisk)
	tk.view.CurrentUnit = 0
	assert.Equal(t, "R3", tk.evalState().UnitRisk)

	tk.view.Flow = &contracts.TaskFlowView{Stage: string(workflowdef.StageFinal)}
	assert.Equal(t, workflowdef.UnitSafety{}, tk.currentSafety())
	assert.Len(t, tk.publishSafeties(), 3, "the final stage repairs every unit")
}

func TestUnmetSafeguardsAreRecorded(t *testing.T) {
	tk := flowTaskOf(t, agentStep("impl", ""), agentStep("fin", ""))
	units := []contracts.TaskUnit{
		{ID: "a", Selection: &contracts.SelectionSnapshot{UnitSelection: contracts.UnitSelection{RequiredChecks: []string{"failure_recovery"}}}},
		{ID: "b"},
	}
	ev := unmetSafeguards(units, tk.flow.def, time.Time{})
	if assert.Len(t, ev, 1) {
		assert.Equal(t, contracts.EventSafeguardUnmet, ev[0].Kind)
		assert.Equal(t, "a", ev[0].Unit)
		assert.Equal(t, "failure_recovery", ev[0].CheckID)
	}
}
