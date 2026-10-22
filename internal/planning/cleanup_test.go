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
	lease, action := e.claimIntegration(contracts.KindCleanupIdea)
	e.svc.Leased(e.ctx, lease)
	require.NotNil(e.t, action.CleanupIdea)
	return lease, action
}

func (e *implEnv) cleanup(ideaID string) *contracts.CleanupState {
	e.t.Helper()
	return e.get(ideaID).Cleanup
}

func (e *implEnv) noWork() {
	e.t.Helper()
	_, err := e.queue.ClaimFor(e.ctx, "runner-1", publishCaps)
	require.ErrorIs(e.t, err, work.ErrNoWork)
}

func (e *implEnv) archive(ideaID string, archived bool) contracts.IdeaView {
	e.t.Helper()
	v, err := e.svc.ArchiveIdea(e.ctx, ideaID, archived)
	require.NoError(e.t, err)
	return v
}

// Once integrated, the idea is archived and its cleanup queued on the
// runner that holds its branches, with everything the platform recorded of
// it. Its result makes the cleanup done, the merge report final and the
// branch of the idea, removed, cleaned. Archiving it again does nothing.
func TestTheIntegratedIdeaIsCleaned(t *testing.T) {
	e := setupImpl(t)
	idea, task, op := e.readyCandidate()
	_, err := e.publishCandidate(idea.ID, op.ID, 3, "pub-1")
	require.NoError(t, err)
	lease, _ := e.claimIntegration(contracts.KindIntegrationPublish)
	e.complete(lease, integratedAt(candidateSHA))
	require.Equal(t, contracts.IdeaIntegrated, e.get(idea.ID).Status)

	state := e.cleanup(idea.ID)
	require.NotNil(t, state)
	assert.Equal(t, contracts.CleanupPending, state.State)
	assert.Equal(t, "CL-"+idea.ID+"-1", state.OperationID)
	assert.Equal(t, "runner-1", state.RunnerID)
	assert.Equal(t, "MR-"+state.OperationID, state.MergeReportID)
	report, err := e.svc.MergeReport(e.ctx, state.MergeReportID)
	require.NoError(t, err)
	assert.Equal(t, contracts.MergeReportProvisional, report.Status)
	assert.Equal(t, contracts.MergeOpCleanup, report.Operation)

	lease, action := e.claimCleanup()
	assert.Equal(t, state.OperationID, lease.WorkItemID)
	assert.Equal(t, contracts.CleanupIdeaSpec{OperationID: state.OperationID, IdeaID: idea.ID, Tasks: []string{task.ID},
		Branches: []contracts.CleanupBranch{{Name: task.Branch, Target: "master"}},
		Candidates: []contracts.CleanupCandidate{{OperationID: op.ID, Ref: "refs/heads/forge/integrations/" + op.ID, Candidate: candidateSHA,
			IdeaBranch: task.Branch, Target: "master"}}}, *action.CleanupIdea)
	assert.Equal(t, &contracts.Workspace{RepoURL: "https://git.example.com/api.git"}, action.Workspace)

	e.complete(lease, contracts.CleanupIdeaOutput{Outcome: contracts.OutcomeCleaned, RemovedBranches: []string{task.Branch},
		Cleaned:  []string{"rama " + task.Branch + " (en abc123def4), contenida en master", "referencia refs/forge/ideas/" + idea.ID + "/units/PU-1 (en 1234567890)"},
		Warnings: []string{"/w/tasks/" + task.ID + "/units/2/worktree tenía cambios sin confirmar, que se pierden al quitarlo:\n?? draft.txt"}})
	state = e.cleanup(idea.ID)
	assert.Equal(t, contracts.CleanupDone, state.State)
	assert.Empty(t, state.Error)
	report, err = e.svc.MergeReport(e.ctx, state.MergeReportID)
	require.NoError(t, err)
	assert.Equal(t, contracts.MergeReportFinal, report.Status)
	assert.Equal(t, contracts.MergeOutcomeCleaned, report.Outcome)
	assert.Contains(t, report.ContentMD, "# Informe de mergeado: limpieza")
	assert.Contains(t, report.ContentMD, "- Eliminado: `rama "+task.Branch+" (en abc123def4), contenida en master`")
	assert.Contains(t, report.ContentMD, "draft.txt")
	assert.Contains(t, report.ContentMD, "**Destino:** `master` **no se ha modificado**")
	var content contracts.MergeReportContent
	require.NoError(t, json.Unmarshal(report.Content, &content))
	assert.True(t, content.LocalOnly)
	assert.Equal(t, contracts.IdeaBranchCleaned, e.ideaBranches(idea.ID)[0].Status, "the name of the branch is free again")

	assert.Equal(t, contracts.CleanupDone, e.archive(idea.ID, true).Cleanup.State)
	e.noWork()
	require.NoError(t, e.svc.Reconcile(e.ctx))
	e.noWork()
	assert.Equal(t, state, e.cleanup(idea.ID), "repeated, nothing changes")
}

// An idea archived by hand without integrating is cleaned too; the runner
// keeps its branch, which stays as it was. Bringing it back recreates
// nothing.
func TestAnIdeaArchivedByHandIsCleanedAndKeepsItsBranch(t *testing.T) {
	e := setupImpl(t)
	idea, task := e.readyIdea()
	assert.Nil(t, e.cleanup(idea.ID), "an idea not archived has no cleanup")

	view := e.archive(idea.ID, true)
	require.NotNil(t, view.Cleanup)
	assert.Equal(t, contracts.CleanupPending, view.Cleanup.State)
	lease, action := e.claimCleanup()
	assert.Equal(t, []contracts.CleanupBranch{{Name: task.Branch, Target: "master"}}, action.CleanupIdea.Branches)
	e.complete(lease, contracts.CleanupIdeaOutput{Outcome: contracts.OutcomeCleaned,
		Kept: []string{"rama " + task.Branch + " (en abc123def4): no está integrada en master, se conserva"}})

	state := e.cleanup(idea.ID)
	assert.Equal(t, contracts.CleanupDone, state.State)
	report, err := e.svc.MergeReport(e.ctx, state.MergeReportID)
	require.NoError(t, err)
	assert.Contains(t, report.ContentMD, "- Conservado: `rama "+task.Branch)
	assert.Equal(t, contracts.IdeaBranchReady, e.ideaBranches(idea.ID)[0].Status, "the branch is kept, ready to integrate")
	assert.Equal(t, contracts.IdeaReadyToIntegrate, e.get(idea.ID).Status)

	view = e.archive(idea.ID, false)
	assert.False(t, view.Archived)
	assert.Equal(t, contracts.CleanupDone, view.Cleanup.State)
	e.noWork()
}

// A cleanup that fails is recorded as failed, with its final report;
// archiving the idea again queues another one.
func TestAFailedCleanupIsRepeatedByArchivingAgain(t *testing.T) {
	e := setupImpl(t)
	idea, _ := e.readyIdea()
	e.archive(idea.ID, true)
	lease, _ := e.claimCleanup()
	e.fail(lease, "workspace_error", "the repository is gone")

	state := e.cleanup(idea.ID)
	assert.Equal(t, contracts.CleanupFailed, state.State)
	assert.Equal(t, "workspace_error: the repository is gone", state.Error)
	report, err := e.svc.MergeReport(e.ctx, state.MergeReportID)
	require.NoError(t, err)
	assert.Equal(t, contracts.MergeReportFinal, report.Status)
	assert.Equal(t, contracts.MergeOutcomeFailed, report.Outcome)

	e.archive(idea.ID, true)
	lease, _ = e.claimCleanup()
	assert.Equal(t, "CL-"+idea.ID+"-2", lease.WorkItemID)
	e.complete(lease, contracts.CleanupIdeaOutput{Outcome: contracts.OutcomeCleaned, Errors: []string{"el worktree /w no se pudo quitar"}})
	state = e.cleanup(idea.ID)
	assert.Equal(t, contracts.CleanupFailed, state.State, "a removal that failed fails the cleanup")
	assert.Equal(t, "el worktree /w no se pudo quitar", state.Error)
	assert.Equal(t, "MR-CL-"+idea.ID+"-2", state.MergeReportID, "each cleanup has its report")
}

// While a step of its task is in flight the cleanup waits, saying why; once
// the task stops, the reconciliation queues it. Unarchiving the idea before
// a runner takes it cancels it.
func TestTheCleanupWaitsForTheTaskAndIsCancelledByUnarchiving(t *testing.T) {
	e := setupImpl(t)
	idea := e.approvedIdea(e.codeNotebook("api", "master"))
	task := e.execute(idea.ID)

	e.archive(idea.ID, true)
	state := e.cleanup(idea.ID)
	assert.Equal(t, contracts.CleanupPending, state.State)
	assert.Empty(t, state.OperationID)
	assert.Contains(t, state.Error, "waiting for the task "+task.ID)

	e.fail(e.claimAgent(), "agent_error", "boom")
	require.NoError(t, e.svc.Reconcile(e.ctx))
	state = e.cleanup(idea.ID)
	require.NotEmpty(t, state.OperationID, "the task stopped: the cleanup is queued")

	e.archive(idea.ID, false)
	state = e.cleanup(idea.ID)
	assert.Equal(t, contracts.CleanupFailed, state.State)
	assert.Contains(t, state.Error, "cancelled: the idea was unarchived")
	report, err := e.svc.MergeReport(e.ctx, state.MergeReportID)
	require.NoError(t, err)
	assert.Equal(t, contracts.MergeOutcomeCancelled, report.Outcome)
	e.noWork()
}

// A delivered legacy idea is archived and cleaned: its task branch is
// removed only once it is in its base.
func TestADeliveredLegacyIdeaIsCleaned(t *testing.T) {
	e := setupImpl(t)
	idea := e.approvedIdea("")
	task := e.execute(idea.ID)
	e.deliver(e.claimAgent(), map[string]any{"summary": "done", "commit": "abc123def456"})
	require.Equal(t, contracts.IdeaDelivered, e.get(idea.ID).Status)

	lease, action := e.claimCleanup()
	assert.Equal(t, []string{task.ID}, action.CleanupIdea.Tasks)
	assert.Equal(t, []contracts.CleanupBranch{{Name: task.Branch, Target: task.BaseRef}}, action.CleanupIdea.Branches)
	e.complete(lease, contracts.CleanupIdeaOutput{Outcome: contracts.OutcomeCleaned, Cleaned: []string{"worktree /w/tasks/" + task.ID + "/worktree"}})
	assert.Equal(t, contracts.CleanupDone, e.cleanup(idea.ID).State)
}

// A result lost on the way is applied by the reconciliation.
func TestTheReconciliationAppliesALostCleanupResult(t *testing.T) {
	e := setupImpl(t)
	idea, _ := e.readyIdea()
	e.archive(idea.ID, true)
	lease, _ := e.claimCleanup()
	raw, err := json.Marshal(contracts.CleanupIdeaOutput{Outcome: contracts.OutcomeCleaned})
	require.NoError(t, err)
	_, err = e.queue.Complete(e.ctx, work.ResultSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt,
		InputGitCommit: lease.InputGitCommit, IdempotencyKey: lease.WorkItemID, Output: raw})
	require.NoError(t, err)
	assert.Equal(t, contracts.CleanupPending, e.cleanup(idea.ID).State)

	require.NoError(t, e.svc.Reconcile(e.ctx))
	assert.Equal(t, contracts.CleanupDone, e.cleanup(idea.ID).State)
	rows, err := db.New(e.pool).ListPendingStoryCleanups(e.ctx)
	require.NoError(t, err)
	assert.Empty(t, rows)
}
