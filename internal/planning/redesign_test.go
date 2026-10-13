package planning_test

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/planning"
	"dor/internal/work"
	"dor/pkg/contracts"
)

func planUnit(id, title string) contracts.PlanUnit {
	return contracts.PlanUnit{ID: id, Title: title, Goal: "goal " + id, ScopeMarkdown: "scope " + id, Complexity: "low", Model: "claude-haiku-5-5", Effort: "low"}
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
	require.NoError(e.t, e.tasks.ResultAccepted(e.ctx, lease.WorkItemID, raw))
	require.NoError(e.t, e.svc.ResultAccepted(e.ctx, lease.WorkItemID, raw))
}

// redesignedIdea executes a plan of two units: the first one is delivered,
// the second one requests a redesign, which pauses the idea.
func (e *implEnv) redesignedIdea() (contracts.IdeaView, contracts.TaskView) {
	e.t.Helper()
	idea, err := e.svc.CreateIdea(e.ctx, contracts.CreateIdeaRequest{Title: "Sub y CLI", Body: "Add Sub and a CLI.", MaxRounds: 1})
	require.NoError(e.t, err)
	_, err = e.svc.StartRound(e.ctx, idea.ID, "", contracts.StartRoundRequest{})
	require.NoError(e.t, err)
	lease, _ := e.claim(contracts.KindPlan)
	out := planOutput("s1", contracts.PlanReady)
	out.Result.Units = []contracts.PlanUnit{planUnit("sub", "Add Sub"), planUnit("cli", "Add the CLI")}
	e.publish(lease, out)
	require.NoError(e.t, e.svc.Approve(e.ctx, idea.ID, 1))
	task := e.execute(idea.ID)
	e.deliver(e.claimAgent(), map[string]any{"summary": "Sub added", "commit": "abc123def456"})
	e.redesign(e.claimAgent())
	view := e.get(idea.ID)
	require.Equal(e.t, contracts.IdeaPaused, view.Status)
	return view, task
}

// Continue: the idea goes back to the plan loop with a round whose note is
// the proposal and whose prompt lists the completed units; the task waits.
// Approving the new plan continues the same task from the unit that asked,
// with a new implementation run, and the worktree goes back to the commit
// of the completed unit.
func TestRedesignContinueReplansTheSameTask(t *testing.T) {
	e := setupImpl(t)
	idea, task := e.redesignedIdea()
	oldRun := idea.LastRunID

	_, err := e.svc.AcceptRedesign(e.ctx, task.ID, contracts.TaskHumanResponse{Decision: contracts.DecisionReject})
	assert.ErrorIs(t, err, planning.ErrInvalid, "reject goes to the task")
	_, err = e.svc.AcceptRedesign(e.ctx, "T-missing", contracts.TaskHumanResponse{Decision: contracts.DecisionContinue})
	assert.ErrorIs(t, err, planning.ErrNotFound)

	got, err := e.svc.AcceptRedesign(e.ctx, task.ID, contracts.TaskHumanResponse{Decision: "Continue", Note: "a small parser"})
	require.NoError(t, err)
	assert.Equal(t, contracts.TaskAwaitingPlan, got.Status)
	assert.Equal(t, contracts.DecisionContinue, got.RedesignMode)
	view := e.get(idea.ID)
	assert.Equal(t, contracts.IdeaPlanning, view.Status)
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
	out.Result.Units = []contracts.PlanUnit{planUnit("sub", "Add Sub"), planUnit("parser", "Add a parser"), planUnit("cli", "Add the CLI")}
	e.publish(lease, out)
	_, err = e.svc.AcceptRedesign(e.ctx, task.ID, contracts.TaskHumanResponse{Decision: contracts.DecisionContinue})
	require.NoError(t, err, "the choice can be confirmed while the task waits")

	e.now = e.now.Add(time.Second) // the new plan takes a while
	require.NoError(t, e.svc.Approve(e.ctx, idea.ID, 2))
	view = e.get(idea.ID)
	assert.Equal(t, contracts.IdeaImplementing, view.Status)
	assert.Equal(t, task.ID, view.ExecutionTaskID, "the same task goes on")
	require.NotEqual(t, oldRun, view.LastRunID)
	assert.Equal(t, task.ID, e.run(view.LastRunID).TaskID)
	got, err = e.tasks.Get(e.ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.TaskImplementing, got.Status)
	assert.Equal(t, []string{"sub", "parser", "cli"}, []string{got.Units[0].ID, got.Units[1].ID, got.Units[2].ID})
	assert.Equal(t, 1, got.CurrentUnit)
	assert.Equal(t, "abc123def456", got.Units[0].Commit)

	lease = e.claimAgent()
	var next contracts.RunnerAction
	require.NoError(t, json.Unmarshal(lease.Payload, &next))
	assert.Equal(t, "parser", next.Agent.Unit.ID)
	assert.Equal(t, "abc123def456", next.Agent.ResetTo)
	e.deliver(lease, map[string]any{"summary": "parser", "commit": "abc123def456"})
	e.deliver(e.claimAgent(), map[string]any{"summary": "cli", "commit": "abc123def456"})
	view = e.get(idea.ID)
	assert.Equal(t, contracts.IdeaDelivered, view.Status)
	assert.Equal(t, contracts.RunSucceeded, e.run(view.LastRunID).Status)
}

// Restart: approving the new plan supersedes the task with a new one on the
// base branch; the choice could change while the plan was being made.
func TestRedesignRestartSupersedesTheTask(t *testing.T) {
	e := setupImpl(t)
	idea, task := e.redesignedIdea()

	_, err := e.svc.AcceptRedesign(e.ctx, task.ID, contracts.TaskHumanResponse{Decision: contracts.DecisionContinue})
	require.NoError(t, err)
	got, err := e.svc.AcceptRedesign(e.ctx, task.ID, contracts.TaskHumanResponse{Decision: contracts.DecisionRestart})
	require.NoError(t, err)
	assert.Equal(t, contracts.DecisionRestart, got.RedesignMode)

	lease, action := e.claim(contracts.KindPlan)
	assert.Contains(t, action.Plan.Prompt, "## Units already implemented", "the round started to continue")
	out := planOutput("s1", contracts.PlanReady)
	out.Result.Units = []contracts.PlanUnit{planUnit("parser", "Add a parser"), planUnit("sub", "Add Sub"), planUnit("cli", "Add the CLI")}
	e.publish(lease, out)
	e.now = e.now.Add(time.Second) // the new plan takes a while
	require.NoError(t, e.svc.Approve(e.ctx, idea.ID, 2))

	view := e.get(idea.ID)
	assert.Equal(t, contracts.IdeaImplementing, view.Status)
	require.NotEqual(t, task.ID, view.ExecutionTaskID)
	old, err := e.tasks.Get(e.ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.TaskSuperseded, old.Status)
	assert.Equal(t, view.ExecutionTaskID, old.SupersededBy)
	fresh, err := e.tasks.Get(e.ctx, view.ExecutionTaskID)
	require.NoError(t, err)
	require.Len(t, fresh.Units, 3)
	assert.Equal(t, "parser", fresh.Units[0].ID)
	assert.NotEqual(t, task.Branch, fresh.Branch)
	assert.Equal(t, fresh.ID, e.run(view.LastRunID).TaskID)

	for range 3 {
		lease := e.claimAgent()
		var next contracts.RunnerAction
		require.NoError(t, json.Unmarshal(lease.Payload, &next))
		assert.Equal(t, fresh.ID, next.TaskID)
		assert.Empty(t, next.Agent.ResetTo)
		e.deliver(lease, map[string]any{"summary": "done", "commit": "abc123def456"})
	}
	assert.Equal(t, contracts.IdeaDelivered, e.get(idea.ID).Status)
}

// Cancelling the idea while its task waits for the new plan stops the task.
func TestCancelIdeaStopsTheTaskWaitingForAPlan(t *testing.T) {
	e := setupImpl(t)
	idea, task := e.redesignedIdea()
	_, err := e.svc.AcceptRedesign(e.ctx, task.ID, contracts.TaskHumanResponse{Decision: contracts.DecisionRestart})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindPlan)
	e.publish(lease, planOutput("s1", contracts.PlanReady))

	_, err = e.svc.CancelIdea(e.ctx, idea.ID)
	require.NoError(t, err)
	got, err := e.tasks.Get(e.ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.TaskBlockedHumanStep, got.Status)
	assert.Contains(t, got.BlockedReason, "the idea was cancelled")
}

// A task without units cannot continue: the decision is refused and nothing
// changes.
func TestRedesignContinueRefusedWithoutUnits(t *testing.T) {
	e := setupImpl(t)
	idea := e.approvedIdea("")
	task := e.execute(idea.ID)
	e.redesign(e.claimAgent())
	_, err := e.svc.AcceptRedesign(e.ctx, task.ID, contracts.TaskHumanResponse{Decision: contracts.DecisionContinue})
	assert.ErrorIs(t, err, planning.ErrInvalid)
	view := e.get(idea.ID)
	assert.Equal(t, contracts.IdeaPaused, view.Status)
	assert.Equal(t, contracts.RunRunning, e.run(view.LastRunID).Status, "the run goes on")
	got, err := e.tasks.Get(e.ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.TaskWaitingHuman, got.Status)
}
