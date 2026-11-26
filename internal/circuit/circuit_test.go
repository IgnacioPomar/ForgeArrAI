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

func devExecution(maxCorrections int) contracts.CreateExecutionRequest {
	return contracts.CreateExecutionRequest{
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
	execution, err := c.Create(ctx, devExecution(3))
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionImplementing, execution.Status)
	require.NotEmpty(t, execution.SessionID)

	lease, action := claim(t, q, "r1")
	assert.Equal(t, circuit.StepImplement, action.StepID)
	require.NotNil(t, action.Agent)
	assert.False(t, action.Agent.Resume)
	assert.Equal(t, execution.SessionID, action.Agent.SessionID)
	assert.Equal(t, "forge/"+execution.ID, action.Workspace.Branch)
	complete(t, c, q, lease, delivered("c1", execution.SessionID))

	lease, action = claim(t, q, "r1")
	assert.Equal(t, circuit.StepTests, action.StepID)
	assert.Equal(t, "c1", action.Tool.TargetCommit)
	assert.Equal(t, "c1", lease.InputGitCommit)
	complete(t, c, q, lease, tested(contracts.OutcomeTestsFailed, "c1"))

	got, err := c.Get(ctx, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionCorrecting, got.Status)
	assert.Equal(t, 1, got.Round)

	_, err = q.Claim(ctx, "r2")
	assert.ErrorIs(t, err, work.ErrNoWork, "the correction belongs to the runner holding the session")

	lease, action = claim(t, q, "r1")
	assert.Equal(t, circuit.StepImplement, action.StepID, "the correction resumes the implement step")
	assert.True(t, action.Agent.Resume)
	assert.Equal(t, execution.SessionID, action.Agent.SessionID)
	assert.Equal(t, "c1", action.Agent.TestedCommit)
	assert.Contains(t, action.Agent.Diagnostics, "--- FAIL: TestSum")
	assert.JSONEq(t, `{"summary":"done","commit":"c1"}`, string(action.Agent.PreviousHandoff))
	complete(t, c, q, lease, delivered("c2", execution.SessionID))

	lease, action = claim(t, q, "r1")
	assert.Equal(t, "c2", action.Tool.TargetCommit)
	complete(t, c, q, lease, tested(contracts.OutcomeTestsPassed, "c2"))

	got, err = c.Get(ctx, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionTestsGreen, got.Status)
	assert.Equal(t, "c2", got.GreenCommit)
	require.Len(t, got.Attempts, 4, "history is kept, nothing is overwritten")
	assert.Equal(t, contracts.OutcomeTestsFailed, got.Attempts[1].Outcome)
	assert.Equal(t, "c1", got.Attempts[1].TargetCommit)
	assert.Equal(t, contracts.OutcomeTestsPassed, got.Attempts[3].Outcome)
	assert.Equal(t, "c2", got.Attempts[3].TargetCommit)
}

func TestCorrectionLimitBlocks(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	execution, err := c.Create(ctx, devExecution(0))
	require.NoError(t, err)

	lease, _ := claim(t, q, "r1")
	complete(t, c, q, lease, delivered("c1", execution.SessionID))
	lease, _ = claim(t, q, "r1")
	complete(t, c, q, lease, tested(contracts.OutcomeTestsFailed, "c1"))

	got, err := c.Get(ctx, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionWaitingHuman, got.Status)
	assert.NotEmpty(t, got.BlockedReason)
	require.NotNil(t, got.Pause)
	assert.Equal(t, contracts.PauseLimit, got.Pause.Reason)
	_, err = q.Claim(ctx, "r1")
	assert.ErrorIs(t, err, work.ErrNoWork)
}

func TestExecutionErrorIsNotACorrection(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	execution, err := c.Create(ctx, devExecution(3))
	require.NoError(t, err)
	lease, _ := claim(t, q, "r1")
	complete(t, c, q, lease, delivered("c1", execution.SessionID))
	lease, _ = claim(t, q, "r1")
	out := tested(contracts.OutcomeExecutionError, "c1")
	out.Classification = "timeout"
	complete(t, c, q, lease, out)

	got, err := c.Get(ctx, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionBlockedError, got.Status)
	assert.Equal(t, 0, got.Round)
}

func TestCommandOnlyExecution(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	execution, err := c.Create(ctx, contracts.CreateExecutionRequest{RepoPath: "/repo", TestCommand: []string{"true"}})
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionTesting, execution.Status)

	lease, action := claim(t, q, "r1")
	assert.Equal(t, circuit.StepTests, action.StepID)
	assert.Equal(t, contracts.EvaluatorExitCode, action.Tool.Evaluator)
	complete(t, c, q, lease, tested(contracts.OutcomeTestsPassed, "base"))

	got, err := c.Get(ctx, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionTestsGreen, got.Status)
}

func TestNonRetryableFailureBlocks(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	execution, err := c.Create(ctx, devExecution(3))
	require.NoError(t, err)
	lease, _ := claim(t, q, "r1")
	sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: "r1", Attempt: lease.Attempt, ErrorKind: "agent_delivery_invalid"}
	require.NoError(t, q.Fail(ctx, sub))
	require.NoError(t, c.FailureRecorded(ctx, sub, "no commit"))

	got, err := c.Get(ctx, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionBlockedFailure, got.Status)
	assert.Equal(t, "agent_delivery_invalid", got.Attempts[0].ErrorKind)
	assert.Equal(t, "no commit", got.Attempts[0].Message)
	assert.Contains(t, got.BlockedReason, "agent_delivery_invalid: no commit")
}

func TestCreateValidates(t *testing.T) {
	c, _ := setup(t)
	for _, req := range []contracts.CreateExecutionRequest{
		{},
		{RepoPath: "/repo", TestCommand: []string{"true"}, Evaluator: "magic"},
		{RepoPath: "/repo", TestCommand: []string{"true"}, MaxCorrections: intp(-1)},
	} {
		_, err := c.Create(context.Background(), req)
		assert.ErrorIs(t, err, circuit.ErrInvalid)
	}
}

func TestCreateUsesTheRequestedBranch(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	req := devExecution(3)
	req.Branch = "forge/mejora_de_nombres_de_rama"
	first, err := c.Create(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, "forge/mejora_de_nombres_de_rama", first.Branch)
	_, action := claim(t, q, "r1")
	assert.Equal(t, "forge/mejora_de_nombres_de_rama", action.Workspace.Branch)

	second, err := c.Create(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, "forge/mejora_de_nombres_de_rama_2", second.Branch)
	third, err := c.Create(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, "forge/mejora_de_nombres_de_rama_3", third.Branch)

	req.Branch = "forge/bad name"
	_, err = c.Create(ctx, req)
	assert.ErrorIs(t, err, circuit.ErrInvalid)
}

func TestCreateAvoidsBranchesHeldOutsideTheExecutions(t *testing.T) {
	c, _ := setup(t)
	ctx := context.Background()
	held := map[string]bool{"forge/mejora_de_nombres_de_rama": true, "forge/mejora_de_nombres_de_rama_2": true}
	c.SetBranchTaken(func(name string) bool { return held[name] })
	req := devExecution(3)
	req.Branch = "forge/mejora_de_nombres_de_rama"
	view, err := c.Create(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, "forge/mejora_de_nombres_de_rama_3", view.Branch)

	c.SetBranchTaken(nil)
	again, err := c.Create(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, "forge/mejora_de_nombres_de_rama", again.Branch)
}

func TestWithoutTestsDeliveryIsFinalAndSurvivesRestart(t *testing.T) {
	ctx := context.Background()
	c, q := setup(t)
	store := circuit.NewMemStore()
	require.NoError(t, c.Restore(ctx, store))

	req := contracts.CreateExecutionRequest{RepoPath: "/repo", Spec: "implement Sum", Model: "claude-haiku-5-5", StoryID: "I-1"}
	view, err := c.Create(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, "I-1", view.StoryID)

	// The agent item is only offered to runners that run the model.
	_, err = q.ClaimFor(ctx, "r1", []string{"agent", "implement:claude/claude-opus-5-5"})
	require.ErrorIs(t, err, work.ErrNoWork)
	lease, action := claim(t, q, "r1")
	assert.Equal(t, "claude-haiku-5-5", action.Agent.Model)
	complete(t, c, q, lease, delivered("abc123", "s1"))

	got, err := c.Get(ctx, view.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionDelivered, got.Status)
	assert.Equal(t, "abc123", got.LastCommit)
	assert.Len(t, got.Attempts, 1, "no tests step is queued")

	restarted := circuit.New(q, func() time.Time { return t0 })
	require.NoError(t, restarted.Restore(ctx, store))
	again, err := restarted.Get(ctx, view.ID)
	require.NoError(t, err)
	assert.Equal(t, got.Status, again.Status)
	assert.Equal(t, got.Attempts[0].WorkItemID, again.Attempts[0].WorkItemID)
	assert.Equal(t, "I-1", again.StoryID)
}

func TestTestCommandRequiredWithoutSpec(t *testing.T) {
	c, _ := setup(t)
	_, err := c.Create(context.Background(), contracts.CreateExecutionRequest{RepoPath: "/repo"})
	assert.ErrorIs(t, err, circuit.ErrInvalid)
}

func integrated(mode, commit string) contracts.IntegrateOutput {
	return contracts.IntegrateOutput{Outcome: contracts.OutcomeIntegrated, Mode: mode, Branch: "forge/T", Commit: commit, Commits: 1}
}

func TestIntegrateBeforeTheFinalStatus(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name  string
		tests bool
		final string
	}{
		{"green", true, contracts.ExecutionTestsGreen},
		{"delivered without tests", false, contracts.ExecutionDelivered},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, q := setup(t)
			req := devExecution(1)
			req.RepoPath, req.RepoURL, req.BaseRef, req.Integrate = "", "git@git.example.com:org/repo.git", "main", true
			if !tc.tests {
				req.TestCommand = nil
			}
			execution, err := c.Create(ctx, req)
			require.NoError(t, err)
			lease, _ := claim(t, q, "r1")
			complete(t, c, q, lease, delivered("c1", execution.SessionID))
			if tc.tests {
				lease, _ = claim(t, q, "r1")
				complete(t, c, q, lease, tested(contracts.OutcomeTestsPassed, "c1"))
			}

			got, err := c.Get(ctx, execution.ID)
			require.NoError(t, err)
			assert.Equal(t, contracts.ExecutionIntegrating, got.Status)
			_, err = q.ClaimFor(ctx, "r1", []string{contracts.CapabilityAgent, contracts.CapabilityTool})
			assert.ErrorIs(t, err, work.ErrNoWork, "a runner without the capability does not get it")
			_, err = q.ClaimFor(ctx, "r1", []string{contracts.CapabilityIntegrate})
			assert.ErrorIs(t, err, work.ErrNoWork, "nor does a runner that only integrates without checks")
			_, err = q.Claim(ctx, "r2")
			assert.ErrorIs(t, err, work.ErrNoWork, "only the runner holding the branch integrates")

			lease, action := claimFor(t, q, "r1", checkedIntegration)
			assert.Equal(t, contracts.KindIntegrate, lease.Kind)
			assert.Equal(t, circuit.StepIntegrate, action.StepID)
			assert.Equal(t, &contracts.IntegrateSpec{TargetBranch: "main", Commit: "c1", Phase: contracts.IntegratePrepare}, action.Integrate)
			assert.Equal(t, "git@git.example.com:org/repo.git", action.Workspace.RepoURL)
			// The base did not move: the candidate is the delivery.
			complete(t, c, q, lease, prepared("c1", "base", "p1", "p1"))

			lease, action = claimFor(t, q, "r1", checkedIntegration)
			assert.Equal(t, &contracts.IntegrateSpec{TargetBranch: "main", Commit: "c1", Phase: contracts.IntegrateAdvance, ExpectedBase: "base", Candidate: "c1"},
				action.Integrate, "its evidence holds: nothing runs again before the base advances")
			complete(t, c, q, lease, integrated(contracts.IntegrateModeCommit, "c1"))

			got, err = c.Get(ctx, execution.ID)
			require.NoError(t, err)
			assert.Equal(t, tc.final, got.Status)
			require.NotNil(t, got.Integration)
			assert.Equal(t, contracts.IntegrateModeCommit, got.Integration.Mode)
			assert.Equal(t, "c1", got.Integration.Commit)
			assert.Equal(t, "c1", got.LastCommit)
			require.NotNil(t, got.IntegrationState)
			assert.Equal(t, contracts.IntegrationDone, got.IntegrationState.Phase)
			var steps []string
			for _, ex := range got.Attempts {
				steps = append(steps, ex.StepID)
			}
			want := []string{"implement", "integrate", "integrate"}
			if tc.tests {
				want = []string{"implement", "tests", "integrate", "integrate"}
			}
			assert.Equal(t, want, steps, "prepare and advance")
		})
	}
}

// checkedIntegration are the capabilities of a runner that integrates in
// phases.
var checkedIntegration = []string{contracts.CapabilityIntegrate, contracts.CapabilityIntegrateChecked}

// prepared is the output of a prepare phase: candidate on base, with the
// patch-id of the candidate and of the commit it was prepared from.
func prepared(candidate, base, patchID, commitPatchID string) contracts.IntegrateOutput {
	return contracts.IntegrateOutput{Outcome: contracts.OutcomePrepared, Mode: contracts.IntegrateModeCommit, Branch: "forge/T", Commit: candidate, Commits: 1,
		Candidate: candidate, BaseTip: base, PatchID: patchID, CommitPatchID: commitPatchID}
}

func TestIntegrateFailureBlocksTheExecution(t *testing.T) {
	ctx := context.Background()
	c, q := setup(t)
	req := devExecution(1)
	req.TestCommand, req.Integrate = nil, true
	execution, err := c.Create(ctx, req)
	require.NoError(t, err)
	lease, _ := claim(t, q, "r1")
	complete(t, c, q, lease, delivered("c1", execution.SessionID))

	lease, _ = claim(t, q, "r1")
	sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: "r1", Attempt: lease.Attempt, ErrorKind: "repo_mismatch"}
	require.NoError(t, q.Fail(ctx, sub))
	require.NoError(t, c.FailureRecorded(ctx, sub, "origin differs"))
	got, err := c.Get(ctx, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionBlockedFailure, got.Status)
	assert.Equal(t, "integrate failed: repo_mismatch: origin differs", got.BlockedReason)
}

func TestNoIntegrateWithoutTheFlag(t *testing.T) {
	ctx := context.Background()
	c, q := setup(t)
	req := devExecution(1)
	req.TestCommand = nil
	execution, err := c.Create(ctx, req)
	require.NoError(t, err)
	lease, _ := claim(t, q, "r1")
	complete(t, c, q, lease, delivered("c1", execution.SessionID))
	got, err := c.Get(ctx, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionDelivered, got.Status)
	assert.Nil(t, got.Integration)
	_, err = q.Claim(ctx, "r1")
	assert.ErrorIs(t, err, work.ErrNoWork)
}

// Create records the safeguards pinned in a unit selection that no check of
// the flow satisfies, and only those.
func TestCreateRecordsUnmetSafeguards(t *testing.T) {
	c, _ := setup(t)
	sel := func(checks ...string) *contracts.SelectionSnapshot {
		return &contracts.SelectionSnapshot{TaskSelection: contracts.TaskSelection{
			Model: "haiku", Effort: "low", Status: contracts.SelectionReady, RequiredChecks: checks}}
	}
	req := devExecution(1)
	req.Tasks = []contracts.ExecutionTask{
		{ID: "a", Title: "a", Selection: sel("failure_recovery", "unit")},
		{ID: "b", Title: "b"},
	}
	execution, err := c.Create(context.Background(), req)
	require.NoError(t, err)
	var got []string
	for _, e := range execution.Events {
		if e.Kind == contracts.EventSafeguardUnmet {
			got = append(got, e.Task+":"+e.CheckID)
		}
	}
	assert.Equal(t, []string{"a:failure_recovery"}, got, "the matching safeguard and the unit without selection record nothing")

	req.Tasks = []contracts.ExecutionTask{{ID: "a", Title: "a", Selection: sel("unit")}, {ID: "b", Title: "b"}}
	execution, err = c.Create(context.Background(), req)
	require.NoError(t, err)
	for _, e := range execution.Events {
		assert.NotEqual(t, contracts.EventSafeguardUnmet, e.Kind)
	}
}
