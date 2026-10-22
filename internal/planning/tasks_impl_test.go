package planning_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/planning"
	"dor/pkg/contracts"
)

// A plan split into scored units runs as one task whose units keep the model
// and effort the selection policy assigned from their points. Execute needs
// a single online runner with every model, and the report has one section
// per unit.
func TestExecuteTasksWithSeveralModels(t *testing.T) {
	e := setupImpl(t)
	story, err := e.svc.CreateStory(e.ctx, contracts.CreateStoryRequest{Title: "Sub y CLI", Body: "Add Sub and a CLI.", MaxRounds: 5})
	require.NoError(t, err)
	_, err = e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindPlan)
	out := planOutput("s1", contracts.PlanReady)
	var tasks []contracts.PlanTask
	for i := range 10 {
		u := planning.ScoredTask("u"+string(rune('a'+i)), 0, 0, 0, 0, "R0")
		u.Title, u.Goal, u.ScopeMarkdown = "Unit "+string(rune('A'+i)), "goal", "scope"
		tasks = append(tasks, u)
	}
	// 7 points: the band of opus with high effort.
	tasks[1].Assessment = planning.ScoredTask("ub", 2, 2, 2, 1, "R1").Assessment
	out.Result.Tasks = tasks
	out.Result.SplitSuggestions = []contracts.SplitSuggestion{{Title: "Web UI", Body: "A page", Reason: "unrelated"}}
	e.publish(lease, out)
	plan := e.get(story.ID).Plans[0]
	require.Len(t, plan.Tasks, 10, "more than 8 units are kept")
	assert.Equal(t, "claude-opus-5-5", plan.Tasks[1].Model)
	assert.Equal(t, "high", plan.Tasks[1].Complexity, "derived from the total")
	assert.Equal(t, []contracts.SplitSuggestion{{Title: "Web UI", Body: "A page", Reason: "unrelated"}}, plan.SplitSuggestions)
	require.NoError(t, e.svc.Approve(e.ctx, story.ID, 1))

	// runner-1 only runs haiku, runner-2 only opus: no runner owns them all.
	e.svc.RunnerSeen(e.ctx, "runner-2", append([]string{"implement:claude/claude-opus-5-5"}, testCaps...), nil)
	_, err = e.svc.Execute(e.ctx, story.ID, contracts.ExecuteRequest{Model: "claude-haiku-5-5"})
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), "claude-haiku-5-5, claude-opus-5-5")

	both := append([]string{"implement:claude/claude-opus-5-5"}, implementCaps...)
	e.svc.RunnerSeen(e.ctx, "runner-1", both, nil)
	execution := e.execute(story.ID)
	require.Len(t, execution.Tasks, 10)
	assert.Equal(t, "claude-haiku-5-5", execution.Tasks[0].Model)
	assert.Equal(t, "claude-opus-5-5", execution.Tasks[1].Model)
	assert.Equal(t, "high", execution.Tasks[1].Effort)

	for i := range 10 {
		l, err := e.queue.ClaimFor(e.ctx, "runner-1", both)
		require.NoError(t, err)
		e.svc.Leased(e.ctx, l)
		e.deliver(l, map[string]any{"summary": "unit done", "commit": "abc123def456", "report_md": "## Resumen\n\nUnidad hecha."})
		if i == 0 {
			got, err := e.executions.Get(e.ctx, execution.ID)
			require.NoError(t, err)
			assert.Equal(t, 1, got.CurrentTask)
		}
	}
	view := e.get(story.ID)
	assert.Equal(t, contracts.StoryDelivered, view.Status)
	run := e.run(view.LastRunID)
	assert.ElementsMatch(t, []string{"claude-haiku-5-5", "claude-opus-5-5"}, run.ModelsUsed)
	require.NotNil(t, run.CostUSD)
	assert.InDelta(t, 7.5, *run.CostUSD, 1e-9)
	reports, err := e.svc.ListReports(e.ctx, story.ID)
	require.NoError(t, err)
	require.Len(t, reports, 1)
	md := reports[0].ContentMD
	assert.Contains(t, md, "10 unidades de desarrollo")
	assert.Contains(t, md, "### Unidad 2: Unit B")
	assert.Contains(t, md, "- Modelo: claude-opus-5-5 · esfuerzo: high")
	assert.Contains(t, md, "- Coste: $0.7500")
	assert.Contains(t, md, "#### Resumen\n\nUnidad hecha.")
	assert.Equal(t, 10, strings.Count(md, "### Unidad "))
}
