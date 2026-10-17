package planning_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/planning"
	"dor/pkg/contracts"
)

// failedIntegration prepares the integration of a ready idea and ends it
// failed.
func (e *implEnv) failedIntegration() (contracts.IdeaView, contracts.TaskView, contracts.IntegrationOperation) {
	e.t.Helper()
	idea, task := e.readyIdea()
	op, err := e.svc.PrepareIntegration(e.ctx, idea.ID, "key-1")
	require.NoError(e.t, err)
	lease, _ := e.claimPrepare()
	e.complete(lease, contracts.IntegrationPrepareOutput{Outcome: contracts.OutcomeOperationalError, Reason: "git no pudo fusionar"})
	op = e.operation(idea.ID, op.ID)
	require.Equal(e.t, contracts.IntegrationOpFailed, op.Status)
	require.Equal(e.t, contracts.IdeaReadyToIntegrate, e.get(idea.ID).Status)
	return idea, task, op
}

var fix = contracts.CorrectionRequest{Title: "Corregir las pruebas", Spec: "Las pruebas fallan tras mezclar master: arréglalas"}

// A correction merges the target into the branch of the idea first; once the
// merge exists the idea goes back to IMPLEMENTING with its branch active and
// a new implementation run, and the correction unit starts on the merge.
func TestCorrectionReopensTheIdeaOnceTheTargetIsMerged(t *testing.T) {
	e := setupImpl(t)
	idea, task, op := e.failedIntegration()

	sync, err := e.svc.CreateCorrection(e.ctx, idea.ID, op.ID, fix)
	require.NoError(t, err)
	assert.Equal(t, contracts.SyncRunning, sync.Status)
	assert.Equal(t, "fix-1", sync.Unit)
	assert.Equal(t, "master", sync.Target)
	assert.Equal(t, op.ID, sync.Integration)
	assert.Equal(t, contracts.IdeaReadyToIntegrate, e.get(idea.ID).Status, "nothing changes until the merge exists")
	assert.Equal(t, contracts.IdeaBranchReady, e.ideaBranches(idea.ID)[0].Status)
	assert.Equal(t, sync.OperationID, e.ideaBranches(idea.ID)[0].LeaseOwner, "the sync holds the branch")
	_, err = e.svc.PrepareIntegration(e.ctx, idea.ID, "key-2")
	assert.ErrorIs(t, err, planning.ErrConflict, "not while the sync holds the branch")

	lease, action := e.claimIntegration(contracts.KindSyncTarget)
	require.NotNil(t, action.SyncTarget)
	assert.Equal(t, "abc123def456", action.SyncTarget.ExpectedTip)
	assert.Equal(t, task.Branch, action.SyncTarget.IdeaBranch)
	e.complete(lease, contracts.SyncTargetOutput{Outcome: contracts.OutcomeSynced, Candidate: "5ync00000001", CandidateTree: "7ree2", IdeaTip: "5ync00000001",
		IdeaTree: "7ree2", TargetTip: "0123456789ab"})

	view := e.get(idea.ID)
	assert.Equal(t, contracts.IdeaImplementing, view.Status)
	branch := e.ideaBranches(idea.ID)[0]
	assert.Equal(t, contracts.IdeaBranchActive, branch.Status)
	assert.Equal(t, "5ync00000001", branch.TipSha)
	assert.Empty(t, branch.LeaseOwner, "the lease is given back")
	var runs []string
	for _, r := range view.Runs {
		if r.Kind == contracts.KindImplementation {
			runs = append(runs, r.Kind+"/"+r.Status)
		}
	}
	assert.ElementsMatch(t, []string{"implementation/succeeded", "implementation/queued"}, runs, "a new implementation run follows the task")
	got, err := e.tasks.Get(e.ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.TaskImplementing, got.Status)
	assert.Equal(t, "fix-1", got.Units[len(got.Units)-1].ID)
	report, err := e.svc.MergeReport(e.ctx, "MR-"+sync.OperationID)
	require.NoError(t, err)
	assert.Equal(t, contracts.MergeOpSyncTarget, report.Operation)
	assert.Equal(t, contracts.MergeOutcomeSynced, report.Outcome)
	assert.Equal(t, contracts.MergeReportFinal, report.Status)

	// The failed operation stays as history.
	assert.Equal(t, contracts.IntegrationOpFailed, e.operation(idea.ID, op.ID).Status)
	e.claimAgent()
}

// A merge in conflict leaves the idea ready to integrate, its branch ready,
// and the report with the paths.
func TestCorrectionWhoseMergeConflictsLeavesTheIdeaAlone(t *testing.T) {
	e := setupImpl(t)
	idea, task, op := e.failedIntegration()
	sync, err := e.svc.CreateCorrection(e.ctx, idea.ID, op.ID, fix)
	require.NoError(t, err)
	lease, _ := e.claimIntegration(contracts.KindSyncTarget)
	e.complete(lease, contracts.SyncTargetOutput{Outcome: contracts.OutcomeConflicts, Reason: "se detiene en a.txt",
		Conflicts: []contracts.IntegrationConflict{{Path: "a.txt", Kind: "content"}}})

	assert.Equal(t, contracts.IdeaReadyToIntegrate, e.get(idea.ID).Status)
	branch := e.ideaBranches(idea.ID)[0]
	assert.Equal(t, contracts.IdeaBranchReady, branch.Status)
	assert.Equal(t, "abc123def456", branch.TipSha)
	assert.Empty(t, branch.LeaseOwner)
	got, err := e.tasks.Get(e.ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.SyncConflicts, got.Sync.Status)
	report, err := e.svc.MergeReport(e.ctx, "MR-"+sync.OperationID)
	require.NoError(t, err)
	assert.Equal(t, contracts.MergeOutcomeConflicts, report.Outcome)
	assert.Contains(t, report.ContentMD, "a.txt")
	_, err = e.svc.CreateCorrection(e.ctx, idea.ID, op.ID, fix)
	require.NoError(t, err, "it can be asked again")
}

func TestCorrectionPreconditions(t *testing.T) {
	e := setupImpl(t)
	idea, _, op := e.readyCandidate()
	_, err := e.svc.CreateCorrection(e.ctx, idea.ID, op.ID, fix)
	assert.ErrorIs(t, err, planning.ErrConflict, "a ready operation is cancelled first")
	assert.ErrorContains(t, err, "cancel it")
	_, err = e.svc.CreateCorrection(e.ctx, "I-other", op.ID, fix)
	assert.ErrorIs(t, err, planning.ErrNotFound)
	_, err = e.svc.CreateCorrection(e.ctx, idea.ID, "IO-none", fix)
	assert.ErrorIs(t, err, planning.ErrNotFound)
	for _, bad := range []contracts.CorrectionRequest{{Spec: "x"}, {Title: "x"}, {Title: "a\nb", Spec: "x"}} {
		_, err = e.svc.CreateCorrection(e.ctx, idea.ID, op.ID, bad)
		assert.ErrorIs(t, err, planning.ErrInvalid, "%+v", bad)
	}
	assert.Equal(t, contracts.IntegrationOpReady, e.operation(idea.ID, op.ID).Status)
}
