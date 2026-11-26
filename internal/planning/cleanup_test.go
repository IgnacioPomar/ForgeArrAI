package planning_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/store/db"
	"dor/internal/work"
	"dor/pkg/contracts"
)

// claimCleanup leases the cleanup of an idea as the runner that holds its
// repository would.
func (e *implEnv) claimCleanup() (*work.Lease, contracts.RunnerAction) {
	e.t.Helper()
	lease, action := e.claimIntegration(contracts.KindCleanupStory)
	e.svc.Leased(e.ctx, lease)
	require.NotNil(e.t, action.CleanupStory)
	return lease, action
}

func (e *implEnv) cleanup(storyID string) *contracts.CleanupState {
	e.t.Helper()
	return e.get(storyID).Cleanup
}

func (e *implEnv) noWork() {
	e.t.Helper()
	_, err := e.queue.ClaimFor(e.ctx, "runner-1", publishCaps)
	require.ErrorIs(e.t, err, work.ErrNoWork)
}

func (e *implEnv) archive(storyID string, archived bool) contracts.StoryView {
	e.t.Helper()
	v, err := e.svc.ArchiveStory(e.ctx, storyID, archived)
	require.NoError(e.t, err)
	return v
}

// Once integrated, the idea is archived and its cleanup queued on the
// runner that holds its branches, with everything the platform recorded of
// it. Its result makes the cleanup done, the merge report final and the
// branch of the idea, removed, cleaned. Archiving it again does nothing.
func TestTheIntegratedStoryIsCleaned(t *testing.T) {
	e := setupImpl(t)
	story, execution, op := e.readyCandidate()
	_, err := e.publishCandidate(story.ID, op.ID, 3, "pub-1")
	require.NoError(t, err)
	lease, _ := e.claimIntegration(contracts.KindIntegrationPublish)
	e.complete(lease, integratedAt(candidateSHA))
	require.Equal(t, contracts.StoryIntegrated, e.get(story.ID).Status)

	state := e.cleanup(story.ID)
	require.NotNil(t, state)
	assert.Equal(t, contracts.CleanupPending, state.State)
	assert.Equal(t, "CL-"+story.ID+"-1", state.OperationID)
	assert.Equal(t, "runner-1", state.RunnerID)
	assert.Equal(t, "MR-"+state.OperationID, state.MergeReportID)
	report, err := e.svc.MergeReport(e.ctx, state.MergeReportID)
	require.NoError(t, err)
	assert.Equal(t, contracts.MergeReportProvisional, report.Status)
	assert.Equal(t, contracts.MergeOpCleanup, report.Operation)

	lease, action := e.claimCleanup()
	assert.Equal(t, state.OperationID, lease.WorkItemID)
	assert.Equal(t, contracts.CleanupStorySpec{OperationID: state.OperationID, StoryID: story.ID, Executions: []string{execution.ID},
		Branches: []contracts.CleanupBranch{{Name: execution.Branch, Target: "master"}},
		Candidates: []contracts.CleanupCandidate{{OperationID: op.ID, Ref: "refs/heads/forge/integrations/" + op.ID, Candidate: candidateSHA,
			StoryBranch: execution.Branch, Target: "master"}}}, *action.CleanupStory)
	assert.Equal(t, &contracts.Workspace{RepoURL: "https://git.example.com/api.git"}, action.Workspace)

	e.complete(lease, contracts.CleanupStoryOutput{Outcome: contracts.OutcomeCleaned, RemovedBranches: []string{execution.Branch},
		Cleaned:  []string{"rama " + execution.Branch + " (en abc123def4), contenida en master", "referencia refs/forge/ideas/" + story.ID + "/units/PU-1 (en 1234567890)"},
		Warnings: []string{"/w/tasks/" + execution.ID + "/units/2/worktree tenía cambios sin confirmar, que se pierden al quitarlo:\n?? draft.txt"}})
	state = e.cleanup(story.ID)
	assert.Equal(t, contracts.CleanupDone, state.State)
	assert.Empty(t, state.Error)
	report, err = e.svc.MergeReport(e.ctx, state.MergeReportID)
	require.NoError(t, err)
	assert.Equal(t, contracts.MergeReportFinal, report.Status)
	assert.Equal(t, contracts.MergeOutcomeCleaned, report.Outcome)
	assert.Contains(t, report.ContentMD, "# Informe de mergeado: limpieza")
	assert.Contains(t, report.ContentMD, "- Eliminado: `rama "+execution.Branch+" (en abc123def4), contenida en master`")
	assert.Contains(t, report.ContentMD, "draft.txt")
	assert.Contains(t, report.ContentMD, "**Destino:** `master` **no se ha modificado**")
	var content contracts.MergeReportContent
	require.NoError(t, json.Unmarshal(report.Content, &content))
	assert.True(t, content.LocalOnly)
	assert.Equal(t, contracts.StoryBranchCleaned, e.storyBranches(story.ID)[0].Status, "the name of the branch is free again")

	assert.Equal(t, contracts.CleanupDone, e.archive(story.ID, true).Cleanup.State)
	e.noWork()
	require.NoError(t, e.svc.Reconcile(e.ctx))
	e.noWork()
	assert.Equal(t, state, e.cleanup(story.ID), "repeated, nothing changes")
}

// An idea archived by hand without integrating is cleaned too; the runner
// keeps its branch, which stays as it was. Bringing it back recreates
// nothing.
func TestAnStoryArchivedByHandIsCleanedAndKeepsItsBranch(t *testing.T) {
	e := setupImpl(t)
	story, execution := e.readyStory()
	assert.Nil(t, e.cleanup(story.ID), "an idea not archived has no cleanup")

	view := e.archive(story.ID, true)
	require.NotNil(t, view.Cleanup)
	assert.Equal(t, contracts.CleanupPending, view.Cleanup.State)
	lease, action := e.claimCleanup()
	assert.Equal(t, []contracts.CleanupBranch{{Name: execution.Branch, Target: "master"}}, action.CleanupStory.Branches)
	e.complete(lease, contracts.CleanupStoryOutput{Outcome: contracts.OutcomeCleaned,
		Kept: []string{"rama " + execution.Branch + " (en abc123def4): no está integrada en master, se conserva"}})

	state := e.cleanup(story.ID)
	assert.Equal(t, contracts.CleanupDone, state.State)
	report, err := e.svc.MergeReport(e.ctx, state.MergeReportID)
	require.NoError(t, err)
	assert.Contains(t, report.ContentMD, "- Conservado: `rama "+execution.Branch)
	assert.Equal(t, contracts.StoryBranchReady, e.storyBranches(story.ID)[0].Status, "the branch is kept, ready to integrate")
	assert.Equal(t, contracts.StoryReadyToIntegrate, e.get(story.ID).Status)

	view = e.archive(story.ID, false)
	assert.False(t, view.Archived)
	assert.Equal(t, contracts.CleanupDone, view.Cleanup.State)
	e.noWork()
}

// A cleanup that fails is recorded as failed, with its final report;
// archiving the idea again queues another one.
func TestAFailedCleanupIsRepeatedByArchivingAgain(t *testing.T) {
	e := setupImpl(t)
	story, _ := e.readyStory()
	e.archive(story.ID, true)
	lease, _ := e.claimCleanup()
	e.fail(lease, "workspace_error", "the repository is gone")

	state := e.cleanup(story.ID)
	assert.Equal(t, contracts.CleanupFailed, state.State)
	assert.Equal(t, "workspace_error: the repository is gone", state.Error)
	report, err := e.svc.MergeReport(e.ctx, state.MergeReportID)
	require.NoError(t, err)
	assert.Equal(t, contracts.MergeReportFinal, report.Status)
	assert.Equal(t, contracts.MergeOutcomeFailed, report.Outcome)

	e.archive(story.ID, true)
	lease, _ = e.claimCleanup()
	assert.Equal(t, "CL-"+story.ID+"-2", lease.WorkItemID)
	e.complete(lease, contracts.CleanupStoryOutput{Outcome: contracts.OutcomeCleaned, Errors: []string{"el worktree /w no se pudo quitar"}})
	state = e.cleanup(story.ID)
	assert.Equal(t, contracts.CleanupFailed, state.State, "a removal that failed fails the cleanup")
	assert.Equal(t, "el worktree /w no se pudo quitar", state.Error)
	assert.Equal(t, "MR-CL-"+story.ID+"-2", state.MergeReportID, "each cleanup has its report")
}

// While a step of its task is in flight the cleanup waits, saying why; once
// the task stops, the reconciliation queues it. Unarchiving the idea before
// a runner takes it cancels it.
func TestTheCleanupWaitsForTheExecutionAndIsCancelledByUnarchiving(t *testing.T) {
	e := setupImpl(t)
	story := e.approvedStory(e.codeNotebook("api", "master"))
	execution := e.execute(story.ID)

	e.archive(story.ID, true)
	state := e.cleanup(story.ID)
	assert.Equal(t, contracts.CleanupPending, state.State)
	assert.Empty(t, state.OperationID)
	assert.Contains(t, state.Error, "waiting for the task "+execution.ID)

	e.fail(e.claimAgent(), "agent_error", "boom")
	require.NoError(t, e.svc.Reconcile(e.ctx))
	state = e.cleanup(story.ID)
	require.NotEmpty(t, state.OperationID, "the task stopped: the cleanup is queued")

	e.archive(story.ID, false)
	state = e.cleanup(story.ID)
	assert.Equal(t, contracts.CleanupFailed, state.State)
	assert.Contains(t, state.Error, "cancelled: the idea was unarchived")
	report, err := e.svc.MergeReport(e.ctx, state.MergeReportID)
	require.NoError(t, err)
	assert.Equal(t, contracts.MergeOutcomeCancelled, report.Outcome)
	e.noWork()
}

// A delivered legacy idea is archived and cleaned: its task branch is
// removed only once it is in its base.
func TestADeliveredLegacyStoryIsCleaned(t *testing.T) {
	e := setupImpl(t)
	story := e.approvedStory("")
	execution := e.execute(story.ID)
	e.deliver(e.claimAgent(), map[string]any{"summary": "done", "commit": "abc123def456"})
	require.Equal(t, contracts.StoryDelivered, e.get(story.ID).Status)

	lease, action := e.claimCleanup()
	assert.Equal(t, []string{execution.ID}, action.CleanupStory.Executions)
	assert.Equal(t, []contracts.CleanupBranch{{Name: execution.Branch, Target: execution.BaseRef}}, action.CleanupStory.Branches)
	e.complete(lease, contracts.CleanupStoryOutput{Outcome: contracts.OutcomeCleaned, Cleaned: []string{"worktree /w/tasks/" + execution.ID + "/worktree"}})
	assert.Equal(t, contracts.CleanupDone, e.cleanup(story.ID).State)
}

// A result lost on the way is applied by the reconciliation.
func TestTheReconciliationAppliesALostCleanupResult(t *testing.T) {
	e := setupImpl(t)
	story, _ := e.readyStory()
	e.archive(story.ID, true)
	lease, _ := e.claimCleanup()
	raw, err := json.Marshal(contracts.CleanupStoryOutput{Outcome: contracts.OutcomeCleaned})
	require.NoError(t, err)
	_, err = e.queue.Complete(e.ctx, work.ResultSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt,
		InputGitCommit: lease.InputGitCommit, IdempotencyKey: lease.WorkItemID, Output: raw})
	require.NoError(t, err)
	assert.Equal(t, contracts.CleanupPending, e.cleanup(story.ID).State)

	require.NoError(t, e.svc.Reconcile(e.ctx))
	assert.Equal(t, contracts.CleanupDone, e.cleanup(story.ID).State)
	rows, err := db.New(e.pool).ListPendingStoryCleanups(e.ctx)
	require.NoError(t, err)
	assert.Empty(t, rows)
}
