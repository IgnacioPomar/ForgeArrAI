package circuit_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/internal/work"
	"dor/pkg/contracts"
)

var t0 = time.Date(2026, 10, 8, 10, 0, 0, 0, time.UTC)

func setup(t *testing.T) (*circuit.Circuit, *work.Queue) {
	t.Helper()
	q := work.New(work.NewMemStore(), func() time.Time { return t0 }, time.Minute)
	return circuit.New(q, func() time.Time { return t0 }), q
}

func intp(n int) *int { return &n }

func devTask(maxCorrections int) contracts.CreateTaskRequest {
	return contracts.CreateTaskRequest{
		RepoPath:       "/repo",
		Spec:           "implement Sum",
		TestCommand:    []string{"go", "test", "-json", "./..."},
		Evaluator:      contracts.EvaluatorGoTestJSON,
		MaxCorrections: intp(maxCorrections),
	}
}

// claim leases the next action as runnerID and decodes its payload.
func claim(t *testing.T, q *work.Queue, runnerID string) (*work.Lease, contracts.RunnerAction) {
	t.Helper()
	lease, err := q.Claim(context.Background(), runnerID)
	require.NoError(t, err)
	var action contracts.RunnerAction
	require.NoError(t, json.Unmarshal(lease.Payload, &action))
	return lease, action
}

// complete publishes output for lease and applies the transition.
func complete(t *testing.T, c *circuit.Circuit, q *work.Queue, lease *work.Lease, output any) {
	t.Helper()
	raw, err := json.Marshal(output)
	require.NoError(t, err)
	receipt, err := q.Complete(context.Background(), work.ResultSubmission{
		WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt,
		InputGitCommit: lease.InputGitCommit, IdempotencyKey: "k", Output: raw,
	})
	require.NoError(t, err)
	require.False(t, receipt.Replayed)
	require.NoError(t, c.ResultAccepted(context.Background(), lease.WorkItemID, raw))
}

func delivered(commit, session string) contracts.AgentOutput {
	return contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: commit, SessionID: session, Handoff: json.RawMessage(`{"summary":"done","commit":"` + commit + `"}`)}
}

func tested(outcome, commit string) contracts.ToolOutput {
	return contracts.ToolOutput{Outcome: outcome, TargetCommit: commit, Command: []string{"go", "test"}, ExitCode: 1, Diagnostic: "--- FAIL: TestSum"}
}

func TestImplementFailCorrectGreen(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	task, err := c.Create(ctx, devTask(3))
	require.NoError(t, err)
	assert.Equal(t, contracts.TaskImplementing, task.Status)
	require.NotEmpty(t, task.SessionID)

	lease, action := claim(t, q, "r1")
	assert.Equal(t, circuit.StepImplement, action.StepID)
	require.NotNil(t, action.Agent)
	assert.False(t, action.Agent.Resume)
	assert.Equal(t, task.SessionID, action.Agent.SessionID)
	assert.Equal(t, "forge/"+task.ID, action.Workspace.Branch)
	complete(t, c, q, lease, delivered("c1", task.SessionID))

	lease, action = claim(t, q, "r1")
	assert.Equal(t, circuit.StepTests, action.StepID)
	assert.Equal(t, "c1", action.Tool.TargetCommit)
	assert.Equal(t, "c1", lease.InputGitCommit)
	complete(t, c, q, lease, tested(contracts.OutcomeTestsFailed, "c1"))

	got, err := c.Get(ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.TaskCorrecting, got.Status)
	assert.Equal(t, 1, got.Round)

	_, err = q.Claim(ctx, "r2")
	assert.ErrorIs(t, err, work.ErrNoWork, "the correction belongs to the runner holding the session")

	lease, action = claim(t, q, "r1")
	assert.Equal(t, circuit.StepFix, action.StepID)
	assert.True(t, action.Agent.Resume)
	assert.Equal(t, task.SessionID, action.Agent.SessionID)
	assert.Equal(t, "c1", action.Agent.TestedCommit)
	assert.Contains(t, action.Agent.Diagnostics, "--- FAIL: TestSum")
	assert.JSONEq(t, `{"summary":"done","commit":"c1"}`, string(action.Agent.PreviousHandoff))
	complete(t, c, q, lease, delivered("c2", task.SessionID))

	lease, action = claim(t, q, "r1")
	assert.Equal(t, "c2", action.Tool.TargetCommit)
	complete(t, c, q, lease, tested(contracts.OutcomeTestsPassed, "c2"))

	got, err = c.Get(ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.TaskTestsGreen, got.Status)
	assert.Equal(t, "c2", got.GreenCommit)
	require.Len(t, got.Executions, 4, "history is kept, nothing is overwritten")
	assert.Equal(t, contracts.OutcomeTestsFailed, got.Executions[1].Outcome)
	assert.Equal(t, "c1", got.Executions[1].TargetCommit)
	assert.Equal(t, contracts.OutcomeTestsPassed, got.Executions[3].Outcome)
	assert.Equal(t, "c2", got.Executions[3].TargetCommit)
}

func TestCorrectionLimitBlocks(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	task, err := c.Create(ctx, devTask(0))
	require.NoError(t, err)

	lease, _ := claim(t, q, "r1")
	complete(t, c, q, lease, delivered("c1", task.SessionID))
	lease, _ = claim(t, q, "r1")
	complete(t, c, q, lease, tested(contracts.OutcomeTestsFailed, "c1"))

	got, err := c.Get(ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.TaskBlockedCorrectionLimit, got.Status)
	assert.NotEmpty(t, got.BlockedReason)
	_, err = q.Claim(ctx, "r1")
	assert.ErrorIs(t, err, work.ErrNoWork)
}

func TestExecutionErrorIsNotACorrection(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	task, err := c.Create(ctx, devTask(3))
	require.NoError(t, err)
	lease, _ := claim(t, q, "r1")
	complete(t, c, q, lease, delivered("c1", task.SessionID))
	lease, _ = claim(t, q, "r1")
	out := tested(contracts.OutcomeExecutionError, "c1")
	out.Classification = "timeout"
	complete(t, c, q, lease, out)

	got, err := c.Get(ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.TaskBlockedExecutionError, got.Status)
	assert.Equal(t, 0, got.Round)
}

func TestCommandOnlyTask(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	task, err := c.Create(ctx, contracts.CreateTaskRequest{RepoPath: "/repo", TestCommand: []string{"true"}})
	require.NoError(t, err)
	assert.Equal(t, contracts.TaskTesting, task.Status)

	lease, action := claim(t, q, "r1")
	assert.Equal(t, circuit.StepTests, action.StepID)
	assert.Equal(t, contracts.EvaluatorExitCode, action.Tool.Evaluator)
	complete(t, c, q, lease, tested(contracts.OutcomeTestsPassed, "base"))

	got, err := c.Get(ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.TaskTestsGreen, got.Status)
}

func TestNonRetryableFailureBlocks(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	task, err := c.Create(ctx, devTask(3))
	require.NoError(t, err)
	lease, _ := claim(t, q, "r1")
	sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: "r1", Attempt: lease.Attempt, ErrorKind: "agent_delivery_invalid"}
	require.NoError(t, q.Fail(ctx, sub))
	require.NoError(t, c.FailureRecorded(ctx, sub, "no commit"))

	got, err := c.Get(ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.TaskBlockedFailure, got.Status)
	assert.Equal(t, "agent_delivery_invalid", got.Executions[0].ErrorKind)
	assert.Equal(t, "no commit", got.Executions[0].Message)
}

func TestCreateValidates(t *testing.T) {
	c, _ := setup(t)
	for _, req := range []contracts.CreateTaskRequest{
		{TestCommand: []string{"true"}},
		{RepoPath: "/repo"},
		{RepoPath: "/repo", TestCommand: []string{"true"}, Evaluator: "magic"},
		{RepoPath: "/repo", TestCommand: []string{"true"}, MaxCorrections: intp(-1)},
	} {
		_, err := c.Create(context.Background(), req)
		assert.ErrorIs(t, err, circuit.ErrInvalid)
	}
}

func TestWithoutTestsDeliveryIsFinalAndSurvivesRestart(t *testing.T) {
	ctx := context.Background()
	c, q := setup(t)
	store := circuit.NewMemStore()
	require.NoError(t, c.Restore(ctx, store))

	req := contracts.CreateTaskRequest{RepoPath: "/repo", Spec: "implement Sum", Model: "claude-haiku-5-5", IdeaID: "I-1"}
	view, err := c.Create(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, "I-1", view.IdeaID)

	// The agent item is only offered to runners that run the model.
	_, err = q.ClaimFor(ctx, "r1", []string{"agent", "implement:claude/claude-opus-5-5"})
	require.ErrorIs(t, err, work.ErrNoWork)
	lease, action := claim(t, q, "r1")
	assert.Equal(t, "claude-haiku-5-5", action.Agent.Model)
	complete(t, c, q, lease, delivered("abc123", "s1"))

	got, err := c.Get(ctx, view.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.TaskDelivered, got.Status)
	assert.Equal(t, "abc123", got.LastCommit)
	assert.Len(t, got.Executions, 1, "no tests step is queued")

	restarted := circuit.New(q, func() time.Time { return t0 })
	require.NoError(t, restarted.Restore(ctx, store))
	again, err := restarted.Get(ctx, view.ID)
	require.NoError(t, err)
	assert.Equal(t, got.Status, again.Status)
	assert.Equal(t, got.Executions[0].WorkItemID, again.Executions[0].WorkItemID)
	assert.Equal(t, "I-1", again.IdeaID)
}

func TestTestCommandRequiredWithoutSpec(t *testing.T) {
	c, _ := setup(t)
	_, err := c.Create(context.Background(), contracts.CreateTaskRequest{RepoPath: "/repo"})
	assert.ErrorIs(t, err, circuit.ErrInvalid)
}
