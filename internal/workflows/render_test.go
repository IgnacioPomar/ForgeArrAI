package workflows_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"dor/internal/workflows"
)

func TestRenderIsSinglePassAndReportsMissing(t *testing.T) {
	out, missing := workflows.Render("a {{unit.title}} b {{ diagnostics }} c {{unit.title}} d {{answers}}",
		map[string]string{"unit.title": "T {{diagnostics}}", "diagnostics": "boom"})
	assert.Equal(t, "a T {{diagnostics}} b boom c T {{diagnostics}} d ", out, "values are not expanded again")
	assert.Equal(t, []string{"answers"}, missing)

	again, _ := workflows.Render("a {{unit.title}} b {{diagnostics}} c {{unit.title}} d {{answers}}",
		map[string]string{"unit.title": "T {{diagnostics}}", "diagnostics": "boom"})
	assert.Equal(t, out, again, "deterministic")
}

func TestRenderLeavesOtherBracesAlone(t *testing.T) {
	out, missing := workflows.Render("json {\"a\": {1}} {{ Upper }} {{}}", nil)
	assert.Equal(t, "json {\"a\": {1}} {{ Upper }} {{}}", out)
	assert.Empty(t, missing)
}

func TestTemplateVariables(t *testing.T) {
	text := "{{spec}} {{unit.spec}} {{spec}} {{nope}}"
	assert.Equal(t, []string{"nope", "spec", "unit.spec"}, workflows.TemplateVariables(text))
	assert.Equal(t, []string{"nope"}, workflows.UnknownVariables(text))
}

// A skill published with the old placeholders renders the value of the new
// ones, and the other way round.
func TestRenderAcceptsTheOldAndTheNewVariableNames(t *testing.T) {
	text := "{{unit.title}} / {{task.title}} / {{previous_units}} / {{previous_tasks}} / {{idea_tip}} / {{story_tip}}"
	want := "A / A / P / P / S / S"

	out, missing := workflows.Render(text, map[string]string{"task.title": "A", "previous_tasks": "P", "story_tip": "S"})
	assert.Equal(t, want, out)
	assert.Empty(t, missing)

	out, missing = workflows.Render(text, map[string]string{"unit.title": "A", "previous_units": "P", "idea_tip": "S"})
	assert.Equal(t, want, out)
	assert.Empty(t, missing)
}

func TestVariablesListTheOldNamesAsAliases(t *testing.T) {
	byName := map[string]string{}
	for _, v := range workflows.Variables {
		byName[v.Name] = v.AliasOf
	}
	for _, name := range []string{"task.index", "task.total", "task.title", "task.spec", "previous_tasks", "story_tip"} {
		alias, ok := byName[name]
		assert.True(t, ok, name)
		assert.Empty(t, alias, name)
	}
	assert.Equal(t, "task.title", byName["unit.title"])
	assert.Equal(t, "previous_tasks", byName["previous_units"])
	assert.Equal(t, "story_tip", byName["idea_tip"])
	assert.Empty(t, workflows.UnknownVariables("{{unit.spec}} {{previous_units}} {{idea_tip}} {{task.spec}}"))
}
