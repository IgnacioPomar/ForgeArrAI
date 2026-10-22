package planning

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/pkg/contracts"
)

// There is no limit on the number of units; invalid ones are corrected or
// dropped with a warning, never failing the round. A proposed model or
// effort is only reported: selectTasks ignores it.
func TestNormalizeTasks(t *testing.T) {
	var tasks []contracts.PlanTask
	for i := range 12 {
		tasks = append(tasks, contracts.PlanTask{ID: fmt.Sprintf("u%d", i), Title: fmt.Sprintf("Unit %d", i)})
	}
	tasks = append(tasks,
		contracts.PlanTask{ID: "Big Design", Title: " Design "},
		contracts.PlanTask{ID: "big_design", Title: "Again", Model: " claude-opus-5-5 ", Effort: "MAX"},
		contracts.PlanTask{ID: "x", Title: "  "},
	)
	splits := []contracts.SplitSuggestion{{Title: "Web UI", Body: "A page", Reason: "unrelated"}, {Title: "", Body: "nothing"}}

	got, gotSplits, warnings := normalizeTasks(tasks, splits)
	require.Len(t, got, 14)
	assert.Equal(t, "u0", got[0].ID)
	assert.Equal(t, contracts.PlanTask{ID: "big_design", Title: "Design"}, got[12])
	assert.Equal(t, "big_design_2", got[13].ID)
	assert.Equal(t, "claude-opus-5-5", got[13].Model)
	assert.Equal(t, "max", got[13].Effort)
	assert.Equal(t, []contracts.SplitSuggestion{{Title: "Web UI", Body: "A page", Reason: "unrelated"}}, gotSplits)
	joined := strings.Join(warnings, "\n")
	assert.Contains(t, joined, `unit "big_design_2": the proposed model "claude-opus-5-5" and effort "max" are ignored`)
	assert.Contains(t, joined, "unit 15 dropped")
	assert.Contains(t, joined, "split suggestion 2 dropped")
}

// The reviewer sees the scores and the risk of a scored unit, and the model
// and effort of a unit of a plan that predates the policy.
func TestReviewInputListsTasks(t *testing.T) {
	scored := ScoredTask("api", 1, 0, 1, 2, "R2")
	scored.Title = "API"
	in := reviewInput("CLI", 1, "Add a CLI", nil, nil, 2, "# Plan",
		[]contracts.PlanTask{{ID: "sub", Title: "Add Sub", Complexity: "low", ComplexityReason: "trivial", Model: "claude-haiku-5-5", Effort: "low"}, scored},
		[]contracts.SplitSuggestion{{Title: "Web UI", Reason: "unrelated"}})
	assert.Contains(t, in, "## Units")
	assert.Contains(t, in, "1. **Add Sub** (`sub`) — complexity low (trivial); model `claude-haiku-5-5`, effort `low`")
	assert.Contains(t, in, "2. **API** (`api`) — points: uncertainty 1, coupling 0, coordination 1, verification 2 (total 4); risk R2")
	assert.Contains(t, in, "- **Web UI**: unrelated")
}

// The planner is not offered models: it is told the bands and the
// exceptions of the active policy.
func TestPromptExplainsPolicy(t *testing.T) {
	pol := testPolicy()
	p := statelessPrompt(roundContext{Title: "X", Round: 1, MaxRounds: 3, Policy: &pol, PolicyVersion: 3})
	assert.Contains(t, p, "Bands of the selection policy (version 3)")
	assert.Contains(t, p, "- 0–2: `claude-haiku-5-5`, effort `low`")
	assert.Contains(t, p, "- 7–8: `claude-opus-5-5`, effort `high` (revisar división)")
	assert.Contains(t, p, "models: `claude-opus-5-5`, `claude-fable-5-1`; efforts: `high`, `xhigh`, `max`")
	assert.Contains(t, p, "A person must approve it")
	assert.NotContains(t, p, "for `model`")

	p = statelessPrompt(roundContext{Title: "X", Round: 1, MaxRounds: 3})
	assert.Contains(t, p, "No selection policy is published yet")
}

// A unit model that is no longer allowed falls back to the execution model
// with a warning; no units is one implicit unit with the execution model.
func TestExecutionTasksDefaultModel(t *testing.T) {
	s := &Service{cfg: Config{PlanModels: []string{"claude-opus-5-5", "claude-haiku-5-5"}}}
	tasks, models, warnings, err := s.executionTasks([]contracts.PlanTask{
		{ID: "a", Title: "A", Goal: "g", ScopeMarkdown: "s", Model: "claude-opus-5-5", Effort: "high"},
		{ID: "b", Title: "B", Model: "gone-model"},
		{ID: "c", Title: "C"},
	}, "claude-haiku-5-5", nil)
	require.NoError(t, err)
	require.Len(t, tasks, 3)
	assert.Equal(t, contracts.ExecutionTask{ID: "a", Title: "A", Spec: "Goal: g\n\ns", Model: "claude-opus-5-5", Effort: "high"}, tasks[0])
	assert.Equal(t, "claude-haiku-5-5", tasks[1].Model)
	assert.Equal(t, "claude-haiku-5-5", tasks[2].Model)
	assert.Equal(t, []string{"claude-opus-5-5", "claude-haiku-5-5"}, models)
	require.Len(t, warnings, 1)
	assert.Contains(t, warnings[0], `"gone-model" no está permitido`)

	tasks, models, warnings, err = s.executionTasks(nil, "claude-haiku-5-5", nil)
	require.NoError(t, err)
	assert.Empty(t, tasks)
	assert.Equal(t, []string{"claude-haiku-5-5"}, models)
	assert.Empty(t, warnings)
}

// A failure names the unit that failed and keeps the earlier ones.
func TestFailedReportNamesTheTask(t *testing.T) {
	execution := contracts.ExecutionView{ID: "T-1", Branch: "forge/x", Model: "m", Status: contracts.ExecutionBlockedCorrectionLimit,
		Tasks: []contracts.ExecutionTaskView{
			{ID: "a", Title: "A", Status: contracts.TaskDone, Commit: "c1c1c1c1c1c1", Effort: "low"},
			{ID: "b", Title: "B", Status: contracts.TaskFailed, Round: 3, Model: "big"},
		},
		Attempts: []contracts.AttemptView{{StepID: "implement", Task: "a", Kind: "agent"}, {StepID: "tests", Task: "b", Outcome: "tests_failed"}},
	}
	md := buildReport(reportInput{Outcome: contracts.ReportFailed, Execution: execution, RunID: "R-1", Reason: "unit 2/2 (B): tests still failing", Warnings: []string{"aviso x"}})
	assert.Contains(t, md, "Falló la unidad 2/2: B. La unidad anterior queda como commit en la rama `forge/x`.")
	assert.Contains(t, md, "- Unidad 1 · Implementación")
	assert.Contains(t, md, "- Unidad 2 · Tests: tests_failed")
	assert.Contains(t, md, "### Unidad 1: A")
	assert.Contains(t, md, "- Modelo: m · esfuerzo: low")
	assert.Contains(t, md, "- Estado: failed (3 correcciones)")
	assert.Contains(t, md, "- aviso x")
}

// A plan that predates the policy, run as planned, keeps the allowed models
// and efforts; Fable (only an approved exception may use it), a model no
// longer allowed, xhigh and max are restricted with a warning.
func TestClampLegacyTasks(t *testing.T) {
	models := []string{"claude-opus-5-5", "claude-fable-5-1", "claude-haiku-5-5"}
	got, warnings := clampLegacyTasks([]contracts.PlanTask{
		{ID: "a", Title: "A", Model: "claude-fable-5-1", Effort: "max"},
		{ID: "b", Title: "B", Model: "gone", Effort: "xhigh"},
		{ID: "c", Title: "C", Model: "claude-opus-5-5", Effort: "medium"},
		{ID: "d", Title: "D"},
	}, models)
	assert.Equal(t, []contracts.PlanTask{
		{ID: "a", Title: "A", Effort: "high"},
		{ID: "b", Title: "B", Effort: "high"},
		{ID: "c", Title: "C", Model: "claude-opus-5-5", Effort: "medium"},
		{ID: "d", Title: "D"},
	}, got)
	require.Len(t, warnings, 4)
	assert.Contains(t, warnings[0], `"claude-fable-5-1" no está permitido`)
	assert.Contains(t, warnings[3], `"xhigh" se limita a high`)
}
