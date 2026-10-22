package circuit_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/internal/work"
	"dor/pkg/contracts"
)

// readyCandidate is readyExecution with its idea prepared as IO-1 on a target
// that did not move: the candidate m1 (tree t1) is ready to be published.
// What the fakes recorded until then is cleared.
func readyCandidate(t *testing.T) (*circuit.Circuit, *work.Queue, *fakePublications, *fakeIntegrations, string) {
	t.Helper()
	c, q, pubs, ins, id := readyExecution(t, false)
	prepareIO1(t, c, id)
	preparation(t, c, q, mergedAt("b4se", "t1"))
	require.Equal(t, contracts.IntegrationOpReady, get(t, c, id).StoryIntegration.Status)
	pubs.acquired, pubs.released, pubs.reports, ins.records = nil, nil, nil, nil
	return c, q, pubs, ins, id
}

func publishIO1(t *testing.T, c *circuit.Circuit, id string) contracts.ExecutionView {
	t.Helper()
	view, err := c.PublishIntegration(context.Background(), id, circuit.IntegrationPublishRequest{OperationID: "IO-1", Candidate: "m1"})
	require.NoError(t, err)
	return view
}

// publication runs the next item, which must be the publication of IO-1,
// with output, and returns its action.
func publication(t *testing.T, c *circuit.Circuit, q *work.Queue, output contracts.IntegrationPublishOutput) contracts.RunnerAction {
	t.Helper()
	lease, action := claimFor(t, q, "r1", caps("opus", "haiku"))
	require.Equal(t, contracts.KindIntegrationPublish, lease.Kind, lease.WorkItemID)
	require.NotNil(t, action.IntegrationPublish)
	complete(t, c, q, lease, output)
	return action
}

// integratedOut is the runner reporting main at the candidate m1.
func integratedOut() contracts.IntegrationPublishOutput {
	return contracts.IntegrationPublishOutput{Outcome: contracts.OutcomeIntegrated, Candidate: "m1", TargetTip: "m1", StoryTip: "s1",
		Cleaned: []string{"refs/heads/forge/integrations/IO-1"}}
}

// integrationReports are the merge reports of integrations recorded, in
// order.
func integrationReports(pubs *fakePublications) []circuit.PublicationReport {
	var out []circuit.PublicationReport
	for _, r := range pubs.reports {
		if r.Content.Operation == contracts.MergeOpIntegration {
			out = append(out, r)
		}
	}
	return out
}

func lastIntegrationEvent(t *testing.T, view contracts.ExecutionView) contracts.ExecutionEvent {
	t.Helper()
	events := eventsOf(view, contracts.EventIntegration)
	require.NotEmpty(t, events)
	return events[len(events)-1]
}

// Publishing the checked candidate moves the target, and only that: the
// runner advances it to exactly the candidate under the lease of the branch
// of the idea. The platform records the target at the candidate
// (ref_advanced), then the operation integrated (completed); the lease is
// given back, the merge report is final and says that the target changed,
// and the task is not touched. Asked again, the operation is returned as it
// is, and the idea is not integrated a second time.
func TestPublishingTheCandidateIntegratesTheStory(t *testing.T) {
	ctx := context.Background()
	c, q, pubs, ins, id := readyCandidate(t)
	view := publishIO1(t, c, id)
	in := view.StoryIntegration
	assert.Equal(t, contracts.IntegrationOpPublishing, in.Status)
	assert.Equal(t, contracts.CheckpointChecked, in.Checkpoint)
	assert.Equal(t, 1, in.Publications)
	assert.Equal(t, []string{"IB-1/IO-1"}, pubs.acquired, "the operation holds the branch of the idea while it publishes")
	assert.Equal(t, contracts.ExecutionDelivered, view.Status)

	action := publication(t, c, q, integratedOut())
	assert.Equal(t, &contracts.IntegrationPublishSpec{OperationID: "IO-1", StoryID: "I-1", StoryBranch: "forge/the_idea", StoryTip: "s1", Target: "main",
		TargetTip: "b4se", CandidateRef: "refs/heads/forge/integrations/IO-1", Candidate: "m1"}, action.IntegrationPublish)
	assert.Equal(t, "main", action.Workspace.BaseRef)
	assert.Nil(t, action.Workspace.Integration, "the publication does not run in the worktree of the checks")

	view = get(t, c, id)
	in = view.StoryIntegration
	assert.Equal(t, contracts.IntegrationOpIntegrated, in.Status, in.Reason)
	assert.Equal(t, contracts.CheckpointCompleted, in.Checkpoint)
	assert.Equal(t, "m1", in.Result)
	assert.Equal(t, []string{"refs/heads/forge/integrations/IO-1"}, in.Cleaned)
	assert.Equal(t, contracts.ExecutionDelivered, view.Status, "the task is not touched")
	assert.Equal(t, []string{"publishing/checked", "publishing/ref_advanced", "integrated/completed"}, ins.statuses())
	assert.Equal(t, "m1", ins.records[2].Integration.Result)
	assert.Equal(t, []string{"IB-1/IO-1"}, pubs.released)
	event := lastIntegrationEvent(t, view)
	assert.Equal(t, contracts.ReasonIntegrated, event.Reason)
	assert.Equal(t, "integration_publish", event.StepID)
	assert.Equal(t, "b4se", event.OldCommit)
	assert.Equal(t, "m1", event.NewCommit)

	reports := integrationReports(pubs)
	require.Len(t, reports, 2)
	assert.False(t, reports[0].Final)
	assert.Equal(t, contracts.MergeOutcomeInProgress, reports[0].Content.Outcome)
	assert.Equal(t, contracts.IntegrationOpPublishing, reports[0].Content.Phase)
	assert.False(t, reports[0].Content.TargetModified)
	final := reports[1]
	assert.True(t, final.Final)
	assert.Equal(t, "IO-1", final.OperationID)
	assert.Equal(t, contracts.MergeOutcomeIntegrated, final.Content.Outcome)
	assert.True(t, final.Content.TargetModified)
	assert.True(t, final.Content.LocalOnly)
	assert.Equal(t, "main", final.Content.Target)
	assert.Equal(t, contracts.MergeReportSHAs{StoryBase: "b4se", StoryTipBefore: "s1", StoryTipAfter: "s1", TargetTipBefore: "b4se", TargetTipAfter: "m1", MergeBase: "b4se",
		Candidate: "m1", CandidateTree: "t1", Commit: "m1"}, final.Content.SHAs)
	require.Len(t, final.Content.Checks, 2)
	for _, check := range final.Content.Checks {
		assert.Equal(t, contracts.CheckModeReused, check.Mode, check.ID)
		assert.Equal(t, contracts.CheckPassed, check.Status, check.ID)
	}
	assert.Equal(t, "MR-IO-1", in.MergeReportID)
	assert.True(t, in.ReportFinal)
	noWork(t, q)

	again, err := c.PublishIntegration(ctx, id, circuit.IntegrationPublishRequest{OperationID: "IO-1", Candidate: "m1"})
	require.NoError(t, err)
	assert.Equal(t, in, again.StoryIntegration, "asked again, the operation is returned as it is")
	_, err = c.PrepareIntegration(ctx, id, circuit.IntegrationRequest{OperationID: "IO-2", Target: "main"})
	assert.ErrorIs(t, err, circuit.ErrConflict, "the idea is already in its target")
	noWork(t, q)
}

// A candidate that no longer holds is not published: a target, idea or
// candidate branch that moved makes the operation stale (a new one prepares
// it again), and a target that already contains the idea leaves nothing to
// integrate; both end it, with a final report. A target that cannot advance
// leaves the candidate ready to be published again, with the reason.
func TestPublishingACandidateThatNoLongerHolds(t *testing.T) {
	cases := []struct {
		name       string
		out        contracts.IntegrationPublishOutput
		status     string
		checkpoint string
		event      string
		outcome    string
		final      bool
	}{
		{"stale", contracts.IntegrationPublishOutput{Outcome: contracts.OutcomeStale, Candidate: "m1", TargetTip: "m0ved", StoryTip: "s1",
			Reason: "el destino main se movió de b4se a m0ved"}, contracts.IntegrationOpStale, contracts.CheckpointChecked, contracts.ReasonStale,
			contracts.MergeOutcomeStale, true},
		{"no changes", contracts.IntegrationPublishOutput{Outcome: contracts.OutcomeNoChanges, Candidate: "m1", TargetTip: "s1", StoryTip: "s1",
			Reason: "main ya contiene la idea"}, contracts.IntegrationOpNoChanges, contracts.CheckpointCompleted, contracts.ReasonNoChanges,
			contracts.MergeOutcomeNoChanges, true},
		{"blocked", contracts.IntegrationPublishOutput{Outcome: contracts.OutcomeBlocked, Candidate: "m1", TargetTip: "b4se", StoryTip: "s1",
			Reason: "main está desprotegida en /repo con cambios sin confirmar"}, contracts.IntegrationOpReady, contracts.CheckpointChecked,
			contracts.ReasonNotPublished, contracts.MergeOutcomePaused, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			c, q, pubs, ins, id := readyCandidate(t)
			publishIO1(t, c, id)
			publication(t, c, q, tc.out)

			view := get(t, c, id)
			in := view.StoryIntegration
			assert.Equal(t, tc.status, in.Status)
			assert.Equal(t, tc.checkpoint, in.Checkpoint)
			assert.Equal(t, tc.out.Reason, in.Reason)
			assert.Empty(t, in.Result, "the target did not reach the candidate")
			assert.Equal(t, tc.event, lastIntegrationEvent(t, view).Reason)
			assert.Equal(t, []string{"publishing/checked", tc.status + "/" + tc.checkpoint}, ins.statuses())
			assert.Equal(t, []string{"IB-1/IO-1"}, pubs.released)
			reports := integrationReports(pubs)
			last := reports[len(reports)-1]
			assert.Equal(t, tc.final, last.Final)
			assert.Equal(t, tc.outcome, last.Content.Outcome)
			assert.False(t, last.Content.TargetModified)
			assert.Contains(t, last.Content.Reason, tc.out.Reason)
			assert.Equal(t, contracts.ExecutionDelivered, view.Status)
			noWork(t, q)

			switch tc.status {
			case contracts.IntegrationOpReady:
				view = publishIO1(t, c, id)
				assert.Equal(t, 2, view.StoryIntegration.Publications, "published again once the target is clean")
				assert.Empty(t, view.StoryIntegration.Reason)
				publication(t, c, q, integratedOut())
				assert.Equal(t, contracts.IntegrationOpIntegrated, get(t, c, id).StoryIntegration.Status)
			case contracts.IntegrationOpStale:
				view, err := c.PrepareIntegration(ctx, id, circuit.IntegrationRequest{OperationID: "IO-2", Target: "main"})
				require.NoError(t, err, "a stale candidate is prepared again in a new operation")
				assert.Equal(t, "IO-2", view.StoryIntegration.OperationID)
				assert.Zero(t, view.StoryIntegration.Publications)
				assert.False(t, view.StoryIntegration.ReportFinal)
			default:
				_, err := c.PrepareIntegration(ctx, id, circuit.IntegrationRequest{OperationID: "IO-2", Target: "main"})
				assert.ErrorIs(t, err, circuit.ErrConflict)
			}
		})
	}
}

// Only the checked candidate of the current operation is published, while
// it is ready and the branch of the idea is free.
func TestPublishIntegrationPreconditions(t *testing.T) {
	ctx := context.Background()
	t.Run("not ready", func(t *testing.T) {
		c, q, _, _, id := readyExecution(t, false)
		_, err := c.PublishIntegration(ctx, id, circuit.IntegrationPublishRequest{OperationID: "IO-1", Candidate: "m1"})
		assert.ErrorIs(t, err, circuit.ErrConflict, "no integration yet")
		prepareIO1(t, c, id)
		_, err = c.PublishIntegration(ctx, id, circuit.IntegrationPublishRequest{OperationID: "IO-1", Candidate: ""})
		assert.ErrorIs(t, err, circuit.ErrConflict, "still preparing")
		_, err = c.PublishIntegration(ctx, "T-none", circuit.IntegrationPublishRequest{OperationID: "IO-1", Candidate: "m1"})
		assert.ErrorIs(t, err, circuit.ErrNotFound)
		_ = q
	})
	t.Run("another candidate or operation", func(t *testing.T) {
		c, q, pubs, _, id := readyCandidate(t)
		for _, req := range []circuit.IntegrationPublishRequest{{OperationID: "IO-1", Candidate: "m2"}, {OperationID: "IO-2", Candidate: "m1"}} {
			_, err := c.PublishIntegration(ctx, id, req)
			assert.ErrorIs(t, err, circuit.ErrConflict, "%+v", req)
		}
		assert.Empty(t, pubs.acquired)
		assert.Equal(t, contracts.IntegrationOpReady, get(t, c, id).StoryIntegration.Status)
		noWork(t, q)
	})
	t.Run("lease held", func(t *testing.T) {
		c, q, pubs, ins, id := readyCandidate(t)
		pubs.other = true
		_, err := c.PublishIntegration(ctx, id, circuit.IntegrationPublishRequest{OperationID: "IO-1", Candidate: "m1"})
		assert.ErrorIs(t, err, circuit.ErrConflict)
		in := get(t, c, id).StoryIntegration
		assert.Equal(t, contracts.IntegrationOpReady, in.Status)
		assert.Zero(t, in.Publications)
		assert.Empty(t, ins.records)
		noWork(t, q)
	})
}

// A run of the publication that fails for good leaves the candidate ready
// to be published again: nothing says whether the target moved, and the
// next publication finds out without publishing twice.
func TestAPublicationThatFailsLeavesTheCandidateReady(t *testing.T) {
	c, q, pubs, ins, id := readyCandidate(t)
	publishIO1(t, c, id)
	lease, _ := claimFor(t, q, "r1", caps("opus", "haiku"))
	sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt, ErrorKind: "workspace"}
	require.NoError(t, q.Fail(context.Background(), sub))
	require.NoError(t, c.FailureRecorded(context.Background(), sub, "git update-ref: cannot lock ref"))

	view := get(t, c, id)
	in := view.StoryIntegration
	assert.Equal(t, contracts.IntegrationOpReady, in.Status)
	assert.Equal(t, contracts.CheckpointChecked, in.Checkpoint)
	assert.Contains(t, in.Reason, "integration_publish failed: workspace")
	assert.Contains(t, in.Reason, "nothing says whether main moved")
	assert.Equal(t, "git update-ref: cannot lock ref", in.Diagnostics)
	assert.Equal(t, contracts.ExecutionDelivered, view.Status, "the task is not blocked")
	assert.Equal(t, []string{"publishing/checked", "ready/checked"}, ins.statuses())
	assert.Equal(t, []string{"IB-1/IO-1"}, pubs.released)
	reports := integrationReports(pubs)
	assert.Equal(t, contracts.MergeOutcomePaused, reports[len(reports)-1].Content.Outcome)
	assert.False(t, reports[len(reports)-1].Final)

	publishIO1(t, c, id)
	out := integratedOut()
	out.AlreadyIntegrated = true
	publication(t, c, q, out)
	assert.Equal(t, contracts.IntegrationOpIntegrated, get(t, c, id).StoryIntegration.Status)
}

// A crash after the target reached the candidate, before the platform
// recorded the end of the operation, is completed by the reconciliation
// after the restart: from the checkpoint ref_advanced, without publishing
// again, closing the same merge report.
func TestACrashAfterTheTargetAdvancedIsCompletedWithoutPublishingAgain(t *testing.T) {
	ctx := context.Background()
	c, q, pubs, ins, id := readyCandidate(t)
	store := circuit.NewMemStore()
	require.NoError(t, c.Restore(ctx, store))
	publishIO1(t, c, id)
	ins.failOn = contracts.IntegrationOpIntegrated
	publication(t, c, q, integratedOut())

	in := get(t, c, id).StoryIntegration
	assert.Equal(t, contracts.IntegrationOpPublishing, in.Status)
	assert.Equal(t, contracts.CheckpointRefAdvanced, in.Checkpoint, "the target reached the candidate")
	assert.Equal(t, "m1", in.Result)
	assert.Contains(t, in.Reason, "main reached the candidate m1, but the platform could not record it yet")
	assert.Equal(t, []string{"publishing/checked", "publishing/ref_advanced"}, ins.statuses())
	assert.Empty(t, pubs.released, "the operation still holds the branch of the idea")
	for _, r := range integrationReports(pubs) {
		assert.False(t, r.Final)
	}

	restored := circuit.New(q, func() time.Time { return t0 })
	require.NoError(t, restored.Restore(ctx, store))
	pubs2, ins2 := &fakePublications{}, &fakeIntegrations{}
	restored.SetPublications(pubs2)
	restored.SetIntegrations(ins2)
	require.NoError(t, restored.ReconcileIntegrations(ctx))

	view := get(t, restored, id)
	in = view.StoryIntegration
	assert.Equal(t, contracts.IntegrationOpIntegrated, in.Status, in.Reason)
	assert.Equal(t, contracts.CheckpointCompleted, in.Checkpoint)
	assert.Empty(t, in.Reason)
	assert.Equal(t, []string{"publishing/ref_advanced", "integrated/completed"}, ins2.statuses())
	assert.Equal(t, []string{"IB-1/IO-1"}, pubs2.released)
	reports := integrationReports(pubs2)
	require.Len(t, reports, 1)
	assert.True(t, reports[0].Final)
	assert.Equal(t, "IO-1", reports[0].OperationID, "the same report is closed")
	assert.Equal(t, contracts.MergeOutcomeIntegrated, reports[0].Content.Outcome)
	assert.Equal(t, contracts.ExecutionDelivered, view.Status)
	noWork(t, q)

	require.NoError(t, restored.ReconcileIntegrations(ctx))
	assert.Len(t, ins2.records, 2, "repeated, the reconciliation changes nothing")
	assert.Len(t, integrationReports(pubs2), 1)
}

// A result stored while the server was stopping, but never applied, is
// applied by the reconciliation after the restart.
func TestALostResultOfThePublicationIsApplied(t *testing.T) {
	ctx := context.Background()
	c, q, _, _, id := readyCandidate(t)
	store := circuit.NewMemStore()
	require.NoError(t, c.Restore(ctx, store))
	publishIO1(t, c, id)
	lease, _ := claimFor(t, q, "r1", caps("opus", "haiku"))
	raw, err := json.Marshal(integratedOut())
	require.NoError(t, err)
	_, err = q.Complete(ctx, work.ResultSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt,
		InputGitCommit: lease.InputGitCommit, IdempotencyKey: "k", Output: raw})
	require.NoError(t, err)

	restored := circuit.New(q, func() time.Time { return t0 })
	require.NoError(t, restored.Restore(ctx, store))
	ins := &fakeIntegrations{}
	restored.SetIntegrations(ins)
	restored.SetPublications(&fakePublications{})
	require.Equal(t, contracts.IntegrationOpPublishing, get(t, restored, id).StoryIntegration.Status)
	require.NoError(t, restored.ReconcileIntegrations(ctx))

	view := get(t, restored, id)
	assert.Equal(t, contracts.IntegrationOpIntegrated, view.StoryIntegration.Status)
	assert.Equal(t, []string{"publishing/ref_advanced", "integrated/completed"}, ins.statuses())
	last := view.Attempts[len(view.Attempts)-1]
	assert.Equal(t, contracts.KindIntegrationPublish, last.Kind)
	assert.Equal(t, contracts.OutcomeIntegrated, last.Outcome)
	assert.NotNil(t, last.EndedAt)
	noWork(t, q)
}

// Cancelling an operation that waits to be published records it cancelled
// at once (the branch of the idea is free again and another operation can
// start) and has the runner remove its candidate branch and worktrees; the
// merge report is final once that is done, with what was removed and what
// was left. Cancelled again, it is returned as it is.
func TestCancellingAnIntegrationRemovesItsCandidate(t *testing.T) {
	ctx := context.Background()
	c, q, pubs, ins, id := readyCandidate(t)
	view, err := c.CancelIntegration(ctx, id, "IO-1")
	require.NoError(t, err)
	in := view.StoryIntegration
	assert.Equal(t, contracts.IntegrationOpCancelled, in.Status)
	assert.Equal(t, contracts.CheckpointChecked, in.Checkpoint, "it got as far as the checked candidate")
	assert.Equal(t, "cancelled by a person", in.Reason)
	assert.Equal(t, []string{"cancelled/checked"}, ins.statuses())
	assert.Equal(t, []string{"IB-1/IO-1"}, pubs.released)
	event := lastIntegrationEvent(t, view)
	assert.Equal(t, contracts.ReasonCancelled, event.Reason)
	assert.Equal(t, "integration_cancel", event.StepID)
	reports := integrationReports(pubs)
	require.Len(t, reports, 1)
	assert.False(t, reports[0].Final, "final once what it left is removed")
	assert.Equal(t, contracts.IntegrationOpCancelled, reports[0].Content.Phase)

	again, err := c.CancelIntegration(ctx, id, "IO-1")
	require.NoError(t, err)
	assert.Equal(t, in, again.StoryIntegration)

	lease, action := claimFor(t, q, "r1", caps("opus", "haiku"))
	require.Equal(t, contracts.KindIntegrationCancel, lease.Kind)
	assert.Equal(t, &contracts.IntegrationCancelSpec{OperationID: "IO-1", StoryID: "I-1", StoryBranch: "forge/the_idea", Target: "main",
		CandidateRef: "refs/heads/forge/integrations/IO-1", Candidate: "m1"}, action.IntegrationCancel)
	complete(t, c, q, lease, contracts.IntegrationCancelOutput{Outcome: contracts.OutcomeCancelled, Cleaned: []string{"refs/heads/forge/integrations/IO-1"},
		Warnings: []string{"/w/check tenía cambios sin confirmar"}})

	in = get(t, c, id).StoryIntegration
	assert.Equal(t, []string{"refs/heads/forge/integrations/IO-1"}, in.Cleaned)
	assert.True(t, in.ReportFinal)
	reports = integrationReports(pubs)
	final := reports[len(reports)-1]
	assert.True(t, final.Final)
	assert.Equal(t, contracts.MergeOutcomeCancelled, final.Content.Outcome)
	assert.False(t, final.Content.TargetModified)
	assert.Equal(t, []string{"refs/heads/forge/integrations/IO-1"}, final.Content.Cleaned)
	assert.Equal(t, []string{"/w/check tenía cambios sin confirmar"}, final.Content.Warnings)
	noWork(t, q)

	view, err = c.PrepareIntegration(ctx, id, circuit.IntegrationRequest{OperationID: "IO-2", Target: "main"})
	require.NoError(t, err, "another operation can start")
	assert.Equal(t, contracts.IntegrationOpPreparing, view.StoryIntegration.Status)
}

// An operation is cancelled while it prepares, too: a preparation still in
// the queue never runs, and the result of one that was running is ignored;
// a merge in conflict waiting to be resolved is cancelled the same way. The
// removal of what they left runs next.
func TestCancellingAnIntegrationInFlight(t *testing.T) {
	ctx := context.Background()
	t.Run("preparation queued", func(t *testing.T) {
		c, q, _, _, id := readyExecution(t, false)
		view := prepareIO1(t, c, id)
		prep := view.Attempts[len(view.Attempts)-1]
		_, err := c.CancelIntegration(ctx, id, "IO-1")
		require.NoError(t, err)
		item, err := q.Get(ctx, prep.WorkItemID)
		require.NoError(t, err)
		assert.Equal(t, work.ItemFailed, item.Status)
		assert.True(t, item.CancelRequested)
		lease, action := claimFor(t, q, "r1", caps("opus", "haiku"))
		require.Equal(t, contracts.KindIntegrationCancel, lease.Kind, "the preparation never runs")
		assert.Empty(t, action.IntegrationCancel.Candidate, "no candidate is known yet")
		complete(t, c, q, lease, contracts.IntegrationCancelOutput{Outcome: contracts.OutcomeCancelled})
		assert.True(t, get(t, c, id).StoryIntegration.ReportFinal)
		noWork(t, q)
	})
	t.Run("preparation running", func(t *testing.T) {
		c, q, _, ins, id := readyExecution(t, false)
		prepareIO1(t, c, id)
		lease, _ := claimFor(t, q, "r1", caps("opus", "haiku"))
		_, err := c.CancelIntegration(ctx, id, "IO-1")
		require.NoError(t, err)
		item, err := q.Get(ctx, lease.WorkItemID)
		require.NoError(t, err)
		assert.True(t, item.CancelRequested, "the runner learns it on its next heartbeat")
		complete(t, c, q, lease, mergedAt("b4se", "t1"))
		in := get(t, c, id).StoryIntegration
		assert.Equal(t, contracts.IntegrationOpCancelled, in.Status, "its result is ignored")
		assert.Empty(t, in.Candidate)
		assert.Equal(t, []string{"cancelled/"}, ins.statuses())
		lease, _ = claimFor(t, q, "r1", caps("opus", "haiku"))
		assert.Equal(t, contracts.KindIntegrationCancel, lease.Kind)
	})
	t.Run("conflicts", func(t *testing.T) {
		c, q, _, _, id := readyExecution(t, false)
		prepareIO1(t, c, id)
		preparation(t, c, q, contracts.IntegrationPrepareOutput{Outcome: contracts.OutcomeConflicts, CandidateRef: "refs/heads/forge/integrations/IO-1",
			StoryTip: "s1", TargetTip: "m4in", Worktree: "/w/candidate", Reason: "1 conflicto",
			Conflicts: []contracts.IntegrationConflict{{Path: "a.go", Kind: contracts.ConflictContent, Code: "UU"}}})
		view, err := c.CancelIntegration(ctx, id, "IO-1")
		require.NoError(t, err)
		assert.Equal(t, contracts.IntegrationOpCancelled, view.StoryIntegration.Status)
		assert.Len(t, view.StoryIntegration.Conflicts, 1, "the conflicts it stopped on are kept")
		lease, _ := claimFor(t, q, "r1", caps("opus", "haiku"))
		assert.Equal(t, contracts.KindIntegrationCancel, lease.Kind)
	})
}

// The candidate cannot be cancelled while it is published, nor an
// operation that ended; when the cancellation cannot be recorded nothing is
// cancelled. A removal that fails still ends the cancellation, saying what
// could not be removed.
func TestCancelIntegrationPreconditionsAndFailures(t *testing.T) {
	ctx := context.Background()
	t.Run("publishing and ended", func(t *testing.T) {
		c, q, _, _, id := readyCandidate(t)
		publishIO1(t, c, id)
		_, err := c.CancelIntegration(ctx, id, "IO-1")
		assert.ErrorIs(t, err, circuit.ErrConflict)
		publication(t, c, q, integratedOut())
		_, err = c.CancelIntegration(ctx, id, "IO-1")
		assert.ErrorIs(t, err, circuit.ErrConflict)
		_, err = c.CancelIntegration(ctx, id, "IO-2")
		assert.ErrorIs(t, err, circuit.ErrConflict)
		noWork(t, q)
	})
	t.Run("not recorded", func(t *testing.T) {
		c, q, pubs, ins, id := readyCandidate(t)
		ins.fail = errors.New("database down")
		_, err := c.CancelIntegration(ctx, id, "IO-1")
		assert.ErrorContains(t, err, "database down")
		assert.Equal(t, contracts.IntegrationOpReady, get(t, c, id).StoryIntegration.Status)
		assert.Empty(t, pubs.released)
		noWork(t, q)
	})
	t.Run("removal fails", func(t *testing.T) {
		c, q, pubs, _, id := readyCandidate(t)
		_, err := c.CancelIntegration(ctx, id, "IO-1")
		require.NoError(t, err)
		lease, _ := claimFor(t, q, "r1", caps("opus", "haiku"))
		sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt, ErrorKind: "workspace"}
		require.NoError(t, q.Fail(ctx, sub))
		require.NoError(t, c.FailureRecorded(ctx, sub, "the repository is gone"))
		in := get(t, c, id).StoryIntegration
		assert.Equal(t, contracts.IntegrationOpCancelled, in.Status)
		require.Len(t, in.Warnings, 1)
		assert.Contains(t, in.Warnings[0], "could not be removed")
		assert.Contains(t, in.Warnings[0], "the repository is gone")
		reports := integrationReports(pubs)
		assert.True(t, reports[len(reports)-1].Final)
	})
}
