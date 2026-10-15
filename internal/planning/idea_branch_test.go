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
