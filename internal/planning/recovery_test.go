package planning_test

import (
	"testing"
	"time"

	"dor/internal/planning"
	"dor/pkg/contracts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResumeImplementationKeepsExecutionAndFailureReport(t *testing.T) {
	e := setupImpl(t)
	story := e.approvedStory("")
	execution := e.execute(story.ID)
	first := e.get(story.ID).LastRunID
	lease := e.claimAgent()
	e.fail(lease, "provider_usage_limit", "resets 11:40 UTC")
	original := e.run(first)
	req := contracts.ExecuteRequest{ResumeFailedItem: lease.WorkItemID}
	e.now = e.now.Add(time.Second)
	resumed, err := e.svc.Execute(e.ctx, story.ID, req)
	require.NoError(t, err)
	assert.Equal(t, execution.ID, resumed.ID)
	assert.Equal(t, execution.Branch, resumed.Branch)
	second := e.get(story.ID).LastRunID
	require.NotEqual(t, first, second)
	replay, err := e.svc.Execute(e.ctx, story.ID, req)
	require.NoError(t, err)
	assert.Equal(t, resumed.ID, replay.ID)
	assert.Equal(t, second, e.get(story.ID).LastRunID)
	assert.Equal(t, original, e.run(first))
	_, err = e.svc.Execute(e.ctx, story.ID, contracts.ExecuteRequest{})
	assert.ErrorIs(t, err, planning.ErrConflict)
	e.now = e.now.Add(time.Second)
	e.deliver(e.claimAgent(), map[string]any{"summary": "recovered", "commit": "abc123def456"})
	assert.Equal(t, contracts.StoryDelivered, e.get(story.ID).Status)
	assert.Equal(t, original, e.run(first))
	reports, err := e.svc.ListReports(e.ctx, story.ID)
	require.NoError(t, err)
	require.Len(t, reports, 2)
	assert.Equal(t, contracts.ReportDelivered, reports[0].Outcome)
	assert.Equal(t, contracts.ReportFailed, reports[1].Outcome)
	assert.Equal(t, 0.75, *e.run(second).CostUSD)
}

func TestResumeMetricsExcludeCompletedTasksAndOldRequestCannotRetryAgain(t *testing.T) {
	e := setupImpl(t)
	story := e.story(3)
	_, err := e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	planLease, _ := e.claim(contracts.KindPlan)
	output := planOutput("s1", contracts.PlanReady)
	firstTask, secondTask := planning.ScoredTask("first", 0, 0, 0, 0, "R0"), planning.ScoredTask("second", 0, 0, 0, 0, "R0")
	firstTask.Title, firstTask.Goal, firstTask.ScopeMarkdown = "First", "first change", "a"
	secondTask.Title, secondTask.Goal, secondTask.ScopeMarkdown = "Second", "second change", "b"
	output.Result.Tasks = []contracts.PlanTask{firstTask, secondTask}
	e.publish(planLease, output)
	require.NoError(t, e.svc.Approve(e.ctx, story.ID, 1))
	execution := e.execute(story.ID)
	first := e.get(story.ID).LastRunID
	e.deliver(e.claimAgent(), map[string]any{"summary": "first", "commit": "abc123def456"})
	lease := e.claimAgent()
	e.fail(lease, "agent_failed", "interrupted second unit")
	original := e.run(first)
	require.NotNil(t, original.CostUSD)
	assert.Equal(t, 0.75, *original.CostUSD)
	e.now = e.now.Add(time.Second)
	req := contracts.ExecuteRequest{ResumeFailedItem: lease.WorkItemID}
	_, err = e.svc.Execute(e.ctx, story.ID, req)
	require.NoError(t, err)
	second := e.get(story.ID).LastRunID
	retry := e.claimAgent()
	e.fail(retry, "agent_failed", "failed again")
	_, err = e.svc.Execute(e.ctx, story.ID, req)
	require.NoError(t, err)
	assert.Equal(t, second, e.get(story.ID).LastRunID)
	e.now = e.now.Add(time.Second)
	_, err = e.svc.Execute(e.ctx, story.ID, contracts.ExecuteRequest{ResumeFailedItem: retry.WorkItemID})
	require.NoError(t, err)
	third := e.get(story.ID).LastRunID
	e.deliver(e.claimAgent(), map[string]any{"summary": "second recovered", "commit": "abc123def456"})
	require.NotNil(t, e.run(third).CostUSD)
	assert.Equal(t, 0.75, *e.run(third).CostUSD)
	assert.Equal(t, original, e.run(first))
	final, err := e.executions.Get(e.ctx, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.TaskDone, final.Tasks[0].Status)
}
