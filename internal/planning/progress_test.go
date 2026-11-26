package planning_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/planning"
	"dor/internal/workflows"
	"dor/pkg/contracts"
)

func (e *implEnv) progress(storyID string) contracts.StoryProgressView {
	e.t.Helper()
	p, err := e.svc.StoryProgress(e.ctx, storyID)
	require.NoError(e.t, err)
	return p
}

func stepStatuses(steps []contracts.ProgressStepView) map[string]string {
	m := map[string]string{}
	for _, s := range steps {
		m[s.ID] = s.Status
	}
	return m
}

func (e *implEnv) withFlows() {
	e.t.Helper()
	svc := workflows.New(e.pool, nil, time.Now, nil)
	e.svc.SetFlows(svc)
	publishV3Default(e.t, svc)
}

// Before it runs, the view lists the tasks of the approved plan and the steps
// of the flow that would run them: nothing is pinned, nothing is current.
func TestProgressBeforeExecutionShowsThePlannedExecutionsAndFlow(t *testing.T) {
	e := setupImpl(t)
	e.withFlows()
	story := e.approvedTasksStory("")

	p := e.progress(story.ID)
	assert.False(t, p.Flow.Pinned)
	assert.Equal(t, "Por defecto", p.Flow.Name)
	assert.True(t, p.HasExecutions)
	assert.Empty(t, p.ExecutionID)
	require.Len(t, p.Executions, 2)
	assert.Equal(t, "sub", p.Executions[0].ID)
	assert.Equal(t, "cli", p.Executions[1].ID)
	assert.Equal(t, contracts.ProgressSummary{Done: 0, Total: 2}, p.Summary)
	for _, execution := range p.Executions {
		assert.False(t, execution.Current)
		assert.Equal(t, map[string]string{"implement": "pending", "unit_tests": "pending", "review": "pending"}, stepStatuses(execution.Steps))
		for _, s := range execution.Steps {
			assert.Empty(t, s.Attempts)
			assert.False(t, s.HasTranscript)
		}
	}
	require.NotNil(t, p.Final)
	assert.Equal(t, "integrate", p.Final.Steps[0].ID)
	assert.Nil(t, p.Current)
	assert.Nil(t, p.Integration)

	_, err := e.svc.StoryProgress(e.ctx, "I-unknown")
	assert.ErrorIs(t, err, planning.ErrNotFound)
}

// While the task runs, the view marks the current task and step, gives its
// attempt, and says which steps have a transcript; a pause points at the
// step that waits.
func TestProgressFollowsTheRunningStepAndThePause(t *testing.T) {
	e := setupImpl(t)
	e.withFlows()
	story := e.approvedTasksStory("")
	execution := e.execute(story.ID)

	lease := e.claimAgent()
	p := e.progress(story.ID)
	assert.True(t, p.Flow.Pinned)
	assert.Equal(t, execution.ID, p.ExecutionID)
	assert.True(t, p.Executions[0].Current)
	assert.False(t, p.Executions[1].Current)
	assert.Equal(t, "running", stepStatuses(p.Executions[0].Steps)["implement"])
	assert.Equal(t, "pending", stepStatuses(p.Executions[1].Steps)["implement"])
	implement := p.Executions[0].Steps[0]
	require.Len(t, implement.Attempts, 1)
	assert.False(t, implement.HasTranscript, "no line published yet")
	require.NotNil(t, p.Current)
	assert.Equal(t, contracts.ProgressCurrent{Stage: "unit", ExecutionID: "sub", StepID: "implement", AttemptID: implement.Attempts[0].ID, Attention: "none"}, *p.Current)

	require.NoError(t, e.svc.AppendEvents(e.ctx, lease.WorkItemID, lease.Attempt, []contracts.RunEvent{{Seq: 1, Time: e.now, Stream: "claude", Line: "hello"}}))
	p = e.progress(story.ID)
	assert.True(t, p.Executions[0].Steps[0].HasTranscript)
	assert.False(t, p.Executions[0].Steps[1].HasTranscript)

	e.ask(lease, "Which storage?")
	p = e.progress(story.ID)
	assert.Equal(t, "waiting", stepStatuses(p.Executions[0].Steps)["implement"])
	require.NotNil(t, p.Current)
	assert.Equal(t, "paused", p.Current.Attention)
	assert.Equal(t, "implement", p.Current.StepID)
}

// A failed step is the current point, flagged as failed, and keeps its
// attempts.
func TestProgressFlagsAFailedStep(t *testing.T) {
	e := setupImpl(t)
	e.withFlows()
	story := e.approvedTasksStory("")
	e.execute(story.ID)

	lease := e.claimAgent()
	e.fail(lease, "runner_error", "boom")
	p := e.progress(story.ID)
	require.NotNil(t, p.Current)
	assert.Equal(t, "failed", p.Current.Attention)
	assert.Equal(t, "implement", p.Current.StepID)
	assert.Equal(t, "failed", stepStatuses(p.Executions[0].Steps)["implement"])
	require.Len(t, p.Executions[0].Steps[0].Attempts, 1)
	assert.Equal(t, p.Executions[0].Steps[0].Attempts[0].ID, p.Current.AttemptID)
}

// A plan without units has no tasks, before and after it runs, and the view
// says so instead of failing.
func TestProgressOfAPlanWithoutTasks(t *testing.T) {
	e := setupImpl(t)
	e.withFlows()
	story := e.approvedStory("")

	p := e.progress(story.ID)
	assert.False(t, p.HasExecutions)
	assert.Empty(t, p.Executions)
	assert.Equal(t, contracts.ProgressSummary{}, p.Summary)

	e.execute(story.ID)
	e.claimAgent()
	p = e.progress(story.ID)
	assert.False(t, p.HasExecutions)
	assert.NotNil(t, p.Executions, "an empty list, never null")
}

// The steps of an integration operation go to the integration block, never
// to the tasks.
func TestProgressPutsTheIntegrationStepsApart(t *testing.T) {
	e := setupImpl(t)
	story, execution := e.readyStory()
	op, err := e.svc.PrepareIntegration(e.ctx, story.ID, "key-1")
	require.NoError(t, err)
	lease, _ := e.claimPrepare()
	e.svc.Leased(e.ctx, lease)

	p := e.progress(story.ID)
	assert.Equal(t, execution.ID, p.ExecutionID)
	require.NotNil(t, p.Integration)
	assert.Equal(t, op.ID, p.Integration.OperationID)
	require.NotEmpty(t, p.Integration.Steps)
	assert.Equal(t, "running", p.Integration.Steps[0].Status)
	require.NotNil(t, p.Current)
	assert.Equal(t, "integration", p.Current.Stage)
	assert.Equal(t, p.Integration.Steps[0].Attempts[0].ID, p.Current.AttemptID)
	for _, tk := range p.Executions {
		for _, s := range tk.Steps {
			for _, a := range s.Attempts {
				assert.Empty(t, a.OperationID, "an operation attempt is not in a task")
			}
		}
	}
}

// An old task without a pinned flow still shows the steps of the flow that
// would run the idea, not pinned; before the flows exist it has none.
func TestProgressOfAExecutionWithoutPinnedFlow(t *testing.T) {
	e := setupImpl(t)
	story := e.approvedTasksStory("")
	e.execute(story.ID)
	e.claimAgent()

	p := e.progress(story.ID)
	assert.False(t, p.Flow.Pinned)
	require.Len(t, p.Executions, 2)
	assert.Empty(t, p.Executions[0].Steps, "no flow to show")

	e.withFlows()
	p = e.progress(story.ID)
	assert.False(t, p.Flow.Pinned)
	assert.Equal(t, "Por defecto", p.Flow.Name)
	assert.Equal(t, map[string]string{"implement": "running", "unit_tests": "pending", "review": "pending"}, stepStatuses(p.Executions[0].Steps))
	assert.Len(t, p.Executions[0].Steps[0].Attempts, 1, "the attempts are shown whatever the flow")
}

// publishConditionalDefault publishes a version of the default flow with two
// conditional steps after the review: one for high complexity and one for
// low complexity.
func publishConditionalDefault(t *testing.T, svc *workflows.Service, deepWhen, lightWhen string) {
	t.Helper()
	def := json.RawMessage(`{"schema_version": 3, "policy": "development",
	  "checks": {"unit-tests": {"type": "unit", "scope": "unit", "required": true},
	             "review": {"type": "review", "scope": "unit", "required": true}},
	  "unit": [{"id": "implement", "kind": "agent", "prompt": "implementer@1", "session": "unit"},
	           {"id": "unit_tests", "kind": "tool", "tool": "unit-tests", "after": ["implement"], "check": "unit-tests",
	            "on_fail": {"feedback_to": "implement", "max_attempts": 3}},
	           {"id": "review", "kind": "agent", "prompt": "implementer@1", "output": "findings", "after": ["unit_tests"], "check": "review",
	            "on_findings": {"feedback_to": "implement", "max_attempts": 1}},
	           {"id": "deep_dive", "kind": "agent", "prompt": "implementer@1", "after": ["review"], "when": "` + deepWhen + `"},
	           {"id": "light_pass", "kind": "agent", "prompt": "implementer@1", "after": ["review"], "when": "` + lightWhen + `"}],
	  "final": [{"id": "integrate", "kind": "integrate"}],
	  "tools": {"unit-tests": {"command": "go test -json ./...", "evaluator": "go-test-json"}}}`)
	_, err := svc.SaveWorkflowDraft(context.Background(), seedFlowID, contracts.SaveFlowDraftRequest{Definition: def})
	require.NoError(t, err)
	_, err = svc.PublishWorkflow(context.Background(), seedFlowID)
	require.NoError(t, err)
}

// The complexity of the units of the approved plan reaches the view: a step
// whose predicate is false for it shows as skipped in the tasks that have
// not started, before the idea runs (tasks of the plan) and once it runs
// (tasks of the execution task), while the true one stays pending.
func TestProgressSkipsStepsFromThePlanComplexity(t *testing.T) {
	e := setupImpl(t)
	svc := workflows.New(e.pool, nil, time.Now, nil)
	e.svc.SetFlows(svc)
	publishConditionalDefault(t, svc, "complexity:high", "complexity:low")
	story := e.approvedTasksStory("")

	check := func(p contracts.StoryProgressView) {
		t.Helper()
		require.Len(t, p.Executions, 2)
		got := stepStatuses(p.Executions[1].Steps)
		assert.Equal(t, "skipped", got["deep_dive"], "the units are not of high complexity")
		assert.Equal(t, "pending", got["light_pass"], "the units are of low complexity")
	}
	check(e.progress(story.ID))

	e.execute(story.ID)
	e.claimAgent()
	check(e.progress(story.ID))
}

// The risk of the execution task reaches the view: a step with a "risk:"
// predicate that is false for it shows as skipped in the tasks to come.
func TestProgressSkipsStepsFromTheRiskOfTheExecution(t *testing.T) {
	e := setupImpl(t)
	svc := workflows.New(e.pool, nil, time.Now, nil)
	e.svc.SetFlows(svc)
	publishConditionalDefault(t, svc, "risk:high", "risk:low")
	story, err := e.svc.CreateStory(e.ctx, contracts.CreateStoryRequest{Body: "Add Sub and a CLI.", MaxRounds: 5})
	require.NoError(t, err)
	_, err = e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindPlan)
	out := planOutput("s1", contracts.PlanReady)
	out.Result.ProposedRisk = "low"
	out.Result.Tasks = []contracts.PlanTask{planTask("sub", "Add Sub"), planTask("cli", "Add the CLI")}
	e.publish(lease, out)
	require.NoError(t, e.svc.Approve(e.ctx, story.ID, 1))
	e.execute(story.ID)
	e.claimAgent()

	p := e.progress(story.ID)
	require.Len(t, p.Executions, 2)
	last := p.Executions[len(p.Executions)-1]
	require.False(t, last.Current, "a task to come")
	got := stepStatuses(last.Steps)
	assert.Equal(t, "skipped", got["deep_dive"])
	assert.Equal(t, "pending", got["light_pass"])
}
