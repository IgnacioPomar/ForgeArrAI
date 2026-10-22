package circuit_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/internal/work"
	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

// cleanFlow tests and reviews each unit, then cleans it up with a tool that
// commits its changes.
const cleanFlow = `{
  "schema_version": 3,
  "policy": "development",
  "checks": {
    "unit-tests": {"type": "unit", "scope": "unit", "required": true},
    "review": {"type": "review", "scope": "unit", "required": true}
  },
  "unit": [
    {"id": "implement", "kind": "agent", "prompt": "implementer@1", "session": "unit"},
    {"id": "unit_tests", "kind": "tool", "tool": "unit-tests", "after": ["implement"], "check": "unit-tests",
     "on_fail": {"feedback_to": "implement", "max_attempts": 2}},
    {"id": "review", "kind": "agent", "prompt": "adversary@1", "output": "findings", "after": ["unit_tests"], "check": "review",
     "on_findings": {"feedback_to": "implement", "max_attempts": 2}},
    {"id": "clean", "kind": "tool", "tool": "cleaner", "after": ["review"]}
  ],
  "tools": {
    "unit-tests": {"command": "go test -json ./...", "evaluator": "go-test-json"},
    "cleaner": {"command": "golangci-lint run --fix", "commit": true}
  }
}`

// gateFlow has a person approve each unit between its tests and its review.
const gateFlow = `{
  "schema_version": 3,
  "policy": "development",
  "checks": {
    "unit-tests": {"type": "unit", "scope": "unit", "required": true},
    "review": {"type": "review", "scope": "unit", "required": true}
  },
  "unit": [
    {"id": "implement", "kind": "agent", "prompt": "implementer@1", "session": "unit"},
    {"id": "unit_tests", "kind": "tool", "tool": "unit-tests", "after": ["implement"], "check": "unit-tests",
     "on_fail": {"feedback_to": "implement", "max_attempts": 2}},
    {"id": "approve", "kind": "human", "after": ["unit_tests"]},
    {"id": "review", "kind": "agent", "prompt": "adversary@1", "output": "findings", "after": ["approve"], "check": "review"},
    {"id": "clean", "kind": "tool", "tool": "cleaner", "after": ["review"]}
  ],
  "tools": {
    "unit-tests": {"command": "go test -json ./...", "evaluator": "go-test-json"},
    "cleaner": {"command": "golangci-lint run --fix", "commit": true}
  }
}`

// oneTask is a task on def with a single unit and nothing to integrate.
func oneTask(def string) contracts.CreateExecutionRequest {
	req := flowExecution(def)
	req.Tasks, req.Integrate = req.Tasks[:1], false
	return req
}

// cleaned is the result of the cleaner run on target that committed commit.
func cleaned(target, commit string) func(contracts.RunnerAction) any {
	return func(contracts.RunnerAction) any {
		out := passed(target)
		out.Commit = commit
		return out
	}
}

// evidence maps each check of scope (and unit) to "status@commit".
func evidence(v contracts.ExecutionView, scope, task string) map[string]string {
	out := map[string]string{}
	for _, e := range v.Checks {
		if e.Scope == scope && e.Task == task {
			out[e.CheckID] = e.Status + "@" + e.Commit
		}
	}
	return out
}

func eventsOf(v contracts.ExecutionView, kind string) []contracts.ExecutionEvent {
	var out []contracts.ExecutionEvent
	for _, e := range v.Events {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

func flowStepOf(t *testing.T, v contracts.ExecutionView, id string) contracts.FlowStepView {
	t.Helper()
	for _, s := range v.Flow.Steps {
		if s.ID == id {
			return s
		}
	}
	require.FailNow(t, "no step "+id)
	return contracts.FlowStepView{}
}

// rewriteView changes the persisted view of a task, as a deploy or an older
// version of the circuit would have left it.
func rewriteView(t *testing.T, store *circuit.MemStore, id string, change func(*contracts.ExecutionView)) {
	t.Helper()
	ctx := context.Background()
	recs, err := store.List(ctx)
	require.NoError(t, err)
	for _, rec := range recs {
		if rec.ID != id {
			continue
		}
		var v contracts.ExecutionView
		require.NoError(t, json.Unmarshal(rec.View, &v))
		change(&v)
		rec.View, err = json.Marshal(v)
		require.NoError(t, err)
		require.NoError(t, store.Save(ctx, rec))
		return
	}
	require.FailNow(t, "no task "+id)
}

// Implement A, test and review A, clean up to B: the evidence of A goes
// stale, and the tests and the review run again on B before the unit
// closes. The cleaner does not run again.
func TestCleanerChangeRunsTheChecksAgain(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	execution, err := c.Create(ctx, flowExecution(cleanFlow))
	require.NoError(t, err)
	assert.Equal(t, "development", execution.Policy)
	assert.Equal(t, map[string]string{"unit-tests": "pending@", "review": "pending@"}, evidence(execution, "unit", "sub"))

	step(t, c, q, "implement", func(a contracts.RunnerAction) any { return delivered("A", a.Agent.SessionID) })
	step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return passed("A") })
	step(t, c, q, "review", reviewed("A"))
	got, _ := c.Get(ctx, execution.ID)
	assert.Equal(t, map[string]string{"unit-tests": "passed@A", "review": "passed@A"}, evidence(got, "unit", "sub"))
	assert.Equal(t, "A", got.GreenCommit)

	step(t, c, q, "clean", cleaned("A", "B"))
	got, _ = c.Get(ctx, execution.ID)
	assert.Equal(t, "B", got.LastCommit)
	assert.Empty(t, got.GreenCommit, "nothing is verified on B yet")
	assert.Equal(t, map[string]string{"unit-tests": "running@B", "review": "stale@A"}, evidence(got, "unit", "sub"), "the tests run again at once, on B")
	assert.Equal(t, contracts.TaskTesting, got.Tasks[0].Status, "the unit does not close on the evidence of A")
	assert.Equal(t, map[string]string{"implement": "DONE", "unit_tests": "RUNNING", "review": "PENDING", "clean": "DONE"}, flowStatus(t, got))
	assert.Equal(t, []contracts.ExecutionEvent{
		{At: t0, Kind: contracts.EventTransition, Task: "sub", StepID: "implement", Reason: contracts.ReasonAgentCommit, NewCommit: "A"},
		{At: t0, Kind: contracts.EventTransition, Task: "sub", StepID: "clean", Reason: contracts.ReasonToolCommit, OldCommit: "A", NewCommit: "B"},
		{At: t0, Kind: contracts.EventInvalidation, Task: "sub", CheckID: "review", Reason: contracts.ReasonToolCommit, OldCommit: "A", NewCommit: "B"},
		{At: t0, Kind: contracts.EventInvalidation, Task: "sub", CheckID: "unit-tests", Reason: contracts.ReasonToolCommit, OldCommit: "A", NewCommit: "B"},
	}, got.Events)

	action := step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return passed("B") })
	assert.Equal(t, "B", action.Tool.TargetCommit)
	lease, action := claimFor(t, q, "r1", caps("opus"))
	require.Equal(t, "review", action.StepID)
	assert.Equal(t, "B", lease.InputGitCommit, "the review runs again, on B")
	complete(t, c, q, lease, delivered("B", action.Agent.SessionID))

	got, _ = c.Get(ctx, execution.ID)
	assert.Equal(t, contracts.TaskDone, got.Tasks[0].Status)
	assert.Equal(t, "B", got.Tasks[0].Commit)
	assert.Equal(t, map[string]string{"unit-tests": "passed@B", "review": "passed@B"}, evidence(got, "unit", "sub"))
	var attempts []string
	for _, a := range got.CheckAttempts {
		attempts = append(attempts, fmt.Sprintf("%s %s@%s superseded=%v %s", a.CheckID, a.Status, a.Commit, a.Superseded, a.StaleReason))
	}
	assert.Equal(t, []string{
		"unit-tests passed@A superseded=true tool_commit",
		"review passed@A superseded=true tool_commit",
		"unit-tests passed@B superseded=false ",
		"review passed@B superseded=false ",
	}, attempts, "every result is kept, those of A superseded")
	cleans := 0
	for _, ex := range got.Attempts {
		if ex.StepID == "clean" {
			cleans++
		}
	}
	assert.Equal(t, 1, cleans, "the cleaner does not run again")

	_, action = claimFor(t, q, "r1", caps("opus"))
	assert.Equal(t, "implement", action.StepID)
	assert.Equal(t, "cli", action.Agent.Task.ID)
	assert.Equal(t, "B", action.Agent.TaskBase, "the next unit starts on the verified commit")
}

// Findings of the review of the cleaned code go back to the implementer, and
// the whole sequence after it runs again, the cleaner included: once more
// per correction.
func TestFindingsReopenTheSequenceWithTheCleaner(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	execution, err := c.Create(ctx, oneTask(cleanFlow))
	require.NoError(t, err)
	step(t, c, q, "implement", func(a contracts.RunnerAction) any { return delivered("A", a.Agent.SessionID) })
	step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return passed("A") })
	step(t, c, q, "review", reviewed("A"))
	step(t, c, q, "clean", cleaned("A", "B"))
	step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return passed("B") })
	step(t, c, q, "review", func(a contracts.RunnerAction) any {
		out := delivered("", a.Agent.SessionID)
		out.Findings = []contracts.Finding{{Severity: "blocker", Title: "the cleaner dropped a check"}}
		return out
	})

	got, _ := c.Get(ctx, execution.ID)
	assert.Equal(t, contracts.ExecutionCorrecting, got.Status)
	assert.Equal(t, map[string]string{"implement": "RUNNING", "unit_tests": "PENDING", "review": "PENDING", "clean": "PENDING"}, flowStatus(t, got),
		"the correction reopens the sequence, the cleaner included")
	assert.Equal(t, map[string]string{"unit-tests": "passed@B", "review": "failed@B"}, evidence(got, "unit", "sub"))
	assert.Empty(t, got.GreenCommit)

	lease, action := claimFor(t, q, "r1", caps("opus"))
	require.Equal(t, "implement", action.StepID)
	assert.True(t, action.Agent.Resume)
	assert.Equal(t, "B", action.Agent.TestedCommit)
	complete(t, c, q, lease, delivered("C", action.Agent.SessionID))
	step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return passed("C") })
	step(t, c, q, "review", reviewed("C"))
	step(t, c, q, "clean", cleaned("C", "D"))
	got, _ = c.Get(ctx, execution.ID)
	assert.Equal(t, 2, flowStepOf(t, got, "clean").Passes, "one pass per unit and one per correction")
	step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return passed("D") })
	step(t, c, q, "review", reviewed("D"))

	got, _ = c.Get(ctx, execution.ID)
	assert.Equal(t, contracts.ExecutionTestsGreen, got.Status)
	assert.Equal(t, "D", got.GreenCommit)
	assert.Equal(t, map[string]string{"unit-tests": "passed@D", "review": "passed@D"}, evidence(got, "unit", "sub"))
}

// A reviewer that commits its own fixes makes its review stale, so it runs
// again on its commit. One that changes the code on every pass, with no
// correction in between, would loop: out of passes, the task waits for a
// person, whose retry grants a new budget.
func TestStepOutOfPassesPauses(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	execution, err := c.Create(ctx, oneTask(replanFlow))
	require.NoError(t, err)
	step(t, c, q, "implement", func(a contracts.RunnerAction) any { return delivered("A", a.Agent.SessionID) })
	step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return passed("A") })
	step(t, c, q, "review", reviewed("B"))
	got, _ := c.Get(ctx, execution.ID)
	assert.Equal(t, "B", got.LastCommit)
	assert.Equal(t, map[string]string{"unit-tests": "running@B", "review": "stale@A"}, evidence(got, "unit", "sub"))
	assert.Equal(t, map[string]string{"implement": "DONE", "unit_tests": "RUNNING", "review": "PENDING", "integrate": "PENDING"}, flowStatus(t, got))
	assert.Equal(t, 1, flowStepOf(t, got, "review").Passes)

	step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return passed("B") })
	step(t, c, q, "review", reviewed("C"))
	got, _ = c.Get(ctx, execution.ID)
	assert.Equal(t, contracts.ExecutionWaitingHuman, got.Status)
	require.NotNil(t, got.Pause)
	assert.Equal(t, contracts.PauseLimit, got.Pause.Reason)
	assert.Equal(t, "review", got.Pause.StepID)
	assert.Equal(t, "review changed the code 2 times, over its limit of 1; human intervention required", got.Pause.Message)
	assert.Contains(t, got.Pause.Diagnostics, "review moved the code from B to C")
	assert.Equal(t, "C", got.LastCommit)
	_, err = q.Claim(ctx, "r1")
	assert.ErrorIs(t, err, work.ErrNoWork)

	_, err = c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionRetry})
	require.NoError(t, err)
	step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return passed("C") })
	step(t, c, q, "review", reviewed("C"))
	got, _ = c.Get(ctx, execution.ID)
	assert.Equal(t, contracts.ExecutionTestsGreen, got.Status)
	assert.Equal(t, "C", got.GreenCommit)
}

// A human step approved on a commit opens again when the code changes: the
// person approves the new code too.
func TestHumanGateOpensAgainOnNewCode(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	execution, err := c.Create(ctx, oneTask(gateFlow))
	require.NoError(t, err)
	step(t, c, q, "implement", func(a contracts.RunnerAction) any { return delivered("A", a.Agent.SessionID) })
	step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return passed("A") })
	got, _ := c.Get(ctx, execution.ID)
	require.Equal(t, contracts.ExecutionWaitingHuman, got.Status)
	require.Equal(t, "approve", got.Pause.StepID)
	got, err = c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionApprove})
	require.NoError(t, err)
	assert.Equal(t, "A", flowStepOf(t, got, "approve").Commit)

	step(t, c, q, "review", reviewed("A"))
	step(t, c, q, "clean", cleaned("A", "B"))
	step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return passed("B") })
	got, _ = c.Get(ctx, execution.ID)
	require.Equal(t, contracts.ExecutionWaitingHuman, got.Status, got.BlockedReason)
	assert.Equal(t, contracts.PauseGate, got.Pause.Reason)
	assert.Equal(t, "approve", got.Pause.StepID)
	assert.Len(t, got.PauseHistory, 1)
	assert.Contains(t, eventsOf(got, contracts.EventInvalidation), contracts.ExecutionEvent{At: t0, Kind: contracts.EventInvalidation, Task: "sub",
		StepID: "approve", Reason: contracts.ReasonToolCommit, OldCommit: "A", NewCommit: "B"})

	got, err = c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionApprove})
	require.NoError(t, err)
	assert.Equal(t, "B", flowStepOf(t, got, "approve").Commit)
	step(t, c, q, "review", reviewed("B"))
	got, _ = c.Get(ctx, execution.ID)
	assert.Equal(t, contracts.ExecutionTestsGreen, got.Status)
	assert.Equal(t, "B", got.GreenCommit)
}

// A restart keeps the evidence, its history and its events as they were,
// and the task takes the same next step as without it.
func TestRestartKeepsTheEvidenceAndTheNextStep(t *testing.T) {
	type next struct {
		view   contracts.ExecutionView
		action contracts.RunnerAction
		input  string
	}
	run := func(t *testing.T, restart bool) next {
		ctx := context.Background()
		c, q := setup(t)
		store := circuit.NewMemStore()
		require.NoError(t, c.Restore(ctx, store))
		execution, err := c.Create(ctx, flowExecution(cleanFlow))
		require.NoError(t, err)
		step(t, c, q, "implement", func(a contracts.RunnerAction) any { return delivered("A", a.Agent.SessionID) })
		step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return passed("A") })
		step(t, c, q, "review", reviewed("A"))
		step(t, c, q, "clean", cleaned("A", "B"))
		if restart {
			before, err := c.Get(ctx, execution.ID)
			require.NoError(t, err)
			c = circuit.New(q, func() time.Time { return t0 })
			require.NoError(t, c.Restore(ctx, store))
			after, err := c.Get(ctx, execution.ID)
			require.NoError(t, err)
			assert.Equal(t, before.Checks, after.Checks)
			assert.Equal(t, before.CheckAttempts, after.CheckAttempts)
			assert.Equal(t, before.Events, after.Events)
			assert.Equal(t, before.Flow, after.Flow)
			assert.Equal(t, before.GreenCommit, after.GreenCommit)
		}
		step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return passed("B") })
		lease, action := claimFor(t, q, "r1", caps("opus"))
		view, err := c.Get(ctx, execution.ID)
		require.NoError(t, err)
		return next{view: view, action: action, input: lease.InputGitCommit}
	}
	plain, restarted := run(t, false), run(t, true)
	assert.Equal(t, "review", restarted.action.StepID)
	assert.Equal(t, "B", restarted.input)
	assert.Equal(t, plain.input, restarted.input)
	assert.Equal(t, plain.action.StepID, restarted.action.StepID)
	assert.Equal(t, plain.action.Round, restarted.action.Round)
	assert.Equal(t, plain.action.Agent.PromptRef, restarted.action.Agent.PromptRef)
	assert.Equal(t, plain.action.Agent.Prompt, restarted.action.Agent.Prompt)
	assert.Equal(t, evidence(plain.view, "unit", "sub"), evidence(restarted.view, "unit", "sub"))
	assert.Equal(t, flowStatus(t, plain.view), flowStatus(t, restarted.view))
}

// After a restart, evidence produced under another configuration than the
// one the pinned request gives goes stale: the result of the run launched
// before is rejected and the check runs again.
func TestChangedConfigurationRunsTheCheckAgain(t *testing.T) {
	ctx := context.Background()
	c, q := setup(t)
	store := circuit.NewMemStore()
	require.NoError(t, c.Restore(ctx, store))
	execution, err := c.Create(ctx, oneTask(cleanFlow))
	require.NoError(t, err)
	step(t, c, q, "implement", func(a contracts.RunnerAction) any { return delivered("A", a.Agent.SessionID) })
	lease, action := claimFor(t, q, "r1", caps("opus"))
	require.Equal(t, "unit_tests", action.StepID)

	rewriteView(t, store, execution.ID, func(v *contracts.ExecutionView) {
		for i := range v.Checks {
			if v.Checks[i].CheckID == "unit-tests" {
				v.Checks[i].ConfigHash = "an older configuration"
			}
		}
	})
	restarted := circuit.New(q, func() time.Time { return t0 })
	require.NoError(t, restarted.Restore(ctx, store))
	got, _ := restarted.Get(ctx, execution.ID)
	assert.Equal(t, "stale@A", evidence(got, "unit", "sub")["unit-tests"])
	assert.Contains(t, got.Events, contracts.ExecutionEvent{At: t0, Kind: contracts.EventInvalidation, Task: "sub", CheckID: "unit-tests",
		Reason: contracts.ReasonConfigChanged, OldCommit: "A", NewCommit: "A"})

	complete(t, restarted, q, lease, passed("A"))
	got, _ = restarted.Get(ctx, execution.ID)
	rejected := eventsOf(got, contracts.EventResultRejected)
	require.Len(t, rejected, 1)
	assert.Equal(t, contracts.ReasonNotRunning, rejected[0].Reason)
	assert.Contains(t, got.Attempts[1].Message, "result rejected")
	e := got.Checks[slices.IndexFunc(got.Checks, func(e contracts.CheckEvidence) bool { return e.CheckID == "unit-tests" })]
	assert.Equal(t, contracts.CheckRunning, e.Status, "the result did not validate A: the check runs again")
	assert.NotEqual(t, lease.WorkItemID, e.WorkItemID)

	action = step(t, restarted, q, "unit_tests", func(contracts.RunnerAction) any { return passed("A") })
	assert.Equal(t, "A", action.Tool.TargetCommit, "the check runs again on the head")
	step(t, restarted, q, "review", reviewed("A"))
	step(t, restarted, q, "clean", func(contracts.RunnerAction) any { return passed("A") })
	got, _ = restarted.Get(ctx, execution.ID)
	assert.Equal(t, contracts.ExecutionTestsGreen, got.Status)
	assert.Equal(t, map[string]string{"unit-tests": "passed@A", "review": "passed@A"}, evidence(got, "unit", "sub"))
}

// A new task does not run a v2 flow any more: publishing a v3 version of it
// is the way on.
func TestV2FlowIsRefusedForNewExecutions(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	_, err := c.Create(ctx, flowExecution(testFlowV2))
	require.ErrorIs(t, err, circuit.ErrInvalid)
	assert.Contains(t, err.Error(), "flow Con adversario@4: it is a schema_version 2 flow")
	assert.Contains(t, err.Error(), "publish a schema_version 3 version of it")
	assert.Empty(t, c.List(ctx))
	_, err = q.Claim(ctx, "r1")
	assert.ErrorIs(t, err, work.ErrNoWork)
}

// persistedV2 stores a task as the circuit persisted it before schema v3: a
// v2 flow pinned in its request, no evidence in its view and its first step
// (implement) queued. It returns a circuit restored from that store.
func persistedV2(t *testing.T, req contracts.CreateExecutionRequest) (*circuit.Circuit, *work.Queue, string) {
	t.Helper()
	ctx := context.Background()
	def, err := workflowdef.Parse(req.Flow.Definition)
	require.NoError(t, err)
	require.Equal(t, workflowdef.SchemaVersionWorkflow, def.SchemaVersion)
	const id, session = "T-v2", "s-v2"
	flow := &contracts.ExecutionFlowView{FlowID: req.Flow.FlowID, Name: req.Flow.Name, Version: req.Flow.Version, Stage: "unit", HasTests: true}
	for _, stage := range []workflowdef.Stage{workflowdef.StageUnit, workflowdef.StageFinal} {
		for _, s := range def.StageSteps(stage) {
			fs := contracts.FlowStepView{ID: s.ID, Stage: string(stage), Kind: string(s.Kind), Status: "PENDING"}
			switch {
			case s.OnFail != nil:
				fs.MaxFeedbacks = s.OnFail.MaxAttempts
			case s.OnFindings != nil:
				fs.MaxFeedbacks = s.OnFindings.MaxAttempts
			}
			flow.Steps = append(flow.Steps, fs)
		}
	}
	flow.Steps[0].Status, flow.Steps[0].Runs = "RUNNING", 1
	view := contracts.ExecutionView{ID: id, Status: contracts.ExecutionImplementing, RepoPath: req.RepoPath, Branch: "forge/" + id, BaseRef: "HEAD",
		MaxCorrections: 3, SessionID: session, Flow: flow, CreatedAt: t0, UpdatedAt: t0}
	item, task := id+"-implement-r0", ""
	for i, u := range req.Tasks {
		uv := contracts.ExecutionTaskView{ID: u.ID, Title: u.Title, Status: contracts.TaskPending}
		if i == 0 {
			uv.Status, uv.SessionID = contracts.TaskImplementing, session
			item, task = id+"-u1-implement-r0", u.ID
		}
		view.Tasks = append(view.Tasks, uv)
	}
	q := work.New(work.NewMemStore(), func() time.Time { return t0 }, time.Minute)
	payload, err := json.Marshal(contracts.RunnerAction{ExecutionID: id, StepID: "implement", Agent: &contracts.AgentSpec{SessionID: session, Model: req.Model}})
	require.NoError(t, err)
	require.NoError(t, q.Enqueue(ctx, work.WorkItem{ID: item, PhaseStepID: "implement", Kind: "agent", InputGitCommit: "HEAD", MaxAttempts: 2, Payload: payload}))
	rawReq, err := json.Marshal(req)
	require.NoError(t, err)
	rawView, err := json.Marshal(view)
	require.NoError(t, err)
	execs, err := json.Marshal([]map[string]any{{"item_id": item, "step_id": "implement", "unit": task, "kind": "agent", "created_at": t0}})
	require.NoError(t, err)
	store := circuit.NewMemStore()
	require.NoError(t, store.Save(ctx, circuit.Record{ID: id, Req: rawReq, View: rawView, Attempts: execs, CreatedAt: t0}))
	c := circuit.New(q, func() time.Time { return t0 })
	require.NoError(t, c.Restore(ctx, store))
	return c, q, id
}

// A task created with a v2 flow before schema v3 runs on after a restart,
// with the legacy policy derived from its flow: its test steps are its
// checks (not the formatter, which modifies the code), its evidence is
// rebuilt as pending, and it ends green on verified code.
func TestV2ExecutionRunsOnAfterRestore(t *testing.T) {
	ctx := context.Background()
	req := flowExecution(testFlowV2)
	req.Tasks = req.Tasks[:1]
	c, q, id := persistedV2(t, req)
	got, err := c.Get(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, "legacy", got.Policy)
	assert.Equal(t, "legacy", got.Flow.Policy)
	assert.Equal(t, contracts.ChecksVersion, got.ChecksVersion)
	assert.Equal(t, map[string]string{"unit_tests": "pending@"}, evidence(got, "unit", "sub"), "the formatter is not a check")

	step(t, c, q, "implement", func(a contracts.RunnerAction) any { return deliveredFiles("c1", a.Agent.SessionID, "README.md") })
	step(t, c, q, "fmt", cleaned("c1", "c1f"))
	step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return tested(contracts.OutcomeTestsFailed, "c1f") })
	lease, action := claimFor(t, q, "r1", caps("opus", "haiku"))
	require.Equal(t, "implement", action.StepID)
	assert.True(t, action.Agent.Resume)
	assert.Equal(t, "c1f", action.Agent.TestedCommit)
	assert.Equal(t, "implementer-fix@1", action.Agent.PromptRef)
	complete(t, c, q, lease, deliveredFiles("c2", action.Agent.SessionID, "README.md"))
	step(t, c, q, "fmt", func(contracts.RunnerAction) any { return passed("c2") })
	step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return passed("c2") })
	step(t, c, q, "adversary", reviewed("c2"))
	step(t, c, q, "integration", func(contracts.RunnerAction) any { return passed("c2") })
	action = step(t, c, q, "integrate", func(contracts.RunnerAction) any { return integrated(contracts.IntegrateModeCommit, "c9") })
	assert.Equal(t, "c2", action.Integrate.Commit)

	got, err = c.Get(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionTestsGreen, got.Status, got.BlockedReason)
	assert.Equal(t, "c2", got.GreenCommit)
	assert.Equal(t, map[string]string{"unit_tests": "passed@c2"}, evidence(got, "unit", "sub"))
	assert.Equal(t, map[string]string{"integration": "passed@c2"}, evidence(got, "final", ""))
}

// A completed unit whose evidence no longer holds (the configuration of its
// checks changed since it closed) is not kept by a continued redesign: the
// worktree goes back to the last commit with current evidence, here where
// the task started, and the unit runs again.
func TestRedesignKeepsOnlyTasksWithCurrentEvidence(t *testing.T) {
	ctx := context.Background()
	c, q := setup(t)
	store := circuit.NewMemStore()
	require.NoError(t, c.Restore(ctx, store))
	execution := redesignAtUnit2(t, c, q)
	_, err := c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionContinue})
	require.NoError(t, err)
	rewriteView(t, store, execution.ID, func(v *contracts.ExecutionView) {
		for i := range v.Checks {
			if v.Checks[i].Task == "sub" {
				v.Checks[i].ConfigHash = "an older configuration"
			}
		}
	})
	restarted := circuit.New(q, func() time.Time { return t0 })
	require.NoError(t, restarted.Restore(ctx, store))

	view, err := restarted.Replan(ctx, execution.ID, "the new plan", []contracts.ExecutionTask{
		{ID: "sub", Title: "Add Sub", Spec: "scope sub"},
		{ID: "cli", Title: "Add the CLI", Spec: "scope cli"},
	})
	require.NoError(t, err)
	require.Len(t, view.Replans, 1)
	assert.Equal(t, 0, view.Replans[0].Kept)
	assert.Equal(t, "base0", view.Replans[0].BaseCommit)
	assert.Equal(t, "base0", view.LastCommit)
	assert.Equal(t, contracts.TaskImplementing, view.Tasks[0].Status)
	_, action := claimFor(t, q, "r1", caps("opus"))
	assert.Equal(t, "sub", action.Agent.Task.ID)
	assert.Equal(t, "base0", action.Agent.ResetTo)
}

// A cleaner that fails leaving changes in the tree (the runner discarded
// them) does not leave a green behind: the evidence of the unit goes stale on
// the same commit and the tests and the review run again before it closes.
func TestFailedModifierWithChangesInvalidatesTheEvidence(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	execution, err := c.Create(ctx, oneTask(cleanFlow))
	require.NoError(t, err)

	step(t, c, q, "implement", func(a contracts.RunnerAction) any { return delivered("A", a.Agent.SessionID) })
	step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return passed("A") })
	step(t, c, q, "review", reviewed("A"))
	step(t, c, q, "clean", func(contracts.RunnerAction) any {
		out := tested(contracts.OutcomeTestsFailed, "A")
		out.TreeChanged, out.Discarded = true, true
		return out
	})
	got, _ := c.Get(ctx, execution.ID)
	assert.Empty(t, got.GreenCommit)
	assert.NotEqual(t, contracts.TaskDone, got.Tasks[0].Status)
	for id, e := range evidence(got, "unit", "sub") {
		assert.NotEqual(t, "passed@A", e, id)
	}
	assert.Len(t, eventsOf(got, contracts.EventInvalidation), 2)
	for _, e := range eventsOf(got, contracts.EventInvalidation) {
		assert.Equal(t, contracts.ReasonToolDiscarded, e.Reason)
	}
}
