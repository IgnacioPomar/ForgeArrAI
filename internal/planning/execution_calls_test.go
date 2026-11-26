package planning_test

import (
	"encoding/json"
	"fmt"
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

func (e *implEnv) commandsOf(executionID string) []db.CommandRun {
	e.t.Helper()
	rows, err := db.New(e.pool).ListCommandRunsByExecution(e.ctx, executionID)
	require.NoError(e.t, err)
	return rows
}

func (e *implEnv) executionCalls(executionID string) []db.LlmCall {
	e.t.Helper()
	rows, err := db.New(e.pool).ListLLMCallsByExecution(e.ctx, executionID)
	require.NoError(e.t, err)
	return rows
}

func f64(v float64) *float64 { return &v }
func intp(v int) *int        { return &v }
func i64p(v int64) *int64    { return &v }

func (e *implEnv) claimTool() (*work.Lease, contracts.RunnerAction) {
	e.t.Helper()
	lease, err := e.queue.ClaimFor(e.ctx, "runner-1", implementCaps)
	require.NoError(e.t, err)
	require.Equal(e.t, "tool", lease.Kind)
	e.svc.Leased(e.ctx, lease)
	var action contracts.RunnerAction
	require.NoError(e.t, json.Unmarshal(lease.Payload, &action))
	return lease, action
}

// The agent steps of a task write one llm_calls row per lease, linked to
// their attempt, with the role their step has in the pinned flow: the
// executor and its correction are executors, the review step whose output is
// findings is the adversary. The tool steps write command_runs. A result
// that arrives again changes nothing.
func TestExecutionExecutionsWriteTheirCalls(t *testing.T) {
	e := setupImpl(t)
	flowSvc := workflows.New(e.pool, nil, time.Now, nil)
	e.svc.SetFlows(flowSvc)
	publishV3Default(t, flowSvc)
	execution := e.execute(e.approvedStory("").ID)
	h := json.RawMessage(`{"summary":"hecho","commit":"abc123def456"}`)

	lease := e.claimAgent()
	e.complete(lease, contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: "abc123def456", SessionID: "sess", Handoff: h,
		CostUSD: f64(0.5), DurationMS: i64p(4000), NumTurns: intp(7), ModelsUsed: []string{"claude-haiku-5-5"},
		Usage:    json.RawMessage(`{"input_tokens":100,"output_tokens":20,"cache_read_input_tokens":300,"cache_creation_input_tokens":5}`),
		Estimate: &contracts.TokenEstimate{Method: contracts.TokenEstimateMethod, InputTokens: 90, OutputTokens: 25}})

	calls := e.executionCalls(execution.ID)
	require.Len(t, calls, 1)
	c := calls[0]
	attempts := e.attemptsOf(execution.ID)
	require.Len(t, attempts, 1)
	assert.Equal(t, "implementation", c.Phase)
	assert.Equal(t, "executor", c.Role)
	assert.Equal(t, "succeeded", c.Status)
	assert.Equal(t, "implement", c.StepID)
	assert.Equal(t, attempts[0].TaskID, c.TaskID)
	assert.Equal(t, lease.WorkItemID, c.WorkItemID)
	assert.EqualValues(t, lease.Attempt, c.LeaseAttempt)
	assert.Equal(t, attempts[0].RunID, derefStr(c.RunID))
	require.NotNil(t, c.StepAttemptID)
	assert.Equal(t, attempts[0].ID, *c.StepAttemptID)
	require.NotNil(t, c.StoryID)
	assert.Equal(t, execution.StoryID, *c.StoryID)
	assert.Equal(t, "claude-haiku-5-5", c.Model)
	assert.InDelta(t, 0.5, *c.CostUsd, 1e-9)
	assert.EqualValues(t, 7, *c.NumTurns)
	assert.EqualValues(t, 4000, *c.DurationMs)
	assert.EqualValues(t, 100, *c.InputTokens)
	assert.EqualValues(t, 300, *c.CacheReadTokens)
	assert.EqualValues(t, 90, *c.EstInputTokens)
	assert.EqualValues(t, 25, *c.EstOutputTokens)
	assert.Equal(t, "chars4-v1", c.EstMethod)
	require.NotNil(t, c.PromptSha256, "the pinned template is a known blob")
	assert.Nil(t, c.FindingsCount)
	var refs map[string]any
	require.NoError(t, json.Unmarshal(c.InputRefs, &refs))
	assert.Equal(t, "implementer@1", refs["prompt_ref"])
	assert.Equal(t, *c.PromptSha256, refs["prompt_sha256"])
	assert.Equal(t, "sess", refs["session_id"])
	assert.Equal(t, false, refs["resume"])
	assert.NotEmpty(t, refs["flow_id"])

	// The result is accepted again (a replay of the notification).
	raw, err := json.Marshal(contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: "abc123def456", SessionID: "sess", Handoff: h, CostUSD: f64(0.5)})
	require.NoError(t, err)
	require.NoError(t, e.svc.ResultAccepted(e.ctx, lease.WorkItemID, raw))
	assert.Len(t, e.executionCalls(execution.ID), 1)

	// The tests fail: the command is recorded with its outcome, and the
	// correction that follows points to the execution it corrects.
	tool, action := e.claimTool()
	e.complete(tool, contracts.ToolOutput{Outcome: contracts.OutcomeTestsFailed, Classification: "test", ExitCode: 1, TargetCommit: "abc123def456",
		Command: action.Tool.Command, StartedAt: e.now.Add(-time.Minute), EndedAt: e.now, Diagnostic: "--- FAIL: TestSub"})
	cmds := e.commandsOf(execution.ID)
	require.Len(t, cmds, 1)
	cmd := cmds[0]
	assert.Equal(t, "go test -json ./...", cmd.Command)
	assert.Equal(t, "unit_tests", cmd.StepID)
	assert.Equal(t, e.attemptsOf(execution.ID)[1].TaskID, cmd.TaskID)
	require.NotNil(t, cmd.ExitCode)
	assert.EqualValues(t, 1, *cmd.ExitCode)
	assert.Equal(t, contracts.OutcomeTestsFailed, cmd.Outcome)
	assert.Equal(t, "test", cmd.Classification)
	assert.Equal(t, "abc123def456", cmd.TargetCommit)
	assert.Equal(t, "--- FAIL: TestSub", cmd.Diagnostic)
	assert.WithinDuration(t, e.now.Add(-time.Minute), cmd.StartedAt, time.Millisecond)
	assert.Equal(t, tool.WorkItemID, cmd.WorkItemID)
	assert.Equal(t, e.attemptsOf(execution.ID)[1].ID, cmd.StepAttemptID)
	assert.Len(t, e.executionCalls(execution.ID), 1, "a tool is not an LLM call")

	fix := e.claimAgent()
	h2 := json.RawMessage(`{"summary":"corregido","commit":"def456abc123"}`)
	e.complete(fix, contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: "def456abc123", SessionID: "sess", Handoff: h2, CostUSD: f64(0.25)})
	calls = e.executionCalls(execution.ID)
	require.Len(t, calls, 2)
	assert.Equal(t, "executor", calls[1].Role)
	require.NoError(t, json.Unmarshal(calls[1].InputRefs, &refs))
	assert.Equal(t, "unit_tests", refs["feedback_from"])
	assert.Equal(t, tool.WorkItemID, refs["feedback_work_item_id"])
	assert.Equal(t, true, refs["resume"])
	assert.Equal(t, "implementer-fix@2", refs["prompt_ref"])

	tool, action = e.claimTool()
	e.complete(tool, contracts.ToolOutput{Outcome: contracts.OutcomeTestsPassed, ExitCode: 0, TargetCommit: "def456abc123", Command: action.Tool.Command, StartedAt: e.now, EndedAt: e.now})
	require.Len(t, e.commandsOf(execution.ID), 2)

	// The review step outputs findings: the adversary, with its count.
	review := e.claimAgent()
	e.complete(review, contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: "def456abc123", SessionID: "rev", Handoff: h2, CostUSD: f64(0.1),
		Findings: []contracts.Finding{{Severity: "minor", Title: "a"}, {Severity: "minor", Title: "b"}}})
	calls = e.executionCalls(execution.ID)
	require.Len(t, calls, 3)
	adv := calls[2]
	assert.Equal(t, "adversary", adv.Role)
	assert.Equal(t, "review", adv.StepID)
	require.NotNil(t, adv.FindingsCount)
	assert.EqualValues(t, 2, *adv.FindingsCount)
	assert.InDelta(t, 0.85, *e.sumCost(execution.ID), 1e-9)
}

func (e *implEnv) sumCost(executionID string) *float64 {
	total := 0.0
	for _, c := range e.executionCalls(executionID) {
		if c.CostUsd != nil {
			total += *c.CostUsd
		}
	}
	return &total
}

// A failed agent invocation writes its call with the metrics it sent, the
// retry of the lease is another row, and a failure without metrics (nothing
// ran) writes none. A tool that failed to run writes its command with the
// error kind as outcome.
func TestExecutionFailuresWriteTheirCalls(t *testing.T) {
	e := setupImpl(t)
	flowSvc := workflows.New(e.pool, nil, time.Now, nil)
	e.svc.SetFlows(flowSvc)
	publishV3Default(t, flowSvc)
	execution := e.execute(e.approvedStory("").ID)

	lease := e.claimAgent()
	metrics, err := json.Marshal(contracts.FailureMetrics{CostUSD: f64(1.2), DurationMS: 90000, NumTurns: intp(30), ModelsUsed: []string{"claude-haiku-5-5"},
		Estimate: &contracts.TokenEstimate{Method: contracts.TokenEstimateMethod, InputTokens: 500, OutputTokens: 80}})
	require.NoError(t, err)
	sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt, ErrorKind: "budget_exhausted", Retryable: true, Metrics: metrics}
	require.NoError(t, e.queue.Fail(e.ctx, sub))
	require.NoError(t, e.executions.FailureRecorded(e.ctx, sub, "cap"))
	require.NoError(t, e.svc.FailureRecorded(e.ctx, sub, "cap"))
	calls := e.executionCalls(execution.ID)
	require.Len(t, calls, 1)
	assert.Equal(t, "failed", calls[0].Status)
	assert.Equal(t, "budget_exhausted", calls[0].ErrorKind)
	assert.InDelta(t, 1.2, *calls[0].CostUsd, 1e-9)
	assert.EqualValues(t, 500, *calls[0].EstInputTokens)
	assert.EqualValues(t, 1, calls[0].LeaseAttempt)

	// Reported twice: still one row.
	require.NoError(t, e.svc.FailureRecorded(e.ctx, sub, "cap"))
	assert.Len(t, e.executionCalls(execution.ID), 1)

	retry := e.claimAgent()
	require.Equal(t, 2, retry.Attempt)
	e.complete(retry, contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: "abc123def456", SessionID: "s", CostUSD: f64(0.3),
		Handoff: json.RawMessage(`{"summary":"ok","commit":"abc123def456"}`)})
	calls = e.executionCalls(execution.ID)
	require.Len(t, calls, 2)
	assert.Equal(t, "succeeded", calls[1].Status)
	assert.EqualValues(t, 2, calls[1].LeaseAttempt)

	tool, action := e.claimTool()
	sub = work.FailureSubmission{WorkItemID: tool.WorkItemID, RunnerID: tool.RunnerID, Attempt: tool.Attempt, ErrorKind: "runner_error", Retryable: true}
	require.NoError(t, e.queue.Fail(e.ctx, sub))
	require.NoError(t, e.executions.FailureRecorded(e.ctx, sub, "boom"))
	require.NoError(t, e.svc.FailureRecorded(e.ctx, sub, "boom"))
	cmds := e.commandsOf(execution.ID)
	require.Len(t, cmds, 1)
	assert.Equal(t, "runner_error", cmds[0].Outcome)
	assert.Equal(t, "go test -json ./...", cmds[0].Command)
	assert.Equal(t, action.Tool.Command, []string{"go", "test", "-json", "./..."})
	assert.Nil(t, cmds[0].ExitCode)
	assert.Len(t, e.executionCalls(execution.ID), 2)
}

// The conflict resolver of an integration is a call of phase integration and
// role resolver, linked to its operation, with the model the runner reports.
func TestResolverCallIsRecorded(t *testing.T) {
	e := setupImpl(t)
	story, _ := e.readyStory()
	op, err := e.svc.PrepareIntegration(e.ctx, story.ID, "")
	require.NoError(t, err)
	lease, spec := e.claimPrepare()
	e.complete(lease, contracts.IntegrationPrepareOutput{Outcome: contracts.OutcomeConflicts, CandidateRef: spec.CandidateRef, StoryTip: "abc123def456",
		TargetTip: "m0ved0000000", Reason: "1 conflicto", Conflicts: []contracts.IntegrationConflict{{Path: "a.go", Kind: contracts.ConflictContent, Code: "UU"}}})

	lease, resolve := e.claimResolver()
	e.svc.Leased(e.ctx, lease)
	for _, c := range e.callsOf(story.ID) {
		if c.Role == "resolver" {
			assert.Equal(t, "running", c.Status, "the resolver call exists from the lease")
			assert.Equal(t, "integration", c.Phase)
			assert.Equal(t, op.ID, c.OperationID)
			assert.Empty(t, c.SkillRef)
		}
	}
	e.complete(lease, contracts.ResolveConflictsOutput{Outcome: contracts.OutcomeNeedsHuman, NeedsHuman: &contracts.NeedsHuman{Questions: []string{"Which timeout?"}},
		Model: resolve.Model, CostUSD: f64(0.4), DurationMS: i64p(2500), NumTurns: intp(5),
		Usage:    json.RawMessage(`{"input_tokens":10,"output_tokens":4}`),
		Estimate: &contracts.TokenEstimate{Method: contracts.TokenEstimateMethod, InputTokens: 12, OutputTokens: 6}})

	var calls []db.LlmCall
	for _, c := range e.callsOf(story.ID) {
		if c.Role == "resolver" {
			calls = append(calls, c)
		}
	}
	require.Len(t, calls, 1)
	c := calls[0]
	assert.Equal(t, "integration", c.Phase)
	assert.Equal(t, "resolver", c.Role)
	assert.Equal(t, op.ID, c.OperationID)
	assert.Equal(t, "resolve_conflicts", c.StepID)
	assert.Equal(t, resolve.Model, c.Model)
	assert.Equal(t, []string{resolve.Model}, c.ModelsUsed)
	assert.InDelta(t, 0.4, *c.CostUsd, 1e-9)
	assert.EqualValues(t, 10, *c.InputTokens)
	assert.EqualValues(t, 12, *c.EstInputTokens)
	require.NotNil(t, c.StepAttemptID)
	var refs map[string]any
	require.NoError(t, json.Unmarshal(c.InputRefs, &refs))
	assert.Equal(t, resolve.SessionID, refs["session_id"])
}

// A failure of an agent that sent no metrics (a runner error, an expired
// lease reported late) is still an attempt that failed: its call is written
// as the failed calls of plan, review and elaborate are, with the cost and
// the tokens NULL, the start of the attempt and the references.
func TestAgentFailureWithoutMetricsWritesAFailedCall(t *testing.T) {
	e := setupImpl(t)
	execution := e.execute(e.approvedStory("").ID)
	lease := e.claimAgent()
	e.fail(lease, "runner_error", "boom")
	calls := e.executionCalls(execution.ID)
	require.Len(t, calls, 1)
	c := calls[0]
	assert.Equal(t, "failed", c.Status)
	assert.Equal(t, "runner_error", c.ErrorKind)
	assert.Equal(t, "executor", c.Role)
	assert.Equal(t, "implementation", c.Phase)
	assert.Nil(t, c.CostUsd)
	assert.Nil(t, c.InputTokens)
	assert.Nil(t, c.EstInputTokens)
	assert.Empty(t, c.EstMethod)
	assert.Nil(t, c.FindingsCount)
	attempt := e.attemptsOf(execution.ID)[0]
	require.NotNil(t, c.StepAttemptID)
	assert.Equal(t, attempt.ID, *c.StepAttemptID)
	assert.True(t, c.StartedAt.Equal(attempt.StartedAt))
	assert.Equal(t, []string{c.Model}, c.ModelsUsed)
	var refs map[string]any
	require.NoError(t, json.Unmarshal(c.InputRefs, &refs))
	assert.EqualValues(t, 1, refs["attempt_number"])
	assert.Empty(t, e.commandsOf(execution.ID))
}

// A failed adversary is an adversary call without findings count (the count
// of a call that did not deliver is unknown, not zero), a cancelled failure
// is a cancelled call, and the failure of the resolver is a resolver call.
func TestFailedAdversaryCancelledAndResolverCalls(t *testing.T) {
	e := setupImpl(t)
	flowSvc := workflows.New(e.pool, nil, time.Now, nil)
	e.svc.SetFlows(flowSvc)
	publishV3Default(t, flowSvc)
	execution := e.execute(e.approvedStory("").ID)
	h := json.RawMessage(`{"summary":"hecho","commit":"abc123def456"}`)
	e.complete(e.claimAgent(), contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: "abc123def456", SessionID: "sess", Handoff: h})
	tool, action := e.claimTool()
	e.complete(tool, contracts.ToolOutput{Outcome: contracts.OutcomeTestsPassed, TargetCommit: "abc123def456", Command: action.Tool.Command, StartedAt: e.now, EndedAt: e.now})

	review := e.claimAgent()
	metrics, err := json.Marshal(contracts.FailureMetrics{CostUSD: f64(0.2), DurationMS: 1000, Estimate: &contracts.TokenEstimate{Method: contracts.TokenEstimateMethod, InputTokens: 7, OutputTokens: 1}})
	require.NoError(t, err)
	sub := work.FailureSubmission{WorkItemID: review.WorkItemID, RunnerID: review.RunnerID, Attempt: review.Attempt, ErrorKind: "cancelled", Retryable: true, Metrics: metrics}
	require.NoError(t, e.queue.Fail(e.ctx, sub))
	require.NoError(t, e.executions.FailureRecorded(e.ctx, sub, "stop"))
	require.NoError(t, e.svc.FailureRecorded(e.ctx, sub, "stop"))
	calls := e.executionCalls(execution.ID)
	require.Len(t, calls, 2)
	adv := calls[1]
	assert.Equal(t, "adversary", adv.Role)
	assert.Equal(t, "review", adv.StepID)
	assert.Equal(t, "cancelled", adv.Status)
	assert.Equal(t, "cancelled", adv.ErrorKind)
	assert.Nil(t, adv.FindingsCount)
	assert.InDelta(t, 0.2, *adv.CostUsd, 1e-9)
	assert.EqualValues(t, 7, *adv.EstInputTokens)

}

// The failure of the conflict resolver is a failed call of the resolver role
// in the integration phase, linked to its operation.
func TestResolverFailureWritesAFailedCall(t *testing.T) {
	e := setupImpl(t)
	story, _ := e.readyStory()
	op, err := e.svc.PrepareIntegration(e.ctx, story.ID, "")
	require.NoError(t, err)
	lease, spec := e.claimPrepare()
	e.complete(lease, contracts.IntegrationPrepareOutput{Outcome: contracts.OutcomeConflicts, CandidateRef: spec.CandidateRef, StoryTip: "abc123def456",
		TargetTip: "m0ved0000000", Reason: "1 conflicto", Conflicts: []contracts.IntegrationConflict{{Path: "a.go", Kind: contracts.ConflictContent, Code: "UU"}}})
	rl, _ := e.claimResolver()
	e.svc.Leased(e.ctx, rl)
	metrics, err := json.Marshal(contracts.FailureMetrics{CostUSD: f64(0.9), DurationMS: 5000, NumTurns: intp(9), ModelsUsed: []string{"claude-sonnet-5-5"}})
	require.NoError(t, err)
	sub := work.FailureSubmission{WorkItemID: rl.WorkItemID, RunnerID: rl.RunnerID, Attempt: rl.Attempt, ErrorKind: "time_limit", Retryable: true, Metrics: metrics}
	require.NoError(t, e.queue.Fail(e.ctx, sub))
	require.NoError(t, e.executions.FailureRecorded(e.ctx, sub, "late"))
	require.NoError(t, e.svc.FailureRecorded(e.ctx, sub, "late"))
	var resolver []db.LlmCall
	for _, c := range e.callsOf(story.ID) {
		if c.Role == "resolver" {
			resolver = append(resolver, c)
		}
	}
	require.Len(t, resolver, 1)
	assert.Equal(t, "failed", resolver[0].Status)
	assert.Equal(t, "time_limit", resolver[0].ErrorKind)
	assert.Equal(t, "integration", resolver[0].Phase)
	assert.Equal(t, op.ID, resolver[0].OperationID)
	assert.Equal(t, []string{"claude-sonnet-5-5"}, resolver[0].ModelsUsed)
	assert.InDelta(t, 0.9, *resolver[0].CostUsd, 1e-9)
	assert.EqualValues(t, 9, *resolver[0].NumTurns)
}

// A tool of the gate of an integration keeps the operation in its command: the
// row is written from the execution the circuit records, here one of the gate.
func TestIntegrationToolCommandKeepsItsOperation(t *testing.T) {
	e := setupImpl(t)
	execution := e.execute(e.approvedStory("").ID)
	e.claimAgent()
	a := e.attemptsOf(execution.ID)[0]
	ex := contracts.AttemptView{WorkItemID: a.WorkItemID, StepID: "tests", Operation: "IO-9", Kind: "tool"}
	out, err := json.Marshal(contracts.ToolOutput{Outcome: contracts.OutcomeTestsFailed, Classification: "build", ExitCode: 127, TargetCommit: "m1",
		Command: []string{"go", "test", "./..."}, StartedAt: e.now, EndedAt: e.now})
	require.NoError(t, err)
	q := db.New(e.pool)
	view := contracts.ExecutionView{ID: execution.ID, StoryID: execution.StoryID}
	require.NoError(t, planning.RecordCommandRun(e.ctx, q, view, ex, a, nil, out, nil, e.now))
	require.NoError(t, planning.RecordCommandRun(e.ctx, q, view, ex, a, nil, out, nil, e.now), "again")
	cmds := e.commandsOf(execution.ID)
	require.Len(t, cmds, 1)
	assert.Equal(t, "IO-9", cmds[0].OperationID)
	assert.Equal(t, "tests", cmds[0].StepID)
	assert.Equal(t, "build", cmds[0].Classification)
	assert.EqualValues(t, 127, *cmds[0].ExitCode)
	assert.Equal(t, "go test ./...", cmds[0].Command)
}

// The role of an execution comes from the pinned flow; whatever the flow
// cannot say (no flow, an unreadable definition, a step it does not have, a
// tool) is an executor, and the resolver is known by its kind.
func TestStepRole(t *testing.T) {
	flow := func(def string) *contracts.FlowRef {
		return &contracts.FlowRef{FlowID: "F", Definition: json.RawMessage(def)}
	}
	pinned := flow(`{"schema_version": 3, "policy": "development",
	  "checks": {"unit-tests": {"type": "unit", "scope": "unit", "required": true},
	             "review": {"type": "review", "scope": "unit", "required": true}},
	  "unit": [{"id": "implement", "kind": "agent", "prompt": "implementer@1", "session": "unit"},
	           {"id": "unit_tests", "kind": "tool", "tool": "unit-tests", "after": ["implement"], "check": "unit-tests"},
	           {"id": "review", "kind": "agent", "prompt": "implementer@1", "output": "findings", "after": ["unit_tests"], "check": "review"}],
	  "final": [{"id": "integrate", "kind": "integrate"}],
	  "tools": {"unit-tests": {"command": "go test ./...", "evaluator": "go-test-json"}}}`)
	for _, tc := range []struct {
		name, kind, step, want string
		flow                   *contracts.FlowRef
	}{
		{"adversary", "agent", "review", "adversary", pinned},
		{"executor", "agent", "implement", "executor", pinned},
		{"a step the flow does not have", "agent", "legacy_fix", "executor", pinned},
		{"no pinned flow", "agent", "review", "executor", nil},
		{"empty definition", "agent", "review", "executor", &contracts.FlowRef{FlowID: "F"}},
		{"unparsable definition", "agent", "review", "executor", flow(`{"schema_version": `)},
		{"definition with unknown fields", "agent", "review", "executor", flow(`{"nope": true}`)},
		{"a tool is not an adversary", "tool", "unit_tests", "executor", pinned},
		{"resolver by kind, with a flow", contracts.KindResolveConflicts, "resolve_conflicts", "resolver", pinned},
		{"reporter by kind", contracts.KindTaskReport, "task_report", "reporter", pinned},
		{"reporter by kind, without a flow", contracts.KindTaskReport, "task_report", "reporter", nil},
		{"resolver by kind, without one", contracts.KindResolveConflicts, "resolve_conflicts", "resolver", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, planning.StepRole(tc.flow, tc.kind, tc.step))
		})
	}
}

// A failure submitted without its attempt number (the queue accepts 0) is
// the failure of the lease the item holds: its call and its command are
// written all the same.
func TestFailureWithoutAttemptNumberIsRecorded(t *testing.T) {
	e := setupImpl(t)
	flowSvc := workflows.New(e.pool, nil, time.Now, nil)
	e.svc.SetFlows(flowSvc)
	publishV3Default(t, flowSvc)
	execution := e.execute(e.approvedStory("").ID)

	lease := e.claimAgent()
	metrics, err := json.Marshal(contracts.FailureMetrics{CostUSD: f64(0.7), DurationMS: 100})
	require.NoError(t, err)
	sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, ErrorKind: "budget_exhausted", Retryable: true, Metrics: metrics}
	require.NoError(t, e.queue.Fail(e.ctx, sub))
	require.NoError(t, e.executions.FailureRecorded(e.ctx, sub, "cap"))
	require.NoError(t, e.svc.FailureRecorded(e.ctx, sub, "cap"))
	calls := e.executionCalls(execution.ID)
	require.Len(t, calls, 1)
	assert.EqualValues(t, lease.Attempt, calls[0].LeaseAttempt)
	assert.Equal(t, "failed", calls[0].Status)
	assert.InDelta(t, 0.7, *calls[0].CostUsd, 1e-9)

	retry := e.claimAgent()
	e.complete(retry, contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: "abc123def456", SessionID: "s",
		Handoff: json.RawMessage(`{"summary":"ok","commit":"abc123def456"}`)})
	tool, _ := e.claimTool()
	sub = work.FailureSubmission{WorkItemID: tool.WorkItemID, RunnerID: tool.RunnerID, ErrorKind: "runner_error", Retryable: true}
	require.NoError(t, e.queue.Fail(e.ctx, sub))
	require.NoError(t, e.executions.FailureRecorded(e.ctx, sub, "boom"))
	require.NoError(t, e.svc.FailureRecorded(e.ctx, sub, "boom"))
	cmds := e.commandsOf(execution.ID)
	require.Len(t, cmds, 1)
	assert.EqualValues(t, tool.Attempt, cmds[0].LeaseAttempt)
	assert.Equal(t, "runner_error", cmds[0].Outcome)
}

// An output the server cannot read does not drop the execution: the call is
// kept without metrics and the command without result.
func TestUnreadableOutputKeepsTheRow(t *testing.T) {
	e := setupImpl(t)
	flowSvc := workflows.New(e.pool, nil, time.Now, nil)
	e.svc.SetFlows(flowSvc)
	publishV3Default(t, flowSvc)
	execution := e.execute(e.approvedStory("").ID)

	lease := e.claimAgent()
	require.NoError(t, e.svc.ResultAccepted(e.ctx, lease.WorkItemID, json.RawMessage(`"not an object"`)))
	calls := e.executionCalls(execution.ID)
	require.Len(t, calls, 1)
	assert.Equal(t, "succeeded", calls[0].Status)
	assert.Nil(t, calls[0].CostUsd)
	assert.Nil(t, calls[0].EstInputTokens)

}

// The same for the command of a tool.
func TestUnreadableToolOutputKeepsTheCommand(t *testing.T) {
	e := setupImpl(t)
	flowSvc := workflows.New(e.pool, nil, time.Now, nil)
	e.svc.SetFlows(flowSvc)
	publishV3Default(t, flowSvc)
	execution := e.execute(e.approvedStory("").ID)
	e.complete(e.claimAgent(), contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: "abc123def456", SessionID: "s",
		Handoff: json.RawMessage(`{"summary":"ok","commit":"abc123def456"}`)})
	tool, _ := e.claimTool()
	require.NoError(t, e.svc.ResultAccepted(e.ctx, tool.WorkItemID, json.RawMessage(`[1]`)))
	cmds := e.commandsOf(execution.ID)
	require.Len(t, cmds, 1)
	assert.Equal(t, "unreadable_output", cmds[0].Outcome)
	assert.Nil(t, cmds[0].ExitCode)
}

// executionAtReview starts the task of an approved idea under the default flow
// and leaves its executor delivered and its tests green, so that the next
// agent to claim is the adversary.
func (e *implEnv) executionAtReview() contracts.ExecutionView {
	e.t.Helper()
	flowSvc := workflows.New(e.pool, nil, time.Now, nil)
	e.svc.SetFlows(flowSvc)
	publishV3Default(e.t, flowSvc)
	execution := e.execute(e.approvedStory("").ID)
	h := json.RawMessage(`{"summary":"hecho","commit":"abc123def456"}`)
	e.complete(e.claimAgent(), contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: "abc123def456", SessionID: "sess", Handoff: h})
	tool, action := e.claimTool()
	e.complete(tool, contracts.ToolOutput{Outcome: contracts.OutcomeTestsPassed, TargetCommit: "abc123def456", Command: action.Tool.Command, StartedAt: e.now, EndedAt: e.now})
	return execution
}

// The call of an agent step exists, running, from the lease: with its run,
// its attempt, the prompt it was sent and, for the adversary, the skill. The
// result closes that same row and says how the call reached the provider.
func TestExecutionCallIsRunningFromTheLease(t *testing.T) {
	e := setupImpl(t)
	execution := e.executionAtReview()
	calls := e.executionCalls(execution.ID)
	require.Len(t, calls, 1)
	assert.Equal(t, "", calls[0].SkillRef, "only the adversary carries a skill until a runner confirms its instructions")

	review := e.claimAgent()
	calls = e.executionCalls(execution.ID)
	require.Len(t, calls, 2)
	adv := calls[1]
	assert.Equal(t, "running", adv.Status)
	assert.Equal(t, "adversary", adv.Role)
	assert.Nil(t, adv.EndedAt)
	assert.Nil(t, adv.CostUsd)
	require.NotNil(t, adv.RunID)
	require.NotNil(t, adv.StepAttemptID)
	assert.Equal(t, e.attemptsOf(execution.ID)[2].ID, *adv.StepAttemptID)
	assert.NotEmpty(t, adv.PromptRef)
	assert.Equal(t, adv.PromptRef, adv.SkillRef)
	var src map[string]any
	require.NoError(t, json.Unmarshal(adv.SourceRef, &src))
	assert.Equal(t, "plan", src["kind"])
	assert.Equal(t, true, src["sent"])

	// A second notification of the same lease keeps the one row.
	e.svc.Leased(e.ctx, review)
	require.Len(t, e.executionCalls(execution.ID), 2)

	h := json.RawMessage(`{"summary":"hecho","commit":"abc123def456"}`)
	e.complete(review, contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: "abc123def456", SessionID: "rev", Handoff: h, CostUSD: f64(0.1),
		Findings:   []contracts.Finding{{Severity: "minor", Title: "a"}},
		Invocation: &contracts.Invocation{Family: "claude", SessionID: "rev", PromptSent: contracts.PromptSentFull}})
	calls = e.executionCalls(execution.ID)
	require.Len(t, calls, 2)
	closed := calls[1]
	assert.Equal(t, adv.ID, closed.ID, "the result closes the row the lease opened")
	assert.Equal(t, "succeeded", closed.Status)
	require.NotNil(t, closed.EndedAt)
	assert.Equal(t, "rev", closed.AgentSessionID)
	assert.False(t, closed.Resumed)
	assert.Equal(t, "full", closed.PromptSent)
	assert.Equal(t, adv.SkillRef, closed.SkillRef)
	assert.EqualValues(t, 1, *closed.FindingsCount)
}

// A correction resumes the session of the executor: its call continues that
// call and, with the Invocation, says it resumed and sent only the delta. If
// the runner fell back to a new session it continues nothing.
func TestExecutionCorrectionCallLinksToTheCallItContinues(t *testing.T) {
	e := setupImpl(t)
	flowSvc := workflows.New(e.pool, nil, time.Now, nil)
	e.svc.SetFlows(flowSvc)
	publishV3Default(t, flowSvc)
	execution := e.execute(e.approvedStory("").ID)
	h := json.RawMessage(`{"summary":"hecho","commit":"abc123def456"}`)
	first := e.claimAgent()
	e.complete(first, contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: "abc123def456", SessionID: "sess", Handoff: h})
	tool, action := e.claimTool()
	e.complete(tool, contracts.ToolOutput{Outcome: contracts.OutcomeTestsFailed, ExitCode: 1, TargetCommit: "abc123def456", Command: action.Tool.Command, StartedAt: e.now, EndedAt: e.now})

	fix := e.claimAgent()
	calls := e.executionCalls(execution.ID)
	require.Len(t, calls, 2)
	running := calls[1]
	assert.Equal(t, "running", running.Status)
	assert.Equal(t, "sess", running.AgentSessionID)
	require.NotNil(t, running.PreviousCallID, "a correction continues the call of its session")
	assert.Equal(t, calls[0].ID, *running.PreviousCallID)
	assert.Equal(t, "implementer-fix@2", running.PromptRef)
	assert.Equal(t, "", running.SkillRef)

	var correction contracts.RunnerAction
	require.NoError(t, json.Unmarshal(fix.Payload, &correction))
	sent := correction.Agent.Instructions
	require.NotNil(t, sent)
	require.Len(t, sent.Skills, 2, "the skill of the step and the one of its correction")
	assert.Equal(t, []string{"implementer@1", "implementer-fix@2"}, []string{sent.Skills[0].Ref, sent.Skills[1].Ref})

	e.complete(fix, contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: "def456abc123", SessionID: "sess", Handoff: h,
		InstructionsSha256: sent.Sha256(),
		Invocation:         &contracts.Invocation{Family: "claude", SessionID: "sess", RequestedResume: true, Resumed: true, PromptSent: contracts.PromptSentDelta}})
	calls = e.executionCalls(execution.ID)
	require.Len(t, calls, 2)
	assert.Equal(t, "succeeded", calls[1].Status)
	assert.Equal(t, "implementer@1,implementer-fix@2", calls[1].SkillRef)
	assert.True(t, calls[1].Resumed)
	assert.Equal(t, "delta", calls[1].PromptSent)
	require.NotNil(t, calls[1].PreviousCallID)
	assert.Equal(t, calls[0].ID, *calls[1].PreviousCallID)
	var src map[string]any
	require.NoError(t, json.Unmarshal(calls[1].SourceRef, &src))
	assert.Equal(t, false, src["sent"], "a resumed session already had the plan")

	// The next correction falls back to a new session: nothing continues.
	tool, action = e.claimTool()
	e.complete(tool, contracts.ToolOutput{Outcome: contracts.OutcomeTestsFailed, ExitCode: 1, TargetCommit: "def456abc123", Command: action.Tool.Command, StartedAt: e.now, EndedAt: e.now})
	again := e.claimAgent()
	e.complete(again, contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: "fedcba987654", SessionID: "other", Handoff: h,
		Invocation: &contracts.Invocation{Family: "claude", SessionID: "other", RequestedResume: true, Fallback: true, FallbackReason: "session lost", PromptSent: contracts.PromptSentFull}})
	calls = e.executionCalls(execution.ID)
	require.Len(t, calls, 3)
	assert.True(t, calls[2].Fallback)
	assert.False(t, calls[2].Resumed)
	assert.Equal(t, "full", calls[2].PromptSent)
	assert.Nil(t, calls[2].PreviousCallID)
}

// A lease that expires leaves its call running; the next lease of the work
// item closes it as lost and opens its own, so there is one running call.
func TestExecutionCallOfAnExpiredLeaseIsClosedByTheNextLease(t *testing.T) {
	e := setupImpl(t)
	execution := e.execute(e.approvedStory("").ID)
	lease := e.claimAgent()
	require.Equal(t, "running", e.executionCalls(execution.ID)[0].Status)

	_, err := e.pool.Exec(e.ctx, `UPDATE work_items SET lease_expires_at = now() - interval '1 minute' WHERE id = $1`, lease.WorkItemID)
	require.NoError(t, err)
	next := e.claimAgent()
	require.Equal(t, lease.WorkItemID, next.WorkItemID)
	require.Greater(t, next.Attempt, lease.Attempt)
	calls := e.executionCalls(execution.ID)
	require.Len(t, calls, 2)
	assert.Equal(t, "failed", calls[0].Status)
	assert.Equal(t, "lease_lost", calls[0].ErrorKind)
	require.NotNil(t, calls[0].EndedAt)
	assert.Equal(t, "running", calls[1].Status)
	assert.EqualValues(t, next.Attempt, calls[1].LeaseAttempt)
	// The retry resumes the session of the attempt that was lost: it continues that call.
	require.NotNil(t, calls[1].PreviousCallID)
	assert.Equal(t, calls[0].ID, *calls[1].PreviousCallID)
	require.NotNil(t, calls[0].StepAttemptID)
}

// A runner that stops reporting leaves no running call behind: the task
// that the reconciler fails for lack of a heartbeat closes it as lost.
func TestExecutionCallOfASilentRunnerIsClosedWithTheExecution(t *testing.T) {
	e := setupImpl(t)
	execution := e.execute(e.approvedStory("").ID)
	lease := e.claimAgent()
	require.Equal(t, "running", e.executionCalls(execution.ID)[0].Status)

	e.now = lease.ExpiresAt.Add(10 * time.Minute)
	require.NoError(t, e.svc.Reconcile(e.ctx))
	calls := e.executionCalls(execution.ID)
	require.Len(t, calls, 1)
	assert.Equal(t, "failed", calls[0].Status)
	assert.Equal(t, "lease_lost", calls[0].ErrorKind)
	require.NotNil(t, calls[0].EndedAt)
}

// A step the user cancelled that its runner never reported ends cancelled.
func TestExecutionCallOfACancelledStepIsClosedAsCancelled(t *testing.T) {
	e := setupImpl(t)
	story := e.approvedStory("")
	execution := e.execute(story.ID)
	lease := e.claimAgent()
	require.Equal(t, "running", e.executionCalls(execution.ID)[0].Status)

	require.NoError(t, e.svc.CancelRun(e.ctx, e.get(story.ID).LastRunID))
	// The runner is gone: nothing reports, the task ends by the reconciler.
	e.now = lease.ExpiresAt.Add(10 * time.Minute)
	require.NoError(t, e.svc.Reconcile(e.ctx))
	calls := e.executionCalls(execution.ID)
	require.Len(t, calls, 1)
	assert.Equal(t, "cancelled", calls[0].Status)
	assert.Equal(t, "cancelled", calls[0].ErrorKind)
	require.NotNil(t, calls[0].EndedAt)
}

// The call of the conflict resolver exists, running, from the lease, with its
// prompt and no skill (only the adversary has one), and the result closes that
// same row with how the Invocation says it reached the provider. A retry
// resumes the session of the attempt that was lost and continues its call; one
// that fell back to a new session continues nothing.
func TestResolverCallIsClosedInPlaceWithItsInvocation(t *testing.T) {
	e := setupImpl(t)
	story, _ := e.readyStory()
	op, err := e.svc.PrepareIntegration(e.ctx, story.ID, "")
	require.NoError(t, err)
	lease, spec := e.claimPrepare()
	e.complete(lease, contracts.IntegrationPrepareOutput{Outcome: contracts.OutcomeConflicts, CandidateRef: spec.CandidateRef, StoryTip: "abc123def456",
		TargetTip: "m0ved0000000", Reason: "1 conflicto", Conflicts: []contracts.IntegrationConflict{{Path: "a.go", Kind: contracts.ConflictContent, Code: "UU"}}})
	resolverCalls := func() []db.LlmCall {
		var out []db.LlmCall
		for _, c := range e.callsOf(story.ID) {
			if c.Role == "resolver" {
				out = append(out, c)
			}
		}
		return out
	}
	expire := func(l *work.Lease) {
		_, err := e.pool.Exec(e.ctx, `UPDATE work_items SET lease_expires_at = now() - interval '1 minute' WHERE id = $1`, l.WorkItemID)
		require.NoError(t, err)
	}

	first, resolve := e.claimResolver()
	e.svc.Leased(e.ctx, first)
	calls := resolverCalls()
	require.Len(t, calls, 1)
	running := calls[0]
	assert.Equal(t, "running", running.Status)
	assert.Equal(t, op.ID, running.OperationID)
	assert.Equal(t, "integration", running.Phase)
	assert.Equal(t, resolve.PromptRef, running.PromptRef, "the call carries the prompt its action pinned")
	assert.Empty(t, running.SkillRef)
	assert.Equal(t, resolve.SessionID, running.AgentSessionID)
	require.NotNil(t, running.RunID)
	require.NotNil(t, running.StepAttemptID)

	// The first attempt is lost; the second resumes the session and says so.
	expire(first)
	second, _ := e.claimResolver()
	e.svc.Leased(e.ctx, second)
	require.Equal(t, first.WorkItemID, second.WorkItemID)
	calls = resolverCalls()
	require.Len(t, calls, 2)
	assert.Equal(t, "failed", calls[0].Status)
	assert.Equal(t, "lease_lost", calls[0].ErrorKind)
	require.NotNil(t, calls[1].PreviousCallID, "a retry continues the call of the attempt before")
	assert.Equal(t, calls[0].ID, *calls[1].PreviousCallID)
	e.complete(second, contracts.ResolveConflictsOutput{Outcome: contracts.OutcomeNeedsHuman, NeedsHuman: &contracts.NeedsHuman{Questions: []string{"Which timeout?"}},
		Model: resolve.Model, SessionID: resolve.SessionID, CostUSD: f64(0.2),
		Invocation: &contracts.Invocation{Family: "claude", SessionID: resolve.SessionID, RequestedResume: true, Resumed: true, PromptSent: contracts.PromptSentDelta}})
	calls = resolverCalls()
	require.Len(t, calls, 2)
	closed := calls[1]
	assert.Equal(t, "succeeded", closed.Status)
	assert.True(t, closed.Resumed)
	assert.False(t, closed.Fallback)
	assert.Equal(t, "delta", closed.PromptSent)
	assert.Equal(t, resolve.SessionID, closed.AgentSessionID)
	require.NotNil(t, closed.PreviousCallID)
	assert.Equal(t, calls[0].ID, *closed.PreviousCallID)
	var src map[string]any
	require.NoError(t, json.Unmarshal(closed.SourceRef, &src))
	assert.Equal(t, false, src["sent"], "a resumed session already had the source")

	// A person decides and the resolver runs again in a new work item. Its first
	// attempt is lost, and the retry could not resume the session: it opens a
	// new one with the whole prompt.
	_, err = e.svc.RespondIntegration(e.ctx, story.ID, op.ID, contracts.IntegrationResponse{Decision: contracts.ResolutionRetry, Note: "x", By: "ana"})
	require.NoError(t, err)
	third, _ := e.claimResolver()
	e.svc.Leased(e.ctx, third)
	require.NotEqual(t, first.WorkItemID, third.WorkItemID)
	expire(third)
	fourth, _ := e.claimResolver()
	e.svc.Leased(e.ctx, fourth)
	require.Equal(t, third.WorkItemID, fourth.WorkItemID)
	running = resolverCalls()[3]
	assert.Equal(t, "running", running.Status)
	require.NotNil(t, running.PreviousCallID, "it asked to resume the session of the attempt before")
	e.complete(fourth, contracts.ResolveConflictsOutput{Outcome: contracts.OutcomeNeedsHuman, NeedsHuman: &contracts.NeedsHuman{Questions: []string{"And now?"}},
		Model: resolve.Model, SessionID: "other-session", CostUSD: f64(0.3),
		Invocation: &contracts.Invocation{Family: "claude", SessionID: "other-session", RequestedResume: true, Fallback: true, FallbackReason: "session lost", PromptSent: contracts.PromptSentFull}})
	calls = resolverCalls()
	require.Len(t, calls, 4)
	fell := calls[3]
	assert.Equal(t, running.ID, fell.ID, "the same row is closed")
	assert.Equal(t, "succeeded", fell.Status)
	assert.True(t, fell.Fallback)
	assert.False(t, fell.Resumed)
	assert.Equal(t, "full", fell.PromptSent)
	assert.Equal(t, "other-session", fell.AgentSessionID)
	assert.Nil(t, fell.PreviousCallID, "a fallback continues nothing")
}

// The call of the Task reporter is a call of phase implementation and role
// reporter that carries the skill it ran with.
func TestTaskReportCallFacts(t *testing.T) {
	ex := contracts.AttemptView{Kind: contracts.KindTaskReport, StepID: "task_report", Task: "api"}
	action := contracts.RunnerAction{TaskReport: &contracts.TaskReportSpec{Model: "claude-haiku-5-5", SessionID: "s1", PromptRef: "task-reporter@1", PromptSha256: "abc"}}
	role, phase, model, promptRef, skillRef := planning.ExecutionFacts(ex, db.StepAttempt{LeaseAttempt: 1}, action)
	assert.Equal(t, "reporter", role)
	assert.Equal(t, "implementation", phase)
	assert.Equal(t, "claude-haiku-5-5", model)
	assert.Equal(t, "task-reporter@1", promptRef)
	assert.Equal(t, "task-reporter@1", skillRef)
}

// The report of a Task is stored apart from the final report of the run,
// with its Task, once even if the result is stored twice, and the list of
// reports tells them apart.
func TestTaskReportIsStoredWithItsTask(t *testing.T) {
	e := setupImpl(t)
	story, execution := e.readyStory()
	out, err := json.Marshal(contracts.TaskReportOutput{Outcome: contracts.OutcomeReported, ReportMD: " # API\n\nlisto "})
	require.NoError(t, err)
	require.NoError(t, e.svc.RecordTaskReport(e.ctx, execution, "api", out))
	require.NoError(t, e.svc.RecordTaskReport(e.ctx, execution, "api", out))
	require.NoError(t, e.svc.RecordTaskReport(e.ctx, execution, "api", []byte(`{"report_md":"  "}`)))

	reports, err := e.svc.ListReports(e.ctx, story.ID)
	require.NoError(t, err)
	var tasks []contracts.ImplementationReportView
	for _, r := range reports {
		if r.TaskID != "" {
			tasks = append(tasks, r)
		}
	}
	require.Len(t, tasks, 1, "stored once, and an empty report is not stored")
	assert.Equal(t, "api", tasks[0].TaskID)
	assert.Equal(t, "# API\n\nlisto", tasks[0].ContentMD)
	assert.Equal(t, contracts.ReportDelivered, tasks[0].Outcome)
}

// Only the result the circuit took as the report of a Task is one to store:
// not a late one of a superseded execution, nor one of an earlier call.
func TestOnlyAnAppliedTaskReportIsStored(t *testing.T) {
	out := json.RawMessage(`{"outcome":"reported","report_md":" listo "}`)
	first := contracts.AttemptView{WorkItemID: "R-1", Kind: contracts.KindTaskReport, Task: "api"}
	other := contracts.AttemptView{WorkItemID: "R-2", Kind: contracts.KindTaskReport, Task: "web"}
	view := func(status, md string, attempts ...contracts.AttemptView) contracts.ExecutionView {
		return contracts.ExecutionView{Attempts: attempts, ParentTasks: []contracts.ExecutionParentTask{
			{ID: "api", ReportStatus: status, ReportMD: md}, {ID: "web", ReportStatus: contracts.TaskReportRunning}}}
	}

	assert.True(t, planning.ReportApplied(view(contracts.TaskReportDone, "listo", first, other), first, out),
		"the later report of another Task does not matter")
	assert.False(t, planning.ReportApplied(view(contracts.TaskReportFailed, "provisional", first), first, out), "superseded")
	retry := contracts.AttemptView{WorkItemID: "R-3", Kind: contracts.KindTaskReport, Task: "api"}
	assert.False(t, planning.ReportApplied(view(contracts.TaskReportDone, "listo", first, retry), first, out), "an earlier call")
	assert.False(t, planning.ReportApplied(view(contracts.TaskReportDone, "otro", first), first, out), "another text")
}

// reportRun is an execution driven to the merge of its Task "api", split into
// two Subtasks: the report of the Task is queued.
type reportRun struct {
	e         *implEnv
	story     contracts.StoryView
	execution contracts.ExecutionView
	caps      []string
}

// claim leases the next action as the runner would and checks its kind.
func (r *reportRun) claim(kind string) (*work.Lease, contracts.RunnerAction) {
	r.e.t.Helper()
	lease, err := r.e.queue.ClaimFor(r.e.ctx, "runner-1", r.caps)
	require.NoError(r.e.t, err)
	require.Equal(r.e.t, kind, lease.Kind, lease.WorkItemID)
	r.e.svc.Leased(r.e.ctx, lease)
	var action contracts.RunnerAction
	require.NoError(r.e.t, json.Unmarshal(lease.Payload, &action))
	return lease, action
}

// next claims the next action, checks its kind and completes it.
func (r *reportRun) next(kind string, output func(contracts.RunnerAction) any) {
	r.e.t.Helper()
	lease, action := r.claim(kind)
	r.e.complete(lease, output(action))
}

// taskReports are the reports of Tasks stored for the story.
func (r *reportRun) taskReports() []string {
	r.e.t.Helper()
	reports, err := r.e.svc.ListReports(r.e.ctx, r.story.ID)
	require.NoError(r.e.t, err)
	var stored []string
	for _, rep := range reports {
		if rep.TaskID != "" {
			stored = append(stored, rep.TaskID+": "+rep.ContentMD)
		}
	}
	return stored
}

// mergedAPITask executes a plan with the Task "api", followed by the Tasks of
// after, and takes it up to its merge into the story.
func mergedAPITask(t *testing.T, after ...contracts.PlanTask) *reportRun {
	t.Helper()
	e := setupImpl(t)
	r := &reportRun{e: e, caps: append([]string{contracts.CapabilityTaskBranches, contracts.CapabilityAgileV1,
		contracts.ModelCapability(contracts.CapabilityPlanClaude, "claude-haiku-5-5")}, publishCaps...)}
	e.svc.RunnerSeen(e.ctx, "runner-1", r.caps, nil)
	story, err := e.svc.CreateStory(e.ctx, contracts.CreateStoryRequest{Body: "Add an API.", SpaceID: e.codeNotebook("api", "main"), MaxRounds: 5})
	require.NoError(t, err)
	r.story = story
	_, err = e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	planLease, _ := e.claim(contracts.KindPlan)
	plan := planOutput("s1", contracts.PlanReady)
	plan.Result.Tasks = append([]contracts.PlanTask{withSubtasks("api",
		planning.ScoredTask("api_a", 0, 0, 0, 0, "R0"), planning.ScoredTask("api_b", 0, 0, 0, 0, "R0"))}, after...)
	e.publish(planLease, plan)
	require.NoError(t, e.svc.Approve(e.ctx, story.ID, 1))
	r.execution = e.execute(story.ID)

	r.next(contracts.KindCreateTaskBranch, func(a contracts.RunnerAction) any {
		return contracts.CreateTaskBranchOutput{
			StoryBranch: &contracts.StoryBranchCreated{Name: r.execution.Branch, Target: "main", BaseSHA: "0123456789ab"},
			Outcome:     contracts.OutcomeCreated, Branch: a.CreateTaskBranch.Branch, BaseSHA: "0123456789ab", Tip: "0123456789ab", StoryTip: "0123456789ab"}
	})
	tip := "0123456789ab"
	for i, squash := range []string{"5ba5bed5ba5b", "5ec0ndsqua5h"} {
		commit := fmt.Sprintf("c0mm1t%06d", i)
		r.next("agent", func(contracts.RunnerAction) any {
			return contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: commit, SessionID: "sess", TaskBase: tip,
				Handoff:    json.RawMessage(`{"summary":"done","commit":"` + commit + `"}`),
				TaskBranch: &contracts.TaskBranchCreated{Name: fmt.Sprintf("agent_2026101508000%d", i), BaseSHA: tip}}
		})
		r.next(contracts.KindPublishTask, func(contracts.RunnerAction) any {
			return contracts.PublishTaskOutput{Outcome: contracts.OutcomePrepared, Candidate: squash, CandidateTree: "7ree", SourceTree: "7ree", StoryTip: tip}
		})
		r.next(contracts.KindPublishTask, func(contracts.RunnerAction) any {
			return contracts.PublishTaskOutput{Outcome: contracts.OutcomePublished, Candidate: squash, CandidateTree: "7ree", SourceTree: "7ree", StoryTip: squash}
		})
		tip = squash
	}
	merged := contracts.MergeTaskOutput{Outcome: contracts.OutcomePrepared, Checkpoint: contracts.CheckpointCandidateCreated,
		Candidate: "m3rge0000000", CandidateTree: "7ree", SourceTree: "7ree", StoryTip: "0123456789ab"}
	r.next(contracts.KindMergeTask, func(contracts.RunnerAction) any { return merged })
	r.next(contracts.KindMergeTask, func(contracts.RunnerAction) any {
		merged.Outcome, merged.Checkpoint, merged.StoryTip = contracts.OutcomeMerged, contracts.CheckpointCompleted, merged.Candidate
		return merged
	})
	return r
}

// Through the real circuit and service, told of each result in the order of
// the server, the report of a Task split into Subtasks is stored once the
// circuit applies it.
func TestTheAppliedTaskReportIsStoredEndToEnd(t *testing.T) {
	r := mergedAPITask(t)
	r.next(contracts.KindTaskReport, func(contracts.RunnerAction) any {
		return contracts.TaskReportOutput{Outcome: contracts.OutcomeReported, ReportMD: "# API\n\nlisto"}
	})
	assert.Equal(t, []string{"api: # API\n\nlisto"}, r.taskReports())
}

// A report a runner holds when its execution is superseded may still be
// delivered: the circuit ignores it, so its call is recorded but no report of
// the Task is stored.
func TestALateTaskReportOfASupersededExecutionIsNotStored(t *testing.T) {
	r := mergedAPITask(t, planTask("cli", "Add the CLI"))
	e := r.e
	report, _ := r.claim(contracts.KindTaskReport)

	// The next Task asks for a redesign; the new plan restarts the story.
	agent, _ := r.claim("agent")
	e.redesign(agent)
	_, err := e.svc.AcceptRedesign(e.ctx, r.execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionRestart})
	require.NoError(t, err)
	planLease, _ := e.claim(contracts.KindPlan)
	plan := planOutput("s1", contracts.PlanReady)
	plan.Result.Tasks = []contracts.PlanTask{planTask("cli", "Add the CLI")}
	e.publish(planLease, plan)
	e.now = e.now.Add(time.Second)
	require.NoError(t, e.svc.Approve(e.ctx, r.story.ID, 2))
	old, err := e.executions.Get(e.ctx, r.execution.ID)
	require.NoError(t, err)
	require.Equal(t, contracts.ExecutionSuperseded, old.Status)

	e.complete(report, contracts.TaskReportOutput{Outcome: contracts.OutcomeReported, ReportMD: "# API\n\ntarde"})

	old, err = e.executions.Get(e.ctx, r.execution.ID)
	require.NoError(t, err)
	require.Len(t, old.ParentTasks, 1)
	assert.Equal(t, contracts.TaskReportFailed, old.ParentTasks[0].ReportStatus)
	var calls []string
	for _, c := range e.executionCalls(r.execution.ID) {
		if c.Role == "reporter" {
			calls = append(calls, c.WorkItemID+" "+c.Status)
		}
	}
	assert.Equal(t, []string{report.WorkItemID + " succeeded"}, calls)
	assert.Empty(t, r.taskReports())
}
