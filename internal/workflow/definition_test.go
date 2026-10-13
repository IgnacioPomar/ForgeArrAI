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
		{"schema version", workflow.Definition{SchemaVersion: 3, PhaseType: workflow.PhaseDesign, Steps: []workflow.Step{agent("a")}}, workflow.IssueUnsupportedSchema},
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
