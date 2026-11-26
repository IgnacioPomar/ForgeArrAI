package workflowdef_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/workflowdef"
)

func no() *bool { return new(bool) }

// located returns the issues of err without their detail, to compare codes
// and where they point.
func located(t *testing.T, err error) []workflowdef.Issue {
	t.Helper()
	if err == nil {
		return nil
	}
	var verr *workflowdef.ValidationError
	require.ErrorAs(t, err, &verr)
	out := make([]workflowdef.Issue, len(verr.Issues))
	for i, issue := range verr.Issues {
		issue.Detail = ""
		out[i] = issue
	}
	return out
}

// v3System is v3Def with the development_system profile: a system check in
// the final stage gates integrate.
func v3System() workflowdef.Definition {
	d := v3Def()
	d.Policy = workflowdef.PolicyDevelopmentSystem
	d.Checks["system"] = workflowdef.CheckDef{Type: "system", Scope: "final", Required: yes()}
	d.Tools["e2e"] = workflowdef.ToolDef{Command: "make e2e"}
	d.Final = []workflowdef.Step{
		{ID: "system_tests", Kind: workflowdef.KindTool, Tool: "e2e", Check: "system"},
		{ID: "integrate", Kind: workflowdef.KindIntegrate, After: []string{"system_tests"}},
	}
	return d
}

func TestPublishValidationOfChecks(t *testing.T) {
	type issue = workflowdef.Issue
	cases := []struct {
		name   string
		base   func() workflowdef.Definition
		mutate func(*workflowdef.Definition)
		want   []issue
	}{
		{
			name: "required_when only takes what is known before running",
			mutate: func(d *workflowdef.Definition) {
				d.Checks["arch"] = workflowdef.CheckDef{Type: "architecture", Scope: "unit", Required: no(), RequiredWhen: "changed_files_match:*.go"}
				d.Tools["arch"] = workflowdef.ToolDef{Command: "make arch"}
				d.Task = append(d.Task, workflowdef.Step{ID: "arch", Kind: workflowdef.KindTool, Tool: "arch", After: []string{"implement"}, Check: "arch"})
			},
			want: []issue{{Check: "arch", Code: workflowdef.IssueInvalidRequiredWhen}},
		},
		{
			name: "a step names an undeclared check",
			mutate: func(d *workflowdef.Definition) {
				d.Tools["lint"] = workflowdef.ToolDef{Command: "make lint"}
				d.Task = append(d.Task, workflowdef.Step{ID: "lint", Kind: workflowdef.KindTool, Tool: "lint", After: []string{"implement"}, Check: "ghost"})
			},
			want: []issue{{StepID: "lint", Check: "ghost", Code: workflowdef.IssueUnknownCheck}},
		},
		{
			name: "two steps produce the same check",
			mutate: func(d *workflowdef.Definition) {
				d.Task = append(d.Task, workflowdef.Step{ID: "unit_tests_2", Kind: workflowdef.KindTool, Tool: "unit", After: []string{"review"}, Check: "unit-tests"})
			},
			want: []issue{{StepID: "unit_tests_2", Check: "unit-tests", Code: workflowdef.IssueCheckProducedTwice}},
		},
		{
			name: "a declared check nobody produces",
			mutate: func(d *workflowdef.Definition) {
				d.Checks["mutation"] = workflowdef.CheckDef{Type: "mutation", Scope: "unit", Required: no()}
			},
			want: []issue{{Check: "mutation", Code: workflowdef.IssueCheckNotProduced}},
		},
		{
			name: "a unit check produced in the final stage",
			mutate: func(d *workflowdef.Definition) {
				d.Checks["smoke"] = workflowdef.CheckDef{Type: "system", Scope: "unit", Required: no()}
				d.Tools["smoke"] = workflowdef.ToolDef{Command: "make smoke"}
				d.Final = []workflowdef.Step{
					{ID: "smoke", Kind: workflowdef.KindTool, Tool: "smoke", Check: "smoke"},
					{ID: "integrate", Kind: workflowdef.KindIntegrate, After: []string{"smoke"}},
				}
			},
			want: []issue{{StepID: "smoke", Check: "smoke", Code: workflowdef.IssueCheckWrongStage}},
		},
		{
			name: "a tool that commits never produces a check",
			mutate: func(d *workflowdef.Definition) {
				d.Tools["unit"] = workflowdef.ToolDef{Command: "go test ./...", Commit: true}
			},
			want: []issue{{StepID: "unit_tests", Check: "unit-tests", Code: workflowdef.IssueCheckWrongKind}},
		},
		{
			name:   "a review comes from an agent with findings",
			mutate: func(d *workflowdef.Definition) { d.Task[2].Output = "" },
			want:   []issue{{StepID: "review", Check: "review", Code: workflowdef.IssueCheckWrongKind}},
		},
		{
			name: "a tool cannot produce a review",
			mutate: func(d *workflowdef.Definition) {
				d.Task[2] = workflowdef.Step{ID: "review", Kind: workflowdef.KindTool, Tool: "unit", After: []string{"unit_tests"}, Check: "review"}
			},
			want: []issue{{StepID: "review", Check: "review", Code: workflowdef.IssueCheckWrongKind}},
		},
		{
			name:   "an optional producer of a required check",
			mutate: func(d *workflowdef.Definition) { d.Task[1].Optional = true },
			want:   []issue{{StepID: "unit_tests", Check: "unit-tests", Code: workflowdef.IssueCheckSkippable}},
		},
		{
			name:   "an unconditional check produced by a conditional step",
			mutate: func(d *workflowdef.Definition) { d.Task[1].When = "risk:high" },
			want:   []issue{{StepID: "unit_tests", Check: "unit-tests", Code: workflowdef.IssueCheckSkippable}},
		},
		{
			name:   "a producer that only runs after a failure",
			mutate: func(d *workflowdef.Definition) { d.Task[2].When = workflowdef.PredPreviousFailed },
			want:   []issue{{StepID: "review", Check: "review", Code: workflowdef.IssueCheckSkippable}},
		},
		{
			name: "a step condition the check does not imply",
			mutate: func(d *workflowdef.Definition) {
				d.Checks["arch"] = workflowdef.CheckDef{Type: "architecture", Scope: "unit", Required: yes(), RequiredWhen: "risk:high"}
				d.Tools["arch"] = workflowdef.ToolDef{Command: "make arch"}
				d.Task = append(d.Task, workflowdef.Step{ID: "arch", Kind: workflowdef.KindTool, Tool: "arch", After: []string{"implement"}, Check: "arch", When: "complexity:high"})
			},
			want: []issue{{StepID: "arch", Check: "arch", Code: workflowdef.IssueCheckSkippable}},
		},
		{
			name: "the profile demands a review per unit",
			mutate: func(d *workflowdef.Definition) {
				delete(d.Checks, "review")
				d.Task = d.Task[:2]
			},
			want: []issue{{Code: workflowdef.IssuePolicyRequirement}},
		},
		{
			name: "a conditional check does not cover the profile",
			mutate: func(d *workflowdef.Definition) {
				d.Checks["unit-tests"] = workflowdef.CheckDef{Type: "unit", Scope: "unit", Required: no()}
			},
			want: []issue{{Code: workflowdef.IssuePolicyRequirement}},
		},
		{
			name: "the profile demands a final system check",
			base: v3System,
			mutate: func(d *workflowdef.Definition) {
				d.Checks["system"] = workflowdef.CheckDef{Type: "system", Scope: "final", Required: yes(), RequiredWhen: "risk:high"}
			},
			want: []issue{{Code: workflowdef.IssuePolicyRequirement}},
		},
		{
			name:   "integrate runs before a required final check",
			base:   v3System,
			mutate: func(d *workflowdef.Definition) { d.Final[1].After = nil },
			want:   []issue{{StepID: "integrate", Check: "system", Code: workflowdef.IssueIntegrateNotGated}},
		},
		{
			name: "an agent changes the code in the final stage without checks after it",
			mutate: func(d *workflowdef.Definition) {
				d.Final = []workflowdef.Step{
					{ID: "docs", Kind: workflowdef.KindAgent, Prompt: "docs@1"},
					{ID: "integrate", Kind: workflowdef.KindIntegrate, After: []string{"docs"}},
				}
			},
			want: []issue{{StepID: "docs", Code: workflowdef.IssueFinalModifierUnchecked}},
		},
		{
			name: "a final formatter followed by tests but no review",
			mutate: func(d *workflowdef.Definition) {
				d.Checks["final-tests"] = workflowdef.CheckDef{Type: "unit", Scope: "final", Required: yes()}
				d.Tools["fmt"] = workflowdef.ToolDef{Command: "gofmt -w .", Commit: true}
				d.Final = []workflowdef.Step{
					{ID: "fmt", Kind: workflowdef.KindTool, Tool: "fmt"},
					{ID: "final_tests", Kind: workflowdef.KindTool, Tool: "unit", After: []string{"fmt"}, Check: "final-tests"},
					{ID: "integrate", Kind: workflowdef.KindIntegrate, After: []string{"final_tests"}},
				}
			},
			want: []issue{{StepID: "fmt", Code: workflowdef.IssueFinalModifierUnchecked}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := v3Def
			if tc.base != nil {
				base = tc.base
			}
			d := base()
			require.NoError(t, workflowdef.ValidatePublishable(d), "the base is valid")
			tc.mutate(&d)
			assert.Equal(t, tc.want, located(t, workflowdef.ValidatePublishable(d)))
		})
	}
}

func TestPublishValidationAcceptsChecks(t *testing.T) {
	cases := []struct {
		name   string
		base   func() workflowdef.Definition
		mutate func(*workflowdef.Definition)
	}{
		{
			name: "a step conditional on what the check requires",
			mutate: func(d *workflowdef.Definition) {
				d.Checks["arch"] = workflowdef.CheckDef{Type: "architecture", Scope: "unit", Required: yes(), RequiredWhen: "risk:high"}
				d.Tools["arch"] = workflowdef.ToolDef{Command: "make arch"}
				d.Task = append(d.Task, workflowdef.Step{ID: "arch", Kind: workflowdef.KindTool, Tool: "arch", After: []string{"implement"}, Check: "arch", When: "risk:high"})
			},
		},
		{
			name: "an optional step producing an optional check",
			mutate: func(d *workflowdef.Definition) {
				d.Checks["mutation"] = workflowdef.CheckDef{Type: "mutation", Scope: "unit", Required: no()}
				d.Tools["mutate"] = workflowdef.ToolDef{Command: "make mutate"}
				d.Task = append(d.Task, workflowdef.Step{ID: "mutate", Kind: workflowdef.KindTool, Tool: "mutate", After: []string{"unit_tests"}, Check: "mutation", Optional: true})
			},
		},
		{
			name:   "dependencies_done always holds",
			mutate: func(d *workflowdef.Definition) { d.Task[1].When = workflowdef.PredDependenciesDone },
		},
		{
			name: "a formatter per unit, a review with feedback",
			mutate: func(d *workflowdef.Definition) {
				d.Tools["fmt"] = workflowdef.ToolDef{Command: "gofmt -w .", Commit: true}
				d.Task = append(d.Task, workflowdef.Step{ID: "fmt", Kind: workflowdef.KindTool, Tool: "fmt", After: []string{"implement"},
					OnFail: &workflowdef.OnFail{FeedbackTo: "implement", MaxAttempts: 1}})
				d.Task[1].After = []string{"fmt"}
				d.Task[2].OnFindings = &workflowdef.OnFindings{FeedbackTo: "implement", MaxAttempts: 2}
			},
		},
		{
			name: "a final agent followed by tests and review",
			mutate: func(d *workflowdef.Definition) {
				d.Checks["final-tests"] = workflowdef.CheckDef{Type: "unit", Scope: "final", Required: yes()}
				d.Checks["final-review"] = workflowdef.CheckDef{Type: "review", Scope: "final", Required: yes()}
				d.Final = []workflowdef.Step{
					{ID: "docs", Kind: workflowdef.KindAgent, Prompt: "docs@1"},
					{ID: "final_tests", Kind: workflowdef.KindTool, Tool: "unit", After: []string{"docs"}, Check: "final-tests"},
					{ID: "final_review", Kind: workflowdef.KindAgent, Prompt: "adversary@1", Output: "findings", After: []string{"final_tests"}, Check: "final-review"},
					{ID: "integrate", Kind: workflowdef.KindIntegrate, After: []string{"final_review"}},
				}
			},
		},
		{name: "integrate gated by the system check", base: v3System, mutate: func(*workflowdef.Definition) {}},
		{
			name: "a deliberate delivery without tests",
			mutate: func(d *workflowdef.Definition) {
				d.Policy = workflowdef.PolicyUntested
				d.Checks = map[string]workflowdef.CheckDef{}
				d.Task = d.Task[:1]
				d.Final = []workflowdef.Step{
					{ID: "docs", Kind: workflowdef.KindAgent, Prompt: "docs@1"},
					{ID: "integrate", Kind: workflowdef.KindIntegrate, After: []string{"docs"}},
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
			assert.NoError(t, workflowdef.ValidatePublishable(d))
		})
	}
}

func TestOnlyV3ProfilesPublish(t *testing.T) {
	notPublishable := []workflowdef.Issue{{Code: workflowdef.IssueSchemaNotPublishable}}
	for _, name := range []string{"development.v2.json", "seed.v2.json", "development.v1.json"} {
		def := loadFixture(t, name)
		require.NoError(t, workflowdef.Validate(def), "%s keeps validating for the tasks that pinned it", name)
		assert.Equal(t, notPublishable, located(t, workflowdef.ValidatePublishable(def)), name)
	}

	legacy := v3Def()
	legacy.Policy = workflowdef.PolicyLegacy
	require.NoError(t, workflowdef.Validate(legacy), "the built-in flow runs as legacy")
	assert.Equal(t, notPublishable, located(t, workflowdef.ValidatePublishable(legacy)))

	assert.NoError(t, workflowdef.ValidatePublishable(v3Def()))
}
