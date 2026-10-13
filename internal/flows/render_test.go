package flows_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"dor/internal/flows"
)

func TestRenderIsSinglePassAndReportsMissing(t *testing.T) {
	out, missing := flows.Render("a {{unit.title}} b {{ diagnostics }} c {{unit.title}} d {{answers}}",
		map[string]string{"unit.title": "T {{diagnostics}}", "diagnostics": "boom"})
	assert.Equal(t, "a T {{diagnostics}} b boom c T {{diagnostics}} d ", out, "values are not expanded again")
	assert.Equal(t, []string{"answers"}, missing)

	again, _ := flows.Render("a {{unit.title}} b {{diagnostics}} c {{unit.title}} d {{answers}}",
		map[string]string{"unit.title": "T {{diagnostics}}", "diagnostics": "boom"})
	assert.Equal(t, out, again, "deterministic")
}

func TestRenderLeavesOtherBracesAlone(t *testing.T) {
	out, missing := flows.Render("json {\"a\": {1}} {{ Upper }} {{}}", nil)
	assert.Equal(t, "json {\"a\": {1}} {{ Upper }} {{}}", out)
	assert.Empty(t, missing)
}

func TestTemplateVariables(t *testing.T) {
	text := "{{spec}} {{unit.spec}} {{spec}} {{nope}}"
	assert.Equal(t, []string{"nope", "spec", "unit.spec"}, flows.TemplateVariables(text))
	assert.Equal(t, []string{"nope"}, flows.UnknownVariables(text))
}
