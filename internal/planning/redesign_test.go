package planning_test

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/planning"
	"dor/internal/store/db"
	"dor/internal/work"
	"dor/pkg/contracts"
)

func planTask(id, title string) contracts.PlanTask {
	// 0 points: the cheapest band of the policy (haiku, low effort).
	u := planning.ScoredTask(id, 0, 0, 0, 0, "R0")
	u.Title = title
	return u
}

// redesign publishes an agent that requests a redesign, and notifies the
// circuit then planning, like the server does.
func (e *implEnv) redesign(lease *work.Lease) {
	e.t.Helper()
	raw, err := json.Marshal(contracts.AgentOutput{
		Outcome: contracts.OutcomeNeedsHuman, Commit: "wip0000000", SessionID: "sess",
		Handoff:    json.RawMessage(`{"summary":"waiting","commit":"wip0000000"}`),
		NeedsHuman: &contracts.NeedsHuman{Redesign: &contracts.RedesignRequest{Reason: "Sub needs a parser", Proposal: "add a parser unit before the CLI"}},
	})
	require.NoError(e.t, err)
	_, err = e.queue.Complete(e.ctx, work.ResultSubmission{
		WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt,
		InputGitCommit: lease.InputGitCommit, IdempotencyKey: fmt.Sprintf("%s:%d", lease.WorkItemID, lease.Attempt), Output: raw,
	})
	require.NoError(e.t, err)
	require.NoError(e.t, e.executions.ResultAccepted(e.ctx, lease.WorkItemID, raw))
	require.NoError(e.t, e.svc.ResultAccepted(e.ctx, lease.WorkItemID, raw))
}

// redesignedStory executes a plan of two units: the first one is delivered,
// the second one requests a redesign, which pauses the idea.
func (e *implEnv) redesignedStory() (contracts.StoryView, contracts.ExecutionView) {
	e.t.Helper()
	story, err := e.svc.CreateStory(e.ctx, contracts.CreateStoryRequest{Title: "Sub y CLI", Body: "Add Sub and a CLI.", MaxRounds: 1})
	require.NoError(e.t, err)
	_, err = e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(e.t, err)
	lease, _ := e.claim(contracts.KindPlan)
	out := planOutput("s1", contracts.PlanReady)
	out.Result.Tasks = []contracts.PlanTask{planTask("sub", "Add Sub"), planTask("cli", "Add the CLI")}
	e.publish(lease, out)
	require.NoError(e.t, e.svc.Approve(e.ctx, story.ID, 1))
	execution := e.execute(story.ID)
	e.deliver(e.claimAgent(), map[string]any{"summary": "Sub added", "commit": "abc123def456"})
	e.redesign(e.claimAgent())
	view := e.get(story.ID)
	require.Equal(e.t, contracts.StoryPaused, view.Status)
	return view, execution
}

// Continue: the idea goes back to the plan loop with a round whose note is
// the proposal and whose prompt lists the completed units; the task waits.
// Approving the new plan continues the same task from the unit that asked,
// with a new implementation run, and the worktree goes back to the commit
// of the completed unit.
func TestRedesignContinueReplansTheSameExecution(t *testing.T) {
	e := setupImpl(t)
	story, execution := e.redesignedStory()
	oldRun := story.LastRunID

	_, err := e.svc.AcceptRedesign(e.ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionReject})
	assert.ErrorIs(t, err, planning.ErrInvalid, "reject goes to the task")
	_, err = e.svc.AcceptRedesign(e.ctx, "T-missing", contracts.ExecutionHumanResponse{Decision: contracts.DecisionContinue})
	assert.ErrorIs(t, err, planning.ErrNotFound)

	got, err := e.svc.AcceptRedesign(e.ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: "Continue", Note: "a small parser"})
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionAwaitingPlan, got.Status)
	assert.Equal(t, contracts.DecisionContinue, got.RedesignMode)
	view := e.get(story.ID)
	assert.Equal(t, contracts.StoryPlanning, view.Status)
	assert.Equal(t, 2, view.MaxRounds, "a redesign gets a round past the limit")
	run := e.run(oldRun)
	assert.Equal(t, contracts.RunCancelled, run.Status)
	assert.Equal(t, "redesign", run.ErrorKind)

	lease, action := e.claim(contracts.KindPlan)
	assert.Contains(t, action.Plan.Prompt, "Reason: Sub needs a parser\nProposal: add a parser unit before the CLI")
	assert.Contains(t, action.Plan.Prompt, "Note of the user: a small parser")
	assert.Contains(t, action.Plan.Prompt, "## Units already implemented")
	assert.Contains(t, action.Plan.Prompt, "1. **Add Sub** (`sub`), commit `abc123def456`")
	out := planOutput("s1", contracts.PlanReady)
	out.Result.Tasks = []contracts.PlanTask{planTask("sub", "Add Sub"), planTask("parser", "Add a parser"), planTask("cli", "Add the CLI")}
	e.publish(lease, out)
	_, err = e.svc.AcceptRedesign(e.ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionContinue})
	require.NoError(t, err, "the choice can be confirmed while the task waits")

	e.now = e.now.Add(time.Second) // the new plan takes a while
	require.NoError(t, e.svc.Approve(e.ctx, story.ID, 2))
	view = e.get(story.ID)
	assert.Equal(t, contracts.StoryImplementing, view.Status)
	assert.Equal(t, execution.ID, view.ExecutionID, "the same task goes on")
	require.NotEqual(t, oldRun, view.LastRunID)
	assert.Equal(t, execution.ID, e.run(view.LastRunID).ExecutionID)
	got, err = e.executions.Get(e.ctx, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionImplementing, got.Status)
	assert.Equal(t, []string{"sub", "parser", "cli"}, []string{got.Tasks[0].ID, got.Tasks[1].ID, got.Tasks[2].ID})
	assert.Equal(t, 1, got.CurrentTask)
	assert.Equal(t, "abc123def456", got.Tasks[0].Commit)
	for _, u := range got.Tasks[1:] {
		require.NotNil(t, u.Selection, "the units of the new plan pin their selection: %s", u.ID)
		assert.Equal(t, contracts.SelectionReady, u.Selection.Status)
		assert.Equal(t, "claude-haiku-5-5", u.Selection.Model)
	}

	lease = e.claimAgent()
	var next contracts.RunnerAction
	require.NoError(t, json.Unmarshal(lease.Payload, &next))
	assert.Equal(t, "parser", next.Agent.Task.ID)
	assert.Equal(t, "abc123def456", next.Agent.ResetTo)
	e.deliver(lease, map[string]any{"summary": "parser", "commit": "abc123def456"})
	e.deliver(e.claimAgent(), map[string]any{"summary": "cli", "commit": "abc123def456"})
	view = e.get(story.ID)
	assert.Equal(t, contracts.StoryDelivered, view.Status)
	assert.Equal(t, contracts.RunSucceeded, e.run(view.LastRunID).Status)
}

// Restart: approving the new plan supersedes the task with a new one on the
// base branch; the choice could change while the plan was being made.
func TestRedesignRestartSupersedesTheExecution(t *testing.T) {
	e := setupImpl(t)
	story, execution := e.redesignedStory()

	_, err := e.svc.AcceptRedesign(e.ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionContinue})
	require.NoError(t, err)
	got, err := e.svc.AcceptRedesign(e.ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionRestart})
	require.NoError(t, err)
	assert.Equal(t, contracts.DecisionRestart, got.RedesignMode)

	lease, action := e.claim(contracts.KindPlan)
	assert.Contains(t, action.Plan.Prompt, "## Units already implemented", "the round started to continue")
	out := planOutput("s1", contracts.PlanReady)
	out.Result.Tasks = []contracts.PlanTask{planTask("parser", "Add a parser"), planTask("sub", "Add Sub"), planTask("cli", "Add the CLI")}
	e.publish(lease, out)
	e.now = e.now.Add(time.Second) // the new plan takes a while
	require.NoError(t, e.svc.Approve(e.ctx, story.ID, 2))

	view := e.get(story.ID)
	assert.Equal(t, contracts.StoryImplementing, view.Status)
	require.NotEqual(t, execution.ID, view.ExecutionID)
	old, err := e.executions.Get(e.ctx, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionSuperseded, old.Status)
	assert.Equal(t, view.ExecutionID, old.SupersededBy)
	fresh, err := e.executions.Get(e.ctx, view.ExecutionID)
	require.NoError(t, err)
	require.Len(t, fresh.Tasks, 3)
	assert.Equal(t, "parser", fresh.Tasks[0].ID)
	assert.NotEqual(t, execution.Branch, fresh.Branch)
	assert.Equal(t, fresh.ID, e.run(view.LastRunID).ExecutionID)

	for range 3 {
		lease := e.claimAgent()
		var next contracts.RunnerAction
		require.NoError(t, json.Unmarshal(lease.Payload, &next))
		assert.Equal(t, fresh.ID, next.ExecutionID)
		assert.Empty(t, next.Agent.ResetTo)
		e.deliver(lease, map[string]any{"summary": "done", "commit": "abc123def456"})
	}
	assert.Equal(t, contracts.StoryDelivered, e.get(story.ID).Status)
}

// Cancelling the idea while its task waits for the new plan stops the task.
func TestCancelStoryStopsTheExecutionWaitingForAPlan(t *testing.T) {
	e := setupImpl(t)
	story, execution := e.redesignedStory()
	_, err := e.svc.AcceptRedesign(e.ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionRestart})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindPlan)
	e.publish(lease, planOutput("s1", contracts.PlanReady))

	_, err = e.svc.CancelStory(e.ctx, story.ID)
	require.NoError(t, err)
	got, err := e.executions.Get(e.ctx, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionBlockedHumanStep, got.Status)
	assert.Contains(t, got.BlockedReason, "the idea was cancelled")
}

// A task without units cannot continue: the decision is refused and nothing
// changes.
func TestRedesignContinueRefusedWithoutTasks(t *testing.T) {
	e := setupImpl(t)
	story := e.approvedStory("")
	execution := e.execute(story.ID)
	e.redesign(e.claimAgent())
	_, err := e.svc.AcceptRedesign(e.ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionContinue})
	assert.ErrorIs(t, err, planning.ErrInvalid)
	view := e.get(story.ID)
	assert.Equal(t, contracts.StoryPaused, view.Status)
	assert.Equal(t, contracts.RunRunning, e.run(view.LastRunID).Status, "the run goes on")
	got, err := e.executions.Get(e.ctx, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionWaitingHuman, got.Status)
}

// redesignedCodeStory executes a plan of two units on a code idea: the first
// one is published as a squash in the branch of the idea, the second one,
// on its own branch, requests a redesign, which pauses the idea.
func (e *implEnv) redesignedCodeStory() (contracts.StoryView, contracts.ExecutionView) {
	e.t.Helper()
	story := e.approvedTasksStory(e.codeNotebook("api", "main"))
	execution := e.execute(story.ID)
	e.deliverFirstTask(execution, "abc123def456", "0123456789ab")
	e.publishTask("0123456789ab", "5ba5bed5ba5b")
	raw, err := json.Marshal(contracts.AgentOutput{
		Outcome: contracts.OutcomeNeedsHuman, Commit: "wip0000000", SessionID: "sess2", TaskBase: "5ba5bed5ba5b",
		Handoff:    json.RawMessage(`{"summary":"waiting","commit":"wip0000000"}`),
		TaskBranch: &contracts.TaskBranchCreated{Name: "agent_20261015T080001", BaseSHA: "5ba5bed5ba5b"},
		NeedsHuman: &contracts.NeedsHuman{Redesign: &contracts.RedesignRequest{Reason: "Sub needs a parser", Proposal: "add a parser unit before the CLI"}},
	})
	require.NoError(e.t, err)
	e.complete(e.claimAgent(), json.RawMessage(raw))
	view := e.get(story.ID)
	require.Equal(e.t, contracts.StoryPaused, view.Status)
	return view, execution
}

// taskBranchStatus is the status of every branch of the units of the task,
// by name.
func (e *implEnv) taskBranchStatus(executionID string) map[string]string {
	e.t.Helper()
	rows, err := db.New(e.pool).ListExecutionTaskBranches(e.ctx, executionID)
	require.NoError(e.t, err)
	out := map[string]string{}
	for _, r := range rows {
		out[r.Name] = r.Status
	}
	return out
}

// approveReplan has the planner answer the redesign with a plan whose units
// are ids, and approves it.
func (e *implEnv) approveReplan(storyID string, ids ...string) {
	e.t.Helper()
	lease, _ := e.claim(contracts.KindPlan)
	out := planOutput("s1", contracts.PlanReady)
	for _, id := range ids {
		out.Result.Tasks = append(out.Result.Tasks, planTask(id, "Unit "+id))
	}
	e.publish(lease, out)
	e.now = e.now.Add(time.Second) // the new plan takes a while
	require.NoError(e.t, e.svc.Approve(e.ctx, storyID, 2))
}

// Continue on a code idea keeps the squashes published in the branch of the
// idea: the planner is told their commits, the unit in progress is
// discarded, and the new unit starts from the published tip on a branch of
// its own, in the same branch of the idea and the same task.
func TestRedesignContinueOfACodeStoryKeepsThePublishedSquashes(t *testing.T) {
	e := setupImpl(t)
	story, execution := e.redesignedCodeStory()
	oldRun := story.LastRunID
	require.Equal(t, map[string]string{"agent_20261015T080000": contracts.TaskBranchPublished, "agent_20261015T080001": contracts.TaskBranchActive},
		e.taskBranchStatus(execution.ID))

	_, err := e.svc.AcceptRedesign(e.ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionContinue})
	require.NoError(t, err)
	lease, action := e.claim(contracts.KindPlan)
	assert.Contains(t, action.Plan.Prompt, "1. **Add Sub** (`sub`), commit `5ba5bed5ba5b`", "the squash, not the private tip")
	assert.NotContains(t, action.Plan.Prompt, "abc123def456")
	out := planOutput("s1", contracts.PlanReady)
	out.Result.Tasks = []contracts.PlanTask{planTask("sub", "Add Sub"), planTask("cli", "Add the CLI on a parser"), planTask("docs", "Document it")}
	e.publish(lease, out)
	e.now = e.now.Add(time.Second)
	require.NoError(t, e.svc.Approve(e.ctx, story.ID, 2))

	view := e.get(story.ID)
	assert.Equal(t, contracts.StoryImplementing, view.Status)
	assert.Equal(t, execution.ID, view.ExecutionID, "the same task goes on")
	assert.NotEqual(t, oldRun, view.LastRunID)
	assert.Equal(t, map[string]string{"agent_20261015T080000": contracts.TaskBranchPublished, "agent_20261015T080001": contracts.TaskBranchDiscarded},
		e.taskBranchStatus(execution.ID), "what the replaced unit held is discarded, the published unit is not touched")
	rows := e.storyBranches(story.ID)
	require.Len(t, rows, 1, "the branch of the idea goes on")
	assert.Equal(t, contracts.StoryBranchActive, rows[0].Status)
	assert.Equal(t, "5ba5bed5ba5b", rows[0].TipSha)

	got, err := e.executions.Get(e.ctx, execution.ID)
	require.NoError(t, err)
	require.Len(t, got.Tasks, 3)
	assert.Equal(t, "5ba5bed5ba5b", got.Tasks[0].SquashCommit)
	assert.Equal(t, "5ba5bed5ba5b", got.Tasks[1].BaseCommit)
	var next contracts.RunnerAction
	lease = e.claimAgent()
	require.NoError(t, json.Unmarshal(lease.Payload, &next))
	assert.Equal(t, "cli", next.Agent.Task.ID)
	assert.Equal(t, contracts.WorkspaceTask{Index: 2, ID: "cli", Base: "5ba5bed5ba5b"}, *next.Workspace.Task, "a branch of its own from the published tip")

	// The replanned unit that keeps the id of the replaced one works on the
	// branch it had, taken back to the tip: it is active again.
	e.complete(lease, contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: "fedcba987654", SessionID: "sess3", TaskBase: "5ba5bed5ba5b",
		Handoff:    json.RawMessage(`{"summary":"cli","commit":"fedcba987654"}`),
		TaskBranch: &contracts.TaskBranchCreated{Name: "agent_20261015T080001", BaseSHA: "5ba5bed5ba5b"}})
	assert.Equal(t, contracts.TaskBranchActive, e.taskBranchStatus(execution.ID)["agent_20261015T080001"])
}

// Restart on a code idea opens the next generation of the branch of the
// idea from the target: the earlier one is superseded and keeps its
// squashes, the unit branches it did not publish are discarded, and the new
// task works on a branch with another name.
func TestRedesignRestartOfACodeStoryOpensANewGeneration(t *testing.T) {
	e := setupImpl(t)
	story, execution := e.redesignedCodeStory()
	_, err := e.svc.AcceptRedesign(e.ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionRestart})
	require.NoError(t, err)
	e.approveReplan(story.ID, "parser", "sub", "cli")

	view := e.get(story.ID)
	assert.Equal(t, contracts.StoryImplementing, view.Status)
	require.NotEqual(t, execution.ID, view.ExecutionID)
	fresh, err := e.executions.Get(e.ctx, view.ExecutionID)
	require.NoError(t, err)
	assert.Equal(t, contracts.LifecycleStoryBranchV1, fresh.Lifecycle)
	assert.Equal(t, execution.Branch+"_2", fresh.Branch)
	assert.NotEqual(t, execution.StoryBranchID, fresh.StoryBranchID)
	assert.Empty(t, fresh.StoryBaseSHA, "the runner creates it from the target")

	rows := e.storyBranches(story.ID)
	require.Len(t, rows, 2)
	assert.EqualValues(t, 1, rows[0].Generation)
	assert.Equal(t, contracts.StoryBranchSuperseded, rows[0].Status)
	assert.Equal(t, execution.Branch, rows[0].Name)
	assert.Equal(t, "5ba5bed5ba5b", rows[0].TipSha, "the squashes published stay on the earlier branch")
	assert.EqualValues(t, 2, rows[1].Generation)
	assert.Equal(t, contracts.StoryBranchActive, rows[1].Status)
	assert.Equal(t, fresh.StoryBranchID, rows[1].ID)

	assert.Equal(t, map[string]string{"agent_20261015T080000": contracts.TaskBranchPublished, "agent_20261015T080001": contracts.TaskBranchDiscarded},
		e.taskBranchStatus(execution.ID))
	old, err := e.executions.Get(e.ctx, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionSuperseded, old.Status)
}

// Continue never swaps the model the policy assigned to a unit of the new
// plan for the model of the execution: when the server does not allow it
// (sonnet, band 3-4, is not among the models of this server), approving
// the new plan fails and the task keeps waiting for a plan.
func TestRedesignContinueRefusesATaskModelNotAllowed(t *testing.T) {
	e := setupImpl(t)
	story, execution := e.redesignedStory()
	_, err := e.svc.AcceptRedesign(e.ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionContinue})
	require.NoError(t, err)

	lease, _ := e.claim(contracts.KindPlan)
	parser := planning.ScoredTask("parser", 1, 1, 1, 0, "R1")
	parser.Title = "Add a parser"
	out := planOutput("s1", contracts.PlanReady)
	out.Result.Tasks = []contracts.PlanTask{planTask("sub", "Add Sub"), parser, planTask("cli", "Add the CLI")}
	e.publish(lease, out)
	require.Equal(t, "claude-sonnet-5-5", e.get(story.ID).Plans[1].Tasks[1].Model)

	err = e.svc.Approve(e.ctx, story.ID, 2)
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), `parser ("claude-sonnet-5-5")`)
	view := e.get(story.ID)
	assert.NotEqual(t, contracts.StoryApproved, view.Status)
	got, err := e.executions.Get(e.ctx, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionAwaitingPlan, got.Status)
}

// Continue applies the same rules as Execute to a new plan that predates the
// policy (a plan produced before the migration for a task already waiting
// for it), run as planned: units without an allowed model never fall back
// to Fable as the model of the execution, and the units are clamped (Fable
// cleared, xhigh and max limited to high).
func TestRedesignContinueOfALegacyPlanRunsAsPlannedWithItsRestrictions(t *testing.T) {
	e := setupImpl(t, "claude-opus-5-5", "claude-fable-5-1", "claude-haiku-5-5")
	e.svc.RunnerSeen(e.ctx, "runner-1", append([]string{"implement:claude/claude-opus-5-5"}, implementCaps...), nil)
	story, err := e.svc.CreateStory(e.ctx, contracts.CreateStoryRequest{Title: "Sub y CLI", Body: "Add Sub and a CLI.", MaxRounds: 1})
	require.NoError(t, err)
	_, err = e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindPlan)
	out := planOutput("s1", contracts.PlanReady)
	out.Result.Tasks = []contracts.PlanTask{planTask("sub", "Add Sub"), planTask("cli", "Add the CLI")}
	e.publish(lease, out)
	require.NoError(t, e.svc.Approve(e.ctx, story.ID, 1))
	// The units of the policy carry haiku: Fable is only the model of the
	// execution, never used by them.
	execution, err := e.svc.Execute(e.ctx, story.ID, contracts.ExecuteRequest{Model: "claude-fable-5-1"})
	require.NoError(t, err)
	e.deliver(e.claimAgent(), map[string]any{"summary": "Sub added", "commit": "abc123def456"})
	e.redesign(e.claimAgent())
	_, err = e.svc.AcceptRedesign(e.ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionContinue})
	require.NoError(t, err)
	lease, _ = e.claim(contracts.KindPlan)
	e.publish(lease, planOutput("s1", contracts.PlanReady))

	e.publishLegacyMode(contracts.LegacyRunAsPlanned)
	setLegacyTasks := func(tasks ...contracts.PlanTask) {
		e.predatePolicy(story.ID, 2)
		raw, err := json.Marshal(tasks)
		require.NoError(t, err)
		_, err = e.pool.Exec(e.ctx, `UPDATE plan_versions SET tasks = $2 WHERE story_id = $1 AND version = 2`, story.ID, raw)
		require.NoError(t, err)
	}
	e.now = e.now.Add(time.Second)

	// Fable as a unit model is cleared, and so would fall back to Fable.
	setLegacyTasks(
		contracts.PlanTask{ID: "sub", Title: "Add Sub", Model: "claude-haiku-5-5", Effort: "low"},
		contracts.PlanTask{ID: "parser", Title: "Add a parser", Model: "claude-fable-5-1", Effort: "max"},
	)
	err = e.svc.Approve(e.ctx, story.ID, 2)
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), "only allowed as an approved exception")
	got, err := e.executions.Get(e.ctx, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionAwaitingPlan, got.Status)

	// Allowed models of their own: the task goes on, clamped.
	setLegacyTasks(
		contracts.PlanTask{ID: "sub", Title: "Add Sub", Model: "claude-haiku-5-5", Effort: "low"},
		contracts.PlanTask{ID: "parser", Title: "Add a parser", Model: "claude-opus-5-5", Effort: "xhigh"},
	)
	require.NoError(t, e.svc.Approve(e.ctx, story.ID, 2))
	got, err = e.executions.Get(e.ctx, execution.ID)
	require.NoError(t, err)
	require.Len(t, got.Tasks, 2)
	assert.Equal(t, "claude-opus-5-5", got.Tasks[1].Model)
	assert.Equal(t, "high", got.Tasks[1].Effort, "xhigh is limited to high")
}
