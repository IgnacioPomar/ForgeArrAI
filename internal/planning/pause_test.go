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
	require.NoError(e.t, e.tasks.ResultAccepted(e.ctx, lease.WorkItemID, raw))
	require.NoError(e.t, e.svc.ResultAccepted(e.ctx, lease.WorkItemID, raw))
}

// A task waiting for a person pauses its idea, with the reason, while the run
// stays active; the answer brings the idea back to IMPLEMENTING. Cancelling
// the run of a paused idea stops the task and ends the run as cancelled.
func TestPausedTaskPausesTheIdea(t *testing.T) {
	e := setupImpl(t)
	idea := e.approvedIdea("")
	task := e.execute(idea.ID)

	e.ask(e.claimAgent(), "Which storage?")
	view := e.get(idea.ID)
	assert.Equal(t, contracts.IdeaPaused, view.Status)
	assert.Equal(t, "implement asks 1 question(s)", view.StatusReason)
	assert.Equal(t, contracts.RunRunning, e.run(view.LastRunID).Status)
	_, err := e.svc.Execute(e.ctx, idea.ID, contracts.ExecuteRequest{Model: "claude-haiku-5-5"})
	assert.ErrorIs(t, err, planning.ErrConflict)
	assert.Equal(t, []string{idea.ID}, e.listIDs(contracts.IdeaFilter{Statuses: []string{contracts.IdeaPaused}}))

	_, err = e.tasks.Respond(e.ctx, task.ID, contracts.TaskHumanResponse{Answers: []string{"Postgres"}})
	require.NoError(t, err)
	require.NoError(t, e.svc.TaskChanged(e.ctx, task.ID))
	view = e.get(idea.ID)
	assert.Equal(t, contracts.IdeaImplementing, view.Status)
	assert.Empty(t, view.StatusReason)

	e.ask(e.claimAgent(), "And the port?")
	assert.Equal(t, contracts.IdeaPaused, e.get(idea.ID).Status)
	require.NoError(t, e.svc.CancelRun(e.ctx, view.LastRunID))
	view = e.get(idea.ID)
	assert.Equal(t, contracts.IdeaImplementationFailed, view.Status)
	assert.Equal(t, contracts.RunCancelled, e.run(view.LastRunID).Status)
	got, err := e.tasks.Get(e.ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.TaskBlockedHumanStep, got.Status)
	assert.Contains(t, got.BlockedReason, "the run was cancelled")
}
