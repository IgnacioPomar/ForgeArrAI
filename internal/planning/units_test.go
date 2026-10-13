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
