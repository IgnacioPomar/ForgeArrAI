package store

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/store/db"
)

// seedTraceRun adds a finished plan run of idea I-1 with its work item and
// returns the step attempt of task T-1 on that run; the traces point to them.
func seedTraceRun(t *testing.T, ctx context.Context, pool *pgxpool.Pool) db.InsertStepAttemptParams {
	t.Helper()
	_, err := pool.Exec(ctx, `INSERT INTO prompt_blobs (sha256, name, content) VALUES ('p-trace', 'prompt', 'x')`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO work_items (id, kind, status, available_at, output_schema)
		VALUES ('W-1', 'plan', 'DONE', now(), '{}')`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO runs (id, story_id, kind, round, work_item_id, status, provider,
		story_version, prompt_sha256, schema_sha256, input, created_at)
		VALUES ('R-1', 'I-1', 'plan', 1, 'W-1', 'succeeded', 'claude', 1, 'p-trace', 'p-trace', '{}', now())`)
	require.NoError(t, err)
	return db.InsertStepAttemptParams{
		RunID: "R-1", ExecutionID: "T-1", StepID: "implement", WorkItemID: "W-1", LeaseAttempt: 1, StartedAt: time.Now().UTC(),
	}
}

func traceString(v string) *string { return &v }

func traceInt(v int64) *int64 { return &v }

func traceInt32(v int32) *int32 { return &v }

func traceFloat(v float64) *float64 { return &v }

// traceCall is a call of the run R-1; estMethod, when set, marks the call as
// estimated by the runner.
func traceCall(lease int32, phase, role string, cost float64, estMethod string) db.InsertLLMCallParams {
	p := db.InsertLLMCallParams{
		StoryID: traceString("I-1"), ExecutionID: "T-1", RunID: traceString("R-1"), WorkItemID: "W-1", LeaseAttempt: lease,
		Phase: phase, Role: role, Status: "succeeded", CostUsd: traceFloat(cost),
		StartedAt: time.Now().UTC(), CreatedAt: time.Now().UTC(), InputRefs: json.RawMessage(`{}`),
	}
	if estMethod != "" {
		p.EstMethod = estMethod
		p.EstInputTokens = traceInt(100)
		p.EstOutputTokens = traceInt(20)
	}
	return p
}

// The traces of the calls and of the commands roll back and apply again. A
// lease yields one row, and the traces must be deleted before the step attempts
// and the runs they point to.
func TestLLMCallsMigration(t *testing.T) {
	ctx, pool, provider := openIdeaBranchesSchema(t)
	assert.True(t, tableExists(t, ctx, pool, "llm_calls"))
	assert.True(t, tableExists(t, ctx, pool, "command_runs"))

	q := db.New(pool)
	attempt, err := q.InsertStepAttempt(ctx, seedTraceRun(t, ctx, pool))
	require.NoError(t, err)

	// A call is one invocation of a model, written by lease. A resend that carries
	// no tokens keeps the ones the CLI reported before.
	call := traceCall(1, "plan", "planner", 0.5, "")
	call.PromptSha256 = traceString("p-trace")
	call.InputTokens = traceInt(300)
	call.OutputTokens = traceInt(40)
	require.NoError(t, q.InsertLLMCall(ctx, call))
	resend := traceCall(1, "plan", "planner", 0.5, "")
	resend.PromptSha256 = traceString("p-trace")
	require.NoError(t, q.InsertLLMCall(ctx, resend))
	calls, err := q.ListLLMCallsByStory(ctx, traceString("I-1"))
	require.NoError(t, err)
	require.Len(t, calls, 1)
	assert.Equal(t, "planner", calls[0].Role)
	assert.Nil(t, calls[0].StepAttemptID)
	require.NotNil(t, calls[0].InputTokens)
	assert.Equal(t, int64(300), *calls[0].InputTokens)

	// The lease of an executor step links the call to its attempt. A first write
	// without the estimate is completed by the write that carries it.
	exec := traceCall(2, "implementation", "executor", 1.25, "")
	exec.StepAttemptID = traceInt(attempt.ID)
	exec.StepID = "implement"
	require.NoError(t, q.InsertLLMCall(ctx, exec))
	exec.EstMethod = "chars4-v1"
	exec.EstInputTokens = traceInt(100)
	exec.EstOutputTokens = traceInt(20)
	require.NoError(t, q.InsertLLMCall(ctx, exec))
	byAttempt, err := q.ListLLMCallsByStepAttempt(ctx, traceInt(attempt.ID))
	require.NoError(t, err)
	require.Len(t, byAttempt, 1)
	assert.Equal(t, "chars4-v1", byAttempt[0].EstMethod)
	require.NotNil(t, byAttempt[0].EstInputTokens)
	assert.Equal(t, int64(100), *byAttempt[0].EstInputTokens)

	// Neither an unknown role nor a lease 0 is accepted.
	assert.Error(t, q.InsertLLMCall(ctx, traceCall(3, "plan", "wizard", 0, "")))
	assert.Error(t, q.InsertLLMCall(ctx, traceCall(0, "plan", "planner", 0, "")))

	// A call whose CLI reported only the input tokens: its output is estimated,
	// so the call counts as estimated.
	half := traceCall(4, "review", "reviewer", 0, "chars4-v1")
	half.InputTokens = traceInt(10)
	require.NoError(t, q.InsertLLMCall(ctx, half))

	// The CLI tokens are summed apart; the combined ones take the estimate of the
	// column the CLI did not report. A call with an estimate counts as estimated.
	totals, err := q.SumLLMCallsByStory(ctx, traceString("I-1"))
	require.NoError(t, err)
	assert.Equal(t, int64(3), totals.Calls)
	assert.Equal(t, int64(2), totals.EstimatedCalls)
	assert.InDelta(t, 1.75, totals.CostUsd, 1e-9)
	assert.Equal(t, int64(310), totals.InputTokens)
	assert.Equal(t, int64(200), totals.EstInputTokens)
	assert.Equal(t, int64(410), totals.CombinedInputTokens)
	assert.Equal(t, int64(80), totals.CombinedOutputTokens)
	byTask, err := q.SumLLMCallsByExecution(ctx, "T-1")
	require.NoError(t, err)
	assert.Equal(t, int64(3), byTask.Calls)
	assert.Equal(t, int64(2), byTask.EstimatedCalls)
	assert.Equal(t, int64(410), byTask.CombinedInputTokens)

	// A command is one execution of a tool step, linked to its attempt.
	cmd := db.InsertCommandRunParams{
		StoryID: "I-1", ExecutionID: "T-1", RunID: "R-1", StepAttemptID: attempt.ID, WorkItemID: "W-1",
		LeaseAttempt: 1, StepID: "implement", Command: "go test ./...", Dir: "/w", ExitCode: traceInt32(127),
		Outcome: "failed", Classification: "missing_executable", Diagnostic: "go: not found",
		StartedAt: time.Now().UTC(),
	}
	require.NoError(t, q.InsertCommandRun(ctx, cmd))
	require.NoError(t, q.InsertCommandRun(ctx, cmd))
	commands, err := q.ListCommandRunsByStepAttempt(ctx, attempt.ID)
	require.NoError(t, err)
	require.Len(t, commands, 1)
	assert.Equal(t, int32(127), *commands[0].ExitCode)
	byIdea, err := q.ListCommandRunsByStory(ctx, "I-1")
	require.NoError(t, err)
	assert.Len(t, byIdea, 1)

	// The step attempts stay referenced while the traces exist; once they are
	// deleted, the idea's runs and attempts go too.
	assert.Error(t, q.DeleteStepAttemptsByStory(ctx, "I-1"))
	require.NoError(t, q.DeleteLLMCallsByStory(ctx, "I-1"))
	require.NoError(t, q.DeleteCommandRunsByStory(ctx, "I-1"))
	require.NoError(t, q.DeleteStepAttemptsByStory(ctx, "I-1"))
	require.NoError(t, q.DeleteRunsByStory(ctx, "I-1"))

	_, err = provider.DownTo(ctx, 27)
	require.NoError(t, err)
	assert.False(t, tableExists(t, ctx, pool, "llm_calls"))
	assert.False(t, tableExists(t, ctx, pool, "command_runs"))
	_, err = provider.Up(ctx)
	require.NoError(t, err)
	assert.True(t, tableExists(t, ctx, pool, "llm_calls"))
	assert.True(t, tableExists(t, ctx, pool, "command_runs"))
}

// A resend of a call with an empty task or empty references keeps what the
// first write stored.
func TestLLMCallResendKeepsTheStoredTaskAndRefs(t *testing.T) {
	ctx, pool, _ := openIdeaBranchesSchema(t)
	q := db.New(pool)
	seedTraceRun(t, ctx, pool)

	first := traceCall(1, "plan", "planner", 0.5, "")
	first.InputRefs = json.RawMessage(`{"plan_version":2,"round":1}`)
	first.ModelsUsed = []string{"claude-opus-5-5", "claude-haiku-5-5"}
	require.NoError(t, q.InsertLLMCall(ctx, first))

	resend := traceCall(1, "plan", "planner", 0.5, "")
	resend.ExecutionID = ""
	resend.InputRefs = json.RawMessage(`{}`)
	resend.ModelsUsed = []string{}
	require.NoError(t, q.InsertLLMCall(ctx, resend))

	calls, err := q.ListLLMCallsByStory(ctx, traceString("I-1"))
	require.NoError(t, err)
	require.Len(t, calls, 1)
	assert.Equal(t, "T-1", calls[0].ExecutionID)
	require.JSONEq(t, `{"plan_version":2,"round":1}`, string(calls[0].InputRefs))
	assert.Equal(t, []string{"claude-opus-5-5", "claude-haiku-5-5"}, calls[0].ModelsUsed, "an empty list keeps the stored models")
	byTask, err := q.ListLLMCallsByExecution(ctx, "T-1")
	require.NoError(t, err)
	assert.Len(t, byTask, 1)

	// A resend that carries references replaces the stored ones.
	newer := traceCall(1, "plan", "planner", 0.5, "")
	newer.InputRefs = json.RawMessage(`{"plan_version":3}`)
	require.NoError(t, q.InsertLLMCall(ctx, newer))
	calls, err = q.ListLLMCallsByStory(ctx, traceString("I-1"))
	require.NoError(t, err)
	require.Len(t, calls, 1)
	require.JSONEq(t, `{"plan_version":3}`, string(calls[0].InputRefs))
}

// A command is written first while it runs and again when it ends: a resend
// fills the exit code, keeps it when it carries NULL, and overwrites the outcome
// and the classification.
func TestCommandRunResendFillsAndKeepsTheExitCode(t *testing.T) {
	ctx, pool, _ := openIdeaBranchesSchema(t)
	q := db.New(pool)
	attempt, err := q.InsertStepAttempt(ctx, seedTraceRun(t, ctx, pool))
	require.NoError(t, err)

	cmd := db.InsertCommandRunParams{
		StoryID: "I-1", ExecutionID: "T-1", RunID: "R-1", StepAttemptID: attempt.ID, WorkItemID: "W-1",
		LeaseAttempt: 1, StepID: "implement", Command: "go test ./...", Dir: "/w", TargetCommit: "abc",
		Outcome: "running", Diagnostic: "boot",
		StartedAt: time.Now().UTC(),
	}
	require.NoError(t, q.InsertCommandRun(ctx, cmd))
	first, err := q.ListCommandRunsByStepAttempt(ctx, attempt.ID)
	require.NoError(t, err)
	require.Len(t, first, 1)
	assert.Nil(t, first[0].ExitCode)
	assert.Nil(t, first[0].EndedAt, "a running command has no end")
	assert.Equal(t, "running", first[0].Outcome)

	// The command ends: the exit code is filled and the outcome overwritten.
	done := cmd
	ended := time.Now().UTC()
	done.EndedAt = &ended
	done.ExitCode = traceInt32(1)
	done.Outcome = "failed"
	done.Classification = "test_failure"
	done.Diagnostic = ""
	require.NoError(t, q.InsertCommandRun(ctx, done))
	rows, err := q.ListCommandRunsByStepAttempt(ctx, attempt.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.NotNil(t, rows[0].ExitCode)
	assert.Equal(t, int32(1), *rows[0].ExitCode)
	assert.Equal(t, "failed", rows[0].Outcome)
	assert.Equal(t, "test_failure", rows[0].Classification)
	assert.Equal(t, "boot", rows[0].Diagnostic, "an empty diagnostic keeps the stored one")
	assert.Equal(t, "/w", rows[0].Dir)
	assert.Equal(t, "abc", rows[0].TargetCommit)

	// A later write without exit code keeps it, and its outcome replaces the last one.
	later := cmd
	later.ExitCode = nil
	later.Outcome = "cancelled"
	later.Classification = "cancelled"
	require.NoError(t, q.InsertCommandRun(ctx, later))
	rows, err = q.ListCommandRunsByStepAttempt(ctx, attempt.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.NotNil(t, rows[0].ExitCode)
	assert.Equal(t, int32(1), *rows[0].ExitCode)
	assert.Equal(t, "cancelled", rows[0].Outcome)
	assert.Equal(t, "cancelled", rows[0].Classification)

	// A resend that carries a later start keeps the earlier one.
	restarted := cmd
	restarted.StartedAt = cmd.StartedAt.Add(time.Hour)
	require.NoError(t, q.InsertCommandRun(ctx, restarted))
	rows, err = q.ListCommandRunsByStepAttempt(ctx, attempt.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.WithinDuration(t, cmd.StartedAt, rows[0].StartedAt, time.Millisecond)
}

// The CHECK constraints pin the allowed phases, roles and statuses: a value
// outside them is rejected, and each role has its own valid row.
func TestLLMCallCheckConstraintsPinTheAllowedValues(t *testing.T) {
	ctx, pool, _ := openIdeaBranchesSchema(t)
	q := db.New(pool)
	seedTraceRun(t, ctx, pool)

	phaseOf := map[string]string{
		"elaborator": "elaboration",
		"planner":    "plan",
		"reviewer":   "review",
		"executor":   "implementation",
		"adversary":  "implementation",
		"resolver":   "integration",
	}
	lease := int32(1)
	for role, phase := range phaseOf {
		require.NoError(t, q.InsertLLMCall(ctx, traceCall(lease, phase, role, 0, "")), role)
		lease++
	}
	rows, err := q.ListLLMCallsByStory(ctx, traceString("I-1"))
	require.NoError(t, err)
	assert.Len(t, rows, len(phaseOf))

	assert.Error(t, q.InsertLLMCall(ctx, traceCall(lease, "deploy", "planner", 0, "")), "unknown phase")
	assert.Error(t, q.InsertLLMCall(ctx, traceCall(lease, "plan", "wizard", 0, "")), "unknown role")
	badStatus := traceCall(lease, "plan", "planner", 0, "")
	badStatus.Status = "paused"
	assert.Error(t, q.InsertLLMCall(ctx, badStatus), "unknown status")
}
