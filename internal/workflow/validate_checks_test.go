package workflow_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/workflow"
)

func no() *bool { return new(bool) }

// located returns the issues of err without their detail, to compare codes
// and where they point.
func located(t *testing.T, err error) []workflow.Issue {
	t.Helper()
	if err == nil {
		return nil
	}
	var verr *workflow.ValidationError
	require.ErrorAs(t, err, &verr)
	out := make([]workflow.Issue, len(verr.Issues))
	for i, issue := range verr.Issues {
		issue.Detail = ""
		out[i] = issue
	}
	return out
}

// v3System is v3Def with the development_system profile: a system check in
// the final stage gates integrate.
func v3System() workflow.Definition {
	d := v3Def()
	d.Policy = workflow.PolicyDevelopmentSystem
	d.Checks["system"] = workflow.CheckDef{Type: "system", Scope: "final", Required: yes()}
	d.Tools["e2e"] = workflow.ToolDef{Command: "make e2e"}
	d.Final = []workflow.Step{
		{ID: "system_tests", Kind: workflow.KindTool, Tool: "e2e", Check: "system"},
		{ID: "integrate", Kind: workflow.KindIntegrate, After: []string{"system_tests"}},
	}
	return d
}

func TestPublishValidationOfChecks(t *testing.T) {
	type issue = workflow.Issue
	cases := []struct {
		name   string
		base   func() workflow.Definition
		mutate func(*workflow.Definition)
		want   []issue
	}{
		{
			name: "required_when only takes what is known before running",
			mutate: func(d *workflow.Definition) {
				d.Checks["arch"] = workflow.CheckDef{Type: "architecture", Scope: "unit", Required: no(), RequiredWhen: "changed_files_match:*.go"}
				d.Tools["arch"] = workflow.ToolDef{Command: "make arch"}
				d.Unit = append(d.Unit, workflow.Step{ID: "arch", Kind: workflow.KindTool, Tool: "arch", After: []string{"implement"}, Check: "arch"})
			},
			want: []issue{{Check: "arch", Code: workflow.IssueInvalidRequiredWhen}},
		},
		{
			name: "a step names an undeclared check",
			mutate: func(d *workflow.Definition) {
				d.Tools["lint"] = workflow.ToolDef{Command: "make lint"}
				d.Unit = append(d.Unit, workflow.Step{ID: "lint", Kind: workflow.KindTool, Tool: "lint", After: []string{"implement"}, Check: "ghost"})
			},
			want: []issue{{StepID: "lint", Check: "ghost", Code: workflow.IssueUnknownCheck}},
		},
		{
			name: "two steps produce the same check",
			mutate: func(d *workflow.Definition) {
				d.Unit = append(d.Unit, workflow.Step{ID: "unit_tests_2", Kind: workflow.KindTool, Tool: "unit", After: []string{"review"}, Check: "unit-tests"})
			},
			want: []issue{{StepID: "unit_tests_2", Check: "unit-tests", Code: workflow.IssueCheckProducedTwice}},
		},
		{
			name: "a declared check nobody produces",
			mutate: func(d *workflow.Definition) {
				d.Checks["mutation"] = workflow.CheckDef{Type: "mutation", Scope: "unit", Required: no()}
			},
			want: []issue{{Check: "mutation", Code: workflow.IssueCheckNotProduced}},
		},
		{
			name: "a unit check produced in the final stage",
			mutate: func(d *workflow.Definition) {
				d.Checks["smoke"] = workflow.CheckDef{Type: "system", Scope: "unit", Required: no()}
				d.Tools["smoke"] = workflow.ToolDef{Command: "make smoke"}
				d.Final = []workflow.Step{
					{ID: "smoke", Kind: workflow.KindTool, Tool: "smoke", Check: "smoke"},
					{ID: "integrate", Kind: workflow.KindIntegrate, After: []string{"smoke"}},
				}
			},
			want: []issue{{StepID: "smoke", Check: "smoke", Code: workflow.IssueCheckWrongStage}},
		},
		{
			name: "a tool that commits never produces a check",
			mutate: func(d *workflow.Definition) {
				d.Tools["unit"] = workflow.ToolDef{Command: "go test ./...", Commit: true}
			},
			want: []issue{{StepID: "unit_tests", Check: "unit-tests", Code: workflow.IssueCheckWrongKind}},
		},
		{
			name:   "a review comes from an agent with findings",
			mutate: func(d *workflow.Definition) { d.Unit[2].Output = "" },
			want:   []issue{{StepID: "review", Check: "review", Code: workflow.IssueCheckWrongKind}},
		},
		{
			name: "a tool cannot produce a review",
			mutate: func(d *workflow.Definition) {
				d.Unit[2] = workflow.Step{ID: "review", Kind: workflow.KindTool, Tool: "unit", After: []string{"unit_tests"}, Check: "review"}
			},
			want: []issue{{StepID: "review", Check: "review", Code: workflow.IssueCheckWrongKind}},
		},
		{
			name:   "an optional producer of a required check",
			mutate: func(d *workflow.Definition) { d.Unit[1].Optional = true },
			want:   []issue{{StepID: "unit_tests", Check: "unit-tests", Code: workflow.IssueCheckSkippable}},
		},
		{
			name:   "an unconditional check produced by a conditional step",
			mutate: func(d *workflow.Definition) { d.Unit[1].When = "risk:high" },
			want:   []issue{{StepID: "unit_tests", Check: "unit-tests", Code: workflow.IssueCheckSkippable}},
		},
		{
			name:   "a producer that only runs after a failure",
			mutate: func(d *workflow.Definition) { d.Unit[2].When = workflow.PredPreviousFailed },
			want:   []issue{{StepID: "review", Check: "review", Code: workflow.IssueCheckSkippable}},
		},
		{
			name: "a step condition the check does not imply",
			mutate: func(d *workflow.Definition) {
				d.Checks["arch"] = workflow.CheckDef{Type: "architecture", Scope: "unit", Required: yes(), RequiredWhen: "risk:high"}
				d.Tools["arch"] = workflow.ToolDef{Command: "make arch"}
				d.Unit = append(d.Unit, workflow.Step{ID: "arch", Kind: workflow.KindTool, Tool: "arch", After: []string{"implement"}, Check: "arch", When: "complexity:high"})
			},
			want: []issue{{StepID: "arch", Check: "arch", Code: workflow.IssueCheckSkippable}},
		},
		{
			name: "the profile demands a review per unit",
			mutate: func(d *workflow.Definition) {
				delete(d.Checks, "review")
				d.Unit = d.Unit[:2]
			},
			want: []issue{{Code: workflow.IssuePolicyRequirement}},
		},
		{
			name: "a conditional check does not cover the profile",
			mutate: func(d *workflow.Definition) {
				d.Checks["unit-tests"] = workflow.CheckDef{Type: "unit", Scope: "unit", Required: no()}
			},
			want: []issue{{Code: workflow.IssuePolicyRequirement}},
		},
		{
			name: "the profile demands a final system check",
			base: v3System,
			mutate: func(d *workflow.Definition) {
				d.Checks["system"] = workflow.CheckDef{Type: "system", Scope: "final", Required: yes(), RequiredWhen: "risk:high"}
			},
			want: []issue{{Code: workflow.IssuePolicyRequirement}},
		},
		{
			name:   "integrate runs before a required final check",
			base:   v3System,
			mutate: func(d *workflow.Definition) { d.Final[1].After = nil },
			want:   []issue{{StepID: "integrate", Check: "system", Code: workflow.IssueIntegrateNotGated}},
		},
		{
			name: "an agent changes the code in the final stage without checks after it",
			mutate: func(d *workflow.Definition) {
				d.Final = []workflow.Step{
					{ID: "docs", Kind: workflow.KindAgent, Prompt: "docs@1"},
					{ID: "integrate", Kind: workflow.KindIntegrate, After: []string{"docs"}},
				}
			},
			want: []issue{{StepID: "docs", Code: workflow.IssueFinalModifierUnchecked}},
		},
		{
			name: "a final formatter followed by tests but no review",
			mutate: func(d *workflow.Definition) {
				d.Checks["final-tests"] = workflow.CheckDef{Type: "unit", Scope: "final", Required: yes()}
				d.Tools["fmt"] = workflow.ToolDef{Command: "gofmt -w .", Commit: true}
				d.Final = []workflow.Step{
					{ID: "fmt", Kind: workflow.KindTool, Tool: "fmt"},
					{ID: "final_tests", Kind: workflow.KindTool, Tool: "unit", After: []string{"fmt"}, Check: "final-tests"},
					{ID: "integrate", Kind: workflow.KindIntegrate, After: []string{"final_tests"}},
				}
			},
			want: []issue{{StepID: "fmt", Code: workflow.IssueFinalModifierUnchecked}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := v3Def
			if tc.base != nil {
				base = tc.base
			}
			d := base()
			require.NoError(t, workflow.ValidatePublishable(d), "the base is valid")
			tc.mutate(&d)
			assert.Equal(t, tc.want, located(t, workflow.ValidatePublishable(d)))
		})
	}
}

func TestPublishValidationAcceptsChecks(t *testing.T) {
	cases := []struct {
		name   string
		base   func() workflow.Definition
		mutate func(*workflow.Definition)
	}{
		{
			name: "a step conditional on what the check requires",
			mutate: func(d *workflow.Definition) {
				d.Checks["arch"] = workflow.CheckDef{Type: "architecture", Scope: "unit", Required: yes(), RequiredWhen: "risk:high"}
				d.Tools["arch"] = workflow.ToolDef{Command: "make arch"}
				d.Unit = append(d.Unit, workflow.Step{ID: "arch", Kind: workflow.KindTool, Tool: "arch", After: []string{"implement"}, Check: "arch", When: "risk:high"})
			},
		},
		{
			name: "an optional step producing an optional check",
			mutate: func(d *workflow.Definition) {
				d.Checks["mutation"] = workflow.CheckDef{Type: "mutation", Scope: "unit", Required: no()}
				d.Tools["mutate"] = workflow.ToolDef{Command: "make mutate"}
				d.Unit = append(d.Unit, workflow.Step{ID: "mutate", Kind: workflow.KindTool, Tool: "mutate", After: []string{"unit_tests"}, Check: "mutation", Optional: true})
			},
		},
		{
			name:   "dependencies_done always holds",
			mutate: func(d *workflow.Definition) { d.Unit[1].When = workflow.PredDependenciesDone },
		},
		{
			name: "a formatter per unit, a review with feedback",
			mutate: func(d *workflow.Definition) {
				d.Tools["fmt"] = workflow.ToolDef{Command: "gofmt -w .", Commit: true}
				d.Unit = append(d.Unit, workflow.Step{ID: "fmt", Kind: workflow.KindTool, Tool: "fmt", After: []string{"implement"},
					OnFail: &workflow.OnFail{FeedbackTo: "implement", MaxAttempts: 1}})
				d.Unit[1].After = []string{"fmt"}
				d.Unit[2].OnFindings = &workflow.OnFindings{FeedbackTo: "implement", MaxAttempts: 2}
			},
		},
		{
			name: "a final agent followed by tests and review",
			mutate: func(d *workflow.Definition) {
				d.Checks["final-tests"] = workflow.CheckDef{Type: "unit", Scope: "final", Required: yes()}
				d.Checks["final-review"] = workflow.CheckDef{Type: "review", Scope: "final", Required: yes()}
				d.Final = []workflow.Step{
					{ID: "docs", Kind: workflow.KindAgent, Prompt: "docs@1"},
					{ID: "final_tests", Kind: workflow.KindTool, Tool: "unit", After: []string{"docs"}, Check: "final-tests"},
					{ID: "final_review", Kind: workflow.KindAgent, Prompt: "adversary@1", Output: "findings", After: []string{"final_tests"}, Check: "final-review"},
					{ID: "integrate", Kind: workflow.KindIntegrate, After: []string{"final_review"}},
				}
			},
		},
		{name: "integrate gated by the system check", base: v3System, mutate: func(*workflow.Definition) {}},
		{
			name: "a deliberate delivery without tests",
			mutate: func(d *workflow.Definition) {
				d.Policy = workflow.PolicyUntested
				d.Checks = map[string]workflow.CheckDef{}
				d.Unit = d.Unit[:1]
				d.Final = []workflow.Step{
					{ID: "docs", Kind: workflow.KindAgent, Prompt: "docs@1"},
					{ID: "integrate", Kind: workflow.KindIntegrate, After: []string{"docs"}},
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := v3Def
			if tc.base != nil {
				base = tc.base
			}
			d := base()
			tc.mutate(&d)
			assert.NoError(t, workflow.ValidatePublishable(d))
		})
	}
}

func TestOnlyV3ProfilesPublish(t *testing.T) {
	notPublishable := []workflow.Issue{{Code: workflow.IssueSchemaNotPublishable}}
	for _, name := range []string{"development.v2.json", "seed.v2.json", "development.v1.json"} {
		def := loadFixture(t, name)
		require.NoError(t, workflow.Validate(def), "%s keeps validating for the tasks that pinned it", name)
		assert.Equal(t, notPublishable, located(t, workflow.ValidatePublishable(def)), name)
	}

	legacy := v3Def()
	legacy.Policy = workflow.PolicyLegacy
	require.NoError(t, workflow.Validate(legacy), "the built-in flow runs as legacy")
	assert.Equal(t, notPublishable, located(t, workflow.ValidatePublishable(legacy)))

	assert.NoError(t, workflow.ValidatePublishable(v3Def()))
}
