package planning_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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

func (e *implEnv) ideaBranches(ideaID string) []db.IdeaBranch {
	e.t.Helper()
	rows, err := db.New(e.pool).ListIdeaBranches(e.ctx, ideaID)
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
			assert.Equal(t, task.ID, rows[0].TaskID)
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
// target; the idea is then delivered on its branch and nothing is merged.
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
	assert.Equal(t, "0123456789ab", rows[0].TipSha)
	assert.Equal(t, contracts.IdeaBranchActive, rows[0].Status)

	got, err := e.tasks.Get(e.ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, task.Branch+"_2", got.Branch)
	assert.Equal(t, "0123456789ab", got.IdeaBaseSHA)
	assert.Equal(t, contracts.TaskDelivered, got.Status, "no integration step is left to run")
	assert.Equal(t, contracts.IdeaDelivered, e.get(idea.ID).Status)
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

	history, err := db.New(e.pool).ListTaskUrgentSkips(e.ctx, task.ID)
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
// published tip of the idea and reports; it is recorded in unit_branches
// and the next unit is told to start from the published tip, not from the
// commits of the previous unit.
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

	rows, err := db.New(e.pool).ListTaskUnitBranches(e.ctx, task.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, task.IdeaBranchID, rows[0].IdeaBranchID)
	assert.Equal(t, "sub", rows[0].UnitID)
	assert.Equal(t, branch, rows[0].Name)
	assert.Equal(t, base, rows[0].BaseSha)
	assert.Equal(t, contracts.UnitBranchActive, rows[0].Status)

	got, err := e.tasks.Get(e.ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, branch, got.Units[0].UnitBranch)
	assert.Equal(t, base, got.IdeaTipSHA)

	next := e.claimAgent()
	require.NoError(t, json.Unmarshal(next.Payload, &action))
	require.NotNil(t, action.Workspace.Unit)
	assert.Equal(t, contracts.WorkspaceUnit{Index: 2, ID: "cli", Base: base}, *action.Workspace.Unit)
	assert.Equal(t, base, action.Agent.UnitBase)

	// Repeating the report is harmless; another unit on that branch is not.
	created := contracts.UnitBranchCreated{Name: branch, BaseSHA: base}
	require.NoError(t, e.svc.RecordUnitBranch(e.ctx, task.IdeaBranchID, task.ID, "sub", created))
	assert.Error(t, e.svc.RecordUnitBranch(e.ctx, task.IdeaBranchID, task.ID, "cli", created))
	rows, err = db.New(e.pool).ListTaskUnitBranches(e.ctx, task.ID)
	require.NoError(t, err)
	assert.Len(t, rows, 1)
}
