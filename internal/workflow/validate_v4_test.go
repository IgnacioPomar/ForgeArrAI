package workflow_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/workflow"
)

// v4Def is v3Def for the idea branch lifecycle: the unit is published into
// the idea branch after its review and the final stage finalizes the idea.
func v4Def() workflow.Definition {
	d := v3Def()
	d.SchemaVersion = workflow.SchemaVersion
	d.Unit = append(d.Unit, workflow.Step{ID: "publish", Kind: workflow.KindPublishUnit, After: []string{"review"}})
	d.Final = []workflow.Step{{ID: "finalize", Kind: workflow.KindFinalizeIdea}}
	return d
}

// The v4 seed fixture parses, validates, can be published and declares the
// same checks as v3.
func TestSeedV4Fixture(t *testing.T) {
	def := loadFixture(t, "seed.v4.json")
	require.NoError(t, workflow.Validate(def))
	require.NoError(t, workflow.ValidatePublishable(def))
	assert.Equal(t, workflow.SchemaVersion, def.SchemaVersion)
	assert.Equal(t, workflow.PolicyDevelopment, def.PolicyOf())
	assert.True(t, def.HasTests())
	assert.Equal(t, []workflow.CheckView{
		{ID: "review", Type: "review", Scope: "unit", Required: true, StepID: "review"},
		{ID: "unit-tests", Type: "unit", Scope: "unit", Required: true, StepID: "unit_tests"},
	}, def.CheckViews())
}

func TestV4Validation(t *testing.T) {
	type issue = workflow.Issue
	cases := []struct {
		name   string
		mutate func(*workflow.Definition)
		want   []issue
	}{
		{
			name: "integrate does not exist in v4",
			mutate: func(d *workflow.Definition) {
				d.Final = []workflow.Step{{ID: "integrate", Kind: workflow.KindIntegrate}}
			},
			want: []issue{{StepID: "integrate", Code: workflow.IssueIntegrateRemoved}},
		},
		{
			name: "integrate next to finalize_idea",
			mutate: func(d *workflow.Definition) {
				d.Final = append(d.Final, workflow.Step{ID: "integrate", Kind: workflow.KindIntegrate, After: []string{"finalize"}})
			},
			want: []issue{
				{StepID: "integrate", Code: workflow.IssueIntegrateRemoved},
				{StepID: "integrate", Code: workflow.IssueMisplacedStep},
			},
		},
		{
			name: "publish_unit only runs in the unit stage",
			mutate: func(d *workflow.Definition) {
				d.Final = append(d.Final, workflow.Step{ID: "publish_again", Kind: workflow.KindPublishUnit})
			},
			want: []issue{
				{StepID: "publish_again", Code: workflow.IssueMisplacedStep},
				{StepID: "finalize", Code: workflow.IssueTerminalNotLast},
			},
		},
		{
			name: "finalize_idea only runs in the final stage",
			mutate: func(d *workflow.Definition) {
				d.Unit = append(d.Unit, workflow.Step{ID: "finalize_unit", Kind: workflow.KindFinalizeIdea, After: []string{"publish"}})
			},
			want: []issue{
				{StepID: "finalize_unit", Code: workflow.IssueMisplacedStep},
				{StepID: "finalize_unit", Code: workflow.IssueMisplacedStep},
			},
		},
		{
			name: "one publish_unit per unit",
			mutate: func(d *workflow.Definition) {
				d.Unit = append(d.Unit, workflow.Step{ID: "publish_2", Kind: workflow.KindPublishUnit, After: []string{"review"}})
			},
			want: []issue{{StepID: "publish_2", Code: workflow.IssueMisplacedStep}},
		},
		{
			name: "nothing follows publish_unit",
			mutate: func(d *workflow.Definition) {
				d.Unit = append(d.Unit, workflow.Step{ID: "late", Kind: workflow.KindHuman, After: []string{"publish"}})
			},
			want: []issue{{StepID: "late", Code: workflow.IssueMisplacedStep}},
		},
		{
			name:   "publish_unit runs after every step of the unit",
			mutate: func(d *workflow.Definition) { d.Unit[3].After = []string{"unit_tests"} },
			want:   []issue{{StepID: "publish", Code: workflow.IssueTerminalNotLast}},
		},
		{
			name: "finalize_idea runs after every step of the final stage",
			mutate: func(d *workflow.Definition) {
				d.Final = append(d.Final, workflow.Step{ID: "approve", Kind: workflow.KindHuman})
			},
			want: []issue{{StepID: "finalize", Code: workflow.IssueTerminalNotLast}},
		},
		{
			name:   "publish_unit always runs",
			mutate: func(d *workflow.Definition) { d.Unit[3].When = "risk:high"; d.Unit[3].Optional = true },
			want: []issue{
				{StepID: "publish", Code: workflow.IssueFieldNotForKind},
				{StepID: "publish", Code: workflow.IssueFieldNotForKind},
			},
		},
		{
			name: "publish_unit produces no check",
			mutate: func(d *workflow.Definition) {
				d.Checks["mutation"] = workflow.CheckDef{Type: "mutation", Scope: "unit", Required: no()}
				d.Unit[3].Check = "mutation"
			},
			want: []issue{{StepID: "publish", Check: "mutation", Code: workflow.IssueCheckWrongKind}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := v4Def()
			require.NoError(t, workflow.ValidatePublishable(d), "the base is valid")
			tc.mutate(&d)
			assert.Equal(t, tc.want, located(t, workflow.ValidatePublishable(d)))
		})
	}
}

// The closing steps are optional: without them the unit is published and
// the idea finalized after the last step of the stage.
func TestV4WithoutClosingSteps(t *testing.T) {
	d := v4Def()
	d.Unit, d.Final = d.Unit[:3], nil
	assert.NoError(t, workflow.ValidatePublishable(d))
}

// publish_unit and finalize_idea belong to v4; v3 keeps integrate.
func TestV4KindsAreNotV3(t *testing.T) {
	d := v4Def()
	d.SchemaVersion = workflow.SchemaVersionChecks
	assert.Equal(t, []workflow.Issue{
		{StepID: "publish", Code: workflow.IssueUnknownKind},
		{StepID: "finalize", Code: workflow.IssueUnknownKind},
	}, located(t, workflow.Validate(d)))

	v2 := loadFixture(t, "seed.v2.json")
	v2.Final = []workflow.Step{{ID: "finalize", Kind: workflow.KindFinalizeIdea}}
	assert.Equal(t, []workflow.Issue{{StepID: "finalize", Code: workflow.IssueUnknownKind}}, located(t, workflow.Validate(v2)))

	assert.NoError(t, workflow.ValidatePublishable(v3Def()), "v3 with integrate is still published")
}

func TestV4PublishableProfiles(t *testing.T) {
	legacy := v4Def()
	legacy.Policy = workflow.PolicyLegacy
	require.NoError(t, workflow.Validate(legacy))
	assert.Equal(t, []workflow.Issue{{Code: workflow.IssueSchemaNotPublishable}}, located(t, workflow.ValidatePublishable(legacy)))

	untested := workflow.Definition{SchemaVersion: workflow.SchemaVersion, Policy: workflow.PolicyUntested, Checks: map[string]workflow.CheckDef{},
		Unit: []workflow.Step{{ID: "implement", Kind: workflow.KindAgent, Prompt: "implementer@1"}}}
	assert.NoError(t, workflow.ValidatePublishable(untested))

	noPolicy := v4Def()
	noPolicy.Policy, noPolicy.Checks = "", nil
	codes := issueCodes(t, workflow.Validate(noPolicy))
	assert.Contains(t, codes, workflow.IssueMissingPolicy)
	assert.Contains(t, codes, workflow.IssueMissingChecks)

	future := v4Def()
	future.SchemaVersion = 5
	assert.Equal(t, []workflow.IssueCode{workflow.IssueUnsupportedSchema}, issueCodes(t, workflow.Validate(future)))
}

// The configuration hash of a check does not depend on the closing steps.
func TestV4ConfigHash(t *testing.T) {
	prompts := map[string]string{"adversary@1": "aaa", "implementer@1": "bbb"}
	d := v4Def()
	assert.NotEmpty(t, workflow.ConfigHash(d, "unit-tests", prompts))
	d.Final = nil
	assert.Equal(t, workflow.ConfigHash(v4Def(), "unit-tests", prompts), workflow.ConfigHash(d, "unit-tests", prompts))
}
