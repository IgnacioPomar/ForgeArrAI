package planning_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/flows"
	"dor/internal/planning"
	"dor/internal/store/db"
	"dor/internal/work"
	"dor/pkg/contracts"
)

func (e *implEnv) commandsOf(taskID string) []db.CommandRun {
	e.t.Helper()
	rows, err := db.New(e.pool).ListCommandRunsByTask(e.ctx, taskID)
	require.NoError(e.t, err)
	return rows
}

func (e *implEnv) taskCalls(taskID string) []db.LlmCall {
	e.t.Helper()
	rows, err := db.New(e.pool).ListLLMCallsByTask(e.ctx, taskID)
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
func TestTaskExecutionsWriteTheirCalls(t *testing.T) {
	e := setupImpl(t)
	flowSvc := flows.New(e.pool, nil, time.Now, nil)
	e.svc.SetFlows(flowSvc)
	publishV3Default(t, flowSvc)
	task := e.execute(e.approvedIdea("").ID)
	h := json.RawMessage(`{"summary":"hecho","commit":"abc123def456"}`)

	lease := e.claimAgent()
	e.complete(lease, contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: "abc123def456", SessionID: "sess", Handoff: h,
		CostUSD: f64(0.5), DurationMS: i64p(4000), NumTurns: intp(7), ModelsUsed: []string{"claude-haiku-5-5"},
		Usage:    json.RawMessage(`{"input_tokens":100,"output_tokens":20,"cache_read_input_tokens":300,"cache_creation_input_tokens":5}`),
		Estimate: &contracts.TokenEstimate{Method: contracts.TokenEstimateMethod, InputTokens: 90, OutputTokens: 25}})

	calls := e.taskCalls(task.ID)
	require.Len(t, calls, 1)
	c := calls[0]
	attempts := e.attemptsOf(task.ID)
	require.Len(t, attempts, 1)
	assert.Equal(t, "implementation", c.Phase)
	assert.Equal(t, "executor", c.Role)
	assert.Equal(t, "succeeded", c.Status)
	assert.Equal(t, "implement", c.StepID)
	assert.Equal(t, attempts[0].UnitID, c.UnitID)
	assert.Equal(t, lease.WorkItemID, c.WorkItemID)
	assert.EqualValues(t, lease.Attempt, c.LeaseAttempt)
	assert.Equal(t, attempts[0].RunID, derefStr(c.RunID))
	require.NotNil(t, c.StepAttemptID)
	assert.Equal(t, attempts[0].ID, *c.StepAttemptID)
	require.NotNil(t, c.IdeaID)
	assert.Equal(t, task.IdeaID, *c.IdeaID)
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
	assert.Len(t, e.taskCalls(task.ID), 1)

	// The tests fail: the command is recorded with its outcome, and the
	// correction that follows points to the execution it corrects.
	tool, action := e.claimTool()
	e.complete(tool, contracts.ToolOutput{Outcome: contracts.OutcomeTestsFailed, Classification: "test", ExitCode: 1, TargetCommit: "abc123def456",
		Command: action.Tool.Command, StartedAt: e.now.Add(-time.Minute), EndedAt: e.now, Diagnostic: "--- FAIL: TestSub"})
	cmds := e.commandsOf(task.ID)
	require.Len(t, cmds, 1)
	cmd := cmds[0]
	assert.Equal(t, "go test -json ./...", cmd.Command)
	assert.Equal(t, "unit_tests", cmd.StepID)
	assert.Equal(t, e.attemptsOf(task.ID)[1].UnitID, cmd.UnitID)
	require.NotNil(t, cmd.ExitCode)
	assert.EqualValues(t, 1, *cmd.ExitCode)
	assert.Equal(t, contracts.OutcomeTestsFailed, cmd.Outcome)
	assert.Equal(t, "test", cmd.Classification)
	assert.Equal(t, "abc123def456", cmd.TargetCommit)
	assert.Equal(t, "--- FAIL: TestSub", cmd.Diagnostic)
	assert.WithinDuration(t, e.now.Add(-time.Minute), cmd.StartedAt, time.Millisecond)
	assert.Equal(t, tool.WorkItemID, cmd.WorkItemID)
	assert.Equal(t, e.attemptsOf(task.ID)[1].ID, cmd.StepAttemptID)
	assert.Len(t, e.taskCalls(task.ID), 1, "a tool is not an LLM call")

	fix := e.claimAgent()
	h2 := json.RawMessage(`{"summary":"corregido","commit":"def456abc123"}`)
	e.complete(fix, contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: "def456abc123", SessionID: "sess", Handoff: h2, CostUSD: f64(0.25)})
	calls = e.taskCalls(task.ID)
	require.Len(t, calls, 2)
	assert.Equal(t, "executor", calls[1].Role)
	require.NoError(t, json.Unmarshal(calls[1].InputRefs, &refs))
	assert.Equal(t, "unit_tests", refs["feedback_from"])
	assert.Equal(t, tool.WorkItemID, refs["feedback_work_item_id"])
	assert.Equal(t, true, refs["resume"])
	assert.Equal(t, "implementer-fix@1", refs["prompt_ref"])

	tool, action = e.claimTool()
	e.complete(tool, contracts.ToolOutput{Outcome: contracts.OutcomeTestsPassed, ExitCode: 0, TargetCommit: "def456abc123", Command: action.Tool.Command, StartedAt: e.now, EndedAt: e.now})
	require.Len(t, e.commandsOf(task.ID), 2)

	// The review step outputs findings: the adversary, with its count.
	review := e.claimAgent()
	e.complete(review, contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: "def456abc123", SessionID: "rev", Handoff: h2, CostUSD: f64(0.1),
		Findings: []contracts.Finding{{Severity: "minor", Title: "a"}, {Severity: "minor", Title: "b"}}})
	calls = e.taskCalls(task.ID)
	require.Len(t, calls, 3)
	adv := calls[2]
	assert.Equal(t, "adversary", adv.Role)
	assert.Equal(t, "review", adv.StepID)
	require.NotNil(t, adv.FindingsCount)
	assert.EqualValues(t, 2, *adv.FindingsCount)
	assert.InDelta(t, 0.85, *e.sumCost(task.ID), 1e-9)
}

func (e *implEnv) sumCost(taskID string) *float64 {
	total := 0.0
	for _, c := range e.taskCalls(taskID) {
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
func TestTaskFailuresWriteTheirCalls(t *testing.T) {
	e := setupImpl(t)
	flowSvc := flows.New(e.pool, nil, time.Now, nil)
	e.svc.SetFlows(flowSvc)
	publishV3Default(t, flowSvc)
	task := e.execute(e.approvedIdea("").ID)

	lease := e.claimAgent()
	metrics, err := json.Marshal(contracts.FailureMetrics{CostUSD: f64(1.2), DurationMS: 90000, NumTurns: intp(30), ModelsUsed: []string{"claude-haiku-5-5"},
		Estimate: &contracts.TokenEstimate{Method: contracts.TokenEstimateMethod, InputTokens: 500, OutputTokens: 80}})
	require.NoError(t, err)
	sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt, ErrorKind: "budget_exhausted", Retryable: true, Metrics: metrics}
	require.NoError(t, e.queue.Fail(e.ctx, sub))
	require.NoError(t, e.tasks.FailureRecorded(e.ctx, sub, "cap"))
	require.NoError(t, e.svc.FailureRecorded(e.ctx, sub, "cap"))
	calls := e.taskCalls(task.ID)
	require.Len(t, calls, 1)
	assert.Equal(t, "failed", calls[0].Status)
	assert.Equal(t, "budget_exhausted", calls[0].ErrorKind)
	assert.InDelta(t, 1.2, *calls[0].CostUsd, 1e-9)
	assert.EqualValues(t, 500, *calls[0].EstInputTokens)
	assert.EqualValues(t, 1, calls[0].LeaseAttempt)

	// Reported twice: still one row.
	require.NoError(t, e.svc.FailureRecorded(e.ctx, sub, "cap"))
	assert.Len(t, e.taskCalls(task.ID), 1)

	retry := e.claimAgent()
	require.Equal(t, 2, retry.Attempt)
	e.complete(retry, contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: "abc123def456", SessionID: "s", CostUSD: f64(0.3),
		Handoff: json.RawMessage(`{"summary":"ok","commit":"abc123def456"}`)})
	calls = e.taskCalls(task.ID)
	require.Len(t, calls, 2)
	assert.Equal(t, "succeeded", calls[1].Status)
	assert.EqualValues(t, 2, calls[1].LeaseAttempt)

	tool, action := e.claimTool()
	sub = work.FailureSubmission{WorkItemID: tool.WorkItemID, RunnerID: tool.RunnerID, Attempt: tool.Attempt, ErrorKind: "runner_error", Retryable: true}
	require.NoError(t, e.queue.Fail(e.ctx, sub))
	require.NoError(t, e.tasks.FailureRecorded(e.ctx, sub, "boom"))
	require.NoError(t, e.svc.FailureRecorded(e.ctx, sub, "boom"))
	cmds := e.commandsOf(task.ID)
	require.Len(t, cmds, 1)
	assert.Equal(t, "runner_error", cmds[0].Outcome)
	assert.Equal(t, "go test -json ./...", cmds[0].Command)
	assert.Equal(t, action.Tool.Command, []string{"go", "test", "-json", "./..."})
	assert.Nil(t, cmds[0].ExitCode)
	assert.Len(t, e.taskCalls(task.ID), 2)
}

// The conflict resolver of an integration is a call of phase integration and
// role resolver, linked to its operation, with the model the runner reports.
func TestResolverCallIsRecorded(t *testing.T) {
	e := setupImpl(t)
	idea, _ := e.readyIdea()
	op, err := e.svc.PrepareIntegration(e.ctx, idea.ID, "")
	require.NoError(t, err)
	lease, spec := e.claimPrepare()
	e.complete(lease, contracts.IntegrationPrepareOutput{Outcome: contracts.OutcomeConflicts, CandidateRef: spec.CandidateRef, IdeaTip: "abc123def456",
		TargetTip: "m0ved0000000", Reason: "1 conflicto", Conflicts: []contracts.IntegrationConflict{{Path: "a.go", Kind: contracts.ConflictContent, Code: "UU"}}})

	lease, resolve := e.claimResolver()
	e.svc.Leased(e.ctx, lease)
	e.complete(lease, contracts.ResolveConflictsOutput{Outcome: contracts.OutcomeNeedsHuman, NeedsHuman: &contracts.NeedsHuman{Questions: []string{"Which timeout?"}},
		Model: resolve.Model, CostUSD: f64(0.4), DurationMS: i64p(2500), NumTurns: intp(5),
		Usage:    json.RawMessage(`{"input_tokens":10,"output_tokens":4}`),
		Estimate: &contracts.TokenEstimate{Method: contracts.TokenEstimateMethod, InputTokens: 12, OutputTokens: 6}})

	var calls []db.LlmCall
	for _, c := range e.callsOf(idea.ID) {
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
	task := e.execute(e.approvedIdea("").ID)
	lease := e.claimAgent()
	e.fail(lease, "runner_error", "boom")
	calls := e.taskCalls(task.ID)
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
	attempt := e.attemptsOf(task.ID)[0]
	require.NotNil(t, c.StepAttemptID)
	assert.Equal(t, attempt.ID, *c.StepAttemptID)
	assert.True(t, c.StartedAt.Equal(attempt.StartedAt))
	assert.Equal(t, []string{c.Model}, c.ModelsUsed)
	var refs map[string]any
	require.NoError(t, json.Unmarshal(c.InputRefs, &refs))
	assert.EqualValues(t, 1, refs["attempt_number"])
	assert.Empty(t, e.commandsOf(task.ID))
}

// A failed adversary is an adversary call without findings count (the count
// of a call that did not deliver is unknown, not zero), a cancelled failure
// is a cancelled call, and the failure of the resolver is a resolver call.
func TestFailedAdversaryCancelledAndResolverCalls(t *testing.T) {
	e := setupImpl(t)
	flowSvc := flows.New(e.pool, nil, time.Now, nil)
	e.svc.SetFlows(flowSvc)
	publishV3Default(t, flowSvc)
	task := e.execute(e.approvedIdea("").ID)
	h := json.RawMessage(`{"summary":"hecho","commit":"abc123def456"}`)
	e.complete(e.claimAgent(), contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: "abc123def456", SessionID: "sess", Handoff: h})
	tool, action := e.claimTool()
	e.complete(tool, contracts.ToolOutput{Outcome: contracts.OutcomeTestsPassed, TargetCommit: "abc123def456", Command: action.Tool.Command, StartedAt: e.now, EndedAt: e.now})

	review := e.claimAgent()
	metrics, err := json.Marshal(contracts.FailureMetrics{CostUSD: f64(0.2), DurationMS: 1000, Estimate: &contracts.TokenEstimate{Method: contracts.TokenEstimateMethod, InputTokens: 7, OutputTokens: 1}})
	require.NoError(t, err)
	sub := work.FailureSubmission{WorkItemID: review.WorkItemID, RunnerID: review.RunnerID, Attempt: review.Attempt, ErrorKind: "cancelled", Retryable: true, Metrics: metrics}
	require.NoError(t, e.queue.Fail(e.ctx, sub))
	require.NoError(t, e.tasks.FailureRecorded(e.ctx, sub, "stop"))
	require.NoError(t, e.svc.FailureRecorded(e.ctx, sub, "stop"))
	calls := e.taskCalls(task.ID)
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
	idea, _ := e.readyIdea()
	op, err := e.svc.PrepareIntegration(e.ctx, idea.ID, "")
	require.NoError(t, err)
	lease, spec := e.claimPrepare()
	e.complete(lease, contracts.IntegrationPrepareOutput{Outcome: contracts.OutcomeConflicts, CandidateRef: spec.CandidateRef, IdeaTip: "abc123def456",
		TargetTip: "m0ved0000000", Reason: "1 conflicto", Conflicts: []contracts.IntegrationConflict{{Path: "a.go", Kind: contracts.ConflictContent, Code: "UU"}}})
	rl, _ := e.claimResolver()
	e.svc.Leased(e.ctx, rl)
	metrics, err := json.Marshal(contracts.FailureMetrics{CostUSD: f64(0.9), DurationMS: 5000, NumTurns: intp(9), ModelsUsed: []string{"claude-sonnet-5-5"}})
	require.NoError(t, err)
	sub := work.FailureSubmission{WorkItemID: rl.WorkItemID, RunnerID: rl.RunnerID, Attempt: rl.Attempt, ErrorKind: "time_limit", Retryable: true, Metrics: metrics}
	require.NoError(t, e.queue.Fail(e.ctx, sub))
	require.NoError(t, e.tasks.FailureRecorded(e.ctx, sub, "late"))
	require.NoError(t, e.svc.FailureRecorded(e.ctx, sub, "late"))
	var resolver []db.LlmCall
	for _, c := range e.callsOf(idea.ID) {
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
	task := e.execute(e.approvedIdea("").ID)
	e.claimAgent()
	a := e.attemptsOf(task.ID)[0]
	ex := contracts.ExecutionView{WorkItemID: a.WorkItemID, StepID: "tests", Operation: "IO-9", Kind: "tool"}
	out, err := json.Marshal(contracts.ToolOutput{Outcome: contracts.OutcomeTestsFailed, Classification: "build", ExitCode: 127, TargetCommit: "m1",
		Command: []string{"go", "test", "./..."}, StartedAt: e.now, EndedAt: e.now})
	require.NoError(t, err)
	q := db.New(e.pool)
	view := contracts.TaskView{ID: task.ID, IdeaID: task.IdeaID}
	require.NoError(t, planning.RecordCommandRun(e.ctx, q, view, ex, a, nil, out, nil, e.now))
	require.NoError(t, planning.RecordCommandRun(e.ctx, q, view, ex, a, nil, out, nil, e.now), "again")
	cmds := e.commandsOf(task.ID)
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
	flowSvc := flows.New(e.pool, nil, time.Now, nil)
	e.svc.SetFlows(flowSvc)
	publishV3Default(t, flowSvc)
	task := e.execute(e.approvedIdea("").ID)

	lease := e.claimAgent()
	metrics, err := json.Marshal(contracts.FailureMetrics{CostUSD: f64(0.7), DurationMS: 100})
	require.NoError(t, err)
	sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, ErrorKind: "budget_exhausted", Retryable: true, Metrics: metrics}
	require.NoError(t, e.queue.Fail(e.ctx, sub))
	require.NoError(t, e.tasks.FailureRecorded(e.ctx, sub, "cap"))
	require.NoError(t, e.svc.FailureRecorded(e.ctx, sub, "cap"))
	calls := e.taskCalls(task.ID)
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
	require.NoError(t, e.tasks.FailureRecorded(e.ctx, sub, "boom"))
	require.NoError(t, e.svc.FailureRecorded(e.ctx, sub, "boom"))
	cmds := e.commandsOf(task.ID)
	require.Len(t, cmds, 1)
	assert.EqualValues(t, tool.Attempt, cmds[0].LeaseAttempt)
	assert.Equal(t, "runner_error", cmds[0].Outcome)
}

// An output the server cannot read does not drop the execution: the call is
// kept without metrics and the command without result.
func TestUnreadableOutputKeepsTheRow(t *testing.T) {
	e := setupImpl(t)
	flowSvc := flows.New(e.pool, nil, time.Now, nil)
	e.svc.SetFlows(flowSvc)
	publishV3Default(t, flowSvc)
	task := e.execute(e.approvedIdea("").ID)

	lease := e.claimAgent()
	require.NoError(t, e.svc.ResultAccepted(e.ctx, lease.WorkItemID, json.RawMessage(`"not an object"`)))
	calls := e.taskCalls(task.ID)
	require.Len(t, calls, 1)
	assert.Equal(t, "succeeded", calls[0].Status)
	assert.Nil(t, calls[0].CostUsd)
	assert.Nil(t, calls[0].EstInputTokens)

}

// The same for the command of a tool.
func TestUnreadableToolOutputKeepsTheCommand(t *testing.T) {
	e := setupImpl(t)
	flowSvc := flows.New(e.pool, nil, time.Now, nil)
	e.svc.SetFlows(flowSvc)
	publishV3Default(t, flowSvc)
	task := e.execute(e.approvedIdea("").ID)
	e.complete(e.claimAgent(), contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: "abc123def456", SessionID: "s",
		Handoff: json.RawMessage(`{"summary":"ok","commit":"abc123def456"}`)})
	tool, _ := e.claimTool()
	require.NoError(t, e.svc.ResultAccepted(e.ctx, tool.WorkItemID, json.RawMessage(`[1]`)))
	cmds := e.commandsOf(task.ID)
	require.Len(t, cmds, 1)
	assert.Equal(t, "unreadable_output", cmds[0].Outcome)
	assert.Nil(t, cmds[0].ExitCode)
}
