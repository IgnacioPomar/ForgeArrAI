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
func TestProgressOfClosedAndFutureTasks(t *testing.T) {
	b := progressBuilder{def: progressDef(t), withLines: map[int64]bool{}, own: []db.StepAttempt{
		{ID: 1, ExecutionID: "T", TaskID: "a", StepID: "implement"},
		{ID: 2, ExecutionID: "T", TaskID: "b", StepID: "implement"},
		{ID: 3, ExecutionID: "T", TaskID: "b", StepID: "unit_tests"},
	}}
	task := &contracts.TaskView{ID: "T", CurrentUnit: 2, Flow: &contracts.TaskFlowView{Stage: "unit", Steps: []contracts.FlowStepView{
		{ID: "implement", Stage: "unit", Status: "RUNNING"}, {ID: "unit_tests", Stage: "unit", Status: "PENDING"}, {ID: "cleanup", Stage: "unit", Status: "PENDING"},
	}}, Units: []contracts.TaskUnitView{
		{ID: "a", Status: contracts.UnitDone, Steps: []contracts.FlowStepView{
			{ID: "implement", Stage: "unit", Status: "DONE"}, {ID: "unit_tests", Stage: "unit", Status: "SKIPPED"}, {ID: "cleanup", Stage: "unit", Status: "DONE"},
		}},
		{ID: "b", Status: contracts.UnitDone}, // closed before the steps were kept
		{ID: "c", Status: contracts.UnitImplementing},
		{ID: "d", Status: contracts.UnitPending},
	}}

	got := func(i int) map[string]string {
		u := task.Units[i]
		v := b.task(task, i, progressUnit{id: u.ID, status: u.Status})
		return stepStatuses(v.Steps)
	}
	assert.Equal(t, map[string]string{"implement": "done", "unit_tests": "skipped", "cleanup": "done"}, got(0))
	assert.Equal(t, map[string]string{"implement": "done", "unit_tests": "done", "cleanup": "skipped"}, got(1))
	assert.Equal(t, map[string]string{"implement": "running", "unit_tests": "pending", "cleanup": "pending"}, got(2))
	assert.Equal(t, map[string]string{"implement": "pending", "unit_tests": "pending", "cleanup": "pending"}, got(3))
	assert.True(t, b.task(task, 2, progressUnit{id: "c", status: contracts.UnitImplementing}).Current)
	assert.False(t, b.task(task, 0, progressUnit{id: "a", status: contracts.UnitDone}).Current)
	assert.Len(t, b.task(task, 0, progressUnit{id: "a", status: contracts.UnitDone}).Steps[0].Attempts, 1)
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
func TestProgressSkippedStepAndFailedTaskFallback(t *testing.T) {
	b := progressBuilder{def: progressDef(t), withLines: map[int64]bool{}, own: []db.StepAttempt{{ID: 1, TaskID: "a", StepID: "implement"}}}
	task := &contracts.TaskView{CurrentUnit: 0, Flow: &contracts.TaskFlowView{Stage: "unit", Steps: []contracts.FlowStepView{
		{ID: "implement", Stage: "unit", Status: "DONE"}, {ID: "unit_tests", Stage: "unit", Status: "SKIPPED"}, {ID: "cleanup", Stage: "unit", Status: "RUNNING"},
	}}, Units: []contracts.TaskUnitView{{ID: "a", Status: contracts.UnitImplementing}, {ID: "z", Status: contracts.UnitFailed}}}
	v := b.task(task, 0, progressUnit{id: "a", status: contracts.UnitImplementing})
	assert.Equal(t, map[string]string{"implement": "done", "unit_tests": "skipped", "cleanup": "running"}, stepStatuses(v.Steps))

	b.own = []db.StepAttempt{{ID: 2, TaskID: "z", StepID: "implement"}}
	v = b.task(task, 1, progressUnit{id: "z", status: contracts.UnitFailed})
	assert.Equal(t, map[string]string{"implement": "done", "unit_tests": "pending", "cleanup": "pending"}, stepStatuses(v.Steps))
	assert.False(t, v.Current)
}

// A pause in the final stage makes that step wait and the current point
// paused in the final stage.
func TestProgressPauseInTheFinalStage(t *testing.T) {
	b := progressBuilder{def: progressDef(t), withLines: map[int64]bool{}, own: []db.StepAttempt{{ID: 7, TaskID: "", StepID: "integrate"}}}
	task := &contracts.TaskView{Status: contracts.TaskWaitingHuman, CurrentUnit: 0,
		Pause: &contracts.TaskPause{Stage: "final", StepID: "integrate"},
		Flow: &contracts.TaskFlowView{Stage: "final", Steps: []contracts.FlowStepView{
			{ID: "implement", Stage: "unit", Status: "DONE"}, {ID: "integrate", Stage: "final", Status: "RUNNING"},
		}}, Units: []contracts.TaskUnitView{{ID: "a", Status: contracts.UnitDone}}}
	final := b.final(task)
	require.NotNil(t, final)
	assert.Equal(t, "waiting", final.Steps[0].Status)
	assert.Equal(t, "waiting", final.Status)
	tasks := []contracts.ProgressTaskView{b.task(task, 0, progressUnit{id: "a", status: contracts.UnitDone})}
	assert.False(t, tasks[0].Current)
	cur := b.current(task, tasks, final)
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
	task := &contracts.TaskView{Executions: []contracts.ExecutionView{{WorkItemID: "w2", Operation: "new", Status: "failed"}}}
	failed := b.operation(task, ops[0])
	assert.Equal(t, "failed", failed.Status)
	assert.Equal(t, []string{"prepare", "check"}, []string{failed.Steps[0].ID, failed.Steps[1].ID})
	cur := integrationCurrent(failed)
	require.NotNil(t, cur)
	assert.Equal(t, contracts.ProgressCurrent{Stage: "integration", StepID: "check", AttemptID: 2, Attention: "failed"}, *cur)

	live := b.operation(task, ops[1])
	cur = integrationCurrent(live)
	require.NotNil(t, cur)
	assert.Equal(t, contracts.ProgressCurrent{Stage: "integration", StepID: "prepare", AttemptID: 3, Attention: "none"}, *cur)

	done := b.operation(task, db.IntegrationOperation{ID: "none", Status: "published"})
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
		v := b.task(nil, 0, progressUnit{id: "x", status: contracts.UnitPending, complexity: complexity})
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
func TestProgressTaskCarriesBudgetAndSelection(t *testing.T) {
	b := progressBuilder{def: progressDef(t), withLines: map[int64]bool{}}
	budget := &contracts.UnitBudgetView{}
	sel := &contracts.SelectionSnapshot{BudgetEnforce: true}
	v := b.task(nil, 0, progressUnit{id: "a", status: contracts.UnitPending, budget: budget, selection: sel, legacy: true})
	assert.Same(t, budget, v.Budget)
	assert.Same(t, sel, v.Selection)
	assert.True(t, v.Legacy)
}
