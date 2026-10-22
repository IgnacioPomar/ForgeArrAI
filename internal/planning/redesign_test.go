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

func planUnit(id, title string) contracts.PlanUnit {
	// 0 points: the cheapest band of the policy (haiku, low effort).
	u := planning.ScoredUnit(id, 0, 0, 0, 0, "R0")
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
	for _, u := range got.Units[1:] {
		require.NotNil(t, u.Selection, "the units of the new plan pin their selection: %s", u.ID)
		assert.Equal(t, contracts.SelectionReady, u.Selection.Status)
		assert.Equal(t, "claude-haiku-5-5", u.Selection.Model)
	}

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

// redesignedCodeIdea executes a plan of two units on a code idea: the first
// one is published as a squash in the branch of the idea, the second one,
// on its own branch, requests a redesign, which pauses the idea.
func (e *implEnv) redesignedCodeIdea() (contracts.IdeaView, contracts.TaskView) {
	e.t.Helper()
	idea := e.approvedUnitsIdea(e.codeNotebook("api", "main"))
	task := e.execute(idea.ID)
	e.deliverFirstUnit(task, "abc123def456", "0123456789ab")
	e.publishUnit("0123456789ab", "5ba5bed5ba5b")
	raw, err := json.Marshal(contracts.AgentOutput{
		Outcome: contracts.OutcomeNeedsHuman, Commit: "wip0000000", SessionID: "sess2", UnitBase: "5ba5bed5ba5b",
		Handoff:    json.RawMessage(`{"summary":"waiting","commit":"wip0000000"}`),
		UnitBranch: &contracts.UnitBranchCreated{Name: "agent_20261015T080001", BaseSHA: "5ba5bed5ba5b"},
		NeedsHuman: &contracts.NeedsHuman{Redesign: &contracts.RedesignRequest{Reason: "Sub needs a parser", Proposal: "add a parser unit before the CLI"}},
	})
	require.NoError(e.t, err)
	e.complete(e.claimAgent(), json.RawMessage(raw))
	view := e.get(idea.ID)
	require.Equal(e.t, contracts.IdeaPaused, view.Status)
	return view, task
}

// unitBranchStatus is the status of every branch of the units of the task,
// by name.
func (e *implEnv) unitBranchStatus(taskID string) map[string]string {
	e.t.Helper()
	rows, err := db.New(e.pool).ListExecutionTaskBranches(e.ctx, taskID)
	require.NoError(e.t, err)
	out := map[string]string{}
	for _, r := range rows {
		out[r.Name] = r.Status
	}
	return out
}

// approveReplan has the planner answer the redesign with a plan whose units
// are ids, and approves it.
func (e *implEnv) approveReplan(ideaID string, ids ...string) {
	e.t.Helper()
	lease, _ := e.claim(contracts.KindPlan)
	out := planOutput("s1", contracts.PlanReady)
	for _, id := range ids {
		out.Result.Units = append(out.Result.Units, planUnit(id, "Unit "+id))
	}
	e.publish(lease, out)
	e.now = e.now.Add(time.Second) // the new plan takes a while
	require.NoError(e.t, e.svc.Approve(e.ctx, ideaID, 2))
}

// Continue on a code idea keeps the squashes published in the branch of the
// idea: the planner is told their commits, the unit in progress is
// discarded, and the new unit starts from the published tip on a branch of
// its own, in the same branch of the idea and the same task.
func TestRedesignContinueOfACodeIdeaKeepsThePublishedSquashes(t *testing.T) {
	e := setupImpl(t)
	idea, task := e.redesignedCodeIdea()
	oldRun := idea.LastRunID
	require.Equal(t, map[string]string{"agent_20261015T080000": contracts.UnitBranchPublished, "agent_20261015T080001": contracts.UnitBranchActive},
		e.unitBranchStatus(task.ID))

	_, err := e.svc.AcceptRedesign(e.ctx, task.ID, contracts.TaskHumanResponse{Decision: contracts.DecisionContinue})
	require.NoError(t, err)
	lease, action := e.claim(contracts.KindPlan)
	assert.Contains(t, action.Plan.Prompt, "1. **Add Sub** (`sub`), commit `5ba5bed5ba5b`", "the squash, not the private tip")
	assert.NotContains(t, action.Plan.Prompt, "abc123def456")
	out := planOutput("s1", contracts.PlanReady)
	out.Result.Units = []contracts.PlanUnit{planUnit("sub", "Add Sub"), planUnit("cli", "Add the CLI on a parser"), planUnit("docs", "Document it")}
	e.publish(lease, out)
	e.now = e.now.Add(time.Second)
	require.NoError(t, e.svc.Approve(e.ctx, idea.ID, 2))

	view := e.get(idea.ID)
	assert.Equal(t, contracts.IdeaImplementing, view.Status)
	assert.Equal(t, task.ID, view.ExecutionTaskID, "the same task goes on")
	assert.NotEqual(t, oldRun, view.LastRunID)
	assert.Equal(t, map[string]string{"agent_20261015T080000": contracts.UnitBranchPublished, "agent_20261015T080001": contracts.UnitBranchDiscarded},
		e.unitBranchStatus(task.ID), "what the replaced unit held is discarded, the published unit is not touched")
	rows := e.ideaBranches(idea.ID)
	require.Len(t, rows, 1, "the branch of the idea goes on")
	assert.Equal(t, contracts.IdeaBranchActive, rows[0].Status)
	assert.Equal(t, "5ba5bed5ba5b", rows[0].TipSha)

	got, err := e.tasks.Get(e.ctx, task.ID)
	require.NoError(t, err)
	require.Len(t, got.Units, 3)
	assert.Equal(t, "5ba5bed5ba5b", got.Units[0].SquashCommit)
	assert.Equal(t, "5ba5bed5ba5b", got.Units[1].BaseCommit)
	var next contracts.RunnerAction
	lease = e.claimAgent()
	require.NoError(t, json.Unmarshal(lease.Payload, &next))
	assert.Equal(t, "cli", next.Agent.Unit.ID)
	assert.Equal(t, contracts.WorkspaceUnit{Index: 2, ID: "cli", Base: "5ba5bed5ba5b"}, *next.Workspace.Unit, "a branch of its own from the published tip")

	// The replanned unit that keeps the id of the replaced one works on the
	// branch it had, taken back to the tip: it is active again.
	e.complete(lease, contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: "fedcba987654", SessionID: "sess3", UnitBase: "5ba5bed5ba5b",
		Handoff:    json.RawMessage(`{"summary":"cli","commit":"fedcba987654"}`),
		UnitBranch: &contracts.UnitBranchCreated{Name: "agent_20261015T080001", BaseSHA: "5ba5bed5ba5b"}})
	assert.Equal(t, contracts.UnitBranchActive, e.unitBranchStatus(task.ID)["agent_20261015T080001"])
}

// Restart on a code idea opens the next generation of the branch of the
// idea from the target: the earlier one is superseded and keeps its
// squashes, the unit branches it did not publish are discarded, and the new
// task works on a branch with another name.
func TestRedesignRestartOfACodeIdeaOpensANewGeneration(t *testing.T) {
	e := setupImpl(t)
	idea, task := e.redesignedCodeIdea()
	_, err := e.svc.AcceptRedesign(e.ctx, task.ID, contracts.TaskHumanResponse{Decision: contracts.DecisionRestart})
	require.NoError(t, err)
	e.approveReplan(idea.ID, "parser", "sub", "cli")

	view := e.get(idea.ID)
	assert.Equal(t, contracts.IdeaImplementing, view.Status)
	require.NotEqual(t, task.ID, view.ExecutionTaskID)
	fresh, err := e.tasks.Get(e.ctx, view.ExecutionTaskID)
	require.NoError(t, err)
	assert.Equal(t, contracts.LifecycleIdeaBranchV1, fresh.Lifecycle)
	assert.Equal(t, task.Branch+"_2", fresh.Branch)
	assert.NotEqual(t, task.IdeaBranchID, fresh.IdeaBranchID)
	assert.Empty(t, fresh.IdeaBaseSHA, "the runner creates it from the target")

	rows := e.ideaBranches(idea.ID)
	require.Len(t, rows, 2)
	assert.EqualValues(t, 1, rows[0].Generation)
	assert.Equal(t, contracts.IdeaBranchSuperseded, rows[0].Status)
	assert.Equal(t, task.Branch, rows[0].Name)
	assert.Equal(t, "5ba5bed5ba5b", rows[0].TipSha, "the squashes published stay on the earlier branch")
	assert.EqualValues(t, 2, rows[1].Generation)
	assert.Equal(t, contracts.IdeaBranchActive, rows[1].Status)
	assert.Equal(t, fresh.IdeaBranchID, rows[1].ID)

	assert.Equal(t, map[string]string{"agent_20261015T080000": contracts.UnitBranchPublished, "agent_20261015T080001": contracts.UnitBranchDiscarded},
		e.unitBranchStatus(task.ID))
	old, err := e.tasks.Get(e.ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.TaskSuperseded, old.Status)
}

// Continue never swaps the model the policy assigned to a unit of the new
// plan for the model of the execution: when the server does not allow it
// (sonnet, band 3-4, is not among the models of this server), approving
// the new plan fails and the task keeps waiting for a plan.
func TestRedesignContinueRefusesAUnitModelNotAllowed(t *testing.T) {
	e := setupImpl(t)
	idea, task := e.redesignedIdea()
	_, err := e.svc.AcceptRedesign(e.ctx, task.ID, contracts.TaskHumanResponse{Decision: contracts.DecisionContinue})
	require.NoError(t, err)

	lease, _ := e.claim(contracts.KindPlan)
	parser := planning.ScoredUnit("parser", 1, 1, 1, 0, "R1")
	parser.Title = "Add a parser"
	out := planOutput("s1", contracts.PlanReady)
	out.Result.Units = []contracts.PlanUnit{planUnit("sub", "Add Sub"), parser, planUnit("cli", "Add the CLI")}
	e.publish(lease, out)
	require.Equal(t, "claude-sonnet-5-5", e.get(idea.ID).Plans[1].Units[1].Model)

	err = e.svc.Approve(e.ctx, idea.ID, 2)
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), `parser ("claude-sonnet-5-5")`)
	view := e.get(idea.ID)
	assert.NotEqual(t, contracts.IdeaApproved, view.Status)
	got, err := e.tasks.Get(e.ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.TaskAwaitingPlan, got.Status)
}

// Continue applies the same rules as Execute to a new plan that predates the
// policy (a plan produced before the migration for a task already waiting
// for it), run as planned: units without an allowed model never fall back
// to Fable as the model of the execution, and the units are clamped (Fable
// cleared, xhigh and max limited to high).
func TestRedesignContinueOfALegacyPlanRunsAsPlannedWithItsRestrictions(t *testing.T) {
	e := setupImpl(t, "claude-opus-5-5", "claude-fable-5-1", "claude-haiku-5-5")
	e.svc.RunnerSeen(e.ctx, "runner-1", append([]string{"implement:claude/claude-opus-5-5"}, implementCaps...), nil)
	idea, err := e.svc.CreateIdea(e.ctx, contracts.CreateIdeaRequest{Title: "Sub y CLI", Body: "Add Sub and a CLI.", MaxRounds: 1})
	require.NoError(t, err)
	_, err = e.svc.StartRound(e.ctx, idea.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindPlan)
	out := planOutput("s1", contracts.PlanReady)
	out.Result.Units = []contracts.PlanUnit{planUnit("sub", "Add Sub"), planUnit("cli", "Add the CLI")}
	e.publish(lease, out)
	require.NoError(t, e.svc.Approve(e.ctx, idea.ID, 1))
	// The units of the policy carry haiku: Fable is only the model of the
	// execution, never used by them.
	task, err := e.svc.Execute(e.ctx, idea.ID, contracts.ExecuteRequest{Model: "claude-fable-5-1"})
	require.NoError(t, err)
	e.deliver(e.claimAgent(), map[string]any{"summary": "Sub added", "commit": "abc123def456"})
	e.redesign(e.claimAgent())
	_, err = e.svc.AcceptRedesign(e.ctx, task.ID, contracts.TaskHumanResponse{Decision: contracts.DecisionContinue})
	require.NoError(t, err)
	lease, _ = e.claim(contracts.KindPlan)
	e.publish(lease, planOutput("s1", contracts.PlanReady))

	e.publishLegacyMode(contracts.LegacyRunAsPlanned)
	setLegacyUnits := func(units ...contracts.PlanUnit) {
		e.predatePolicy(idea.ID, 2)
		raw, err := json.Marshal(units)
		require.NoError(t, err)
		_, err = e.pool.Exec(e.ctx, `UPDATE plan_versions SET tasks = $2 WHERE story_id = $1 AND version = 2`, idea.ID, raw)
		require.NoError(t, err)
	}
	e.now = e.now.Add(time.Second)

	// Fable as a unit model is cleared, and so would fall back to Fable.
	setLegacyUnits(
		contracts.PlanUnit{ID: "sub", Title: "Add Sub", Model: "claude-haiku-5-5", Effort: "low"},
		contracts.PlanUnit{ID: "parser", Title: "Add a parser", Model: "claude-fable-5-1", Effort: "max"},
	)
	err = e.svc.Approve(e.ctx, idea.ID, 2)
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), "only allowed as an approved exception")
	got, err := e.tasks.Get(e.ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.TaskAwaitingPlan, got.Status)

	// Allowed models of their own: the task goes on, clamped.
	setLegacyUnits(
		contracts.PlanUnit{ID: "sub", Title: "Add Sub", Model: "claude-haiku-5-5", Effort: "low"},
		contracts.PlanUnit{ID: "parser", Title: "Add a parser", Model: "claude-opus-5-5", Effort: "xhigh"},
	)
	require.NoError(t, e.svc.Approve(e.ctx, idea.ID, 2))
	got, err = e.tasks.Get(e.ctx, task.ID)
	require.NoError(t, err)
	require.Len(t, got.Units, 2)
	assert.Equal(t, "claude-opus-5-5", got.Units[1].Model)
	assert.Equal(t, "high", got.Units[1].Effort, "xhigh is limited to high")
}
