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

func (e *implEnv) ideaBranches(ideaID string) []db.StoryBranch {
	e.t.Helper()
	rows, err := db.New(e.pool).ListStoryBranches(e.ctx, ideaID)
	require.NoError(e.t, err)
	return rows
}

// A code idea runs with a branch of its own, reserved when it is executed
// and created by the runner from the target branch, whatever its name. The
// task does not integrate by itself.
func TestExecuteReservesTheIdeaBranchForTheTarget(t *testing.T) {
	for _, target := range []string{"main", "master", "production"} {
		t.Run(target, func(t *testing.T) {
			e := setupImpl(t)
			idea := e.approvedIdea(e.codeNotebook("api", target))
			task := e.execute(idea.ID)

			assert.Equal(t, contracts.LifecycleIdeaBranchV1, task.Lifecycle)
			require.NotEmpty(t, task.IdeaBranchID)
			assert.Empty(t, task.IdeaBaseSHA, "the runner has not created it yet")
			assert.False(t, task.UrgentSkipPublishChecks)
			for _, s := range task.Flow.Steps {
				assert.NotEqual(t, "integrate", s.Kind, "the task does not integrate by itself")
			}

			rows := e.ideaBranches(idea.ID)
			require.Len(t, rows, 1)
			assert.Equal(t, task.IdeaBranchID, rows[0].ID)
			assert.Equal(t, task.ID, rows[0].ExecutionID)
			assert.Equal(t, task.Branch, rows[0].Name)
			assert.Equal(t, target, rows[0].Target)
			assert.EqualValues(t, 1, rows[0].Generation)
			assert.Equal(t, contracts.IdeaBranchActive, rows[0].Status)
			assert.Empty(t, rows[0].BaseSha)

			// The runner is told to create it from the target.
			lease := e.claimAgent()
			var action contracts.RunnerAction
			require.NoError(t, json.Unmarshal(lease.Payload, &action))
			require.NotNil(t, action.Workspace)
			assert.True(t, action.Workspace.IdeaBranch)
			assert.Equal(t, target, action.Workspace.BaseRef)
			assert.Equal(t, task.Branch, action.Workspace.Branch)
		})
	}
}

// The branch the runner reports (it may have been suffixed) is the one the
// task and the store go on with, together with the exact commit of the
// target; the idea is then ready to integrate on its branch: nothing is merged
// and the idea is not archived.
func TestTheIdeaBranchReportedByTheRunnerIsRecorded(t *testing.T) {
	e := setupImpl(t)
	idea := e.approvedIdea(e.codeNotebook("api", "master"))
	task := e.execute(idea.ID)

	lease := e.claimAgent()
	h, err := json.Marshal(map[string]any{"summary": "Sub added", "commit": "abc123def456", "report_md": "## Resumen\n\nSub añadido."})
	require.NoError(t, err)
	raw, err := json.Marshal(contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: "abc123def456", SessionID: "sess", Handoff: h,
		IdeaBranch: &contracts.IdeaBranchCreated{Name: task.Branch + "_2", Target: "master", BaseSHA: "0123456789ab"}})
	require.NoError(t, err)
	_, err = e.queue.Complete(e.ctx, work.ResultSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt,
		InputGitCommit: lease.InputGitCommit, IdempotencyKey: "k", Output: raw})
	require.NoError(t, err)
	require.NoError(t, e.tasks.ResultAccepted(e.ctx, lease.WorkItemID, raw))
	require.NoError(t, e.svc.ResultAccepted(e.ctx, lease.WorkItemID, raw))

	rows := e.ideaBranches(idea.ID)
	require.Len(t, rows, 1)
	assert.Equal(t, task.Branch+"_2", rows[0].Name)
	assert.Equal(t, "master", rows[0].Target)
	assert.Equal(t, "0123456789ab", rows[0].BaseSha)
	assert.Equal(t, "abc123def456", rows[0].TipSha, "a task without units works on the branch of the idea itself: finalized at its last commit")
	assert.Equal(t, contracts.IdeaBranchReady, rows[0].Status)

	got, err := e.tasks.Get(e.ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, task.Branch+"_2", got.Branch)
	assert.Equal(t, "0123456789ab", got.IdeaBaseSHA)
	assert.Equal(t, contracts.TaskDelivered, got.Status, "no integration step is left to run")
	ready := e.get(idea.ID)
	assert.Equal(t, contracts.IdeaReadyToIntegrate, ready.Status)
	assert.False(t, ready.Archived, "it is archived when it is integrated")
}

// The service records the same report twice without harm and refuses a
// different one.
func TestRecordIdeaBranchIsIdempotent(t *testing.T) {
	e := setupImpl(t)
	task := e.execute(e.approvedIdea(e.codeNotebook("api", "main")).ID)
	created := contracts.IdeaBranchCreated{Name: task.Branch, Target: "main", BaseSHA: "0123456789ab"}
	require.NoError(t, e.svc.RecordIdeaBranch(e.ctx, task.IdeaBranchID, created))
	require.NoError(t, e.svc.RecordIdeaBranch(e.ctx, task.IdeaBranchID, created))
	created.BaseSHA = "ffffffffffff"
	assert.Error(t, e.svc.RecordIdeaBranch(e.ctx, task.IdeaBranchID, created))
}

// Executing again after a failure opens the next generation under a name
// that is not taken; the earlier branch is superseded and kept.
func TestExecutingAgainOpensTheNextGeneration(t *testing.T) {
	e := setupImpl(t)
	idea := e.approvedIdea(e.codeNotebook("api", "main"))
	first := e.execute(idea.ID)
	e.fail(e.claimAgent(), "repo_mismatch", "origin is not the source")
	require.Equal(t, contracts.IdeaImplementationFailed, e.get(idea.ID).Status)

	second := e.execute(idea.ID)
	assert.NotEqual(t, first.Branch, second.Branch)
	assert.Equal(t, first.Branch+"_2", second.Branch)
	rows := e.ideaBranches(idea.ID)
	require.Len(t, rows, 2)
	assert.EqualValues(t, 1, rows[0].Generation)
	assert.Equal(t, contracts.IdeaBranchSuperseded, rows[0].Status)
	assert.EqualValues(t, 2, rows[1].Generation)
	assert.Equal(t, contracts.IdeaBranchActive, rows[1].Status)
	assert.Equal(t, second.IdeaBranchID, rows[1].ID)

	// Another idea with the same title does not take the name either.
	other := e.approvedIdea(e.codeNotebook("web", "main"))
	third := e.execute(other.ID)
	assert.NotEqual(t, first.Branch, third.Branch)
	assert.NotEqual(t, second.Branch, third.Branch)
}

// The urgency chosen at execution is in the task with who and when, and in
// the history of the switch.
func TestExecuteWithUrgentSkipRecordsIt(t *testing.T) {
	e := setupImpl(t)
	idea := e.approvedIdea(e.codeNotebook("api", "main"))
	task, err := e.svc.Execute(e.ctx, idea.ID, contracts.ExecuteRequest{Model: "claude-haiku-5-5", UrgentSkipPublishChecks: true})
	require.NoError(t, err)
	assert.True(t, task.UrgentSkipPublishChecks)
	assert.Equal(t, "api", task.UrgentSkipBy)
	require.NotNil(t, task.UrgentSkipAt)

	history, err := db.New(e.pool).ListExecutionUrgentSkips(e.ctx, task.ID)
	require.NoError(t, err)
	require.Len(t, history, 1)
	assert.True(t, history[0].Enabled)
	assert.Equal(t, "api", history[0].Actor)
}

// An idea without code keeps the legacy lifecycle, has no branch to
// reserve and cannot switch off checks of units it does not publish.
func TestAnIdeaWithoutCodeKeepsTheLegacyLifecycle(t *testing.T) {
	e := setupImpl(t)
	idea := e.approvedIdea("")
	task := e.execute(idea.ID)
	assert.Equal(t, contracts.LifecycleLegacyIntegrate, task.Lifecycle)
	assert.Empty(t, task.IdeaBranchID)
	assert.Empty(t, e.ideaBranches(idea.ID))

	other := e.approvedIdea("")
	_, err := e.svc.Execute(e.ctx, other.ID, contracts.ExecuteRequest{Model: "claude-haiku-5-5", UrgentSkipPublishChecks: true})
	assert.ErrorIs(t, err, planning.ErrInvalid)
	assert.Empty(t, e.ideaBranches(other.ID))
}

// approvedUnitsIdea is an approved idea of spaceID whose plan has two units.
func (e *implEnv) approvedUnitsIdea(spaceID string) contracts.IdeaView {
	e.t.Helper()
	idea, err := e.svc.CreateIdea(e.ctx, contracts.CreateIdeaRequest{Body: "Add Sub and a CLI.", SpaceID: spaceID, MaxRounds: 5})
	require.NoError(e.t, err)
	_, err = e.svc.StartRound(e.ctx, idea.ID, "", contracts.StartRoundRequest{})
	require.NoError(e.t, err)
	lease, _ := e.claim(contracts.KindPlan)
	out := planOutput("s1", contracts.PlanReady)
	out.Result.Units = []contracts.PlanUnit{planUnit("sub", "Add Sub"), planUnit("cli", "Add the CLI")}
	e.publish(lease, out)
	require.NoError(e.t, e.svc.Approve(e.ctx, idea.ID, 1))
	return idea
}

// Each unit works on a branch of its own that the runner creates from the
// published tip of the idea and reports; it is recorded in unit_branches,
// then the unit is published and the next one is told to start where it
// was published, not from the commits of the previous unit.
func TestTheUnitBranchReportedByTheRunnerIsRecorded(t *testing.T) {
	e := setupImpl(t)
	task := e.execute(e.approvedUnitsIdea(e.codeNotebook("api", "main")).ID)
	require.Len(t, task.Units, 2)

	lease := e.claimAgent()
	var action contracts.RunnerAction
	require.NoError(t, json.Unmarshal(lease.Payload, &action))
	require.NotNil(t, action.Workspace.Unit)
	assert.Equal(t, contracts.WorkspaceUnit{Index: 1, ID: "sub"}, *action.Workspace.Unit, "the branch of the idea does not exist yet")

	const base, branch = "0123456789ab", "agent_20261015T080000"
	h, err := json.Marshal(map[string]any{"summary": "Sub added", "commit": "abc123def456", "report_md": "## Resumen\n\nSub."})
	require.NoError(t, err)
	raw, err := json.Marshal(contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: "abc123def456", SessionID: "sess", Handoff: h, UnitBase: base,
		IdeaBranch: &contracts.IdeaBranchCreated{Name: task.Branch, Target: "main", BaseSHA: base},
		UnitBranch: &contracts.UnitBranchCreated{Name: branch, BaseSHA: base}})
	require.NoError(t, err)
	_, err = e.queue.Complete(e.ctx, work.ResultSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt,
		InputGitCommit: lease.InputGitCommit, IdempotencyKey: "k", Output: raw})
	require.NoError(t, err)
	require.NoError(t, e.tasks.ResultAccepted(e.ctx, lease.WorkItemID, raw))
	require.NoError(t, e.svc.ResultAccepted(e.ctx, lease.WorkItemID, raw))

	rows, err := db.New(e.pool).ListExecutionTaskBranches(e.ctx, task.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, task.IdeaBranchID, rows[0].StoryBranchID)
	assert.Equal(t, "sub", rows[0].TaskID)
	assert.Equal(t, branch, rows[0].Name)
	assert.Equal(t, base, rows[0].BaseSha)
	assert.Equal(t, contracts.UnitBranchActive, rows[0].Status)

	got, err := e.tasks.Get(e.ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, branch, got.Units[0].UnitBranch)
	assert.Equal(t, base, got.IdeaTipSHA, "nothing is published yet")

	// The unit is published under the lease of the branch of the idea: the
	// store records the new tip of the idea and the outcome of the unit.
	const squash = "5ba5bed5ba5b"
	prepare, spec := e.claimPublish()
	require.Equal(t, contracts.PublishPrepare, spec.Phase)
	assert.Equal(t, spec.OperationID, e.ideaBranches(task.IdeaID)[0].LeaseOwner, "the publication holds the branch of the idea")
	e.complete(prepare, contracts.PublishUnitOutput{Outcome: contracts.OutcomePrepared, Candidate: squash, CandidateTree: "7ree", IdeaTip: base})
	advance, adv := e.claimPublish()
	require.Equal(t, contracts.PublishAdvance, adv.Phase)
	e.complete(advance, contracts.PublishUnitOutput{Outcome: contracts.OutcomePublished, Candidate: squash, CandidateTree: "7ree", IdeaTip: squash})

	ib := e.ideaBranches(task.IdeaID)[0]
	assert.Equal(t, squash, ib.TipSha)
	assert.Equal(t, base, ib.BaseSha)
	assert.Empty(t, ib.LeaseOwner, "the lease is given back")
	rows, err = db.New(e.pool).ListExecutionTaskBranches(e.ctx, task.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, contracts.UnitBranchPublished, rows[0].Status)
	assert.Equal(t, "abc123def456", rows[0].TipSha, "the private tip of the unit")
	assert.Equal(t, squash, rows[0].SquashCommit)
	assert.Equal(t, "refs/forge/ideas/"+task.IdeaID+"/units/"+spec.OperationID, rows[0].PrivateRef)

	next := e.claimAgent()
	require.NoError(t, json.Unmarshal(next.Payload, &action))
	require.NotNil(t, action.Workspace.Unit)
	assert.Equal(t, contracts.WorkspaceUnit{Index: 2, ID: "cli", Base: squash}, *action.Workspace.Unit, "the next unit starts where the first was published")
	assert.Equal(t, squash, action.Agent.UnitBase)

	// Repeating the report is harmless; another unit on that branch is not.
	created := contracts.UnitBranchCreated{Name: branch, BaseSHA: base}
	require.NoError(t, e.svc.RecordUnitBranch(e.ctx, task.IdeaBranchID, task.ID, "sub", created))
	assert.Error(t, e.svc.RecordUnitBranch(e.ctx, task.IdeaBranchID, task.ID, "cli", created))
	rows, err = db.New(e.pool).ListExecutionTaskBranches(e.ctx, task.ID)
	require.NoError(t, err)
	assert.Len(t, rows, 1)
}

// publishCaps can run the publication of a unit.
var publishCaps = append([]string{contracts.CapabilityIdeaBranches}, implementCaps...)

// claimPublish leases the next phase of the publication of a unit as the
// runner that holds the branches of the task would.
func (e *implEnv) claimPublish() (*work.Lease, contracts.PublishUnitSpec) {
	e.t.Helper()
	lease, err := e.queue.ClaimFor(e.ctx, "runner-1", publishCaps)
	require.NoError(e.t, err)
	require.Equal(e.t, contracts.KindPublishUnit, lease.Kind)
	var action contracts.RunnerAction
	require.NoError(e.t, json.Unmarshal(lease.Payload, &action))
	require.NotNil(e.t, action.PublishUnit)
	return lease, *action.PublishUnit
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
	require.NoError(e.t, e.tasks.ResultAccepted(e.ctx, lease.WorkItemID, raw))
	require.NoError(e.t, e.svc.ResultAccepted(e.ctx, lease.WorkItemID, raw))
}

// deliverFirstUnit delivers commit as the first unit of task, on its branch
// started at base, the tip of the target.
func (e *implEnv) deliverFirstUnit(task contracts.TaskView, commit, base string) {
	e.t.Helper()
	lease := e.claimAgent()
	h, err := json.Marshal(map[string]any{"summary": "Sub added", "commit": commit})
	require.NoError(e.t, err)
	e.complete(lease, contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: commit, SessionID: "sess", Handoff: h, UnitBase: base,
		IdeaBranch: &contracts.IdeaBranchCreated{Name: task.Branch, Target: "main", BaseSHA: base},
		UnitBranch: &contracts.UnitBranchCreated{Name: "agent_20261015T080000", BaseSHA: base}})
}

// While another operation holds the branch of the idea the unit is not
// published: the task, and so the idea, wait for a person, and nothing is
// queued. Once the lease is free a retry publishes it.
func TestPublicationWaitsWhileAnotherOperationHoldsTheIdeaBranch(t *testing.T) {
	e := setupImpl(t)
	idea := e.approvedUnitsIdea(e.codeNotebook("api", "main"))
	task := e.execute(idea.ID)
	q := db.New(e.pool)
	later := e.now.Add(time.Hour)
	rows, err := q.AcquireStoryBranchLease(e.ctx, db.AcquireStoryBranchLeaseParams{ID: task.IdeaBranchID, Owner: "integration:IO-1", ExpiresAt: &later, Now: e.now})
	require.NoError(t, err)
	require.EqualValues(t, 1, rows)

	e.deliverFirstUnit(task, "abc123def456", "0123456789ab")
	got, err := e.tasks.Get(e.ctx, task.ID)
	require.NoError(t, err)
	require.Equal(t, contracts.TaskWaitingHuman, got.Status)
	assert.Contains(t, got.Pause.Message, "is held by another operation")
	assert.Equal(t, contracts.IdeaPaused, e.get(idea.ID).Status)
	_, err = e.queue.ClaimFor(e.ctx, "runner-1", publishCaps)
	require.ErrorIs(t, err, work.ErrNoWork)
	assert.Equal(t, "integration:IO-1", e.ideaBranches(idea.ID)[0].LeaseOwner, "the lease of the other operation is left alone")

	require.NoError(t, q.ReleaseStoryBranchLease(e.ctx, db.ReleaseStoryBranchLeaseParams{ID: task.IdeaBranchID, Owner: "integration:IO-1", Now: e.now}))
	_, err = e.tasks.Respond(e.ctx, task.ID, contracts.TaskHumanResponse{Decision: contracts.DecisionRetry})
	require.NoError(t, err)
	require.NoError(t, e.svc.TaskChanged(e.ctx, task.ID))
	assert.Equal(t, contracts.IdeaImplementing, e.get(idea.ID).Status)
	_, spec := e.claimPublish()
	assert.Equal(t, contracts.PublishPrepare, spec.Phase)
	assert.Equal(t, spec.OperationID, e.ideaBranches(idea.ID)[0].LeaseOwner)
}

// Recording a publication again is harmless; one from a tip the branch of
// the idea is not recorded at is refused, and so is a unit branch that is
// not recorded.
func TestRecordUnitPublicationIsACompareAndSwap(t *testing.T) {
	e := setupImpl(t)
	task := e.execute(e.approvedUnitsIdea(e.codeNotebook("api", "main")).ID)
	e.deliverFirstUnit(task, "abc123def456", "0123456789ab")
	p := circuit.PublishedUnit{IdeaBranchID: task.IdeaBranchID, TaskID: task.ID, UnitID: "sub", UnitBranch: "agent_20261015T080000", OperationID: "PU-1",
		Outcome: contracts.OutcomePublished, ExpectedTip: "0123456789ab", Commit: "5ba5bed5ba5b", SourceTip: "abc123def456", PrivateRef: "refs/forge/ideas/I/units/PU-1"}
	require.NoError(t, e.svc.RecordUnitPublication(e.ctx, p))
	require.NoError(t, e.svc.RecordUnitPublication(e.ctx, p), "recorded again")
	assert.Equal(t, "5ba5bed5ba5b", e.ideaBranches(task.IdeaID)[0].TipSha)

	other := p
	other.Commit = "0ther0ther00"
	assert.ErrorContains(t, e.svc.RecordUnitPublication(e.ctx, other), "is recorded at 5ba5bed5ba5b, not at 0123456789ab")
	unknown := p
	unknown.UnitID = "cli"
	assert.ErrorContains(t, e.svc.RecordUnitPublication(e.ctx, unknown), "is not recorded")
	assert.Equal(t, "5ba5bed5ba5b", e.ideaBranches(task.IdeaID)[0].TipSha)

	none := p
	none.Outcome, none.Commit = contracts.OutcomeNoChanges, ""
	require.NoError(t, e.svc.RecordUnitPublication(e.ctx, none))
	rows, err := db.New(e.pool).ListExecutionTaskBranches(e.ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.UnitBranchNoChanges, rows[0].Status)
}

// publishUnit takes the unit in flight through its publication: the squash
// has the tree 7ree and the idea moves from tip to it.
func (e *implEnv) publishUnit(tip, squash string) {
	e.t.Helper()
	prepare, spec := e.claimPublish()
	require.Equal(e.t, contracts.PublishPrepare, spec.Phase)
	e.complete(prepare, contracts.PublishUnitOutput{Outcome: contracts.OutcomePrepared, Candidate: squash, CandidateTree: "7ree", IdeaTip: tip})
	advance, adv := e.claimPublish()
	require.Equal(e.t, contracts.PublishAdvance, adv.Phase)
	e.complete(advance, contracts.PublishUnitOutput{Outcome: contracts.OutcomePublished, Candidate: squash, CandidateTree: "7ree", IdeaTip: squash})
}

// Once its last unit is published the idea is finalized on its branch: it is
// ready to integrate, not delivered, and it stays in the list because
// nothing was merged into the target. The branch is ready at the tip of the
// last squash, the report tells so, and the plan cannot be executed again.
func TestTheIdeaIsReadyToIntegrateAfterItsLastUnit(t *testing.T) {
	e := setupImpl(t)
	idea := e.approvedUnitsIdea(e.codeNotebook("api", "main"))
	task := e.execute(idea.ID)
	const base, first, second = "0123456789ab", "5ba5bed5ba5b", "5ec0ndsqua5h"

	e.deliverFirstUnit(task, "abc123def456", base)
	e.publishUnit(base, first)
	assert.Equal(t, contracts.IdeaImplementing, e.get(idea.ID).Status)

	h, err := json.Marshal(map[string]any{"summary": "CLI added", "commit": "def456abc123", "report_md": "## Resumen\n\nCLI."})
	require.NoError(t, err)
	e.complete(e.claimAgent(), contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: "def456abc123", SessionID: "sess2", Handoff: h, UnitBase: first,
		UnitBranch: &contracts.UnitBranchCreated{Name: "agent_20261015T080001", BaseSHA: first}})
	e.publishUnit(first, second)

	view := e.get(idea.ID)
	assert.Equal(t, contracts.IdeaReadyToIntegrate, view.Status)
	assert.False(t, view.Archived, "it is archived when it is integrated")
	got, err := e.tasks.Get(e.ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.TaskDelivered, got.Status)
	assert.Equal(t, second, got.IdeaTipSHA)
	require.NotNil(t, got.Finalization)
	assert.Equal(t, contracts.FinalizationDone, got.Finalization.Phase)

	ib := e.ideaBranches(idea.ID)[0]
	assert.Equal(t, contracts.IdeaBranchReady, ib.Status)
	assert.Equal(t, second, ib.TipSha)
	assert.Equal(t, base, ib.BaseSha)
	assert.Empty(t, ib.LeaseOwner)

	reports, err := e.svc.ListReports(e.ctx, idea.ID)
	require.NoError(t, err)
	require.Len(t, reports, 1)
	assert.Equal(t, contracts.ReportDelivered, reports[0].Outcome)
	md := reports[0].ContentMD
	assert.Contains(t, md, "cada una se publicó en la rama de la idea `"+task.Branch+"` como un commit (squash)")
	assert.Contains(t, md, "queda lista para integrar: main no se ha tocado")
	assert.Contains(t, md, "- Commit en la idea: `"+first[:10]+"`")
	assert.Contains(t, md, "- Commit en la idea: `"+second[:10]+"`")
	assert.Contains(t, md, "- Rama de la idea: `"+task.Branch+"` (punta `"+second+"`)")
	assert.Contains(t, md, "- Integración: pendiente")

	_, err = e.svc.Execute(e.ctx, idea.ID, contracts.ExecuteRequest{Model: "claude-haiku-5-5"})
	assert.ErrorIs(t, err, planning.ErrConflict)
	assert.ErrorContains(t, err, "already implemented on its branch")
}
