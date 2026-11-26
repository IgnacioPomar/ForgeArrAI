package circuit_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/internal/work"
	"dor/pkg/contracts"
)

const replanFlow = `{
  "schema_version": 3,
  "policy": "development",
  "checks": {
    "unit-tests": {"type": "unit", "scope": "unit", "required": true},
    "review": {"type": "review", "scope": "unit", "required": true}
  },
  "unit": [
    {"id": "implement", "kind": "agent", "prompt": "implementer@1", "session": "unit"},
    {"id": "unit_tests", "kind": "tool", "tool": "unit-tests", "after": ["implement"], "check": "unit-tests",
     "on_fail": {"feedback_to": "implement", "max_attempts": 2}},
    {"id": "review", "kind": "agent", "prompt": "adversary@1", "output": "findings", "after": ["unit_tests"], "check": "review"}
  ],
  "final": [{"id": "integrate", "kind": "integrate"}],
  "tools": {"unit-tests": {"command": "go test -json ./...", "evaluator": "go-test-json"}}
}`

func replanExecution() contracts.CreateExecutionRequest {
	req := flowExecution(replanFlow)
	req.StorySummary = "Sum story\n\nAdd Sum."
	req.Tasks = append(req.Tasks, contracts.ExecutionTask{ID: "docs", Title: "Document it", Spec: "scope docs"})
	return req
}

// reviewed approves the commit under review without findings.
func reviewed(commit string) func(contracts.RunnerAction) any {
	return func(a contracts.RunnerAction) any { return delivered(commit, a.Agent.SessionID) }
}

// redesignAtUnit2 runs unit 1 to green (commit c1 on base0) and has unit 2
// request a redesign after a commit of its own (c2wip).
func redesignAtUnit2(t *testing.T, c *circuit.Circuit, q *work.Queue) contracts.ExecutionView {
	t.Helper()
	ctx := context.Background()
	execution, err := c.Create(ctx, replanExecution())
	require.NoError(t, err)
	step(t, c, q, "implement", func(a contracts.RunnerAction) any {
		out := delivered("c1", a.Agent.SessionID)
		out.TaskBase = "base0"
		return out
	})
	step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return passed("c1") })
	step(t, c, q, "review", reviewed("c1"))
	step(t, c, q, "implement", func(a contracts.RunnerAction) any { return redesigns("c2wip", a.Agent.SessionID) })
	got, err := c.Get(ctx, execution.ID)
	require.NoError(t, err)
	require.Equal(t, contracts.ExecutionWaitingHuman, got.Status)
	require.Equal(t, 1, got.CurrentTask)
	return got
}

// Accepting a redesign with continue leaves the task waiting for the new
// plan, queuing nothing. The approved plan keeps the completed unit and its
// commit and replaces the rest from the unit that asked: the first new unit
// starts in a new session on the last green commit, to which the worktree
// goes back.
func TestRedesignContinueKeepsTheCompletedTasks(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	execution := redesignAtUnit2(t, c, q)
	oldSession := execution.Tasks[1].SessionID

	view, err := c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: " Continue ", Note: "go with the queue"})
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionAwaitingPlan, view.Status)
	assert.Equal(t, contracts.DecisionContinue, view.RedesignMode)
	assert.Equal(t, "unit 2/3 (Add the CLI): redesign accepted (continue): waiting for the new plan", view.BlockedReason)
	assert.Nil(t, view.Pause)
	require.Len(t, view.PauseHistory, 1)
	assert.Equal(t, contracts.DecisionContinue, view.PauseHistory[0].Response.Decision)
	_, err = q.Claim(ctx, "r1")
	assert.ErrorIs(t, err, work.ErrNoWork, "a task waiting for its plan queues nothing")

	// While it waits, the choice can change; answers cannot be given.
	_, err = c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Answers: []string{"x"}})
	assert.ErrorIs(t, err, circuit.ErrInvalid)
	_, err = c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionReject})
	assert.ErrorIs(t, err, circuit.ErrInvalid)
	view, err = c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionRestart})
	require.NoError(t, err)
	assert.Equal(t, contracts.DecisionRestart, view.RedesignMode)
	_, err = c.Replan(ctx, execution.ID, "new plan", nil)
	assert.ErrorIs(t, err, circuit.ErrConflict, "a restart does not continue the task")
	_, err = c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionContinue})
	require.NoError(t, err)
	_, err = c.Replan(ctx, execution.ID, " ", nil)
	assert.ErrorIs(t, err, circuit.ErrInvalid)

	view, err = c.Replan(ctx, execution.ID, "the new plan", []contracts.ExecutionTask{
		{ID: "sub", Title: "Add Sub", Spec: "scope  sub"}, // the completed unit, unchanged
		{ID: "queue", Title: "Add a queue", Spec: "scope queue"},
		{ID: "cli", Title: "Add the CLI on the queue", Spec: "scope cli 2"},
	})
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionImplementing, view.Status)
	assert.Empty(t, view.BlockedReason)
	assert.Equal(t, 1, view.CurrentTask)
	require.Len(t, view.Tasks, 3)
	assert.Equal(t, []string{"sub", "queue", "cli"}, []string{view.Tasks[0].ID, view.Tasks[1].ID, view.Tasks[2].ID})
	assert.Equal(t, contracts.TaskDone, view.Tasks[0].Status)
	assert.Equal(t, "c1", view.Tasks[0].Commit, "the completed unit keeps its commit")
	assert.Equal(t, contracts.TaskImplementing, view.Tasks[1].Status)
	assert.Equal(t, "c1", view.Tasks[1].BaseCommit)
	assert.Equal(t, contracts.TaskPending, view.Tasks[2].Status)
	assert.Equal(t, "c1", view.LastCommit)
	assert.Equal(t, []contracts.ExecutionReplan{{FromTask: "cli", Kept: 1, Tasks: 2, BaseCommit: "c1", At: t0}}, view.Replans)
	assert.Equal(t, "RUNNING", flowStatus(t, view)["implement"])
	assert.Equal(t, "PENDING", flowStatus(t, view)["unit_tests"])

	_, err = q.ClaimFor(ctx, "r2", caps("opus"))
	assert.ErrorIs(t, err, work.ErrNoWork, "the worktree lives on the runner that owns the task")
	lease, action := claimFor(t, q, "r1", caps("opus"))
	assert.Equal(t, "implement", action.StepID)
	assert.Equal(t, "c1", lease.InputGitCommit)
	require.NotNil(t, action.Agent.Task)
	assert.Equal(t, contracts.AgentTask{ID: "queue", Title: "Add a queue", Index: 2, Total: 3, Spec: "scope queue"}, *action.Agent.Task)
	assert.False(t, action.Agent.Resume)
	assert.NotEqual(t, oldSession, action.Agent.SessionID, "a new session")
	assert.Equal(t, "c1", action.Agent.TaskBase)
	assert.Equal(t, "c1", action.Agent.ResetTo, "the worktree goes back to the last green commit")
	assert.Equal(t, "Sum story\n\nAdd Sum.", action.Agent.Spec, "the story, not the plan")
	require.Len(t, action.Agent.PreviousTasks, 1)
	assert.Equal(t, "sub", action.Agent.PreviousTasks[0].ID)
	assert.Contains(t, action.Agent.Prompt, "Unit 2/3 Add a queue: scope queue")
	complete(t, c, q, lease, delivered("c2", action.Agent.SessionID))

	step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return passed("c2") })
	step(t, c, q, "review", reviewed("c2"))
	action = step(t, c, q, "implement", func(a contracts.RunnerAction) any { return delivered("c3", a.Agent.SessionID) })
	assert.Equal(t, "cli", action.Agent.Task.ID)
	assert.Equal(t, "c2", action.Agent.TaskBase)
	assert.Empty(t, action.Agent.ResetTo, "only the first replanned unit goes back")
	step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return passed("c3") })
	step(t, c, q, "review", reviewed("c3"))
	step(t, c, q, "integrate", func(contracts.RunnerAction) any {
		return contracts.IntegrateOutput{Outcome: "integrated", Mode: "fast-forward", Branch: "main", Commit: "c3"}
	})
	view, _ = c.Get(ctx, execution.ID)
	assert.Equal(t, contracts.ExecutionTestsGreen, view.Status)
	assert.Equal(t, contracts.DecisionContinue, view.RedesignMode)
}

// A new plan that changes or drops completed units continues anyway: their
// commits are kept, and the replan warns about them. A plan without units
// continues with one unit for the rest of it.
func TestRedesignContinueWarnsAboutChangedCompletedTasks(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	execution := redesignAtUnit2(t, c, q)
	_, err := c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionContinue})
	require.NoError(t, err)
	view, err := c.Replan(ctx, execution.ID, "the new plan", []contracts.ExecutionTask{
		{ID: "sub", Title: "Add Sub and Mul", Spec: "scope sub"},
		{ID: "docs", Title: "Document it", Spec: "scope docs"},
	})
	require.NoError(t, err)
	require.Len(t, view.Replans, 1)
	assert.Equal(t, []string{"unit 1 (sub) is completed and the new plan changes it: its commit is kept as it is"}, view.Replans[0].Warnings)
	assert.Equal(t, []string{"sub", "docs"}, []string{view.Tasks[0].ID, view.Tasks[1].ID})
	assert.Equal(t, "Add Sub", view.Tasks[0].Title, "the completed unit stays as it was implemented")

	c2, q2 := setup(t)
	execution = redesignAtUnit2(t, c2, q2)
	_, err = c2.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionContinue})
	require.NoError(t, err)
	view, err = c2.Replan(ctx, execution.ID, "the new plan", nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"unit 1 (sub) is completed and the new plan drops it: its commit is kept"}, view.Replans[0].Warnings)
	require.Len(t, view.Tasks, 2)
	assert.Equal(t, "Rest of the plan", view.Tasks[1].Title)
	_, action := claimFor(t, q2, "r1", caps("opus"))
	assert.Equal(t, "c1", action.Agent.ResetTo)
}

// Accepting a redesign with restart leaves the task waiting for the new
// plan; once approved, planning supersedes it with a new task.
func TestRedesignRestartSupersedesTheExecution(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	execution := redesignAtUnit2(t, c, q)
	view, err := c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionRestart})
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionAwaitingPlan, view.Status)
	assert.Equal(t, contracts.DecisionRestart, view.RedesignMode)

	_, err = c.Supersede(ctx, "T-missing", "T-new")
	assert.ErrorIs(t, err, circuit.ErrNotFound)
	view, err = c.Supersede(ctx, execution.ID, "T-new")
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionSuperseded, view.Status)
	assert.Equal(t, "T-new", view.SupersededBy)
	_, err = c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionStop})
	assert.ErrorIs(t, err, circuit.ErrConflict)
	_, err = c.Supersede(ctx, execution.ID, "T-other")
	assert.ErrorIs(t, err, circuit.ErrConflict)
	_, err = q.Claim(ctx, "r1")
	assert.ErrorIs(t, err, work.ErrNoWork)
}

// Continue needs units to keep and a commit to start from; stop ends a
// task that waits for its plan. The choice survives a restart.
func TestRedesignContinueLimitsStopAndRestore(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	plain, err := c.Create(ctx, devExecution(1))
	require.NoError(t, err)
	lease, action := claim(t, q, "r1")
	complete(t, c, q, lease, redesigns("base", action.Agent.SessionID))
	_, err = c.Respond(ctx, plain.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionContinue})
	assert.ErrorIs(t, err, circuit.ErrInvalid, "a task without units has nothing to keep")
	got, _ := c.Get(ctx, plain.ID)
	assert.Equal(t, contracts.ExecutionWaitingHuman, got.Status, "a refused decision changes nothing")
	_, err = c.Respond(ctx, plain.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionRestart})
	require.NoError(t, err)

	store := circuit.NewMemStore()
	c2, q2 := setup(t)
	require.NoError(t, c2.Restore(ctx, store))
	execution := redesignAtUnit2(t, c2, q2)
	_, err = c2.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionContinue})
	require.NoError(t, err)
	restarted := circuit.New(q2, func() time.Time { return t0 })
	require.NoError(t, restarted.Restore(ctx, store))
	got, _ = restarted.Get(ctx, execution.ID)
	assert.Equal(t, contracts.ExecutionAwaitingPlan, got.Status)
	assert.Equal(t, contracts.DecisionContinue, got.RedesignMode)

	got, err = restarted.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: "stop", Note: "not worth it"})
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionBlockedHumanStep, got.Status)
	assert.Equal(t, "unit 2/3 (Add the CLI): stopped by a person while waiting for the new plan: not worth it", got.BlockedReason)
	assert.Equal(t, contracts.TaskFailed, got.Tasks[1].Status)
}

// With a branch per idea the replanned units start from the published tip
// of the idea, where the units kept were published, on a branch of their
// own, not from the commits of those units.
func TestRedesignContinueOfAnStoryStartsFromThePublishedTip(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	req := replanExecution()
	req.Integrate = false
	req.Lifecycle, req.StoryBranchID, req.Branch = contracts.LifecycleStoryBranchV1, "IB-1", "forge/the_idea"
	execution, err := c.Create(ctx, req)
	require.NoError(t, err)
	step(t, c, q, "implement", func(a contracts.RunnerAction) any {
		out := delivered("c1", a.Agent.SessionID)
		out.TaskBase = "b4se"
		out.StoryBranch = &contracts.StoryBranchCreated{Name: "forge/the_idea", Target: "main", BaseSHA: "b4se"}
		out.TaskBranch = &contracts.TaskBranchCreated{Name: "agent_1", BaseSHA: "b4se"}
		return out
	})
	step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return passedTree("c1", "t1") })
	step(t, c, q, "review", reviewed("c1"))
	step(t, c, q, circuit.StepPublish, func(contracts.RunnerAction) any {
		return contracts.PublishTaskOutput{Outcome: contracts.OutcomePrepared, Candidate: "s1", CandidateTree: "t1", StoryTip: "b4se"}
	})
	step(t, c, q, circuit.StepPublish, func(contracts.RunnerAction) any {
		return contracts.PublishTaskOutput{Outcome: contracts.OutcomePublished, Candidate: "s1", CandidateTree: "t1", StoryTip: "s1"}
	})
	step(t, c, q, "implement", func(a contracts.RunnerAction) any {
		out := redesigns("c2wip", a.Agent.SessionID)
		out.TaskBranch = &contracts.TaskBranchCreated{Name: "agent_2", BaseSHA: "s1"}
		return out
	})
	_, err = c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionContinue})
	require.NoError(t, err)
	view, err := c.Replan(ctx, execution.ID, "the new plan", []contracts.ExecutionTask{
		{ID: "sub", Title: "Add Sub", Spec: "scope  sub"},
		{ID: "queue", Title: "Add a queue", Spec: "scope queue"},
	})
	require.NoError(t, err)
	assert.Equal(t, "s1", view.Tasks[1].BaseCommit, "where the kept unit was published")
	assert.Empty(t, view.Tasks[1].TaskBranch, "the new unit gets a branch of its own")
	assert.Equal(t, "agent_1", view.Tasks[0].TaskBranch)
	assert.Equal(t, "s1", view.Tasks[0].SquashCommit)

	_, action := claimFor(t, q, "r1", caps("opus"))
	assert.Equal(t, &contracts.WorkspaceTask{Index: 2, ID: "queue", Base: "s1"}, action.Workspace.Task)
	assert.Equal(t, "s1", action.Agent.TaskBase)
	assert.Equal(t, "s1", action.Agent.ResetTo)
}

// With a branch per idea a completed unit is published in the branch of the
// idea and stays there: a continued redesign keeps it even when the
// configuration of its checks changed since, and says so, instead of
// starting the units over a tip that already holds it.
func TestRedesignContinueOfAnStoryKeepsEveryPublishedTask(t *testing.T) {
	ctx := context.Background()
	c, q := setup(t)
	store := circuit.NewMemStore()
	require.NoError(t, c.Restore(ctx, store))
	req := replanExecution()
	req.Integrate = false
	req.Lifecycle, req.StoryBranchID, req.Branch = contracts.LifecycleStoryBranchV1, "IB-1", "forge/the_idea"
	execution, err := c.Create(ctx, req)
	require.NoError(t, err)
	step(t, c, q, "implement", func(a contracts.RunnerAction) any {
		out := delivered("c1", a.Agent.SessionID)
		out.TaskBase = "b4se"
		out.StoryBranch = &contracts.StoryBranchCreated{Name: "forge/the_idea", Target: "main", BaseSHA: "b4se"}
		out.TaskBranch = &contracts.TaskBranchCreated{Name: "agent_1", BaseSHA: "b4se"}
		return out
	})
	step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return passedTree("c1", "t1") })
	step(t, c, q, "review", reviewed("c1"))
	step(t, c, q, circuit.StepPublish, func(contracts.RunnerAction) any {
		return contracts.PublishTaskOutput{Outcome: contracts.OutcomePrepared, Candidate: "s1", CandidateTree: "t1", StoryTip: "b4se"}
	})
	step(t, c, q, circuit.StepPublish, func(contracts.RunnerAction) any {
		return contracts.PublishTaskOutput{Outcome: contracts.OutcomePublished, Candidate: "s1", CandidateTree: "t1", StoryTip: "s1"}
	})
	step(t, c, q, "implement", func(a contracts.RunnerAction) any { return redesigns("c2wip", a.Agent.SessionID) })
	_, err = c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionContinue})
	require.NoError(t, err)
	rewriteView(t, store, execution.ID, func(v *contracts.ExecutionView) {
		for i := range v.Checks {
			if v.Checks[i].Task == "sub" {
				v.Checks[i].ConfigHash = "an older configuration"
			}
		}
	})
	restarted := circuit.New(q, func() time.Time { return t0 })
	require.NoError(t, restarted.Restore(ctx, store))

	view, err := restarted.Replan(ctx, execution.ID, "the new plan", []contracts.ExecutionTask{
		{ID: "sub", Title: "Add Sub", Spec: "scope sub"},
		{ID: "cli", Title: "Add the CLI", Spec: "scope cli"},
	})
	require.NoError(t, err)
	require.Len(t, view.Replans, 1)
	assert.Equal(t, 1, view.Replans[0].Kept, "the squash stays in the branch of the idea")
	assert.Equal(t, "s1", view.Replans[0].BaseCommit)
	require.Len(t, view.Replans[0].Warnings, 1)
	assert.Contains(t, view.Replans[0].Warnings[0], "unit 1 (sub) is published in the branch of the idea")
	assert.Equal(t, contracts.TaskDone, view.Tasks[0].Status)
	assert.Equal(t, "s1", view.Tasks[0].SquashCommit)
	assert.Equal(t, 1, view.CurrentTask)
	assert.Equal(t, "cli", view.Tasks[1].ID)
	assert.Equal(t, "s1", view.Tasks[1].BaseCommit)
}

// A redesign keeps the copy of the completed units' steps and the replaced
// ones start without it; each fills in again as it closes, the last one too
// when the task enters the final stage.
func TestRedesignOverwritesTheStepsOfTheReplannedTasks(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	execution := redesignAtUnit2(t, c, q)
	statuses := func(u contracts.ExecutionTaskView) map[string]string {
		out := map[string]string{}
		for _, s := range u.Steps {
			out[s.ID] = s.Status
		}
		return out
	}
	done := map[string]string{"implement": "DONE", "unit_tests": "DONE", "review": "DONE"}
	assert.Equal(t, done, statuses(execution.Tasks[0]))
	assert.Empty(t, execution.Tasks[1].Steps, "the unit that asked has not closed")

	_, err := c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionContinue})
	require.NoError(t, err)
	view, err := c.Replan(ctx, execution.ID, "the new plan", []contracts.ExecutionTask{
		{ID: "sub", Title: "Add Sub", Spec: "scope  sub"},
		{ID: "queue", Title: "Add a queue", Spec: "scope queue"},
		{ID: "cli", Title: "Add the CLI on the queue", Spec: "scope cli 2"},
	})
	require.NoError(t, err)
	assert.Equal(t, done, statuses(view.Tasks[0]), "the kept unit keeps its copy")
	assert.Empty(t, view.Tasks[1].Steps)
	assert.Empty(t, view.Tasks[2].Steps)

	step(t, c, q, "implement", func(a contracts.RunnerAction) any { return delivered("c2", a.Agent.SessionID) })
	step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return passed("c2") })
	step(t, c, q, "review", reviewed("c2"))
	view, _ = c.Get(ctx, execution.ID)
	assert.Equal(t, done, statuses(view.Tasks[1]))
	assert.Empty(t, view.Tasks[2].Steps)

	step(t, c, q, "implement", func(a contracts.RunnerAction) any { return delivered("c3", a.Agent.SessionID) })
	step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return passed("c3") })
	step(t, c, q, "review", reviewed("c3"))
	view, _ = c.Get(ctx, execution.ID)
	assert.Equal(t, "final", view.Flow.Stage)
	assert.Equal(t, done, statuses(view.Tasks[2]), "the last unit keeps its copy when the final stage starts")
	for _, s := range view.Tasks[2].Steps {
		assert.Equal(t, "task", s.Stage)
	}
}

// A view stored before the copy existed reads without it and is written
// back without the field.
func TestTaskViewWithoutStepsRoundTrips(t *testing.T) {
	var v contracts.ExecutionView
	require.NoError(t, json.Unmarshal([]byte(`{"units":[{"id":"u1","title":"T","status":"done","round":0}]}`), &v))
	require.Len(t, v.Tasks, 1)
	assert.Empty(t, v.Tasks[0].Steps)
	raw, err := json.Marshal(v.Tasks[0])
	require.NoError(t, err)
	assert.NotContains(t, string(raw), `"steps"`)
}
