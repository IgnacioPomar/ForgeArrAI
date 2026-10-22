package contracts_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/pkg/contracts"
)

func planTree() []contracts.PlanTask {
	return []contracts.PlanTask{
		{ID: "a", Title: "A"},
		{ID: "b", Title: "B", Goal: "gb", Subtasks: []contracts.PlanTask{{ID: "b1", Title: "B1"}, {ID: "b2", Title: "B2"}}},
		{ID: "c", Title: "C"},
	}
}

func TestPlanLeavesFlattensSubtasksWithTheirParent(t *testing.T) {
	leaves := contracts.PlanLeaves(planTree())
	var ids []string
	for _, l := range leaves {
		ids = append(ids, l.ID)
		assert.Empty(t, l.Subtasks)
	}
	assert.Equal(t, []string{"a", "b1", "b2", "c"}, ids)
	assert.Nil(t, leaves[0].Parent)
	require.NotNil(t, leaves[1].Parent)
	assert.Equal(t, contracts.PlanParent{ID: "b", Title: "B", Goal: "gb"}, *leaves[1].Parent)
	assert.Equal(t, leaves[1].Parent, leaves[2].Parent)
	assert.Nil(t, leaves[3].Parent)
	assert.Empty(t, contracts.PlanLeaves(nil))
}

func TestWithLeavesKeepsTheTree(t *testing.T) {
	src := planTree()
	leaves := contracts.PlanLeaves(src)
	for i := range leaves {
		leaves[i].Model = "m" + leaves[i].ID
	}
	got := contracts.WithLeaves(src, leaves)
	assert.Equal(t, "ma", got[0].Model)
	assert.Empty(t, got[1].Model, "a task that has subtasks keeps its own data")
	assert.Equal(t, "gb", got[1].Goal)
	require.Len(t, got[1].Subtasks, 2)
	assert.Equal(t, "mb1", got[1].Subtasks[0].Model)
	assert.Equal(t, "mb2", got[1].Subtasks[1].Model)
	assert.Nil(t, got[1].Subtasks[0].Parent)
	assert.Equal(t, "mc", got[2].Model)
	assert.Empty(t, src[1].Subtasks[0].Model, "the source is not changed")

	raw, err := json.Marshal(got)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"subtasks"`)
	assert.NotContains(t, string(raw), "Parent")
	var back []contracts.PlanTask
	require.NoError(t, json.Unmarshal(raw, &back))
	assert.Equal(t, got, back)
}

// A result written with the new key keeps the subtasks, and one with the old
// key "units" reads as tasks without any.
func TestPlanResultReadsTasksWithSubtasksAndOldUnits(t *testing.T) {
	var r contracts.PlanResult
	require.NoError(t, json.Unmarshal([]byte(`{"tasks":[{"id":"a","title":"A","subtasks":[{"id":"a1","title":"A1"}]}]}`), &r))
	require.Len(t, r.Tasks, 1)
	require.Len(t, r.Tasks[0].Subtasks, 1)
	assert.Equal(t, "a1", r.Tasks[0].Subtasks[0].ID)

	var old contracts.PlanResult
	require.NoError(t, json.Unmarshal([]byte(`{"units":[{"id":"a","title":"A"}]}`), &old))
	require.Len(t, old.Tasks, 1)
	assert.Empty(t, old.Tasks[0].Subtasks)
}
