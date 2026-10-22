package planning_test

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/planning"
	"dor/internal/work"
	"dor/pkg/contracts"
)

// ask publishes an agent that stops to ask a person, and notifies the circuit
// then planning, like the server does.
func (e *implEnv) ask(lease *work.Lease, questions ...string) {
	e.t.Helper()
	raw, err := json.Marshal(contracts.AgentOutput{
		Outcome: contracts.OutcomeNeedsHuman, Commit: "base", SessionID: "sess",
		Handoff: json.RawMessage(`{"summary":"waiting","commit":"base"}`), NeedsHuman: &contracts.NeedsHuman{Questions: questions},
	})
	require.NoError(e.t, err)
	_, err = e.queue.Complete(e.ctx, work.ResultSubmission{
		WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt,
		InputGitCommit: lease.InputGitCommit, IdempotencyKey: fmt.Sprintf("%s:%d", lease.WorkItemID, lease.Attempt), Output: raw,
	})
	require.NoError(e.t, err)
	require.NoError(e.t, e.executions.ResultAccepted(e.ctx, lease.WorkItemID, raw))
	require.NoError(e.t, e.svc.ResultAccepted(e.ctx, lease.WorkItemID, raw))
}

// A task waiting for a person pauses its idea, with the reason, while the run
// stays active; the answer brings the idea back to IMPLEMENTING. Cancelling
// the run of a paused idea stops the task and ends the run as cancelled.
func TestPausedExecutionPausesTheStory(t *testing.T) {
	e := setupImpl(t)
	story := e.approvedStory("")
	execution := e.execute(story.ID)

	e.ask(e.claimAgent(), "Which storage?")
	view := e.get(story.ID)
	assert.Equal(t, contracts.StoryPaused, view.Status)
	assert.Equal(t, "implement asks 1 question(s)", view.StatusReason)
	assert.Equal(t, contracts.RunRunning, e.run(view.LastRunID).Status)
	_, err := e.svc.Execute(e.ctx, story.ID, contracts.ExecuteRequest{Model: "claude-haiku-5-5"})
	assert.ErrorIs(t, err, planning.ErrConflict)
	assert.Equal(t, []string{story.ID}, e.listIDs(contracts.StoryFilter{Statuses: []string{contracts.StoryPaused}}))

	_, err = e.executions.Respond(e.ctx, execution.ID, contracts.ExecutionHumanResponse{Answers: []string{"Postgres"}})
	require.NoError(t, err)
	require.NoError(t, e.svc.ExecutionChanged(e.ctx, execution.ID))
	view = e.get(story.ID)
	assert.Equal(t, contracts.StoryImplementing, view.Status)
	assert.Empty(t, view.StatusReason)

	e.ask(e.claimAgent(), "And the port?")
	assert.Equal(t, contracts.StoryPaused, e.get(story.ID).Status)
	require.NoError(t, e.svc.CancelRun(e.ctx, view.LastRunID))
	view = e.get(story.ID)
	assert.Equal(t, contracts.StoryImplementationFailed, view.Status)
	assert.Equal(t, contracts.RunCancelled, e.run(view.LastRunID).Status)
	got, err := e.executions.Get(e.ctx, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionBlockedHumanStep, got.Status)
	assert.Contains(t, got.BlockedReason, "the run was cancelled")
}
