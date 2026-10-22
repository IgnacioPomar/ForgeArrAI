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

func asks(commit, session string, questions ...string) contracts.AgentOutput {
	return contracts.AgentOutput{
		Outcome: contracts.OutcomeNeedsHuman, Commit: commit, SessionID: session, TaskBase: "base0",
		Handoff:    json.RawMessage(`{"summary":"waiting","commit":"` + commit + `"}`),
		NeedsHuman: &contracts.NeedsHuman{Questions: questions},
	}
}

func redesigns(commit, session string) contracts.AgentOutput {
	out := asks(commit, session)
	out.NeedsHuman = &contracts.NeedsHuman{Redesign: &contracts.RedesignRequest{Reason: "the plan needs a queue", Proposal: "add a queue unit first"}}
	return out
}

// An agent that asks questions pauses the task and its unit; nothing is
// queued until the person answers. The answers resume the same session on
// the runner that holds it, at the commit where the agent stopped, and the
// flow goes on from there.
func TestQuestionsPauseAndResumeTheSameSession(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	execution, err := c.Create(ctx, flowExecution(testFlow))
	require.NoError(t, err)

	var session string
	step(t, c, q, "implement", func(a contracts.RunnerAction) any {
		session = a.Agent.SessionID
		return asks("base0", session, "Which storage?", "Which port?")
	})
	got, _ := c.Get(ctx, execution.ID)
	assert.Equal(t, contracts.ExecutionWaitingHuman, got.Status)
	assert.Equal(t, "unit 1/2 (Add Sub): implement asks 2 question(s)", got.BlockedReason)
	assert.Equal(t, contracts.TaskWaiting, got.Tasks[0].Status)
	assert.Equal(t, "base0", got.Tasks[0].BaseCommit, "the base of the unit is known for the squash")
	assert.Equal(t, "RUNNING", flowStatus(t, got)["implement"])
	require.NotNil(t, got.Pause)
	assert.Equal(t, contracts.ExecutionPause{
		Reason: contracts.PauseQuestions, Stage: "unit", StepID: "implement", Task: "sub", Message: "implement asks 2 question(s)",
		Questions: []string{"Which storage?", "Which port?"}, Commit: "base0", CreatedAt: t0,
	}, *got.Pause)
	_, err = q.Claim(ctx, "r1")
	assert.ErrorIs(t, err, work.ErrNoWork, "a paused task queues nothing")

	// Invalid responses change nothing.
	for _, bad := range []contracts.ExecutionHumanResponse{
		{Answers: []string{"Postgres"}},
		{Answers: []string{"Postgres", " "}},
		{Decision: contracts.DecisionApprove},
		{Answers: []string{"Postgres", "8080"}, Decision: contracts.DecisionStop},
	} {
		_, err := c.Respond(ctx, execution.ID, bad)
		assert.ErrorIs(t, err, circuit.ErrInvalid, "%+v", bad)
	}
	_, err = c.Respond(ctx, "T-missing", contracts.ExecutionHumanResponse{Decision: contracts.DecisionStop})
	assert.ErrorIs(t, err, circuit.ErrNotFound)

	view, err := c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Answers: []string{"Postgres", "8080"}, Note: "keep it simple"})
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionImplementing, view.Status)
	assert.Nil(t, view.Pause)
	assert.Empty(t, view.BlockedReason)
	require.Len(t, view.PauseHistory, 1)
	assert.Equal(t, []string{"Postgres", "8080"}, view.PauseHistory[0].Response.Answers)
	assert.Equal(t, t0, *view.PauseHistory[0].RespondedAt)
	assert.Equal(t, contracts.TaskImplementing, view.Tasks[0].Status)

	_, err = c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionStop})
	assert.ErrorIs(t, err, circuit.ErrConflict, "the task no longer waits")

	_, err = q.ClaimFor(ctx, "r2", caps("opus", "haiku"))
	assert.ErrorIs(t, err, work.ErrNoWork, "the session lives on r1")
	lease, action := claimFor(t, q, "r1", caps("opus", "haiku"))
	assert.Equal(t, "implement", action.StepID)
	assert.True(t, action.Agent.Resume)
	assert.Equal(t, session, action.Agent.SessionID)
	assert.Equal(t, "base0", action.Agent.TestedCommit)
	assert.Equal(t, "base0", lease.InputGitCommit)
	assert.Equal(t, "The person answered your questions:\n\n1. Which storage?\n   Answer: Postgres\n2. Which port?\n   Answer: 8080\n\nNote from the person: keep it simple\n", action.Agent.HumanReply)
	assert.Empty(t, action.Agent.Prompt, "the runner wraps the reply; the -fix template is for corrections")
	assert.Empty(t, action.Agent.Diagnostics)
	complete(t, c, q, lease, deliveredFiles("c1", session, "a.md"))

	got, _ = c.Get(ctx, execution.ID)
	assert.Equal(t, contracts.ExecutionTesting, got.Status)
	assert.Equal(t, "c1", got.LastCommit)
	ex := got.Attempts[1]
	assert.Equal(t, "human", ex.FeedbackFrom)
	assert.Equal(t, execution.ID+"-u1-implement-r0-2", ex.WorkItemID)
	step(t, c, q, "fmt", func(contracts.RunnerAction) any { return passed("c1") })
}

// A redesign request pauses the task; rejecting it resumes the session with
// the decision.
func TestRedesignRejectedResumesTheSession(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	execution, err := c.Create(ctx, flowExecution(testFlow))
	require.NoError(t, err)
	step(t, c, q, "implement", func(a contracts.RunnerAction) any { return redesigns("base0", a.Agent.SessionID) })
	got, _ := c.Get(ctx, execution.ID)
	require.NotNil(t, got.Pause)
	assert.Equal(t, contracts.PauseRedesign, got.Pause.Reason)
	assert.Equal(t, "add a queue unit first", got.Pause.Redesign.Proposal)
	assert.Contains(t, got.BlockedReason, "implement requests a redesign: the plan needs a queue")

	_, err = c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Answers: []string{"no"}})
	assert.ErrorIs(t, err, circuit.ErrInvalid)
	_, err = c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionApprove})
	assert.ErrorIs(t, err, circuit.ErrInvalid)

	_, err = c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: " Reject ", Note: "a queue is out of scope"})
	require.NoError(t, err)
	_, action := claimFor(t, q, "r1", caps("opus", "haiku"))
	assert.True(t, action.Agent.Resume)
	assert.Equal(t, "The person rejected your redesign request (the plan needs a queue). Go on with the plan as it is written.\nNote from the person: a queue is out of scope\n", action.Agent.HumanReply)
}

// A human step pauses the task: approving it lets the flow go on, stopping
// it ends the task.
func TestHumanGate(t *testing.T) {
	def := untestedFlow(`{"id": "review", "kind": "human", "after": ["implement"]}, {"id": "t", "kind": "tool", "tool": "t", "after": ["review"]}`,
		`"t": {"command": "true"}`)
	for _, tc := range []struct {
		decision, status, task string
	}{
		{contracts.DecisionApprove, contracts.ExecutionTesting, contracts.TaskTesting},
		{contracts.DecisionStop, contracts.ExecutionBlockedHumanStep, contracts.TaskFailed},
	} {
		t.Run(tc.decision, func(t *testing.T) {
			c, q := setup(t)
			ctx := context.Background()
			req := flowExecution(def)
			req.Integrate = false
			execution, err := c.Create(ctx, req)
			require.NoError(t, err)
			step(t, c, q, "implement", func(a contracts.RunnerAction) any { return delivered("c1", a.Agent.SessionID) })
			got, _ := c.Get(ctx, execution.ID)
			require.Equal(t, contracts.ExecutionWaitingHuman, got.Status)
			assert.Equal(t, contracts.PauseGate, got.Pause.Reason)
			assert.Equal(t, "review", got.Pause.StepID)
			_, err = c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionRetry})
			assert.ErrorIs(t, err, circuit.ErrInvalid)

			view, err := c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: tc.decision, Note: "not now"})
			require.NoError(t, err)
			assert.Equal(t, tc.status, view.Status)
			assert.Equal(t, tc.task, view.Tasks[0].Status)
			if tc.decision == contracts.DecisionStop {
				assert.Equal(t, "unit 1/2 (Add Sub): stopped by a person at review (step review waits for a person): not now", view.BlockedReason)
				_, err = q.Claim(ctx, "r1")
				assert.ErrorIs(t, err, work.ErrNoWork)
				return
			}
			assert.Equal(t, "DONE", flowStatus(t, view)["review"])
			step(t, c, q, "t", func(contracts.RunnerAction) any { return passed("c1") })
		})
	}
}

// Out of corrections, the task waits with the correction it did not send: a
// retry sends it to the same session with a new budget; a stop ends the
// task.
func TestCorrectionLimitRetryOrStop(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	execution, err := c.Create(ctx, devExecution(1))
	require.NoError(t, err)
	fail := func(commit string) {
		lease, action := claim(t, q, "r1")
		require.Equal(t, "implement", action.StepID)
		complete(t, c, q, lease, delivered(commit, execution.SessionID))
		lease, _ = claim(t, q, "r1")
		complete(t, c, q, lease, tested(contracts.OutcomeTestsFailed, commit))
	}
	fail("c1")
	fail("c2")
	got, _ := c.Get(ctx, execution.ID)
	require.Equal(t, contracts.ExecutionWaitingHuman, got.Status)
	assert.Equal(t, contracts.PauseLimit, got.Pause.Reason)
	assert.Equal(t, "c2", got.Pause.TestedCommit)
	assert.Equal(t, "implement", got.Pause.FeedbackTo)

	_, err = c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionRetry, Note: "No legacy systems; omit that case and continue."})
	require.NoError(t, err)
	lease, action := claim(t, q, "r1")
	assert.True(t, action.Agent.Resume)
	assert.Equal(t, execution.SessionID, action.Agent.SessionID)
	assert.Equal(t, "c2", action.Agent.TestedCommit)
	assert.Contains(t, action.Agent.Diagnostics, "--- FAIL: TestSum")
	assert.Contains(t, action.Agent.Diagnostics, "Instruction from the person on retry\n\nNo legacy systems; omit that case and continue.")
	assert.Empty(t, action.Agent.HumanReply)
	assert.Equal(t, 2, action.Round)
	complete(t, c, q, lease, delivered("c3", execution.SessionID))
	lease, _ = claim(t, q, "r1")
	complete(t, c, q, lease, tested(contracts.OutcomeTestsFailed, "c3"))

	got, _ = c.Get(ctx, execution.ID)
	require.Equal(t, contracts.ExecutionWaitingHuman, got.Status, "the new budget is one correction too")
	view, err := c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionStop})
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionBlockedCorrectionLimit, view.Status)
	assert.Contains(t, view.BlockedReason, "stopped by a person at tests")
	assert.Len(t, view.PauseHistory, 2)
	_, err = q.Claim(ctx, "r1")
	assert.ErrorIs(t, err, work.ErrNoWork)
}

// A step out of attempts runs again with all of them after a retry.
func TestAttemptLimitRetry(t *testing.T) {
	def := untestedFlow(`{"id": "flaky", "kind": "tool", "tool": "t", "after": ["implement"], "max_attempts": 1}`, `"t": {"command": "true"}`)
	c, q := setup(t)
	ctx := context.Background()
	req := flowExecution(def)
	req.Tasks, req.Integrate = nil, false
	execution, err := c.Create(ctx, req)
	require.NoError(t, err)
	step(t, c, q, "implement", func(a contracts.RunnerAction) any { return delivered("c1", a.Agent.SessionID) })
	step(t, c, q, "flaky", func(contracts.RunnerAction) any { return tested(contracts.OutcomeTestsFailed, "c1") })
	got, _ := c.Get(ctx, execution.ID)
	require.Equal(t, contracts.ExecutionWaitingHuman, got.Status)
	assert.Empty(t, got.Pause.FeedbackTo)

	_, err = c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionRetry})
	require.NoError(t, err)
	step(t, c, q, "flaky", func(contracts.RunnerAction) any { return passed("c1") })
	got, _ = c.Get(ctx, execution.ID)
	assert.Equal(t, contracts.ExecutionDelivered, got.Status)
}

// A pause survives a restart and is answered afterwards; another task goes on
// while one waits.
func TestPauseSurvivesRestartAndOtherExecutionsGoOn(t *testing.T) {
	ctx := context.Background()
	c, q := setup(t)
	store := circuit.NewMemStore()
	require.NoError(t, c.Restore(ctx, store))
	paused, err := c.Create(ctx, devExecution(1))
	require.NoError(t, err)
	lease, action := claim(t, q, "r1")
	complete(t, c, q, lease, asks("base", action.Agent.SessionID, "Which?"))
	other, err := c.Create(ctx, devExecution(1))
	require.NoError(t, err)

	lease, action = claim(t, q, "r1")
	assert.Equal(t, other.ID, action.ExecutionID, "the runner goes on with the other task")
	complete(t, c, q, lease, delivered("o1", other.SessionID))
	lease, _ = claim(t, q, "r1")
	complete(t, c, q, lease, tested(contracts.OutcomeTestsPassed, "o1"))
	got, _ := c.Get(ctx, other.ID)
	assert.Equal(t, contracts.ExecutionTestsGreen, got.Status)

	restarted := circuit.New(q, func() time.Time { return t0 })
	require.NoError(t, restarted.Restore(ctx, store))
	got, _ = restarted.Get(ctx, paused.ID)
	require.Equal(t, contracts.ExecutionWaitingHuman, got.Status)
	assert.Equal(t, []string{"Which?"}, got.Pause.Questions)
	_, err = restarted.Respond(ctx, paused.ID, contracts.ExecutionHumanResponse{Answers: []string{"That one"}})
	require.NoError(t, err)
	lease, action = claim(t, q, "r1")
	assert.Equal(t, paused.ID, action.ExecutionID)
	assert.Contains(t, action.Agent.HumanReply, "Answer: That one")
	complete(t, restarted, q, lease, delivered("p1", paused.SessionID))
	lease, _ = claim(t, q, "r1")
	complete(t, restarted, q, lease, tested(contracts.OutcomeTestsPassed, "p1"))
	got, _ = restarted.Get(ctx, paused.ID)
	assert.Equal(t, contracts.ExecutionTestsGreen, got.Status)
	assert.Len(t, got.PauseHistory, 1)
}
