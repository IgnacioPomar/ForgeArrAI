package planning_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/internal/planning"
	"dor/internal/space"
	"dor/internal/work"
	"dor/pkg/contracts"
)

var implementCaps = append([]string{contracts.CapabilityImplement, "implement:claude/claude-haiku-5-5"}, testCaps...)

// implEnv is env with the circuit attached, as the server wires them.
type implEnv struct {
	*env
	tasks *circuit.Circuit
}

func setupImpl(t *testing.T) *implEnv {
	e := setup(t)
	tasks := circuit.New(e.queue, func() time.Time { return e.now })
	e.svc.SetTasks(tasks)
	e.svc.RunnerSeen(e.ctx, "runner-1", implementCaps, nil)
	return &implEnv{env: e, tasks: tasks}
}

func (e *implEnv) execute(ideaID string) contracts.TaskView {
	e.t.Helper()
	task, err := e.svc.Execute(e.ctx, ideaID, contracts.ExecuteRequest{Model: "claude-haiku-5-5"})
	require.NoError(e.t, err)
	return task
}

// claimAgent leases the next implementation step as the runner would.
func (e *implEnv) claimAgent() *work.Lease {
	e.t.Helper()
	lease, err := e.queue.ClaimFor(e.ctx, "runner-1", implementCaps)
	require.NoError(e.t, err)
	require.Equal(e.t, "agent", lease.Kind)
	e.svc.Leased(e.ctx, lease)
	return lease
}

// deliver publishes an agent delivery and notifies the circuit, then
// planning, like the server does.
func (e *implEnv) deliver(lease *work.Lease, handoff map[string]any) {
	e.t.Helper()
	h, err := json.Marshal(handoff)
	require.NoError(e.t, err)
	cost, turns := 0.75, 12
	raw, err := json.Marshal(contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: "abc123def456", SessionID: "sess", Handoff: h, CostUSD: &cost, NumTurns: &turns})
	require.NoError(e.t, err)
	_, err = e.queue.Complete(e.ctx, work.ResultSubmission{
		WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt,
		InputGitCommit: lease.InputGitCommit, IdempotencyKey: fmt.Sprintf("%s:%d", lease.WorkItemID, lease.Attempt), Output: raw,
	})
	require.NoError(e.t, err)
	require.NoError(e.t, e.tasks.ResultAccepted(e.ctx, lease.WorkItemID, raw))
	require.NoError(e.t, e.svc.ResultAccepted(e.ctx, lease.WorkItemID, raw))
}

func (e *implEnv) fail(lease *work.Lease, kind, msg string) {
	e.t.Helper()
	sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt, ErrorKind: kind}
	require.NoError(e.t, e.queue.Fail(e.ctx, sub))
	require.NoError(e.t, e.tasks.FailureRecorded(e.ctx, sub, msg))
	require.NoError(e.t, e.svc.FailureRecorded(e.ctx, sub, msg))
}

func (e *implEnv) listIDs(f contracts.IdeaFilter) []string {
	e.t.Helper()
	list, err := e.svc.ListIdeas(e.ctx, f)
	require.NoError(e.t, err)
	ids := []string{}
	for _, i := range list {
		ids = append(ids, i.ID)
	}
	return ids
}

func (e *implEnv) run(id string) contracts.RunDetail {
	e.t.Helper()
	r, err := e.svc.GetRun(e.ctx, id)
	require.NoError(e.t, err)
	return r
}

func TestImplementationDeliveredIsArchived(t *testing.T) {
	e := setupImpl(t)
	idea := e.approvedIdea("")
	other := e.idea(3)

	task := e.execute(idea.ID)
	view := e.get(idea.ID)
	assert.Equal(t, contracts.IdeaImplementing, view.Status)
	require.NotEmpty(t, view.LastRunID)
	run := e.run(view.LastRunID)
	assert.Equal(t, contracts.KindImplementation, run.Kind)
	assert.Equal(t, contracts.RunQueued, run.Status)
	assert.Equal(t, task.ID, run.TaskID)
	assert.Equal(t, idea.ID, run.IdeaID)
	assert.Equal(t, "implement/spec.md", run.Prompt.Name)
	assert.Equal(t, []string{idea.ID}, e.listIDs(contracts.IdeaFilter{Statuses: []string{contracts.IdeaImplementing}}))

	lease := e.claimAgent()
	assert.Equal(t, contracts.RunRunning, e.run(run.ID).Status)
	// The runner publishes the transcript of the step; credentials are
	// masked when stored.
	require.NoError(t, e.svc.AppendEvents(e.ctx, lease.WorkItemID, lease.Attempt, []contracts.RunEvent{
		{Seq: 1, Time: e.now, Stream: "claude", Line: `{"type":"assistant","message":{"content":[{"type":"text","text":"export GITHUB_TOKEN=ghp_abcdefghijklmnopqrstuvwxyz0123456789"}]}}`},
		{Seq: 2, Time: e.now, Stream: "claude", Line: `{"type":"result","subtype":"success","result":"Hecho: Sub añadido."}`},
		// Test output streams are accepted as any other stream.
		{Seq: 3, Time: e.now, Stream: "tool-stdout", Line: "ok  calc 0.01s"},
		{Seq: 4, Time: e.now, Stream: "tool-stderr", Line: "warning"},
	}))
	page, err := e.svc.RunEvents(e.ctx, run.ID, 0, 1)
	require.NoError(t, err)
	require.Len(t, page.Events, 1)
	assert.Equal(t, lease.WorkItemID, page.Events[0].WorkItemID)
	assert.NotContains(t, page.Events[0].Line, "ghp_abcdefghijklmnop")
	assert.Contains(t, page.Events[0].Line, "[REDACTED]")
	assert.False(t, page.Done)
	page, err = e.svc.RunEvents(e.ctx, run.ID, page.Next, 1)
	require.NoError(t, err)
	require.Len(t, page.Events, 1)
	page, err = e.svc.RunEvents(e.ctx, run.ID, 0, 10)
	require.NoError(t, err)
	require.Len(t, page.Events, 4)
	assert.Equal(t, "tool-stdout", page.Events[2].Stream)
	assert.Equal(t, "tool-stderr", page.Events[3].Stream)
	assert.Equal(t, lease.WorkItemID, page.Events[3].WorkItemID)

	e.deliver(lease, map[string]any{"summary": "Sub added", "commit": "abc123def456", "files_changed": []string{"calc.go"},
		"report_md": "## Resumen\n\nSub añadido.\n\n## Cambios\n\n- calc.go"})

	view = e.get(idea.ID)
	assert.Equal(t, contracts.IdeaDelivered, view.Status)
	assert.True(t, view.Archived)
	require.NotNil(t, view.ArchivedAt)
	assert.Nil(t, view.ActiveRun)
	run = e.run(run.ID)
	assert.Equal(t, contracts.RunSucceeded, run.Status)
	require.NotNil(t, run.CostUSD)
	assert.InDelta(t, 0.75, *run.CostUSD, 1e-9)
	require.NotNil(t, run.Implementation)
	assert.Equal(t, task.Branch, run.Implementation.Branch)
	assert.Equal(t, "abc123def456", run.Implementation.Commit)
	require.NotEmpty(t, run.Implementation.ReportID)

	reports, err := e.svc.ListReports(e.ctx, idea.ID)
	require.NoError(t, err)
	require.Len(t, reports, 1)
	assert.Equal(t, contracts.ReportDelivered, reports[0].Outcome)
	assert.Equal(t, run.ID, reports[0].RunID)
	assert.Contains(t, reports[0].ContentMD, "Sub añadido.")
	assert.Contains(t, reports[0].ContentMD, "## Enlaces")
	assert.Contains(t, reports[0].ContentMD, task.Branch)
	report, err := e.svc.GetReport(e.ctx, run.Implementation.ReportID)
	require.NoError(t, err)
	assert.Equal(t, reports[0], report)

	// Archived ideas leave the default list.
	assert.Equal(t, []string{other.ID}, e.listIDs(contracts.IdeaFilter{}))
	assert.ElementsMatch(t, []string{idea.ID, other.ID}, e.listIDs(contracts.IdeaFilter{IncludeArchived: true}))
	assert.Equal(t, []string{idea.ID}, e.listIDs(contracts.IdeaFilter{IncludeArchived: true, Statuses: []string{contracts.IdeaDelivered}}))

	// Unarchiving keeps the status.
	view, err = e.svc.ArchiveIdea(e.ctx, idea.ID, false)
	require.NoError(t, err)
	assert.False(t, view.Archived)
	assert.Equal(t, contracts.IdeaDelivered, view.Status)
	assert.ElementsMatch(t, []string{idea.ID, other.ID}, e.listIDs(contracts.IdeaFilter{}))
	view, err = e.svc.ArchiveIdea(e.ctx, other.ID, true)
	require.NoError(t, err)
	assert.True(t, view.Archived)
	assert.Equal(t, contracts.IdeaDraft, view.Status)

	// The run is listed with the other runs.
	runs, err := e.svc.ListRuns(e.ctx, contracts.KindImplementation, "", "", 0)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, run.ID, runs[0].ID)
	assert.Equal(t, idea.Title, runs[0].IdeaTitle)
	all, err := e.svc.ListRuns(e.ctx, "", idea.ID, "", 0)
	require.NoError(t, err)
	assert.Len(t, all, 2) // the planner round and the implementation
	byTask, err := e.svc.ListRuns(e.ctx, "", "", task.ID, 0)
	require.NoError(t, err)
	require.Len(t, byTask, 1)
	assert.Equal(t, run.ID, byTask[0].ID)
	none, err := e.svc.ListRuns(e.ctx, "", "", "T-unknown", 0)
	require.NoError(t, err)
	assert.Empty(t, none)
	_, err = e.svc.ListRuns(e.ctx, "nope", "", "", 0)
	assert.ErrorIs(t, err, planning.ErrInvalid)

	// A delivered plan is not executed again; the plan loop is closed.
	_, err = e.svc.Execute(e.ctx, idea.ID, contracts.ExecuteRequest{Model: "claude-haiku-5-5"})
	assert.ErrorIs(t, err, planning.ErrConflict)
	_, err = e.svc.StartRound(e.ctx, idea.ID, "", contracts.StartRoundRequest{})
	assert.ErrorIs(t, err, planning.ErrConflict)
}

func TestImplementationFailureAndRetry(t *testing.T) {
	e := setupImpl(t)
	idea := e.approvedIdea("")

	e.execute(idea.ID)
	first := e.get(idea.ID).LastRunID
	lease := e.claimAgent()
	require.NoError(t, e.svc.AppendEvents(e.ctx, lease.WorkItemID, lease.Attempt, []contracts.RunEvent{
		{Seq: 1, Time: e.now, Stream: "claude", Line: `{"type":"result","subtype":"error_max_turns","result":"No pude compilar."}`},
	}))
	e.fail(lease, "agent_delivery_invalid", "the agent did not create a new commit")

	view := e.get(idea.ID)
	assert.Equal(t, contracts.IdeaImplementationFailed, view.Status)
	assert.False(t, view.Archived, "a failure is not archived")
	assert.Contains(t, view.StatusReason, "agent_delivery_invalid")
	assert.Equal(t, first, view.LastRunID)
	run := e.run(first)
	assert.Equal(t, contracts.RunFailed, run.Status)
	assert.Equal(t, "agent_delivery_invalid", run.ErrorKind)
	reports, err := e.svc.ListReports(e.ctx, idea.ID)
	require.NoError(t, err)
	require.Len(t, reports, 1)
	assert.Equal(t, contracts.ReportFailed, reports[0].Outcome)
	assert.Contains(t, reports[0].ContentMD, "## Por qué falló")
	assert.Contains(t, reports[0].ContentMD, "No pude compilar.")
	assert.Equal(t, []string{idea.ID}, e.listIDs(contracts.IdeaFilter{Statuses: []string{contracts.IdeaImplementationFailed}}))

	// Retry: a new task, a new run; the idea is implementing again.
	e.now = e.now.Add(time.Second)
	retry := e.execute(idea.ID)
	assert.Equal(t, "forge/add_a_sub_function_2", retry.Branch, "the branch of the failed task is not reused")
	view = e.get(idea.ID)
	assert.Equal(t, contracts.IdeaImplementing, view.Status)
	second := view.LastRunID
	require.NotEqual(t, first, second)
	assert.Equal(t, 2, e.run(second).Round)

	// The agent wrote no report: the platform builds one.
	e.now = e.now.Add(time.Second)
	e.deliver(e.claimAgent(), map[string]any{"summary": "Sub added at last", "commit": "abc123def456", "files_changed": []string{"calc.go"}, "notes": "no tests"})
	view = e.get(idea.ID)
	assert.Equal(t, contracts.IdeaDelivered, view.Status)
	reports, err = e.svc.ListReports(e.ctx, idea.ID)
	require.NoError(t, err)
	require.Len(t, reports, 2)
	assert.Equal(t, second, reports[0].RunID, "newest first")
	assert.Equal(t, contracts.ReportDelivered, reports[0].Outcome)
	assert.Contains(t, reports[0].ContentMD, "Informe generado por la plataforma")
	assert.Contains(t, reports[0].ContentMD, "Sub added at last")
	assert.Contains(t, reports[0].ContentMD, "`calc.go`")
	assert.Equal(t, contracts.ReportFailed, reports[1].Outcome)
}

func TestImplementationWithoutHeartbeatFails(t *testing.T) {
	e := setupImpl(t)
	idea := e.approvedIdea("")
	e.execute(idea.ID)
	lease := e.claimAgent()
	runID := e.get(idea.ID).LastRunID

	require.NoError(t, e.svc.Reconcile(e.ctx))
	assert.Equal(t, contracts.RunRunning, e.run(runID).Status, "the lease is still valid")

	// The runner went silent well past its lease.
	e.now = lease.ExpiresAt.Add(10 * time.Minute)
	require.NoError(t, e.svc.Reconcile(e.ctx))
	run := e.run(runID)
	assert.Equal(t, contracts.RunFailed, run.Status)
	assert.Equal(t, "heartbeat_timeout", run.ErrorKind)
	view := e.get(idea.ID)
	assert.Equal(t, contracts.IdeaImplementationFailed, view.Status)
	assert.False(t, view.Archived)
	reports, err := e.svc.ListReports(e.ctx, idea.ID)
	require.NoError(t, err)
	require.Len(t, reports, 1)
	assert.Contains(t, reports[0].ContentMD, "El runner dejó de responder")

	// A late delivery does not make the idea delivered.
	e.deliver(lease, map[string]any{"summary": "late", "commit": "abc123def456"})
	assert.Equal(t, contracts.IdeaImplementationFailed, e.get(idea.ID).Status)
	assert.Equal(t, contracts.RunFailed, e.run(runID).Status)
}

func TestCancelQueuedImplementation(t *testing.T) {
	e := setupImpl(t)
	idea := e.approvedIdea("")
	e.execute(idea.ID)
	runID := e.get(idea.ID).LastRunID

	require.NoError(t, e.svc.CancelRun(e.ctx, runID))
	run := e.run(runID)
	assert.Equal(t, contracts.RunCancelled, run.Status)
	assert.Equal(t, "cancelled", run.ErrorKind)
	assert.Equal(t, contracts.IdeaImplementationFailed, e.get(idea.ID).Status)
	reports, err := e.svc.ListReports(e.ctx, idea.ID)
	require.NoError(t, err)
	require.Len(t, reports, 1)
	assert.True(t, strings.Contains(reports[0].ContentMD, "La ejecución se canceló"))
}

func TestImplementationIntegratesBeforeArchiving(t *testing.T) {
	e := setupImpl(t)
	spaces := space.New(e.pool, time.Now, nil)
	nb, err := spaces.Create(e.ctx, contracts.CreateSpaceRequest{ParentID: ptrTo(space.PersonalID), Type: "service", Name: "api"})
	require.NoError(t, err)
	_, err = spaces.AddRepository(e.ctx, nb.ID, contracts.AddRepositoryRequest{Role: "source", URL: "https://git.example.com/api.git", DefaultBranch: "trunk"})
	require.NoError(t, err)
	idea := e.approvedIdea(nb.ID)
	task := e.execute(idea.ID)
	runID := e.get(idea.ID).LastRunID

	e.deliver(e.claimAgent(), map[string]any{"summary": "Sub added", "commit": "abc123def456", "report_md": "## Resumen\n\nSub añadido."})
	got, err := e.tasks.Get(e.ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.TaskIntegrating, got.Status)
	assert.Equal(t, contracts.IdeaImplementing, e.get(idea.ID).Status, "the idea waits for the integration")
	assert.Equal(t, contracts.RunRunning, e.run(runID).Status)

	// The integration runs in phases: prepare rebases the delivery on the
	// base, which then advances to the candidate.
	integrate := func(want contracts.IntegrateSpec, out contracts.IntegrateOutput) {
		t.Helper()
		lease, err := e.queue.ClaimFor(e.ctx, "runner-1", append([]string{contracts.CapabilityIntegrate, contracts.CapabilityIntegrateChecked}, implementCaps...))
		require.NoError(t, err)
		require.Equal(t, contracts.KindIntegrate, lease.Kind)
		var action contracts.RunnerAction
		require.NoError(t, json.Unmarshal(lease.Payload, &action))
		assert.Equal(t, &want, action.Integrate)
		raw, err := json.Marshal(out)
		require.NoError(t, err)
		_, err = e.queue.Complete(e.ctx, work.ResultSubmission{
			WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt,
			InputGitCommit: lease.InputGitCommit, IdempotencyKey: "integrate-" + want.Phase, Output: raw,
		})
		require.NoError(t, err)
		require.NoError(t, e.tasks.ResultAccepted(e.ctx, lease.WorkItemID, raw))
		require.NoError(t, e.svc.ResultAccepted(e.ctx, lease.WorkItemID, raw))
	}
	integrate(contracts.IntegrateSpec{TargetBranch: "trunk", Commit: "abc123def456", Phase: contracts.IntegratePrepare},
		contracts.IntegrateOutput{Outcome: contracts.OutcomePrepared, Mode: contracts.IntegrateModeCommit, Branch: task.Branch, Commit: "fedcba9876543210", Commits: 1,
			Candidate: "fedcba9876543210", BaseTip: "0123456789ab"})
	assert.Equal(t, contracts.IdeaImplementing, e.get(idea.ID).Status, "the base has not advanced yet")
	integrate(contracts.IntegrateSpec{TargetBranch: "trunk", Commit: "fedcba9876543210", Phase: contracts.IntegrateAdvance, ExpectedBase: "0123456789ab", Candidate: "fedcba9876543210"},
		contracts.IntegrateOutput{Outcome: contracts.OutcomeIntegrated, Mode: contracts.IntegrateModeCommit, Branch: task.Branch, Commit: "fedcba9876543210", Commits: 1,
			Candidate: "fedcba9876543210", BaseTip: "fedcba9876543210"})

	view := e.get(idea.ID)
	assert.Equal(t, contracts.IdeaDelivered, view.Status)
	assert.True(t, view.Archived)
	run := e.run(runID)
	assert.Equal(t, contracts.RunSucceeded, run.Status)
	require.NotNil(t, run.Implementation)
	require.NotNil(t, run.Implementation.Integration)
	assert.Equal(t, contracts.IntegrateModeCommit, run.Implementation.Integration.Mode)
	report, err := e.svc.GetReport(e.ctx, run.Implementation.ReportID)
	require.NoError(t, err)
	assert.Contains(t, report.ContentMD, "integrado en trunk (local) como `fedcba9876`")
}

func TestImplementationIntegrationFailure(t *testing.T) {
	e := setupImpl(t)
	spaces := space.New(e.pool, time.Now, nil)
	nb, err := spaces.Create(e.ctx, contracts.CreateSpaceRequest{ParentID: ptrTo(space.PersonalID), Type: "service", Name: "api"})
	require.NoError(t, err)
	_, err = spaces.AddRepository(e.ctx, nb.ID, contracts.AddRepositoryRequest{Role: "source", URL: "https://git.example.com/api.git"})
	require.NoError(t, err)
	idea := e.approvedIdea(nb.ID)
	e.execute(idea.ID)

	// A runner whose origin is not the notebook source fails at once.
	e.fail(e.claimAgent(), "repo_mismatch", "origin https://git.example.com/other.git is not https://git.example.com/api.git")
	view := e.get(idea.ID)
	assert.Equal(t, contracts.IdeaImplementationFailed, view.Status)
	assert.Contains(t, view.StatusReason, "repo_mismatch")
}

func TestExecuteNamesTheBranchAfterTheProposalOrTheTitle(t *testing.T) {
	e := setupImpl(t)
	e.now = time.Date(2026, 10, 13, 12, 0, 0, 0, time.UTC)
	plan := func(title, proposedTitle, proposedBranch string) contracts.IdeaView {
		idea, err := e.svc.CreateIdea(e.ctx, contracts.CreateIdeaRequest{Title: title, Body: "Add a Sub function.", MaxRounds: 5})
		require.NoError(t, err)
		_, err = e.svc.StartRound(e.ctx, idea.ID, "", contracts.StartRoundRequest{})
		require.NoError(t, err)
		lease, _ := e.claim(contracts.KindPlan)
		out := planOutput("s1", contracts.PlanReady)
		out.Result.ProposedTitle = proposedTitle
		out.Result.ProposedBranch = proposedBranch
		e.publish(lease, out)
		require.NoError(t, e.svc.Approve(e.ctx, idea.ID, 1))
		return idea
	}

	// Without a proposal: the title, cut at 40 and dated.
	idea := plan("Añadir exportación CSV al informe de costes por cuaderno y por runner", "", "")
	assert.Equal(t, "forge/anadir_exportacion_csv_al_informe_de_20261013", e.execute(idea.ID).Branch)

	// The proposal wins; it is stored as a slug.
	idea = plan("cosa", "  Exportar costes a CSV ", "Exportar costes CSV")
	p := e.get(idea.ID).Plans[0]
	assert.Equal(t, "Exportar costes a CSV", p.ProposedTitle)
	assert.Equal(t, "exportar_costes_csv", p.ProposedBranch)
	assert.Equal(t, "forge/exportar_costes_csv", e.execute(idea.ID).Branch)

	// A proposal without a slug falls back to the title, and a title without
	// one to the task id.
	idea = plan("Mejora de nombres de rama", "", "¿¡!?")
	assert.Equal(t, "forge/mejora_de_nombres_de_rama", e.execute(idea.ID).Branch)
	idea = plan("¿¡!?", "", "")
	task := e.execute(idea.ID)
	assert.Equal(t, "forge/"+task.ID, task.Branch)
}
