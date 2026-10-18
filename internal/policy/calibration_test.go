package policy_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/policy"
	"dor/pkg/contracts"
)

func calUnit(status, model string, min, max int, risk string, v int, spent, limit float64, ms int64) contracts.TaskUnitView {
	return contracts.TaskUnitView{
		Status: status, Round: 1,
		Selection: &contracts.SelectionSnapshot{UnitSelection: contracts.UnitSelection{
			PolicyVersion: v, Model: model, Effort: "high", Risk: contracts.UnitRisk{Level: risk},
			Band: &contracts.PolicyBand{Min: min, Max: max},
		}},
		Budget: &contracts.UnitBudgetView{SpentUSD: spent, LimitUSD: limit, ElapsedMS: ms, Violations: 1},
	}
}

func TestCalibrate(t *testing.T) {
	rep := policy.Calibrate([]contracts.TaskView{
		{Units: []contracts.TaskUnitView{
			calUnit(contracts.UnitDone, "m1", 3, 4, "R1", 1, 1, 3, 60000),
			calUnit(contracts.UnitFailed, "m1", 3, 4, "R2", 2, 3, 3, 180000),
			{Status: contracts.UnitDone, Model: "old", Budget: &contracts.UnitBudgetView{SpentUSD: 5}},
		}},
	})
	assert.Equal(t, 1, rep.Tasks)
	assert.Equal(t, 3, rep.Units)
	assert.Equal(t, 1, rep.LegacyUnits)
	require.Len(t, rep.ByBand, 2)
	assert.Equal(t, "3-4", rep.ByBand[0].Key)
	g := rep.ByBand[0]
	assert.Equal(t, 2, g.Units)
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
