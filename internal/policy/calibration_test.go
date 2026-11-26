package policy_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/policy"
	"dor/pkg/contracts"
)

func calUnit(status, model string, min, max int, risk string, v int, spent, limit float64, ms int64) contracts.ExecutionTaskView {
	return contracts.ExecutionTaskView{
		Status: status, Round: 1,
		Selection: &contracts.SelectionSnapshot{TaskSelection: contracts.TaskSelection{
			PolicyVersion: v, Model: model, Effort: "high", Risk: contracts.TaskRisk{Level: risk},
			Band: &contracts.PolicyBand{Min: min, Max: max},
		}},
		Budget: &contracts.TaskBudgetView{SpentUSD: spent, LimitUSD: limit, ElapsedMS: ms, Violations: 1},
	}
}

func TestCalibrate(t *testing.T) {
	rep := policy.Calibrate([]contracts.ExecutionView{
		{Tasks: []contracts.ExecutionTaskView{
			calUnit(contracts.TaskDone, "m1", 3, 4, "R1", 1, 1, 3, 60000),
			calUnit(contracts.TaskFailed, "m1", 3, 4, "R2", 2, 3, 3, 180000),
			{Status: contracts.TaskDone, Model: "old", Budget: &contracts.TaskBudgetView{SpentUSD: 5}},
		}},
	})
	assert.Equal(t, 1, rep.Executions)
	assert.Equal(t, 3, rep.Tasks)
	assert.Equal(t, 1, rep.LegacyTasks)
	require.Len(t, rep.ByBand, 2)
	assert.Equal(t, "3-4", rep.ByBand[0].Key)
	g := rep.ByBand[0]
	assert.Equal(t, 2, g.Tasks)
	assert.Equal(t, 1, g.Done)
	assert.Equal(t, 1, g.Failed)
	assert.InDelta(t, 4, g.SpentUSD, 1e-9)
	assert.InDelta(t, 3, g.MaxSpentUSD, 1e-9)
	assert.InDelta(t, 2, g.AvgSpentUSD, 1e-9)
	assert.InDelta(t, 4.0/6, g.Utilization, 1e-9)
	assert.InDelta(t, 2, g.AvgMinutes, 1e-9)
	assert.Len(t, rep.ByRisk, 3)
	assert.Len(t, rep.ByPolicy, 3)
	assert.Equal(t, "old", rep.ByModel[1].Key)
	assert.Equal(t, "legacy", rep.ByBand[1].Key)
}
