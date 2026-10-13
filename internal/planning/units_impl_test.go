package planning_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/planning"
	"dor/pkg/contracts"
)

// A plan split into units runs as one task whose units keep their model and
// effort; the execution model fills a unit without one. Execute needs a
// single online runner with every model, and the report has one section per
// unit.
func TestExecuteUnitsWithSeveralModels(t *testing.T) {
	e := setupImpl(t)
	idea, err := e.svc.CreateIdea(e.ctx, contracts.CreateIdeaRequest{Title: "Sub y CLI", Body: "Add Sub and a CLI.", MaxRounds: 5})
	require.NoError(t, err)
	_, err = e.svc.StartRound(e.ctx, idea.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindPlan)
	out := planOutput("s1", contracts.PlanReady)
	var units []contracts.PlanUnit
	for i := range 10 {
		units = append(units, contracts.PlanUnit{ID: "u" + string(rune('a'+i)), Title: "Unit " + string(rune('A'+i)), Goal: "goal", ScopeMarkdown: "scope", Complexity: "low", Model: "claude-haiku-5-5", Effort: "low"})
	}
	units[1].Model, units[1].Effort, units[1].Complexity = "claude-opus-5-5", "high", "high"
	units[2].Model = "" // the execution model
	out.Result.Units = units
	out.Result.SplitSuggestions = []contracts.SplitSuggestion{{Title: "Web UI", Body: "A page", Reason: "unrelated"}}
	e.publish(lease, out)
	plan := e.get(idea.ID).Plans[0]
	require.Len(t, plan.Units, 10, "more than 8 units are kept")
	assert.Equal(t, "claude-opus-5-5", plan.Units[1].Model)
	assert.Equal(t, []contracts.SplitSuggestion{{Title: "Web UI", Body: "A page", Reason: "unrelated"}}, plan.SplitSuggestions)
	require.NoError(t, e.svc.Approve(e.ctx, idea.ID, 1))

	// runner-1 only runs haiku, runner-2 only opus: no runner owns them all.
	e.svc.RunnerSeen(e.ctx, "runner-2", append([]string{"implement:claude/claude-opus-5-5"}, testCaps...), nil)
	_, err = e.svc.Execute(e.ctx, idea.ID, contracts.ExecuteRequest{Model: "claude-haiku-5-5"})
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), "every model")

	both := append([]string{"implement:claude/claude-opus-5-5"}, implementCaps...)
	e.svc.RunnerSeen(e.ctx, "runner-1", both, nil)
	task := e.execute(idea.ID)
	require.Len(t, task.Units, 10)
	assert.Equal(t, "claude-haiku-5-5", task.Units[0].Model)
	assert.Equal(t, "claude-opus-5-5", task.Units[1].Model)
	assert.Equal(t, "high", task.Units[1].Effort)
	assert.Equal(t, "claude-haiku-5-5", task.Units[2].Model, "the execution model fills the gap")

	for i := range 10 {
		l, err := e.queue.ClaimFor(e.ctx, "runner-1", both)
		require.NoError(t, err)
		e.svc.Leased(e.ctx, l)
		e.deliver(l, map[string]any{"summary": "unit done", "commit": "abc123def456", "report_md": "## Resumen\n\nUnidad hecha."})
		if i == 0 {
			got, err := e.tasks.Get(e.ctx, task.ID)
			require.NoError(t, err)
			assert.Equal(t, 1, got.CurrentUnit)
		}
	}
	view := e.get(idea.ID)
	assert.Equal(t, contracts.IdeaDelivered, view.Status)
	run := e.run(view.LastRunID)
	assert.ElementsMatch(t, []string{"claude-haiku-5-5", "claude-opus-5-5"}, run.ModelsUsed)
	require.NotNil(t, run.CostUSD)
	assert.InDelta(t, 7.5, *run.CostUSD, 1e-9)
	reports, err := e.svc.ListReports(e.ctx, idea.ID)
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
