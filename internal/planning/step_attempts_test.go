package planning_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/planning"
	"dor/internal/store/db"
	"dor/internal/work"
	"dor/pkg/contracts"
)

func (e *implEnv) attemptsOf(executionID string) []db.StepAttempt {
	e.t.Helper()
	rows, err := db.New(e.pool).ListStepAttemptsOfExecution(e.ctx, executionID)
	require.NoError(e.t, err)
	return rows
}

func lines(page contracts.RunEventsPage) []string {
	out := []string{}
	for _, ev := range page.Events {
		out = append(out, ev.Line)
	}
	return out
}

// Each lease of a step of a task is an attempt with its own identity, taken
// from the execution of the task. Registering it again changes nothing, a
// retried lease of the same work item is a new attempt numbered after the
// previous one, and the attempt is closed with the result.
func TestStepAttemptsAreRegisteredPerLease(t *testing.T) {
	e := setupImpl(t)
	execution := e.execute(e.approvedTasksStory(e.codeNotebook("api", "main")).ID)

	lease := e.claimAgent()
	got := e.attemptsOf(execution.ID)
	require.Len(t, got, 1)
	first := got[0]
	assert.Equal(t, execution.ID, first.ExecutionID)
	assert.Equal(t, "sub", first.TaskID)
	assert.Equal(t, "implement", first.StepID)
	assert.Empty(t, first.OperationID)
	assert.Equal(t, lease.WorkItemID, first.WorkItemID)
	assert.EqualValues(t, 1, first.LeaseAttempt)
	assert.EqualValues(t, 1, first.Number)
	assert.Nil(t, first.EndedAt)
	assert.Equal(t, e.get(execution.StoryID).LastRunID, first.RunID)

	// Idempotent: the claim hook runs again (a recovery) and the lines
	// publisher registers as a fallback; none creates another attempt.
	view, ok, err := e.svc.RegisterStepAttempt(e.ctx, lease.WorkItemID, lease.Attempt)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, first.ID, view.ID)
	e.svc.Leased(e.ctx, lease)
	require.NoError(t, e.svc.AppendEvents(e.ctx, lease.WorkItemID, lease.Attempt, []contracts.RunEvent{{Seq: 1, Time: e.now, Stream: "claude", Line: "first attempt"}}))
	require.Len(t, e.attemptsOf(execution.ID), 1)

	// A work item that is not a step of a task has no attempt.
	_, ok, err = e.svc.RegisterStepAttempt(e.ctx, "not-a-task-item", 1)
	require.NoError(t, err)
	assert.False(t, ok)

	// The runner fails and the queue gives the step again: a second attempt
	// of the same step, with the same sequence numbers in its transcript.
	sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt, ErrorKind: "runner_error", Retryable: true}
	require.NoError(t, e.queue.Fail(e.ctx, sub))
	require.NoError(t, e.executions.FailureRecorded(e.ctx, sub, "boom"))
	require.NoError(t, e.svc.FailureRecorded(e.ctx, sub, "boom"))
	retry := e.claimAgent()
	require.Equal(t, lease.WorkItemID, retry.WorkItemID)
	require.Equal(t, 2, retry.Attempt)
	require.NoError(t, e.svc.AppendEvents(e.ctx, retry.WorkItemID, retry.Attempt, []contracts.RunEvent{
		{Seq: 1, Time: e.now, Stream: "claude", Line: "second attempt"},
		{Seq: 2, Time: e.now, Stream: "claude", Line: "second attempt, line 2"},
	}))
	require.NoError(t, e.svc.AppendEvents(e.ctx, retry.WorkItemID, retry.Attempt, []contracts.RunEvent{{Seq: 2, Time: e.now, Stream: "claude", Line: "repeated"}}), "a repeated line is ignored")
	got = e.attemptsOf(execution.ID)
	require.Len(t, got, 2)
	assert.NotNil(t, got[0].EndedAt, "the failure closed the first attempt")
	assert.Nil(t, got[1].EndedAt)
	assert.EqualValues(t, 2, got[1].LeaseAttempt)
	assert.EqualValues(t, 2, got[1].Number, "numbered among the attempts of the step of the unit")

	// Each transcript holds only its own lines.
	page, err := e.svc.StepAttemptTranscript(e.ctx, execution.ID, got[0].ID, 0, 100)
	require.NoError(t, err)
	assert.Equal(t, []string{"first attempt"}, lines(page))
	assert.Equal(t, got[0].ID, page.Events[0].StepAttemptID)
	assert.True(t, page.Done, "closed and read to the end")
	page, err = e.svc.StepAttemptTranscript(e.ctx, execution.ID, got[1].ID, 0, 100)
	require.NoError(t, err)
	assert.Equal(t, []string{"second attempt", "second attempt, line 2"}, lines(page))
	assert.False(t, page.Done, "the attempt is still open")
	again, err := e.svc.StepAttemptTranscript(e.ctx, execution.ID, got[1].ID, page.Events[0].ID, 100)
	require.NoError(t, err)
	assert.Equal(t, []string{"second attempt, line 2"}, lines(again), "the cursor is the id of the last line received")

	// The attempt of one task is not readable through another.
	_, err = e.svc.StepAttemptTranscript(e.ctx, "T-other", got[0].ID, 0, 100)
	assert.ErrorIs(t, err, planning.ErrNotFound)
	_, err = e.svc.StepAttemptTranscript(e.ctx, execution.ID, 999999, 0, 100)
	assert.ErrorIs(t, err, planning.ErrNotFound)

	// The delivery closes the attempt.
	h, err := json.Marshal(map[string]any{"summary": "ok", "commit": "abc123def456"})
	require.NoError(t, err)
	e.complete(retry, contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: "abc123def456", SessionID: "s", Handoff: h, TaskBase: "0123456789ab",
		StoryBranch: &contracts.StoryBranchCreated{Name: execution.Branch, Target: "main", BaseSHA: "0123456789ab"},
		TaskBranch:  &contracts.TaskBranchCreated{Name: "agent_20261015T080000", BaseSHA: "0123456789ab"}})
	got = e.attemptsOf(execution.ID)
	require.Len(t, got, 2)
	assert.NotNil(t, got[1].EndedAt)
}

// The steps that publish no transcript (the publication of a unit) also have
// their attempt, with the unit of their execution and nothing in their
// transcript; the step of the next unit is numbered from 1 in its own unit.
func TestStepsWithoutTranscriptRegisterTheirAttempt(t *testing.T) {
	e := setupImpl(t)
	execution := e.execute(e.approvedTasksStory(e.codeNotebook("api", "main")).ID)
	const base, first = "0123456789ab", "5ba5bed5ba5b"

	e.deliverFirstTask(execution, "abc123def456", base)
	prepare, spec := e.claimPublish()
	e.svc.Leased(e.ctx, prepare)
	require.Equal(t, contracts.PublishPrepare, spec.Phase)
	e.complete(prepare, contracts.PublishTaskOutput{Outcome: contracts.OutcomePrepared, Candidate: first, CandidateTree: "7ree", StoryTip: base})
	advance, _ := e.claimPublish()
	e.svc.Leased(e.ctx, advance)
	e.complete(advance, contracts.PublishTaskOutput{Outcome: contracts.OutcomePublished, Candidate: first, CandidateTree: "7ree", StoryTip: first})

	var publish []db.StepAttempt
	for _, a := range e.attemptsOf(execution.ID) {
		if a.StepID == "publish" {
			publish = append(publish, a)
		}
	}
	require.NotEmpty(t, publish)
	for _, a := range publish {
		assert.Equal(t, "sub", a.TaskID)
		assert.NotNil(t, a.EndedAt)
		page, err := e.svc.StepAttemptTranscript(e.ctx, execution.ID, a.ID, 0, 100)
		require.NoError(t, err)
		assert.Empty(t, page.Events)
		assert.True(t, page.Done)
	}

	// The second unit's agent step is the first attempt of that step in its unit.
	second := e.claimAgent()
	var next db.StepAttempt
	for _, a := range e.attemptsOf(execution.ID) {
		if a.WorkItemID == second.WorkItemID {
			next = a
		}
	}
	assert.Equal(t, "cli", next.TaskID)
	assert.Equal(t, "implement", next.StepID)
	assert.EqualValues(t, 1, next.Number)
}

// The lines carry the attempt even when the claim hook did not register
// it (the runner publishes them anyway), and the result closes it.
func TestAppendEventsRegistersTheAttemptWhenTheClaimDidNot(t *testing.T) {
	e := setupImpl(t)
	execution := e.execute(e.approvedTasksStory(e.codeNotebook("api", "main")).ID)
	lease, err := e.queue.ClaimFor(e.ctx, "runner-1", implementCaps)
	require.NoError(t, err)
	require.Empty(t, e.attemptsOf(execution.ID))

	require.NoError(t, e.svc.AppendEvents(e.ctx, lease.WorkItemID, lease.Attempt, []contracts.RunEvent{{Seq: 1, Time: e.now, Stream: "claude", Line: "hello"}}))
	got := e.attemptsOf(execution.ID)
	require.Len(t, got, 1)
	assert.Equal(t, "sub", got[0].TaskID)
	page, err := e.svc.StepAttemptTranscript(e.ctx, execution.ID, got[0].ID, 0, 10)
	require.NoError(t, err)
	assert.Equal(t, []string{"hello"}, lines(page))

	h, err := json.Marshal(map[string]any{"summary": "ok", "commit": "abc123def456"})
	require.NoError(t, err)
	e.complete(lease, contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: "abc123def456", SessionID: "s", Handoff: h, TaskBase: "0123456789ab",
		StoryBranch: &contracts.StoryBranchCreated{Name: execution.Branch, Target: "main", BaseSHA: "0123456789ab"},
		TaskBranch:  &contracts.TaskBranchCreated{Name: "agent_20261015T080000", BaseSHA: "0123456789ab"}})
	assert.NotNil(t, e.attemptsOf(execution.ID)[0].EndedAt)
}

// The steps of an integration operation keep the operation in their
// attempt, not in a unit.
func TestIntegrationStepsKeepTheirOperation(t *testing.T) {
	e := setupImpl(t)
	story, execution := e.readyStory()
	op, err := e.svc.PrepareIntegration(e.ctx, story.ID, "key-1")
	require.NoError(t, err)
	lease, spec := e.claimPrepare()
	e.svc.Leased(e.ctx, lease)
	e.complete(lease, contracts.IntegrationPrepareOutput{Outcome: contracts.OutcomePrepared, CandidateRef: spec.CandidateRef, Candidate: candidateSHA,
		CandidateTree: "7ree", StoryTip: "abc123def456", StoryTree: "7ree", TargetTip: "0123456789ab", MergeBase: "0123456789ab", FastForward: true})

	var found *db.StepAttempt
	for _, a := range e.attemptsOf(execution.ID) {
		if a.WorkItemID == lease.WorkItemID {
			found = &a
		}
	}
	require.NotNil(t, found)
	assert.Equal(t, op.ID, found.OperationID)
	assert.Empty(t, found.TaskID)
	assert.NotNil(t, found.EndedAt)
}

// A lease that expires without a failure or result is taken over by the
// next claim; the attempt it leaves behind is closed, so its transcript is
// over and nothing shows it as running.
func TestAnExpiredLeaseClosesItsAttemptWhenTheStepIsClaimedAgain(t *testing.T) {
	e := setupImpl(t)
	execution := e.execute(e.approvedTasksStory(e.codeNotebook("api", "main")).ID)

	lease := e.claimAgent()
	require.NoError(t, e.svc.AppendEvents(e.ctx, lease.WorkItemID, lease.Attempt, []contracts.RunEvent{{Seq: 1, Time: e.now, Stream: "claude", Line: "lost runner"}}))
	_, err := e.pool.Exec(e.ctx, `UPDATE work_items SET lease_expires_at = now() - interval '1 minute' WHERE id = $1`, lease.WorkItemID)
	require.NoError(t, err)

	retry := e.claimAgent()
	require.Equal(t, lease.WorkItemID, retry.WorkItemID)
	require.Equal(t, 2, retry.Attempt)
	got := e.attemptsOf(execution.ID)
	require.Len(t, got, 2)
	require.NotNil(t, got[0].EndedAt, "the first attempt was closed by the second lease")
	assert.Equal(t, got[1].StartedAt, *got[0].EndedAt)
	assert.Nil(t, got[1].EndedAt)

	page, err := e.svc.StepAttemptTranscript(e.ctx, execution.ID, got[0].ID, 0, 100)
	require.NoError(t, err)
	assert.Equal(t, []string{"lost runner"}, lines(page))
	assert.True(t, page.Done)
	page, err = e.svc.StepAttemptTranscript(e.ctx, execution.ID, got[1].ID, 0, 100)
	require.NoError(t, err)
	assert.False(t, page.Done, "the current attempt is still open")
}

// The attempt of a runner that went silent is closed when the platform
// fails the run, so nothing shows it as running.
func TestAnAttemptIsClosedWhenTheRunEndsWithoutAResult(t *testing.T) {
	e := setupImpl(t)
	story := e.approvedStory("")
	execution := e.execute(story.ID)
	lease := e.claimAgent()
	require.NoError(t, e.svc.AppendEvents(e.ctx, lease.WorkItemID, lease.Attempt, []contracts.RunEvent{{Seq: 1, Time: e.now, Stream: "claude", Line: "silent"}}))
	require.Nil(t, e.attemptsOf(execution.ID)[0].EndedAt)

	e.now = lease.ExpiresAt.Add(10 * time.Minute)
	require.NoError(t, e.svc.Reconcile(e.ctx))
	assert.Equal(t, contracts.RunFailed, e.run(e.get(story.ID).LastRunID).Status)
	got := e.attemptsOf(execution.ID)
	require.Len(t, got, 1)
	require.NotNil(t, got[0].EndedAt)
	page, err := e.svc.StepAttemptTranscript(e.ctx, execution.ID, got[0].ID, 0, 100)
	require.NoError(t, err)
	assert.True(t, page.Done)
}

// The run a redesign cancels leaves no attempt open, and an idea cancelled
// afterwards that executed a task is deleted with its attempts and lines.
func TestDeleteStoryRemovesTheAttemptsOfItsExecution(t *testing.T) {
	e := setupImpl(t)
	story, execution := e.redesignedStory()
	before := e.attemptsOf(execution.ID)
	require.NotEmpty(t, before)
	for _, a := range before {
		require.NoError(t, e.svc.AppendEvents(e.ctx, a.WorkItemID, int(a.LeaseAttempt), []contracts.RunEvent{{Seq: 1, Time: e.now, Stream: "claude", Line: "line of " + a.WorkItemID}}))
	}
	count := func(table string) int {
		var n int
		require.NoError(t, e.pool.QueryRow(e.ctx, "SELECT count(*) FROM "+table).Scan(&n))
		return n
	}
	require.Equal(t, len(before), count("step_attempts"))
	require.Equal(t, len(before), count("run_events"))

	_, err := e.svc.AcceptRedesign(e.ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionRestart})
	require.NoError(t, err)
	for _, a := range e.attemptsOf(execution.ID) {
		assert.NotNil(t, a.EndedAt, "the redesign ended the run of %s", a.WorkItemID)
	}
	lease, _ := e.claim(contracts.KindPlan)
	e.publish(lease, planOutput("s1", contracts.PlanReady))
	_, err = e.svc.CancelStory(e.ctx, story.ID)
	require.NoError(t, err)

	// The traces of the attempt (a call and a command) reference its run and
	// attempt: the idea deletion must remove them before those.
	// The plan rounds and the executions of the task already wrote their own
	// calls; the inserts below add the attempt's if it had none.
	attempt := e.attemptsOf(execution.ID)[0]
	has := func(table string) int {
		var n int
		require.NoError(t, e.pool.QueryRow(e.ctx, "SELECT count(*) FROM "+table+" WHERE work_item_id = $1 AND lease_attempt = $2",
			attempt.WorkItemID, attempt.LeaseAttempt).Scan(&n))
		return n
	}
	callsBefore, commandsBefore := count("llm_calls"), count("command_runs")
	hadCall, hadCommand := has("llm_calls"), has("command_runs")
	_, err = e.pool.Exec(e.ctx, `INSERT INTO llm_calls (story_id, execution_id, run_id, step_attempt_id, work_item_id, lease_attempt,
		phase, role, step_id, status, started_at)
		VALUES ($1, $2, $3, $4, $5, $6, 'implementation', 'executor', $7, 'succeeded', $8)
		ON CONFLICT (work_item_id, lease_attempt) DO NOTHING`,
		story.ID, execution.ID, attempt.RunID, attempt.ID, attempt.WorkItemID, attempt.LeaseAttempt, attempt.StepID, e.now)
	require.NoError(t, err)
	_, err = e.pool.Exec(e.ctx, `INSERT INTO command_runs (story_id, execution_id, run_id, step_attempt_id, work_item_id, lease_attempt,
		step_id, command, outcome, started_at, ended_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, 'go test ./...', 'failed', $8, $8)
		ON CONFLICT (work_item_id, lease_attempt) DO NOTHING`,
		story.ID, execution.ID, attempt.RunID, attempt.ID, attempt.WorkItemID, attempt.LeaseAttempt, attempt.StepID, e.now)
	require.NoError(t, err)
	assert.Equal(t, callsBefore+1-hadCall, count("llm_calls"), "the insert adds the call of the attempt unless the server wrote it")
	assert.Equal(t, commandsBefore+1-hadCommand, count("command_runs"), "and its command")
	assert.Equal(t, 1, has("llm_calls"))
	assert.Equal(t, 1, has("command_runs"))

	require.NoError(t, e.svc.DeleteStory(e.ctx, story.ID))
	_, err = e.svc.GetStory(e.ctx, story.ID)
	assert.ErrorIs(t, err, planning.ErrNotFound)
	assert.Zero(t, count("step_attempts"))
	assert.Zero(t, count("run_events"))
	assert.Zero(t, count("llm_calls"))
	assert.Zero(t, count("command_runs"))
}
