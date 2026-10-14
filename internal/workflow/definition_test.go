package workflow_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/workflow"
)

func loadFixture(t *testing.T, name string) workflow.Definition {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	require.NoError(t, err)
	def, err := workflow.Parse(data)
	require.NoError(t, err)
	return def
}

func issueCodes(t *testing.T, err error) []workflow.IssueCode {
	t.Helper()
	var verr *workflow.ValidationError
	require.ErrorAs(t, err, &verr)
	codes := make([]workflow.IssueCode, 0, len(verr.Issues))
	for _, issue := range verr.Issues {
		codes = append(codes, issue.Code)
	}
	return codes
}

func TestParseDesignExample(t *testing.T) {
	def := loadFixture(t, "design.v1.json")

	assert.Equal(t, 1, def.SchemaVersion)
	assert.Equal(t, workflow.PhaseDesign, def.PhaseType)
	require.Len(t, def.Steps, 6)
	answer := def.Steps[2]
	assert.Equal(t, "answer", answer.ID)
	assert.Equal(t, workflow.KindHuman, answer.Kind)
	assert.Equal(t, workflow.PredBlockingQuestionsOpen, answer.When)
	review := def.Steps[3]
	assert.Equal(t, []string{"analyze", "answer"}, review.After)
	assert.Equal(t, []string{"request", "findings", "pbi_draft"}, review.Inputs)
	assert.Equal(t, "requirements-adversary", review.AgentType)
}

func TestValidateAcceptsFixtures(t *testing.T) {
	for _, name := range []string{"design.v1.json", "development.v1.json"} {
		t.Run(name, func(t *testing.T) {
			assert.NoError(t, workflow.Validate(loadFixture(t, name)))
		})
	}
}

func TestParseRejectsUnknownFields(t *testing.T) {
	cases := map[string]string{
		"top level": `{"schema_version":1,"phase_type":"design","script":"rm -rf /","steps":[{"id":"a","kind":"human"}]}`,
		"step":      `{"schema_version":1,"phase_type":"design","steps":[{"id":"a","kind":"human","exec":"curl evil"}]}`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := workflow.Parse([]byte(raw))
			assert.ErrorIs(t, err, workflow.ErrInvalidDefinition)
		})
	}
}

func TestParseRejectsMalformedJSON(t *testing.T) {
	_, err := workflow.Parse([]byte(`{"schema_version":1,`))
	assert.ErrorIs(t, err, workflow.ErrInvalidDefinition)
}

func TestValidateRejects(t *testing.T) {
	agent := func(id string, after ...string) workflow.Step {
		return workflow.Step{ID: id, Kind: workflow.KindAgent, AgentType: "x", After: after}
	}
	base := func(steps ...workflow.Step) workflow.Definition {
		return workflow.Definition{SchemaVersion: 1, PhaseType: workflow.PhaseDesign, Steps: steps}
	}

	cases := []struct {
		name string
		def  workflow.Definition
		want workflow.IssueCode
	}{
		{"schema version", workflow.Definition{SchemaVersion: 4, PhaseType: workflow.PhaseDesign, Steps: []workflow.Step{agent("a")}}, workflow.IssueUnsupportedSchema},
		{"phase type", workflow.Definition{SchemaVersion: 1, PhaseType: "deploy", Steps: []workflow.Step{agent("a")}}, workflow.IssueUnknownPhaseType},
		{"no steps", base(), workflow.IssueNoSteps},
		{"missing id", base(workflow.Step{Kind: workflow.KindHuman}), workflow.IssueMissingStepID},
		{"duplicate id", base(agent("a"), agent("a")), workflow.IssueDuplicateStep},
		{"unknown kind", base(workflow.Step{ID: "a", Kind: "script"}), workflow.IssueUnknownKind},
		{"agent without agent_type", base(workflow.Step{ID: "a", Kind: workflow.KindAgent}), workflow.IssueMissingAgentType},
		{"tool without tool", base(workflow.Step{ID: "a", Kind: workflow.KindTool}), workflow.IssueMissingTool},
		{"unknown predicate", base(workflow.Step{ID: "a", Kind: workflow.KindHuman, When: "os.exit(1)"}), workflow.IssueUnknownPredicate},
		{"unknown dependency", base(agent("a", "ghost")), workflow.IssueUnknownDependency},
		{"self dependency", base(agent("a", "a")), workflow.IssueSelfDependency},
		{"cycle", base(agent("a", "c"), agent("b", "a"), agent("c", "b")), workflow.IssueCycle},
		{"negative attempts", base(workflow.Step{ID: "a", Kind: workflow.KindAgent, AgentType: "x", MaxAttempts: -1}), workflow.IssueInvalidAttempts},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := workflow.Validate(tc.def)
			assert.ErrorIs(t, err, workflow.ErrInvalidDefinition)
			assert.Contains(t, issueCodes(t, err), tc.want)
		})
	}
}

func TestValidateReportsEveryIssue(t *testing.T) {
	def := workflow.Definition{
		SchemaVersion: 1,
		PhaseType:     workflow.PhaseDesign,
		Steps: []workflow.Step{
			{ID: "a", Kind: "script"},
			{ID: "b", Kind: workflow.KindAgent, After: []string{"ghost"}},
		},
	}
	codes := issueCodes(t, workflow.Validate(def))
	assert.ElementsMatch(t, []workflow.IssueCode{
		workflow.IssueUnknownKind,
		workflow.IssueMissingAgentType,
		workflow.IssueUnknownDependency,
	}, codes)
}

func yes() *bool { b := true; return &b }

func TestLegacyDerivation(t *testing.T) {
	steps := func(tool workflow.ToolDef, optional bool) workflow.Definition {
		return workflow.Definition{SchemaVersion: 2, Unit: []workflow.Step{
			{ID: "implement", Kind: workflow.KindAgent, Prompt: "implementer@1"},
			{ID: "fmt", Kind: workflow.KindTool, Tool: "fmt", After: []string{"implement"}, Optional: optional,
				OnFail: &workflow.OnFail{FeedbackTo: "implement", MaxAttempts: 1}},
		}, Tools: map[string]workflow.ToolDef{"fmt": tool}}
	}

	t.Run("a formatter that commits is not a check even with on_fail", func(t *testing.T) {
		def := steps(workflow.ToolDef{Command: "gofmt -w .", Commit: true}, false)
		assert.Empty(t, def.CheckViews())
		assert.False(t, def.HasTests())
		assert.Equal(t, workflow.PolicyLegacy, def.PolicyOf())
	})
	t.Run("a tool with on_fail is a required unit check", func(t *testing.T) {
		views := steps(workflow.ToolDef{Command: "make lint"}, false).CheckViews()
		assert.Equal(t, []workflow.CheckView{{ID: "fmt", Type: "unit", Scope: "unit", Required: true, StepID: "fmt"}}, views)
	})
	t.Run("optional tools are not required", func(t *testing.T) {
		assert.False(t, steps(workflow.ToolDef{Command: "make lint"}, true).HasTests())
	})
	t.Run("fixtures keep parsing and deriving", func(t *testing.T) {
		for _, name := range []string{"development.v2.json", "seed.v2.json"} {
			def := loadFixture(t, name)
			assert.NoError(t, workflow.Validate(def), name)
			assert.Equal(t, workflow.PolicyLegacy, def.PolicyOf(), name)
		}
		assert.True(t, loadFixture(t, "seed.v2.json").HasTests())
		assert.Empty(t, loadFixture(t, "development.v1.json").PolicyOf())
	})
}

func v3Def() workflow.Definition {
	return workflow.Definition{
		SchemaVersion: 3, Policy: workflow.PolicyDevelopment,
		Checks: map[string]workflow.CheckDef{
			"unit-tests": {Type: "unit", Scope: "unit", Required: yes()},
			"review":     {Type: "review", Scope: "unit", Required: yes()},
		},
		Unit: []workflow.Step{
			{ID: "implement", Kind: workflow.KindAgent, Prompt: "implementer@1"},
			{ID: "unit_tests", Kind: workflow.KindTool, Tool: "unit", After: []string{"implement"}, Check: "unit-tests",
				OnFail: &workflow.OnFail{FeedbackTo: "implement", MaxAttempts: 2}},
			{ID: "review", Kind: workflow.KindAgent, Prompt: "adversary@1", Output: "findings", After: []string{"unit_tests"}, Check: "review"},
		},
		Tools: map[string]workflow.ToolDef{"unit": {Command: "go test -json ./...", Evaluator: "go-test-json"}},
	}
}

func TestV3ChecksView(t *testing.T) {
	def := v3Def()
	require.NoError(t, workflow.Validate(def))
	assert.Equal(t, workflow.PolicyDevelopment, def.PolicyOf())
	assert.True(t, def.HasTests())
	assert.Equal(t, []workflow.CheckView{
		{ID: "review", Type: "review", Scope: "unit", Required: true, StepID: "review"},
		{ID: "unit-tests", Type: "unit", Scope: "unit", Required: true, StepID: "unit_tests"},
	}, def.CheckViews())

	onlyReview := v3Def()
	onlyReview.Checks = map[string]workflow.CheckDef{"review": onlyReview.Checks["review"]}
	assert.False(t, onlyReview.HasTests(), "a review is not a test")

	untested := workflow.Definition{SchemaVersion: 3, Policy: workflow.PolicyUntested, Checks: map[string]workflow.CheckDef{},
		Unit: []workflow.Step{{ID: "implement", Kind: workflow.KindAgent, Prompt: "implementer@1"}}}
	require.NoError(t, workflow.Validate(untested))
	assert.False(t, untested.HasTests())
}

func TestV3SchemaIssues(t *testing.T) {
	mutate := func(f func(*workflow.Definition)) error {
		d := v3Def()
		f(&d)
		return workflow.Validate(d)
	}
	assert.Contains(t, issueCodes(t, mutate(func(d *workflow.Definition) { d.Policy = "" })), workflow.IssueMissingPolicy)
	assert.Contains(t, issueCodes(t, mutate(func(d *workflow.Definition) { d.Policy = "yolo" })), workflow.IssueUnknownPolicy)
	assert.Contains(t, issueCodes(t, mutate(func(d *workflow.Definition) { d.Checks = nil })), workflow.IssueMissingChecks)
	assert.Contains(t, issueCodes(t, mutate(func(d *workflow.Definition) {
		d.Checks["unit-tests"] = workflow.CheckDef{Type: "unit", Scope: "unit"}
	})), workflow.IssueInvalidCheck, "required must be explicit")
	assert.Contains(t, issueCodes(t, mutate(func(d *workflow.Definition) {
		d.Checks["unit-tests"] = workflow.CheckDef{Type: "fuzz", Scope: "unit", Required: yes()}
	})), workflow.IssueInvalidCheck)

	// policy, checks and Step.Check are not v2 fields.
	v2 := v3Def()
	v2.SchemaVersion = 2
	codes := issueCodes(t, workflow.Validate(v2))
	assert.Contains(t, codes, workflow.IssueFieldNotInSchema)

	// the missing "required" is reported on the check.
	var verr *workflow.ValidationError
	err := mutate(func(d *workflow.Definition) { d.Checks["review"] = workflow.CheckDef{Type: "review", Scope: "unit"} })
	require.ErrorAs(t, err, &verr)
	assert.Equal(t, "review", verr.Issues[0].Check)
}

func TestConfigHash(t *testing.T) {
	prompts := map[string]string{"adversary@1": "aaa", "implementer@1": "bbb"}
	base := workflow.ConfigHash(v3Def(), "unit-tests", prompts)
	require.NotEmpty(t, base)
	assert.Equal(t, base, workflow.ConfigHash(v3Def(), "unit-tests", prompts), "stable")
	assert.Empty(t, workflow.ConfigHash(v3Def(), "ghost", prompts))

	d := v3Def()
	d.Tools["unit"] = workflow.ToolDef{Command: "go test -json -race ./...", Evaluator: "go-test-json"}
	assert.NotEqual(t, base, workflow.ConfigHash(d, "unit-tests", prompts), "the command changes it")
	assert.Equal(t, workflow.ConfigHash(v3Def(), "review", prompts), workflow.ConfigHash(d, "review", prompts), "another tool does not")

	review := workflow.ConfigHash(v3Def(), "review", prompts)
	assert.NotEqual(t, review, workflow.ConfigHash(v3Def(), "review", map[string]string{"adversary@1": "ccc"}), "the prompt sha changes it")

	d = v3Def()
	d.Policy = workflow.PolicyDevelopmentSystem
	assert.NotEqual(t, base, workflow.ConfigHash(d, "unit-tests", prompts), "the profile changes it")

	d = v3Def()
	d.Checks["unit-tests"] = workflow.CheckDef{Type: "unit", Scope: "unit", Required: new(bool)}
	assert.NotEqual(t, base, workflow.ConfigHash(d, "unit-tests", prompts), "the declaration changes it")
}

// The v3 seed fixture mirrors the flow the migrations publish: it parses,
// validates, can be published and is a delivery with tests.
func TestSeedV3Fixture(t *testing.T) {
	def := loadFixture(t, "seed.v3.json")
	require.NoError(t, workflow.Validate(def))
	require.NoError(t, workflow.ValidatePublishable(def))
	assert.Equal(t, workflow.PolicyDevelopment, def.PolicyOf())
	assert.True(t, def.HasTests())
}
