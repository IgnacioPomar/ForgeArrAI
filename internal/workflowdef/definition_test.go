package workflowdef_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/workflowdef"
)

func loadFixture(t *testing.T, name string) workflowdef.Definition {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	require.NoError(t, err)
	def, err := workflowdef.Parse(data)
	require.NoError(t, err)
	return def
}

func issueCodes(t *testing.T, err error) []workflowdef.IssueCode {
	t.Helper()
	var verr *workflowdef.ValidationError
	require.ErrorAs(t, err, &verr)
	codes := make([]workflowdef.IssueCode, 0, len(verr.Issues))
	for _, issue := range verr.Issues {
		codes = append(codes, issue.Code)
	}
	return codes
}

func TestParseDesignExample(t *testing.T) {
	def := loadFixture(t, "design.v1.json")

	assert.Equal(t, 1, def.SchemaVersion)
	assert.Equal(t, workflowdef.PhaseDesign, def.PhaseType)
	require.Len(t, def.Steps, 6)
	answer := def.Steps[2]
	assert.Equal(t, "answer", answer.ID)
	assert.Equal(t, workflowdef.KindHuman, answer.Kind)
	assert.Equal(t, workflowdef.PredBlockingQuestionsOpen, answer.When)
	review := def.Steps[3]
	assert.Equal(t, []string{"analyze", "answer"}, review.After)
	assert.Equal(t, []string{"request", "findings", "pbi_draft"}, review.Inputs)
	assert.Equal(t, "requirements-adversary", review.AgentType)
}

func TestValidateAcceptsFixtures(t *testing.T) {
	for _, name := range []string{"design.v1.json", "development.v1.json"} {
		t.Run(name, func(t *testing.T) {
			assert.NoError(t, workflowdef.Validate(loadFixture(t, name)))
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
			_, err := workflowdef.Parse([]byte(raw))
			assert.ErrorIs(t, err, workflowdef.ErrInvalidDefinition)
		})
	}
}

func TestParseRejectsMalformedJSON(t *testing.T) {
	_, err := workflowdef.Parse([]byte(`{"schema_version":1,`))
	assert.ErrorIs(t, err, workflowdef.ErrInvalidDefinition)
}

func TestValidateRejects(t *testing.T) {
	agent := func(id string, after ...string) workflowdef.Step {
		return workflowdef.Step{ID: id, Kind: workflowdef.KindAgent, AgentType: "x", After: after}
	}
	base := func(steps ...workflowdef.Step) workflowdef.Definition {
		return workflowdef.Definition{SchemaVersion: 1, PhaseType: workflowdef.PhaseDesign, Steps: steps}
	}

	cases := []struct {
		name string
		def  workflowdef.Definition
		want workflowdef.IssueCode
	}{
		{"schema version", workflowdef.Definition{SchemaVersion: 5, PhaseType: workflowdef.PhaseDesign, Steps: []workflowdef.Step{agent("a")}}, workflowdef.IssueUnsupportedSchema},
		{"phase type", workflowdef.Definition{SchemaVersion: 1, PhaseType: "deploy", Steps: []workflowdef.Step{agent("a")}}, workflowdef.IssueUnknownPhaseType},
		{"no steps", base(), workflowdef.IssueNoSteps},
		{"missing id", base(workflowdef.Step{Kind: workflowdef.KindHuman}), workflowdef.IssueMissingStepID},
		{"duplicate id", base(agent("a"), agent("a")), workflowdef.IssueDuplicateStep},
		{"unknown kind", base(workflowdef.Step{ID: "a", Kind: "script"}), workflowdef.IssueUnknownKind},
		{"agent without agent_type", base(workflowdef.Step{ID: "a", Kind: workflowdef.KindAgent}), workflowdef.IssueMissingAgentType},
		{"tool without tool", base(workflowdef.Step{ID: "a", Kind: workflowdef.KindTool}), workflowdef.IssueMissingTool},
		{"unknown predicate", base(workflowdef.Step{ID: "a", Kind: workflowdef.KindHuman, When: "os.exit(1)"}), workflowdef.IssueUnknownPredicate},
		{"unknown dependency", base(agent("a", "ghost")), workflowdef.IssueUnknownDependency},
		{"self dependency", base(agent("a", "a")), workflowdef.IssueSelfDependency},
		{"cycle", base(agent("a", "c"), agent("b", "a"), agent("c", "b")), workflowdef.IssueCycle},
		{"negative attempts", base(workflowdef.Step{ID: "a", Kind: workflowdef.KindAgent, AgentType: "x", MaxAttempts: -1}), workflowdef.IssueInvalidAttempts},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := workflowdef.Validate(tc.def)
			assert.ErrorIs(t, err, workflowdef.ErrInvalidDefinition)
			assert.Contains(t, issueCodes(t, err), tc.want)
		})
	}
}

func TestValidateReportsEveryIssue(t *testing.T) {
	def := workflowdef.Definition{
		SchemaVersion: 1,
		PhaseType:     workflowdef.PhaseDesign,
		Steps: []workflowdef.Step{
			{ID: "a", Kind: "script"},
			{ID: "b", Kind: workflowdef.KindAgent, After: []string{"ghost"}},
		},
	}
	codes := issueCodes(t, workflowdef.Validate(def))
	assert.ElementsMatch(t, []workflowdef.IssueCode{
		workflowdef.IssueUnknownKind,
		workflowdef.IssueMissingAgentType,
		workflowdef.IssueUnknownDependency,
	}, codes)
}

func yes() *bool { b := true; return &b }

func TestLegacyDerivation(t *testing.T) {
	steps := func(tool workflowdef.ToolDef, optional bool) workflowdef.Definition {
		return workflowdef.Definition{SchemaVersion: 2, Unit: []workflowdef.Step{
			{ID: "implement", Kind: workflowdef.KindAgent, Prompt: "implementer@1"},
			{ID: "fmt", Kind: workflowdef.KindTool, Tool: "fmt", After: []string{"implement"}, Optional: optional,
				OnFail: &workflowdef.OnFail{FeedbackTo: "implement", MaxAttempts: 1}},
		}, Tools: map[string]workflowdef.ToolDef{"fmt": tool}}
	}

	t.Run("a formatter that commits is not a check even with on_fail", func(t *testing.T) {
		def := steps(workflowdef.ToolDef{Command: "gofmt -w .", Commit: true}, false)
		assert.Empty(t, def.CheckViews())
		assert.False(t, def.HasTests())
		assert.Equal(t, workflowdef.PolicyLegacy, def.PolicyOf())
	})
	t.Run("a tool with on_fail is a required unit check", func(t *testing.T) {
		views := steps(workflowdef.ToolDef{Command: "make lint"}, false).CheckViews()
		assert.Equal(t, []workflowdef.CheckView{{ID: "fmt", Type: "unit", Scope: "unit", Required: true, StepID: "fmt"}}, views)
	})
	t.Run("optional tools are not required", func(t *testing.T) {
		assert.False(t, steps(workflowdef.ToolDef{Command: "make lint"}, true).HasTests())
	})
	t.Run("fixtures keep parsing and deriving", func(t *testing.T) {
		for _, name := range []string{"development.v2.json", "seed.v2.json"} {
			def := loadFixture(t, name)
			assert.NoError(t, workflowdef.Validate(def), name)
			assert.Equal(t, workflowdef.PolicyLegacy, def.PolicyOf(), name)
		}
		assert.True(t, loadFixture(t, "seed.v2.json").HasTests())
		assert.Empty(t, loadFixture(t, "development.v1.json").PolicyOf())
	})
}

func v3Def() workflowdef.Definition {
	return workflowdef.Definition{
		SchemaVersion: 3, Policy: workflowdef.PolicyDevelopment,
		Checks: map[string]workflowdef.CheckDef{
			"unit-tests": {Type: "unit", Scope: "unit", Required: yes()},
			"review":     {Type: "review", Scope: "unit", Required: yes()},
		},
		Unit: []workflowdef.Step{
			{ID: "implement", Kind: workflowdef.KindAgent, Prompt: "implementer@1"},
			{ID: "unit_tests", Kind: workflowdef.KindTool, Tool: "unit", After: []string{"implement"}, Check: "unit-tests",
				OnFail: &workflowdef.OnFail{FeedbackTo: "implement", MaxAttempts: 2}},
			{ID: "review", Kind: workflowdef.KindAgent, Prompt: "adversary@1", Output: "findings", After: []string{"unit_tests"}, Check: "review"},
		},
		Tools: map[string]workflowdef.ToolDef{"unit": {Command: "go test -json ./...", Evaluator: "go-test-json"}},
	}
}

func TestV3ChecksView(t *testing.T) {
	def := v3Def()
	require.NoError(t, workflowdef.Validate(def))
	assert.Equal(t, workflowdef.PolicyDevelopment, def.PolicyOf())
	assert.True(t, def.HasTests())
	assert.Equal(t, []workflowdef.CheckView{
		{ID: "review", Type: "review", Scope: "unit", Required: true, StepID: "review"},
		{ID: "unit-tests", Type: "unit", Scope: "unit", Required: true, StepID: "unit_tests"},
	}, def.CheckViews())

	onlyReview := v3Def()
	onlyReview.Checks = map[string]workflowdef.CheckDef{"review": onlyReview.Checks["review"]}
	assert.False(t, onlyReview.HasTests(), "a review is not a test")

	untested := workflowdef.Definition{SchemaVersion: 3, Policy: workflowdef.PolicyUntested, Checks: map[string]workflowdef.CheckDef{},
		Unit: []workflowdef.Step{{ID: "implement", Kind: workflowdef.KindAgent, Prompt: "implementer@1"}}}
	require.NoError(t, workflowdef.Validate(untested))
	assert.False(t, untested.HasTests())
}

func TestV3SchemaIssues(t *testing.T) {
	mutate := func(f func(*workflowdef.Definition)) error {
		d := v3Def()
		f(&d)
		return workflowdef.Validate(d)
	}
	assert.Contains(t, issueCodes(t, mutate(func(d *workflowdef.Definition) { d.Policy = "" })), workflowdef.IssueMissingPolicy)
	assert.Contains(t, issueCodes(t, mutate(func(d *workflowdef.Definition) { d.Policy = "yolo" })), workflowdef.IssueUnknownPolicy)
	assert.Contains(t, issueCodes(t, mutate(func(d *workflowdef.Definition) { d.Checks = nil })), workflowdef.IssueMissingChecks)
	assert.Contains(t, issueCodes(t, mutate(func(d *workflowdef.Definition) {
		d.Checks["unit-tests"] = workflowdef.CheckDef{Type: "unit", Scope: "unit"}
	})), workflowdef.IssueInvalidCheck, "required must be explicit")
	assert.Contains(t, issueCodes(t, mutate(func(d *workflowdef.Definition) {
		d.Checks["unit-tests"] = workflowdef.CheckDef{Type: "fuzz", Scope: "unit", Required: yes()}
	})), workflowdef.IssueInvalidCheck)

	// policy, checks and Step.Check are not v2 fields.
	v2 := v3Def()
	v2.SchemaVersion = 2
	codes := issueCodes(t, workflowdef.Validate(v2))
	assert.Contains(t, codes, workflowdef.IssueFieldNotInSchema)

	// the missing "required" is reported on the check.
	var verr *workflowdef.ValidationError
	err := mutate(func(d *workflowdef.Definition) {
		d.Checks["review"] = workflowdef.CheckDef{Type: "review", Scope: "unit"}
	})
	require.ErrorAs(t, err, &verr)
	assert.Equal(t, "review", verr.Issues[0].Check)
}

func TestConfigHash(t *testing.T) {
	prompts := map[string]string{"adversary@1": "aaa", "implementer@1": "bbb"}
	base := workflowdef.ConfigHash(v3Def(), "unit-tests", prompts)
	require.NotEmpty(t, base)
	assert.Equal(t, base, workflowdef.ConfigHash(v3Def(), "unit-tests", prompts), "stable")
	assert.Empty(t, workflowdef.ConfigHash(v3Def(), "ghost", prompts))

	d := v3Def()
	d.Tools["unit"] = workflowdef.ToolDef{Command: "go test -json -race ./...", Evaluator: "go-test-json"}
	assert.NotEqual(t, base, workflowdef.ConfigHash(d, "unit-tests", prompts), "the command changes it")
	assert.Equal(t, workflowdef.ConfigHash(v3Def(), "review", prompts), workflowdef.ConfigHash(d, "review", prompts), "another tool does not")

	review := workflowdef.ConfigHash(v3Def(), "review", prompts)
	assert.NotEqual(t, review, workflowdef.ConfigHash(v3Def(), "review", map[string]string{"adversary@1": "ccc"}), "the prompt sha changes it")

	d = v3Def()
	d.Policy = workflowdef.PolicyDevelopmentSystem
	assert.NotEqual(t, base, workflowdef.ConfigHash(d, "unit-tests", prompts), "the profile changes it")

	d = v3Def()
	d.Checks["unit-tests"] = workflowdef.CheckDef{Type: "unit", Scope: "unit", Required: new(bool)}
	assert.NotEqual(t, base, workflowdef.ConfigHash(d, "unit-tests", prompts), "the declaration changes it")
}

// The v3 seed fixture mirrors the flow the migrations publish: it parses,
// validates, can be published and is a delivery with tests.
func TestSeedV3Fixture(t *testing.T) {
	def := loadFixture(t, "seed.v3.json")
	require.NoError(t, workflowdef.Validate(def))
	require.NoError(t, workflowdef.ValidatePublishable(def))
	assert.Equal(t, workflowdef.PolicyDevelopment, def.PolicyOf())
	assert.True(t, def.HasTests())
}
