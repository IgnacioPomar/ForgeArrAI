package planning_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/planning"
	"dor/internal/work"
	"dor/internal/workflows"
	"dor/pkg/contracts"
)

// seedFlowID is the global default flow seeded by the migrations.
const seedFlowID = "01900000-0000-7000-8000-0000000000f1"

// publishV3Default publishes a schema v3 version of the global default flow,
// whose seeded versions are 1 (v2) and 2 (v3): the review reuses the seeded
// implementer prompt.
func publishV3Default(t *testing.T, svc *workflows.Service) {
	t.Helper()
	def := json.RawMessage(`{"schema_version": 3, "policy": "development",
	  "checks": {"unit-tests": {"type": "unit", "scope": "unit", "required": true},
	             "review": {"type": "review", "scope": "unit", "required": true}},
	  "unit": [{"id": "implement", "kind": "agent", "prompt": "implementer@1", "session": "unit"},
	           {"id": "unit_tests", "kind": "tool", "tool": "unit-tests", "after": ["implement"], "check": "unit-tests",
	            "on_fail": {"feedback_to": "implement", "max_attempts": 3}},
	           {"id": "review", "kind": "agent", "prompt": "implementer@1", "output": "findings", "after": ["unit_tests"], "check": "review",
	            "on_findings": {"feedback_to": "implement", "max_attempts": 1}}],
	  "final": [{"id": "integrate", "kind": "integrate"}],
	  "tools": {"unit-tests": {"command": "go test -json ./...", "evaluator": "go-test-json"}}}`)
	ctx := context.Background()
	_, err := svc.SaveWorkflowDraft(ctx, seedFlowID, contracts.SaveFlowDraftRequest{Definition: def})
	require.NoError(t, err)
	_, err = svc.PublishWorkflow(ctx, seedFlowID)
	require.NoError(t, err)
}

// A flow whose latest published version is v2 no longer runs new tasks:
// executing the idea fails with the error the API answers as 422.
func TestExecuteRefusesAV2Flow(t *testing.T) {
	e := setupImpl(t)
	flowSvc := workflows.New(e.pool, nil, time.Now, nil)
	e.svc.SetFlows(flowSvc)
	const v2ID = "01900000-0000-7000-8000-0000000000f9"
	_, err := e.pool.Exec(e.ctx, `INSERT INTO workflows (id, name) VALUES ($1, 'Antiguo')`, v2ID)
	require.NoError(t, err)
	_, err = e.pool.Exec(e.ctx, `INSERT INTO workflow_versions (workflow_id, version, status, definition_json, published_at)
		VALUES ($1, 1, 'published', $2::jsonb, now())`, v2ID, `{"schema_version":2,
		"unit":[{"id":"implement","kind":"agent","prompt":"implementer@1","session":"unit"}],
		"final":[{"id":"integrate","kind":"integrate"}]}`)
	require.NoError(t, err)
	story := e.approvedStory("")
	require.NoError(t, flowSvc.SetStoryWorkflow(e.ctx, story.ID, &[]string{v2ID}[0]))
	_, err = e.svc.Execute(e.ctx, story.ID, contracts.ExecuteRequest{Model: "claude-haiku-5-5"})
	require.ErrorIs(t, err, planning.ErrFlowNotRunnable)
	assert.Contains(t, err.Error(), "Antiguo@1 is v2; publish a v4 version")
	assert.Equal(t, contracts.StoryApproved, e.get(story.ID).Status)
}

// With flows enabled, Execute pins the flow of the idea (here the global
// default) in the task: the agent receives the prompt rendered from the
// versioned template, the flow brings its unit tests, and a failure goes
// back to the same session with the resume prompt.
func TestExecutePinsTheFlowOfTheStory(t *testing.T) {
	e := setupImpl(t)
	flowSvc := workflows.New(e.pool, nil, time.Now, nil)
	e.svc.SetFlows(flowSvc)
	publishV3Default(t, flowSvc)
	story := e.approvedStory("")
	execution := e.execute(story.ID)
	require.NotNil(t, execution.Flow)
	assert.Equal(t, "Por defecto", execution.Flow.Name)
	assert.Equal(t, 4, execution.Flow.Version, "the seed v4 is version 3, this test publishes the next one")
	assert.True(t, execution.Flow.HasTests)
	assert.Equal(t, "development", execution.Policy)

	run := e.run(e.get(story.ID).LastRunID)
	var input struct {
		Flow map[string]any `json:"flow"`
	}
	require.NoError(t, json.Unmarshal(run.Input, &input))
	assert.Equal(t, "Por defecto", input.Flow["name"])

	lease := e.claimAgent()
	var action contracts.RunnerAction
	require.NoError(t, json.Unmarshal(lease.Payload, &action))
	assert.Equal(t, "implementer@1", action.Agent.PromptRef)
	assert.Contains(t, action.Agent.Prompt, "working in a git worktree on branch "+execution.Branch)
	assert.Contains(t, action.Agent.Prompt, "{{handoff_path}}", "the runner fills the handoff path")
	assert.Contains(t, action.Agent.Prompt, "(command: go test -json ./...)")
	assert.Equal(t, []string{"go", "test", "-json", "./..."}, action.Agent.TestCommand)
	e.deliver(lease, map[string]any{"summary": "hecho", "commit": "abc123def456"})

	lease, err := e.queue.ClaimFor(e.ctx, "runner-1", implementCaps)
	require.NoError(t, err)
	require.Equal(t, "tool", lease.Kind)
	require.NoError(t, json.Unmarshal(lease.Payload, &action))
	assert.Equal(t, "unit_tests", action.StepID)
	assert.Equal(t, contracts.EvaluatorGoTestJSON, action.Tool.Evaluator)
	raw, err := json.Marshal(contracts.ToolOutput{Outcome: contracts.OutcomeTestsFailed, TargetCommit: "abc123def456", Command: action.Tool.Command, ExitCode: 1, Diagnostic: "--- FAIL: TestSub"})
	require.NoError(t, err)
	_, err = e.queue.Complete(e.ctx, work.ResultSubmission{WorkItemID: lease.WorkItemID, RunnerID: "runner-1", Attempt: lease.Attempt, InputGitCommit: lease.InputGitCommit, IdempotencyKey: "t1", Output: raw})
	require.NoError(t, err)
	require.NoError(t, e.executions.ResultAccepted(e.ctx, lease.WorkItemID, raw))
	require.NoError(t, e.svc.ResultAccepted(e.ctx, lease.WorkItemID, raw))

	lease = e.claimAgent()
	require.NoError(t, json.Unmarshal(lease.Payload, &action))
	assert.True(t, action.Agent.Resume)
	assert.Equal(t, "implementer-fix@1", action.Agent.PromptRef)
	assert.Contains(t, action.Agent.Prompt, "This is correction round 1 of 3.")
	assert.Contains(t, action.Agent.Prompt, "--- FAIL: TestSub")
	assert.Equal(t, contracts.StoryImplementing, e.get(story.ID).Status)
}
