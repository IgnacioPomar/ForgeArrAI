package planning_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/internal/planning"
	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

// A person comments an operation in any status; the comments are listed in
// order, credentials are masked, and the final report keeps those made
// before it was closed.
func TestCommentsOnAnIntegration(t *testing.T) {
	e := setupImpl(t)
	story, _, op := e.readyCandidate()

	first, err := e.svc.AddIntegrationComment(e.ctx, story.ID, op.ID, contracts.AddIntegrationCommentRequest{Author: " ana ", Body: "  Revisado a mano  "})
	require.NoError(t, err)
	assert.Equal(t, contracts.IntegrationComment{ID: first.ID, Author: "ana", Body: "Revisado a mano", Kind: contracts.CommentKindComment, CreatedAt: first.CreatedAt}, first)
	_, err = e.svc.AddIntegrationComment(e.ctx, story.ID, op.ID, contracts.AddIntegrationCommentRequest{Body: "token ghp_abcdefghijklmnopqrstuvwxyz0123456789"})
	require.NoError(t, err)
	_, err = e.svc.AddIntegrationComment(e.ctx, story.ID, op.ID, contracts.AddIntegrationCommentRequest{Body: "   "})
	assert.ErrorIs(t, err, planning.ErrInvalid)
	_, err = e.svc.AddIntegrationComment(e.ctx, "I-other", op.ID, contracts.AddIntegrationCommentRequest{Body: "x"})
	assert.ErrorIs(t, err, planning.ErrNotFound)

	list, err := e.svc.IntegrationComments(e.ctx, story.ID, op.ID)
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.Equal(t, "Revisado a mano", list[0].Body)
	assert.NotContains(t, list[1].Body, "ghp_abcdefghijklmnopqrstuvwxyz0123456789")

	_, err = e.svc.CancelIntegration(e.ctx, story.ID, op.ID)
	require.NoError(t, err)
	lease, _ := e.claimIntegration(contracts.KindIntegrationCancel)
	e.complete(lease, contracts.IntegrationCancelOutput{Outcome: contracts.OutcomeCancelled})
	report, err := e.svc.MergeReport(e.ctx, "MR-"+op.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.MergeReportFinal, report.Status)
	assert.Equal(t, 2, commentsIn(t, report))
	assert.Contains(t, report.ContentMD, "## Comentarios")
	assert.Contains(t, report.ContentMD, "Revisado a mano")

	// After the report closed the API still takes comments, but the report is immutable.
	_, err = e.svc.AddIntegrationComment(e.ctx, story.ID, op.ID, contracts.AddIntegrationCommentRequest{Body: "tarde"})
	require.NoError(t, err)
	list, err = e.svc.IntegrationComments(e.ctx, story.ID, op.ID)
	require.NoError(t, err)
	assert.Len(t, list, 3)
	report, err = e.svc.MergeReport(e.ctx, "MR-"+op.ID)
	require.NoError(t, err)
	assert.Equal(t, 2, commentsIn(t, report))
}

// commentsIn counts the comments a merge report carries.
func commentsIn(t *testing.T, r contracts.MergeReport) int {
	t.Helper()
	var c contracts.MergeReportContent
	require.NoError(t, json.Unmarshal(r.Content, &c))
	return len(c.Comments)
}

// Only a failed operation whose candidate and revision the person saw can be
// integrated despite its checks, and it needs a reason; anything else leaves
// the operation as it was.
func TestOverrideNeedsAFailedOperation(t *testing.T) {
	e := setupImpl(t)
	story, _, op := e.readyCandidate()
	req := contracts.OverrideIntegrationRequest{CandidateSHA: candidateSHA, ExpectedRevision: op.Revision, Reason: "ya lo he revisado"}

	_, err := e.svc.OverrideIntegration(e.ctx, story.ID, op.ID, req, true, "")
	assert.ErrorIs(t, err, planning.ErrConflict, "a ready operation has nothing to override")
	bad := req
	bad.Reason = "  "
	_, err = e.svc.OverrideIntegration(e.ctx, story.ID, op.ID, bad, true, "")
	assert.ErrorIs(t, err, planning.ErrInvalid)
	bad = req
	bad.ExpectedRevision = 0
	_, err = e.svc.OverrideIntegration(e.ctx, story.ID, op.ID, bad, true, "")
	assert.ErrorIs(t, err, planning.ErrInvalid)
	_, err = e.svc.OverrideIntegration(e.ctx, "I-other", op.ID, req, true, "")
	assert.ErrorIs(t, err, planning.ErrNotFound)

	got := e.operation(story.ID, op.ID)
	assert.Equal(t, contracts.IntegrationOpReady, got.Status)
	assert.Nil(t, got.Override)
	assert.Equal(t, op.Revision, got.Revision)
	list, err := e.svc.IntegrationComments(e.ctx, story.ID, op.ID)
	require.NoError(t, err)
	assert.Empty(t, list, "a refused override leaves no comment")
}

// The lines the runner publishes for the work items of an operation are its
// transcript, in order, until the operation ends.
func TestIntegrationTranscript(t *testing.T) {
	e := setupImpl(t)
	story, _ := e.readyStory()
	op, err := e.svc.PrepareIntegration(e.ctx, story.ID, "key-1")
	require.NoError(t, err)

	page, err := e.svc.IntegrationTranscript(e.ctx, story.ID, op.ID, 0, 0)
	require.NoError(t, err)
	assert.Empty(t, page.Events)
	assert.False(t, page.Done, "the operation is in flight")

	lease, spec := e.claimPrepare()
	require.NoError(t, e.svc.AppendEvents(e.ctx, lease.WorkItemID, lease.Attempt, []contracts.RunEvent{
		{Seq: 1, Time: time.Now(), Stream: "runner", Line: "integration_prepare " + op.ID},
		{Seq: 2, Time: time.Now(), Stream: "runner", Line: "✔ candidata m3rge0000001"},
	}))
	e.complete(lease, contracts.IntegrationPrepareOutput{Outcome: contracts.OutcomePrepared, CandidateRef: spec.CandidateRef, Candidate: candidateSHA,
		CandidateTree: "7ree", StoryTip: "abc123def456", StoryTree: "7ree", TargetTip: "0123456789ab", MergeBase: "0123456789ab", FastForward: true})

	page, err = e.svc.IntegrationTranscript(e.ctx, story.ID, op.ID, 0, 0)
	require.NoError(t, err)
	require.Len(t, page.Events, 2)
	assert.True(t, strings.HasPrefix(page.Events[0].Line, "integration_prepare"))
	assert.Equal(t, lease.WorkItemID, page.Events[0].WorkItemID)
	assert.False(t, page.Done, "ready: it still waits to be published")
	rest, err := e.svc.IntegrationTranscript(e.ctx, story.ID, op.ID, page.Next, 0)
	require.NoError(t, err)
	assert.Empty(t, rest.Events, "after the cursor nothing is left")

	_, err = e.svc.CancelIntegration(e.ctx, story.ID, op.ID)
	require.NoError(t, err)
	page, err = e.svc.IntegrationTranscript(e.ctx, story.ID, op.ID, 0, 0)
	require.NoError(t, err)
	assert.True(t, page.Done, "the operation ended")
	_, err = e.svc.IntegrationTranscript(e.ctx, "I-other", op.ID, 0, 0)
	assert.ErrorIs(t, err, planning.ErrNotFound)
}

// When the circuit cannot apply the override of a failed operation, the
// platform undoes what it recorded: the operation is failed again, with its
// candidate and checkpoint, and the idea is ready to integrate. (Here the
// circuit still holds the operation ready, so it refuses: nothing failed.)
func TestOverrideThatTheCircuitRefusesIsUndone(t *testing.T) {
	e := setupImpl(t)
	story, _, op := e.readyCandidate()
	_, err := e.pool.Exec(e.ctx, `UPDATE integration_operations SET status = 'failed', checkpoint = 'candidate_created', reason = 'check review has findings',
		completed_at = now(), revision = revision + 1 WHERE id = $1`, op.ID)
	require.NoError(t, err)
	_, err = e.pool.Exec(e.ctx, `UPDATE stories SET status = 'READY_TO_INTEGRATE' WHERE id = $1`, story.ID)
	require.NoError(t, err)
	failed := e.operation(story.ID, op.ID)
	require.Equal(t, contracts.IntegrationOpFailed, failed.Status)

	_, err = e.svc.OverrideIntegration(e.ctx, story.ID, op.ID,
		contracts.OverrideIntegrationRequest{CandidateSHA: candidateSHA, ExpectedRevision: failed.Revision, Reason: "ya lo he revisado", Author: "ana"}, true, "")
	assert.ErrorIs(t, err, planning.ErrConflict)

	got := e.operation(story.ID, op.ID)
	assert.Equal(t, contracts.IntegrationOpFailed, got.Status)
	assert.Equal(t, contracts.CheckpointCandidateCreated, got.Checkpoint)
	assert.Equal(t, "check review has findings", got.Reason)
	assert.Equal(t, candidateSHA, got.CandidateSHA)
	assert.Nil(t, got.Override, "nothing stays recorded")
	assert.NotNil(t, got.CompletedAt)
	assert.Equal(t, contracts.StoryReadyToIntegrate, e.get(story.ID).Status)

	// A stale view of the operation is refused before anything changes.
	_, err = e.svc.OverrideIntegration(e.ctx, story.ID, op.ID,
		contracts.OverrideIntegrationRequest{CandidateSHA: candidateSHA, ExpectedRevision: failed.Revision - 1, Reason: "x"}, true, "")
	assert.ErrorIs(t, err, planning.ErrConflict)
	_, err = e.svc.OverrideIntegration(e.ctx, story.ID, op.ID,
		contracts.OverrideIntegrationRequest{CandidateSHA: "other", ExpectedRevision: got.Revision, Reason: "x"}, true, "")
	assert.ErrorIs(t, err, planning.ErrConflict)
}

// The sync of the target into the branch of an idea moves its tip with
// compare-and-swap, and has a merge report of its own.
func TestRecordStorySynced(t *testing.T) {
	e := setupImpl(t)
	story, execution := e.readyStory()
	synced := circuit.SyncedStory{StoryBranchID: execution.StoryBranchID, ExecutionID: execution.ID, ExpectedTip: "abc123def456", Tip: "5ync00000001"}

	require.NoError(t, e.svc.RecordStorySynced(e.ctx, synced))
	assert.Equal(t, "5ync00000001", e.storyBranches(story.ID)[0].TipSha)
	require.NoError(t, e.svc.RecordStorySynced(e.ctx, synced), "recording it again is harmless")
	stale := synced
	stale.Tip, stale.ExpectedTip = "5ync00000002", "abc123def456"
	assert.Error(t, e.svc.RecordStorySynced(e.ctx, stale), "the branch is not where the caller saw it")
	assert.Equal(t, "5ync00000001", e.storyBranches(story.ID)[0].TipSha)

	id, err := e.svc.RecordMergeReport(e.ctx, circuit.PublicationReport{StoryBranchID: execution.StoryBranchID, StoryID: story.ID, ExecutionID: execution.ID, OperationID: "SY-1", Final: true,
		Content: contracts.MergeReportContent{Operation: contracts.MergeOpSyncTarget, OperationID: "SY-1", Outcome: contracts.MergeOutcomeSynced, LocalOnly: true,
			SHAs: contracts.MergeReportSHAs{StoryTipBefore: "abc123def456", StoryTipAfter: "5ync00000001"}}})
	require.NoError(t, err)
	report, err := e.svc.MergeReport(e.ctx, id)
	require.NoError(t, err)
	assert.Equal(t, contracts.MergeOpSyncTarget, report.Operation)
	assert.Contains(t, report.ContentMD, "sincronización con el destino")
}

// redGate is the circuit of a task whose integration gate failed its tests on
// the candidate: it shows that evidence and takes note of the overrides it is
// asked for, instead of applying them.
type redGate struct {
	planning.Executions
	candidate string
	overrides []circuit.IntegrationOverrideRequest
}

func (r *redGate) Get(ctx context.Context, id string) (contracts.ExecutionView, error) {
	view, err := r.Executions.Get(ctx, id)
	view.Checks = append(view.Checks,
		contracts.CheckEvidence{CheckID: "unit-tests", Type: workflowdef.CheckUnit, Scope: workflowdef.ScopeIntegration, Status: contracts.CheckFailed, Commit: r.candidate},
		contracts.CheckEvidence{CheckID: "old-tests", Type: workflowdef.CheckUnit, Scope: workflowdef.ScopeIntegration, Status: contracts.CheckFailed, Commit: "0ther0000000"})
	return view, err
}

func (r *redGate) OverrideIntegration(ctx context.Context, id string, req circuit.IntegrationOverrideRequest) (contracts.ExecutionView, error) {
	r.overrides = append(r.overrides, req)
	return r.Executions.Get(ctx, id)
}

// F3.R11 (the planning half): integrating a candidate whose tests failed is
// refused, naming the checks, unless the person acknowledges the failing
// tests; with the acknowledgement the override reaches the circuit with its
// reason and author. A failure of another commit does not count.
func TestOverrideOfACandidateWithFailingTestsNeedsAnAcknowledgement(t *testing.T) {
	e := setupImpl(t)
	story, _, op := e.readyCandidate()
	gate := &redGate{Executions: e.executions, candidate: candidateSHA}
	e.svc.SetExecutions(gate)
	_, err := e.pool.Exec(e.ctx, `UPDATE integration_operations SET status = 'failed', checkpoint = 'candidate_created', reason = 'check unit-tests failed',
		completed_at = now(), revision = revision + 1 WHERE id = $1`, op.ID)
	require.NoError(t, err)
	_, err = e.pool.Exec(e.ctx, `UPDATE stories SET status = 'READY_TO_INTEGRATE' WHERE id = $1`, story.ID)
	require.NoError(t, err)
	failed := e.operation(story.ID, op.ID)
	req := contracts.OverrideIntegrationRequest{CandidateSHA: candidateSHA, ExpectedRevision: failed.Revision, Reason: "ya lo he revisado", Author: "ana"}

	_, err = e.svc.OverrideIntegration(e.ctx, story.ID, op.ID, req, false, "")
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), "unit-tests", "it names the tests that failed")
	assert.Contains(t, err.Error(), "acknowledge_failing_tests")
	assert.NotContains(t, err.Error(), "old-tests", "the evidence of another commit is not the candidate's")
	assert.Empty(t, gate.overrides, "the circuit was not asked")
	got := e.operation(story.ID, op.ID)
	assert.Equal(t, contracts.IntegrationOpFailed, got.Status)
	assert.Nil(t, got.Override, "nothing stays recorded")
	list, err := e.svc.IntegrationComments(e.ctx, story.ID, op.ID)
	require.NoError(t, err)
	assert.Empty(t, list)

	req.AcknowledgeFailingTests = true
	_, err = e.svc.OverrideIntegration(e.ctx, story.ID, op.ID, req, false, "")
	require.NoError(t, err)
	require.Len(t, gate.overrides, 1, "the override reached the circuit")
	assert.Equal(t, circuit.IntegrationOverrideRequest{OperationID: op.ID, Candidate: candidateSHA, By: "ana", Reason: "ya lo he revisado"}, gate.overrides[0])
	got = e.operation(story.ID, op.ID)
	require.NotNil(t, got.Override)
	assert.Equal(t, "ana", got.Override.By)
	assert.Equal(t, "ya lo he revisado", got.Override.Reason)
}
