package runner

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/pkg/contracts"
)

func TestTaskReportInputListsEverySubtask(t *testing.T) {
	in := taskReportInput(&contracts.TaskReportSpec{TaskID: "api", Title: "API", StoryTitle: "Historia", MergeCommit: "m1",
		Subtasks: []contracts.TaskReportSubtask{
			{ID: "api-1", Title: "Modelo", Commit: "c1", Summary: "tabla nueva", ReportMD: "## Resumen\nmodelo"},
			{ID: "api-2", Title: "Handlers", Summary: "rutas"}}})
	for _, want := range []string{"# Task api: API", "Historia", "m1", "## Subtask api-1: Modelo", "tabla nueva", "## Resumen\nmodelo", "## Subtask api-2: Handlers", "rutas"} {
		assert.Contains(t, in, want)
	}
	assert.Equal(t, 1, strings.Count(in, "### Report"), "a Subtask without a report adds no empty section")
}

// The reporter runs in plan mode (read only) with the cost cap and the model
// of its spec, and answers through the structured output.
func TestTaskReportArgsAreReadOnlyAndCapped(t *testing.T) {
	spec := &contracts.TaskReportSpec{Model: "claude-haiku-5-5", MaxBudgetUSD: 0.3}
	args := taskReportArgs(spec, "sess", false)
	assert.Contains(t, args, "--model")
	assert.Contains(t, args, "claude-haiku-5-5")
	i := slices.Index(args, "--permission-mode")
	require.GreaterOrEqual(t, i, 0)
	assert.Equal(t, "plan", args[i+1])
	i = slices.Index(args, "--max-budget-usd")
	require.GreaterOrEqual(t, i, 0)
	assert.Equal(t, "0.3", args[i+1])
	assert.Contains(t, args, "--json-schema")
	assert.Contains(t, reporterSystemPrompt(spec), "structured output", "the built-in prompt applies without a pinned skill")
	spec.Prompt = "skill"
	assert.Equal(t, "skill", reporterSystemPrompt(spec))
}

func TestTaskReportResultRejectsAnEmptyReport(t *testing.T) {
	_, repairable, err := taskReportResult(&claudeResult{Subtype: "success", StructuredOutput: []byte(`{"report_md":"  "}`)})
	assert.Error(t, err)
	assert.True(t, repairable)
	res, _, err := taskReportResult(&claudeResult{Subtype: "success", StructuredOutput: []byte(`{"report_md":"# ok"}`)})
	require.NoError(t, err)
	assert.Equal(t, "# ok", res.ReportMD)
	_, repairable, err = taskReportResult(&claudeResult{Subtype: "error_max_budget_usd", IsError: true})
	assert.Error(t, err)
	assert.False(t, repairable)
}
