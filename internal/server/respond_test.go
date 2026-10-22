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
func TestRespondExecutionRoutesRedesignDecisions(t *testing.T) {
	ctx := context.Background()
	q := work.New(work.NewMemStore(), time.Now, time.Minute)
	executions := circuit.New(q, time.Now)
	execution, err := executions.Create(ctx, contracts.CreateExecutionRequest{RepoPath: "/repo", Spec: "the plan"})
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
	require.NoError(t, executions.ResultAccepted(ctx, lease.WorkItemID, raw))

	h := server.NewHandler(server.Deps{Executions: executions, NewRequestID: func() string { return "req-1" }})
	path := "/api/v1/executions/" + execution.ID + "/respond"
	for _, d := range []string{"continue", " Restart "} {
		rec := do(t, h, http.MethodPost, path, `{"decision":"`+d+`"}`, nil)
		assert.Equal(t, http.StatusNotImplemented, rec.Code, d)
	}
	got, err := executions.Get(ctx, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionWaitingHuman, got.Status, "nothing changed")

	rec := do(t, h, http.MethodPost, path, `{"decision":"reject"}`, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var view contracts.ExecutionView
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &view))
	assert.Equal(t, contracts.ExecutionImplementing, view.Status)
}

// The author of a budget extension is the authenticated caller; the declared
// name is only a label.
func TestRespondExecutionAuditsWhoExtendsTheBudget(t *testing.T) {
	ctx := context.Background()
	q := work.New(work.NewMemStore(), time.Now, time.Minute)
	executions := circuit.New(q, time.Now)
	sel := &contracts.SelectionSnapshot{
		TaskSelection: contracts.TaskSelection{Model: "m", Budget: contracts.TaskBudget{MaxCostUSD: 1}, Delegation: contracts.PolicyDelegation{AllowSubagents: true}, Status: contracts.SelectionReady},
		BudgetEnforce: true,
	}
	execution, err := executions.Create(ctx, contracts.CreateExecutionRequest{RepoPath: "/repo", Spec: "the plan", Model: "m",
		Tasks: []contracts.ExecutionTask{{ID: "a", Title: "A", Spec: "a", Model: "m", Selection: sel}}})
	require.NoError(t, err)
	lease, err := q.ClaimFor(ctx, "r1", []string{contracts.ModelCapability(contracts.CapabilityImplement, "m"), contracts.CapabilityBudgetCap})
	require.NoError(t, err)
	metrics, err := json.Marshal(contracts.FailureMetrics{CostUSD: ptrTo(1.0), DurationMS: 10, WIPCommit: "wip"})
	require.NoError(t, err)
	sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: "r1", Attempt: lease.Attempt, ErrorKind: "budget_exhausted", Metrics: metrics}
	require.NoError(t, q.Fail(ctx, sub))
	require.NoError(t, executions.FailureRecorded(ctx, sub, "cap"))

	h := server.NewHandler(server.Deps{Executions: executions, APIToken: "tok", NewRequestID: func() string { return "req-1" }})
	path := "/api/v1/executions/" + execution.ID + "/respond"
	auth := map[string]string{"Authorization": "Bearer tok"}
	rec := do(t, h, http.MethodPost, path, `{"decision":"retry"}`, auth)
	assert.Equal(t, http.StatusBadRequest, rec.Code, "a retry of a budget pause needs an extension")
	rec = do(t, h, http.MethodPost, path, `{"decision":"retry","note":"go","budget":{"extra_usd":2,"author":"ana"}}`, auth)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var view contracts.ExecutionView
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &view))
	require.Len(t, view.BudgetEvents, 5, "three thresholds, the pause and the extension")
	ext := view.BudgetEvents[4]
	assert.Equal(t, contracts.BudgetExtended, ext.Kind)
	assert.Equal(t, server.TokenAuthor+" (declared: ana)", ext.Author)
	assert.Equal(t, 3.0, ext.LimitUSD)
}

func ptrTo[T any](v T) *T { return &v }
