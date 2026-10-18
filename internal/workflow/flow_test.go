package workflow_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/workflow"
	"dor/pkg/contracts"
)

func TestEvaluatorNamesMatchTheRunner(t *testing.T) {
	// The tool evaluators are duplicated here to keep this package free of
	// platform imports; they must stay the ones the runner implements.
	def := workflow.Definition{SchemaVersion: 2, Tools: map[string]workflow.ToolDef{
		"a": {Command: "x", Evaluator: contracts.EvaluatorGoTestJSON},
		"b": {Command: "x", Evaluator: contracts.EvaluatorExitCode},
	}, Unit: []workflow.Step{{ID: "s", Kind: workflow.KindHuman}}}
	assert.NoError(t, workflow.Validate(def))
	assert.Equal(t, contracts.EvaluatorExitCode, workflow.ToolDef{}.EvaluatorOrDefault())
}

func TestValidateAcceptsV2Fixtures(t *testing.T) {
	for _, name := range []string{"development.v2.json", "seed.v2.json"} {
		t.Run(name, func(t *testing.T) {
			assert.NoError(t, workflow.Validate(loadFixture(t, name)))
		})
	}
}

func TestParseDevelopmentV2(t *testing.T) {
	def := loadFixture(t, "development.v2.json")

	require.Len(t, def.Unit, 5)
	require.Len(t, def.Final, 3)
	assert.Equal(t, 3, def.Unit[2].OnFail.MaxAttempts)
	assert.Equal(t, "implement", def.Unit[2].OnFail.FeedbackTo)
	adv := def.Unit[4]
	assert.Equal(t, workflow.OutputFindings, adv.Output)
	assert.Equal(t, []string{"blocker", "should"}, adv.OnFindings.Severity)
	assert.True(t, def.Unit[3].Optional)
	assert.True(t, def.Tools["format"].Commit)
	assert.Equal(t, 600, def.Tools["unit-tests"].TimeoutSeconds)

	step, stage, ok := def.Step("mutation")
	require.True(t, ok)
	assert.Equal(t, workflow.StageFinal, stage)
	assert.Equal(t, workflow.Predicate("risk:high"), step.When)
	assert.True(t, def.HasTests())
}

func TestParseRoundTripsV2(t *testing.T) {
	def := loadFixture(t, "development.v2.json")
	raw, err := json.Marshal(def)
	require.NoError(t, err)
	again, err := workflow.Parse(raw)
	require.NoError(t, err)
	assert.Equal(t, def, again)
}

func TestParseRejectsMoreThanUnknownFields(t *testing.T) {
	cases := map[string]string{
		"unknown tool field":   `{"schema_version":2,"unit":[{"id":"a","kind":"tool","tool":"t"}],"tools":{"t":{"command":"x","shell":"bash"}}}`,
		"unknown feedback key": `{"schema_version":2,"unit":[{"id":"a","kind":"tool","tool":"t","on_fail":{"feedback_to":"b","max_attempts":1,"run":"x"}}]}`,
		"trailing data":        `{"schema_version":2,"unit":[{"id":"a","kind":"human"}]} {"x":1}`,
		"empty":                ``,
		"wrong type":           `{"schema_version":"2"}`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := workflow.Parse([]byte(raw))
			assert.ErrorIs(t, err, workflow.ErrInvalidDefinition)
		})
	}
}

func TestHasTests(t *testing.T) {
	assert.False(t, workflow.Definition{SchemaVersion: 2, Unit: []workflow.Step{
		{ID: "implement", Kind: workflow.KindAgent, Prompt: "implementer@1"},
		{ID: "fmt", Kind: workflow.KindTool, Tool: "fmt"},
	}, Tools: map[string]workflow.ToolDef{"fmt": {Command: "gofmt -w ."}}}.HasTests())
	assert.True(t, loadFixture(t, "seed.v2.json").HasTests())
}

// v2Base builds a valid definition that each case then breaks in one way.
func v2Base() workflow.Definition {
	return workflow.Definition{
		SchemaVersion: 2,
		Unit: []workflow.Step{
			{ID: "implement", Kind: workflow.KindAgent, Prompt: "implementer@1", Session: "unit"},
			{ID: "tests", Kind: workflow.KindTool, Tool: "unit", After: []string{"implement"},
				OnFail: &workflow.OnFail{FeedbackTo: "implement", MaxAttempts: 3}},
			{ID: "adversary", Kind: workflow.KindAgent, Prompt: "adversary@1", After: []string{"tests"}, Output: "findings",
				OnFindings: &workflow.OnFindings{FeedbackTo: "implement", MaxAttempts: 2}},
		},
		Final: []workflow.Step{
			{ID: "integration", Kind: workflow.KindTool, Tool: "unit"},
			{ID: "integrate", Kind: workflow.KindIntegrate, After: []string{"integration"}},
		},
		Tools: map[string]workflow.ToolDef{"unit": {Command: "go test -json ./...", Evaluator: "go-test-json"}},
	}
}

func TestValidateV2BaseIsValid(t *testing.T) {
	require.NoError(t, workflow.Validate(v2Base()))
}

func TestValidateRejectsV2(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(d *workflow.Definition)
		want   workflow.IssueCode
		step   string
	}{
		{"no unit steps", func(d *workflow.Definition) { d.Unit = nil; d.Final = nil }, workflow.IssueNoSteps, ""},
		{"v1 steps in v2", func(d *workflow.Definition) { d.Steps = []workflow.Step{{ID: "x", Kind: workflow.KindHuman}} }, workflow.IssueFieldNotInSchema, ""},
		{"phase type in v2", func(d *workflow.Definition) { d.PhaseType = workflow.PhaseDevelopment }, workflow.IssueFieldNotInSchema, ""},
		{"agent_type in v2", func(d *workflow.Definition) { d.Unit[0].AgentType = "implementer" }, workflow.IssueFieldNotInSchema, "implement"},
		{"duplicate across stages", func(d *workflow.Definition) { d.Final[0].ID = "tests" }, workflow.IssueDuplicateStep, "tests"},
		{"bad step id", func(d *workflow.Definition) { d.Unit[0].ID = "Implement Now" }, workflow.IssueInvalidStepID, "Implement Now"},
		{"agent without prompt", func(d *workflow.Definition) { d.Unit[0].Prompt = "" }, workflow.IssueMissingPrompt, "implement"},
		{"prompt without version", func(d *workflow.Definition) { d.Unit[0].Prompt = "implementer" }, workflow.IssueInvalidPrompt, "implement"},
		{"prompt version zero", func(d *workflow.Definition) { d.Unit[0].Prompt = "implementer@0" }, workflow.IssueInvalidPrompt, "implement"},
		{"bad session", func(d *workflow.Definition) { d.Unit[0].Session = "shared" }, workflow.IssueInvalidSession, "implement"},
		{"bad output", func(d *workflow.Definition) { d.Unit[2].Output = "json" }, workflow.IssueInvalidOutput, "adversary"},
		{"model and by complexity", func(d *workflow.Definition) {
			d.Unit[0].Model = "claude-sonnet-5-5"
			d.Unit[0].ModelByComplexity = map[string]string{"low": "unit"}
		}, workflow.IssueInvalidModel, "implement"},
		{"model with option-like name", func(d *workflow.Definition) { d.Unit[0].Model = "--dangerous" }, workflow.IssueInvalidModel, "implement"},
		{"model by unknown complexity", func(d *workflow.Definition) { d.Unit[0].ModelByComplexity = map[string]string{"huge": "unit"} }, workflow.IssueInvalidModel, "implement"},
		{"prompt on a tool", func(d *workflow.Definition) { d.Unit[1].Prompt = "implementer@1" }, workflow.IssueFieldNotForKind, "tests"},
		{"on_fail on an agent", func(d *workflow.Definition) {
			d.Unit[0].OnFail = &workflow.OnFail{FeedbackTo: "implement", MaxAttempts: 1}
		}, workflow.IssueFieldNotForKind, "implement"},
		{"on_findings on a tool", func(d *workflow.Definition) {
			d.Unit[1].OnFindings = &workflow.OnFindings{FeedbackTo: "implement", MaxAttempts: 1}
		}, workflow.IssueFieldNotForKind, "tests"},
		{"on_findings without findings output", func(d *workflow.Definition) { d.Unit[2].Output = "" }, workflow.IssueFeedbackWithoutOutput, "adversary"},
		{"tool step with unknown tool", func(d *workflow.Definition) { d.Unit[1].Tool = "ghost" }, workflow.IssueUnknownTool, "tests"},
		{"tool step without tool", func(d *workflow.Definition) { d.Unit[1].Tool = "" }, workflow.IssueMissingTool, "tests"},
		{"integrate in the unit stage", func(d *workflow.Definition) {
			d.Unit = append(d.Unit, workflow.Step{ID: "late", Kind: workflow.KindIntegrate})
		}, workflow.IssueMisplacedStep, "late"},
		{"two integrates", func(d *workflow.Definition) {
			d.Final = append(d.Final, workflow.Step{ID: "again", Kind: workflow.KindIntegrate})
		}, workflow.IssueMisplacedStep, "again"},
		{"step after integrate", func(d *workflow.Definition) {
			d.Final = append(d.Final, workflow.Step{ID: "docs", Kind: workflow.KindHuman, After: []string{"integrate"}})
		}, workflow.IssueMisplacedStep, "docs"},
		{"dependency in another stage", func(d *workflow.Definition) { d.Final[0].After = []string{"tests"} }, workflow.IssueCrossStageDependency, "integration"},
		{"cycle", func(d *workflow.Definition) { d.Unit[0].After = []string{"adversary"} }, workflow.IssueCycle, ""},
		{"self dependency", func(d *workflow.Definition) { d.Unit[1].After = []string{"tests"} }, workflow.IssueSelfDependency, "tests"},
		{"unknown dependency", func(d *workflow.Definition) { d.Unit[1].After = []string{"ghost"} }, workflow.IssueUnknownDependency, "tests"},
		{"feedback to unknown step", func(d *workflow.Definition) { d.Unit[1].OnFail.FeedbackTo = "ghost" }, workflow.IssueUnknownFeedbackTarget, "tests"},
		{"feedback without target", func(d *workflow.Definition) { d.Unit[1].OnFail.FeedbackTo = "" }, workflow.IssueMissingFeedbackTarget, "tests"},
		{"feedback to a tool", func(d *workflow.Definition) { d.Unit[2].OnFindings.FeedbackTo = "tests" }, workflow.IssueInvalidFeedbackTarget, "adversary"},
		{"feedback to itself", func(d *workflow.Definition) { d.Unit[2].OnFindings.FeedbackTo = "adversary" }, workflow.IssueInvalidFeedbackTarget, "adversary"},
		{"feedback to a later agent", func(d *workflow.Definition) {
			d.Unit[1].OnFail.FeedbackTo = "adversary"
		}, workflow.IssueInvalidFeedbackTarget, "tests"},
		{"feedback to an unrelated agent", func(d *workflow.Definition) { d.Unit[0].After = nil; d.Unit[1].After = nil }, workflow.IssueInvalidFeedbackTarget, "tests"},
		{"feedback to another stage", func(d *workflow.Definition) {
			d.Final[0].OnFail = &workflow.OnFail{FeedbackTo: "implement", MaxAttempts: 1}
		}, workflow.IssueInvalidFeedbackTarget, "integration"},
		{"on_fail limit zero", func(d *workflow.Definition) { d.Unit[1].OnFail.MaxAttempts = 0 }, workflow.IssueInvalidAttempts, "tests"},
		{"on_findings negative limit", func(d *workflow.Definition) { d.Unit[2].OnFindings.MaxAttempts = -1 }, workflow.IssueInvalidAttempts, "adversary"},
		{"unknown severity", func(d *workflow.Definition) { d.Unit[2].OnFindings.Severity = []string{"minor"} }, workflow.IssueInvalidSeverity, "adversary"},
		{"unknown predicate", func(d *workflow.Definition) { d.Unit[0].When = "risk:extreme" }, workflow.IssueUnknownPredicate, "implement"},
		{"empty command", func(d *workflow.Definition) { d.Tools["unit"] = workflow.ToolDef{Command: "  "} }, workflow.IssueInvalidTool, ""},
		{"unterminated quote", func(d *workflow.Definition) { d.Tools["unit"] = workflow.ToolDef{Command: `go test "./...`} }, workflow.IssueInvalidTool, ""},
		{"unknown evaluator", func(d *workflow.Definition) { d.Tools["unit"] = workflow.ToolDef{Command: "x", Evaluator: "regex"} }, workflow.IssueInvalidTool, ""},
		{"negative timeout", func(d *workflow.Definition) { d.Tools["unit"] = workflow.ToolDef{Command: "x", TimeoutSeconds: -1} }, workflow.IssueInvalidTool, ""},
		{"unknown kind", func(d *workflow.Definition) { d.Unit[0].Kind = "script" }, workflow.IssueUnknownKind, "implement"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			def := v2Base()
			tc.mutate(&def)
			err := workflow.Validate(def)
			assert.ErrorIs(t, err, workflow.ErrInvalidDefinition)
			var verr *workflow.ValidationError
			require.ErrorAs(t, err, &verr)
			for _, issue := range verr.Issues {
				if issue.Code == tc.want && (tc.step == "" || issue.StepID == tc.step) {
					return
				}
			}
			t.Fatalf("want %s on %q, got %+v", tc.want, tc.step, verr.Issues)
		})
	}
}

func TestValidateRejectsV2FieldsInV1(t *testing.T) {
	def := workflow.Definition{SchemaVersion: 1, PhaseType: workflow.PhaseDevelopment, Steps: []workflow.Step{
		{ID: "a", Kind: workflow.KindAgent, AgentType: "x", Prompt: "p@1"},
		{ID: "b", Kind: workflow.KindIntegrate},
	}, Unit: []workflow.Step{{ID: "u", Kind: workflow.KindHuman}}}
	codes := issueCodes(t, workflow.Validate(def))
	assert.Contains(t, codes, workflow.IssueFieldNotInSchema)
	assert.Contains(t, codes, workflow.IssueUnknownKind)
}

func TestValidateToolIssueNamesTheTool(t *testing.T) {
	def := v2Base()
	def.Tools["unit"] = workflow.ToolDef{}
	var verr *workflow.ValidationError
	require.ErrorAs(t, workflow.Validate(def), &verr)
	require.Len(t, verr.Issues, 1)
	assert.Equal(t, "unit", verr.Issues[0].Tool)
	assert.Contains(t, verr.Error(), "tool:unit")
}

func TestValidateAcceptsTransitiveFeedbackTarget(t *testing.T) {
	def := v2Base() // adversary follows tests which follow implement
	assert.Equal(t, "implement", def.Unit[2].OnFindings.FeedbackTo)
	assert.NoError(t, workflow.Validate(def))
}

func TestValidateAcceptsEveryPredicate(t *testing.T) {
	for _, when := range []workflow.Predicate{
		"", "blocking_questions_open", "questions_answered", "dependencies_done", "required_tests_green",
		"required_tests_failed", "previous_failed", "risk:low", "risk:high", "complexity:medium", "unit_risk:R0", "unit_risk:R3",
		"changed_files_match:*.go", "changed_files_match:web/src/*.vue",
	} {
		def := v2Base()
		def.Unit[0].When = when
		assert.NoError(t, workflow.Validate(def), string(when))
	}
	for _, when := range []workflow.Predicate{
		"risk:", "risk:extreme", "complexity:huge", "unit_risk:", "unit_risk:R4", "unit_risk:low", "changed_files_match:", "changed_files_match:[", "os.exit(1)", "RISK:high", "risk",
	} {
		def := v2Base()
		def.Unit[0].When = when
		assert.Contains(t, issueCodes(t, workflow.Validate(def)), workflow.IssueUnknownPredicate, string(when))
	}
}

func TestSplitCommand(t *testing.T) {
	cases := []struct {
		in   string
		want []string
		err  bool
	}{
		{"go test -json ./...", []string{"go", "test", "-json", "./..."}, false},
		{"  gofmt   -w  . ", []string{"gofmt", "-w", "."}, false},
		{`sh -c "go vet ./... && echo 'ok'"`, []string{"sh", "-c", "go vet ./... && echo 'ok'"}, false},
		{`echo 'a "b" \n'`, []string{"echo", `a "b" \n`}, false},
		{`echo "say \"hi\""`, []string{"echo", `say "hi"`}, false},
		{`go test ""`, []string{"go", "test", ""}, false},
		{`a\ b c`, []string{"a b", "c"}, false},
		{"", nil, true},
		{"go 'x", nil, true},
		{`go "x`, nil, true},
		{`go \`, nil, true},
	}
	for _, tc := range cases {
		got, err := workflow.SplitCommand(tc.in)
		if tc.err {
			assert.Error(t, err, tc.in)
			continue
		}
		require.NoError(t, err, tc.in)
		assert.Equal(t, tc.want, got, tc.in)
	}
}

func TestParsePromptRef(t *testing.T) {
	key, version, err := workflow.ParsePromptRef("style-fixer@12")
	require.NoError(t, err)
	assert.Equal(t, "style-fixer", key)
	assert.Equal(t, 12, version)
	for _, bad := range []string{"", "x", "x@", "@1", "x@0", "x@-1", "x@1.5", "X@1", "a b@1", "x@99999999999999999999"} {
		_, _, err := workflow.ParsePromptRef(bad)
		assert.Error(t, err, bad)
	}
}

func TestModelFor(t *testing.T) {
	cases := []struct {
		name       string
		step       workflow.Step
		complexity string
		want       string
	}{
		{"default is the unit model", workflow.Step{}, "low", "plan-model"},
		{"unit keyword", workflow.Step{Model: "unit"}, "low", "plan-model"},
		{"fixed model", workflow.Step{Model: "claude-haiku-5-5"}, "high", "claude-haiku-5-5"},
		{"by complexity", workflow.Step{ModelByComplexity: map[string]string{"low": "cheap", "high": "unit"}}, "low", "cheap"},
		{"by complexity naming unit", workflow.Step{ModelByComplexity: map[string]string{"low": "cheap", "high": "unit"}}, "high", "plan-model"},
		{"complexity not listed", workflow.Step{ModelByComplexity: map[string]string{"low": "cheap"}}, "medium", "plan-model"},
		{"unknown complexity", workflow.Step{ModelByComplexity: map[string]string{"low": "cheap"}}, "", "plan-model"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.step.ModelFor("plan-model", tc.complexity))
			m, fixed := tc.step.FixedModel(tc.complexity)
			assert.Equal(t, tc.want != "plan-model", fixed)
			if fixed {
				assert.Equal(t, tc.want, m)
			}
		})
	}
	assert.Equal(t, "", workflow.Step{}.ModelFor("", "low"))
}

// The agent steps of the unit stage that fix their model override the
// selection of the unit; tool steps and the final stage do not count.
func TestUnitModelOverrides(t *testing.T) {
	def := workflow.Definition{
		Unit: []workflow.Step{
			{ID: "implement", Kind: workflow.KindAgent, Model: workflow.ModelUnit},
			{ID: "tests", Kind: workflow.KindTool, Tool: "tests"},
			{ID: "review", Kind: workflow.KindAgent, Model: "claude-opus-5-5"},
			{ID: "style", Kind: workflow.KindAgent, ModelByComplexity: map[string]string{"low": "claude-haiku-5-5", "high": "unit"}},
		},
		Final: []workflow.Step{{ID: "final_review", Kind: workflow.KindAgent, Model: "claude-opus-5-5"}},
	}
	assert.Equal(t, []contracts.StepModelOverride{{Step: "review", Model: "claude-opus-5-5"}, {Step: "style", Model: "claude-haiku-5-5"}}, def.UnitModelOverrides("low"))
	assert.Equal(t, []contracts.StepModelOverride{{Step: "review", Model: "claude-opus-5-5"}}, def.UnitModelOverrides("high"))
	assert.Nil(t, workflow.Definition{Unit: def.Unit[:2]}.UnitModelOverrides("low"))
}

func TestDefaults(t *testing.T) {
	assert.Equal(t, workflow.SessionNew, workflow.Step{}.SessionOrDefault())
	assert.Equal(t, workflow.SessionUnit, workflow.Step{Session: "unit"}.SessionOrDefault())
	assert.Equal(t, []string{"blocker", "should"}, workflow.OnFindings{}.SeveritiesOrDefault())
	assert.Equal(t, []string{"nit"}, workflow.OnFindings{Severity: []string{"nit"}}.SeveritiesOrDefault())
}

func TestFixturesAreStrictJSON(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("testdata", "*.json"))
	require.NoError(t, err)
	require.NotEmpty(t, files)
	for _, f := range files {
		data, err := os.ReadFile(f)
		require.NoError(t, err)
		_, err = workflow.Parse(data)
		assert.NoError(t, err, f)
	}
}
