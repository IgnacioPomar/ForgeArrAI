package circuit_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/internal/work"
	"dor/pkg/contracts"
)

const testFlow = `{
  "schema_version": 3,
  "policy": "development_system",
  "checks": {
    "unit-tests": {"type": "unit", "scope": "unit", "required": true},
    "review": {"type": "review", "scope": "unit", "required": true},
    "integration": {"type": "system", "scope": "final", "required": true}
  },
  "unit": [
    {"id": "implement", "kind": "agent", "prompt": "implementer@1", "session": "unit"},
    {"id": "fmt", "kind": "tool", "tool": "format", "after": ["implement"]},
    {"id": "unit_tests", "kind": "tool", "tool": "unit-tests", "after": ["fmt"], "check": "unit-tests",
     "on_fail": {"feedback_to": "implement", "max_attempts": 2}},
    {"id": "style", "kind": "agent", "prompt": "style@1", "session": "new", "after": ["unit_tests"],
     "when": "changed_files_match:*.go", "optional": true, "model": "haiku"},
    {"id": "adversary", "kind": "agent", "prompt": "adversary@1", "after": ["style"], "check": "review",
     "output": "findings", "on_findings": {"feedback_to": "implement", "max_attempts": 1}}
  ],
  "final": [
    {"id": "integration", "kind": "tool", "tool": "integration-tests", "check": "integration"},
    {"id": "integrate", "kind": "integrate", "after": ["integration"]}
  ],
  "tools": {
    "format": {"command": "gofmt -w .", "commit": true},
    "unit-tests": {"command": "go test -json ./...", "evaluator": "go-test-json", "timeout_seconds": 600},
    "integration-tests": {"command": "go test -tags=integration ./...", "evaluator": "go-test-json"}
  }
}`

// testFlowV2 is testFlow as it was pinned before schema v3: only tasks
// created then still run it (see persistedV2).
const testFlowV2 = `{
  "schema_version": 2,
  "unit": [
    {"id": "implement", "kind": "agent", "prompt": "implementer@1", "session": "unit"},
    {"id": "fmt", "kind": "tool", "tool": "format", "after": ["implement"]},
    {"id": "unit_tests", "kind": "tool", "tool": "unit-tests", "after": ["fmt"],
     "on_fail": {"feedback_to": "implement", "max_attempts": 2}},
    {"id": "style", "kind": "agent", "prompt": "style@1", "session": "new", "after": ["unit_tests"],
     "when": "changed_files_match:*.go", "optional": true, "model": "haiku"},
    {"id": "adversary", "kind": "agent", "prompt": "adversary@1", "after": ["style"],
     "output": "findings", "on_findings": {"feedback_to": "implement", "max_attempts": 1}}
  ],
  "final": [
    {"id": "integration", "kind": "tool", "tool": "integration-tests"},
    {"id": "integrate", "kind": "integrate", "after": ["integration"]}
  ],
  "tools": {
    "format": {"command": "gofmt -w .", "commit": true},
    "unit-tests": {"command": "go test -json ./...", "evaluator": "go-test-json", "timeout_seconds": 600},
    "integration-tests": {"command": "go test -tags=integration ./...", "evaluator": "go-test-json"}
  }
}`

// untestedFlow is a deliberately untested flow with unit steps.
func untestedFlow(task string, tools string) string {
	return `{"schema_version": 3, "policy": "untested", "checks": {},
	  "unit": [{"id": "implement", "kind": "agent", "prompt": "implementer@1"}, ` + task + `],
	  "tools": {` + tools + `}}`
}

func flowRef(def string) *contracts.FlowRef {
	return &contracts.FlowRef{
		FlowID: "F-1", Name: "Con adversario", Version: 4, Definition: json.RawMessage(def),
		Prompts: []contracts.PinnedPrompt{
			{Ref: "implementer@1", Sha256: "sha-impl", Content: "Branch {{branch}}. Unit {{unit.index}}/{{unit.total}} {{unit.title}}: {{unit.spec}}\n{{previous_units}}Handoff to {{handoff_path}}. Tests: {{test_command}}"},
			{Ref: "implementer-fix@1", Sha256: "sha-fix", ResumeOf: "implementer@1", Content: "Round {{round}}/{{max_corrections}} on {{tested_commit}}:\n{{diagnostics}}\nFindings:{{findings}}"},
			{Ref: "style@1", Sha256: "sha-style", Content: "Style unit {{unit.title}}"},
			{Ref: "adversary@1", Sha256: "sha-adv", Content: "Review {{unit.title}}"},
		},
	}
}

func flowExecution(def string) contracts.CreateExecutionRequest {
	return contracts.CreateExecutionRequest{
		RepoPath: "/repo", Spec: "the plan", Model: "opus", Integrate: true, Flow: flowRef(def),
		Tasks: []contracts.ExecutionTask{
			{ID: "sub", Title: "Add Sub", Spec: "scope sub"},
			{ID: "cli", Title: "Add the CLI", Spec: "scope cli", Complexity: "high"},
		},
	}
}

func deliveredFiles(commit, session string, files ...string) contracts.AgentOutput {
	out := delivered(commit, session)
	h, _ := json.Marshal(map[string]any{"summary": "done " + commit, "commit": commit, "files_changed": files})
	out.Handoff = h
	return out
}

// step claims the next action, checks its step and publishes output.
func step(t *testing.T, c *circuit.Circuit, q *work.Queue, want string, output func(contracts.RunnerAction) any) contracts.RunnerAction {
	t.Helper()
	lease, action := claimFor(t, q, "r1", caps("opus", "haiku"))
	require.Equal(t, want, action.StepID, lease.WorkItemID)
	complete(t, c, q, lease, output(action))
	return action
}

func passed(commit string) contracts.ToolOutput { return tested(contracts.OutcomeTestsPassed, commit) }

func flowStatus(t *testing.T, view contracts.ExecutionView) map[string]string {
	t.Helper()
	require.NotNil(t, view.Flow)
	out := map[string]string{}
	for _, s := range view.Flow.Steps {
		out[s.ID] = s.Status
	}
	return out
}

// The pinned flow runs step by step: the prompt is rendered by the server,
// a failing test goes back to the same session with the resume prompt, a
// conditional step is skipped, the adversary's findings go back too, and the
// final stage runs once after the last unit.
func TestFlowRunsThePinnedSteps(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	execution, err := c.Create(ctx, flowExecution(testFlow))
	require.NoError(t, err)
	require.NotNil(t, execution.Flow)
	assert.Equal(t, "F-1", execution.Flow.FlowID)
	assert.Equal(t, 4, execution.Flow.Version)
	assert.True(t, execution.Flow.HasTests)
	assert.Equal(t, "development_system", execution.Flow.Policy)
	assert.Equal(t, "development_system", execution.Policy)
	assert.Equal(t, contracts.ChecksVersion, execution.ChecksVersion)
	assert.Equal(t, 3, execution.MaxCorrections, "the sum of the feedback limits of the unit stage")

	// Unit 1: implement with the rendered prompt.
	var session string
	action := step(t, c, q, "implement", func(a contracts.RunnerAction) any {
		session = a.Agent.SessionID
		return deliveredFiles("c1", session, "README.md")
	})
	assert.Equal(t, "implementer@1", action.Agent.PromptRef)
	assert.Equal(t, "sha-impl", action.Agent.PromptSha256)
	assert.Equal(t, "Branch forge/"+execution.ID+". Unit 1/2 Add Sub: scope sub\nHandoff to {{handoff_path}}. Tests: go test -json ./...", action.Agent.Prompt)
	assert.Equal(t, []string{"go", "test", "-json", "./..."}, action.Agent.TestCommand)

	// The formatter commits; the tests run on its commit.
	action = step(t, c, q, "fmt", func(a contracts.RunnerAction) any {
		out := passed("c1")
		out.Commit = "c1f"
		return out
	})
	assert.True(t, action.Tool.Commit)
	assert.Equal(t, []string{"gofmt", "-w", "."}, action.Tool.Command)
	assert.Equal(t, "c1", action.Tool.TargetCommit)
	action = step(t, c, q, "unit_tests", func(a contracts.RunnerAction) any { return tested(contracts.OutcomeTestsFailed, "c1f") })
	assert.Equal(t, "c1f", action.Tool.TargetCommit)
	assert.Equal(t, contracts.EvaluatorGoTestJSON, action.Tool.Evaluator)
	assert.Equal(t, 600, action.Tool.TimeoutSeconds)

	got, _ := c.Get(ctx, execution.ID)
	assert.Equal(t, contracts.ExecutionCorrecting, got.Status)
	assert.Equal(t, 1, got.Round)
	assert.Equal(t, map[string]string{"implement": "RUNNING", "fmt": "PENDING", "unit_tests": "PENDING", "style": "PENDING", "adversary": "PENDING", "integration": "PENDING", "integrate": "PENDING"}, flowStatus(t, got))

	// The correction resumes the same session on the tested commit.
	lease, action := claimFor(t, q, "r1", caps("opus", "haiku"))
	assert.Equal(t, execution.ID+"-u1-implement-r1", lease.WorkItemID)
	assert.True(t, action.Agent.Resume)
	assert.Equal(t, session, action.Agent.SessionID)
	assert.Equal(t, "c1f", action.Agent.TestedCommit)
	assert.Equal(t, "implementer-fix@1", action.Agent.PromptRef)
	assert.Contains(t, action.Agent.Prompt, "Round 1/2 on c1f:\nCommand: go test")
	assert.Contains(t, action.Agent.Prompt, "--- FAIL: TestSum")
	complete(t, c, q, lease, deliveredFiles("c2", session, "README.md"))

	step(t, c, q, "fmt", func(contracts.RunnerAction) any { return passed("c2") })
	step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return passed("c2") })
	// No Go file changed: style is skipped; the adversary reviews.
	action = step(t, c, q, "adversary", func(a contracts.RunnerAction) any {
		out := delivered("c2", a.Agent.SessionID)
		out.Findings = []contracts.Finding{{Severity: "nit", Title: "naming"}}
		return out
	})
	assert.Equal(t, "Review Add Sub", action.Agent.Prompt)
	assert.NotEqual(t, session, action.Agent.SessionID, "the adversary has a session of its own")
	got, _ = c.Get(ctx, execution.ID)
	for _, ex := range got.Attempts {
		assert.NotEqual(t, "style", ex.StepID, "no Go file changed in unit 1")
	}
	assert.Equal(t, contracts.TaskDone, got.Tasks[0].Status, "a nit does not block")
	assert.Equal(t, "c2", got.Tasks[0].Commit)

	// Unit 2: Go files change, style runs with its model and a new session
	// and changes the code, so the tests run again on its commit; a blocker
	// of the adversary goes back to the implementer.
	var session2 string
	action = step(t, c, q, "implement", func(a contracts.RunnerAction) any {
		session2 = a.Agent.SessionID
		return deliveredFiles("c3", session2, "cmd/cli.go")
	})
	assert.NotEqual(t, session, session2)
	assert.Contains(t, action.Agent.Prompt, "## Tasks already done")
	assert.Contains(t, action.Agent.Prompt, "1. Add Sub (c2) — done c2")
	step(t, c, q, "fmt", func(contracts.RunnerAction) any { return passed("c3") })
	step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return passed("c3") })
	action = step(t, c, q, "style", func(a contracts.RunnerAction) any { return deliveredFiles("c4", a.Agent.SessionID, "cmd/cli.go") })
	assert.Equal(t, "haiku", action.Agent.Model)
	assert.Equal(t, "Style unit Add the CLI", action.Agent.Prompt)
	assert.False(t, action.Agent.Resume)
	assert.NotEqual(t, session2, action.Agent.SessionID)
	action = step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return passed("c4") })
	assert.Equal(t, "c4", action.Tool.TargetCommit)
	action = step(t, c, q, "adversary", func(a contracts.RunnerAction) any {
		out := delivered("c4", a.Agent.SessionID)
		out.Commit = ""
		out.Findings = []contracts.Finding{{Severity: "blocker", Title: "panics on empty input", File: "cmd/cli.go"}}
		return out
	})
	got, _ = c.Get(ctx, execution.ID)
	assert.Equal(t, contracts.ExecutionCorrecting, got.Status)
	assert.Equal(t, "c4", got.LastCommit, "a review without commit keeps the delivery")
	review := got.Attempts[len(got.Attempts)-2]
	require.Equal(t, "adversary", review.StepID)
	assert.Equal(t, "c4", review.TargetCommit, "a review is tied to the commit it reviewed")
	lease, action = claimFor(t, q, "r1", caps("opus", "haiku"))
	assert.Equal(t, "implement", action.StepID)
	assert.True(t, action.Agent.Resume)
	assert.Equal(t, session2, action.Agent.SessionID)
	assert.Equal(t, "c4", action.Agent.TestedCommit)
	assert.Contains(t, action.Agent.Prompt, "Findings:- [blocker] panics on empty input (cmd/cli.go)")
	complete(t, c, q, lease, deliveredFiles("c5", session2, "cmd/cli.go"))
	got, _ = c.Get(ctx, execution.ID)
	fix := got.Attempts[len(got.Attempts)-2]
	require.Equal(t, lease.WorkItemID, fix.WorkItemID)
	assert.Equal(t, "adversary", fix.FeedbackFrom)
	assert.Equal(t, "implementer-fix@1", fix.PromptRef)
	assert.Equal(t, "sha-fix", fix.PromptSha256)
	step(t, c, q, "fmt", func(contracts.RunnerAction) any { return passed("c5") })
	step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return passed("c5") })
	step(t, c, q, "style", func(a contracts.RunnerAction) any { return deliveredFiles("c6", a.Agent.SessionID, "cmd/cli.go") })
	step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return passed("c6") })
	step(t, c, q, "adversary", func(a contracts.RunnerAction) any { return delivered("c6", a.Agent.SessionID) })

	// Final stage: integration tests then integrate, without a unit.
	lease, action = claimFor(t, q, "r1", caps("opus", "haiku"))
	assert.Equal(t, "integration", action.StepID)
	assert.Equal(t, execution.ID+"-integration-r1", lease.WorkItemID, "no unit; the round of the last one")
	assert.Equal(t, "c6", action.Tool.TargetCommit)
	complete(t, c, q, lease, passed("c6"))
	action = step(t, c, q, "integrate", func(contracts.RunnerAction) any { return integrated(contracts.IntegrateModeCommit, "c9") })
	assert.Equal(t, "c6", action.Integrate.Commit, "the commit the integration tests passed on")

	got, _ = c.Get(ctx, execution.ID)
	assert.Equal(t, contracts.ExecutionTestsGreen, got.Status)
	assert.Equal(t, "c6", got.GreenCommit)
	assert.Equal(t, "final", got.Flow.Stage)
	for _, u := range got.Tasks {
		assert.Equal(t, contracts.TaskDone, u.Status)
	}
	_, err = q.Claim(ctx, "r1")
	assert.ErrorIs(t, err, work.ErrNoWork)
}

// Each feedback edge has its own limit; reaching it blocks the task with the
// unit and the step in the reason.
func TestFlowFeedbackLimitBlocks(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	execution, err := c.Create(ctx, flowExecution(testFlow))
	require.NoError(t, err)
	for i, commit := range []string{"c1", "c2", "c3"} {
		lease, action := claimFor(t, q, "r1", caps("opus", "haiku"))
		require.Equal(t, "implement", action.StepID)
		assert.Equal(t, i > 0, action.Agent.Resume)
		complete(t, c, q, lease, delivered(commit, action.Agent.SessionID))
		step(t, c, q, "fmt", func(contracts.RunnerAction) any { return passed(commit) })
		step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return tested(contracts.OutcomeTestsFailed, commit) })
	}
	got, _ := c.Get(ctx, execution.ID)
	assert.Equal(t, contracts.ExecutionWaitingHuman, got.Status)
	assert.Equal(t, "unit 1/2 (Add Sub): unit_tests still failing after 2 corrections; human intervention required", got.BlockedReason)
	assert.Equal(t, contracts.TaskWaiting, got.Tasks[0].Status)
	require.NotNil(t, got.Pause)
	assert.Equal(t, contracts.ExecutionPause{Reason: contracts.PauseLimit, Stage: "task", StepID: "unit_tests", Task: "sub", Message: "unit_tests still failing after 2 corrections; human intervention required",
		FeedbackTo: "implement", TestedCommit: "c3", Diagnostics: got.Pause.Diagnostics, CreatedAt: got.Pause.CreatedAt}, *got.Pause)
	assert.Contains(t, got.Pause.Diagnostics, "Exit code: 1")
	assert.Equal(t, 2, got.Flow.Steps[2].Feedbacks)
	_, err = q.Claim(ctx, "r1")
	assert.ErrorIs(t, err, work.ErrNoWork)

	// A retry keeps the pinned correction prompt and diagnostics, and adds
	// the person's instruction even if the template has no note variable.
	_, err = c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{
		Decision: contracts.DecisionRetry, Note: "No legacy systems; omit that case and continue.",
	})
	require.NoError(t, err)
	_, action := claimFor(t, q, "r1", caps("opus", "haiku"))
	assert.Equal(t, "implement", action.StepID)
	assert.True(t, action.Agent.Resume)
	assert.Equal(t, "c3", action.Agent.TestedCommit)
	assert.Equal(t, "implementer-fix@1", action.Agent.PromptRef)
	assert.Contains(t, action.Agent.Prompt, "--- FAIL: TestSum")
	assert.Contains(t, action.Agent.Prompt, "Instruction from the person on retry\n\nNo legacy systems; omit that case and continue.")
	assert.Empty(t, action.Agent.HumanReply)
}

// A tool with retries runs again in the same round with an item of its own;
// once out of attempts the task blocks. An optional failing tool does not.
func TestFlowRetriesAndOptionalSteps(t *testing.T) {
	def := untestedFlow(`{"id": "lint", "kind": "tool", "tool": "lint", "after": ["implement"], "optional": true},
	    {"id": "flaky", "kind": "tool", "tool": "lint", "after": ["lint"], "max_attempts": 2}`,
		`"lint": {"command": "golangci-lint run"}`)
	c, q := setup(t)
	ctx := context.Background()
	req := flowExecution(def)
	req.Tasks = nil
	execution, err := c.Create(ctx, req)
	require.NoError(t, err)
	assert.False(t, execution.Flow.HasTests)
	assert.Equal(t, "untested", execution.Flow.Policy)
	action := step(t, c, q, "implement", func(a contracts.RunnerAction) any { return delivered("c1", a.Agent.SessionID) })
	assert.Contains(t, action.Agent.Prompt, "Unit 1/1 : \n", "a task without units is one unit")
	step(t, c, q, "lint", func(contracts.RunnerAction) any { return tested(contracts.OutcomeTestsFailed, "c1") })
	lease, _ := claimFor(t, q, "r1", nil)
	assert.Equal(t, execution.ID+"-flaky-r0", lease.WorkItemID)
	complete(t, c, q, lease, tested(contracts.OutcomeTestsFailed, "c1"))
	lease, _ = claimFor(t, q, "r1", nil)
	assert.Equal(t, execution.ID+"-flaky-r0-2", lease.WorkItemID)
	complete(t, c, q, lease, tested(contracts.OutcomeTestsFailed, "c1"))

	got, _ := c.Get(ctx, execution.ID)
	assert.Equal(t, contracts.ExecutionWaitingHuman, got.Status)
	assert.Equal(t, "flaky failed after 2 attempts; human intervention required", got.BlockedReason)
	assert.Equal(t, "FAILED", flowStatus(t, got)["lint"])
}

// A step whose condition cannot be evaluated (the risk of the task is
// unknown) blocks the task unless it is optional; a human step pauses it.
func TestFlowUnevaluableConditionAndHumanStep(t *testing.T) {
	for _, tc := range []struct {
		name, task, status string
	}{
		{"optional is skipped", `{"id": "mut", "kind": "tool", "tool": "t", "after": ["implement"], "when": "risk:high", "optional": true}`, contracts.ExecutionDelivered},
		{"required blocks", `{"id": "mut", "kind": "tool", "tool": "t", "after": ["implement"], "when": "risk:high"}`, contracts.ExecutionBlockedError},
		{"human gate", `{"id": "mut", "kind": "human", "after": ["implement"]}`, contracts.ExecutionWaitingHuman},
	} {
		t.Run(tc.name, func(t *testing.T) {
			def := untestedFlow(tc.task, `"t": {"command": "true"}`)
			c, q := setup(t)
			ctx := context.Background()
			req := flowExecution(def)
			req.Tasks, req.Integrate = nil, false
			execution, err := c.Create(ctx, req)
			require.NoError(t, err)
			step(t, c, q, "implement", func(a contracts.RunnerAction) any { return delivered("c1", a.Agent.SessionID) })
			got, _ := c.Get(ctx, execution.ID)
			assert.Equal(t, tc.status, got.Status, got.BlockedReason)
		})
	}

	// With the risk known, the condition decides.
	def := untestedFlow(`{"id": "mut", "kind": "tool", "tool": "t", "after": ["implement"], "when": "risk:high"}`, `"t": {"command": "true"}`)
	c, q := setup(t)
	req := flowExecution(def)
	req.Tasks, req.Integrate, req.Risk = nil, false, "high"
	execution, err := c.Create(context.Background(), req)
	require.NoError(t, err)
	step(t, c, q, "implement", func(a contracts.RunnerAction) any { return delivered("c1", a.Agent.SessionID) })
	step(t, c, q, "mut", func(contracts.RunnerAction) any { return passed("c1") })
	got, _ := c.Get(context.Background(), execution.ID)
	assert.Equal(t, contracts.ExecutionDelivered, got.Status)
}

func TestFlowIsValidatedWhenTheExecutionIsCreated(t *testing.T) {
	c, _ := setup(t)
	for name, mutate := range map[string]func(*contracts.CreateExecutionRequest){
		"unknown field": func(r *contracts.CreateExecutionRequest) {
			r.Flow.Definition = json.RawMessage(`{"schema_version": 3, "policy": "untested", "checks": {}, "unit": [], "shell": "rm"}`)
		},
		"invalid": func(r *contracts.CreateExecutionRequest) {
			r.Flow.Definition = json.RawMessage(`{"schema_version": 3, "policy": "untested", "checks": {}, "unit": []}`)
		},
		"schema version 1": func(r *contracts.CreateExecutionRequest) {
			r.Flow.Definition = json.RawMessage(`{"schema_version": 1, "phase_type": "development", "steps": [{"id": "a", "kind": "human"}]}`)
		},
		"schema version 2": func(r *contracts.CreateExecutionRequest) { r.Flow.Definition = json.RawMessage(testFlowV2) },
		"schema version 4, until the circuit runs the idea branch lifecycle": func(r *contracts.CreateExecutionRequest) {
			r.Flow.Definition = json.RawMessage(`{"schema_version": 4, "policy": "untested", "checks": {},
			  "unit": [{"id": "implement", "kind": "agent", "prompt": "implementer@1"}], "final": [{"id": "finalize", "kind": "finalize_idea"}]}`)
		},
		"legacy policy, only derived": func(r *contracts.CreateExecutionRequest) {
			r.Flow.Definition = json.RawMessage(`{"schema_version": 3, "policy": "legacy", "checks": {},
			  "unit": [{"id": "implement", "kind": "agent", "prompt": "implementer@1"}]}`)
		},
		"a required check that may be skipped": func(r *contracts.CreateExecutionRequest) {
			r.Flow.Definition = json.RawMessage(strings.Replace(testFlow, `"check": "unit-tests",`, `"check": "unit-tests", "optional": true,`, 1))
		},
		"prompt not pinned": func(r *contracts.CreateExecutionRequest) { r.Flow.Prompts = r.Flow.Prompts[1:] },
		"flow without spec": func(r *contracts.CreateExecutionRequest) { r.Spec = ""; r.Tasks = nil },
	} {
		req := flowExecution(testFlow)
		mutate(&req)
		_, err := c.Create(context.Background(), req)
		assert.ErrorIs(t, err, circuit.ErrInvalid, name)
	}
}

// The progress of the flow survives a restart and the task goes on.
func TestFlowSurvivesRestart(t *testing.T) {
	ctx := context.Background()
	c, q := setup(t)
	store := circuit.NewMemStore()
	require.NoError(t, c.Restore(ctx, store))
	execution, err := c.Create(ctx, flowExecution(testFlow))
	require.NoError(t, err)
	step(t, c, q, "implement", func(a contracts.RunnerAction) any { return delivered("c1", a.Agent.SessionID) })

	restarted := circuit.New(q, func() time.Time { return t0 })
	require.NoError(t, restarted.Restore(ctx, store))
	step(t, restarted, q, "fmt", func(contracts.RunnerAction) any { return passed("c1") })
	step(t, restarted, q, "unit_tests", func(contracts.RunnerAction) any { return tested(contracts.OutcomeTestsFailed, "c1") })
	_, action := claimFor(t, q, "r1", caps("opus", "haiku"))
	assert.Equal(t, "implementer-fix@1", action.Agent.PromptRef, "the pinned prompts are restored")
	got, _ := restarted.Get(ctx, execution.ID)
	assert.Equal(t, 1, got.Round)
}

// A task persisted before flows (with a "fix" step) goes on after a restart
// with the built-in flow; its evidence is rebuilt as pending and its tests
// make it green.
func TestLegacyExecutionIsRestoredOnTheBuiltinFlow(t *testing.T) {
	ctx := context.Background()
	q := work.New(work.NewMemStore(), func() time.Time { return t0 }, time.Minute)
	require.NoError(t, q.Enqueue(ctx, work.WorkItem{ID: "T-old-fix-r1", PhaseStepID: "fix", Kind: "agent", InputGitCommit: "c1", MaxAttempts: 2, Payload: json.RawMessage(`{}`)}))
	store := circuit.NewMemStore()
	req, _ := json.Marshal(devExecution(3))
	view, _ := json.Marshal(contracts.ExecutionView{ID: "T-old", Status: contracts.ExecutionCorrecting, Round: 1, MaxCorrections: 3, SessionID: "s1", LastCommit: "c1", BaseRef: "HEAD", Branch: "forge/T-old"})
	execs, _ := json.Marshal([]map[string]any{
		{"item_id": "T-old-implement-r0", "step_id": "implement", "kind": "agent", "ended_at": t0},
		{"item_id": "T-old-tests-r0", "step_id": "tests", "kind": "tool", "ended_at": t0},
		{"item_id": "T-old-fix-r1", "step_id": "fix", "kind": "agent", "round": 1},
	})
	require.NoError(t, store.Save(ctx, circuit.Record{ID: "T-old", Req: req, View: view, Attempts: execs, CreatedAt: t0}))
	c := circuit.New(q, func() time.Time { return t0 })
	require.NoError(t, c.Restore(ctx, store))

	lease, err := q.Claim(ctx, "r1")
	require.NoError(t, err)
	complete(t, c, q, lease, delivered("c2", "s1"))
	lease, action := claim(t, q, "r1")
	assert.Equal(t, circuit.StepTests, action.StepID)
	assert.Equal(t, "c2", action.Tool.TargetCommit)
	complete(t, c, q, lease, passed("c2"))
	got, _ := c.Get(ctx, "T-old")
	assert.Equal(t, contracts.ExecutionTestsGreen, got.Status)
	assert.Equal(t, "c2", got.GreenCommit)
	assert.Equal(t, "legacy", got.Policy)
	assert.Equal(t, contracts.ChecksVersion, got.ChecksVersion)
	require.NotEmpty(t, got.Events)
	assert.Equal(t, contracts.ReasonChecksRebuilt, got.Events[0].Reason)
}

// The global limit of the task caps the corrections of a unit across every
// feedback edge, below the sum of their own limits.
func TestFlowGlobalCorrectionLimit(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	req := flowExecution(testFlow)
	req.MaxCorrections = intp(1)
	execution, err := c.Create(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, 1, execution.MaxCorrections)
	for i, commit := range []string{"c1", "c2"} {
		lease, action := claimFor(t, q, "r1", caps("opus", "haiku"))
		require.Equal(t, "implement", action.StepID)
		assert.Equal(t, i > 0, action.Agent.Resume)
		complete(t, c, q, lease, delivered(commit, action.Agent.SessionID))
		step(t, c, q, "fmt", func(contracts.RunnerAction) any { return passed(commit) })
		step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return tested(contracts.OutcomeTestsFailed, commit) })
	}
	got, _ := c.Get(ctx, execution.ID)
	assert.Equal(t, contracts.ExecutionWaitingHuman, got.Status)
	assert.Equal(t, 1, got.Round)
}

// The runner learns from the action what the step is: the base of the unit for
// a tool that commits (it squashes into the unit) and the findings output of an
// adversary; an agent that asks a person pauses the task.
func TestFlowActionsCarryWhatTheRunnerNeeds(t *testing.T) {
	def := untestedFlow(`{"id": "fmt", "kind": "tool", "tool": "format", "after": ["implement"]},
	  {"id": "lint", "kind": "tool", "tool": "lint", "after": ["fmt"]},
	  {"id": "adversary", "kind": "agent", "prompt": "adversary@1", "after": ["lint"], "output": "findings"}`,
		`"format": {"command": "gofmt -w .", "commit": true}, "lint": {"command": "true"}`)
	c, q := setup(t)
	ctx := context.Background()
	req := flowExecution(def)
	req.Integrate = false
	execution, err := c.Create(ctx, req)
	require.NoError(t, err)

	action := step(t, c, q, "implement", func(a contracts.RunnerAction) any {
		assert.Empty(t, a.Agent.Output)
		out := deliveredFiles("c1", a.Agent.SessionID, "a.go")
		out.TaskBase = "base0"
		return out
	})
	assert.Equal(t, "", action.Agent.Output)
	action = step(t, c, q, "fmt", func(contracts.RunnerAction) any { return passed("c1") })
	assert.Equal(t, "base0", action.Tool.TaskBase)
	action = step(t, c, q, "lint", func(contracts.RunnerAction) any { return passed("c1") })
	assert.Empty(t, action.Tool.TaskBase, "only a tool that commits needs the base")

	action = step(t, c, q, "adversary", func(a contracts.RunnerAction) any {
		return contracts.AgentOutput{
			Outcome: contracts.OutcomeNeedsHuman, Commit: "c1", SessionID: a.Agent.SessionID,
			Handoff:    json.RawMessage(`{"summary":"s","commit":"c1"}`),
			NeedsHuman: &contracts.NeedsHuman{Questions: []string{"Which one?"}},
		}
	})
	assert.Equal(t, "findings", action.Agent.Output)
	got, _ := c.Get(ctx, execution.ID)
	assert.Equal(t, contracts.ExecutionWaitingHuman, got.Status)
	assert.Contains(t, got.BlockedReason, "adversary asks 1 question(s)")
	assert.Equal(t, "RUNNING", flowStatus(t, got)["adversary"], "the session waits for the answer")
}

// A unit keeps the state of its steps, a skipped one included, once it is
// closed; the unit that runs has none yet, since the flow holds its live
// state, and a task keeps working on units without it.
func TestClosedTaskKeepsTheStateOfItsSteps(t *testing.T) {
	def := untestedFlow(`{"id": "mut", "kind": "tool", "tool": "t", "after": ["implement"], "when": "risk:high", "optional": true}`, `"t": {"command": "true"}`)
	c, q := setup(t)
	ctx := context.Background()
	req := flowExecution(def)
	req.Integrate = false
	execution, err := c.Create(ctx, req)
	require.NoError(t, err)
	assert.Empty(t, execution.Tasks[0].Steps)

	step(t, c, q, "implement", func(a contracts.RunnerAction) any { return delivered("c1", a.Agent.SessionID) })
	got, _ := c.Get(ctx, execution.ID)
	require.Len(t, got.Tasks, 2)
	assert.Equal(t, 1, got.CurrentTask)
	byID := map[string]string{}
	for _, s := range got.Tasks[0].Steps {
		byID[s.ID] = s.Status
	}
	assert.Equal(t, map[string]string{"implement": "DONE", "mut": "SKIPPED"}, byID)
	assert.Empty(t, got.Tasks[1].Steps, "the running unit has no copy")
	assert.Equal(t, "PENDING", flowStatus(t, got)["mut"], "the flow was reset for the next unit")
}
