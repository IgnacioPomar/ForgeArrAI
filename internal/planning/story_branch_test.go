package planning_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/internal/planning"
	"dor/internal/space"
	"dor/internal/store/db"
	"dor/internal/work"
	"dor/pkg/contracts"
)

// codeNotebook is a notebook whose primary source repository has branch as
// its default.
func (e *implEnv) codeNotebook(name, branch string) string {
	e.t.Helper()
	spaces := space.New(e.pool, time.Now, nil)
	nb, err := spaces.Create(e.ctx, contracts.CreateSpaceRequest{ParentID: ptrTo(space.PersonalID), Type: "service", Name: name})
	require.NoError(e.t, err)
	_, err = spaces.AddRepository(e.ctx, nb.ID, contracts.AddRepositoryRequest{Role: "source", URL: "https://git.example.com/" + name + ".git", DefaultBranch: branch})
	require.NoError(e.t, err)
	return nb.ID
}

func (e *implEnv) storyBranches(storyID string) []db.StoryBranch {
	e.t.Helper()
	rows, err := db.New(e.pool).ListStoryBranches(e.ctx, storyID)
	require.NoError(e.t, err)
	return rows
}

// A code idea runs with a branch of its own, reserved when it is executed
// and created by the runner from the target branch, whatever its name. The
// task does not integrate by itself.
func TestExecuteReservesTheStoryBranchForTheTarget(t *testing.T) {
	for _, target := range []string{"main", "master", "production"} {
		t.Run(target, func(t *testing.T) {
			e := setupImpl(t)
			story := e.approvedStory(e.codeNotebook("api", target))
			execution := e.execute(story.ID)

			assert.Equal(t, contracts.LifecycleStoryBranchV1, execution.Lifecycle)
			require.NotEmpty(t, execution.StoryBranchID)
			assert.Empty(t, execution.StoryBaseSHA, "the runner has not created it yet")
			assert.False(t, execution.UrgentSkipPublishChecks)
			for _, s := range execution.Flow.Steps {
				assert.NotEqual(t, "integrate", s.Kind, "the task does not integrate by itself")
			}

			rows := e.storyBranches(story.ID)
			require.Len(t, rows, 1)
			assert.Equal(t, execution.StoryBranchID, rows[0].ID)
			assert.Equal(t, execution.ID, rows[0].ExecutionID)
			assert.Equal(t, execution.Branch, rows[0].Name)
			assert.Equal(t, target, rows[0].Target)
			assert.EqualValues(t, 1, rows[0].Generation)
			assert.Equal(t, contracts.StoryBranchActive, rows[0].Status)
			assert.Empty(t, rows[0].BaseSha)

			// The runner is told to create it from the target.
			lease := e.claimAgent()
			var action contracts.RunnerAction
			require.NoError(t, json.Unmarshal(lease.Payload, &action))
			require.NotNil(t, action.Workspace)
			assert.True(t, action.Workspace.StoryBranch)
			assert.Equal(t, target, action.Workspace.BaseRef)
			assert.Equal(t, execution.Branch, action.Workspace.Branch)
		})
	}
}

// The branch the runner reports (it may have been suffixed) is the one the
// task and the store go on with, together with the exact commit of the
// target; the idea is then ready to integrate on its branch: nothing is merged
// and the idea is not archived.
func TestTheStoryBranchReportedByTheRunnerIsRecorded(t *testing.T) {
	e := setupImpl(t)
	story := e.approvedStory(e.codeNotebook("api", "master"))
	execution := e.execute(story.ID)

	lease := e.claimAgent()
	h, err := json.Marshal(map[string]any{"summary": "Sub added", "commit": "abc123def456", "report_md": "## Resumen\n\nSub añadido."})
	require.NoError(t, err)
	raw, err := json.Marshal(contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: "abc123def456", SessionID: "sess", Handoff: h,
		StoryBranch: &contracts.StoryBranchCreated{Name: execution.Branch + "_2", Target: "master", BaseSHA: "0123456789ab"}})
	require.NoError(t, err)
	_, err = e.queue.Complete(e.ctx, work.ResultSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt,
		InputGitCommit: lease.InputGitCommit, IdempotencyKey: "k", Output: raw})
	require.NoError(t, err)
	require.NoError(t, e.executions.ResultAccepted(e.ctx, lease.WorkItemID, raw))
	require.NoError(t, e.svc.ResultAccepted(e.ctx, lease.WorkItemID, raw))

	rows := e.storyBranches(story.ID)
	require.Len(t, rows, 1)
	assert.Equal(t, execution.Branch+"_2", rows[0].Name)
	assert.Equal(t, "master", rows[0].Target)
	assert.Equal(t, "0123456789ab", rows[0].BaseSha)
	assert.Equal(t, "abc123def456", rows[0].TipSha, "a task without units works on the branch of the idea itself: finalized at its last commit")
	assert.Equal(t, contracts.StoryBranchReady, rows[0].Status)

	got, err := e.executions.Get(e.ctx, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, execution.Branch+"_2", got.Branch)
	assert.Equal(t, "0123456789ab", got.StoryBaseSHA)
	assert.Equal(t, contracts.ExecutionDelivered, got.Status, "no integration step is left to run")
	ready := e.get(story.ID)
	assert.Equal(t, contracts.StoryReadyToIntegrate, ready.Status)
	assert.False(t, ready.Archived, "it is archived when it is integrated")
}

// The service records the same report twice without harm and refuses a
// different one.
func TestRecordStoryBranchIsIdempotent(t *testing.T) {
	e := setupImpl(t)
	execution := e.execute(e.approvedStory(e.codeNotebook("api", "main")).ID)
	created := contracts.StoryBranchCreated{Name: execution.Branch, Target: "main", BaseSHA: "0123456789ab"}
	require.NoError(t, e.svc.RecordStoryBranch(e.ctx, execution.StoryBranchID, created))
	require.NoError(t, e.svc.RecordStoryBranch(e.ctx, execution.StoryBranchID, created))
	created.BaseSHA = "ffffffffffff"
	assert.Error(t, e.svc.RecordStoryBranch(e.ctx, execution.StoryBranchID, created))
}

// Executing again after a failure opens the next generation under a name
// that is not taken; the earlier branch is superseded and kept.
func TestExecutingAgainOpensTheNextGeneration(t *testing.T) {
	e := setupImpl(t)
	story := e.approvedStory(e.codeNotebook("api", "main"))
	first := e.execute(story.ID)
	e.fail(e.claimAgent(), "repo_mismatch", "origin is not the source")
	require.Equal(t, contracts.StoryImplementationFailed, e.get(story.ID).Status)

	second := e.execute(story.ID)
	assert.NotEqual(t, first.Branch, second.Branch)
	assert.Equal(t, first.Branch+"_2", second.Branch)
	rows := e.storyBranches(story.ID)
	require.Len(t, rows, 2)
	assert.EqualValues(t, 1, rows[0].Generation)
	assert.Equal(t, contracts.StoryBranchSuperseded, rows[0].Status)
	assert.EqualValues(t, 2, rows[1].Generation)
	assert.Equal(t, contracts.StoryBranchActive, rows[1].Status)
	assert.Equal(t, second.StoryBranchID, rows[1].ID)

	// Another idea with the same title does not take the name either.
	other := e.approvedStory(e.codeNotebook("web", "main"))
	third := e.execute(other.ID)
	assert.NotEqual(t, first.Branch, third.Branch)
	assert.NotEqual(t, second.Branch, third.Branch)
}

// The urgency chosen at execution is in the task with who and when, and in
// the history of the switch.
func TestExecuteWithUrgentSkipRecordsIt(t *testing.T) {
	e := setupImpl(t)
	story := e.approvedStory(e.codeNotebook("api", "main"))
	execution, err := e.svc.Execute(e.ctx, story.ID, contracts.ExecuteRequest{Model: "claude-haiku-5-5", UrgentSkipPublishChecks: true})
	require.NoError(t, err)
	assert.True(t, execution.UrgentSkipPublishChecks)
	assert.Equal(t, "api", execution.UrgentSkipBy)
	require.NotNil(t, execution.UrgentSkipAt)

	history, err := db.New(e.pool).ListExecutionUrgentSkips(e.ctx, execution.ID)
	require.NoError(t, err)
	require.Len(t, history, 1)
	assert.True(t, history[0].Enabled)
	assert.Equal(t, "api", history[0].Actor)
}

// An idea without code keeps the legacy lifecycle, has no branch to
// reserve and cannot switch off checks of units it does not publish.
func TestAnStoryWithoutCodeKeepsTheLegacyLifecycle(t *testing.T) {
	e := setupImpl(t)
	story := e.approvedStory("")
	execution := e.execute(story.ID)
	assert.Equal(t, contracts.LifecycleLegacyIntegrate, execution.Lifecycle)
	assert.Empty(t, execution.StoryBranchID)
	assert.Empty(t, e.storyBranches(story.ID))

	other := e.approvedStory("")
	_, err := e.svc.Execute(e.ctx, other.ID, contracts.ExecuteRequest{Model: "claude-haiku-5-5", UrgentSkipPublishChecks: true})
	assert.ErrorIs(t, err, planning.ErrInvalid)
	assert.Empty(t, e.storyBranches(other.ID))
}

// approvedTasksStory is an approved idea of spaceID whose plan has two units.
func (e *implEnv) approvedTasksStory(spaceID string) contracts.StoryView {
	e.t.Helper()
	story, err := e.svc.CreateStory(e.ctx, contracts.CreateStoryRequest{Body: "Add Sub and a CLI.", SpaceID: spaceID, MaxRounds: 5})
	require.NoError(e.t, err)
	_, err = e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(e.t, err)
	lease, _ := e.claim(contracts.KindPlan)
	out := planOutput("s1", contracts.PlanReady)
	out.Result.Tasks = []contracts.PlanTask{planTask("sub", "Add Sub"), planTask("cli", "Add the CLI")}
	e.publish(lease, out)
	require.NoError(e.t, e.svc.Approve(e.ctx, story.ID, 1))
	return story
}

// Each unit works on a branch of its own that the runner creates from the
// published tip of the idea and reports; it is recorded in unit_branches,
// then the unit is published and the next one is told to start where it
// was published, not from the commits of the previous unit.
func TestTheTaskBranchReportedByTheRunnerIsRecorded(t *testing.T) {
	e := setupImpl(t)
	execution := e.execute(e.approvedTasksStory(e.codeNotebook("api", "main")).ID)
	require.Len(t, execution.Tasks, 2)

	lease := e.claimAgent()
	var action contracts.RunnerAction
	require.NoError(t, json.Unmarshal(lease.Payload, &action))
	require.NotNil(t, action.Workspace.Task)
	assert.Equal(t, contracts.WorkspaceTask{Index: 1, ID: "sub"}, *action.Workspace.Task, "the branch of the idea does not exist yet")

	const base, branch = "0123456789ab", "agent_20261015T080000"
	h, err := json.Marshal(map[string]any{"summary": "Sub added", "commit": "abc123def456", "report_md": "## Resumen\n\nSub."})
	require.NoError(t, err)
	raw, err := json.Marshal(contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: "abc123def456", SessionID: "sess", Handoff: h, TaskBase: base,
		StoryBranch: &contracts.StoryBranchCreated{Name: execution.Branch, Target: "main", BaseSHA: base},
		TaskBranch:  &contracts.TaskBranchCreated{Name: branch, BaseSHA: base}})
	require.NoError(t, err)
	_, err = e.queue.Complete(e.ctx, work.ResultSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt,
		InputGitCommit: lease.InputGitCommit, IdempotencyKey: "k", Output: raw})
	require.NoError(t, err)
	require.NoError(t, e.executions.ResultAccepted(e.ctx, lease.WorkItemID, raw))
	require.NoError(t, e.svc.ResultAccepted(e.ctx, lease.WorkItemID, raw))

	rows, err := db.New(e.pool).ListExecutionTaskBranches(e.ctx, execution.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, execution.StoryBranchID, rows[0].StoryBranchID)
	assert.Equal(t, "sub", rows[0].TaskID)
	assert.Equal(t, branch, rows[0].Name)
	assert.Equal(t, base, rows[0].BaseSha)
	assert.Equal(t, contracts.TaskBranchActive, rows[0].Status)

	got, err := e.executions.Get(e.ctx, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, branch, got.Tasks[0].TaskBranch)
	assert.Equal(t, base, got.StoryTipSHA, "nothing is published yet")

	// The unit is published under the lease of the branch of the idea: the
	// store records the new tip of the idea and the outcome of the unit.
	const squash = "5ba5bed5ba5b"
	prepare, spec := e.claimPublish()
	require.Equal(t, contracts.PublishPrepare, spec.Phase)
	assert.Equal(t, spec.OperationID, e.storyBranches(execution.StoryID)[0].LeaseOwner, "the publication holds the branch of the idea")
	e.complete(prepare, contracts.PublishTaskOutput{Outcome: contracts.OutcomePrepared, Candidate: squash, CandidateTree: "7ree", StoryTip: base})
	advance, adv := e.claimPublish()
	require.Equal(t, contracts.PublishAdvance, adv.Phase)
	e.complete(advance, contracts.PublishTaskOutput{Outcome: contracts.OutcomePublished, Candidate: squash, CandidateTree: "7ree", StoryTip: squash})

	ib := e.storyBranches(execution.StoryID)[0]
	assert.Equal(t, squash, ib.TipSha)
	assert.Equal(t, base, ib.BaseSha)
	assert.Empty(t, ib.LeaseOwner, "the lease is given back")
	rows, err = db.New(e.pool).ListExecutionTaskBranches(e.ctx, execution.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, contracts.TaskBranchPublished, rows[0].Status)
	assert.Equal(t, "abc123def456", rows[0].TipSha, "the private tip of the unit")
	assert.Equal(t, squash, rows[0].SquashCommit)
	assert.Equal(t, "refs/forge/stories/"+execution.StoryID+"/tasks/"+spec.OperationID, rows[0].PrivateRef)

	next := e.claimAgent()
	require.NoError(t, json.Unmarshal(next.Payload, &action))
	require.NotNil(t, action.Workspace.Task)
	assert.Equal(t, contracts.WorkspaceTask{Index: 2, ID: "cli", Base: squash}, *action.Workspace.Task, "the next unit starts where the first was published")
	assert.Equal(t, squash, action.Agent.TaskBase)

	// Repeating the report is harmless; another unit on that branch is not.
	created := contracts.TaskBranchCreated{Name: branch, BaseSHA: base}
	require.NoError(t, e.svc.RecordTaskBranch(e.ctx, execution.StoryBranchID, execution.ID, "sub", created))
	assert.Error(t, e.svc.RecordTaskBranch(e.ctx, execution.StoryBranchID, execution.ID, "cli", created))
	rows, err = db.New(e.pool).ListExecutionTaskBranches(e.ctx, execution.ID)
	require.NoError(t, err)
	assert.Len(t, rows, 1)
}

// publishCaps can run the publication of a unit.
var publishCaps = append([]string{contracts.CapabilityStoryBranches}, implementCaps...)

// claimPublish leases the next phase of the publication of a unit as the
// runner that holds the branches of the task would.
func (e *implEnv) claimPublish() (*work.Lease, contracts.PublishTaskSpec) {
	e.t.Helper()
	lease, err := e.queue.ClaimFor(e.ctx, "runner-1", publishCaps)
	require.NoError(e.t, err)
	require.Equal(e.t, contracts.KindPublishTask, lease.Kind)
	var action contracts.RunnerAction
	require.NoError(e.t, json.Unmarshal(lease.Payload, &action))
	require.NotNil(e.t, action.PublishTask)
	return lease, *action.PublishTask
}

// complete publishes output for lease and notifies the circuit, then
// planning, like the server does.
func (e *implEnv) complete(lease *work.Lease, output any) {
	e.t.Helper()
	raw, err := json.Marshal(output)
	require.NoError(e.t, err)
	_, err = e.queue.Complete(e.ctx, work.ResultSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt,
		InputGitCommit: lease.InputGitCommit, IdempotencyKey: lease.WorkItemID, Output: raw})
	require.NoError(e.t, err)
	require.NoError(e.t, e.executions.ResultAccepted(e.ctx, lease.WorkItemID, raw))
	require.NoError(e.t, e.svc.ResultAccepted(e.ctx, lease.WorkItemID, raw))
}

// deliverFirstTask delivers commit as the first unit of task, on its branch
// started at base, the tip of the target.
func (e *implEnv) deliverFirstTask(execution contracts.ExecutionView, commit, base string) {
	e.t.Helper()
	lease := e.claimAgent()
	h, err := json.Marshal(map[string]any{"summary": "Sub added", "commit": commit})
	require.NoError(e.t, err)
	e.complete(lease, contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: commit, SessionID: "sess", Handoff: h, TaskBase: base,
		StoryBranch: &contracts.StoryBranchCreated{Name: execution.Branch, Target: "main", BaseSHA: base},
		TaskBranch:  &contracts.TaskBranchCreated{Name: "agent_20261015T080000", BaseSHA: base}})
}

// While another operation holds the branch of the idea the unit is not
// published: the task, and so the idea, wait for a person, and nothing is
// queued. Once the lease is free a retry publishes it.
func TestPublicationWaitsWhileAnotherOperationHoldsTheStoryBranch(t *testing.T) {
	e := setupImpl(t)
	story := e.approvedTasksStory(e.codeNotebook("api", "main"))
	execution := e.execute(story.ID)
	q := db.New(e.pool)
	later := e.now.Add(time.Hour)
	rows, err := q.AcquireStoryBranchLease(e.ctx, db.AcquireStoryBranchLeaseParams{ID: execution.StoryBranchID, Owner: "integration:IO-1", ExpiresAt: &later, Now: e.now})
	require.NoError(t, err)
	require.EqualValues(t, 1, rows)

	e.deliverFirstTask(execution, "abc123def456", "0123456789ab")
	got, err := e.executions.Get(e.ctx, execution.ID)
	require.NoError(t, err)
	require.Equal(t, contracts.ExecutionWaitingHuman, got.Status)
	assert.Contains(t, got.Pause.Message, "is held by another operation")
	assert.Equal(t, contracts.StoryPaused, e.get(story.ID).Status)
	_, err = e.queue.ClaimFor(e.ctx, "runner-1", publishCaps)
	require.ErrorIs(t, err, work.ErrNoWork)
	assert.Equal(t, "integration:IO-1", e.storyBranches(story.ID)[0].LeaseOwner, "the lease of the other operation is left alone")

	require.NoError(t, q.ReleaseStoryBranchLease(e.ctx, db.ReleaseStoryBranchLeaseParams{ID: execution.StoryBranchID, Owner: "integration:IO-1", Now: e.now}))
	_, err = e.executions.Respond(e.ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionRetry})
	require.NoError(t, err)
	require.NoError(t, e.svc.ExecutionChanged(e.ctx, execution.ID))
	assert.Equal(t, contracts.StoryImplementing, e.get(story.ID).Status)
	_, spec := e.claimPublish()
	assert.Equal(t, contracts.PublishPrepare, spec.Phase)
	assert.Equal(t, spec.OperationID, e.storyBranches(story.ID)[0].LeaseOwner)
}

// Recording a publication again is harmless; one from a tip the branch of
// the idea is not recorded at is refused, and so is a unit branch that is
// not recorded.
func TestRecordTaskPublicationIsACompareAndSwap(t *testing.T) {
	e := setupImpl(t)
	execution := e.execute(e.approvedTasksStory(e.codeNotebook("api", "main")).ID)
	e.deliverFirstTask(execution, "abc123def456", "0123456789ab")
	p := circuit.PublishedTask{StoryBranchID: execution.StoryBranchID, ExecutionID: execution.ID, TaskID: "sub", TaskBranch: "agent_20261015T080000", OperationID: "PU-1",
		Outcome: contracts.OutcomePublished, ExpectedTip: "0123456789ab", Commit: "5ba5bed5ba5b", SourceTip: "abc123def456", PrivateRef: "refs/forge/ideas/I/units/PU-1"}
	require.NoError(t, e.svc.RecordTaskPublication(e.ctx, p))
	require.NoError(t, e.svc.RecordTaskPublication(e.ctx, p), "recorded again")
	assert.Equal(t, "5ba5bed5ba5b", e.storyBranches(execution.StoryID)[0].TipSha)

	other := p
	other.Commit = "0ther0ther00"
	assert.ErrorContains(t, e.svc.RecordTaskPublication(e.ctx, other), "is recorded at 5ba5bed5ba5b, not at 0123456789ab")
	unknown := p
	unknown.TaskID = "cli"
	assert.ErrorContains(t, e.svc.RecordTaskPublication(e.ctx, unknown), "is not recorded")
	assert.Equal(t, "5ba5bed5ba5b", e.storyBranches(execution.StoryID)[0].TipSha)

	none := p
	none.Outcome, none.Commit = contracts.OutcomeNoChanges, ""
	require.NoError(t, e.svc.RecordTaskPublication(e.ctx, none))
	rows, err := db.New(e.pool).ListExecutionTaskBranches(e.ctx, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.TaskBranchNoChanges, rows[0].Status)
}

// publishTask takes the unit in flight through its publication: the squash
// has the tree 7ree and the idea moves from tip to it.
func (e *implEnv) publishTask(tip, squash string) {
	e.t.Helper()
	prepare, spec := e.claimPublish()
	require.Equal(e.t, contracts.PublishPrepare, spec.Phase)
	e.complete(prepare, contracts.PublishTaskOutput{Outcome: contracts.OutcomePrepared, Candidate: squash, CandidateTree: "7ree", StoryTip: tip})
	advance, adv := e.claimPublish()
	require.Equal(e.t, contracts.PublishAdvance, adv.Phase)
	e.complete(advance, contracts.PublishTaskOutput{Outcome: contracts.OutcomePublished, Candidate: squash, CandidateTree: "7ree", StoryTip: squash})
}

// Once its last unit is published the idea is finalized on its branch: it is
// ready to integrate, not delivered, and it stays in the list because
// nothing was merged into the target. The branch is ready at the tip of the
// last squash, the report tells so, and the plan cannot be executed again.
func TestTheStoryIsReadyToIntegrateAfterItsLastTask(t *testing.T) {
	e := setupImpl(t)
	story := e.approvedTasksStory(e.codeNotebook("api", "main"))
	execution := e.execute(story.ID)
	const base, first, second = "0123456789ab", "5ba5bed5ba5b", "5ec0ndsqua5h"

	e.deliverFirstTask(execution, "abc123def456", base)
	e.publishTask(base, first)
	assert.Equal(t, contracts.StoryImplementing, e.get(story.ID).Status)

	h, err := json.Marshal(map[string]any{"summary": "CLI added", "commit": "def456abc123", "report_md": "## Resumen\n\nCLI."})
	require.NoError(t, err)
	e.complete(e.claimAgent(), contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: "def456abc123", SessionID: "sess2", Handoff: h, TaskBase: first,
		TaskBranch: &contracts.TaskBranchCreated{Name: "agent_20261015T080001", BaseSHA: first}})
	e.publishTask(first, second)

	view := e.get(story.ID)
	assert.Equal(t, contracts.StoryReadyToIntegrate, view.Status)
	assert.False(t, view.Archived, "it is archived when it is integrated")
	got, err := e.executions.Get(e.ctx, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionDelivered, got.Status)
	assert.Equal(t, second, got.StoryTipSHA)
	require.NotNil(t, got.Finalization)
	assert.Equal(t, contracts.FinalizationDone, got.Finalization.Phase)

	ib := e.storyBranches(story.ID)[0]
	assert.Equal(t, contracts.StoryBranchReady, ib.Status)
	assert.Equal(t, second, ib.TipSha)
	assert.Equal(t, base, ib.BaseSha)
	assert.Empty(t, ib.LeaseOwner)

	reports, err := e.svc.ListReports(e.ctx, story.ID)
	require.NoError(t, err)
	require.Len(t, reports, 1)
	assert.Equal(t, contracts.ReportDelivered, reports[0].Outcome)
	md := reports[0].ContentMD
	assert.Contains(t, md, "cada una se publicó en la rama de la idea `"+execution.Branch+"` como un commit (squash)")
	assert.Contains(t, md, "queda lista para integrar: main no se ha tocado")
	assert.Contains(t, md, "- Commit en la idea: `"+first[:10]+"`")
	assert.Contains(t, md, "- Commit en la idea: `"+second[:10]+"`")
	assert.Contains(t, md, "- Rama de la idea: `"+execution.Branch+"` (punta `"+second+"`)")
	assert.Contains(t, md, "- Integración: pendiente")

	_, err = e.svc.Execute(e.ctx, story.ID, contracts.ExecuteRequest{Model: "claude-haiku-5-5"})
	assert.ErrorIs(t, err, planning.ErrConflict)
	assert.ErrorContains(t, err, "already implemented on its branch")
}

// The branch of a Task with Subtasks is recorded once (kind task); a Subtask
// published into it moves its tip and not the branch of the story; the merge
// of the Task moves the story with compare-and-swap and keeps the Task as
// published. A Subtask branch keeps the Task it belongs to.
func TestTheBranchOfATaskWithSubtasksIsRecordedPublishedAndMerged(t *testing.T) {
	e := setupImpl(t)
	execution := e.execute(e.approvedTasksStory(e.codeNotebook("api", "main")).ID)
	e.deliverFirstTask(execution, "abc123def456", "0123456789ab")
	rows, err := db.New(e.pool).ListExecutionTaskBranches(e.ctx, execution.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "leaf", rows[0].Kind)

	parent := circuit.ParentBranch{StoryBranchID: execution.StoryBranchID, ExecutionID: execution.ID, TaskID: "api", Name: "forge/the_idea-task-api", BaseSHA: "0123456789ab"}
	require.NoError(t, e.svc.RecordParentBranch(e.ctx, parent))
	require.NoError(t, e.svc.RecordParentBranch(e.ctx, parent), "recorded again")
	other := parent
	other.BaseSHA = "ffffffffffff"
	assert.Error(t, e.svc.RecordParentBranch(e.ctx, other))
	require.NoError(t, e.svc.RecordTaskBranch(e.ctx, execution.StoryBranchID, execution.ID, "sub-2", contracts.TaskBranchCreated{Name: "agent_20261015T090000", BaseSHA: "0123456789ab", ParentTaskID: "api"}))

	sub := circuit.PublishedTask{StoryBranchID: execution.StoryBranchID, ExecutionID: execution.ID, TaskID: "sub-2", TaskBranch: "agent_20261015T090000", OperationID: "PU-2",
		Outcome: contracts.OutcomePublished, ExpectedTip: "0123456789ab", Commit: "5ca5bed5ca5b", SourceTip: "abc123def456", PrivateRef: "refs/forge/stories/I/tasks/PU-2", IntoBranch: parent.Name}
	require.NoError(t, e.svc.RecordTaskPublication(e.ctx, sub))
	assert.Equal(t, "0123456789ab", e.storyBranches(execution.StoryID)[0].TipSha, "the story did not move")
	byName := func() map[string]db.TaskBranch {
		rows, err := db.New(e.pool).ListExecutionTaskBranches(e.ctx, execution.ID)
		require.NoError(t, err)
		out := map[string]db.TaskBranch{}
		for _, r := range rows {
			out[r.Name] = r
		}
		return out
	}
	rowsByName := byName()
	assert.Equal(t, "5ca5bed5ca5b", rowsByName[parent.Name].TipSha, "the branch of the Task moved")
	assert.Equal(t, "task", rowsByName[parent.Name].Kind)
	assert.Equal(t, "api", rowsByName["agent_20261015T090000"].ParentTaskID)
	assert.Equal(t, contracts.TaskBranchPublished, rowsByName["agent_20261015T090000"].Status)

	merge := circuit.PublishedTask{StoryBranchID: execution.StoryBranchID, ExecutionID: execution.ID, TaskID: "api", TaskBranch: parent.Name, OperationID: "MT-1",
		Outcome: contracts.OutcomePublished, ExpectedTip: "0123456789ab", Commit: "3e3e3e3e3e3e", SourceTip: "5ca5bed5ca5b", PrivateRef: "refs/forge/stories/I/tasks/MT-1"}
	require.NoError(t, e.svc.RecordTaskPublication(e.ctx, merge))
	require.NoError(t, e.svc.RecordTaskPublication(e.ctx, merge), "recorded again")
	assert.Equal(t, "3e3e3e3e3e3e", e.storyBranches(execution.StoryID)[0].TipSha)
	assert.Equal(t, contracts.TaskBranchPublished, byName()[parent.Name].Status)
	stale := merge
	stale.Commit = "0ther0ther00"
	assert.ErrorContains(t, e.svc.RecordTaskPublication(e.ctx, stale), "is recorded at 3e3e3e3e3e3e, not at 0123456789ab")
}
