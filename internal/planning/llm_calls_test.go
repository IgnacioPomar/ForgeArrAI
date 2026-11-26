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

func (e *env) callsOf(storyID string) []db.LlmCall {
	e.t.Helper()
	rows, err := db.New(e.pool).ListLLMCallsByStory(e.ctx, &storyID)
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
	story := e.story(5)
	_, err := e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindPlan)
	out := planOutput("s1", contracts.PlanNeedsAnswers, cliQuestion)
	out.Metrics.DurationMS = 1200
	out.Metrics.Usage = json.RawMessage(`{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":100,"cache_creation_input_tokens":7}`)
	out.Metrics.Estimate = &contracts.TokenEstimate{Method: contracts.TokenEstimateMethod, InputTokens: 40, OutputTokens: 12}
	e.publish(lease, out)

	calls := e.callsOf(story.ID)
	require.Len(t, calls, 1)
	c := calls[0]
	run := e.get(story.ID).Runs[0]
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
	assert.Len(t, e.callsOf(story.ID), 1)
}

func TestPlanWithoutUsageHasNoCLITokens(t *testing.T) {
	e := setup(t)
	story := e.story(5)
	e.planRound(story.ID, "", contracts.PlanReady)
	calls := e.callsOf(story.ID)
	require.Len(t, calls, 1)
	assert.Nil(t, calls[0].InputTokens)
	assert.Nil(t, calls[0].EstInputTokens)
	assert.Empty(t, calls[0].EstMethod)
}

func TestReviewRunWritesItsLLMCall(t *testing.T) {
	e := setup(t)
	story := e.story(5)
	e.planRound(story.ID, "", contracts.PlanReady)
	_, err := e.svc.StartReview(e.ctx, story.ID, "", contracts.StartReviewRequest{PlanVersion: 1, Model: "gpt-x"})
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
	for _, c := range e.callsOf(story.ID) {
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
	story := e.story(5)
	_, err := e.svc.StartChat(e.ctx, story.ID, contracts.StartChatRequest{})
	require.NoError(t, err)
	e.turn(story.ID, "More", "s-1", "Sure.", nil)
	calls := e.callsOf(story.ID)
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
	story := e.story(5)
	_, err := e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindPlan)
	cost := 0.8
	metrics, _ := json.Marshal(contracts.FailureMetrics{CostUSD: &cost, DurationMS: 500, Usage: json.RawMessage(`{"input_tokens":4,"output_tokens":1}`), Estimate: &contracts.TokenEstimate{Method: "chars4-v1", InputTokens: 20, OutputTokens: 2}})
	sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt, ErrorKind: "runner_error", Retryable: false, Metrics: metrics}
	require.NoError(t, e.queue.Fail(e.ctx, sub))
	require.NoError(t, e.svc.FailureRecorded(e.ctx, sub, "boom"))

	calls := e.callsOf(story.ID)
	require.Len(t, calls, 1)
	c := calls[0]
	assert.Equal(t, "failed", c.Status)
	assert.Equal(t, "runner_error", c.ErrorKind)
	assert.InDelta(t, 0.8, *c.CostUsd, 1e-9)
	assert.EqualValues(t, 4, *c.InputTokens)
	assert.EqualValues(t, 20, *c.EstInputTokens)

	require.NoError(t, e.svc.FailureRecorded(e.ctx, sub, "boom"))
	assert.Len(t, e.callsOf(story.ID), 1, "a replayed failure does not add a call")
}

func TestCancelledBeforeAnyRunnerWritesNoCall(t *testing.T) {
	e := setup(t)
	story := e.story(5)
	run, err := e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	err = e.svc.CancelRun(e.ctx, run.ID)
	require.NoError(t, err)
	assert.Empty(t, e.callsOf(story.ID))
}

func TestElaborationCallRefsTheChatMessage(t *testing.T) {
	e := setupElab(t)
	story := e.story(5)
	_, err := e.svc.StartChat(e.ctx, story.ID, contracts.StartChatRequest{})
	require.NoError(t, err)
	_, chat := e.turn(story.ID, "More", "s-1", "Sure.", nil)
	calls := e.callsOf(story.ID)
	require.Len(t, calls, 1)
	var refs map[string]any
	require.NoError(t, json.Unmarshal(calls[0].InputRefs, &refs))
	assert.Equal(t, chat.Messages[1].ID, refs["message_id"])
	assert.EqualValues(t, chat.Messages[1].Seq, refs["message_seq"])
	assert.NotEmpty(t, refs["chat_id"])
}

func TestFailedElaborationTurnWritesItsLLMCall(t *testing.T) {
	e := setupElab(t)
	story := e.story(5)
	_, err := e.svc.StartChat(e.ctx, story.ID, contracts.StartChatRequest{})
	require.NoError(t, err)
	_, err = e.svc.PostMessage(e.ctx, story.ID, "", contracts.PostChatMessageRequest{ContentMD: "q"})
	require.NoError(t, err)
	lease, _ := e.claimTurn()
	cost := 0.3
	metrics, _ := json.Marshal(contracts.FailureMetrics{CostUSD: &cost, DurationMS: 90})
	sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt, ErrorKind: "runner_error", Metrics: metrics}
	require.NoError(t, e.queue.Fail(e.ctx, sub))
	require.NoError(t, e.svc.FailureRecorded(e.ctx, sub, "crashed"))

	calls := e.callsOf(story.ID)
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
	story := e.story(5)
	_, err := e.svc.StartChat(e.ctx, story.ID, contracts.StartChatRequest{})
	require.NoError(t, err)
	_, err = e.svc.PostMessage(e.ctx, story.ID, "", contracts.PostChatMessageRequest{ContentMD: "q"})
	require.NoError(t, err)
	lease, _ := e.claimTurn()
	_, err = e.pool.Exec(e.ctx, `DELETE FROM story_chat_messages WHERE run_id = $1`, lease.WorkItemID)
	require.NoError(t, err)
	e.publish(lease, elabOutput("s-1", "Sure.", nil))

	calls := e.callsOf(story.ID)
	require.Len(t, calls, 1)
	assert.Equal(t, "succeeded", calls[0].Status)
	var refs map[string]any
	require.NoError(t, json.Unmarshal(calls[0].InputRefs, &refs))
	assert.NotContains(t, refs, "message_id")
}

func TestInvalidOutputWritesAFailedCallWithItsMetrics(t *testing.T) {
	e := setup(t)
	story := e.story(5)
	_, err := e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindPlan)
	bad := planOutput("s1", contracts.PlanNeedsAnswers) // needs_answers without questions
	bad.Metrics.Estimate = &contracts.TokenEstimate{Method: "chars4-v1", InputTokens: 30, OutputTokens: 6}
	e.publish(lease, bad)

	calls := e.callsOf(story.ID)
	require.Len(t, calls, 1)
	assert.Equal(t, "failed", calls[0].Status)
	assert.Equal(t, "invalid_output", calls[0].ErrorKind)
	assert.InDelta(t, 1.5, *calls[0].CostUsd, 1e-9)
	assert.EqualValues(t, 30, *calls[0].EstInputTokens)
}

func TestFailedReviewWritesItsLLMCall(t *testing.T) {
	e := setup(t)
	story := e.story(5)
	e.planRound(story.ID, "", contracts.PlanReady)
	_, err := e.svc.StartReview(e.ctx, story.ID, "", contracts.StartReviewRequest{PlanVersion: 1, Model: "gpt-x"})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindReview)
	sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt, ErrorKind: "timeout"}
	require.NoError(t, e.queue.Fail(e.ctx, sub))
	require.NoError(t, e.svc.FailureRecorded(e.ctx, sub, "too slow"))

	var failed []db.LlmCall
	for _, c := range e.callsOf(story.ID) {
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

// expireLease makes the lease of a work item expire.
func (e *env) expireLease(workItemID string) {
	e.t.Helper()
	_, err := e.pool.Exec(e.ctx, `UPDATE work_items SET lease_expires_at = now() - interval '1 minute' WHERE id = $1`, workItemID)
	require.NoError(e.t, err)
}

func (e *env) callOfLease(workItemID string, attempt int32) db.LlmCall {
	e.t.Helper()
	var c db.LlmCall
	for _, row := range e.allCalls(workItemID) {
		if row.LeaseAttempt == attempt {
			c = row
		}
	}
	require.Equal(e.t, attempt, c.LeaseAttempt, "a call for attempt %d", attempt)
	return c
}

func (e *env) allCalls(workItemID string) []db.LlmCall {
	e.t.Helper()
	rows, err := e.pool.Query(e.ctx, `SELECT id FROM llm_calls WHERE work_item_id = $1 ORDER BY lease_attempt`, workItemID)
	require.NoError(e.t, err)
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		require.NoError(e.t, rows.Scan(&id))
		ids = append(ids, id)
	}
	var out []db.LlmCall
	for _, id := range ids {
		var c db.LlmCall
		require.NoError(e.t, e.pool.QueryRow(e.ctx, `SELECT status, error_kind, lease_attempt, run_id, agent_session_id, previous_call_id, responds_to_call_id, resumed, fallback, prompt_sent, prompt_ref, source_ref, ended_at, id FROM llm_calls WHERE id = $1`, id).
			Scan(&c.Status, &c.ErrorKind, &c.LeaseAttempt, &c.RunID, &c.AgentSessionID, &c.PreviousCallID, &c.RespondsToCallID, &c.Resumed, &c.Fallback, &c.PromptSent, &c.PromptRef, &c.SourceRef, &c.EndedAt, &c.ID))
		out = append(out, c)
	}
	return out
}

func TestLeaseRegistersARunningCallThatTheResultCloses(t *testing.T) {
	e := setup(t)
	story := e.story(5)
	_, err := e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindPlan)

	calls := e.callsOf(story.ID)
	require.Len(t, calls, 1)
	running := calls[0]
	assert.Equal(t, "running", running.Status)
	assert.Nil(t, running.RunID, "the run of a running call is set when it closes")
	assert.Nil(t, running.EndedAt)
	assert.Equal(t, "plan", running.Phase)
	assert.NotEmpty(t, running.AgentSessionID, "the session the round asks for")
	var src map[string]any
	require.NoError(t, json.Unmarshal(running.SourceRef, &src))
	assert.Equal(t, "idea", src["kind"])
	assert.EqualValues(t, 1, src["version"])

	// A second lease write (the reconciler) keeps the same row.
	e.svc.Leased(e.ctx, lease)
	assert.Len(t, e.callsOf(story.ID), 1)

	out := planOutput("s1", contracts.PlanNeedsAnswers, cliQuestion)
	out.Invocation = &contracts.Invocation{Family: "claude", SessionID: "s1", PromptSent: contracts.PromptSentFull}
	e.publish(lease, out)

	calls = e.callsOf(story.ID)
	require.Len(t, calls, 1, "the same row is closed")
	c := calls[0]
	assert.Equal(t, running.ID, c.ID)
	assert.Equal(t, "succeeded", c.Status)
	assert.Equal(t, e.get(story.ID).Runs[0].ID, derefStr(c.RunID))
	assert.Equal(t, "s1", c.AgentSessionID)
	assert.Equal(t, "full", c.PromptSent)
	assert.False(t, c.Resumed)
	assert.False(t, c.Fallback)
	require.NoError(t, json.Unmarshal(c.SourceRef, &src))
	assert.Equal(t, true, src["sent"])
}

func TestResumedRoundLinksItsPreviousAndAnsweredCalls(t *testing.T) {
	e := setup(t)
	story := e.story(5)
	_, err := e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindPlan)
	first := planOutput("s1", contracts.PlanNeedsAnswers, cliQuestion)
	first.Invocation = &contracts.Invocation{Family: "claude", SessionID: "s1", PromptSent: contracts.PromptSentFull}
	e.publish(lease, first)
	firstCall := e.callsOf(story.ID)[0]
	require.NoError(t, e.svc.SubmitAnswers(e.ctx, story.ID, "", contracts.AnswersRequest{Round: 1, Answers: []contracts.AnswerInput{{QuestionID: "cli-input", Selected: []string{"args"}}}}))

	_, err = e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease2, action := e.claim(contracts.KindPlan)
	require.True(t, action.Plan.Resume)
	second := e.callOfLease(lease2.WorkItemID, 1)
	assert.Equal(t, "running", second.Status)
	assert.Equal(t, "s1", second.AgentSessionID)
	require.NotNil(t, second.PreviousCallID)
	assert.Equal(t, firstCall.ID, *second.PreviousCallID, "it continues the call that spoke in the session")
	require.NotNil(t, second.RespondsToCallID)
	assert.Equal(t, firstCall.ID, *second.RespondsToCallID, "it answers the questions of that plan")
	var src map[string]any
	require.NoError(t, json.Unmarshal(second.SourceRef, &src))
	assert.Equal(t, false, src["sent"], "a resumed session already has the story")

	done := planOutput("s1", contracts.PlanReady)
	done.ModeUsed = contracts.RoundModeResume
	e.publish(lease2, done) // a runner without Invocation: deduced from ModeUsed
	closed := e.callOfLease(lease2.WorkItemID, 1)
	assert.Equal(t, "succeeded", closed.Status)
	assert.True(t, closed.Resumed)
	assert.Equal(t, "delta", closed.PromptSent)
}

func TestFallbackOfTheInvocationIsKept(t *testing.T) {
	e := setup(t)
	story := e.story(5)
	_, err := e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindPlan)
	out := planOutput("s2", contracts.PlanReady)
	out.Fallback = "session not found"
	out.Invocation = &contracts.Invocation{Family: "claude", SessionID: "s2", RequestedResume: true, Fallback: true, FallbackReason: "session not found", PromptSent: contracts.PromptSentFull}
	e.publish(lease, out)
	c := e.callOfLease(lease.WorkItemID, 1)
	assert.True(t, c.Fallback)
	assert.False(t, c.Resumed)
	assert.Equal(t, "s2", c.AgentSessionID)
	assert.Equal(t, "full", c.PromptSent)
}

func TestRetryableFailureClosesItsCallAndTheNextAttemptOpensItsOwn(t *testing.T) {
	e := setup(t)
	story := e.story(5)
	_, err := e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindPlan)
	cost := 0.4
	metrics, _ := json.Marshal(contracts.FailureMetrics{CostUSD: &cost, DurationMS: 300})
	sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt, ErrorKind: "tool_crashed", Retryable: true, Metrics: metrics}
	require.NoError(t, e.queue.Fail(e.ctx, sub))
	require.NoError(t, e.svc.FailureRecorded(e.ctx, sub, "crashed"))

	calls := e.allCalls(lease.WorkItemID)
	require.Len(t, calls, 1)
	assert.Equal(t, "failed", calls[0].Status)
	assert.Equal(t, "tool_crashed", calls[0].ErrorKind)
	require.NotNil(t, calls[0].EndedAt)
	assert.Equal(t, contracts.RunQueued, e.get(story.ID).Runs[0].Status, "the run goes back to the queue")

	require.NoError(t, e.svc.FailureRecorded(e.ctx, sub, "crashed"))
	assert.Len(t, e.allCalls(lease.WorkItemID), 1, "a replay adds nothing")

	lease2, _ := e.claim(contracts.KindPlan)
	require.Equal(t, 2, lease2.Attempt)
	calls = e.allCalls(lease.WorkItemID)
	require.Len(t, calls, 2)
	assert.Equal(t, "failed", calls[0].Status)
	assert.Equal(t, "running", calls[1].Status)
	e.publish(lease2, planOutput("s1", contracts.PlanReady))
	calls = e.allCalls(lease.WorkItemID)
	assert.Equal(t, "succeeded", calls[1].Status)
	assert.Equal(t, "failed", calls[0].Status)
}

func TestExpiredLeaseClosesTheCallOfThePreviousAttempt(t *testing.T) {
	e := setup(t)
	story := e.story(5)
	_, err := e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindPlan)

	e.expireLease(lease.WorkItemID)
	require.NoError(t, e.svc.Reconcile(e.ctx))
	calls := e.allCalls(lease.WorkItemID)
	require.Len(t, calls, 1)
	assert.Equal(t, "failed", calls[0].Status, "the reconciler closes a call whose lease expired")
	assert.Equal(t, "lease_lost", calls[0].ErrorKind)

	lease2, _ := e.claim(contracts.KindPlan)
	require.Equal(t, 2, lease2.Attempt)
	calls = e.allCalls(lease.WorkItemID)
	require.Len(t, calls, 2)
	assert.Equal(t, "failed", calls[0].Status)
	assert.Equal(t, "running", calls[1].Status)
}

func TestReclaimedLeaseClosesTheOrphanCallWithoutReconciling(t *testing.T) {
	e := setup(t)
	story := e.story(5)
	_, err := e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindPlan)
	e.expireLease(lease.WorkItemID)
	lease2, _ := e.claim(contracts.KindPlan)
	require.Equal(t, 2, lease2.Attempt)
	calls := e.allCalls(lease.WorkItemID)
	require.Len(t, calls, 2)
	assert.Equal(t, "failed", calls[0].Status)
	assert.Equal(t, "lease_lost", calls[0].ErrorKind)
	assert.Equal(t, "running", calls[1].Status)
}

func TestCancelledLeasedRunClosesItsCallAsCancelled(t *testing.T) {
	e := setup(t)
	story := e.story(5)
	run, err := e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindPlan)
	require.NoError(t, e.svc.CancelRun(e.ctx, run.ID))
	sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt, ErrorKind: "cancelled"}
	require.NoError(t, e.queue.Fail(e.ctx, sub))
	require.NoError(t, e.svc.FailureRecorded(e.ctx, sub, "cancelled"))
	calls := e.allCalls(lease.WorkItemID)
	require.Len(t, calls, 1)
	assert.Equal(t, "cancelled", calls[0].Status)
	assert.Equal(t, "cancelled", calls[0].ErrorKind)
}

func TestFinalFailureAfterALostLeaseLeavesNoRunningCall(t *testing.T) {
	e := setup(t)
	story := e.story(5)
	_, err := e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindPlan)
	e.expireLease(lease.WorkItemID)
	lease2, _ := e.claim(contracts.KindPlan)
	sub := work.FailureSubmission{WorkItemID: lease2.WorkItemID, RunnerID: lease2.RunnerID, Attempt: lease2.Attempt, ErrorKind: "invalid_input"}
	require.NoError(t, e.queue.Fail(e.ctx, sub))
	require.NoError(t, e.svc.FailureRecorded(e.ctx, sub, "bad"))
	for _, c := range e.allCalls(lease.WorkItemID) {
		assert.Equal(t, "failed", c.Status)
	}
}

func TestElaborationLeaseRegistersARunningCallAndLinksTheTurn(t *testing.T) {
	e := setupElab(t)
	story := e.story(5)
	_, err := e.svc.StartChat(e.ctx, story.ID, contracts.StartChatRequest{})
	require.NoError(t, err)
	e.turn(story.ID, "More", "s-1", "Sure.", nil)
	first := e.callsOf(story.ID)[0]

	_, err = e.svc.PostMessage(e.ctx, story.ID, "", contracts.PostChatMessageRequest{ContentMD: "again"})
	require.NoError(t, err)
	lease, _ := e.claimTurn()
	second := e.callOfLease(lease.WorkItemID, 1)
	assert.Equal(t, "running", second.Status)
	assert.NotEmpty(t, second.PromptRef)
	require.NotNil(t, second.RespondsToCallID)
	assert.Equal(t, first.ID, *second.RespondsToCallID)
	assert.Equal(t, "s-1", second.AgentSessionID)
	require.NotNil(t, second.PreviousCallID)
	assert.Equal(t, first.ID, *second.PreviousCallID)
}

func TestPlanAndReviewCallsCarryTheirPromptRef(t *testing.T) {
	e := setup(t)
	story := e.story(5)
	e.planRound(story.ID, "", contracts.PlanReady)
	_, err := e.svc.StartReview(e.ctx, story.ID, "", contracts.StartReviewRequest{PlanVersion: 1, Model: "gpt-x"})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindReview)
	for _, c := range e.callsOf(story.ID) {
		switch c.Phase {
		case "plan":
			assert.Regexp(t, `^planMode\.md@[0-9a-f]{12}$`, c.PromptRef)
		case "review":
			assert.Equal(t, "running", c.Status)
			assert.Regexp(t, `^reviewMode\.md@[0-9a-f]{12}$`, c.PromptRef, "the running row already has it")
		}
	}
	e.publish(lease, contracts.ReviewOutput{Outcome: contracts.OutcomeReviewed, Model: "gpt-x", ThreadID: "th-1",
		Result: contracts.ReviewResult{Summary: "ok"}, Metrics: contracts.RunMetrics{CostUSD: 0.1}})
	for _, c := range e.callsOf(story.ID) {
		if c.Phase == "review" {
			assert.Regexp(t, `^reviewMode\.md@`, c.PromptRef)
		}
	}
}

func TestReviewRowIsClosedWithItsSessionSourceAndFindings(t *testing.T) {
	e := setup(t)
	story := e.story(5)
	e.planRound(story.ID, "", contracts.PlanReady)
	_, err := e.svc.StartReview(e.ctx, story.ID, "", contracts.StartReviewRequest{PlanVersion: 1, Model: "gpt-x"})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindReview)
	var running db.LlmCall
	for _, c := range e.callsOf(story.ID) {
		if c.Phase == "review" {
			running = c
		}
	}
	assert.Equal(t, "running", running.Status)
	assert.Nil(t, running.FindingsCount)
	var src map[string]any
	require.NoError(t, json.Unmarshal(running.SourceRef, &src))
	assert.Equal(t, "plan", src["kind"])
	assert.EqualValues(t, 1, src["version"])
	assert.Equal(t, true, src["sent"])

	e.publish(lease, contracts.ReviewOutput{
		Outcome: contracts.OutcomeReviewed, Model: "gpt-x", ThreadID: "th-1",
		Invocation: &contracts.Invocation{Family: "codex", SessionID: "th-1", PromptSent: contracts.PromptSentFull},
		Result:     contracts.ReviewResult{Summary: "ok", Findings: []contracts.ReviewFinding{{ID: "F1", Severity: "minor", Title: "t", Detail: "d"}}},
		Metrics:    contracts.RunMetrics{CostUSD: 0.4, NumTurns: 1},
	})
	closed := e.callOfLease(lease.WorkItemID, 1)
	assert.Equal(t, running.ID, closed.ID, "the same row is closed")
	assert.Equal(t, "succeeded", closed.Status)
	assert.Equal(t, "th-1", closed.AgentSessionID)
	assert.Equal(t, "full", closed.PromptSent)
	assert.False(t, closed.Resumed)
	assert.NotEmpty(t, derefStr(closed.RunID))
	var row db.LlmCall
	for _, c := range e.callsOf(story.ID) {
		if c.ID == running.ID {
			row = c
		}
	}
	require.NotNil(t, row.FindingsCount)
	assert.EqualValues(t, 1, *row.FindingsCount)
}

func TestExpiredReviewLeaseIsClosedByTheReconcilerWithoutANewRow(t *testing.T) {
	e := setup(t)
	story := e.story(5)
	e.planRound(story.ID, "", contracts.PlanReady)
	_, err := e.svc.StartReview(e.ctx, story.ID, "", contracts.StartReviewRequest{PlanVersion: 1, Model: "gpt-x"})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindReview)
	e.expireLease(lease.WorkItemID)
	require.NoError(t, e.svc.Reconcile(e.ctx))
	require.NoError(t, e.svc.Reconcile(e.ctx))
	calls := e.allCalls(lease.WorkItemID)
	require.Len(t, calls, 1, "the expired lease is not leased again by the reconciler")
	assert.Equal(t, "failed", calls[0].Status)
	assert.Equal(t, "lease_lost", calls[0].ErrorKind)
}

func TestFallbackToANewSessionDropsThePreviousCallLink(t *testing.T) {
	e := setup(t)
	story := e.story(5)
	_, err := e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindPlan)
	first := planOutput("s1", contracts.PlanNeedsAnswers, cliQuestion)
	first.Invocation = &contracts.Invocation{Family: "claude", SessionID: "s1", PromptSent: contracts.PromptSentFull}
	e.publish(lease, first)
	firstCall := e.callsOf(story.ID)[0]
	require.NoError(t, e.svc.SubmitAnswers(e.ctx, story.ID, "", contracts.AnswersRequest{Round: 1, Answers: []contracts.AnswerInput{{QuestionID: "cli-input", Selected: []string{"args"}}}}))

	_, err = e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease2, _ := e.claim(contracts.KindPlan)
	running := e.callOfLease(lease2.WorkItemID, 1)
	require.NotNil(t, running.PreviousCallID, "while it runs it asks to continue the session")

	out := planOutput("s2", contracts.PlanReady)
	out.Fallback = "session not found"
	out.Invocation = &contracts.Invocation{Family: "claude", SessionID: "s2", RequestedResume: true, Fallback: true, FallbackReason: "session not found", SessionLost: true, PromptSent: contracts.PromptSentFull}
	e.publish(lease2, out)
	c := e.callOfLease(lease2.WorkItemID, 1)
	assert.True(t, c.Fallback)
	assert.False(t, c.Resumed)
	assert.Equal(t, "s2", c.AgentSessionID)
	assert.Nil(t, c.PreviousCallID, "it fell back to a new session: it continues nothing")
	require.NotNil(t, c.RespondsToCallID)
	assert.Equal(t, firstCall.ID, *c.RespondsToCallID, "it still answers the questions of the plan")
}

func TestInvalidOutputKeepsTheInvocationOfItsCall(t *testing.T) {
	e := setup(t)
	story := e.story(5)
	_, err := e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindPlan)
	bad := planOutput("s9", contracts.PlanNeedsAnswers) // needs_answers without questions
	bad.ModeUsed = contracts.RoundModeStateless
	bad.Invocation = &contracts.Invocation{Family: "claude", SessionID: "s9", RequestedResume: true, Fallback: true, FallbackReason: "x", Repaired: true, PromptSent: contracts.PromptSentFull}
	e.publish(lease, bad)

	c := e.callOfLease(lease.WorkItemID, 1)
	assert.Equal(t, "failed", c.Status)
	assert.Equal(t, "invalid_output", c.ErrorKind)
	assert.Equal(t, "s9", c.AgentSessionID, "the session the call ended in")
	assert.True(t, c.Fallback)
	assert.Equal(t, "full", c.PromptSent)
	assert.NotEmpty(t, derefStr(c.RunID))
}
