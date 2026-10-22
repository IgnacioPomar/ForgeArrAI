package planning_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/internal/planning"
	"dor/internal/space"
	"dor/internal/store"
	"dor/internal/store/storetest"
	"dor/internal/work"
	"dor/pkg/contracts"
)

// testCaps is what the test runner announces: both planner models and both
// reviewer models (the CLI default and gpt-x).
var testCaps = []string{
	contracts.CapabilityPlanClaude, contracts.CapabilityReviewCodex,
	"plan:claude/claude-opus-5-5", "plan:claude/claude-haiku-5-5", "review:codex/gpt-x",
}

type env struct {
	t     *testing.T
	ctx   context.Context
	svc   *planning.Service
	queue *work.Queue
	now   time.Time // the service clock
	pool  *pgxpool.Pool
}

// setup gives a service on a new schema; models replace the allowed plan
// models (opus and haiku by default).
func setup(t *testing.T, models ...string) *env {
	if len(models) == 0 {
		models = []string{"claude-opus-5-5", "claude-haiku-5-5"}
	}
	pool := storetest.New(t)
	queue := work.New(store.NewWorkStore(pool), time.Now, time.Minute)
	e := &env{t: t, ctx: context.Background(), queue: queue, now: time.Now(), pool: pool}
	e.svc = planning.New(pool, queue, planning.Config{PlanModels: models, ReviewModels: []string{"", "gpt-x"}}, func() time.Time { return e.now }, nil)
	e.svc.RunnerSeen(e.ctx, "runner-1", testCaps, nil)
	return e
}

func (e *env) story(maxRounds int) contracts.StoryView {
	e.t.Helper()
	v, err := e.svc.CreateStory(e.ctx, contracts.CreateStoryRequest{Title: "CLI", Body: "Add a Sub function and a CLI.", MaxRounds: maxRounds})
	require.NoError(e.t, err)
	return v
}

// claim leases the next action as the runner would and checks its kind.
func (e *env) claim(kind string) (*work.Lease, contracts.RunnerAction) {
	e.t.Helper()
	lease, err := e.queue.ClaimFor(e.ctx, "runner-1", testCaps)
	require.NoError(e.t, err)
	e.svc.Leased(e.ctx, lease)
	var action contracts.RunnerAction
	require.NoError(e.t, json.Unmarshal(lease.Payload, &action))
	require.Equal(e.t, kind, lease.Kind)
	return lease, action
}

// publish stores a result through the queue and applies it, like the
// server does.
func (e *env) publish(lease *work.Lease, output any) {
	e.t.Helper()
	raw, err := json.Marshal(output)
	require.NoError(e.t, err)
	receipt, err := e.queue.Complete(e.ctx, work.ResultSubmission{
		WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt,
		InputGitCommit: lease.InputGitCommit, IdempotencyKey: fmt.Sprintf("%s:%d", lease.WorkItemID, lease.Attempt), Output: raw,
	})
	require.NoError(e.t, err)
	require.False(e.t, receipt.Replayed)
	require.NoError(e.t, e.svc.ResultAccepted(e.ctx, lease.WorkItemID, raw))
}

func (e *env) get(id string) contracts.StoryView {
	e.t.Helper()
	v, err := e.svc.GetStory(e.ctx, id)
	require.NoError(e.t, err)
	return v
}

var cliQuestion = contracts.PlanQuestion{
	ID: "cli-input", Text: "How does the CLI read numbers?", Why: "parser",
	Options:     []contracts.QuestionOption{{ID: "args", Label: "Positional args"}, {ID: "flags", Label: "Flags"}},
	Recommended: "args", AllowFreeText: true, Blocking: true,
}

func planOutput(session, status string, questions ...contracts.PlanQuestion) contracts.PlanOutput {
	if questions == nil {
		questions = []contracts.PlanQuestion{}
	}
	return contracts.PlanOutput{
		Outcome: contracts.OutcomePlanned, SessionID: session, ModeUsed: contracts.RoundModeResume,
		Result:    contracts.PlanResult{Status: status, Summary: "s", PlanMarkdown: "# Plan " + status, Questions: questions, Assumptions: []string{}, Tasks: planning.ScoredTasks("main")},
		Metrics:   contracts.RunMetrics{CostUSD: 1.5, NumTurns: 3, ModelsUsed: []string{"claude-opus-5-5", "claude-haiku-5-5"}},
		Subagents: []contracts.SubagentUse{{ToolUseID: "t1", SubagentType: "Explore", Model: "claude-haiku-5-5"}},
	}
}

func TestRoundLoopUntilApproval(t *testing.T) {
	e := setup(t)
	story := e.story(5)
	assert.Equal(t, contracts.StoryDraft, story.Status)

	run, err := e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	assert.Equal(t, 1, run.Round)
	assert.Equal(t, "claude-opus-5-5", run.Model, "default model")
	assert.Equal(t, contracts.StoryPlanning, e.get(story.ID).Status)
	_, err = e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	assert.ErrorIs(t, err, planning.ErrConflict, "one active run per idea")

	lease, action := e.claim(contracts.KindPlan)
	require.NotNil(t, action.Plan)
	assert.False(t, action.Plan.Resume, "the first round starts a session")
	assert.Nil(t, action.Workspace, "an idea without repository has no checkout")
	assert.Equal(t, "plan", action.Plan.PermissionMode)
	assert.NotEmpty(t, action.Plan.SystemPromptRef.SHA256)
	assert.Contains(t, action.Plan.Prompt, "Add a Sub function")
	e.publish(lease, planOutput("session-1", contracts.PlanNeedsAnswers, cliQuestion))

	view := e.get(story.ID)
	assert.Equal(t, contracts.StoryAwaitingAnswers, view.Status)
	assert.Equal(t, "session-1", view.SessionID)
	require.Len(t, view.Questions, 1)
	assert.Equal(t, contracts.QuestionOpen, view.Questions[0].Status)
	require.Len(t, view.Plans, 1)
	assert.Equal(t, 1.5, view.TotalCostUSD)

	detail, err := e.svc.GetRun(e.ctx, run.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.RunSucceeded, detail.Status)
	assert.Equal(t, "runner-1", detail.RunnerID)
	assert.Equal(t, "planMode.md", detail.Prompt.Name)
	assert.Contains(t, detail.Prompt.Content, "plan mode")
	assert.Contains(t, string(detail.Subagents), "Explore")
	assert.Equal(t, []string{"claude-opus-5-5", "claude-haiku-5-5"}, detail.ModelsUsed)

	// Answers are validated against the question as asked in its round.
	bad := []contracts.AnswersRequest{
		{Round: 1, Answers: []contracts.AnswerInput{{QuestionID: "cli-input", Selected: []string{"stdin"}}}},
		{Round: 1, Answers: []contracts.AnswerInput{{QuestionID: "other", Selected: []string{"args"}}}},
	}
	for _, req := range bad {
		assert.ErrorIs(t, e.svc.SubmitAnswers(e.ctx, story.ID, "", req), planning.ErrInvalid)
	}
	assert.ErrorIs(t, e.svc.SubmitAnswers(e.ctx, story.ID, "", contracts.AnswersRequest{Round: 2, Answers: []contracts.AnswerInput{{QuestionID: "cli-input", Selected: []string{"args"}}}}), planning.ErrConflict, "answers to a round that is not the latest")
	require.NoError(t, e.svc.SubmitAnswers(e.ctx, story.ID, "", contracts.AnswersRequest{Round: 1, Answers: []contracts.AnswerInput{{QuestionID: "cli-input", Selected: []string{"flags"}, FreeText: "like -a 1"}}}))
	assert.Equal(t, contracts.QuestionAnswered, e.get(story.ID).Questions[0].Status)

	_, err = e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{Model: "claude-haiku-5-5"})
	require.NoError(t, err)
	lease, action = e.claim(contracts.KindPlan)
	assert.True(t, action.Plan.Resume)
	assert.Equal(t, "session-1", action.Plan.SessionID)
	assert.Equal(t, "claude-haiku-5-5", action.Plan.Model, "model chosen for this round")
	assert.Contains(t, action.Plan.Prompt, "Answers to your questions")
	assert.Contains(t, action.Plan.Prompt, "Flags — like -a 1")
	assert.Contains(t, action.Plan.StatelessPrompt, "# Plan needs_answers", "the full context is always prepared")
	e.publish(lease, planOutput("session-1", contracts.PlanReady))

	view = e.get(story.ID)
	assert.Equal(t, contracts.StoryPlanReady, view.Status)
	assert.Equal(t, 2, *view.Questions[0].Answer.UsedInRound)
	assert.ErrorIs(t, e.svc.Approve(e.ctx, story.ID, 1), planning.ErrConflict, "only the latest version")
	require.NoError(t, e.svc.Approve(e.ctx, story.ID, 2))
	view = e.get(story.ID)
	assert.Equal(t, contracts.StoryApproved, view.Status)
	assert.Equal(t, 2, *view.ApprovedPlanVersion)
	_, err = e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	assert.ErrorIs(t, err, planning.ErrConflict)
}

func TestUnansweredQuestionsAreAssumedAndRoundLimit(t *testing.T) {
	e := setup(t)
	story := e.story(2)
	_, err := e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{Mode: contracts.RoundModeStateless})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindPlan)
	e.publish(lease, planOutput("s1", contracts.PlanNeedsAnswers, cliQuestion))

	// Round 2 without answers: the recommended option is recorded as assumed.
	_, err = e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{Mode: contracts.RoundModeStateless})
	require.NoError(t, err)
	lease, action := e.claim(contracts.KindPlan)
	assert.False(t, action.Plan.Resume, "stateless mode starts a new session")
	assert.NotEqual(t, "s1", action.Plan.SessionID)
	assert.Contains(t, action.Plan.Prompt, "Decisions of the user")
	assert.Contains(t, action.Plan.Prompt, "recommended option is assumed")
	q := e.get(story.ID).Questions[0]
	assert.Equal(t, contracts.QuestionAssumed, q.Status)
	assert.Equal(t, []string{"args"}, q.Answer.Selected)

	e.publish(lease, planOutput("s2", contracts.PlanNeedsAnswers, cliQuestion))
	view := e.get(story.ID)
	assert.Equal(t, contracts.StoryRoundLimit, view.Status)
	assert.NotEmpty(t, view.StatusReason)
	_, err = e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	assert.ErrorIs(t, err, planning.ErrConflict, "round limit")
	assert.ErrorIs(t, e.svc.Approve(e.ctx, story.ID, 2), planning.ErrConflict, "needs answers")

	require.NoError(t, e.svc.ForceReady(e.ctx, story.ID, 2))
	view = e.get(story.ID)
	assert.Equal(t, contracts.StoryPlanReady, view.Status)
	assert.True(t, view.Plans[1].ForcedReady)
	require.NoError(t, e.svc.Approve(e.ctx, story.ID, 2))
}

func TestRaisingMaxRoundsUnblocks(t *testing.T) {
	e := setup(t)
	story := e.story(1)
	_, err := e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindPlan)
	e.publish(lease, planOutput("s1", contracts.PlanNeedsAnswers, cliQuestion))
	assert.Equal(t, contracts.StoryRoundLimit, e.get(story.ID).Status)
	three := 3
	view, err := e.svc.UpdateStory(e.ctx, story.ID, contracts.UpdateStoryRequest{MaxRounds: &three})
	require.NoError(t, err)
	assert.Equal(t, contracts.StoryAwaitingAnswers, view.Status)
	_, err = e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	assert.NoError(t, err)
}

func TestIdempotentStartAndResult(t *testing.T) {
	e := setup(t)
	story := e.story(5)
	a, err := e.svc.StartRound(e.ctx, story.ID, "key-1", contracts.StartRoundRequest{})
	require.NoError(t, err)
	b, err := e.svc.StartRound(e.ctx, story.ID, "key-1", contracts.StartRoundRequest{})
	require.NoError(t, err)
	assert.Equal(t, a.ID, b.ID, "the same key returns the same run")

	lease, _ := e.claim(contracts.KindPlan)
	out := planOutput("s1", contracts.PlanNeedsAnswers, cliQuestion)
	e.publish(lease, out)
	raw, _ := json.Marshal(out)
	require.NoError(t, e.svc.ResultAccepted(e.ctx, lease.WorkItemID, raw), "a repeated transition is a no-op")
	view := e.get(story.ID)
	assert.Len(t, view.Plans, 1)
	assert.Len(t, view.Questions, 1)
}

func TestCancelAndStaleResult(t *testing.T) {
	e := setup(t)
	story := e.story(5)

	// A queued run is cancelled at once.
	run, err := e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	require.NoError(t, e.svc.CancelRun(e.ctx, run.ID))
	view := e.get(story.ID)
	assert.Equal(t, contracts.StoryDraft, view.Status)
	assert.Equal(t, contracts.RunCancelled, view.Runs[0].Status)

	// A running one is flagged; the runner sees it on its heartbeat and
	// reports the cancellation.
	run, err = e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindPlan)
	require.NoError(t, e.svc.CancelRun(e.ctx, run.ID))
	hb, err := e.queue.HeartbeatAttempt(e.ctx, lease.WorkItemID, "runner-1", lease.Attempt)
	require.NoError(t, err)
	assert.True(t, hb.CancelRequested)
	sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: "runner-1", Attempt: lease.Attempt, ErrorKind: "cancelled"}
	require.NoError(t, e.queue.Fail(e.ctx, sub))
	require.NoError(t, e.svc.FailureRecorded(e.ctx, sub, "cancelled by the user"))
	assert.Equal(t, contracts.RunCancelled, e.get(story.ID).Runs[1].Status)
	assert.ErrorIs(t, e.svc.CancelRun(e.ctx, run.ID), planning.ErrConflict)

	// A late result of the cancelled attempt is rejected by the queue and
	// ignored by the service.
	raw, _ := json.Marshal(planOutput("s1", contracts.PlanReady))
	_, err = e.queue.Complete(e.ctx, work.ResultSubmission{WorkItemID: lease.WorkItemID, RunnerID: "runner-1", Attempt: lease.Attempt, IdempotencyKey: "late", Output: raw})
	assert.ErrorIs(t, err, work.ErrLeaseNotHeld)
	require.NoError(t, e.svc.ResultAccepted(e.ctx, lease.WorkItemID, raw))
	view = e.get(story.ID)
	assert.Empty(t, view.Plans)
	assert.Equal(t, contracts.StoryDraft, view.Status)
}

func TestTechnicalFailureIsNotAPlan(t *testing.T) {
	e := setup(t)
	story := e.story(5)
	_, err := e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)

	// Retryable failure: back to the queue.
	lease, _ := e.claim(contracts.KindPlan)
	sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: "runner-1", Attempt: 1, ErrorKind: "runner_error", Retryable: true}
	require.NoError(t, e.queue.Fail(e.ctx, sub))
	require.NoError(t, e.svc.FailureRecorded(e.ctx, sub, "boom"))
	assert.Equal(t, contracts.RunQueued, e.get(story.ID).Runs[0].Status)

	// Invalid output on the second attempt: the run fails, no plan exists.
	lease, _ = e.claim(contracts.KindPlan)
	assert.Equal(t, 2, lease.Attempt)
	bad := planOutput("s1", contracts.PlanNeedsAnswers) // needs_answers without questions
	e.publish(lease, bad)
	view := e.get(story.ID)
	assert.Equal(t, contracts.StoryFailed, view.Status)
	assert.Contains(t, view.StatusReason, "invalid_output")
	assert.Empty(t, view.Plans)
	assert.Equal(t, "invalid_output", view.Runs[0].ErrorKind)

	// The round can be retried; it keeps its number.
	run, err := e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	assert.Equal(t, 1, run.Round)
}

func TestReviewTriageAndApproval(t *testing.T) {
	e := setup(t)
	story := e.story(5)
	_, err := e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindPlan)
	e.publish(lease, planOutput("s1", contracts.PlanReady))

	_, err = e.svc.StartReview(e.ctx, story.ID, "", contracts.StartReviewRequest{PlanVersion: 1, Model: "not-allowed"})
	assert.ErrorIs(t, err, planning.ErrInvalid)
	review, err := e.svc.StartReview(e.ctx, story.ID, "", contracts.StartReviewRequest{PlanVersion: 1, Model: "gpt-x"})
	require.NoError(t, err)
	assert.Equal(t, contracts.KindReview, review.Kind)
	lease, action := e.claim(contracts.KindReview)
	require.NotNil(t, action.Review)
	assert.Contains(t, action.Review.Input, "# Plan to review (version 1)")
	assert.Contains(t, action.Review.Input, "Add a Sub function")
	e.publish(lease, contracts.ReviewOutput{
		Outcome: contracts.OutcomeReviewed, Model: "gpt-x", Metrics: contracts.RunMetrics{NumTurns: 1},
		Result: contracts.ReviewResult{Summary: "two gaps", Findings: []contracts.ReviewFinding{
			{ID: "F1", Severity: "major", PlanSection: "Plan", Title: "No tests", Detail: "d", Suggestion: "s"},
			{ID: "F2", Severity: "minor", PlanSection: "Plan", Title: "Overflow", Detail: "d", Suggestion: "s"},
		}},
	})
	view := e.get(story.ID)
	require.Len(t, view.Reviews, 1)
	findings := view.Reviews[0].Findings
	require.Len(t, findings, 2)
	assert.Equal(t, contracts.TriagePending, findings[0].Triage)

	assert.ErrorIs(t, e.svc.Approve(e.ctx, story.ID, 1), planning.ErrConflict, "pending findings block approval")
	assert.ErrorIs(t, e.svc.TriageFinding(e.ctx, findings[0].ID, contracts.TriageRequest{Decision: "maybe"}), planning.ErrInvalid)
	require.NoError(t, e.svc.TriageFinding(e.ctx, findings[0].ID, contracts.TriageRequest{Decision: contracts.TriageSentToPlanner, Note: "add CLI tests"}))
	require.NoError(t, e.svc.TriageFinding(e.ctx, findings[1].ID, contracts.TriageRequest{Decision: contracts.TriageRejected}))
	assert.ErrorIs(t, e.svc.Approve(e.ctx, story.ID, 1), planning.ErrConflict, "a finding sent to the planner needs a new round")

	// The next round carries the finding sent to the planner.
	_, err = e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, action = e.claim(contracts.KindPlan)
	assert.Contains(t, action.Plan.Prompt, "Review findings to resolve")
	assert.Contains(t, action.Plan.Prompt, "No tests")
	assert.Contains(t, action.Plan.Prompt, "add CLI tests")
	assert.NotContains(t, action.Plan.Prompt, "Overflow", "rejected findings are not sent")
	assert.ErrorIs(t, e.svc.TriageFinding(e.ctx, findings[0].ID, contracts.TriageRequest{Decision: contracts.TriageRejected}), planning.ErrConflict, "already sent")
	e.publish(lease, planOutput("s1", contracts.PlanReady))

	// A review of v1 does not count for v2, and does not block it either.
	require.NoError(t, e.svc.Approve(e.ctx, story.ID, 2))
	assert.Equal(t, 2, *e.get(story.ID).Reviews[0].Findings[0].SentInRound)
}

func TestReconcileAppliesLostTransitions(t *testing.T) {
	e := setup(t)
	story := e.story(5)
	_, err := e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindPlan)
	// The result is stored but the server stops before the transition.
	raw, _ := json.Marshal(planOutput("s1", contracts.PlanReady))
	_, err = e.queue.Complete(e.ctx, work.ResultSubmission{WorkItemID: lease.WorkItemID, RunnerID: "runner-1", Attempt: 1, InputGitCommit: lease.InputGitCommit, IdempotencyKey: "k", Output: raw})
	require.NoError(t, err)
	assert.Equal(t, contracts.StoryPlanning, e.get(story.ID).Status)

	require.NoError(t, e.svc.Reconcile(e.ctx))
	view := e.get(story.ID)
	assert.Equal(t, contracts.StoryPlanReady, view.Status)
	assert.Len(t, view.Plans, 1)
}

func TestEventsAndVersions(t *testing.T) {
	e := setup(t)
	story := e.story(5)
	view, err := e.svc.AddVersion(e.ctx, story.ID, contracts.NewStoryVersionRequest{Body: "Add Sub, Mul and a CLI."})
	require.NoError(t, err)
	assert.Equal(t, 2, view.CurrentVersion)
	view, err = e.svc.AddVersion(e.ctx, story.ID, contracts.NewStoryVersionRequest{Body: "Add Sub, Mul and a CLI."})
	require.NoError(t, err)
	assert.Equal(t, 2, view.CurrentVersion, "an unchanged text is not a new version")

	run, err := e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, action := e.claim(contracts.KindPlan)
	assert.Contains(t, action.Plan.Prompt, "Mul")
	events := []contracts.RunEvent{{Seq: 1, Time: time.Now(), Stream: "claude", Line: `{"type":"system"}`}, {Seq: 2, Time: time.Now(), Stream: "claude", Line: "two"}}
	require.NoError(t, e.svc.AppendEvents(e.ctx, lease.WorkItemID, 1, events))
	require.NoError(t, e.svc.AppendEvents(e.ctx, lease.WorkItemID, 1, events[1:]), "a repeated batch is ignored")
	page, err := e.svc.RunEvents(e.ctx, run.ID, 0, 1)
	require.NoError(t, err)
	require.Len(t, page.Events, 1)
	assert.False(t, page.Done)
	page, err = e.svc.RunEvents(e.ctx, run.ID, page.Next, 10)
	require.NoError(t, err)
	require.Len(t, page.Events, 1)
	assert.Equal(t, "two", page.Events[0].Line)
	assert.False(t, page.Done, "the run is still active")
}

func TestRunnerAgentsRoundTrip(t *testing.T) {
	e := setup(t)
	agents := []contracts.AgentInfo{{CLI: "claude", Version: "2.1.295 (Claude Code)", Models: []string{"claude-opus-5-5"}}, {CLI: "codex", Version: "codex-cli 0.162"}}
	e.svc.RunnerSeen(e.ctx, "r1", []string{contracts.CapabilityPlanClaude}, agents)
	e.svc.RunnerSeen(e.ctx, "r2", nil, nil)

	runners, err := e.svc.Runners(e.ctx)
	require.NoError(t, err)
	byID := map[string]contracts.RunnerView{}
	for _, r := range runners {
		byID[r.ID] = r
	}
	assert.Equal(t, agents, byID["r1"].Agents)
	assert.Empty(t, byID["r2"].Agents)
	assert.NotNil(t, byID["r2"].Agents, "serialised as [] not null")
}

func TestCancelStory(t *testing.T) {
	e := setup(t)
	story := e.story(5)

	// An active run must be cancelled first.
	run, err := e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	_, err = e.svc.CancelStory(e.ctx, story.ID)
	assert.ErrorIs(t, err, planning.ErrConflict)
	require.NoError(t, e.svc.CancelRun(e.ctx, run.ID))

	view, err := e.svc.CancelStory(e.ctx, story.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.StoryCancelled, view.Status)

	// A cancelled idea is read-only.
	_, err = e.svc.CancelStory(e.ctx, story.ID)
	assert.ErrorIs(t, err, planning.ErrConflict)
	_, err = e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	assert.ErrorIs(t, err, planning.ErrConflict)
	_, err = e.svc.AddVersion(e.ctx, story.ID, contracts.NewStoryVersionRequest{Body: "other"})
	assert.ErrorIs(t, err, planning.ErrConflict)
	title := "renamed"
	_, err = e.svc.UpdateStory(e.ctx, story.ID, contracts.UpdateStoryRequest{Title: &title})
	assert.ErrorIs(t, err, planning.ErrConflict)
	_, err = e.svc.CancelStory(e.ctx, "I-missing")
	assert.ErrorIs(t, err, planning.ErrNotFound)
}

func TestDeleteStory(t *testing.T) {
	e := setup(t)

	// DRAFT with a cancelled run: everything goes.
	draft := e.story(5)
	run, err := e.svc.StartRound(e.ctx, draft.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	assert.ErrorIs(t, e.svc.DeleteStory(e.ctx, draft.ID), planning.ErrConflict, "active run")
	require.NoError(t, e.svc.CancelRun(e.ctx, run.ID))
	require.NoError(t, e.svc.DeleteStory(e.ctx, draft.ID))
	_, err = e.svc.GetStory(e.ctx, draft.ID)
	assert.ErrorIs(t, err, planning.ErrNotFound)
	assert.ErrorIs(t, e.svc.DeleteStory(e.ctx, draft.ID), planning.ErrNotFound)

	// An idea with plans, questions, notes and a review is only deletable once
	// cancelled.
	story := e.story(5)
	_, err = e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindPlan)
	e.publish(lease, planOutput("s1", contracts.PlanNeedsAnswers, cliQuestion))
	require.NoError(t, e.svc.SubmitAnswers(e.ctx, story.ID, "", contracts.AnswersRequest{Round: 1, Notes: []string{"a note"}}))
	assert.ErrorIs(t, e.svc.DeleteStory(e.ctx, story.ID), planning.ErrConflict, "AWAITING_ANSWERS")
	_, err = e.svc.CancelStory(e.ctx, story.ID)
	require.NoError(t, err)
	require.NoError(t, e.svc.DeleteStory(e.ctx, story.ID))
	_, err = e.svc.GetStory(e.ctx, story.ID)
	assert.ErrorIs(t, err, planning.ErrNotFound)
	list, err := e.svc.ListStories(e.ctx, contracts.StoryFilter{IncludeArchived: true})
	require.NoError(t, err)
	assert.Empty(t, list)
}

func TestModelMustBeRunnable(t *testing.T) {
	e := setup(t)
	story := e.story(5)

	// A runner that only offers haiku: opus is allowed by policy but not runnable.
	e.svc.RunnerSeen(e.ctx, "runner-1", []string{contracts.CapabilityPlanClaude, "plan:claude/claude-haiku-5-5", contracts.CapabilityReviewCodex}, nil)
	cfg, err := e.svc.Config(e.ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"claude-opus-5-5", "claude-haiku-5-5"}, cfg.PlanModels)
	assert.Equal(t, []string{"claude-haiku-5-5"}, cfg.PlanModelsAvailable)
	assert.Equal(t, []string{""}, cfg.ReviewModelsAvailable, "gpt-x is not offered")

	_, err = e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{Model: "claude-opus-5-5"})
	require.ErrorIs(t, err, planning.ErrConflict)
	_, err = e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{Model: "claude-haiku-5-5"})
	require.NoError(t, err)

	// The work is only offered to runners that run that model.
	other, err := e.queue.ClaimFor(e.ctx, "runner-2", []string{contracts.CapabilityPlanClaude, "plan:claude/claude-opus-5-5"})
	require.ErrorIs(t, err, work.ErrNoWork)
	assert.Nil(t, other)
	e.claim(contracts.KindPlan)
}

func TestRunnerGoneMakesModelsUnavailable(t *testing.T) {
	e := setup(t)
	story := e.story(5)
	e.now = e.now.Add(2 * time.Minute)

	cfg, err := e.svc.Config(e.ctx)
	require.NoError(t, err)
	assert.Empty(t, cfg.PlanModelsAvailable)
	_, err = e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.ErrorIs(t, err, planning.ErrConflict)
}

func TestExecuteApprovedPlan(t *testing.T) {
	e := setup(t)
	executions := circuit.New(e.queue, func() time.Time { return e.now })
	e.svc.SetExecutions(executions)
	story, err := e.svc.CreateStory(e.ctx, contracts.CreateStoryRequest{Body: "Add a Sub function.", RepoPath: "/repo", MaxRounds: 5})
	require.NoError(t, err)

	_, err = e.svc.Execute(e.ctx, story.ID, contracts.ExecuteRequest{})
	require.ErrorIs(t, err, planning.ErrConflict, "not approved yet")

	_, err = e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindPlan)
	e.publish(lease, planOutput("s1", contracts.PlanReady))
	require.NoError(t, e.svc.Approve(e.ctx, story.ID, 1))

	// Allowed by policy but no runner offers it.
	_, err = e.svc.Execute(e.ctx, story.ID, contracts.ExecuteRequest{Model: "claude-opus-5-5"})
	require.ErrorIs(t, err, planning.ErrConflict)
	_, err = e.svc.Execute(e.ctx, story.ID, contracts.ExecuteRequest{Model: "not-allowed"})
	require.ErrorIs(t, err, planning.ErrInvalid)

	e.svc.RunnerSeen(e.ctx, "runner-1", implementCaps, nil)
	cfg, err := e.svc.Config(e.ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"claude-haiku-5-5"}, cfg.ImplementModelsAvailable)

	execution, err := e.svc.Execute(e.ctx, story.ID, contracts.ExecuteRequest{Model: "claude-haiku-5-5"})
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionImplementing, execution.Status)
	assert.Equal(t, story.ID, execution.StoryID)
	view := e.get(story.ID)
	assert.Equal(t, execution.ID, view.ExecutionID)
	assert.Equal(t, "claude-haiku-5-5", view.ExecutionModel)

	// The runner receives the approved plan as the spec.
	claimed, err := e.queue.ClaimFor(e.ctx, "runner-1", implementCaps)
	require.NoError(t, err)
	var action contracts.RunnerAction
	require.NoError(t, json.Unmarshal(claimed.Payload, &action))
	require.NotNil(t, action.Agent)
	assert.NotEmpty(t, action.Agent.Spec)
	assert.Equal(t, "claude-haiku-5-5", action.Agent.Model)

	// Running or delivered tasks are not executed twice.
	_, err = e.svc.Execute(e.ctx, story.ID, contracts.ExecuteRequest{Model: "claude-haiku-5-5"})
	require.ErrorIs(t, err, planning.ErrConflict)
}

func TestStoriesBelongToANotebook(t *testing.T) {
	e := setup(t)
	spaces := space.New(e.pool, time.Now, nil)
	story := e.story(3)
	assert.Equal(t, space.PersonalID, story.SpaceID, "Personal by default")

	nb, err := spaces.Create(e.ctx, contracts.CreateSpaceRequest{ParentID: ptrTo(space.PersonalID), Type: "project", Name: "api"})
	require.NoError(t, err)
	moved, err := e.svc.UpdateStory(e.ctx, story.ID, contracts.UpdateStoryRequest{SpaceID: &nb.ID})
	require.NoError(t, err)
	assert.Equal(t, nb.ID, moved.SpaceID)
	list, err := e.svc.ListStories(e.ctx, contracts.StoryFilter{IncludeArchived: true})
	require.NoError(t, err)
	assert.Equal(t, nb.ID, list[0].SpaceID)

	_, err = e.svc.CreateStory(e.ctx, contracts.CreateStoryRequest{Body: "x", SpaceID: "01900000-0000-7000-8000-0000000000ff"})
	assert.ErrorIs(t, err, planning.ErrInvalid)
	_, err = e.svc.CreateStory(e.ctx, contracts.CreateStoryRequest{Body: "x", SpaceID: "nope"})
	assert.ErrorIs(t, err, planning.ErrInvalid)

	// The notebook cannot be deleted while it has work.
	assert.ErrorIs(t, spaces.Delete(e.ctx, nb.ID), space.ErrConflict)
}

func ptrTo(s string) *string { return &s }

// approvedStory creates an idea in the notebook and approves its first plan.
// approvedStory approves a plan without units of development. Only plans that
// predate the selection policy run that way (the whole plan as one implicit
// unit with the model of the execution), so the plan is marked as such: the
// tests built on it exercise that legacy execution.
func (e *env) approvedStory(spaceID string) contracts.StoryView {
	e.t.Helper()
	story, err := e.svc.CreateStory(e.ctx, contracts.CreateStoryRequest{Body: "Add a Sub function.", SpaceID: spaceID, MaxRounds: 5})
	require.NoError(e.t, err)
	_, err = e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(e.t, err)
	lease, _ := e.claim(contracts.KindPlan)
	out := planOutput("s1", contracts.PlanReady)
	out.Result.Tasks = nil
	e.publish(lease, out)
	e.predatePolicy(story.ID, 1)
	require.NoError(e.t, e.svc.Approve(e.ctx, story.ID, 1))
	return story
}

func TestExecuteUsesThePrimarySourceOfTheNotebook(t *testing.T) {
	e := setup(t)
	e.svc.SetExecutions(circuit.New(e.queue, func() time.Time { return e.now }))
	caps := implementCaps
	e.svc.RunnerSeen(e.ctx, "runner-1", caps, nil)
	spaces := space.New(e.pool, time.Now, nil)
	parent, err := spaces.Create(e.ctx, contracts.CreateSpaceRequest{ParentID: ptrTo(space.PersonalID), Type: "product", Name: "Plataforma"})
	require.NoError(t, err)
	_, err = spaces.AddRepository(e.ctx, parent.ID, contracts.AddRepositoryRequest{Role: "source", URL: "https://git.example.com/platform.git"})
	require.NoError(t, err)
	sdk, err := spaces.Create(e.ctx, contracts.CreateSpaceRequest{ParentID: &parent.ID, Type: "library", Name: "sdk"})
	require.NoError(t, err)

	// sdk uses its own source; the parent's is not inherited.
	story := e.approvedStory(sdk.ID)

	_, err = spaces.AddRepository(e.ctx, sdk.ID, contracts.AddRepositoryRequest{Role: "source", URL: "git@git.example.com:sdk.git", DefaultBranch: "trunk"})
	require.NoError(t, err)
	_, err = spaces.AddRepository(e.ctx, sdk.ID, contracts.AddRepositoryRequest{Role: "docs", URL: "https://git.example.com/docs.git", Label: "manual"})
	require.NoError(t, err)
	_, err = spaces.AddRepository(e.ctx, sdk.ID, contracts.AddRepositoryRequest{Role: "design", URL: "https://git.example.com/design.git"})
	require.NoError(t, err)
	execution, err := e.svc.Execute(e.ctx, story.ID, contracts.ExecuteRequest{Model: "claude-haiku-5-5"})
	require.NoError(t, err)
	assert.Equal(t, "git@git.example.com:sdk.git", execution.RepoURL)
	assert.Equal(t, "trunk", execution.BaseRef)

	claimed, err := e.queue.ClaimFor(e.ctx, "runner-1", caps)
	require.NoError(t, err)
	var action contracts.RunnerAction
	require.NoError(t, json.Unmarshal(claimed.Payload, &action))
	require.NotNil(t, action.Workspace)
	assert.Equal(t, "git@git.example.com:sdk.git", action.Workspace.RepoURL)
	assert.Equal(t, "trunk", action.Workspace.BaseRef)
	assert.Equal(t, []contracts.ContextRepo{{Role: "docs", URL: "https://git.example.com/docs.git", Branch: "main", Label: "manual"}}, action.Workspace.ContextRepos)
}

func TestPlanRoundsReadTheNotebookSource(t *testing.T) {
	e := setup(t)
	spaces := space.New(e.pool, time.Now, nil)
	nb, err := spaces.Create(e.ctx, contracts.CreateSpaceRequest{ParentID: ptrTo(space.PersonalID), Type: "service", Name: "api"})
	require.NoError(t, err)
	_, err = spaces.AddRepository(e.ctx, nb.ID, contracts.AddRepositoryRequest{Role: "source", URL: "https://git.example.com/api.git"})
	require.NoError(t, err)
	_, err = spaces.AddRepository(e.ctx, nb.ID, contracts.AddRepositoryRequest{Role: "specs", URL: "https://git.example.com/specs.git"})
	require.NoError(t, err)
	story, err := e.svc.CreateStory(e.ctx, contracts.CreateStoryRequest{Body: "Add Sub.", SpaceID: nb.ID, MaxRounds: 3})
	require.NoError(t, err)
	_, err = e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	_, action := e.claim(contracts.KindPlan)
	require.NotNil(t, action.Workspace)
	assert.True(t, action.Workspace.ReadOnly)
	assert.Equal(t, "https://git.example.com/api.git", action.Workspace.RepoURL)
	assert.Equal(t, "main", action.Workspace.BaseRef)
	assert.Contains(t, action.Plan.Prompt, "https://git.example.com/api.git")
	assert.Contains(t, action.Plan.Prompt, "https://git.example.com/specs.git")
}

func TestListArchivedStories(t *testing.T) {
	e := setup(t)
	a, b, c := e.story(1), e.story(1), e.story(1)
	for _, id := range []string{b.ID, a.ID, c.ID} {
		e.now = e.now.Add(time.Minute)
		_, err := e.svc.ArchiveStory(e.ctx, id, true)
		require.NoError(t, err)
	}
	e.story(1) // not archived
	ids := func(items []contracts.StorySummary) []string {
		out := []string{}
		for _, i := range items {
			out = append(out, i.ID)
		}
		return out
	}

	page, err := e.svc.ListArchivedStories(e.ctx, []string{a.SpaceID}, 2, 0)
	require.NoError(t, err)
	assert.Equal(t, 3, page.Total)
	assert.Equal(t, []string{c.ID, a.ID}, ids(page.Items), "most recently archived first")
	page, err = e.svc.ListArchivedStories(e.ctx, []string{a.SpaceID}, 2, 2)
	require.NoError(t, err)
	assert.Equal(t, 3, page.Total)
	assert.Equal(t, []string{b.ID}, ids(page.Items))

	page, err = e.svc.ListArchivedStories(e.ctx, []string{"01900000-0000-7000-8000-0000000000ff"}, 20, 0)
	require.NoError(t, err)
	assert.Zero(t, page.Total)
	assert.NotNil(t, page.Items)
}

func TestNotes(t *testing.T) {
	e := setup(t)
	story := e.story(5)
	note := func(key string, round int, notes ...string) error {
		return e.svc.SubmitAnswers(e.ctx, story.ID, key, contracts.AnswersRequest{Round: round, Notes: notes})
	}
	assert.ErrorIs(t, note("", 0, "too early"), planning.ErrConflict, "a note needs a plan")

	_, err := e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindPlan)
	e.publish(lease, planOutput("s1", contracts.PlanReady))
	assert.Equal(t, contracts.StoryPlanReady, e.get(story.ID).Status)
	assert.NotNil(t, e.get(story.ID).Notes, "always an array")

	assert.ErrorIs(t, e.svc.SubmitAnswers(e.ctx, story.ID, "", contracts.AnswersRequest{Round: 1}), planning.ErrInvalid, "no answers or notes")
	assert.ErrorIs(t, note("", 1, "  "), planning.ErrInvalid, "an empty note")
	assert.ErrorIs(t, note("", 1, strings.Repeat("x", 10001)), planning.ErrInvalid, "a note too long")
	assert.ErrorIs(t, note("", 1, make([]string, 21)...), planning.ErrInvalid, "empty notes are dropped")
	many := make([]string, 21)
	for i := range many {
		many[i] = "n"
	}
	assert.ErrorIs(t, note("", 1, many...), planning.ErrInvalid, "too many notes")
	assert.ErrorIs(t, note("", 2, "wrong round"), planning.ErrConflict)

	require.NoError(t, note("k1", 1, " Use Cobra ", "Why no tests?"))
	require.NoError(t, note("k1", 1, " Use Cobra ", "Why no tests?"), "a retry")
	notes := e.get(story.ID).Notes
	require.Len(t, notes, 2, "a retry does not duplicate")
	assert.Equal(t, "Use Cobra", notes[0].Text)
	assert.Equal(t, 1, notes[0].Round)
	assert.Nil(t, notes[0].UsedInRound)

	run, err := e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, action := e.claim(contracts.KindPlan)
	assert.Contains(t, action.Plan.Prompt, "New notes of the user")
	assert.Contains(t, action.Plan.Prompt, "- (after round 1) Use Cobra")
	assert.NotContains(t, action.Plan.Prompt, "without new input")
	assert.Contains(t, action.Plan.StatelessPrompt, "Notes of the user")
	detail, err := e.svc.GetRun(e.ctx, run.ID)
	require.NoError(t, err)
	var input struct {
		Context struct {
			NewNotes []struct{ Text string } `json:"new_notes"`
		} `json:"context"`
	}
	require.NoError(t, json.Unmarshal(detail.Input, &input))
	require.Len(t, input.Context.NewNotes, 2)
	e.publish(lease, planOutput("s1", contracts.PlanReady))
	for _, n := range e.get(story.ID).Notes {
		require.NotNil(t, n.UsedInRound)
		assert.Equal(t, 2, *n.UsedInRound)
	}

	// The next round still has the notes in the full context, not as new.
	_, err = e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	_, action = e.claim(contracts.KindPlan)
	assert.NotContains(t, action.Plan.Prompt, "Use Cobra")
	assert.Contains(t, action.Plan.Prompt, "without new input")
	assert.Contains(t, action.Plan.StatelessPrompt, "Use Cobra")
}

func TestRunnableAllRequiresEnforcementCapabilities(t *testing.T) {
	e := setup(t)
	models := []string{"claude-haiku-5-5"}
	required := []string{contracts.CapabilityBudgetCap, contracts.CapabilityDisallowTools, contracts.CapabilityEffort}

	// No requirement: nothing to check.
	require.NoError(t, e.svc.CheckRunnableAll(e.ctx, contracts.CapabilityImplement, models, nil))

	// A runner without the capabilities (Codex-like or an old CLI) is not enough.
	e.svc.RunnerSeen(e.ctx, "runner-1", append([]string{contracts.CapabilityImplement, "implement:claude/claude-haiku-5-5"}, testCaps...), nil)
	err := e.svc.CheckRunnableAll(e.ctx, contracts.CapabilityImplement, models, required)
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), "budget_cap")

	// One that announces them all is.
	caps := append([]string{contracts.CapabilityImplement, "implement:claude/claude-haiku-5-5"}, required...)
	e.svc.RunnerSeen(e.ctx, "runner-1", append(caps, testCaps...), nil)
	require.NoError(t, e.svc.CheckRunnableAll(e.ctx, contracts.CapabilityImplement, models, required))
}
