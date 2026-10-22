package planning_test

import (
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/planning"
	"dor/internal/store/db"
	"dor/internal/work"
	"dor/internal/workflows"
	"dor/pkg/contracts"
)

func groupOf(gs []contracts.TraceGroup, key string) contracts.TraceGroup {
	for _, g := range gs {
		if g.Key == key {
			return g
		}
	}
	return contracts.TraceGroup{}
}

// The trace of an idea adds up its calls and commands with the tokens of the
// CLI and the estimate apart, groups them, tells the deviations (a retry
// after a failed command, the findings of the adversary) and lists apart the
// runs that have no breakdown. The trace of a task adds its plan.
func TestStoryAndExecutionTrace(t *testing.T) {
	e := setupImpl(t)
	flowSvc := workflows.New(e.pool, nil, time.Now, nil)
	e.svc.SetFlows(flowSvc)
	publishV3Default(t, flowSvc)
	execution := e.execute(e.approvedStory("").ID)
	h := json.RawMessage(`{"summary":"hecho","commit":"abc123def456"}`)

	e.complete(e.claimAgent(), contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: "abc123def456", SessionID: "s", Handoff: h,
		CostUSD: f64(0.5), DurationMS: i64p(4000), NumTurns: intp(7),
		Usage:    json.RawMessage(`{"input_tokens":100,"output_tokens":20,"cache_read_input_tokens":300}`),
		Estimate: &contracts.TokenEstimate{Method: contracts.TokenEstimateMethod, InputTokens: 90, OutputTokens: 25}})
	tool, action := e.claimTool()
	e.complete(tool, contracts.ToolOutput{Outcome: contracts.OutcomeTestsFailed, Classification: "build", ExitCode: 127, TargetCommit: "abc123def456",
		Command: action.Tool.Command, StartedAt: e.now.Add(-time.Minute), EndedAt: e.now})
	e.complete(e.claimAgent(), contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: "def456abc123", SessionID: "s", Handoff: h,
		CostUSD: f64(0.25), Estimate: &contracts.TokenEstimate{Method: contracts.TokenEstimateMethod, InputTokens: 40, OutputTokens: 10}})
	tool, action = e.claimTool()
	e.complete(tool, contracts.ToolOutput{Outcome: contracts.OutcomeTestsPassed, TargetCommit: "def456abc123", Command: action.Tool.Command, StartedAt: e.now, EndedAt: e.now})
	e.complete(e.claimAgent(), contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: "def456abc123", SessionID: "r", Handoff: h, CostUSD: f64(0.1),
		Findings: []contracts.Finding{{Severity: "minor", Title: "a"}, {Severity: "minor", Title: "b"}}})

	// A finished run of the idea that has no call: it predates the traceability.
	q := db.New(e.pool)
	require.NoError(t, q.UpsertSkillBlob(e.ctx, db.UpsertSkillBlobParams{Sha256: "p-old", Name: "p", Content: "p"}))
	require.NoError(t, e.queue.Enqueue(e.ctx, work.WorkItem{ID: "W-old", Kind: "plan"}))
	require.NoError(t, q.InsertRun(e.ctx, db.InsertRunParams{ID: "R-old", StoryID: execution.StoryID, Kind: contracts.KindPlan, WorkItemID: "W-old", Status: contracts.RunSucceeded,
		PromptSha256: "p-old", SchemaSha256: "p-old", Input: json.RawMessage(`{}`), CreatedAt: e.now}))
	_, err := e.pool.Exec(e.ctx, `UPDATE runs SET ended_at = now(), cost_usd = 1.5 WHERE id = 'R-old'`)
	require.NoError(t, err)

	v, err := e.svc.StoryTrace(e.ctx, execution.StoryID, contracts.TraceFilter{})
	require.NoError(t, err)
	assert.Equal(t, execution.StoryID, v.StoryID)
	assert.Equal(t, 4, v.Totals.Calls, "the plan call and the three of the task")
	assert.Equal(t, 2, v.Totals.Commands)
	assert.InDelta(t, 2.35, v.Totals.CostUSD, 1e-9, "0.85 of the task and 1.5 of the plan")
	tk := v.Totals.Tokens
	assert.EqualValues(t, 100, tk.CLIInput)
	assert.EqualValues(t, 300, tk.CacheRead)
	assert.EqualValues(t, 130, tk.EstInput, "the estimate is kept apart")
	assert.EqualValues(t, 100+40, tk.Input, "the combined value is the CLI's when it exists, the estimate's otherwise")
	assert.Equal(t, 1, tk.EstimatedCalls, "only the call with the estimate alone counts; the review has neither")
	assert.Len(t, v.Calls, 4)
	for _, c := range v.Calls[1:] {
		assert.Contains(t, c.Links.Transcript, "/api/v1/executions/"+execution.ID+"/attempts/")
		assert.Equal(t, "/api/v1/runs/"+c.RunID, c.Links.Run)
	}
	assert.NotEmpty(t, v.Calls[1].Links.Prompt)
	assert.Equal(t, "/api/v1/runs/"+v.Calls[0].RunID+"/transcript", v.Calls[0].Links.Transcript, "a call without attempt links the run")
	assert.Equal(t, 3, groupOf(v.ByExecution, execution.ID).Calls)
	assert.Equal(t, 2, groupOf(v.ByRole, "executor").Calls)
	assert.Equal(t, 1, groupOf(v.ByRole, "adversary").Calls)
	assert.Equal(t, 2, groupOf(v.ByStep, "unit_tests").Commands)
	assert.Equal(t, 3, groupOf(v.ByPhase, "implementation").Calls)
	assert.Equal(t, 1, groupOf(v.ByPhase, "plan").Calls)
	assert.Equal(t, 2, groupOf(v.ByPhase, "implementation").Commands)
	require.Len(t, v.Untracked, 1)
	assert.Equal(t, "R-old", v.Untracked[0].RunID)
	assert.InDelta(t, 1.5, *v.Untracked[0].CostUSD, 1e-9)

	require.Len(t, v.Deviation.ByExecution, 1)
	d := v.Deviation.ByExecution[0]
	assert.Equal(t, execution.ID, d.ExecutionID)
	assert.Equal(t, 5, d.Attempts)
	assert.Equal(t, 2, d.Retries, "the second implementation and the second run of the tests")
	assert.Equal(t, 2, d.AdversaryFindings)
	require.Len(t, d.FailedCommands, 1)
	assert.Equal(t, "build", d.FailedCommands[0].Classification)
	assert.Equal(t, 127, *d.FailedCommands[0].ExitCode)
	assert.Nil(t, d.MedianCostUSD, "fewer than three tasks")
	assert.Equal(t, 1, d.TokenGap.Calls)
	assert.EqualValues(t, 120, d.TokenGap.CLITokens)
	assert.EqualValues(t, 115, d.TokenGap.EstTokens)
	require.NotEmpty(t, d.FeedbackChains)
	assert.Equal(t, []string{"unit_tests", "implement"}, d.FeedbackChains[0])

	// Filters.
	v, err = e.svc.StoryTrace(e.ctx, execution.StoryID, contracts.TraceFilter{Role: "adversary"})
	require.NoError(t, err)
	assert.Equal(t, 1, v.Totals.Calls)
	assert.Zero(t, v.Totals.Commands, "a command has no role")
	assert.Empty(t, v.Untracked)
	v, err = e.svc.StoryTrace(e.ctx, execution.StoryID, contracts.TraceFilter{ExecutionID: "T-other"})
	require.NoError(t, err)
	assert.Zero(t, v.Totals.Calls)
	assert.NotNil(t, v.Calls)

	tv, err := e.svc.ExecutionTrace(e.ctx, execution.ID, contracts.TraceFilter{})
	require.NoError(t, err)
	assert.Equal(t, execution.ID, tv.ExecutionID)
	assert.Equal(t, 3, tv.Totals.Calls)
	require.NotNil(t, tv.Plan)
	assert.Equal(t, execution.StoryID, tv.Plan.StoryID)
	require.NotNil(t, tv.Plan.PlanVersion)
	assert.NotEmpty(t, tv.Plan.Summary)

	_, err = e.svc.ExecutionTrace(e.ctx, "T-nope", contracts.TraceFilter{})
	assert.ErrorIs(t, err, planning.ErrNotFound)
	_, err = e.svc.StoryTrace(e.ctx, "I-nope", contracts.TraceFilter{})
	assert.ErrorIs(t, err, planning.ErrNotFound)
	_, err = e.svc.PromptBlob(e.ctx, "nope")
	assert.ErrorIs(t, err, planning.ErrNotFound)
	b, err := e.svc.PromptBlob(e.ctx, *e.executionCalls(execution.ID)[0].PromptSha256)
	require.NoError(t, err)
	assert.NotEmpty(t, b.Content)
	assert.NotEmpty(t, b.Name)
}

// fakeTrace inserts the rows of one finished step of a task straight into the
// tables, for the cases that a full run of the flow does not reach.
type fakeTrace struct {
	e      *implEnv
	story  string
	serial int
	task   string
}

func (f *fakeTrace) item(execution, kind string, cost float64, op string) {
	f.e.t.Helper()
	f.serial++
	ctx, q := f.e.ctx, db.New(f.e.pool)
	wi, run := "W-fake-"+itoa(f.serial), "R-fake-"+itoa(f.serial)
	require.NoError(f.e.t, f.e.queue.Enqueue(ctx, work.WorkItem{ID: wi, Kind: "agent"}))
	require.NoError(f.e.t, q.InsertRun(ctx, db.InsertRunParams{ID: run, StoryID: f.story, Kind: contracts.KindImplementation, WorkItemID: wi,
		Status: contracts.RunSucceeded, PromptSha256: "p-old", SchemaSha256: "p-old", Input: json.RawMessage(`{}`), ExecutionID: execution, CreatedAt: f.e.now}))
	a, err := q.InsertStepAttempt(ctx, db.InsertStepAttemptParams{RunID: run, ExecutionID: execution, TaskID: f.taskID(), StepID: kind, OperationID: op, WorkItemID: wi, LeaseAttempt: 1, StartedAt: f.e.now})
	require.NoError(f.e.t, err)
	if kind == "tool" {
		code := int32(0)
		require.NoError(f.e.t, q.InsertCommandRun(ctx, db.InsertCommandRunParams{StoryID: f.story, ExecutionID: execution, RunID: run, StepAttemptID: a.ID, WorkItemID: wi, LeaseAttempt: 1,
			StepID: kind, TaskID: f.taskID(), OperationID: op, Command: "make", ExitCode: &code, Outcome: contracts.OutcomeTestsPassed, StartedAt: f.e.now}))
		return
	}
	story := f.story
	require.NoError(f.e.t, q.InsertLLMCall(ctx, db.InsertLLMCallParams{StoryID: &story, ExecutionID: execution, RunID: &run, StepAttemptID: &a.ID, WorkItemID: wi, LeaseAttempt: 1,
		Phase: "implementation", Role: "executor", StepID: kind, TaskID: f.taskID(), Status: "succeeded", CostUsd: &cost, StartedAt: f.e.now, CreatedAt: f.e.now}))
}

func itoa(n int) string { return strconv.Itoa(n) }

// With three tasks or more each one is compared with the median cost; the
// phase filter keeps the calls and the commands of that phase, and a command
// of an integration operation belongs to the integration.
func TestTraceMedianAndPhaseFilter(t *testing.T) {
	e := setupImpl(t)
	story := e.approvedStory("")
	q := db.New(e.pool)
	require.NoError(t, q.UpsertSkillBlob(e.ctx, db.UpsertSkillBlobParams{Sha256: "p-old", Name: "p", Content: "p"}))
	f := &fakeTrace{e: e, story: story.ID}
	f.item("T-a", "implement", 1, "")
	f.item("T-b", "implement", 2, "")
	f.item("T-c", "implement", 6, "")
	f.item("T-c", "tool", 0, "")
	f.item("T-c", "tool", 0, "op-1")

	v, err := e.svc.StoryTrace(e.ctx, story.ID, contracts.TraceFilter{})
	require.NoError(t, err)
	require.Len(t, v.Deviation.ByExecution, 3)
	for _, d := range v.Deviation.ByExecution {
		require.NotNil(t, d.MedianCostUSD, d.ExecutionID)
		assert.InDelta(t, 2, *d.MedianCostUSD, 1e-9)
		require.NotNil(t, d.CostRatio)
		assert.InDelta(t, d.CostUSD/2, *d.CostRatio, 1e-9)
	}

	v, err = e.svc.StoryTrace(e.ctx, story.ID, contracts.TraceFilter{Phase: "integration"})
	require.NoError(t, err)
	assert.Zero(t, v.Totals.Calls)
	require.Len(t, v.Commands, 1)
	assert.Equal(t, "op-1", v.Commands[0].OperationID)
	assert.Equal(t, 1, groupOf(v.ByPhase, "integration").Commands)

	v, err = e.svc.StoryTrace(e.ctx, story.ID, contracts.TraceFilter{Phase: "implementation"})
	require.NoError(t, err)
	assert.Equal(t, 3, v.Totals.Calls)
	require.Len(t, v.Commands, 1)
	assert.Empty(t, v.Commands[0].OperationID)
	v, err = e.svc.StoryTrace(e.ctx, story.ID, contracts.TraceFilter{Phase: "plan"})
	require.NoError(t, err)
	assert.Equal(t, 1, v.Totals.Calls, "the plan call")
	assert.Empty(t, v.Commands)
}

// The plan of a task is the summary of the approved plan and only the units
// the task runs, each with its title, goal, scope and assessment; the plan of
// a direct task is its specification.
func TestExecutionTracePlanHoldsOnlyItsTasks(t *testing.T) {
	e := setupImpl(t)
	story := e.approvedTasksStory("")
	full := e.execute(story.ID)
	require.Len(t, full.Tasks, 2)
	tv, err := e.svc.ExecutionTrace(e.ctx, full.ID, contracts.TraceFilter{})
	require.NoError(t, err)
	require.NotNil(t, tv.Plan)
	require.Len(t, tv.Plan.Tasks, 2)
	u := tv.Plan.Tasks[0]
	assert.Equal(t, "sub", u.ID)
	assert.Equal(t, "Add Sub", u.Title)
	assert.NotEmpty(t, u.Goal)
	assert.NotEmpty(t, u.ScopeMD)
	assert.NotNil(t, u.Assessment)

	// A task of the same idea that runs only the second unit.
	one, err := e.executions.Create(e.ctx, contracts.CreateExecutionRequest{RepoPath: "/tmp/r", StoryID: story.ID, Spec: "only the CLI",
		Tasks: []contracts.ExecutionTask{{ID: "cli", Title: "Add the CLI", Spec: "cli"}}})
	require.NoError(t, err)
	tv, err = e.svc.ExecutionTrace(e.ctx, one.ID, contracts.TraceFilter{})
	require.NoError(t, err)
	require.NotNil(t, tv.Plan)
	require.Len(t, tv.Plan.Tasks, 1)
	assert.Equal(t, "cli", tv.Plan.Tasks[0].ID)
	assert.NotEmpty(t, tv.Plan.Summary)

	// A direct task has no idea: the plan is its specification.
	direct, err := e.executions.Create(e.ctx, contracts.CreateExecutionRequest{RepoPath: "/tmp/r", Spec: "fix the typo"})
	require.NoError(t, err)
	// The production store keeps the request of the task in its row.
	_, err = e.pool.Exec(e.ctx, `INSERT INTO executions (id, story_id, req, view, created_at, updated_at) VALUES ($1, '', $2, '{}', now(), now())`,
		direct.ID, `{"spec":"fix the typo"}`)
	require.NoError(t, err)
	tv, err = e.svc.ExecutionTrace(e.ctx, direct.ID, contracts.TraceFilter{})
	require.NoError(t, err)
	require.NotNil(t, tv.Plan)
	assert.Equal(t, "fix the typo", tv.Plan.Spec)
	assert.Empty(t, tv.Plan.StoryID)
	assert.Empty(t, tv.Plan.Tasks)
	assert.Nil(t, tv.Plan.PlanVersion)
}

func (f *fakeTrace) taskID() string {
	if f.task == "" {
		return "u"
	}
	return f.task
}

// A task without units in its view takes the units of the plan from its calls
// and commands, whatever the filters of the request: the plan is the same
// with or without ?phase= and ?role=.
func TestExecutionTracePlanIgnoresTheFilters(t *testing.T) {
	e := setupImpl(t)
	story := e.approvedTasksStory("")
	require.NoError(t, db.New(e.pool).UpsertSkillBlob(e.ctx, db.UpsertSkillBlobParams{Sha256: "p-old", Name: "p", Content: "p"}))
	f := &fakeTrace{e: e, story: story.ID, task: "cli"}
	f.item("T-x", "implement", 1, "")
	f.item("T-x", "tool", 0, "")

	for _, flt := range []contracts.TraceFilter{{}, {Phase: "integration"}, {Role: "adversary"}, {Phase: "review"}} {
		tv, err := e.svc.ExecutionTrace(e.ctx, "T-x", flt)
		require.NoError(t, err)
		require.NotNil(t, tv.Plan, "%+v", flt)
		require.Len(t, tv.Plan.Tasks, 1, "%+v", flt)
		assert.Equal(t, "cli", tv.Plan.Tasks[0].ID)
	}
}
