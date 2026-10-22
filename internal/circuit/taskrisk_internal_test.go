package circuit

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

func TestTaskSafetyWiring(t *testing.T) {
	sel := func(level string, checks ...string) *contracts.SelectionSnapshot {
		return &contracts.SelectionSnapshot{TaskSelection: contracts.TaskSelection{Risk: contracts.TaskRisk{Level: level}, RequiredChecks: checks}}
	}
	tk := flowExecutionOf(t, agentStep("impl", ""), agentStep("fin", ""),
		contracts.ExecutionTask{ID: "a", Selection: sel("R3", "negative_tests")},
		contracts.ExecutionTask{ID: "b"}, // legacy: no snapshot
		contracts.ExecutionTask{ID: "c", Selection: sel("R0")})
	tk.view.CurrentTask = 0
	tk.view.Flow = &contracts.ExecutionFlowView{Stage: string(workflowdef.StageUnit)}

	assert.Equal(t, workflowdef.UnitSafety{Risk: "R3", Safeguards: []string{"negative_tests"}}, tk.taskSafety(0))
	assert.Equal(t, workflowdef.UnitSafety{}, tk.taskSafety(1), "a legacy unit has an unknown risk")
	assert.Equal(t, workflowdef.UnitSafety{}, tk.taskSafety(9))
	all := tk.taskSafeties()
	assert.Len(t, all, 3)
	assert.Equal(t, "R0", all[2].Risk)
	assert.Equal(t, tk.taskSafety(0), tk.currentSafety())
	assert.Equal(t, []workflowdef.UnitSafety{tk.taskSafety(0)}, tk.publishSafeties())

	tk.view.CurrentTask = 1
	assert.Equal(t, workflowdef.UnitSafety{}, tk.currentSafety())
	assert.Equal(t, "", tk.evalState().UnitRisk)
	tk.view.CurrentTask = 0
	assert.Equal(t, "R3", tk.evalState().UnitRisk)

	tk.view.Flow = &contracts.ExecutionFlowView{Stage: string(workflowdef.StageFinal)}
	assert.Equal(t, workflowdef.UnitSafety{}, tk.currentSafety())
	assert.Len(t, tk.publishSafeties(), 3, "the final stage repairs every unit")
}

func TestUnmetSafeguardsAreRecorded(t *testing.T) {
	tk := flowExecutionOf(t, agentStep("impl", ""), agentStep("fin", ""))
	tasks := []contracts.ExecutionTask{
		{ID: "a", Selection: &contracts.SelectionSnapshot{TaskSelection: contracts.TaskSelection{RequiredChecks: []string{"failure_recovery"}}}},
		{ID: "b"},
	}
	ev := unmetSafeguards(tasks, tk.flow.def, time.Time{})
	if assert.Len(t, ev, 1) {
		assert.Equal(t, contracts.EventSafeguardUnmet, ev[0].Kind)
		assert.Equal(t, "a", ev[0].Task)
		assert.Equal(t, "failure_recovery", ev[0].CheckID)
	}
}
