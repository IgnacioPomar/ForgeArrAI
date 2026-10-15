package planning_test

import (
	"testing"
	"time"

	"dor/internal/planning"
	"dor/pkg/contracts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResumeImplementationKeepsTaskAndFailureReport(t *testing.T) {
	e := setupImpl(t)
	idea := e.approvedIdea("")
	task := e.execute(idea.ID)
	first := e.get(idea.ID).LastRunID
	lease := e.claimAgent()
	e.fail(lease, "provider_usage_limit", "resets 11:40 UTC")
	original := e.run(first)
	req := contracts.ExecuteRequest{ResumeFailedItem: lease.WorkItemID}
	e.now = e.now.Add(time.Second)
	resumed, err := e.svc.Execute(e.ctx, idea.ID, req)
	require.NoError(t, err)
	assert.Equal(t, task.ID, resumed.ID)
	assert.Equal(t, task.Branch, resumed.Branch)
	second := e.get(idea.ID).LastRunID
	require.NotEqual(t, first, second)
	replay, err := e.svc.Execute(e.ctx, idea.ID, req)
	require.NoError(t, err)
	assert.Equal(t, resumed.ID, replay.ID)
	assert.Equal(t, second, e.get(idea.ID).LastRunID)
	assert.Equal(t, original, e.run(first))
	_, err = e.svc.Execute(e.ctx, idea.ID, contracts.ExecuteRequest{})
	assert.ErrorIs(t, err, planning.ErrConflict)
	e.now = e.now.Add(time.Second)
	e.deliver(e.claimAgent(), map[string]any{"summary": "recovered", "commit": "abc123def456"})
	assert.Equal(t, contracts.IdeaDelivered, e.get(idea.ID).Status)
	assert.Equal(t, original, e.run(first))
	reports, err := e.svc.ListReports(e.ctx, idea.ID)
	require.NoError(t, err)
	require.Len(t, reports, 2)
	assert.Equal(t, contracts.ReportDelivered, reports[0].Outcome)
	assert.Equal(t, contracts.ReportFailed, reports[1].Outcome)
	assert.Equal(t, 0.75, *e.run(second).CostUSD)
}

func TestResumeMetricsExcludeCompletedUnitsAndOldRequestCannotRetryAgain(t *testing.T) {
	e := setupImpl(t)
	idea := e.idea(3)
	_, err := e.svc.StartRound(e.ctx, idea.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	planLease, _ := e.claim(contracts.KindPlan)
	output := planOutput("s1", contracts.PlanReady)
	output.Result.Units = []contracts.PlanUnit{
		{ID: "first", Title: "First", Goal: "first change", ScopeMarkdown: "a", Complexity: "low", ComplexityReason: "small", Model: "claude-haiku-5-5", Effort: "low"},
		{ID: "second", Title: "Second", Goal: "second change", ScopeMarkdown: "b", Complexity: "low", ComplexityReason: "small", Model: "claude-haiku-5-5", Effort: "low"},
	}
	e.publish(planLease, output)
	require.NoError(t, e.svc.Approve(e.ctx, idea.ID, 1))
	task := e.execute(idea.ID)
	first := e.get(idea.ID).LastRunID
	e.deliver(e.claimAgent(), map[string]any{"summary": "first", "commit": "abc123def456"})
	lease := e.claimAgent()
	e.fail(lease, "agent_failed", "interrupted second unit")
	original := e.run(first)
	require.NotNil(t, original.CostUSD)
	assert.Equal(t, 0.75, *original.CostUSD)
	e.now = e.now.Add(time.Second)
	req := contracts.ExecuteRequest{ResumeFailedItem: lease.WorkItemID}
	_, err = e.svc.Execute(e.ctx, idea.ID, req)
	require.NoError(t, err)
	second := e.get(idea.ID).LastRunID
	retry := e.claimAgent()
	e.fail(retry, "agent_failed", "failed again")
	_, err = e.svc.Execute(e.ctx, idea.ID, req)
	require.NoError(t, err)
	assert.Equal(t, second, e.get(idea.ID).LastRunID)
	e.now = e.now.Add(time.Second)
	_, err = e.svc.Execute(e.ctx, idea.ID, contracts.ExecuteRequest{ResumeFailedItem: retry.WorkItemID})
	require.NoError(t, err)
	third := e.get(idea.ID).LastRunID
	e.deliver(e.claimAgent(), map[string]any{"summary": "second recovered", "commit": "abc123def456"})
	require.NotNil(t, e.run(third).CostUSD)
	assert.Equal(t, 0.75, *e.run(third).CostUSD)
	assert.Equal(t, original, e.run(first))
	final, err := e.tasks.Get(e.ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.UnitDone, final.Units[0].Status)
}
