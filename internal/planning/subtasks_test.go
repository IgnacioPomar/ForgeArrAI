package planning_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/planning"
	"dor/pkg/contracts"
)

// task with subtasks: the leaves are scored, the task is not.
func withSubtasks(id string, subtasks ...contracts.PlanTask) contracts.PlanTask {
	return contracts.PlanTask{ID: id, Title: "Task " + id, Goal: "goal " + id, ScopeMarkdown: "scope " + id, Subtasks: subtasks}
}

// A task split into subtasks keeps the tree in the plan; the policy assesses
// the leaves (a task without subtasks, or each subtask), each selection row
// is keyed by the id of its leaf and names its parent; the task carries no
// assessment, selection, model or effort.
func TestPlanWithSubtasksIsAssessedByLeaf(t *testing.T) {
	e := setup(t)
	story := e.planWithTasks([]contracts.PlanTask{
		withSubtasks("api",
			planning.ScoredTask("api_store", 1, 1, 1, 1, "R2"),
			planning.ScoredTask("api_http", 0, 0, 0, 0, "R0"),
		),
		planning.ScoredTask("docs", 0, 1, 0, 1, "R0"),
	})
	plan := story.Plans[0]
	require.Len(t, plan.Tasks, 2)
	parent := plan.Tasks[0]
	assert.Equal(t, "api", parent.ID)
	assert.Nil(t, parent.Assessment)
	assert.Empty(t, parent.Model)
	assert.Empty(t, parent.Complexity)
	require.Len(t, parent.Subtasks, 2)
	assert.Equal(t, "claude-sonnet-5-5", parent.Subtasks[0].Model, "the leaf mirrors its selection")
	assert.Equal(t, "claude-haiku-5-5", parent.Subtasks[1].Model)
	assert.Equal(t, "medium", parent.Subtasks[0].Complexity)
	assert.Equal(t, "claude-haiku-5-5", plan.Tasks[1].Model)
	assert.Empty(t, plan.Tasks[1].Subtasks)

	sels := e.selections(story.ID, 1)
	require.Len(t, sels, 3, "one selection per leaf, none for the task that has subtasks")
	var got [][]string
	for i, s := range sels {
		assert.Equal(t, i, s.Position)
		assert.Equal(t, contracts.SelectionReady, s.Selection.Status)
		got = append(got, []string{s.TaskID, s.ParentTaskID})
	}
	assert.Equal(t, [][]string{{"api_store", "api"}, {"api_http", "api"}, {"docs", ""}}, got)
	assert.Empty(t, story.Reviews, "no findings of the policy")

	// A correction of the scores of a subtask is mirrored in the tree.
	_, err := e.svc.EditTaskScores(e.ctx, story.ID, 1, "api_http", contracts.EditTaskScoresRequest{
		Scores: []contracts.ScoreChange{{Factor: "uncertainty", Points: 2}, {Factor: "coupling", Points: 2}, {Factor: "coordination", Points: 2}}, Reason: "bigger", Author: "ana",
	})
	require.NoError(t, err)
	tree := e.get(story.ID).Plans[0].Tasks[0].Subtasks
	assert.Equal(t, "claude-sonnet-5-5", tree[1].Model)
	assert.Equal(t, "claude-sonnet-5-5", tree[0].Model, "the other subtask is untouched")
	require.NoError(t, e.svc.Approve(e.ctx, story.ID, 1))
}

// A subtask without an assessment is unscored and goes back to the planner,
// like a task without one.
func TestSubtaskWithoutAssessmentIsFlagged(t *testing.T) {
	e := setup(t)
	story := e.planWithTasks([]contracts.PlanTask{
		withSubtasks("api", planning.ScoredTask("ok", 0, 0, 0, 0, "R0"), contracts.PlanTask{ID: "bare", Title: "Bare", Goal: "g"}),
	})
	sels := e.selections(story.ID, 1)
	require.Len(t, sels, 2)
	assert.Equal(t, contracts.SelectionReady, sels[0].Selection.Status)
	assert.Equal(t, contracts.SelectionUnscored, sels[1].Selection.Status)
	assert.Equal(t, "api", sels[1].ParentTaskID)
	require.Len(t, story.Reviews, 1)
	assert.Equal(t, "policy", story.Reviews[0].Source)
	assert.ErrorIs(t, e.svc.Approve(e.ctx, story.ID, 1), planning.ErrConflict)
}

// Ids are unique across tasks and subtasks, an assessment on a task that has
// subtasks is dropped, and the subtasks of a subtask are dropped (the planner
// is told there is one level only; this is not a reason to fail the round).
func TestSubtaskIDsAreUniqueInThePlan(t *testing.T) {
	e := setup(t)
	nested := planning.ScoredTask("same", 0, 0, 0, 0, "R0")
	nested.Subtasks = []contracts.PlanTask{planning.ScoredTask("deep", 0, 0, 0, 0, "R0")}
	parent := withSubtasks("same", planning.ScoredTask("same", 0, 0, 0, 0, "R0"), nested)
	parent.Assessment = planning.ScoredTask("x", 0, 0, 0, 0, "R0").Assessment
	parent.Model = "claude-opus-5-5"
	story := e.planWithTasks([]contracts.PlanTask{parent})
	tasks := story.Plans[0].Tasks
	require.Len(t, tasks, 1)
	assert.Equal(t, "same", tasks[0].ID)
	assert.Nil(t, tasks[0].Assessment)
	assert.Empty(t, tasks[0].Model)
	require.Len(t, tasks[0].Subtasks, 2)
	assert.Equal(t, "same_2", tasks[0].Subtasks[0].ID)
	assert.Equal(t, "same_3", tasks[0].Subtasks[1].ID)
	assert.Empty(t, tasks[0].Subtasks[1].Subtasks)
	assert.Len(t, e.selections(story.ID, 1), 2)
}

// The execution runs the leaves of the approved plan, in order, each with
// the model its selection assigned.
func TestExecutionRunsTheLeaves(t *testing.T) {
	e := setupImpl(t)
	story := e.planWithTasks([]contracts.PlanTask{
		withSubtasks("api", planning.ScoredTask("api_store", 0, 0, 0, 0, "R2"), planning.ScoredTask("api_http", 0, 0, 0, 0, "R0")),
		planning.ScoredTask("docs", 0, 1, 0, 1, "R0"),
	})
	require.NoError(t, e.svc.Approve(e.ctx, story.ID, 1))
	execution := e.execute(story.ID)
	require.Len(t, execution.Tasks, 3)
	var ids, models []string
	for _, task := range execution.Tasks {
		ids, models = append(ids, task.ID), append(models, task.Model)
	}
	assert.Equal(t, []string{"api_store", "api_http", "docs"}, ids)
	assert.Equal(t, []string{"claude-haiku-5-5", "claude-haiku-5-5", "claude-haiku-5-5"}, models)
}

// The old key "units" of a planner that predates the tasks reads as tasks
// without subtasks.
func TestPlanOutputWithUnitsReadsAsTasks(t *testing.T) {
	var r contracts.PlanResult
	require.NoError(t, json.Unmarshal([]byte(`{"status":"plan_ready","summary":"s","plan_markdown":"p","units":[{"id":"a","title":"A","goal":"g","scope_md":"s"}]}`), &r))
	require.Len(t, r.Tasks, 1)
	assert.Empty(t, r.Tasks[0].Subtasks)
}

// A plan version without the policy version that has subtasks (not written
// today, but readable) is shown by leaf, and scoring one of its subtasks
// materializes the selections without flattening the tree in the plan.
func TestLegacyPlanWithSubtasksKeepsTheTree(t *testing.T) {
	e := setup(t)
	story := e.planWithTasks(planning.ScoredTasks("seed"))
	e.legacyPlan(story.ID, []contracts.PlanTask{
		withSubtasks("api", contracts.PlanTask{ID: "api_store", Title: "Store"}, contracts.PlanTask{ID: "api_http", Title: "HTTP"}),
		{ID: "docs", Title: "Docs"},
	})
	e.publishLegacyMode(contracts.LegacyRunAsPlanned)

	resp, err := e.svc.LatestTaskSelections(e.ctx, story.ID)
	require.NoError(t, err)
	var got [][]string
	for _, u := range resp.Tasks {
		got = append(got, []string{u.TaskID, u.ParentTaskID})
	}
	assert.Equal(t, [][]string{{"api_store", "api"}, {"api_http", "api"}, {"docs", ""}}, got, "the leaves, not the task that has subtasks")

	_, err = e.svc.EditTaskScores(e.ctx, story.ID, 1, "api_http", contracts.EditTaskScoresRequest{
		Scores: []contracts.ScoreChange{
			{Factor: contracts.FactorUncertainty, Points: 0}, {Factor: contracts.FactorCoupling, Points: 0},
			{Factor: contracts.FactorCoordination, Points: 0}, {Factor: contracts.FactorVerification, Points: 0},
		},
		Risk: &contracts.TaskRisk{Level: "R0", Reason: "local"}, Reason: "r", Author: "ana",
	})
	require.NoError(t, err)

	tree := e.get(story.ID).Plans[0].Tasks
	require.Len(t, tree, 2)
	assert.Equal(t, "api", tree[0].ID)
	require.Len(t, tree[0].Subtasks, 2, "the subtasks are still under their task")
	assert.Equal(t, "api_http", tree[0].Subtasks[1].ID)
	sels := e.selections(story.ID, 1)
	require.Len(t, sels, 3, "no selection for the task that has subtasks")
	assert.Equal(t, "api", sels[0].ParentTaskID)
	assert.Equal(t, "api", sels[1].ParentTaskID)
	assert.Equal(t, "", sels[2].ParentTaskID)
}
