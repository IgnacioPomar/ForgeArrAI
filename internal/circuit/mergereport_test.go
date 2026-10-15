package circuit_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/pkg/contracts"
)

// last is the latest report of the operation, and checkOf the entry of the
// check in a report.
func (f *fakePublications) last(t *testing.T) circuit.PublicationReport {
	t.Helper()
	require.NotEmpty(t, f.reports)
	return f.reports[len(f.reports)-1]
}

func checkOf(t *testing.T, c contracts.MergeReportContent, id string) contracts.MergeReportCheck {
	t.Helper()
	for _, k := range c.Checks {
		if k.ID == id {
			return k
		}
	}
	require.Failf(t, "check not in the report", "%s in %+v", id, c.Checks)
	return contracts.MergeReportCheck{}
}

// The publication of a unit is reported from the moment it starts: the
// reports in between are provisional and the one that ends it is final. A
// squash with the tree its tests passed on reports them as reused, with the
// tree, the configuration and the commit they come from.
func TestPublicationReportsReusedChecks(t *testing.T) {
	c, q := setup(t)
	pubs := &fakePublications{}
	c.SetPublications(pubs)
	task, err := c.Create(context.Background(), publishTask())
	require.NoError(t, err)
	implementUnit(t, c, q, "c1", "agent_1", "b4se", "t1")
	op := publishPhase(t, c, q, contracts.PublishPrepare, prepared1("s1", "t1", "b4se")).PublishUnit.OperationID

	mid := pubs.last(t)
	assert.False(t, mid.Final)
	assert.Equal(t, contracts.MergeOutcomeInProgress, mid.Content.Outcome)
	assert.Equal(t, contracts.PublicationAdvancing, mid.Content.Phase)
	k := checkOf(t, mid.Content, circuit.StepTests)
	assert.Equal(t, contracts.CheckModeReused, k.Mode)
	assert.Equal(t, contracts.CheckPassed, k.Status)
	assert.Equal(t, "c1", k.SourceCommit)
	assert.Equal(t, "s1", k.Commit)
	assert.Equal(t, "t1", k.Tree)
	assert.NotEmpty(t, k.ConfigHash)

	publishPhase(t, c, q, contracts.PublishAdvance, publishedAt("s1", "t1"))
	r := pubs.last(t)
	assert.True(t, r.Final)
	assert.Equal(t, "IB-1", r.IdeaBranchID)
	assert.Equal(t, "I-1", r.IdeaID)
	assert.Equal(t, task.ID, r.TaskID)
	assert.Equal(t, op, r.OperationID)
	got := r.Content
	assert.Equal(t, contracts.MergeOpPublishUnit, got.Operation)
	assert.Equal(t, op, got.OperationID)
	assert.Equal(t, contracts.MergeOutcomePublished, got.Outcome)
	assert.Empty(t, got.Phase, "a final report no longer stands in a phase")
	assert.False(t, got.TargetModified, "publishing a unit never touches the target")
	assert.True(t, got.LocalOnly)
	assert.Equal(t, "forge/the_idea", got.IdeaBranch)
	assert.Equal(t, &contracts.MergeReportUnit{ID: "sub", Title: "Add Sub", Branch: "agent_1"}, got.Unit)
	assert.Equal(t, contracts.MergeReportSHAs{IdeaBase: "b4se", IdeaTipBefore: "b4se", IdeaTipAfter: "s1", SourceTip: "c1",
		PrivateRef: "refs/forge/ideas/I-1/units/" + op, Candidate: "s1", CandidateTree: "t1", Commit: "s1"}, got.SHAs)
	assert.Equal(t, k, checkOf(t, got, circuit.StepTests))
	assert.Nil(t, got.Urgency)
	assert.Equal(t, "MR-"+op, get(t, c, task.ID).Units[0].MergeReportID)
}

// A candidate of another tree runs its checks, and the report says they ran;
// a check that fails keeps the report provisional and paused with the reason,
// and the retry of the same operation ends it.
func TestPublicationReportsExecutedAndFailedChecks(t *testing.T) {
	c, q := setup(t)
	pubs := &fakePublications{}
	c.SetPublications(pubs)
	task, err := c.Create(context.Background(), singleUnitTask())
	require.NoError(t, err)
	implementUnit(t, c, q, "c1", "agent_1", "b4se", "t1")
	op := publishPhase(t, c, q, contracts.PublishPrepare, prepared1("s1", "t9", "b4se")).PublishUnit.OperationID
	failed := tested(contracts.OutcomeTestsFailed, "s1")
	failed.TargetTree = "t9"
	step(t, c, q, circuit.StepTests, func(contracts.RunnerAction) any { return failed })

	r := pubs.last(t)
	assert.False(t, r.Final, "the operation did not end: a retry resumes it")
	assert.Equal(t, contracts.MergeOutcomePaused, r.Content.Outcome)
	assert.Contains(t, r.Content.Reason, "check tests failed on the candidate s1 of unit sub")
	assert.Contains(t, r.Content.Reason, "--- FAIL: TestSum")
	k := checkOf(t, r.Content, circuit.StepTests)
	assert.Equal(t, contracts.CheckFailed, k.Status)
	assert.Equal(t, contracts.CheckModeExecuted, k.Mode)
	assert.Equal(t, "t9", k.Tree)
	assert.Equal(t, "MR-"+op, get(t, c, task.ID).Units[0].MergeReportID)

	_, err = c.Respond(context.Background(), task.ID, contracts.TaskHumanResponse{Decision: contracts.DecisionRetry})
	require.NoError(t, err)
	assert.Equal(t, contracts.MergeOutcomeInProgress, pubs.last(t).Content.Outcome)
	assert.Equal(t, 2, pubs.last(t).Content.Attempts)
	assert.Empty(t, pubs.last(t).Content.Checks, "no candidate yet: the evidence of the failed attempt is not its own")
	publishPhase(t, c, q, contracts.PublishPrepare, prepared1("s2", "t9", "b4se"))
	step(t, c, q, circuit.StepTests, func(contracts.RunnerAction) any { return passedTree("s2", "t9") })
	publishPhase(t, c, q, contracts.PublishAdvance, publishedAt("s2", "t9"))
	end := pubs.last(t)
	assert.True(t, end.Final)
	assert.Equal(t, op, end.OperationID, "the same operation")
	assert.Equal(t, contracts.CheckModeExecuted, checkOf(t, end.Content, circuit.StepTests).Mode)
	assert.Equal(t, contracts.CheckPassed, checkOf(t, end.Content, circuit.StepTests).Status)
}

// Under urgency the report says the checks were skipped, never passed, and
// who switched it on.
func TestPublicationReportsChecksSkippedByUrgency(t *testing.T) {
	c, q := setup(t)
	pubs := &fakePublications{}
	c.SetPublications(pubs)
	req := singleUnitTask()
	req.UrgentSkipPublishChecks, req.UrgentSkipBy = true, "api"
	_, err := c.Create(context.Background(), req)
	require.NoError(t, err)
	implementUnit(t, c, q, "c1", "agent_1", "b4se", "t1")
	publishPhase(t, c, q, contracts.PublishPrepare, prepared1("s1", "t9", "b4se"))
	publishPhase(t, c, q, contracts.PublishAdvance, publishedAt("s1", "t9"))

	got := pubs.last(t).Content
	assert.Equal(t, contracts.MergeOutcomePublished, got.Outcome)
	k := checkOf(t, got, circuit.StepTests)
	assert.Equal(t, contracts.CheckSkipped, k.Status)
	assert.Equal(t, contracts.CheckModeSkippedUrgent, k.Mode)
	assert.Empty(t, k.SourceCommit)
	require.NotNil(t, got.Urgency)
	assert.True(t, got.Urgency.Enabled)
	assert.Equal(t, "api", got.Urgency.By)
	assert.NotNil(t, got.Urgency.At)
}

// A unit that changes nothing ends with a final report without candidate.
func TestPublicationReportsNoChanges(t *testing.T) {
	c, q := setup(t)
	pubs := &fakePublications{}
	c.SetPublications(pubs)
	_, err := c.Create(context.Background(), publishTask())
	require.NoError(t, err)
	implementUnit(t, c, q, "c1", "agent_1", "b4se", "t0")
	publishPhase(t, c, q, contracts.PublishPrepare, contracts.PublishUnitOutput{Outcome: contracts.OutcomeNoChanges, SourceTree: "t0", IdeaTip: "b4se",
		Reason: "the unit leaves the tree as it was"})

	r := pubs.last(t)
	assert.True(t, r.Final)
	assert.Equal(t, contracts.MergeOutcomeNoChanges, r.Content.Outcome)
	assert.Equal(t, "the unit leaves the tree as it was", r.Content.Reason)
	assert.Equal(t, "b4se", r.Content.SHAs.IdeaTipAfter)
	assert.Empty(t, r.Content.SHAs.Commit)
	assert.Empty(t, r.Content.Checks)
}

// A final report that cannot be stored pauses the task: the unit is done only
// with its report, and the retry finds the idea already published and
// reports it.
func TestPublicationWaitsForItsFinalReport(t *testing.T) {
	c, q := setup(t)
	pubs := &fakePublications{}
	c.SetPublications(pubs)
	ctx := context.Background()
	task, err := c.Create(ctx, singleUnitTask())
	require.NoError(t, err)
	implementUnit(t, c, q, "c1", "agent_1", "b4se", "t1")
	publishPhase(t, c, q, contracts.PublishPrepare, prepared1("s1", "t1", "b4se"))
	pubs.failReport = errors.New("database unavailable")
	publishPhase(t, c, q, contracts.PublishAdvance, publishedAt("s1", "t1"))

	view := get(t, c, task.ID)
	require.Equal(t, contracts.TaskWaitingHuman, view.Status)
	assert.Contains(t, view.Pause.Message, "could not record its merge report")
	assert.Contains(t, view.Pause.Diagnostics, "database unavailable")
	assert.False(t, pubs.last(t).Final)

	_, err = c.Respond(ctx, task.ID, contracts.TaskHumanResponse{Decision: contracts.DecisionRetry})
	require.NoError(t, err)
	publishPhase(t, c, q, contracts.PublishPrepare, publishedAt("s1", "t1"))
	assert.True(t, pubs.last(t).Final)
	assert.Equal(t, contracts.MergeOutcomePublished, pubs.last(t).Content.Outcome)
	assert.Equal(t, contracts.TaskTestsGreen, get(t, c, task.ID).Status)
}
