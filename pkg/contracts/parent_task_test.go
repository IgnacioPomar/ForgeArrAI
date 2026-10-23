package contracts

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A redesign keeps the leaves that are done and, for a Subtask, belong to a
// Task already merged: the others are only in the branch of their Task.
func TestClosedLeavesStopAtTheSubtasksOfATaskNotMerged(t *testing.T) {
	leaf := func(id, parent, status string) ExecutionTaskView {
		return ExecutionTaskView{ID: id, ParentTaskID: parent, Status: status}
	}
	v := ExecutionView{Lifecycle: LifecycleStoryBranchV1, Tasks: []ExecutionTaskView{
		leaf("plain", "", TaskDone),
		leaf("a1", "a", TaskDone),
		leaf("a2", "a", TaskDone),
		leaf("b1", "b", TaskDone),
		leaf("b2", "b", TaskPending),
	}}
	assert.Equal(t, 1, v.ClosedLeaves(), "a is not known: its Subtasks are not closed")
	v.ParentTasks = []ExecutionParentTask{{ID: "a", Status: ParentTaskMerging}, {ID: "b", Status: ParentTaskMerged}}
	assert.Equal(t, 1, v.ClosedLeaves(), "a is being merged")
	v.ParentTasks[0].Status = ParentTaskMerged
	assert.Equal(t, 4, v.ClosedLeaves(), "b2 has not run")
	v.Tasks[4].Status = TaskDone
	assert.Equal(t, 5, v.ClosedLeaves())
	v.ParentTasks[1].Status = ParentTaskOpen
	assert.Equal(t, 3, v.ClosedLeaves(), "the Subtasks of b are not closed")
}

// Without a branch per story the Subtasks are leaves like any other: every
// leaf that is done, in order, counts.
func TestClosedLeavesOfAnExecutionWithoutStoryBranches(t *testing.T) {
	v := ExecutionView{Tasks: []ExecutionTaskView{
		{ID: "a1", ParentTaskID: "a", Status: TaskDone},
		{ID: "a2", ParentTaskID: "a", Status: TaskDone},
		{ID: "b", Status: TaskPending},
	}}
	assert.Equal(t, 2, v.ClosedLeaves())
	v.Lifecycle = LifecycleLegacyIntegrate
	assert.Equal(t, 2, v.ClosedLeaves())
}
