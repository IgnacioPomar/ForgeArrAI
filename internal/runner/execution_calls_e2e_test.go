package runner_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/internal/planning"
	"dor/internal/runner"
	"dor/internal/server"
	"dor/internal/space"
	"dor/internal/store"
	"dor/internal/store/db"
	"dor/internal/store/storetest"
	"dor/internal/work"
	"dor/internal/workflows"
	"dor/pkg/client"
	"dor/pkg/contracts"
)

// The recording of the calls of a task, through the whole stack: the server
// with planning and circuit on a database, and a runner with a fake CLI.
// The idea runs a flow with a tool and an adversary; every agent execution
// leaves one llm_calls row (executor or adversary) with the estimate of the
// runner, every tool execution one command_runs row, and the cost of the
// calls adds up to the cost of the implementation run.
func TestExecutionCallsAreRecordedEndToEnd(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.com")
	t.Setenv("FAKE_CLAUDE_COST", "0.5")
	t.Setenv("FAKE_CLAUDE_USAGE", `{"input_tokens":10,"output_tokens":5}`)
	ctx := context.Background()

	pool := storetest.New(t)
	queue := work.New(store.NewWorkStore(pool), time.Now, 5*time.Second)
	plans := planning.New(pool, queue, planning.Config{PlanModels: []string{"claude-opus-5-5", "claude-haiku-5-5"}}, time.Now, nil)
	flowSvc := workflows.New(pool, nil, time.Now, nil)
	executions := circuit.New(queue, time.Now)
	plans.SetExecutions(executions)
	plans.SetFlows(flowSvc)
	executions.SetBranchTaken(plans.StoryBranchTaken)
	executions.SetStoryBranchRecorder(plans.RecordStoryBranch)
	executions.SetTaskBranchRecorder(plans.RecordTaskBranch)
	executions.SetPublications(plans)
	executions.SetIntegrations(plans)
	ts := httptest.NewServer(server.NewHandler(server.Deps{Queue: queue, Planning: plans, Executions: executions}))
	t.Cleanup(ts.Close)

	// The flow: implement, tests, adversary.
	_, err := flowSvc.CreateSkill(ctx, contracts.CreatePromptRequest{Key: "fake-review", Name: "fake-review", Role: "adversary",
		Content: "FAKE_REVIEW unit {{unit.title}}. Handoff: {{handoff_path}}"})
	require.NoError(t, err)
	_, err = flowSvc.PublishSkill(ctx, "fake-review")
	require.NoError(t, err)
	const seedFlowID = "01900000-0000-7000-8000-0000000000f1"
	_, err = flowSvc.SaveWorkflowDraft(ctx, seedFlowID, contracts.SaveFlowDraftRequest{Definition: json.RawMessage(`{
	  "schema_version": 3, "policy": "development",
	  "checks": {"unit-tests": {"type": "unit", "scope": "unit", "required": true},
	             "review": {"type": "review", "scope": "unit", "required": true}},
	  "unit": [{"id": "implement", "kind": "agent", "prompt": "implementer@1", "session": "unit"},
	           {"id": "unit_tests", "kind": "tool", "tool": "unit-tests", "after": ["implement"], "check": "unit-tests",
	            "on_fail": {"feedback_to": "implement", "max_attempts": 2}},
	           {"id": "adversary", "kind": "agent", "prompt": "fake-review@1", "session": "new", "after": ["unit_tests"], "check": "review",
	            "output": "findings", "on_findings": {"feedback_to": "implement", "max_attempts": 1}}],
	  "final": [{"id": "integrate", "kind": "integrate"}],
	  "tools": {"unit-tests": {"command": "go test -json -count=1 ./...", "evaluator": "go-test-json"}}}`)})
	require.NoError(t, err)
	_, err = flowSvc.PublishWorkflow(ctx, seedFlowID)
	require.NoError(t, err)

	// The repository of the notebook: an origin and the clone of the runner.
	root := t.TempDir()
	origin, clone := filepath.Join(root, "origin.git"), filepath.Join(root, "clone")
	gitOut(t, root, "clone", "-q", "--bare", demoRepo(t), origin)
	gitOut(t, root, "clone", "-q", origin, clone)
	spaces := space.New(pool, time.Now, nil)
	nb, err := spaces.Create(ctx, contracts.CreateSpaceRequest{ParentID: &[]string{space.PersonalID}[0], Type: "service", Name: "demo"})
	require.NoError(t, err)
	_, err = spaces.AddRepository(ctx, nb.ID, contracts.AddRepositoryRequest{Role: "source", URL: "file://" + origin, DefaultBranch: "main"})
	require.NoError(t, err)

	// An approved plan without units (the legacy plan runs as one implicit
	// unit), published by hand as the planner would.
	story, err := plans.CreateStory(ctx, contracts.CreateStoryRequest{Title: "Sum", Body: "Make Sum add.", SpaceID: nb.ID, MaxRounds: 3})
	require.NoError(t, err)
	planCaps := []string{contracts.CapabilityPlanClaude, "plan:claude/claude-opus-5-5"}
	plans.RunnerSeen(ctx, "planner", planCaps, nil)
	_, err = plans.StartRound(ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, err := queue.ClaimFor(ctx, "planner", planCaps)
	require.NoError(t, err)
	plans.Leased(ctx, lease)
	raw, err := json.Marshal(contracts.PlanOutput{Outcome: contracts.OutcomePlanned, SessionID: "s1", ModeUsed: contracts.RoundModeResume,
		Result:  contracts.PlanResult{Status: contracts.PlanReady, Summary: "s", PlanMarkdown: "# Plan\n\nSum.", Questions: []contracts.PlanQuestion{}, Assumptions: []string{}},
		Metrics: contracts.RunMetrics{CostUSD: 1, NumTurns: 2, ModelsUsed: []string{"claude-opus-5-5"}}})
	require.NoError(t, err)
	_, err = queue.Complete(ctx, work.ResultSubmission{WorkItemID: lease.WorkItemID, RunnerID: "planner", Attempt: lease.Attempt,
		InputGitCommit: lease.InputGitCommit, IdempotencyKey: lease.WorkItemID, Output: raw})
	require.NoError(t, err)
	require.NoError(t, plans.ResultAccepted(ctx, lease.WorkItemID, raw))
	for _, stmt := range []string{ // a plan that predates the selection policy
		`DELETE FROM findings WHERE review_id IN (SELECT v.id FROM reviews v JOIN runs r ON r.id = v.run_id WHERE v.story_id = $1 AND v.plan_version = 1 AND r.kind = 'plan')`,
		`DELETE FROM reviews v USING runs r WHERE r.id = v.run_id AND v.story_id = $1 AND v.plan_version = 1 AND r.kind = 'plan'`,
		`DELETE FROM task_selection_events WHERE story_id = $1 AND plan_version = 1`,
		`DELETE FROM task_selections WHERE story_id = $1 AND plan_version = 1`,
		`UPDATE plan_versions SET selection_policy_version = NULL WHERE story_id = $1 AND version = 1`,
	} {
		_, err := pool.Exec(ctx, stmt, story.ID)
		require.NoError(t, err)
	}
	require.NoError(t, plans.Approve(ctx, story.ID, 1))

	// The runner that implements it.
	fake, err := filepath.Abs("testdata/fake-claude.sh")
	require.NoError(t, err)
	api, err := client.NewRunner(ts.URL, ts.Client())
	require.NoError(t, err)
	w := runner.NewWorker(runner.Config{
		RunnerID: "runner-impl", Workdir: t.TempDir(), RepoRoot: clone, ClaudeBin: fake, PollInterval: 20 * time.Millisecond,
		Agents: []contracts.AgentInfo{{CLI: "claude", Models: []string{"claude-haiku-5-5"},
			Features: []string{contracts.CapabilityBudgetCap, contracts.CapabilityDisallowTools, contracts.CapabilityEffort}}},
	}, api, slog.New(slog.DiscardHandler))
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = w.Run(runCtx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	var execution contracts.ExecutionView
	deadline := time.Now().Add(30 * time.Second)
	for {
		execution, err = plans.Execute(ctx, story.ID, contracts.ExecuteRequest{Model: "claude-haiku-5-5"})
		if err == nil {
			break
		}
		require.True(t, time.Now().Before(deadline), "the runner never announced itself: %v", err)
		time.Sleep(50 * time.Millisecond)
	}
	var view contracts.ExecutionView
	for deadline = time.Now().Add(90 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		view, err = executions.Get(ctx, execution.ID)
		require.NoError(t, err)
		if view.Status == contracts.ExecutionTestsGreen || view.Status == contracts.ExecutionDelivered || view.Status == contracts.ExecutionWaitingHuman ||
			view.Status == contracts.ExecutionBlockedFailure || view.Status == contracts.ExecutionBlockedCorrectionLimit || view.Status == contracts.ExecutionBlockedError {
			break
		}
	}
	require.Contains(t, []string{contracts.ExecutionTestsGreen, contracts.ExecutionDelivered}, view.Status, view.BlockedReason)

	// The circuit reaches the final status before planning has applied the last
	// result: wait for the implementation run to end, which happens after the
	// last call is recorded.
	q := db.New(pool)
	var run db.Run
	for deadline = time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		attempts, err := q.ListStepAttemptsOfExecution(ctx, execution.ID)
		require.NoError(t, err)
		if len(attempts) == 0 {
			continue
		}
		run, err = q.GetRun(ctx, attempts[0].RunID)
		require.NoError(t, err)
		if run.Status != contracts.RunQueued && run.Status != contracts.RunRunning {
			break
		}
	}
	require.NotEmpty(t, run.ID)
	require.NotEqual(t, contracts.RunRunning, run.Status, "the run of the task never ended")
	calls, err := q.ListLLMCallsByExecution(ctx, execution.ID)
	require.NoError(t, err)
	cmds, err := q.ListCommandRunsByExecution(ctx, execution.ID)
	require.NoError(t, err)
	attempts, err := q.ListStepAttemptsOfExecution(ctx, execution.ID)
	require.NoError(t, err)
	byItem := map[string]db.StepAttempt{}
	for _, a := range attempts {
		byItem[a.WorkItemID] = a
	}

	agents, tools, adversaries := 0, 0, 0
	for _, ex := range view.Attempts {
		switch ex.Kind {
		case "agent":
			agents++
		case "tool":
			tools++
		}
	}
	require.Len(t, calls, agents, "one call per agent execution")
	require.Len(t, cmds, tools, "one command per tool execution")
	require.NotZero(t, agents)
	require.NotZero(t, tools)

	total := 0.0
	corrections := 0
	for i, c := range calls {
		wantRole := "executor"
		if c.StepID == "adversary" {
			wantRole = "adversary"
			adversaries++
			require.NotNil(t, c.FindingsCount, c.WorkItemID)
		}
		assert.Equal(t, wantRole, c.Role, c.WorkItemID)
		assert.Equal(t, "implementation", c.Phase)
		assert.Equal(t, "succeeded", c.Status)
		require.NotNil(t, c.StepAttemptID, c.WorkItemID)
		// The row was opened at the lease and closed with the Invocation of the runner.
		assert.NotNil(t, c.EndedAt, c.WorkItemID)
		assert.NotEmpty(t, c.PromptRef, c.WorkItemID)
		assert.NotEmpty(t, c.AgentSessionID, c.WorkItemID)
		assert.Equal(t, map[bool]string{true: contracts.PromptSentDelta, false: contracts.PromptSentFull}[c.Resumed], c.PromptSent, c.WorkItemID)
		if c.Role == "adversary" {
			assert.Equal(t, "fake-review@1", c.SkillRef)
		} else {
			// A correction applies the skill of the step and its own.
			skills := "implementer@1"
			if c.PromptRef == "implementer-fix@2" {
				skills = "implementer@1,implementer-fix@2"
				corrections++
			}
			assert.Equal(t, skills, c.SkillRef, c.WorkItemID)
		}
		var refs map[string]any
		require.NoError(t, json.Unmarshal(c.InputRefs, &refs))
		assert.Len(t, refs["instructions_sha256"], 64, c.WorkItemID)
		assert.Equal(t, byItem[c.WorkItemID].ID, *c.StepAttemptID)
		require.NotNil(t, c.CostUsd, c.WorkItemID)
		total += *c.CostUsd
		require.NotNil(t, c.EstInputTokens, "call %d has the estimate of the runner", i)
		require.NotNil(t, c.EstOutputTokens)
		assert.Equal(t, "chars4-v1", c.EstMethod)
		assert.Positive(t, *c.EstInputTokens)
		require.NotNil(t, c.InputTokens, "and the usage of the CLI")
		assert.EqualValues(t, 10, *c.InputTokens)
	}
	assert.Positive(t, corrections, "the flow corrected at least once")
	assert.NotZero(t, adversaries, "the adversary has its own role")
	for _, c := range cmds {
		assert.Equal(t, "go test -json -count=1 ./...", c.Command)
		assert.NotNil(t, c.ExitCode)
		assert.NotEmpty(t, c.Outcome)
		assert.Equal(t, byItem[c.WorkItemID].ID, c.StepAttemptID)
	}

	require.Equal(t, run.ID, derefStr(calls[0].RunID))
	require.NotNil(t, run.CostUsd)
	assert.InDelta(t, *run.CostUsd, total, 1e-9, "the calls add up to the cost of the implementation run")
}

func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
