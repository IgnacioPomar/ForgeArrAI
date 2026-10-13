package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/internal/server"
	"dor/internal/work"
	"dor/pkg/contracts"
)

// A redesign is rejected through the task; accepting it (continue or
// restart) needs planning, which opens the new plan round.
func TestRespondTaskRoutesRedesignDecisions(t *testing.T) {
	ctx := context.Background()
	q := work.New(work.NewMemStore(), time.Now, time.Minute)
	tasks := circuit.New(q, time.Now)
	task, err := tasks.Create(ctx, contracts.CreateTaskRequest{RepoPath: "/repo", Spec: "the plan"})
	require.NoError(t, err)
	lease, err := q.Claim(ctx, "r1")
	require.NoError(t, err)
	raw, err := json.Marshal(contracts.AgentOutput{
		Outcome: contracts.OutcomeNeedsHuman, Commit: "c0", SessionID: "s",
		Handoff:    json.RawMessage(`{"summary":"waiting","commit":"c0"}`),
		NeedsHuman: &contracts.NeedsHuman{Redesign: &contracts.RedesignRequest{Reason: "r", Proposal: "p"}},
	})
	require.NoError(t, err)
	_, err = q.Complete(ctx, work.ResultSubmission{WorkItemID: lease.WorkItemID, RunnerID: "r1", Attempt: lease.Attempt, InputGitCommit: lease.InputGitCommit, IdempotencyKey: "k", Output: raw})
	require.NoError(t, err)
	require.NoError(t, tasks.ResultAccepted(ctx, lease.WorkItemID, raw))

	h := server.NewHandler(server.Deps{Tasks: tasks, NewRequestID: func() string { return "req-1" }})
	path := "/api/v1/tasks/" + task.ID + "/respond"
	for _, d := range []string{"continue", " Restart "} {
		rec := do(t, h, http.MethodPost, path, `{"decision":"`+d+`"}`, nil)
		assert.Equal(t, http.StatusNotImplemented, rec.Code, d)
	}
	got, err := tasks.Get(ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.TaskWaitingHuman, got.Status, "nothing changed")

	rec := do(t, h, http.MethodPost, path, `{"decision":"reject"}`, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var view contracts.TaskView
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &view))
	assert.Equal(t, contracts.TaskImplementing, view.Status)
}
