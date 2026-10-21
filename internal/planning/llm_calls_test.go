package planning_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/planning"
	"dor/internal/store/db"
	"dor/internal/work"
	"dor/pkg/contracts"
)

func (e *env) callsOf(ideaID string) []db.LlmCall {
	e.t.Helper()
	rows, err := db.New(e.pool).ListLLMCallsByIdea(e.ctx, &ideaID)
	require.NoError(e.t, err)
	return rows
}

func TestTokensFromUsage(t *testing.T) {
	claude := json.RawMessage(`{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":100,"cache_creation_input_tokens":7}`)
	assert.Equal(t, [4]int64{10, 5, 100, 7}, planning.TokensOfUsage(claude, nil))
	codex := json.RawMessage(`{"input_tokens":8,"cached_input_tokens":3,"output_tokens":2}`)
	assert.Equal(t, [4]int64{8, 2, 3, -1}, planning.TokensOfUsage(codex, nil))
	mu := json.RawMessage(`{"a":{"inputTokens":1,"outputTokens":2,"cacheReadInputTokens":3},"b":{"inputTokens":10,"outputTokens":20}}`)
	assert.Equal(t, [4]int64{11, 22, 3, -1}, planning.TokensOfUsage(nil, mu), "model_usage is added up when there is no usage")
	assert.Equal(t, [4]int64{-1, -1, -1, -1}, planning.TokensOfUsage(nil, nil))
}

func TestPlanRunWritesItsLLMCall(t *testing.T) {
	e := setup(t)
	idea := e.idea(5)
	_, err := e.svc.StartRound(e.ctx, idea.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindPlan)
	out := planOutput("s1", contracts.PlanNeedsAnswers, cliQuestion)
	out.Metrics.DurationMS = 1200
	out.Metrics.Usage = json.RawMessage(`{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":100,"cache_creation_input_tokens":7}`)
	out.Metrics.Estimate = &contracts.TokenEstimate{Method: contracts.TokenEstimateMethod, InputTokens: 40, OutputTokens: 12}
	e.publish(lease, out)

	calls := e.callsOf(idea.ID)
	require.Len(t, calls, 1)
	c := calls[0]
	run := e.get(idea.ID).Runs[0]
	assert.Equal(t, run.ID, derefStr(c.RunID))
	assert.Equal(t, "plan", c.Phase)
	assert.Equal(t, "planner", c.Role)
	assert.Equal(t, "succeeded", c.Status)
	assert.EqualValues(t, 1, c.LeaseAttempt)
	assert.Equal(t, lease.WorkItemID, c.WorkItemID)
	assert.Nil(t, c.StepAttemptID)
	require.NotNil(t, c.CostUsd)
	assert.InDelta(t, 1.5, *c.CostUsd, 1e-9)
	assert.EqualValues(t, 3, *c.NumTurns)
	assert.EqualValues(t, 1200, *c.DurationMs)
	assert.Equal(t, []string{"claude-opus-5-5", "claude-haiku-5-5"}, c.ModelsUsed)
	assert.EqualValues(t, 10, *c.InputTokens)
	assert.EqualValues(t, 5, *c.OutputTokens)
	assert.EqualValues(t, 100, *c.CacheReadTokens)
	assert.EqualValues(t, 7, *c.CacheCreationTokens)
	assert.EqualValues(t, 40, *c.EstInputTokens)
	assert.EqualValues(t, 12, *c.EstOutputTokens)
	assert.Equal(t, "chars4-v1", c.EstMethod)
	require.NotNil(t, c.PromptSha256)
	assert.NotEmpty(t, *c.PromptSha256)
	var refs map[string]any
	require.NoError(t, json.Unmarshal(c.InputRefs, &refs))
	assert.EqualValues(t, 1, refs["round"])
	assert.NotEmpty(t, refs["schema_sha256"])

	// A replay of the same result does not add a call.
	raw, _ := json.Marshal(out)
	require.NoError(t, e.svc.ResultAccepted(e.ctx, lease.WorkItemID, raw))
	assert.Len(t, e.callsOf(idea.ID), 1)
}

func TestPlanWithoutUsageHasNoCLITokens(t *testing.T) {
	e := setup(t)
	idea := e.idea(5)
	e.planRound(idea.ID, "", contracts.PlanReady)
	calls := e.callsOf(idea.ID)
	require.Len(t, calls, 1)
	assert.Nil(t, calls[0].InputTokens)
	assert.Nil(t, calls[0].EstInputTokens)
	assert.Empty(t, calls[0].EstMethod)
}

func TestReviewRunWritesItsLLMCall(t *testing.T) {
	e := setup(t)
	idea := e.idea(5)
	e.planRound(idea.ID, "", contracts.PlanReady)
	_, err := e.svc.StartReview(e.ctx, idea.ID, "", contracts.StartReviewRequest{PlanVersion: 1, Model: "gpt-x"})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindReview)
	e.publish(lease, contracts.ReviewOutput{
		Outcome: contracts.OutcomeReviewed, Model: "gpt-x",
		Result: contracts.ReviewResult{Summary: "ok", Findings: []contracts.ReviewFinding{
			{ID: "F1", Severity: "minor", Title: "t", Detail: "d"},
			{ID: "F2", Severity: "minor", Title: "t2", Detail: "d"},
		}},
		Metrics: contracts.RunMetrics{CostUSD: 0.4, NumTurns: 1, Estimate: &contracts.TokenEstimate{Method: "chars4-v1", InputTokens: 9, OutputTokens: 3}},
	})
	var review db.LlmCall
	for _, c := range e.callsOf(idea.ID) {
		if c.Phase == "review" {
			review = c
		}
	}
	require.Equal(t, "review", review.Phase)
	assert.Equal(t, "reviewer", review.Role)
	require.NotNil(t, review.FindingsCount)
	assert.EqualValues(t, 2, *review.FindingsCount)
	assert.Contains(t, review.ModelsUsed, "gpt-x")
	assert.EqualValues(t, 9, *review.EstInputTokens)
	var refs map[string]any
	require.NoError(t, json.Unmarshal(review.InputRefs, &refs))
	assert.EqualValues(t, 1, refs["round"], "the round of the review run")
}

func TestElaborationTurnWritesItsLLMCall(t *testing.T) {
	e := setupElab(t)
	idea := e.idea(5)
	_, err := e.svc.StartChat(e.ctx, idea.ID, contracts.StartChatRequest{})
	require.NoError(t, err)
	e.turn(idea.ID, "More", "s-1", "Sure.", nil)
	calls := e.callsOf(idea.ID)
	require.Len(t, calls, 1)
	assert.Equal(t, "elaboration", calls[0].Phase)
	assert.Equal(t, "elaborator", calls[0].Role)
	assert.Equal(t, "succeeded", calls[0].Status)
	assert.InDelta(t, 0.2, *calls[0].CostUsd, 1e-9)
	var refs map[string]any
	require.NoError(t, json.Unmarshal(calls[0].InputRefs, &refs))
	assert.NotEmpty(t, refs["prompt_ref"])
	assert.NotEmpty(t, refs["message_id"])
}

func TestFailedRunWritesItsLLMCall(t *testing.T) {
	e := setup(t)
	idea := e.idea(5)
	_, err := e.svc.StartRound(e.ctx, idea.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindPlan)
	cost := 0.8
	metrics, _ := json.Marshal(contracts.FailureMetrics{CostUSD: &cost, DurationMS: 500, Usage: json.RawMessage(`{"input_tokens":4,"output_tokens":1}`), Estimate: &contracts.TokenEstimate{Method: "chars4-v1", InputTokens: 20, OutputTokens: 2}})
	sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt, ErrorKind: "runner_error", Retryable: false, Metrics: metrics}
	require.NoError(t, e.queue.Fail(e.ctx, sub))
	require.NoError(t, e.svc.FailureRecorded(e.ctx, sub, "boom"))

	calls := e.callsOf(idea.ID)
	require.Len(t, calls, 1)
	c := calls[0]
	assert.Equal(t, "failed", c.Status)
	assert.Equal(t, "runner_error", c.ErrorKind)
	assert.InDelta(t, 0.8, *c.CostUsd, 1e-9)
	assert.EqualValues(t, 4, *c.InputTokens)
	assert.EqualValues(t, 20, *c.EstInputTokens)

	require.NoError(t, e.svc.FailureRecorded(e.ctx, sub, "boom"))
	assert.Len(t, e.callsOf(idea.ID), 1, "a replayed failure does not add a call")
}

func TestCancelledBeforeAnyRunnerWritesNoCall(t *testing.T) {
	e := setup(t)
	idea := e.idea(5)
	run, err := e.svc.StartRound(e.ctx, idea.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	err = e.svc.CancelRun(e.ctx, run.ID)
	require.NoError(t, err)
	assert.Empty(t, e.callsOf(idea.ID))
}

func TestElaborationCallRefsTheChatMessage(t *testing.T) {
	e := setupElab(t)
	idea := e.idea(5)
	_, err := e.svc.StartChat(e.ctx, idea.ID, contracts.StartChatRequest{})
	require.NoError(t, err)
	_, chat := e.turn(idea.ID, "More", "s-1", "Sure.", nil)
	calls := e.callsOf(idea.ID)
	require.Len(t, calls, 1)
	var refs map[string]any
	require.NoError(t, json.Unmarshal(calls[0].InputRefs, &refs))
	assert.Equal(t, chat.Messages[1].ID, refs["message_id"])
	assert.EqualValues(t, chat.Messages[1].Seq, refs["message_seq"])
	assert.NotEmpty(t, refs["chat_id"])
}

func TestFailedElaborationTurnWritesItsLLMCall(t *testing.T) {
	e := setupElab(t)
	idea := e.idea(5)
	_, err := e.svc.StartChat(e.ctx, idea.ID, contracts.StartChatRequest{})
	require.NoError(t, err)
	_, err = e.svc.PostMessage(e.ctx, idea.ID, "", contracts.PostChatMessageRequest{ContentMD: "q"})
	require.NoError(t, err)
	lease, _ := e.claimTurn()
	cost := 0.3
	metrics, _ := json.Marshal(contracts.FailureMetrics{CostUSD: &cost, DurationMS: 90})
	sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt, ErrorKind: "runner_error", Metrics: metrics}
	require.NoError(t, e.queue.Fail(e.ctx, sub))
	require.NoError(t, e.svc.FailureRecorded(e.ctx, sub, "crashed"))

	calls := e.callsOf(idea.ID)
	require.Len(t, calls, 1)
	assert.Equal(t, "elaboration", calls[0].Phase)
	assert.Equal(t, "failed", calls[0].Status)
	assert.Equal(t, "runner_error", calls[0].ErrorKind)
	assert.InDelta(t, 0.3, *calls[0].CostUsd, 1e-9)
	var refs map[string]any
	require.NoError(t, json.Unmarshal(calls[0].InputRefs, &refs))
	assert.NotEmpty(t, refs["message_id"], "the failed turn also references its message")
}

func TestElaborationRunWithoutMessageStillWritesItsCall(t *testing.T) {
	e := setupElab(t)
	idea := e.idea(5)
	_, err := e.svc.StartChat(e.ctx, idea.ID, contracts.StartChatRequest{})
	require.NoError(t, err)
	_, err = e.svc.PostMessage(e.ctx, idea.ID, "", contracts.PostChatMessageRequest{ContentMD: "q"})
	require.NoError(t, err)
	lease, _ := e.claimTurn()
	_, err = e.pool.Exec(e.ctx, `DELETE FROM idea_chat_messages WHERE run_id = $1`, lease.WorkItemID)
	require.NoError(t, err)
	e.publish(lease, elabOutput("s-1", "Sure.", nil))

	calls := e.callsOf(idea.ID)
	require.Len(t, calls, 1)
	assert.Equal(t, "succeeded", calls[0].Status)
	var refs map[string]any
	require.NoError(t, json.Unmarshal(calls[0].InputRefs, &refs))
	assert.NotContains(t, refs, "message_id")
}

func TestInvalidOutputWritesAFailedCallWithItsMetrics(t *testing.T) {
	e := setup(t)
	idea := e.idea(5)
	_, err := e.svc.StartRound(e.ctx, idea.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindPlan)
	bad := planOutput("s1", contracts.PlanNeedsAnswers) // needs_answers without questions
	bad.Metrics.Estimate = &contracts.TokenEstimate{Method: "chars4-v1", InputTokens: 30, OutputTokens: 6}
	e.publish(lease, bad)

	calls := e.callsOf(idea.ID)
	require.Len(t, calls, 1)
	assert.Equal(t, "failed", calls[0].Status)
	assert.Equal(t, "invalid_output", calls[0].ErrorKind)
	assert.InDelta(t, 1.5, *calls[0].CostUsd, 1e-9)
	assert.EqualValues(t, 30, *calls[0].EstInputTokens)
}

func TestFailedReviewWritesItsLLMCall(t *testing.T) {
	e := setup(t)
	idea := e.idea(5)
	e.planRound(idea.ID, "", contracts.PlanReady)
	_, err := e.svc.StartReview(e.ctx, idea.ID, "", contracts.StartReviewRequest{PlanVersion: 1, Model: "gpt-x"})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindReview)
	sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt, ErrorKind: "timeout"}
	require.NoError(t, e.queue.Fail(e.ctx, sub))
	require.NoError(t, e.svc.FailureRecorded(e.ctx, sub, "too slow"))

	var failed []db.LlmCall
	for _, c := range e.callsOf(idea.ID) {
		if c.Phase == "review" {
			failed = append(failed, c)
		}
	}
	require.Len(t, failed, 1)
	assert.Equal(t, "reviewer", failed[0].Role)
	assert.Equal(t, "failed", failed[0].Status)
	assert.Equal(t, "timeout", failed[0].ErrorKind)
	assert.Nil(t, failed[0].CostUsd)
}

func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
