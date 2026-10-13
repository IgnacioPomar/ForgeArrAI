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
// dropped with a warning, never failing the round.
func TestNormalizeUnits(t *testing.T) {
	models := []string{"claude-opus-5-5", "claude-haiku-5-5"}
	var units []contracts.PlanUnit
	for i := range 12 {
		units = append(units, contracts.PlanUnit{ID: fmt.Sprintf("u%d", i), Title: fmt.Sprintf("Unit %d", i), Complexity: "low", Model: "claude-haiku-5-5", Effort: "low"})
	}
	units = append(units,
		contracts.PlanUnit{ID: "Big Design", Title: " Design ", Complexity: "HIGH", Model: "gpt-9", Effort: "ultra"},
		contracts.PlanUnit{ID: "big_design", Title: "Again", Complexity: "weird", Model: "claude-opus-5-5", Effort: "max"},
		contracts.PlanUnit{ID: "x", Title: "  "},
	)
	splits := []contracts.SplitSuggestion{{Title: "Web UI", Body: "A page", Reason: "unrelated"}, {Title: "", Body: "nothing"}}

	got, gotSplits, warnings := normalizeUnits(units, splits, models)
	require.Len(t, got, 14)
	assert.Equal(t, "u0", got[0].ID)
	d := got[12]
	assert.Equal(t, contracts.PlanUnit{ID: "big_design", Title: "Design", Complexity: "high"}, d)
	assert.Equal(t, "big_design_2", got[13].ID)
	assert.Equal(t, "", got[13].Complexity)
	assert.Equal(t, "claude-opus-5-5", got[13].Model)
	assert.Equal(t, "max", got[13].Effort)
	assert.Equal(t, []contracts.SplitSuggestion{{Title: "Web UI", Body: "A page", Reason: "unrelated"}}, gotSplits)
	joined := strings.Join(warnings, "\n")
	assert.Contains(t, joined, `model "gpt-9" is not allowed`)
	assert.Contains(t, joined, `unknown effort "ultra"`)
	assert.Contains(t, joined, "unit 15 dropped")
	assert.Contains(t, joined, "split suggestion 2 dropped")
}

func TestReviewInputListsUnits(t *testing.T) {
	in := reviewInput("CLI", 1, "Add a CLI", nil, nil, 2, "# Plan",
		[]contracts.PlanUnit{{ID: "sub", Title: "Add Sub", Complexity: "low", ComplexityReason: "trivial", Model: "claude-haiku-5-5", Effort: "low"}},
		[]contracts.SplitSuggestion{{Title: "Web UI", Reason: "unrelated"}})
	assert.Contains(t, in, "## Units")
	assert.Contains(t, in, "1. **Add Sub** (`sub`) — complexity low (trivial); model `claude-haiku-5-5`, effort `low`")
	assert.Contains(t, in, "- **Web UI**: unrelated")
}

func TestPromptListsAllowedModels(t *testing.T) {
	p := statelessPrompt(roundContext{Title: "X", Round: 1, MaxRounds: 3, Models: []string{"claude-opus-5-5", "claude-haiku-5-5"}})
	assert.Contains(t, p, "`claude-opus-5-5`, `claude-haiku-5-5`")
	assert.Contains(t, p, "`low`, `medium`, `high`, `xhigh`, `max`")
}

// A unit model that is no longer allowed falls back to the execution model
// with a warning; no units is one implicit unit with the execution model.
func TestTaskUnitsDefaultModel(t *testing.T) {
	s := &Service{cfg: Config{PlanModels: []string{"claude-opus-5-5", "claude-haiku-5-5"}}}
	units, models, warnings := s.taskUnits([]contracts.PlanUnit{
		{ID: "a", Title: "A", Goal: "g", ScopeMarkdown: "s", Model: "claude-opus-5-5", Effort: "high"},
		{ID: "b", Title: "B", Model: "gone-model"},
		{ID: "c", Title: "C"},
	}, "claude-haiku-5-5")
	require.Len(t, units, 3)
	assert.Equal(t, contracts.TaskUnit{ID: "a", Title: "A", Spec: "Goal: g\n\ns", Model: "claude-opus-5-5", Effort: "high"}, units[0])
	assert.Equal(t, "claude-haiku-5-5", units[1].Model)
	assert.Equal(t, "claude-haiku-5-5", units[2].Model)
	assert.Equal(t, []string{"claude-opus-5-5", "claude-haiku-5-5"}, models)
	require.Len(t, warnings, 1)
	assert.Contains(t, warnings[0], `"gone-model" no está permitido`)

	units, models, warnings = s.taskUnits(nil, "claude-haiku-5-5")
	assert.Empty(t, units)
	assert.Equal(t, []string{"claude-haiku-5-5"}, models)
	assert.Empty(t, warnings)
}

// A failure names the unit that failed and keeps the earlier ones.
func TestFailedReportNamesTheUnit(t *testing.T) {
	task := contracts.TaskView{ID: "T-1", Branch: "forge/x", Model: "m", Status: contracts.TaskBlockedCorrectionLimit,
		Units: []contracts.TaskUnitView{
			{ID: "a", Title: "A", Status: contracts.UnitDone, Commit: "c1c1c1c1c1c1", Effort: "low"},
			{ID: "b", Title: "B", Status: contracts.UnitFailed, Round: 3, Model: "big"},
		},
		Executions: []contracts.ExecutionView{{StepID: "implement", Unit: "a", Kind: "agent"}, {StepID: "tests", Unit: "b", Outcome: "tests_failed"}},
	}
	md := buildReport(reportInput{Outcome: contracts.ReportFailed, Task: task, RunID: "R-1", Reason: "unit 2/2 (B): tests still failing", Warnings: []string{"aviso x"}})
	assert.Contains(t, md, "Falló la unidad 2/2: B. La unidad anterior queda como commit en la rama `forge/x`.")
	assert.Contains(t, md, "- Unidad 1 · Implementación")
	assert.Contains(t, md, "- Unidad 2 · Tests: tests_failed")
	assert.Contains(t, md, "### Unidad 1: A")
	assert.Contains(t, md, "- Modelo: m · esfuerzo: low")
	assert.Contains(t, md, "- Estado: failed (3 correcciones)")
	assert.Contains(t, md, "- aviso x")
}
