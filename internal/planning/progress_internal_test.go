package planning

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/store/db"
	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

func progressDef(t *testing.T) *workflowdef.Definition {
	t.Helper()
	def, err := workflowdef.Parse([]byte(`{"schema_version": 3, "policy": "development",
	  "checks": {"unit-tests": {"type": "unit", "scope": "unit", "required": true}},
	  "unit": [{"id": "implement", "kind": "agent", "prompt": "implementer@1", "session": "unit"},
	           {"id": "unit_tests", "kind": "tool", "tool": "unit-tests", "after": ["implement"], "check": "unit-tests"},
	           {"id": "cleanup", "kind": "agent", "prompt": "implementer@1", "after": ["unit_tests"]}],
	  "final": [{"id": "integrate", "kind": "integrate"}],
	  "tools": {"unit-tests": {"command": "go test", "evaluator": "go-test-json"}}}`))
	require.NoError(t, err)
	return &def
}

// A closed task shows the steps as they were kept, a skipped one included; an
// old closed task without them shows what ran as done and the rest as
// skipped; a future task shows everything pending.
func TestProgressOfClosedAndFutureExecutions(t *testing.T) {
	b := progressBuilder{def: progressDef(t), withLines: map[int64]bool{}, own: []db.StepAttempt{
		{ID: 1, ExecutionID: "T", TaskID: "a", StepID: "implement"},
		{ID: 2, ExecutionID: "T", TaskID: "b", StepID: "implement"},
		{ID: 3, ExecutionID: "T", TaskID: "b", StepID: "unit_tests"},
	}}
	execution := &contracts.ExecutionView{ID: "T", CurrentTask: 2, Flow: &contracts.ExecutionFlowView{Stage: "task", Steps: []contracts.FlowStepView{
		{ID: "implement", Stage: "task", Status: "RUNNING"}, {ID: "unit_tests", Stage: "task", Status: "PENDING"}, {ID: "cleanup", Stage: "task", Status: "PENDING"},
	}}, Tasks: []contracts.ExecutionTaskView{
		{ID: "a", Status: contracts.TaskDone, Steps: []contracts.FlowStepView{
			{ID: "implement", Stage: "task", Status: "DONE"}, {ID: "unit_tests", Stage: "task", Status: "SKIPPED"}, {ID: "cleanup", Stage: "task", Status: "DONE"},
		}},
		{ID: "b", Status: contracts.TaskDone}, // closed before the steps were kept
		{ID: "c", Status: contracts.TaskImplementing},
		{ID: "d", Status: contracts.TaskPending},
	}}

	got := func(i int) map[string]string {
		u := execution.Tasks[i]
		v := b.execution(execution, i, progressTask{id: u.ID, status: u.Status})
		return stepStatuses(v.Steps)
	}
	assert.Equal(t, map[string]string{"implement": "done", "unit_tests": "skipped", "cleanup": "done"}, got(0))
	assert.Equal(t, map[string]string{"implement": "done", "unit_tests": "done", "cleanup": "skipped"}, got(1))
	assert.Equal(t, map[string]string{"implement": "running", "unit_tests": "pending", "cleanup": "pending"}, got(2))
	assert.Equal(t, map[string]string{"implement": "pending", "unit_tests": "pending", "cleanup": "pending"}, got(3))
	assert.True(t, b.execution(execution, 2, progressTask{id: "c", status: contracts.TaskImplementing}).Current)
	assert.False(t, b.execution(execution, 0, progressTask{id: "a", status: contracts.TaskDone}).Current)
	assert.Len(t, b.execution(execution, 0, progressTask{id: "a", status: contracts.TaskDone}).Steps[0].Attempts, 1)
}

func stepStatuses(steps []contracts.ProgressStepView) map[string]string {
	m := map[string]string{}
	for _, s := range steps {
		m[s.ID] = s.Status
	}
	return m
}

func attemptView(id int64, ended bool) contracts.StepAttemptView {
	v := contracts.StepAttemptView{ID: id}
	if ended {
		now := time.Now()
		v.EndedAt = &now
	}
	return v
}

// A step skipped in the current task stays skipped; a failed closed task
// without kept steps shows what ran as done and the rest as pending.
func TestProgressSkippedStepAndFailedExecutionFallback(t *testing.T) {
	b := progressBuilder{def: progressDef(t), withLines: map[int64]bool{}, own: []db.StepAttempt{{ID: 1, TaskID: "a", StepID: "implement"}}}
	execution := &contracts.ExecutionView{CurrentTask: 0, Flow: &contracts.ExecutionFlowView{Stage: "task", Steps: []contracts.FlowStepView{
		{ID: "implement", Stage: "task", Status: "DONE"}, {ID: "unit_tests", Stage: "task", Status: "SKIPPED"}, {ID: "cleanup", Stage: "task", Status: "RUNNING"},
	}}, Tasks: []contracts.ExecutionTaskView{{ID: "a", Status: contracts.TaskImplementing}, {ID: "z", Status: contracts.TaskFailed}}}
	v := b.execution(execution, 0, progressTask{id: "a", status: contracts.TaskImplementing})
	assert.Equal(t, map[string]string{"implement": "done", "unit_tests": "skipped", "cleanup": "running"}, stepStatuses(v.Steps))

	b.own = []db.StepAttempt{{ID: 2, TaskID: "z", StepID: "implement"}}
	v = b.execution(execution, 1, progressTask{id: "z", status: contracts.TaskFailed})
	assert.Equal(t, map[string]string{"implement": "done", "unit_tests": "pending", "cleanup": "pending"}, stepStatuses(v.Steps))
	assert.False(t, v.Current)
}

// A pause in the final stage makes that step wait and the current point
// paused in the final stage.
func TestProgressPauseInTheFinalStage(t *testing.T) {
	b := progressBuilder{def: progressDef(t), withLines: map[int64]bool{}, own: []db.StepAttempt{{ID: 7, TaskID: "", StepID: "integrate"}}}
	execution := &contracts.ExecutionView{Status: contracts.ExecutionWaitingHuman, CurrentTask: 0,
		Pause: &contracts.ExecutionPause{Stage: "final", StepID: "integrate"},
		Flow: &contracts.ExecutionFlowView{Stage: "final", Steps: []contracts.FlowStepView{
			{ID: "implement", Stage: "task", Status: "DONE"}, {ID: "integrate", Stage: "final", Status: "RUNNING"},
		}}, Tasks: []contracts.ExecutionTaskView{{ID: "a", Status: contracts.TaskDone}}}
	final := b.final(execution)
	require.NotNil(t, final)
	assert.Equal(t, "waiting", final.Steps[0].Status)
	assert.Equal(t, "waiting", final.Status)
	executions := []contracts.ProgressExecutionView{b.execution(execution, 0, progressTask{id: "a", status: contracts.TaskDone})}
	assert.False(t, executions[0].Current)
	cur := b.current(execution, executions, final)
	require.NotNil(t, cur)
	assert.Equal(t, contracts.ProgressCurrent{Stage: "final", StepID: "integrate", AttemptID: 7, Attention: "paused"}, *cur)
}

// The open attempt is the current one whatever its position; without an open
// one it is the last. Attempts keep their order.
func TestProgressCurrentAttemptIsTheOpenOne(t *testing.T) {
	assert.EqualValues(t, 5, latest([]contracts.StepAttemptView{attemptView(3, true), attemptView(5, false), attemptView(9, true)}))
	assert.EqualValues(t, 9, latest([]contracts.StepAttemptView{attemptView(3, true), attemptView(9, true)}))
	assert.EqualValues(t, 0, latest(nil))

	b := progressBuilder{def: progressDef(t), withLines: map[int64]bool{2: true}, own: []db.StepAttempt{
		{ID: 1, TaskID: "a", StepID: "implement"}, {ID: 2, TaskID: "a", StepID: "implement"}, {ID: 3, TaskID: "b", StepID: "implement"},
	}}
	got := b.step("implement", "agent", "running", attemptsOf(b.own, "a", "implement"))
	require.Len(t, got.Attempts, 2)
	assert.EqualValues(t, 1, got.Attempts[0].ID)
	assert.EqualValues(t, 2, got.Attempts[1].ID)
	assert.True(t, got.HasTranscript)
	assert.False(t, b.step("implement", "agent", "done", attemptsOf(b.own, "b", "implement")).HasTranscript)
}

// The operation in flight is shown over a newer ended one; a failed step of
// an ended operation is the failed current point, a running one is current.
func TestProgressIntegrationOperationAndCurrent(t *testing.T) {
	ops := []db.IntegrationOperation{{ID: "new", Status: "failed"}, {ID: "live", Status: "preparing"}, {ID: "old", Status: "published"}}
	assert.Equal(t, "live", pickOperation(ops).ID)
	assert.Equal(t, "new", pickOperation(ops[:1]).ID)
	assert.Equal(t, "old", pickOperation([]db.IntegrationOperation{{ID: "old", Status: "published"}, {ID: "older", Status: "failed"}}).ID)

	b := progressBuilder{integration: []db.StepAttempt{
		{ID: 1, OperationID: "new", StepID: "prepare", WorkItemID: "w1", EndedAt: ptrTime(time.Now())},
		{ID: 2, OperationID: "new", StepID: "check", WorkItemID: "w2", EndedAt: ptrTime(time.Now())},
		{ID: 3, OperationID: "live", StepID: "prepare", WorkItemID: "w3"},
	}}
	execution := &contracts.ExecutionView{Attempts: []contracts.AttemptView{{WorkItemID: "w2", Operation: "new", Status: "failed"}}}
	failed := b.operation(execution, ops[0])
	assert.Equal(t, "failed", failed.Status)
	assert.Equal(t, []string{"prepare", "check"}, []string{failed.Steps[0].ID, failed.Steps[1].ID})
	cur := integrationCurrent(failed)
	require.NotNil(t, cur)
	assert.Equal(t, contracts.ProgressCurrent{Stage: "integration", StepID: "check", AttemptID: 2, Attention: "failed"}, *cur)

	live := b.operation(execution, ops[1])
	cur = integrationCurrent(live)
	require.NotNil(t, cur)
	assert.Equal(t, contracts.ProgressCurrent{Stage: "integration", StepID: "prepare", AttemptID: 3, Attention: "none"}, *cur)

	done := b.operation(execution, db.IntegrationOperation{ID: "none", Status: "published"})
	assert.Nil(t, integrationCurrent(done))
}

// A future task shows as skipped the steps whose predicate is already false
// with what is known (complexity of the unit, risk of the task), the steps
// after a skipped one included; one that needs execution facts stays pending.
func TestProgressPreviewSkipsStepsWithAFalsePredicate(t *testing.T) {
	def, err := workflowdef.Parse([]byte(`{"schema_version": 3, "policy": "development",
	  "checks": {"unit-tests": {"type": "unit", "scope": "unit", "required": true}},
	  "unit": [{"id": "implement", "kind": "agent", "prompt": "implementer@1", "session": "unit"},
	           {"id": "unit_tests", "kind": "tool", "tool": "unit-tests", "after": ["implement"], "check": "unit-tests"},
	           {"id": "deep_review", "kind": "agent", "prompt": "implementer@1", "after": ["unit_tests"], "when": "complexity:high"},
	           {"id": "audit", "kind": "agent", "prompt": "implementer@1", "after": ["deep_review"]},
	           {"id": "risky", "kind": "agent", "prompt": "implementer@1", "after": ["unit_tests"], "when": "risk:high"},
	           {"id": "tested", "kind": "agent", "prompt": "implementer@1", "after": ["unit_tests"], "when": "required_tests_green"}],
	  "final": [{"id": "integrate", "kind": "integrate"}],
	  "tools": {"unit-tests": {"command": "go test", "evaluator": "go-test-json"}}}`))
	require.NoError(t, err)
	b := progressBuilder{def: &def, risk: "low"}
	statuses := func(complexity string, b progressBuilder) map[string]string {
		v := b.execution(nil, 0, progressTask{id: "x", status: contracts.TaskPending, complexity: complexity})
		return stepStatuses(v.Steps)
	}
	assert.Equal(t, map[string]string{"implement": "pending", "unit_tests": "pending", "deep_review": "skipped", "audit": "pending", "risky": "skipped", "tested": "pending"}, statuses("low", b))
	got := statuses("high", b)
	assert.Equal(t, "pending", got["deep_review"])
	assert.Equal(t, "skipped", got["risky"])
	b.risk = ""
	assert.Equal(t, "pending", statuses("high", b)["risky"], "unknown risk is not evaluable")
}

// The budget, selection and legacy mark of the unit reach the task of the view.
func TestProgressExecutionCarriesBudgetAndSelection(t *testing.T) {
	b := progressBuilder{def: progressDef(t), withLines: map[int64]bool{}}
	budget := &contracts.TaskBudgetView{}
	sel := &contracts.SelectionSnapshot{BudgetEnforce: true}
	v := b.execution(nil, 0, progressTask{id: "a", status: contracts.TaskPending, budget: budget, selection: sel, legacy: true})
	assert.Same(t, budget, v.Budget)
	assert.Same(t, sel, v.Selection)
	assert.True(t, v.Legacy)
}

// The Tasks split into Subtasks are listed once, in the order of their first
// Subtask, with the status of their branch once the execution knows them and
// the one of their Subtasks before.
func TestProgressParents(t *testing.T) {
	tasks := []progressTask{{id: "a"}, {id: "b1", parentID: "b", parentTitle: "Task B"}, {id: "b2", parentID: "b", parentTitle: "Task B"}, {id: "c1", parentID: "c"}}
	leaves := []contracts.ProgressExecutionView{{Status: contracts.TaskDone}, {Status: contracts.TaskDone}, {Status: contracts.TaskPending}, {Status: contracts.TaskPending}}
	got := progressParents(nil, tasks, leaves)
	assert.Equal(t, []contracts.ProgressParentView{
		{ID: "b", Title: "Task B", Status: contracts.ParentTaskOpen},
		{ID: "c", Title: "c", Status: contracts.ParentTaskPending},
	}, got)

	execution := &contracts.ExecutionView{ParentTasks: []contracts.ExecutionParentTask{{ID: "b", Status: contracts.ParentTaskMerging, Branch: "forge/x-task-b"}}}
	got = progressParents(execution, tasks, leaves)
	assert.Equal(t, contracts.ProgressParentView{ID: "b", Title: "Task B", Status: contracts.ParentTaskMerging, Branch: "forge/x-task-b"}, got[0])
	assert.Empty(t, progressParents(nil, tasks[:1], leaves[:1]))
}

// The planner is told about the completed leaves a redesign keeps: with a
// branch per story only those of Tasks merged; without it, every one done.
func TestCompletedOfFollowsWhatARedesignKeeps(t *testing.T) {
	tasks := []contracts.ExecutionTaskView{
		{ID: "plain", Title: "Plain", Status: contracts.TaskDone, SquashCommit: "s0", Commit: "c0"},
		{ID: "a1", Title: "A1", ParentTaskID: "a", Status: contracts.TaskDone, SquashCommit: "s1", Commit: "c1"},
		{ID: "a2", Title: "A2", ParentTaskID: "a", Status: contracts.TaskDone, SquashCommit: "s2", Commit: "c2"},
	}
	ids := func(c []completedTask) []string {
		var out []string
		for _, u := range c {
			out = append(out, u.ID)
		}
		return out
	}
	old := contracts.ExecutionView{Tasks: tasks}
	assert.Equal(t, []string{"plain", "a1", "a2"}, ids(completedOf(old)), "without a branch per story the Subtasks are leaves like any other")

	story := contracts.ExecutionView{Lifecycle: contracts.LifecycleStoryBranchV1, Tasks: tasks,
		ParentTasks: []contracts.ExecutionParentTask{{ID: "a", Status: contracts.ParentTaskOpen}}}
	assert.Equal(t, []string{"plain"}, ids(completedOf(story)), "the Task is not merged: its Subtasks are only in its branch")
	story.ParentTasks[0].Status = contracts.ParentTaskMerged
	assert.Equal(t, []string{"plain", "a1", "a2"}, ids(completedOf(story)))
}
