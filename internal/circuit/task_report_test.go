package circuit_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/internal/work"
	"dor/pkg/contracts"
)

const reporterModel = "claude-haiku-5-5"

func reporterCaps() []string {
	return []string{contracts.CapabilityAgileV1, contracts.ModelCapability(contracts.CapabilityPlanClaude, reporterModel)}
}

// mergedTask runs the Task "api" (api-1, api-2) until it is merged into the
// story and returns the execution; the report of the Task is queued.
func mergedTask(t *testing.T, c *circuit.Circuit, q *work.Queue) contracts.ExecutionView {
	t.Helper()
	c.SetPublications(&fakePublications{})
	c.SetTaskReporter(contracts.AgentRole{Role: contracts.RoleTaskReporter, Model: reporterModel, MaxBudgetUSD: 0.3})
	execution, err := c.Create(context.Background(), parentExecution())
	require.NoError(t, err)
	nextAction(t, c, q, contracts.KindCreateTaskBranch, "implement", func(contracts.RunnerAction) any {
		return contracts.CreateTaskBranchOutput{
			StoryBranch: &contracts.StoryBranchCreated{Name: "forge/the_idea", Target: "main", BaseSHA: "b4se"},
			Outcome:     contracts.OutcomeCreated, Branch: "forge/the_idea-task-api", BaseSHA: "b4se", Tip: "b4se", StoryTip: "b4se"}
	})
	implementSub(t, c, q, "c1", "t1", "agent_1", "b4se")
	publishStep(t, c, q, contracts.KindPublishTask, prepared1("s1", "t1", "b4se"))
	publishStep(t, c, q, contracts.KindPublishTask, publishedAt("s1", "t1"))
	implementSub(t, c, q, "c2", "t2", "agent_2", "s1")
	publishStep(t, c, q, contracts.KindPublishTask, prepared1("s2", "t2", "s1"))
	publishStep(t, c, q, contracts.KindPublishTask, publishedAt("s2", "t2"))
	publishStep(t, c, q, contracts.KindMergeTask, contracts.MergeTaskOutput{Outcome: contracts.OutcomePrepared, Checkpoint: contracts.CheckpointCandidateCreated,
		Candidate: "m1", CandidateTree: "t2", SourceTree: "t2", StoryTip: "b4se"})
	publishStep(t, c, q, contracts.KindMergeTask, contracts.MergeTaskOutput{Outcome: contracts.OutcomeMerged, Checkpoint: contracts.CheckpointCompleted,
		Candidate: "m1", CandidateTree: "t2", SourceTree: "t2", StoryTip: "m1"})
	return get(t, c, execution.ID)
}

func claimReport(t *testing.T, q *work.Queue) (*work.Lease, contracts.TaskReportSpec) {
	t.Helper()
	lease, action := claimFor(t, q, "r2", reporterCaps())
	require.Equal(t, contracts.KindTaskReport, lease.Kind)
	require.NotNil(t, action.TaskReport)
	return lease, *action.TaskReport
}

// The Task is done when it is merged; its report is asked for apart, with the
// summaries of its Subtasks, the model and the cost cap of the reporter, and
// the next Task does not wait for it.
func TestTaskReportIsAskedAfterTheMergeAndBlocksNothing(t *testing.T) {
	c, q := setup(t)
	view := mergedTask(t, c, q)
	assert.Equal(t, contracts.TaskDone, view.Tasks[1].Status)
	require.Len(t, view.ParentTasks, 1)
	assert.Equal(t, contracts.TaskReportRunning, view.ParentTasks[0].ReportStatus)
	assert.Contains(t, view.ParentTasks[0].ReportMD, "Provisional report")

	// A runner that cannot report does not get it; the next Task goes on.
	nextAction(t, c, q, "agent", "implement", func(a contracts.RunnerAction) any {
		out := delivered("c3", a.Agent.SessionID)
		out.TaskBase, out.TaskBranch = "m1", &contracts.TaskBranchCreated{Name: "agent_3", BaseSHA: "m1"}
		return out
	})

	lease, spec := claimReport(t, q)
	assert.Equal(t, "api", spec.TaskID)
	assert.Equal(t, "API", spec.Title)
	assert.Equal(t, "m1", spec.MergeCommit)
	assert.Equal(t, reporterModel, spec.Model)
	assert.InDelta(t, 0.30, spec.MaxBudgetUSD, 1e-9)
	require.Len(t, spec.Subtasks, 2)
	assert.Equal(t, contracts.TaskReportSubtask{ID: "api-1", Title: "API: model", Commit: "c1", Summary: "done"}, spec.Subtasks[0])

	complete(t, c, q, lease, contracts.TaskReportOutput{Outcome: contracts.OutcomeReported, ReportMD: "# API\n\nlisto", Model: reporterModel})
	pt := get(t, c, view.ID).ParentTasks[0]
	assert.Equal(t, contracts.TaskReportDone, pt.ReportStatus)
	assert.Equal(t, "# API\n\nlisto", pt.ReportMD)
}

// A reporter that fails leaves the Task done with a provisional report that
// joins those of its Subtasks, and a person can retry.
func TestTaskReportFailureKeepsAProvisionalReportAndCanBeRetried(t *testing.T) {
	c, q := setup(t)
	view := mergedTask(t, c, q)
	ctx := context.Background()

	_, err := c.RetryTaskReport(ctx, view.ID, "api")
	require.NoError(t, err, "a report that runs is left as it is")

	{
		lease, _ := claimReport(t, q)
		sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt, ErrorKind: "agent_failed"}
		require.NoError(t, q.Fail(ctx, sub))
		require.NoError(t, c.FailureRecorded(ctx, sub, "the CLI died"))
	}
	got := get(t, c, view.ID)
	pt := got.ParentTasks[0]
	assert.Equal(t, contracts.TaskReportFailed, pt.ReportStatus)
	assert.Contains(t, pt.ReportReason, "the CLI died")
	assert.Contains(t, pt.ReportMD, "API: model")
	assert.Equal(t, contracts.TaskDone, got.Tasks[1].Status, "the Task stays done")
	assert.NotEqual(t, contracts.ExecutionBlockedFailure, got.Status)

	_, err = c.RetryTaskReport(ctx, view.ID, "nope")
	assert.ErrorIs(t, err, circuit.ErrNotFound)
	retried, err := c.RetryTaskReport(ctx, view.ID, "api")
	require.NoError(t, err)
	assert.Equal(t, contracts.TaskReportRunning, retried.ParentTasks[0].ReportStatus)
	lease, _ := claimReport(t, q)
	complete(t, c, q, lease, contracts.TaskReportOutput{Outcome: contracts.OutcomeReported, ReportMD: "informe final"})
	assert.Equal(t, contracts.TaskReportDone, get(t, c, view.ID).ParentTasks[0].ReportStatus)
}

// A Task without Subtasks has no report of its own: no call is made.
func TestTaskWithoutSubtasksMakesNoReportCall(t *testing.T) {
	c, q := setup(t)
	view := mergedTask(t, c, q)
	_, err := c.RetryTaskReport(context.Background(), view.ID, "cli")
	assert.ErrorIs(t, err, circuit.ErrNotFound)
	for _, ts := range view.Tasks {
		if ts.ParentTaskID == "" {
			assert.Equal(t, "cli", ts.ID)
		}
	}
}

// A report whose work item ends without a result (cancelled, or out of
// attempts) fails with a reason, and does not block the execution.
func TestTaskReportWhoseItemEndsWithoutAResultFailsWithoutBlocking(t *testing.T) {
	c, q := setup(t)
	view := mergedTask(t, c, q)
	var item string
	for _, a := range get(t, c, view.ID).Attempts {
		if a.Kind == contracts.KindTaskReport {
			item = a.WorkItemID
		}
	}
	require.NotEmpty(t, item)
	_, err := q.Cancel(context.Background(), item)
	require.NoError(t, err)

	got := get(t, c, view.ID)
	assert.Equal(t, contracts.TaskReportFailed, got.ParentTasks[0].ReportStatus)
	assert.Contains(t, got.ParentTasks[0].ReportReason, "lease_expired")
	assert.NotEqual(t, contracts.ExecutionBlockedFailure, got.Status)
	assert.Equal(t, contracts.TaskDone, got.Tasks[1].Status)
}
