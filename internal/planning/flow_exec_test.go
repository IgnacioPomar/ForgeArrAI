package planning_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/flows"
	"dor/internal/work"
	"dor/pkg/contracts"
)

// With flows enabled, Execute pins the flow of the idea (here the global
// default) in the task: the agent receives the prompt rendered from the
// versioned template, the flow brings its unit tests, and a failure goes
// back to the same session with the resume prompt.
func TestExecutePinsTheFlowOfTheIdea(t *testing.T) {
	e := setupImpl(t)
	e.svc.SetFlows(flows.New(e.pool, nil, time.Now, nil))
	idea := e.approvedIdea("")
	task := e.execute(idea.ID)
	require.NotNil(t, task.Flow)
	assert.Equal(t, "Por defecto", task.Flow.Name)
	assert.Equal(t, 1, task.Flow.Version)
	assert.True(t, task.Flow.HasTests)

	run := e.run(e.get(idea.ID).LastRunID)
	var input struct {
		Flow map[string]any `json:"flow"`
	}
	require.NoError(t, json.Unmarshal(run.Input, &input))
	assert.Equal(t, "Por defecto", input.Flow["name"])

	lease := e.claimAgent()
	var action contracts.RunnerAction
	require.NoError(t, json.Unmarshal(lease.Payload, &action))
	assert.Equal(t, "implementer@1", action.Agent.PromptRef)
	assert.Contains(t, action.Agent.Prompt, "working in a git worktree on branch "+task.Branch)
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
	require.NoError(t, e.tasks.ResultAccepted(e.ctx, lease.WorkItemID, raw))
	require.NoError(t, e.svc.ResultAccepted(e.ctx, lease.WorkItemID, raw))

	lease = e.claimAgent()
	require.NoError(t, json.Unmarshal(lease.Payload, &action))
	assert.True(t, action.Agent.Resume)
	assert.Equal(t, "implementer-fix@1", action.Agent.PromptRef)
	assert.Contains(t, action.Agent.Prompt, "This is correction round 1 of 3.")
	assert.Contains(t, action.Agent.Prompt, "--- FAIL: TestSub")
	assert.Equal(t, contracts.IdeaImplementing, e.get(idea.ID).Status)
}
