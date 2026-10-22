package planning_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/planning"
	"dor/internal/store/db"
	"dor/pkg/contracts"
)

func traceCallOf(t *testing.T, v contracts.StoryTraceView, id int64) contracts.TraceCall {
	t.Helper()
	for _, c := range v.Calls {
		if c.ID == id {
			return c
		}
	}
	require.Failf(t, "call not in the trace", "id %d", id)
	return contracts.TraceCall{}
}

// The questions of the last plan round are pending on the call of that plan;
// once answered, that call is read-only and the next one carries the round's
// answers and its result.
func TestTracePendingQuestionsFollowThePlanRounds(t *testing.T) {
	e := setup(t)
	story := e.story(5)
	e.planRound(story.ID, "", contracts.PlanNeedsAnswers, cliQuestion)
	first := e.callsOf(story.ID)[0]

	v, err := e.svc.StoryTrace(e.ctx, story.ID, contracts.TraceFilter{})
	require.NoError(t, err)
	c := traceCallOf(t, v, first.ID)
	assert.Equal(t, contracts.TraceKindCall, c.Kind)
	require.NotNil(t, c.Pending)
	assert.Equal(t, contracts.PendingQuestions, c.Pending.Kind)
	assert.Equal(t, 1, c.Pending.Count)
	assert.False(t, c.ReadOnly)
	require.NotNil(t, c.Result)
	assert.Equal(t, "plan", c.Result.Kind)
	require.NotNil(t, c.Source)
	assert.Equal(t, "idea", c.Source.Kind)
	assert.Equal(t, contracts.TracePendingSummary{Count: 1, OldestCallID: first.ID}, v.PendingSummary)

	v, err = e.svc.StoryTrace(e.ctx, story.ID, contracts.TraceFilter{Pending: true})
	require.NoError(t, err)
	require.Len(t, v.Calls, 1)
	assert.Equal(t, 0, v.Totals.Commands)
	v, err = e.svc.StoryTrace(e.ctx, story.ID, contracts.TraceFilter{Role: "reviewer", Pending: true})
	require.NoError(t, err)
	assert.Empty(t, v.Calls)
	assert.Zero(t, v.PendingSummary.Count)

	require.NoError(t, e.svc.SubmitAnswers(e.ctx, story.ID, "", contracts.AnswersRequest{Round: 1, Answers: []contracts.AnswerInput{{QuestionID: "cli-input", Selected: []string{"args"}}}}))
	e.planRound(story.ID, "", contracts.PlanReady)
	calls := e.callsOf(story.ID)
	require.Len(t, calls, 2)

	v, err = e.svc.StoryTrace(e.ctx, story.ID, contracts.TraceFilter{})
	require.NoError(t, err)
	assert.Zero(t, v.PendingSummary.Count)
	old := traceCallOf(t, v, calls[0].ID)
	assert.Nil(t, old.Pending)
	assert.True(t, old.ReadOnly, "its questions were answered")
	next := traceCallOf(t, v, calls[1].ID)
	assert.False(t, next.ReadOnly)
	require.NotNil(t, next.RoundInput)
	assert.Len(t, next.RoundInput.AnswerIDs, 1)
	assert.Empty(t, next.RoundInput.NoteIDs)
	assert.Equal(t, 2, next.Result.Version)
}

// The findings of a review are pending until they are triaged.
func TestTracePendingFindingsUntilTriaged(t *testing.T) {
	e := setup(t)
	story := e.story(5)
	e.planRound(story.ID, "", contracts.PlanReady)
	_, err := e.svc.StartReview(e.ctx, story.ID, "", contracts.StartReviewRequest{PlanVersion: 1, Model: "gpt-x"})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindReview)
	e.publish(lease, contracts.ReviewOutput{
		Outcome: contracts.OutcomeReviewed, Model: "gpt-x",
		Result:  contracts.ReviewResult{Summary: "ok", Findings: []contracts.ReviewFinding{{ID: "F1", Severity: "minor", Title: "t", Detail: "d"}, {ID: "F2", Severity: "minor", Title: "t2", Detail: "d"}}},
		Metrics: contracts.RunMetrics{CostUSD: 0.4, NumTurns: 1},
	})
	var review db.LlmCall
	for _, c := range e.callsOf(story.ID) {
		if c.Phase == "review" {
			review = c
		}
	}
	v, err := e.svc.StoryTrace(e.ctx, story.ID, contracts.TraceFilter{})
	require.NoError(t, err)
	c := traceCallOf(t, v, review.ID)
	require.NotNil(t, c.Pending)
	assert.Equal(t, contracts.PendingFindings, c.Pending.Kind)
	assert.Equal(t, 2, c.Pending.Count)
	require.NotNil(t, c.Result)
	assert.Equal(t, "review", c.Result.Kind)

	for _, r := range e.get(story.ID).Reviews {
		for _, f := range r.Findings {
			require.NoError(t, e.svc.TriageFinding(e.ctx, f.ID, contracts.TriageRequest{Decision: contracts.TriageAccepted}))
		}
	}
	v, err = e.svc.StoryTrace(e.ctx, story.ID, contracts.TraceFilter{})
	require.NoError(t, err)
	c = traceCallOf(t, v, review.ID)
	assert.Nil(t, c.Pending)
	assert.True(t, c.ReadOnly)
	assert.Zero(t, v.PendingSummary.Count)
}

// A candidate that waits to be published is pending; with no call of its own
// the operation gets a row, which no total counts and the filters by task
// leave out.
func TestTraceIntegrationOperationRowIsPending(t *testing.T) {
	e := setupImpl(t)
	story, _, op := e.readyCandidate()

	v, err := e.svc.StoryTrace(e.ctx, story.ID, contracts.TraceFilter{})
	require.NoError(t, err)
	var row *contracts.TraceCall
	for i, c := range v.Calls {
		if c.Kind == contracts.TraceKindOperation {
			row = &v.Calls[i]
		}
	}
	require.NotNil(t, row, "the preparation made no call")
	assert.Equal(t, op.ID, row.OperationID)
	assert.Equal(t, "integration", row.Phase)
	require.NotNil(t, row.Pending)
	assert.Equal(t, contracts.PendingIntegration, row.Pending.Kind)
	assert.Equal(t, op.ID, v.PendingSummary.OldestOperationID)
	assert.Zero(t, v.PendingSummary.OldestCallID)
	assert.Equal(t, 1, v.PendingSummary.Count)
	for _, g := range v.ByPhase {
		assert.NotEqual(t, "integration", g.Key, "an operation row is not a call")
	}

	v, err = e.svc.StoryTrace(e.ctx, story.ID, contracts.TraceFilter{Pending: true})
	require.NoError(t, err)
	require.Len(t, v.Calls, 1)
	assert.Equal(t, contracts.TraceKindOperation, v.Calls[0].Kind)

	v, err = e.svc.StoryTrace(e.ctx, story.ID, contracts.TraceFilter{ExecutionID: "T-other"})
	require.NoError(t, err)
	assert.Empty(t, v.Calls)
}

// A task waiting for a person is pending on the call of the step it paused
// at, with one item per question; the task trace keeps it too.
func TestTracePendingExecutionPause(t *testing.T) {
	e := setupImpl(t)
	story := e.approvedStory("")
	execution := e.execute(story.ID)
	e.ask(e.claimAgent(), "Which timeout?", "Which port?")

	v, err := e.svc.StoryTrace(e.ctx, story.ID, contracts.TraceFilter{})
	require.NoError(t, err)
	assert.Equal(t, 1, v.PendingSummary.Count)
	var paused contracts.TraceCall
	for _, c := range v.Calls {
		if c.Pending != nil {
			paused = c
		}
	}
	require.NotNil(t, paused.Pending)
	assert.Equal(t, contracts.PendingExecutionPause, paused.Pending.Kind)
	assert.Equal(t, 2, paused.Pending.Count)
	assert.Equal(t, paused.ID, v.PendingSummary.OldestCallID)

	tv, err := e.svc.ExecutionTrace(e.ctx, execution.ID, contracts.TraceFilter{Pending: true})
	require.NoError(t, err)
	require.Len(t, tv.Calls, 1)
	assert.Equal(t, paused.ID, tv.Calls[0].ID)
}

// A pause that names no step of the task falls back to its latest call.
func TestPickPauseCall(t *testing.T) {
	calls := []db.LlmCall{{ID: 1, StepID: "implement", TaskID: "u1"}, {ID: 2, StepID: "implement", TaskID: "u1"}, {ID: 3, StepID: "adversary", TaskID: "u1"}}
	assert.EqualValues(t, 2, planning.PickPauseCall(calls, &contracts.ExecutionPause{StepID: "implement", Task: "u1"}), "the latest of the step")
	assert.EqualValues(t, 3, planning.PickPauseCall(calls, &contracts.ExecutionPause{StepID: "unknown"}), "no step matches: the latest of the task")
	assert.EqualValues(t, 3, planning.PickPauseCall(calls, &contracts.ExecutionPause{StepID: "implement", Task: "u9"}))
	assert.Zero(t, planning.PickPauseCall(nil, &contracts.ExecutionPause{}))
}

// A finished elaboration turn waits for the user; the next turn supersedes it.
func TestTracePendingChatTurn(t *testing.T) {
	e := setupElab(t)
	story := e.story(5)
	_, err := e.svc.StartChat(e.ctx, story.ID, contracts.StartChatRequest{})
	require.NoError(t, err)
	e.turn(story.ID, "More", "s-1", "Sure.", nil)
	first := e.callsOf(story.ID)[0]

	v, err := e.svc.StoryTrace(e.ctx, story.ID, contracts.TraceFilter{})
	require.NoError(t, err)
	c := traceCallOf(t, v, first.ID)
	require.NotNil(t, c.Pending)
	assert.Equal(t, contracts.PendingChat, c.Pending.Kind)
	require.NotNil(t, c.Result)
	assert.Equal(t, "message", c.Result.Kind)
	assert.False(t, c.ReadOnly)

	e.turn(story.ID, "Again", "s-1", "Ok.", nil)
	v, err = e.svc.StoryTrace(e.ctx, story.ID, contracts.TraceFilter{})
	require.NoError(t, err)
	assert.Equal(t, 1, v.PendingSummary.Count)
	c = traceCallOf(t, v, first.ID)
	assert.Nil(t, c.Pending)
	assert.True(t, c.ReadOnly, "the first turn was superseded")
}

// An integration with a call: it is open while it runs, pending on its latest
// call when the resolution waits for a person (no operation row then), and
// read-only once the operation is over.
func TestTraceIntegrationWithACall(t *testing.T) {
	e := setupImpl(t)
	story, _ := e.readyStory()
	op, err := e.svc.PrepareIntegration(e.ctx, story.ID, "")
	require.NoError(t, err)
	lease, spec := e.claimPrepare()
	e.complete(lease, contracts.IntegrationPrepareOutput{Outcome: contracts.OutcomeConflicts, CandidateRef: spec.CandidateRef, StoryTip: "abc123def456",
		TargetTip: "m0ved0000000", Reason: "1 conflicto", Conflicts: []contracts.IntegrationConflict{{Path: "a.go", Kind: contracts.ConflictContent, Code: "UU"}}})
	lease, resolve := e.claimResolver()
	e.svc.Leased(e.ctx, lease)

	resolver := func(v contracts.StoryTraceView) contracts.TraceCall {
		t.Helper()
		var out []contracts.TraceCall
		for _, c := range v.Calls {
			assert.Equal(t, contracts.TraceKindCall, c.Kind, "the operation has a call: no row of its own")
			if c.Role == "resolver" {
				out = append(out, c)
			}
		}
		require.Len(t, out, 1)
		return out[0]
	}
	v, err := e.svc.StoryTrace(e.ctx, story.ID, contracts.TraceFilter{})
	require.NoError(t, err)
	running := resolver(v)
	assert.Nil(t, running.Pending)
	assert.False(t, running.ReadOnly, "an operation in progress is not closed")

	e.complete(lease, contracts.ResolveConflictsOutput{Outcome: contracts.OutcomeNeedsHuman, NeedsHuman: &contracts.NeedsHuman{Questions: []string{"Which timeout?"}},
		Model: resolve.Model, CostUSD: f64(0.4)})
	v, err = e.svc.StoryTrace(e.ctx, story.ID, contracts.TraceFilter{})
	require.NoError(t, err)
	c := resolver(v)
	require.NotNil(t, c.Pending)
	assert.Equal(t, contracts.PendingIntegration, c.Pending.Kind)
	assert.Equal(t, 1, c.Pending.Count)
	assert.False(t, c.ReadOnly)
	assert.Equal(t, c.ID, v.PendingSummary.OldestCallID)

	_, err = e.svc.CancelIntegration(e.ctx, story.ID, op.ID)
	require.NoError(t, err)
	v, err = e.svc.StoryTrace(e.ctx, story.ID, contracts.TraceFilter{})
	require.NoError(t, err)
	c = resolver(v)
	assert.Nil(t, c.Pending)
	assert.True(t, c.ReadOnly, "the operation is over")
}

// A result from a runner without Invocation is deduced from the older fields,
// and the trace shows the session, the call it continues and the delta.
func TestTraceShowsHowAResumedCallReachedTheModel(t *testing.T) {
	e := setup(t)
	story := e.story(5)
	_, err := e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindPlan)
	first := planOutput("s1", contracts.PlanNeedsAnswers, cliQuestion)
	first.Invocation = &contracts.Invocation{Family: "claude", SessionID: "s1", PromptSent: contracts.PromptSentFull}
	e.publish(lease, first)
	require.NoError(t, e.svc.SubmitAnswers(e.ctx, story.ID, "", contracts.AnswersRequest{Round: 1, Answers: []contracts.AnswerInput{{QuestionID: "cli-input", Selected: []string{"args"}}}}))
	_, err = e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease2, _ := e.claim(contracts.KindPlan)
	done := planOutput("s1", contracts.PlanReady)
	done.ModeUsed = contracts.RoundModeResume
	e.publish(lease2, done)

	calls := e.callsOf(story.ID)
	require.Len(t, calls, 2)
	v, err := e.svc.StoryTrace(e.ctx, story.ID, contracts.TraceFilter{})
	require.NoError(t, err)
	a, b := traceCallOf(t, v, calls[0].ID), traceCallOf(t, v, calls[1].ID)
	assert.Equal(t, contracts.PromptSentFull, a.PromptSent)
	assert.False(t, a.Resumed)
	assert.Equal(t, "s1", b.Session)
	assert.True(t, b.Resumed)
	assert.Equal(t, contracts.PromptSentDelta, b.PromptSent)
	require.NotNil(t, b.PreviousCallID)
	assert.Equal(t, a.ID, *b.PreviousCallID)
	require.NotNil(t, b.RespondsToCallID)
	assert.Equal(t, a.ID, *b.RespondsToCallID)
	require.NotNil(t, b.Source)
	assert.False(t, b.Source.Sent)
}

// A task that pauses while its idea is in another status (a correction task of
// an idea ready to integrate does not move it to PAUSED) is still pending.
func TestTracePendingExecutionPauseWithTheStoryNotPaused(t *testing.T) {
	e := setupImpl(t)
	story := e.approvedStory("")
	e.execute(story.ID)
	e.ask(e.claimAgent(), "Which timeout?")
	_, err := e.pool.Exec(e.ctx, `UPDATE stories SET status = $2 WHERE id = $1`, story.ID, contracts.StoryReadyToIntegrate)
	require.NoError(t, err)

	v, err := e.svc.StoryTrace(e.ctx, story.ID, contracts.TraceFilter{})
	require.NoError(t, err)
	assert.Equal(t, 1, v.PendingSummary.Count)
	for _, c := range v.Calls {
		if c.Pending != nil {
			assert.Equal(t, contracts.PendingExecutionPause, c.Pending.Kind)
		}
	}
}

// countingExecutions counts the views built through Get.
type countingExecutions struct {
	planning.Executions
	gets int
}

func (c *countingExecutions) Get(ctx context.Context, id string) (contracts.ExecutionView, error) {
	c.gets++
	return c.Executions.Get(ctx, id)
}

// The trace builds the view of a task only when the task waits for a person.
func TestTraceBuildsNoExecutionViewForAExecutionThatDoesNotWait(t *testing.T) {
	e := setupImpl(t)
	story := e.approvedStory("")
	e.execute(story.ID)
	lease := e.claimAgent()
	counter := &countingExecutions{Executions: e.executions}
	e.svc.SetExecutions(counter)

	v, err := e.svc.StoryTrace(e.ctx, story.ID, contracts.TraceFilter{})
	require.NoError(t, err)
	require.NotEmpty(t, v.Calls)
	assert.Zero(t, counter.gets, "a running task is not looked up")

	e.ask(lease, "Which timeout?")
	counter.gets = 0
	v, err = e.svc.StoryTrace(e.ctx, story.ID, contracts.TraceFilter{})
	require.NoError(t, err)
	assert.Equal(t, 1, v.PendingSummary.Count)
	assert.Equal(t, 1, counter.gets, "the paused task is read once")
}
