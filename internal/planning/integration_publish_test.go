package planning_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/internal/planning"
	"dor/internal/store/db"
	"dor/internal/work"
	"dor/pkg/contracts"
)

const candidateSHA = "m3rge0000001"

// readyCandidate prepares the integration of a ready idea: the runner
// merges it into master, which did not move, so the gate has nothing left
// to run and the candidate waits to be published (revision 3).
func (e *implEnv) readyCandidate() (contracts.StoryView, contracts.ExecutionView, contracts.IntegrationOperation) {
	e.t.Helper()
	story, execution := e.readyStory()
	op, err := e.svc.PrepareIntegration(e.ctx, story.ID, "key-1")
	require.NoError(e.t, err)
	lease, spec := e.claimPrepare()
	e.complete(lease, contracts.IntegrationPrepareOutput{Outcome: contracts.OutcomePrepared, CandidateRef: spec.CandidateRef, Candidate: candidateSHA,
		CandidateTree: "7ree", StoryTip: "abc123def456", StoryTree: "7ree", TargetTip: "0123456789ab", MergeBase: "0123456789ab", FastForward: true})
	op, err = e.svc.IntegrationOperation(e.ctx, story.ID, op.ID)
	require.NoError(e.t, err)
	require.Equal(e.t, contracts.IntegrationOpReady, op.Status, op.Reason)
	return story, execution, op
}

// claimIntegration leases the next action of an integration, which must be
// of kind, as the runner that holds the branches of the idea would.
func (e *implEnv) claimIntegration(kind string) (*work.Lease, contracts.RunnerAction) {
	e.t.Helper()
	lease, err := e.queue.ClaimFor(e.ctx, "runner-1", publishCaps)
	require.NoError(e.t, err)
	require.Equal(e.t, kind, lease.Kind)
	var action contracts.RunnerAction
	require.NoError(e.t, json.Unmarshal(lease.Payload, &action))
	return lease, action
}

func (e *implEnv) publishCandidate(storyID, opID string, revision int, key string) (contracts.IntegrationOperation, error) {
	return e.svc.PublishIntegration(e.ctx, storyID, opID, contracts.PublishIntegrationRequest{CandidateSHA: candidateSHA, ExpectedRevision: revision}, key)
}

func (e *implEnv) operation(storyID, opID string) contracts.IntegrationOperation {
	e.t.Helper()
	op, err := e.svc.IntegrationOperation(e.ctx, storyID, opID)
	require.NoError(e.t, err)
	return op
}

func integratedAt(candidate string) contracts.IntegrationPublishOutput {
	return contracts.IntegrationPublishOutput{Outcome: contracts.OutcomeIntegrated, Candidate: candidate, TargetTip: candidate, StoryTip: "abc123def456",
		Cleaned: []string{"refs/heads/forge/integrations/IO"}}
}

// failingIntegrations records through the service, but fails the next
// record of the status failOn, as a database that went away would.
type failingIntegrations struct {
	svc    *planning.Service
	failOn string
}

func (f *failingIntegrations) RecordIntegration(ctx context.Context, r circuit.IntegrationRecord) error {
	if f.failOn != "" && r.Integration.Status == f.failOn {
		f.failOn = ""
		return errors.New("database down")
	}
	return f.svc.RecordIntegration(ctx, r)
}

// Publishing the candidate is a request of its own: it states the candidate
// and the revision it saw, and is recorded with its idempotency key before
// the runner advances the target. Once the target holds the candidate the
// operation is integrated, the idea INTEGRATED and archived, its branch
// recorded as integrated and free, and the merge report final; the task is
// not touched. The same request again returns the operation as it stands.
func TestPublishingTheCandidateIntegratesAndArchivesTheStory(t *testing.T) {
	e := setupImpl(t)
	story, execution, op := e.readyCandidate()
	assert.Equal(t, 3, op.Revision)

	got, err := e.publishCandidate(story.ID, op.ID, 3, "pub-1")
	require.NoError(t, err)
	assert.Equal(t, contracts.IntegrationOpPublishing, got.Status)
	assert.Equal(t, 4, got.Revision)
	assert.Equal(t, "pub-1", got.PublishKey)
	assert.Equal(t, contracts.StoryIntegrating, e.get(story.ID).Status)
	assert.Equal(t, op.ID, e.storyBranches(story.ID)[0].LeaseOwner, "the operation holds the branch of the idea while it publishes")

	again, err := e.publishCandidate(story.ID, op.ID, 3, "pub-1")
	require.NoError(t, err)
	assert.Equal(t, got, again, "the same request is the same publication")
	_, err = e.publishCandidate(story.ID, op.ID, 4, "pub-2")
	assert.ErrorIs(t, err, planning.ErrConflict, "another request while it publishes")

	lease, action := e.claimIntegration(contracts.KindIntegrationPublish)
	assert.Equal(t, contracts.IntegrationPublishSpec{OperationID: op.ID, StoryID: story.ID, StoryBranch: execution.Branch, StoryTip: "abc123def456", Target: "master",
		TargetTip: "0123456789ab", CandidateRef: "refs/heads/forge/integrations/" + op.ID, Candidate: candidateSHA}, *action.IntegrationPublish)
	e.complete(lease, integratedAt(candidateSHA))

	got = e.operation(story.ID, op.ID)
	assert.Equal(t, contracts.IntegrationOpIntegrated, got.Status, got.Reason)
	assert.Equal(t, contracts.CheckpointCompleted, got.Checkpoint)
	assert.Equal(t, candidateSHA, got.ResultSHA)
	assert.NotNil(t, got.CompletedAt)
	assert.Equal(t, "MR-"+op.ID, got.MergeReportID)
	view := e.get(story.ID)
	assert.Equal(t, contracts.StoryIntegrated, view.Status)
	assert.Contains(t, view.StatusReason, "integrated into master at "+candidateSHA)
	assert.True(t, view.Archived, "an integrated idea is archived")
	assert.NotContains(t, e.listIDs(contracts.StoryFilter{}), story.ID)
	branch := e.storyBranches(story.ID)[0]
	assert.Equal(t, contracts.StoryBranchIntegrated, branch.Status)
	assert.Empty(t, branch.LeaseOwner, "the lease is given back")
	assert.Equal(t, "abc123def456", branch.TipSha, "the branch of the idea did not move")

	report, err := e.svc.MergeReport(e.ctx, got.MergeReportID)
	require.NoError(t, err)
	assert.Equal(t, contracts.MergeReportFinal, report.Status)
	assert.Equal(t, contracts.MergeOpIntegration, report.Operation)
	assert.Equal(t, contracts.MergeOutcomeIntegrated, report.Outcome)
	var content contracts.MergeReportContent
	require.NoError(t, json.Unmarshal(report.Content, &content))
	assert.True(t, content.TargetModified)
	assert.Equal(t, "master", content.Target)
	assert.Equal(t, execution.Branch, content.StoryBranch)
	assert.Equal(t, candidateSHA, content.SHAs.TargetTipAfter)
	assert.Equal(t, "0123456789ab", content.SHAs.TargetTipBefore)
	assert.Contains(t, report.ContentMD, "integración de `"+execution.Branch+"` en `master`")
	assert.Contains(t, report.ContentMD, "`master` **modificada** por esta operación")
	assert.Contains(t, report.ContentMD, "| Punta del destino después | `"+candidateSHA+"` |")

	tv, err := e.executions.Get(e.ctx, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionDelivered, tv.Status, "the task is not touched")

	replay, err := e.publishCandidate(story.ID, op.ID, 3, "pub-1")
	require.NoError(t, err)
	assert.Equal(t, contracts.IntegrationOpIntegrated, replay.Status, "replayed after it ended, it tells how it ended")
	_, err = e.svc.PrepareIntegration(e.ctx, story.ID, "key-2")
	assert.ErrorIs(t, err, planning.ErrConflict, "the idea is already integrated")
}

// Only the candidate the caller saw, at the revision it saw, of an operation
// waiting to be published, is published.
func TestPublishIntegrationPreconditions(t *testing.T) {
	e := setupImpl(t)
	story, _, op := e.readyCandidate()
	for _, tc := range []struct {
		req  contracts.PublishIntegrationRequest
		want error
	}{
		{contracts.PublishIntegrationRequest{CandidateSHA: candidateSHA, ExpectedRevision: 2}, planning.ErrConflict},
		{contracts.PublishIntegrationRequest{CandidateSHA: "other", ExpectedRevision: 3}, planning.ErrConflict},
		{contracts.PublishIntegrationRequest{CandidateSHA: "", ExpectedRevision: 3}, planning.ErrInvalid},
		{contracts.PublishIntegrationRequest{CandidateSHA: candidateSHA}, planning.ErrInvalid},
	} {
		_, err := e.svc.PublishIntegration(e.ctx, story.ID, op.ID, tc.req, "k")
		assert.ErrorIs(t, err, tc.want, "%+v", tc.req)
	}
	_, err := e.svc.PublishIntegration(e.ctx, story.ID, op.ID, contracts.PublishIntegrationRequest{CandidateSHA: candidateSHA, ExpectedRevision: 2}, "k")
	assert.ErrorContains(t, err, "it is at revision 3, not 2")
	_, err = e.publishCandidate("I-other", op.ID, 3, "k")
	assert.ErrorIs(t, err, planning.ErrNotFound)
	_, err = e.publishCandidate(story.ID, "IO-none", 3, "k")
	assert.ErrorIs(t, err, planning.ErrNotFound)
	got := e.operation(story.ID, op.ID)
	assert.Equal(t, contracts.IntegrationOpReady, got.Status)
	assert.Equal(t, 3, got.Revision, "nothing changed")

	preparing := setupImpl(t)
	ready, _ := preparing.readyStory()
	prep, err := preparing.svc.PrepareIntegration(preparing.ctx, ready.ID, "")
	require.NoError(t, err)
	_, err = preparing.publishCandidate(ready.ID, prep.ID, 1, "k")
	assert.ErrorIs(t, err, planning.ErrConflict, "the candidate is not checked yet")
}

// A publication that does not integrate: a candidate that went stale ends
// the operation and the idea is ready to integrate again; a target that
// cannot advance leaves the candidate ready, at a new revision, and it is
// published with a new request once the target is clean.
func TestPublicationsThatDoNotIntegrate(t *testing.T) {
	t.Run("stale", func(t *testing.T) {
		e := setupImpl(t)
		story, _, op := e.readyCandidate()
		_, err := e.publishCandidate(story.ID, op.ID, 3, "pub-1")
		require.NoError(t, err)
		lease, _ := e.claimIntegration(contracts.KindIntegrationPublish)
		e.complete(lease, contracts.IntegrationPublishOutput{Outcome: contracts.OutcomeStale, Candidate: candidateSHA, TargetTip: "m0ved0000000",
			Reason: "el destino master se movió de 0123456789 a m0ved00000"})

		got := e.operation(story.ID, op.ID)
		assert.Equal(t, contracts.IntegrationOpStale, got.Status)
		assert.Contains(t, got.Reason, "el destino master se movió")
		assert.Empty(t, got.ResultSHA)
		assert.NotNil(t, got.CompletedAt)
		view := e.get(story.ID)
		assert.Equal(t, contracts.StoryReadyToIntegrate, view.Status)
		assert.False(t, view.Archived)
		report, err := e.svc.MergeReport(e.ctx, "MR-"+op.ID)
		require.NoError(t, err)
		assert.Equal(t, contracts.MergeReportFinal, report.Status)
		assert.Equal(t, contracts.MergeOutcomeStale, report.Outcome)
		assert.Contains(t, report.ContentMD, "`master` **no se ha modificado**")

		next, err := e.svc.PrepareIntegration(e.ctx, story.ID, "key-2")
		require.NoError(t, err, "the candidate is regenerated in a new operation")
		assert.NotEqual(t, op.ID, next.ID)
	})
	t.Run("blocked", func(t *testing.T) {
		e := setupImpl(t)
		story, _, op := e.readyCandidate()
		_, err := e.publishCandidate(story.ID, op.ID, 3, "pub-1")
		require.NoError(t, err)
		lease, _ := e.claimIntegration(contracts.KindIntegrationPublish)
		e.complete(lease, contracts.IntegrationPublishOutput{Outcome: contracts.OutcomeBlocked, Candidate: candidateSHA, TargetTip: "0123456789ab",
			Reason: "master está desprotegida en /repo con cambios sin confirmar"})

		got := e.operation(story.ID, op.ID)
		assert.Equal(t, contracts.IntegrationOpReady, got.Status)
		assert.Contains(t, got.Reason, "cambios sin confirmar")
		assert.Equal(t, 5, got.Revision)
		assert.Nil(t, got.CompletedAt)
		assert.Equal(t, contracts.StoryIntegrating, e.get(story.ID).Status)
		report, err := e.svc.MergeReport(e.ctx, "MR-"+op.ID)
		require.NoError(t, err)
		assert.Equal(t, contracts.MergeReportProvisional, report.Status)
		assert.Equal(t, contracts.MergeOutcomePaused, report.Outcome)

		replay, err := e.publishCandidate(story.ID, op.ID, 3, "pub-1")
		require.NoError(t, err)
		assert.Equal(t, contracts.IntegrationOpReady, replay.Status, "the request that did not publish is answered as it ended")
		_, err = e.publishCandidate(story.ID, op.ID, 5, "pub-2")
		require.NoError(t, err)
		lease, _ = e.claimIntegration(contracts.KindIntegrationPublish)
		e.complete(lease, integratedAt(candidateSHA))
		assert.Equal(t, contracts.IntegrationOpIntegrated, e.operation(story.ID, op.ID).Status)
		assert.Equal(t, contracts.StoryIntegrated, e.get(story.ID).Status)
	})
}

// An idea its target already holds is integrated without a candidate: the
// operation ends without changes, and the idea is archived as integrated.
func TestAnStoryTheTargetAlreadyHoldsIsArchived(t *testing.T) {
	e := setupImpl(t)
	story, _ := e.readyStory()
	op, err := e.svc.PrepareIntegration(e.ctx, story.ID, "")
	require.NoError(t, err)
	lease, _ := e.claimPrepare()
	e.complete(lease, contracts.IntegrationPrepareOutput{Outcome: contracts.OutcomeNoChanges, StoryTip: "abc123def456", TargetTip: "abc123def456",
		Reason: "la idea en abc123def4 ya está contenida en master"})

	got := e.operation(story.ID, op.ID)
	assert.Equal(t, contracts.IntegrationOpNoChanges, got.Status)
	assert.Equal(t, contracts.CheckpointCompleted, got.Checkpoint)
	view := e.get(story.ID)
	assert.Equal(t, contracts.StoryIntegrated, view.Status)
	assert.Contains(t, view.StatusReason, "master already holds the idea")
	assert.True(t, view.Archived)
	assert.Equal(t, contracts.StoryBranchIntegrated, e.storyBranches(story.ID)[0].Status)
	report, err := e.svc.MergeReport(e.ctx, "MR-"+op.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.MergeReportFinal, report.Status)
	assert.Equal(t, contracts.MergeOutcomeNoChanges, report.Outcome)
}

// Cancelling an operation that waits to be published records it cancelled
// and frees the idea, which is ready to integrate again; the runner removes
// the candidate, and the report is final with what it removed. The candidate
// cannot be cancelled while it is published.
func TestCancellingAnIntegration(t *testing.T) {
	e := setupImpl(t)
	story, _, op := e.readyCandidate()
	got, err := e.svc.CancelIntegration(e.ctx, story.ID, op.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.IntegrationOpCancelled, got.Status)
	assert.Equal(t, "cancelled by a person", got.Reason)
	assert.NotNil(t, got.CompletedAt)
	assert.Equal(t, contracts.StoryReadyToIntegrate, e.get(story.ID).Status)
	assert.Empty(t, e.storyBranches(story.ID)[0].LeaseOwner)
	again, err := e.svc.CancelIntegration(e.ctx, story.ID, op.ID)
	require.NoError(t, err)
	assert.Equal(t, got, again)

	lease, action := e.claimIntegration(contracts.KindIntegrationCancel)
	assert.Equal(t, candidateSHA, action.IntegrationCancel.Candidate)
	e.complete(lease, contracts.IntegrationCancelOutput{Outcome: contracts.OutcomeCancelled, Cleaned: []string{"refs/heads/forge/integrations/" + op.ID}})
	report, err := e.svc.MergeReport(e.ctx, "MR-"+op.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.MergeReportFinal, report.Status)
	assert.Equal(t, contracts.MergeOutcomeCancelled, report.Outcome)
	assert.Contains(t, report.ContentMD, "- Eliminado: `refs/heads/forge/integrations/"+op.ID+"`")

	next, err := e.svc.PrepareIntegration(e.ctx, story.ID, "key-2")
	require.NoError(t, err)
	lease, spec := e.claimPrepare()
	e.complete(lease, contracts.IntegrationPrepareOutput{Outcome: contracts.OutcomePrepared, CandidateRef: spec.CandidateRef, Candidate: candidateSHA,
		CandidateTree: "7ree", StoryTip: "abc123def456", StoryTree: "7ree", TargetTip: "0123456789ab", MergeBase: "0123456789ab", FastForward: true})
	_, err = e.publishCandidate(story.ID, next.ID, 3, "pub-1")
	require.NoError(t, err)
	_, err = e.svc.CancelIntegration(e.ctx, story.ID, next.ID)
	assert.ErrorIs(t, err, planning.ErrConflict, "not while it is published")
	_, err = e.svc.CancelIntegration(e.ctx, story.ID, op.ID)
	require.NoError(t, err, "the cancelled one is still cancelled")
	_, err = e.svc.CancelIntegration(e.ctx, "I-other", next.ID)
	assert.ErrorIs(t, err, planning.ErrNotFound)
}

// A crash after the target reached the candidate, before the platform
// recorded the end of the operation, is completed by the reconciliation:
// without publishing again, the operation is integrated, the idea archived
// and the same report closed. A result stored but never applied is applied.
func TestReconcileCompletesAnIntegrationAfterACrash(t *testing.T) {
	t.Run("after ref_advanced", func(t *testing.T) {
		e := setupImpl(t)
		story, _, op := e.readyCandidate()
		_, err := e.publishCandidate(story.ID, op.ID, 3, "pub-1")
		require.NoError(t, err)
		e.executions.SetIntegrations(&failingIntegrations{svc: e.svc, failOn: contracts.IntegrationOpIntegrated})
		lease, _ := e.claimIntegration(contracts.KindIntegrationPublish)
		e.complete(lease, integratedAt(candidateSHA))

		got := e.operation(story.ID, op.ID)
		assert.Equal(t, contracts.IntegrationOpPublishing, got.Status)
		assert.Equal(t, contracts.CheckpointRefAdvanced, got.Checkpoint, "the platform knows the target reached the candidate")
		assert.Equal(t, candidateSHA, got.ResultSHA)
		assert.Equal(t, contracts.StoryIntegrating, e.get(story.ID).Status)
		report, err := e.svc.MergeReport(e.ctx, "MR-"+op.ID)
		require.NoError(t, err)
		assert.Equal(t, contracts.MergeReportProvisional, report.Status)

		e.executions.SetIntegrations(e.svc)
		require.NoError(t, e.svc.Reconcile(e.ctx))
		got = e.operation(story.ID, op.ID)
		assert.Equal(t, contracts.IntegrationOpIntegrated, got.Status, got.Reason)
		assert.Equal(t, contracts.CheckpointCompleted, got.Checkpoint)
		assert.Equal(t, contracts.StoryIntegrated, e.get(story.ID).Status)
		report, err = e.svc.MergeReport(e.ctx, "MR-"+op.ID)
		require.NoError(t, err)
		assert.Equal(t, contracts.MergeReportFinal, report.Status, "the same report is closed")
		assert.Equal(t, contracts.MergeOutcomeIntegrated, report.Outcome)
		lease, err = e.queue.ClaimFor(e.ctx, "runner-1", publishCaps)
		require.NoError(t, err)
		assert.Equal(t, contracts.KindCleanupStory, lease.Kind, "only the cleanup of the archived idea is queued")
		_, err = e.queue.ClaimFor(e.ctx, "runner-1", publishCaps)
		assert.ErrorIs(t, err, work.ErrNoWork, "nothing is published again")
		require.NoError(t, e.svc.Reconcile(e.ctx))
		assert.Equal(t, got, e.operation(story.ID, op.ID), "repeated, the reconciliation changes nothing")
	})
	t.Run("result never applied", func(t *testing.T) {
		e := setupImpl(t)
		story, _, op := e.readyCandidate()
		_, err := e.publishCandidate(story.ID, op.ID, 3, "pub-1")
		require.NoError(t, err)
		lease, _ := e.claimIntegration(contracts.KindIntegrationPublish)
		raw, err := json.Marshal(integratedAt(candidateSHA))
		require.NoError(t, err)
		_, err = e.queue.Complete(e.ctx, work.ResultSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt,
			InputGitCommit: lease.InputGitCommit, IdempotencyKey: lease.WorkItemID, Output: raw})
		require.NoError(t, err) // the server stops before applying it

		require.NoError(t, e.svc.Reconcile(e.ctx))
		assert.Equal(t, contracts.IntegrationOpIntegrated, e.operation(story.ID, op.ID).Status)
		assert.Equal(t, contracts.StoryIntegrated, e.get(story.ID).Status)
	})
}

// The reconciliation also settles what disagrees with the task for good: an
// end the task reached but could not record is recorded, and a publication
// the task never started leaves the candidate ready again (after a grace
// period, so as not to race the request that is starting it).
func TestReconcileSettlesOperationsThatDisagreeWithTheirExecution(t *testing.T) {
	t.Run("an end not recorded", func(t *testing.T) {
		e := setupImpl(t)
		story, _, op := e.readyCandidate()
		_, err := e.publishCandidate(story.ID, op.ID, 3, "pub-1")
		require.NoError(t, err)
		e.executions.SetIntegrations(&failingIntegrations{svc: e.svc, failOn: contracts.IntegrationOpStale})
		lease, _ := e.claimIntegration(contracts.KindIntegrationPublish)
		e.complete(lease, contracts.IntegrationPublishOutput{Outcome: contracts.OutcomeStale, Candidate: candidateSHA, Reason: "el destino se movió"})
		require.Equal(t, contracts.IntegrationOpPublishing, e.operation(story.ID, op.ID).Status)

		e.executions.SetIntegrations(e.svc)
		require.NoError(t, e.svc.Reconcile(e.ctx))
		got := e.operation(story.ID, op.ID)
		assert.Equal(t, contracts.IntegrationOpStale, got.Status)
		assert.Contains(t, got.Reason, "el destino se movió")
		assert.Equal(t, contracts.StoryReadyToIntegrate, e.get(story.ID).Status)
	})
	t.Run("a publication never started", func(t *testing.T) {
		e := setupImpl(t)
		story, _, op := e.readyCandidate()
		// The request recorded it and the server stopped before handing it
		// to the task.
		rows, err := db.New(e.pool).StartIntegrationPublish(e.ctx, db.StartIntegrationPublishParams{ID: op.ID, PublishKey: "pub-1", UpdatedAt: e.now,
			ExpectedRevision: 3, CandidateSha: candidateSHA})
		require.NoError(t, err)
		require.EqualValues(t, 1, rows)

		require.NoError(t, e.svc.Reconcile(e.ctx))
		assert.Equal(t, contracts.IntegrationOpPublishing, e.operation(story.ID, op.ID).Status, "within the grace period nothing changes")
		e.now = e.now.Add(2 * time.Minute)
		require.NoError(t, e.svc.Reconcile(e.ctx))
		got := e.operation(story.ID, op.ID)
		assert.Equal(t, contracts.IntegrationOpReady, got.Status)
		assert.Contains(t, got.Reason, "did not start")
		assert.Empty(t, got.PublishKey, "the request can be repeated")
		_, err = e.publishCandidate(story.ID, op.ID, got.Revision, "pub-1")
		require.NoError(t, err)
		lease, _ := e.claimIntegration(contracts.KindIntegrationPublish)
		e.complete(lease, integratedAt(candidateSHA))
		assert.Equal(t, contracts.StoryIntegrated, e.get(story.ID).Status)
	})
}
