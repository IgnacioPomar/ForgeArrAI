package planning_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/planning"
	"dor/internal/space"
	"dor/internal/workflows"
	"dor/pkg/contracts"
)

// publishRiskFlow publishes a v3 flow whose mutation check is required only for high risk:
// it cannot run unless the risk of the task is known.
func publishRiskFlow(t *testing.T, svc *workflows.Service) {
	t.Helper()
	def := json.RawMessage(`{"schema_version": 3, "policy": "development",
	  "checks": {"unit-tests": {"type": "unit", "scope": "unit", "required": true},
	             "review": {"type": "review", "scope": "unit", "required": true},
	             "mutation": {"type": "mutation", "scope": "unit", "required": true, "required_when": "risk:high"}},
	  "unit": [{"id": "implement", "kind": "agent", "prompt": "implementer@1", "session": "unit"},
	           {"id": "unit_tests", "kind": "tool", "tool": "unit-tests", "after": ["implement"], "check": "unit-tests",
	            "on_fail": {"feedback_to": "implement", "max_attempts": 3}},
	           {"id": "mutation", "kind": "tool", "tool": "mutation", "after": ["unit_tests"], "check": "mutation", "when": "risk:high"},
	           {"id": "review", "kind": "agent", "prompt": "implementer@1", "output": "findings", "after": ["mutation"], "check": "review",
	            "on_findings": {"feedback_to": "implement", "max_attempts": 1}}],
	  "final": [{"id": "integrate", "kind": "integrate"}],
	  "tools": {"unit-tests": {"command": "go test -json ./...", "evaluator": "go-test-json"},
	            "mutation": {"command": "make mutation"}}}`)
	ctx := context.Background()
	_, err := svc.SaveWorkflowDraft(ctx, seedFlowID, contracts.SaveFlowDraftRequest{Definition: def})
	require.NoError(t, err)
	_, err = svc.PublishWorkflow(ctx, seedFlowID)
	require.NoError(t, err)
}

// approvedStoryWithRisk approves a plan whose planner proposed risk.
func (e *implEnv) approvedStoryWithRisk(spaceID, risk string) contracts.StoryView {
	e.t.Helper()
	story, err := e.svc.CreateStory(e.ctx, contracts.CreateStoryRequest{Body: "Add a Sub function.", SpaceID: spaceID, MaxRounds: 5})
	require.NoError(e.t, err)
	_, err = e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(e.t, err)
	lease, _ := e.claim(contracts.KindPlan)
	out := planOutput("s1", contracts.PlanReady)
	out.Result.ProposedRisk = risk
	e.publish(lease, out)
	require.NoError(e.t, e.svc.Approve(e.ctx, story.ID, 1))
	return story
}

func TestPlanResultValidatesProposedRisk(t *testing.T) {
	ok := contracts.PlanResult{Status: contracts.PlanReady, PlanMarkdown: "# Plan"}
	for _, risk := range []string{"", "low", "medium", "high"} {
		ok.ProposedRisk = risk
		assert.NoError(t, ok.Validate(), risk)
	}
	for _, risk := range []string{"critical", "HIGH", " low"} {
		ok.ProposedRisk = risk
		assert.ErrorIs(t, ok.Validate(), contracts.ErrInvalidPlanResult, risk)
	}
}

// A plan with a proposed risk is stored with it and shown in the plan version.
func TestApprovedPlanKeepsItsProposedRisk(t *testing.T) {
	e := setupImpl(t)
	story := e.approvedStoryWithRisk("", "medium")
	detail, err := e.svc.GetStory(e.ctx, story.ID)
	require.NoError(t, err)
	require.Len(t, detail.Plans, 1)
	assert.Equal(t, "medium", detail.Plans[0].ProposedRisk)
}

// Without a flow that depends on it, the risk is still resolved and fixed:
// the plan's proposal wins, else the closest notebook's default.
func TestExecuteFixesTheResolvedRisk(t *testing.T) {
	e := setupImpl(t)
	spaces := space.New(e.pool, time.Now, nil)
	parent, err := spaces.Create(e.ctx, contracts.CreateSpaceRequest{ParentID: ptrTo(space.PersonalID), Type: "product", Name: "Plataforma"})
	require.NoError(t, err)
	child, err := spaces.Create(e.ctx, contracts.CreateSpaceRequest{ParentID: &parent.ID, Type: "library", Name: "sdk"})
	require.NoError(t, err)
	detail, err := spaces.Update(e.ctx, parent.ID, contracts.UpdateSpaceRequest{DefaultRisk: ptrTo("high")})
	require.NoError(t, err)
	assert.Equal(t, "high", detail.DefaultRisk)

	t.Run("inherited from the notebook", func(t *testing.T) {
		story := e.approvedStoryWithRisk(child.ID, "")
		assert.Equal(t, "high", e.execute(story.ID).Risk)
	})
	t.Run("the plan wins", func(t *testing.T) {
		story := e.approvedStoryWithRisk(child.ID, "low")
		assert.Equal(t, "low", e.execute(story.ID).Risk)
	})
	t.Run("none", func(t *testing.T) {
		story := e.approvedStoryWithRisk("", "")
		assert.Equal(t, "", e.execute(story.ID).Risk)
	})
}

func TestSpaceDefaultRiskIsValidatedAndCleared(t *testing.T) {
	e := setup(t)
	spaces := space.New(e.pool, time.Now, nil)
	sp, err := spaces.Create(e.ctx, contracts.CreateSpaceRequest{ParentID: ptrTo(space.PersonalID), Type: "project", Name: "p"})
	require.NoError(t, err)
	_, err = spaces.Update(e.ctx, sp.ID, contracts.UpdateSpaceRequest{DefaultRisk: ptrTo("extreme")})
	require.ErrorIs(t, err, space.ErrInvalid)
	d, err := spaces.Update(e.ctx, sp.ID, contracts.UpdateSpaceRequest{DefaultRisk: ptrTo("low")})
	require.NoError(t, err)
	assert.Equal(t, "low", d.DefaultRisk)
	d, err = spaces.Update(e.ctx, sp.ID, contracts.UpdateSpaceRequest{DefaultRisk: ptrTo("")})
	require.NoError(t, err)
	assert.Equal(t, "", d.DefaultRisk)
}

// A flow that depends on the risk cannot create a task when none resolves,
// and runs once the plan or the notebook gives one.
func TestExecuteRefusesAFlowThatNeedsAnUnknownRisk(t *testing.T) {
	e := setupImpl(t)
	flowSvc := workflows.New(e.pool, nil, time.Now, nil)
	e.svc.SetFlows(flowSvc)
	publishRiskFlow(t, flowSvc)

	story := e.approvedStoryWithRisk("", "")
	_, err := e.svc.Execute(e.ctx, story.ID, contracts.ExecuteRequest{Model: "claude-haiku-5-5"})
	require.ErrorIs(t, err, planning.ErrInvalid)
	assert.Contains(t, err.Error(), "depends on the risk")
	assert.Equal(t, contracts.StoryApproved, e.get(story.ID).Status, "the idea stays approved")

	withRisk := e.approvedStoryWithRisk("", "high")
	execution := e.execute(withRisk.ID)
	assert.Equal(t, "high", execution.Risk)
}
