package planning_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/internal/planning"
	"dor/internal/store/db"
	"dor/internal/work"
	"dor/pkg/contracts"
)

// readyIdea executes an approved idea of a notebook whose target is master
// and delivers its single implementation on the branch the runner created:
// the idea is ready to integrate at abc123def456.
func (e *implEnv) readyIdea() (contracts.IdeaView, contracts.TaskView) {
	e.t.Helper()
	idea := e.approvedIdea(e.codeNotebook("api", "master"))
	task := e.execute(idea.ID)
	h, err := json.Marshal(map[string]any{"summary": "Sub added", "commit": "abc123def456"})
	require.NoError(e.t, err)
	e.complete(e.claimAgent(), contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: "abc123def456", SessionID: "sess", Handoff: h,
		IdeaBranch: &contracts.IdeaBranchCreated{Name: task.Branch, Target: "master", BaseSHA: "0123456789ab"}})
	require.Equal(e.t, contracts.IdeaReadyToIntegrate, e.get(idea.ID).Status)
	return idea, task
}

// claimPrepare leases the preparation of an integration as the runner that
// holds the branches of the idea would.
func (e *implEnv) claimPrepare() (*work.Lease, contracts.IntegrationPrepareSpec) {
	e.t.Helper()
	lease, err := e.queue.ClaimFor(e.ctx, "runner-1", publishCaps)
	require.NoError(e.t, err)
	require.Equal(e.t, contracts.KindIntegrationPrepare, lease.Kind)
	var action contracts.RunnerAction
	require.NoError(e.t, json.Unmarshal(lease.Payload, &action))
	require.NotNil(e.t, action.IntegrationPrepare)
	return lease, *action.IntegrationPrepare
}

// Preparing the integration of an idea ready to integrate records an
// operation that fixes the strategy, the tip of the idea and its target, and
// the idea is integrating meanwhile; the same request again (the same
// idempotency key) is the same operation, another one is refused. The
// runner prepares the candidate and the operation records each step, with
// a new revision, until it is ready to be published; the branch of the idea
// is free again.
func TestPrepareIntegrationRecordsTheOperation(t *testing.T) {
	e := setupImpl(t)
	idea, task := e.readyIdea()

	op, err := e.svc.PrepareIntegration(e.ctx, idea.ID, "key-1")
	require.NoError(t, err)
	assert.Equal(t, idea.ID, op.IdeaID)
	assert.Equal(t, task.IdeaBranchID, op.IdeaBranchID)
	assert.Equal(t, contracts.IntegrationStrategyMergeNoFF, op.Strategy)
	assert.Equal(t, "master", op.Target)
	assert.Equal(t, "abc123def456", op.IdeaTip)
	assert.Empty(t, op.TargetTip, "the runner finds it")
	assert.Equal(t, contracts.IntegrationOpPreparing, op.Status)
	assert.Equal(t, 1, op.Revision)
	assert.Equal(t, "key-1", op.IdempotencyKey)
	assert.Equal(t, contracts.IdeaIntegrating, e.get(idea.ID).Status)
	assert.Equal(t, op.ID, e.ideaBranches(idea.ID)[0].LeaseOwner, "the operation holds the branch of the idea")

	again, err := e.svc.PrepareIntegration(e.ctx, idea.ID, "key-1")
	require.NoError(t, err)
	assert.Equal(t, op.ID, again.ID, "the same request is the same operation")
	_, err = e.svc.PrepareIntegration(e.ctx, idea.ID, "key-2")
	assert.ErrorIs(t, err, planning.ErrConflict)

	lease, spec := e.claimPrepare()
	assert.Equal(t, contracts.IntegrationPrepareSpec{OperationID: op.ID, IdeaID: idea.ID, IdeaBranch: task.Branch, IdeaTip: "abc123def456", Target: "master",
		CandidateRef: "refs/heads/forge/integrations/" + op.ID, Title: "Merge branch '" + task.Branch + "' into master"}, spec)
	e.complete(lease, contracts.IntegrationPrepareOutput{Outcome: contracts.OutcomePrepared, CandidateRef: spec.CandidateRef, Candidate: "m3rge0000001",
		CandidateTree: "7ree", IdeaTip: "abc123def456", IdeaTree: "7ree", TargetTip: "0123456789ab", MergeBase: "0123456789ab", FastForward: true})

	got, err := e.svc.IntegrationOperation(e.ctx, idea.ID, op.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.IntegrationOpReady, got.Status, got.Reason)
	assert.Equal(t, contracts.CheckpointChecked, got.Checkpoint)
	assert.Equal(t, "m3rge0000001", got.CandidateSHA)
	assert.Equal(t, spec.CandidateRef, got.CandidateRef)
	assert.Equal(t, "0123456789ab", got.TargetTip)
	assert.Equal(t, 3, got.Revision, "candidate created, then checked")
	assert.Nil(t, got.CompletedAt, "it waits to be published")
	assert.Equal(t, contracts.IdeaIntegrating, e.get(idea.ID).Status)
	assert.Empty(t, e.ideaBranches(idea.ID)[0].LeaseOwner, "the lease is given back")
	list, err := e.svc.IntegrationOperations(e.ctx, idea.ID)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, got, list[0])
	_, err = e.svc.IntegrationOperation(e.ctx, "I-other", op.ID)
	assert.ErrorIs(t, err, planning.ErrNotFound)

	view, err := e.tasks.Get(e.ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.TaskDelivered, view.Status, "the task is not touched")
}

// An operation that ends without integrating (an operational error, here)
// leaves the idea ready to integrate again, with the reason and the
// diagnostic recorded; a merge in conflict keeps it integrating while it
// waits to be resolved.
func TestPreparationsThatEndWithoutACandidate(t *testing.T) {
	t.Run("operational error", func(t *testing.T) {
		e := setupImpl(t)
		idea, _ := e.readyIdea()
		op, err := e.svc.PrepareIntegration(e.ctx, idea.ID, "")
		require.NoError(t, err)
		lease, _ := e.claimPrepare()
		e.complete(lease, contracts.IntegrationPrepareOutput{Outcome: contracts.OutcomeOperationalError, IdeaTip: "abc123def456",
			Reason: "git no pudo fusionar", Diagnostics: "fatal: refusing to merge unrelated histories"})

		got, err := e.svc.IntegrationOperation(e.ctx, idea.ID, op.ID)
		require.NoError(t, err)
		assert.Equal(t, contracts.IntegrationOpFailed, got.Status)
		assert.Equal(t, "git no pudo fusionar\n\nfatal: refusing to merge unrelated histories", got.Reason)
		assert.Empty(t, got.CandidateRef, "no candidate was left")
		require.NotNil(t, got.CompletedAt)
		ready := e.get(idea.ID)
		assert.Equal(t, contracts.IdeaReadyToIntegrate, ready.Status)
		assert.Contains(t, ready.StatusReason, "ended failed: git no pudo fusionar")

		next, err := e.svc.PrepareIntegration(e.ctx, idea.ID, "")
		require.NoError(t, err)
		assert.NotEqual(t, op.ID, next.ID, "another attempt is another operation")
	})
	t.Run("conflicts", func(t *testing.T) {
		e := setupImpl(t)
		idea, _ := e.readyIdea()
		op, err := e.svc.PrepareIntegration(e.ctx, idea.ID, "")
		require.NoError(t, err)
		lease, spec := e.claimPrepare()
		e.complete(lease, contracts.IntegrationPrepareOutput{Outcome: contracts.OutcomeConflicts, CandidateRef: spec.CandidateRef, IdeaTip: "abc123def456",
			TargetTip: "m0ved0000000", Reason: "1 conflicto", Conflicts: []contracts.IntegrationConflict{{Path: "a.go", Kind: contracts.ConflictContent, Code: "UU"}}})

		got, err := e.svc.IntegrationOperation(e.ctx, idea.ID, op.ID)
		require.NoError(t, err)
		assert.Equal(t, contracts.IntegrationOpResolving, got.Status)
		assert.Equal(t, spec.CandidateRef, got.CandidateRef, "the merge in conflict is on the candidate branch")
		assert.Equal(t, "m0ved0000000", got.TargetTip)
		assert.Nil(t, got.CompletedAt)
		assert.Equal(t, contracts.IdeaIntegrating, e.get(idea.ID).Status)
	})
}

// Only an idea ready to integrate is integrated, and the circuit only
// records an operation of the idea it belongs to, that has not ended
// otherwise.
func TestPrepareIntegrationPreconditions(t *testing.T) {
	e := setupImpl(t)
	idea := e.approvedIdea(e.codeNotebook("web", "main"))
	_, err := e.svc.PrepareIntegration(e.ctx, idea.ID, "")
	assert.ErrorIs(t, err, planning.ErrConflict)
	assert.ErrorContains(t, err, "only an idea ready to integrate")
	_, err = e.svc.PrepareIntegration(e.ctx, "I-none", "")
	assert.ErrorIs(t, err, planning.ErrNotFound)

	ready, task := e.readyIdea()
	op, err := e.svc.PrepareIntegration(e.ctx, ready.ID, "")
	require.NoError(t, err)
	state := contracts.TaskIdeaIntegration{OperationID: op.ID, Status: contracts.IntegrationOpFailed, Target: "master", IdeaTip: "abc123def456", Reason: "x"}
	assert.ErrorContains(t, e.svc.RecordIntegration(e.ctx, circuit.IntegrationRecord{IdeaID: idea.ID, IdeaBranchID: task.IdeaBranchID, TaskID: task.ID, Integration: state}),
		"not of")
	record := circuit.IntegrationRecord{IdeaID: ready.ID, IdeaBranchID: task.IdeaBranchID, TaskID: task.ID, Integration: state}
	require.NoError(t, e.svc.RecordIntegration(e.ctx, record))
	require.NoError(t, e.svc.RecordIntegration(e.ctx, record), "recorded again")
	got, err := e.svc.IntegrationOperation(e.ctx, ready.ID, op.ID)
	require.NoError(t, err)
	assert.Equal(t, 2, got.Revision, "the same state does not raise the revision")
	record.Integration.Status = contracts.IntegrationOpReady
	assert.ErrorContains(t, e.svc.RecordIntegration(e.ctx, record), "already ended failed")
	record.Integration.OperationID = "IO-none"
	assert.ErrorContains(t, e.svc.RecordIntegration(e.ctx, record), "is not recorded")
	rows, err := db.New(e.pool).ListIntegrationOperations(e.ctx, ready.ID)
	require.NoError(t, err)
	assert.Len(t, rows, 1)
}
