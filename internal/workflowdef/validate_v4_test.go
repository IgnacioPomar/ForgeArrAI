package workflowdef_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/workflowdef"
)

// v4Def is v3Def for the idea branch lifecycle: the unit is published into
// the idea branch after its review and the final stage finalizes the idea.
func v4Def() workflowdef.Definition {
	d := v3Def()
	d.SchemaVersion = workflowdef.SchemaVersion
	d.Task = append(d.Task, workflowdef.Step{ID: "publish", Kind: workflowdef.KindPublishTask, After: []string{"review"}})
	d.Final = []workflowdef.Step{{ID: "finalize", Kind: workflowdef.KindFinalizeStory}}
	return d
}

// The v4 seed fixture parses, validates, can be published and declares the
// same checks as v3.
func TestSeedV4Fixture(t *testing.T) {
	def := loadFixture(t, "seed.v4.json")
	require.NoError(t, workflowdef.Validate(def))
	require.NoError(t, workflowdef.ValidatePublishable(def))
	assert.Equal(t, workflowdef.SchemaVersionStoryBranch, def.SchemaVersion)
	assert.Equal(t, workflowdef.PolicyDevelopment, def.PolicyOf())
	assert.True(t, def.HasTests())
	assert.Equal(t, []workflowdef.CheckView{
		{ID: "review", Type: "review", Scope: "unit", Required: true, StepID: "review"},
		{ID: "unit-tests", Type: "unit", Scope: "unit", Required: true, StepID: "unit_tests"},
	}, def.CheckViews())
}

func TestV4Validation(t *testing.T) {
	type issue = workflowdef.Issue
	cases := []struct {
		name   string
		mutate func(*workflowdef.Definition)
		want   []issue
	}{
		{
			name: "integrate does not exist in v4",
			mutate: func(d *workflowdef.Definition) {
				d.Final = []workflowdef.Step{{ID: "integrate", Kind: workflowdef.KindIntegrate}}
			},
			want: []issue{{StepID: "integrate", Code: workflowdef.IssueIntegrateRemoved}},
		},
		{
			name: "integrate next to finalize_idea",
			mutate: func(d *workflowdef.Definition) {
				d.Final = append(d.Final, workflowdef.Step{ID: "integrate", Kind: workflowdef.KindIntegrate, After: []string{"finalize"}})
			},
			want: []issue{
				{StepID: "integrate", Code: workflowdef.IssueIntegrateRemoved},
				{StepID: "integrate", Code: workflowdef.IssueMisplacedStep},
			},
		},
		{
			name: "publish_unit only runs in the unit stage",
			mutate: func(d *workflowdef.Definition) {
				d.Final = append(d.Final, workflowdef.Step{ID: "publish_again", Kind: workflowdef.KindPublishTask})
			},
			want: []issue{
				{StepID: "publish_again", Code: workflowdef.IssueMisplacedStep},
				{StepID: "finalize", Code: workflowdef.IssueTerminalNotLast},
			},
		},
		{
			name: "finalize_idea only runs in the final stage",
			mutate: func(d *workflowdef.Definition) {
				d.Task = append(d.Task, workflowdef.Step{ID: "finalize_unit", Kind: workflowdef.KindFinalizeStory, After: []string{"publish"}})
			},
			want: []issue{
				{StepID: "finalize_unit", Code: workflowdef.IssueMisplacedStep},
				{StepID: "finalize_unit", Code: workflowdef.IssueMisplacedStep},
			},
		},
		{
			name: "one publish_unit per unit",
			mutate: func(d *workflowdef.Definition) {
				d.Task = append(d.Task, workflowdef.Step{ID: "publish_2", Kind: workflowdef.KindPublishTask, After: []string{"review"}})
			},
			want: []issue{{StepID: "publish_2", Code: workflowdef.IssueMisplacedStep}},
		},
		{
			name: "nothing follows publish_unit",
			mutate: func(d *workflowdef.Definition) {
				d.Task = append(d.Task, workflowdef.Step{ID: "late", Kind: workflowdef.KindHuman, After: []string{"publish"}})
			},
			want: []issue{{StepID: "late", Code: workflowdef.IssueMisplacedStep}},
		},
		{
			name:   "publish_unit runs after every step of the unit",
			mutate: func(d *workflowdef.Definition) { d.Task[3].After = []string{"unit_tests"} },
			want:   []issue{{StepID: "publish", Code: workflowdef.IssueTerminalNotLast}},
		},
		{
			name: "finalize_idea runs after every step of the final stage",
			mutate: func(d *workflowdef.Definition) {
				d.Final = append(d.Final, workflowdef.Step{ID: "approve", Kind: workflowdef.KindHuman})
			},
			want: []issue{{StepID: "finalize", Code: workflowdef.IssueTerminalNotLast}},
		},
		{
			name:   "publish_unit always runs",
			mutate: func(d *workflowdef.Definition) { d.Task[3].When = "risk:high"; d.Task[3].Optional = true },
			want: []issue{
				{StepID: "publish", Code: workflowdef.IssueFieldNotForKind},
				{StepID: "publish", Code: workflowdef.IssueFieldNotForKind},
			},
		},
		{
			name: "publish_unit produces no check",
			mutate: func(d *workflowdef.Definition) {
				d.Checks["mutation"] = workflowdef.CheckDef{Type: "mutation", Scope: "unit", Required: no()}
				d.Task[3].Check = "mutation"
			},
			want: []issue{{StepID: "publish", Check: "mutation", Code: workflowdef.IssueCheckWrongKind}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := v4Def()
			require.NoError(t, workflowdef.ValidatePublishable(d), "the base is valid")
			tc.mutate(&d)
			assert.Equal(t, tc.want, located(t, workflowdef.ValidatePublishable(d)))
		})
	}
}

// The closing steps are optional: without them the unit is published and
// the idea finalized after the last step of the stage.
func TestV4WithoutClosingSteps(t *testing.T) {
	d := v4Def()
	d.Task, d.Final = d.Task[:3], nil
	assert.NoError(t, workflowdef.ValidatePublishable(d))
}

// publish_unit and finalize_idea belong to v4; v3 keeps integrate.
func TestV4KindsAreNotV3(t *testing.T) {
	d := v4Def()
	d.SchemaVersion = workflowdef.SchemaVersionChecks
	assert.Equal(t, []workflowdef.Issue{
		{StepID: "publish", Code: workflowdef.IssueUnknownKind},
		{StepID: "finalize", Code: workflowdef.IssueUnknownKind},
	}, located(t, workflowdef.Validate(d)))

	v2 := loadFixture(t, "seed.v2.json")
	v2.Final = []workflowdef.Step{{ID: "finalize", Kind: workflowdef.KindFinalizeStory}}
	assert.Equal(t, []workflowdef.Issue{{StepID: "finalize", Code: workflowdef.IssueUnknownKind}}, located(t, workflowdef.Validate(v2)))

	assert.NoError(t, workflowdef.ValidatePublishable(v3Def()), "v3 with integrate is still published")
}

func TestV4PublishableProfiles(t *testing.T) {
	legacy := v4Def()
	legacy.Policy = workflowdef.PolicyLegacy
	require.NoError(t, workflowdef.Validate(legacy))
	assert.Equal(t, []workflowdef.Issue{{Code: workflowdef.IssueSchemaNotPublishable}}, located(t, workflowdef.ValidatePublishable(legacy)))

	untested := workflowdef.Definition{SchemaVersion: workflowdef.SchemaVersion, Policy: workflowdef.PolicyUntested, Checks: map[string]workflowdef.CheckDef{},
		Task: []workflowdef.Step{{ID: "implement", Kind: workflowdef.KindAgent, Prompt: "implementer@1"}}}
	assert.NoError(t, workflowdef.ValidatePublishable(untested))

	noPolicy := v4Def()
	noPolicy.Policy, noPolicy.Checks = "", nil
	codes := issueCodes(t, workflowdef.Validate(noPolicy))
	assert.Contains(t, codes, workflowdef.IssueMissingPolicy)
	assert.Contains(t, codes, workflowdef.IssueMissingChecks)

	future := v4Def()
	future.SchemaVersion = 6
	assert.Equal(t, []workflowdef.IssueCode{workflowdef.IssueUnsupportedSchema}, issueCodes(t, workflowdef.Validate(future)))
}

// The configuration hash of a check does not depend on the closing steps.
func TestV4ConfigHash(t *testing.T) {
	prompts := map[string]string{"adversary@1": "aaa", "implementer@1": "bbb"}
	d := v4Def()
	assert.NotEmpty(t, workflowdef.ConfigHash(d, "unit-tests", prompts))
	d.Final = nil
	assert.Equal(t, workflowdef.ConfigHash(v4Def(), "unit-tests", prompts), workflowdef.ConfigHash(d, "unit-tests", prompts))
}
