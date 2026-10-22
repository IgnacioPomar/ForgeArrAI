package workflowdef_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

func TestEvaluatorNamesMatchTheRunner(t *testing.T) {
	// The tool evaluators are duplicated here to keep this package free of
	// platform imports; they must stay the ones the runner implements.
	def := workflowdef.Definition{SchemaVersion: 2, Tools: map[string]workflowdef.ToolDef{
		"a": {Command: "x", Evaluator: contracts.EvaluatorGoTestJSON},
		"b": {Command: "x", Evaluator: contracts.EvaluatorExitCode},
	}, Unit: []workflowdef.Step{{ID: "s", Kind: workflowdef.KindHuman}}}
	assert.NoError(t, workflowdef.Validate(def))
	assert.Equal(t, contracts.EvaluatorExitCode, workflowdef.ToolDef{}.EvaluatorOrDefault())
}

func TestValidateAcceptsV2Fixtures(t *testing.T) {
	for _, name := range []string{"development.v2.json", "seed.v2.json"} {
		t.Run(name, func(t *testing.T) {
			assert.NoError(t, workflowdef.Validate(loadFixture(t, name)))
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
	assert.Equal(t, workflowdef.OutputFindings, adv.Output)
	assert.Equal(t, []string{"blocker", "should"}, adv.OnFindings.Severity)
	assert.True(t, def.Unit[3].Optional)
	assert.True(t, def.Tools["format"].Commit)
	assert.Equal(t, 600, def.Tools["unit-tests"].TimeoutSeconds)

	step, stage, ok := def.Step("mutation")
	require.True(t, ok)
	assert.Equal(t, workflowdef.StageFinal, stage)
	assert.Equal(t, workflowdef.Predicate("risk:high"), step.When)
	assert.True(t, def.HasTests())
}

func TestParseRoundTripsV2(t *testing.T) {
	def := loadFixture(t, "development.v2.json")
	raw, err := json.Marshal(def)
	require.NoError(t, err)
	again, err := workflowdef.Parse(raw)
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
			_, err := workflowdef.Parse([]byte(raw))
			assert.ErrorIs(t, err, workflowdef.ErrInvalidDefinition)
		})
	}
}

func TestHasTests(t *testing.T) {
	assert.False(t, workflowdef.Definition{SchemaVersion: 2, Unit: []workflowdef.Step{
		{ID: "implement", Kind: workflowdef.KindAgent, Prompt: "implementer@1"},
		{ID: "fmt", Kind: workflowdef.KindTool, Tool: "fmt"},
	}, Tools: map[string]workflowdef.ToolDef{"fmt": {Command: "gofmt -w ."}}}.HasTests())
	assert.True(t, loadFixture(t, "seed.v2.json").HasTests())
}

// v2Base builds a valid definition that each case then breaks in one way.
func v2Base() workflowdef.Definition {
	return workflowdef.Definition{
		SchemaVersion: 2,
		Unit: []workflowdef.Step{
			{ID: "implement", Kind: workflowdef.KindAgent, Prompt: "implementer@1", Session: "unit"},
			{ID: "tests", Kind: workflowdef.KindTool, Tool: "unit", After: []string{"implement"},
				OnFail: &workflowdef.OnFail{FeedbackTo: "implement", MaxAttempts: 3}},
			{ID: "adversary", Kind: workflowdef.KindAgent, Prompt: "adversary@1", After: []string{"tests"}, Output: "findings",
				OnFindings: &workflowdef.OnFindings{FeedbackTo: "implement", MaxAttempts: 2}},
		},
		Final: []workflowdef.Step{
			{ID: "integration", Kind: workflowdef.KindTool, Tool: "unit"},
			{ID: "integrate", Kind: workflowdef.KindIntegrate, After: []string{"integration"}},
		},
		Tools: map[string]workflowdef.ToolDef{"unit": {Command: "go test -json ./...", Evaluator: "go-test-json"}},
	}
}

func TestValidateV2BaseIsValid(t *testing.T) {
	require.NoError(t, workflowdef.Validate(v2Base()))
}

func TestValidateRejectsV2(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(d *workflowdef.Definition)
		want   workflowdef.IssueCode
		step   string
	}{
		{"no unit steps", func(d *workflowdef.Definition) { d.Unit = nil; d.Final = nil }, workflowdef.IssueNoSteps, ""},
		{"v1 steps in v2", func(d *workflowdef.Definition) { d.Steps = []workflowdef.Step{{ID: "x", Kind: workflowdef.KindHuman}} }, workflowdef.IssueFieldNotInSchema, ""},
		{"phase type in v2", func(d *workflowdef.Definition) { d.PhaseType = workflowdef.PhaseDevelopment }, workflowdef.IssueFieldNotInSchema, ""},
		{"agent_type in v2", func(d *workflowdef.Definition) { d.Unit[0].AgentType = "implementer" }, workflowdef.IssueFieldNotInSchema, "implement"},
		{"duplicate across stages", func(d *workflowdef.Definition) { d.Final[0].ID = "tests" }, workflowdef.IssueDuplicateStep, "tests"},
		{"bad step id", func(d *workflowdef.Definition) { d.Unit[0].ID = "Implement Now" }, workflowdef.IssueInvalidStepID, "Implement Now"},
		{"agent without prompt", func(d *workflowdef.Definition) { d.Unit[0].Prompt = "" }, workflowdef.IssueMissingPrompt, "implement"},
		{"prompt without version", func(d *workflowdef.Definition) { d.Unit[0].Prompt = "implementer" }, workflowdef.IssueInvalidPrompt, "implement"},
		{"prompt version zero", func(d *workflowdef.Definition) { d.Unit[0].Prompt = "implementer@0" }, workflowdef.IssueInvalidPrompt, "implement"},
		{"bad session", func(d *workflowdef.Definition) { d.Unit[0].Session = "shared" }, workflowdef.IssueInvalidSession, "implement"},
		{"bad output", func(d *workflowdef.Definition) { d.Unit[2].Output = "json" }, workflowdef.IssueInvalidOutput, "adversary"},
		{"model and by complexity", func(d *workflowdef.Definition) {
			d.Unit[0].Model = "claude-sonnet-5-5"
			d.Unit[0].ModelByComplexity = map[string]string{"low": "unit"}
		}, workflowdef.IssueInvalidModel, "implement"},
		{"model with option-like name", func(d *workflowdef.Definition) { d.Unit[0].Model = "--dangerous" }, workflowdef.IssueInvalidModel, "implement"},
		{"model by unknown complexity", func(d *workflowdef.Definition) { d.Unit[0].ModelByComplexity = map[string]string{"huge": "unit"} }, workflowdef.IssueInvalidModel, "implement"},
		{"prompt on a tool", func(d *workflowdef.Definition) { d.Unit[1].Prompt = "implementer@1" }, workflowdef.IssueFieldNotForKind, "tests"},
		{"on_fail on an agent", func(d *workflowdef.Definition) {
			d.Unit[0].OnFail = &workflowdef.OnFail{FeedbackTo: "implement", MaxAttempts: 1}
		}, workflowdef.IssueFieldNotForKind, "implement"},
		{"on_findings on a tool", func(d *workflowdef.Definition) {
			d.Unit[1].OnFindings = &workflowdef.OnFindings{FeedbackTo: "implement", MaxAttempts: 1}
		}, workflowdef.IssueFieldNotForKind, "tests"},
		{"on_findings without findings output", func(d *workflowdef.Definition) { d.Unit[2].Output = "" }, workflowdef.IssueFeedbackWithoutOutput, "adversary"},
		{"tool step with unknown tool", func(d *workflowdef.Definition) { d.Unit[1].Tool = "ghost" }, workflowdef.IssueUnknownTool, "tests"},
		{"tool step without tool", func(d *workflowdef.Definition) { d.Unit[1].Tool = "" }, workflowdef.IssueMissingTool, "tests"},
		{"integrate in the unit stage", func(d *workflowdef.Definition) {
			d.Unit = append(d.Unit, workflowdef.Step{ID: "late", Kind: workflowdef.KindIntegrate})
		}, workflowdef.IssueMisplacedStep, "late"},
		{"two integrates", func(d *workflowdef.Definition) {
			d.Final = append(d.Final, workflowdef.Step{ID: "again", Kind: workflowdef.KindIntegrate})
		}, workflowdef.IssueMisplacedStep, "again"},
		{"step after integrate", func(d *workflowdef.Definition) {
			d.Final = append(d.Final, workflowdef.Step{ID: "docs", Kind: workflowdef.KindHuman, After: []string{"integrate"}})
		}, workflowdef.IssueMisplacedStep, "docs"},
		{"dependency in another stage", func(d *workflowdef.Definition) { d.Final[0].After = []string{"tests"} }, workflowdef.IssueCrossStageDependency, "integration"},
		{"cycle", func(d *workflowdef.Definition) { d.Unit[0].After = []string{"adversary"} }, workflowdef.IssueCycle, ""},
		{"self dependency", func(d *workflowdef.Definition) { d.Unit[1].After = []string{"tests"} }, workflowdef.IssueSelfDependency, "tests"},
		{"unknown dependency", func(d *workflowdef.Definition) { d.Unit[1].After = []string{"ghost"} }, workflowdef.IssueUnknownDependency, "tests"},
		{"feedback to unknown step", func(d *workflowdef.Definition) { d.Unit[1].OnFail.FeedbackTo = "ghost" }, workflowdef.IssueUnknownFeedbackTarget, "tests"},
		{"feedback without target", func(d *workflowdef.Definition) { d.Unit[1].OnFail.FeedbackTo = "" }, workflowdef.IssueMissingFeedbackTarget, "tests"},
		{"feedback to a tool", func(d *workflowdef.Definition) { d.Unit[2].OnFindings.FeedbackTo = "tests" }, workflowdef.IssueInvalidFeedbackTarget, "adversary"},
		{"feedback to itself", func(d *workflowdef.Definition) { d.Unit[2].OnFindings.FeedbackTo = "adversary" }, workflowdef.IssueInvalidFeedbackTarget, "adversary"},
		{"feedback to a later agent", func(d *workflowdef.Definition) {
			d.Unit[1].OnFail.FeedbackTo = "adversary"
		}, workflowdef.IssueInvalidFeedbackTarget, "tests"},
		{"feedback to an unrelated agent", func(d *workflowdef.Definition) { d.Unit[0].After = nil; d.Unit[1].After = nil }, workflowdef.IssueInvalidFeedbackTarget, "tests"},
		{"feedback to another stage", func(d *workflowdef.Definition) {
			d.Final[0].OnFail = &workflowdef.OnFail{FeedbackTo: "implement", MaxAttempts: 1}
		}, workflowdef.IssueInvalidFeedbackTarget, "integration"},
		{"on_fail limit zero", func(d *workflowdef.Definition) { d.Unit[1].OnFail.MaxAttempts = 0 }, workflowdef.IssueInvalidAttempts, "tests"},
		{"on_findings negative limit", func(d *workflowdef.Definition) { d.Unit[2].OnFindings.MaxAttempts = -1 }, workflowdef.IssueInvalidAttempts, "adversary"},
		{"unknown severity", func(d *workflowdef.Definition) { d.Unit[2].OnFindings.Severity = []string{"minor"} }, workflowdef.IssueInvalidSeverity, "adversary"},
		{"unknown predicate", func(d *workflowdef.Definition) { d.Unit[0].When = "risk:extreme" }, workflowdef.IssueUnknownPredicate, "implement"},
		{"empty command", func(d *workflowdef.Definition) { d.Tools["unit"] = workflowdef.ToolDef{Command: "  "} }, workflowdef.IssueInvalidTool, ""},
		{"unterminated quote", func(d *workflowdef.Definition) { d.Tools["unit"] = workflowdef.ToolDef{Command: `go test "./...`} }, workflowdef.IssueInvalidTool, ""},
		{"unknown evaluator", func(d *workflowdef.Definition) {
			d.Tools["unit"] = workflowdef.ToolDef{Command: "x", Evaluator: "regex"}
		}, workflowdef.IssueInvalidTool, ""},
		{"negative timeout", func(d *workflowdef.Definition) {
			d.Tools["unit"] = workflowdef.ToolDef{Command: "x", TimeoutSeconds: -1}
		}, workflowdef.IssueInvalidTool, ""},
		{"unknown kind", func(d *workflowdef.Definition) { d.Unit[0].Kind = "script" }, workflowdef.IssueUnknownKind, "implement"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			def := v2Base()
			tc.mutate(&def)
			err := workflowdef.Validate(def)
			assert.ErrorIs(t, err, workflowdef.ErrInvalidDefinition)
			var verr *workflowdef.ValidationError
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
	def := workflowdef.Definition{SchemaVersion: 1, PhaseType: workflowdef.PhaseDevelopment, Steps: []workflowdef.Step{
		{ID: "a", Kind: workflowdef.KindAgent, AgentType: "x", Prompt: "p@1"},
		{ID: "b", Kind: workflowdef.KindIntegrate},
	}, Unit: []workflowdef.Step{{ID: "u", Kind: workflowdef.KindHuman}}}
	codes := issueCodes(t, workflowdef.Validate(def))
	assert.Contains(t, codes, workflowdef.IssueFieldNotInSchema)
	assert.Contains(t, codes, workflowdef.IssueUnknownKind)
}

func TestValidateToolIssueNamesTheTool(t *testing.T) {
	def := v2Base()
	def.Tools["unit"] = workflowdef.ToolDef{}
	var verr *workflowdef.ValidationError
	require.ErrorAs(t, workflowdef.Validate(def), &verr)
	require.Len(t, verr.Issues, 1)
	assert.Equal(t, "unit", verr.Issues[0].Tool)
	assert.Contains(t, verr.Error(), "tool:unit")
}

func TestValidateAcceptsTransitiveFeedbackTarget(t *testing.T) {
	def := v2Base() // adversary follows tests which follow implement
	assert.Equal(t, "implement", def.Unit[2].OnFindings.FeedbackTo)
	assert.NoError(t, workflowdef.Validate(def))
}

func TestValidateAcceptsEveryPredicate(t *testing.T) {
	for _, when := range []workflowdef.Predicate{
		"", "blocking_questions_open", "questions_answered", "dependencies_done", "required_tests_green",
		"required_tests_failed", "previous_failed", "risk:low", "risk:high", "complexity:medium", "unit_risk:R0", "unit_risk:R3",
		"changed_files_match:*.go", "changed_files_match:web/src/*.vue",
	} {
		def := v2Base()
		def.Unit[0].When = when
		assert.NoError(t, workflowdef.Validate(def), string(when))
	}
	for _, when := range []workflowdef.Predicate{
		"risk:", "risk:extreme", "complexity:huge", "unit_risk:", "unit_risk:R4", "unit_risk:low", "changed_files_match:", "changed_files_match:[", "os.exit(1)", "RISK:high", "risk",
	} {
		def := v2Base()
		def.Unit[0].When = when
		assert.Contains(t, issueCodes(t, workflowdef.Validate(def)), workflowdef.IssueUnknownPredicate, string(when))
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
		got, err := workflowdef.SplitCommand(tc.in)
		if tc.err {
			assert.Error(t, err, tc.in)
			continue
		}
		require.NoError(t, err, tc.in)
		assert.Equal(t, tc.want, got, tc.in)
	}
}

func TestParsePromptRef(t *testing.T) {
	key, version, err := workflowdef.ParseSkillRef("style-fixer@12")
	require.NoError(t, err)
	assert.Equal(t, "style-fixer", key)
	assert.Equal(t, 12, version)
	for _, bad := range []string{"", "x", "x@", "@1", "x@0", "x@-1", "x@1.5", "X@1", "a b@1", "x@99999999999999999999"} {
		_, _, err := workflowdef.ParseSkillRef(bad)
		assert.Error(t, err, bad)
	}
}

func TestModelFor(t *testing.T) {
	cases := []struct {
		name       string
		step       workflowdef.Step
		complexity string
		want       string
	}{
		{"default is the unit model", workflowdef.Step{}, "low", "plan-model"},
		{"unit keyword", workflowdef.Step{Model: "unit"}, "low", "plan-model"},
		{"fixed model", workflowdef.Step{Model: "claude-haiku-5-5"}, "high", "claude-haiku-5-5"},
		{"by complexity", workflowdef.Step{ModelByComplexity: map[string]string{"low": "cheap", "high": "unit"}}, "low", "cheap"},
		{"by complexity naming unit", workflowdef.Step{ModelByComplexity: map[string]string{"low": "cheap", "high": "unit"}}, "high", "plan-model"},
		{"complexity not listed", workflowdef.Step{ModelByComplexity: map[string]string{"low": "cheap"}}, "medium", "plan-model"},
		{"unknown complexity", workflowdef.Step{ModelByComplexity: map[string]string{"low": "cheap"}}, "", "plan-model"},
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
	assert.Equal(t, "", workflowdef.Step{}.ModelFor("", "low"))
}

// The agent steps of the unit stage that fix their model override the
// selection of the unit; tool steps and the final stage do not count.
func TestTaskModelOverrides(t *testing.T) {
	def := workflowdef.Definition{
		Unit: []workflowdef.Step{
			{ID: "implement", Kind: workflowdef.KindAgent, Model: workflowdef.ModelUnit},
			{ID: "tests", Kind: workflowdef.KindTool, Tool: "tests"},
			{ID: "review", Kind: workflowdef.KindAgent, Model: "claude-opus-5-5"},
			{ID: "style", Kind: workflowdef.KindAgent, ModelByComplexity: map[string]string{"low": "claude-haiku-5-5", "high": "unit"}},
		},
		Final: []workflowdef.Step{{ID: "final_review", Kind: workflowdef.KindAgent, Model: "claude-opus-5-5"}},
	}
	assert.Equal(t, []contracts.StepModelOverride{{Step: "review", Model: "claude-opus-5-5"}, {Step: "style", Model: "claude-haiku-5-5"}}, def.TaskModelOverrides("low"))
	assert.Equal(t, []contracts.StepModelOverride{{Step: "review", Model: "claude-opus-5-5"}}, def.TaskModelOverrides("high"))
	assert.Nil(t, workflowdef.Definition{Unit: def.Unit[:2]}.TaskModelOverrides("low"))
}

func TestDefaults(t *testing.T) {
	assert.Equal(t, workflowdef.SessionNew, workflowdef.Step{}.SessionOrDefault())
	assert.Equal(t, workflowdef.SessionUnit, workflowdef.Step{Session: "unit"}.SessionOrDefault())
	assert.Equal(t, []string{"blocker", "should"}, workflowdef.OnFindings{}.SeveritiesOrDefault())
	assert.Equal(t, []string{"nit"}, workflowdef.OnFindings{Severity: []string{"nit"}}.SeveritiesOrDefault())
}

func TestFixturesAreStrictJSON(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("testdata", "*.json"))
	require.NoError(t, err)
	require.NotEmpty(t, files)
	for _, f := range files {
		data, err := os.ReadFile(f)
		require.NoError(t, err)
		_, err = workflowdef.Parse(data)
		assert.NoError(t, err, f)
	}
}
