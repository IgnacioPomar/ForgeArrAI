package runner

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/pkg/contracts"
)

func invokeFake(t *testing.T, mode string, wantResume bool, sessionID string) (Outcome, error, string) {
	return invokeFakeCtx(t, context.Background(), mode, wantResume, sessionID)
}

func invokeFakeCtx(t *testing.T, ctx context.Context, mode string, wantResume bool, sessionID string) (Outcome, error, string) {
	t.Helper()
	fake, err := filepath.Abs("testdata/fake-claude-plan.sh")
	require.NoError(t, err)
	log := filepath.Join(t.TempDir(), "calls.log")
	t.Setenv("FAKE_PLAN_MODE", mode)
	t.Setenv("FAKE_PLAN_LOG", log)
	w := &Worker{cfg: Config{Workdir: t.TempDir(), ClaudeBin: fake}, hub: NewHub(), log: slog.New(slog.DiscardHandler)}
	logFile, err := os.Create(filepath.Join(t.TempDir(), "x.jsonl"))
	require.NoError(t, err)
	defer logFile.Close()
	fam := newClaudeReadOnlyFamily(func(sid string, resume bool) []string {
		return planArgs(&contracts.PlanSpec{Model: "claude-opus-5-5", PermissionMode: "plan"}, sid, resume)
	})
	var parsed *claudeResult
	out, err := w.Invoke(ctx, nil, Request{
		Family: fam, Model: "claude-opus-5-5", Dir: t.TempDir(), Log: logFile,
		SessionID: sessionID, WantResume: wantResume, DeltaPrompt: "Answers to your questions: x", FullPrompt: "full context",
		Acc:    &metricsAcc{start: time.Now()},
		Header: func(label, sid string) string { return label + " " + sid },
		Parse: func(tr Transcript) (bool, error) {
			parsed = tr.(*claudeTranscript).last
			_, rep, err := planResult(parsed)
			return rep, err
		},
	})
	calls, _ := os.ReadFile(log)
	return out, err, string(calls)
}

func TestInvokeNewSessionSendsTheFullPrompt(t *testing.T) {
	out, err, _ := invokeFake(t, "", false, "00000001-0000-4000-8000-000000000000")
	require.NoError(t, err)
	require.NoError(t, out.ParseErr)
	inv := out.Invocation
	assert.Equal(t, "claude", inv.Family)
	assert.False(t, inv.Resumed)
	assert.False(t, inv.Fallback)
	assert.Equal(t, contracts.PromptSentFull, inv.PromptSent)
	require.Len(t, inv.Invocations, 1)
}

func TestInvokeResumeSendsTheDelta(t *testing.T) {
	out, err, calls := invokeFake(t, "", true, "00000001-0000-4000-8000-000000000000")
	require.NoError(t, err)
	require.NoError(t, out.ParseErr)
	assert.True(t, out.Invocation.Resumed)
	assert.True(t, out.Invocation.RequestedResume)
	assert.Equal(t, contracts.PromptSentDelta, out.Invocation.PromptSent)
	assert.Contains(t, calls, " 1 ")
}

func TestInvokeFallsBackToANewSessionWhenTheResumeLoadsNothing(t *testing.T) {
	out, err, _ := invokeFake(t, "resume-fails", true, "00000001-0000-4000-8000-000000000000")
	require.NoError(t, err)
	require.NoError(t, out.ParseErr)
	inv := out.Invocation
	assert.True(t, inv.Fallback)
	assert.True(t, inv.RequestedResume)
	assert.False(t, inv.Resumed)
	assert.True(t, inv.SessionLost)
	assert.True(t, strings.HasPrefix(inv.FallbackReason, "resume of session 00000001-0000-4000-8000-000000000000 failed: "), inv.FallbackReason)
	assert.Equal(t, contracts.PromptSentFull, inv.PromptSent)
	assert.NotEqual(t, "00000001-0000-4000-8000-000000000000", inv.SessionID)
	require.Len(t, inv.Invocations, 2)
	assert.Equal(t, "fallback-stateless", inv.Invocations[1].Label)
}

func TestInvokeRepairsAnInvalidOutputOnce(t *testing.T) {
	out, err, _ := invokeFake(t, "invalid-once", false, "00000001-0000-4000-8000-000000000000")
	require.NoError(t, err)
	require.NoError(t, out.ParseErr)
	assert.True(t, out.Invocation.Repaired)
	require.Len(t, out.Invocation.Invocations, 2)
	assert.Equal(t, "repair", out.Invocation.Invocations[1].Label)
}

func TestInvokeFallbackOnAnEmptyResumeIsNotASessionLoss(t *testing.T) {
	out, err, _ := invokeFake(t, "resume-empty", true, "00000001-0000-4000-8000-000000000000")
	require.NoError(t, err)
	require.NoError(t, out.ParseErr)
	inv := out.Invocation
	assert.True(t, inv.Fallback)
	assert.False(t, inv.SessionLost)
	assert.Contains(t, inv.FallbackReason, "no conversation was loaded")
	assert.Equal(t, contracts.PromptSentFull, inv.PromptSent)
}

func TestInvokeResumeWithoutSessionFallsBackWithoutRunningTheResume(t *testing.T) {
	out, err, calls := invokeFake(t, "", true, "")
	require.NoError(t, err)
	require.NoError(t, out.ParseErr)
	inv := out.Invocation
	assert.True(t, inv.Fallback)
	assert.True(t, inv.RequestedResume)
	assert.False(t, inv.Resumed)
	assert.Contains(t, inv.FallbackReason, "no session id")
	require.Len(t, inv.Invocations, 1)
	assert.Equal(t, "fallback-stateless", inv.Invocations[0].Label)
	assert.Equal(t, 1, strings.Count(calls, "\n"))
}

func TestInvokeFallbackThenRepair(t *testing.T) {
	out, err, _ := invokeFake(t, "resume-fails+invalid-once", true, "00000001-0000-4000-8000-000000000000")
	require.NoError(t, err)
	require.NoError(t, out.ParseErr)
	inv := out.Invocation
	assert.True(t, inv.Fallback)
	assert.True(t, inv.Repaired)
	require.Len(t, inv.Invocations, 3)
	assert.Equal(t, []string{"main", "fallback-stateless", "repair"}, []string{inv.Invocations[0].Label, inv.Invocations[1].Label, inv.Invocations[2].Label})
	assert.Equal(t, inv.Invocations[1].SessionID, inv.Invocations[2].SessionID, "the repair resumes the new session")
}

func TestInvokeFailedRepairLeavesTheParseError(t *testing.T) {
	out, err, _ := invokeFake(t, "invalid-always", false, "00000001-0000-4000-8000-000000000000")
	require.NoError(t, err)
	require.Error(t, out.ParseErr)
	assert.True(t, out.Repairable)
	assert.True(t, out.Invocation.Repaired, "a repair turn ran, even if it did not fix the output")
	require.Len(t, out.Invocation.Invocations, 2)
}

func TestInvokeCancelledContextStopsBeforeRepair(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	out, err, _ := invokeFakeCtx(t, ctx, "slow", true, "00000001-0000-4000-8000-000000000000")
	require.Error(t, err)
	assert.Len(t, out.Invocation.Invocations, 1, "no fallback or repair after the context ended")
}

func TestRunClaudeReadOnlyKeepsTheLegacyFields(t *testing.T) {
	fake, err := filepath.Abs("testdata/fake-claude-plan.sh")
	require.NoError(t, err)
	t.Setenv("FAKE_PLAN_MODE", "resume-fails")
	w := &Worker{cfg: Config{Workdir: t.TempDir(), ClaudeBin: fake}, hub: NewHub(), log: slog.New(slog.DiscardHandler)}
	logFile, err := os.Create(filepath.Join(t.TempDir(), "x.jsonl"))
	require.NoError(t, err)
	defer logFile.Close()
	sid := "00000001-0000-4000-8000-000000000000"
	run, err := w.runClaudeReadOnly(context.Background(), nil, claudeReadOnly{
		who: "planner", model: "claude-opus-5-5", dir: t.TempDir(), log: logFile,
		sessionID: sid, resume: true, prompt: "delta", statelessPrompt: "full", acc: &metricsAcc{start: time.Now()},
		header: func(l, s string) string { return l },
		args: func(s string, r bool) []string {
			return planArgs(&contracts.PlanSpec{Model: "claude-opus-5-5", PermissionMode: "plan"}, s, r)
		},
		parse: func(r *claudeResult) (bool, error) { _, rep, e := planResult(r); return rep, e },
	})
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(run.fallback, "resume of session "+sid+" failed: "), run.fallback)
	assert.Contains(t, run.fallback, "No conversation found")
	assert.NotContains(t, run.fallback, "session lost")
	assert.Equal(t, run.fallback, run.invocation.FallbackReason)
	assert.NotEqual(t, sid, run.sessionID)
	assert.False(t, run.repaired)
}

func TestRunPlanAndElaborateFillTheInvocation(t *testing.T) {
	sid := "00000001-0000-4000-8000-000000000000"
	t.Run("plan", func(t *testing.T) {
		fake, err := filepath.Abs("testdata/fake-claude-plan.sh")
		require.NoError(t, err)
		w := &Worker{cfg: Config{Workdir: t.TempDir(), ClaudeBin: fake}, hub: NewHub(), log: slog.New(slog.DiscardHandler)}
		action := &contracts.RunnerAction{ID: "wi1", StoryID: "idea1", Attempt: 1, Round: 2, MaxCorrections: 3, Plan: &contracts.PlanSpec{
			Model: "claude-opus-5-5", Mode: contracts.RoundModeResume, SessionID: sid, Resume: true,
			Prompt: "Answers to your questions: x", StatelessPrompt: "full", PermissionMode: "plan",
		}}
		out, err := w.runPlan(context.Background(), action, nil)
		require.NoError(t, err)
		require.NotNil(t, out.Invocation)
		assert.Equal(t, "claude", out.Invocation.Family)
		assert.True(t, out.Invocation.Resumed)
		assert.Equal(t, contracts.PromptSentDelta, out.Invocation.PromptSent)
		assert.Equal(t, contracts.RoundModeResume, out.ModeUsed)
		assert.Equal(t, sid, out.SessionID)
		raw, err := json.Marshal(out)
		require.NoError(t, err)
		assert.Contains(t, string(raw), `"invocation":{"family":"claude"`)
		raw, _ = json.Marshal(contracts.PlanOutput{})
		assert.NotContains(t, string(raw), "invocation")
	})
	t.Run("elaborate", func(t *testing.T) {
		fake, err := filepath.Abs("testdata/fake-claude-elaborate.sh")
		require.NoError(t, err)
		w := &Worker{cfg: Config{Workdir: t.TempDir(), ClaudeBin: fake}, hub: NewHub(), log: slog.New(slog.DiscardHandler)}
		action := &contracts.RunnerAction{ID: "wi2", StoryID: "idea1", Attempt: 1, Round: 1, Elaborate: &contracts.ElaborateSpec{
			Tool: contracts.ChatToolClaude, Model: "claude-opus-5-5", Mode: contracts.RoundModeStateless, SessionID: sid,
			Prompt: "hola", StatelessPrompt: "hola", PermissionMode: "plan",
		}}
		out, err := w.runElaborate(context.Background(), action, nil)
		require.NoError(t, err)
		require.NotNil(t, out.Invocation)
		assert.Equal(t, "claude", out.Invocation.Family)
		assert.False(t, out.Invocation.Resumed)
		assert.Equal(t, contracts.PromptSentFull, out.Invocation.PromptSent)
		raw, _ := json.Marshal(contracts.ElaborateOutput{})
		assert.NotContains(t, string(raw), "invocation")
	})
}

func TestInvokeKeepsTheSessionOfAFailedCall(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	sid := "00000001-0000-4000-8000-000000000000"
	out, err, _ := invokeFakeCtx(t, ctx, "slow", false, sid)
	require.Error(t, err)
	assert.Equal(t, sid, out.Invocation.SessionID)
	assert.Equal(t, sid, out.SessionID)
}

func invokeFakeCodex(t *testing.T, mode string, wantResume bool) (Outcome, error, string) {
	t.Helper()
	fake, err := filepath.Abs("testdata/fake-codex.sh")
	require.NoError(t, err)
	log := filepath.Join(t.TempDir(), "codex.log")
	t.Setenv("FAKE_CODEX_MODE", mode)
	t.Setenv("FAKE_CODEX_LOG", log)
	w := &Worker{cfg: Config{Workdir: t.TempDir(), CodexBin: fake}, hub: NewHub(), log: slog.New(slog.DiscardHandler)}
	logFile, err := os.Create(filepath.Join(t.TempDir(), "x.jsonl"))
	require.NoError(t, err)
	defer logFile.Close()
	runDir := t.TempDir()
	fam := &codexFamily{model: "gpt-5", schemaPath: filepath.Join(runDir, "s.json"), runDir: runDir, prompt: "Answer the last message of the conversation on stdin."}
	out, err := w.Invoke(context.Background(), nil, Request{
		Family: fam, Model: "gpt-5", Dir: t.TempDir(), Log: logFile,
		SessionID: "ignored", WantResume: wantResume, DeltaPrompt: "delta", FullPrompt: "full context",
		Acc:    &metricsAcc{start: time.Now()},
		Header: func(label, sid string) string { return label },
		Parse: func(Transcript) (bool, error) {
			raw, rerr := os.ReadFile(fam.lastPath)
			var res contracts.ElaborationOutput
			if err := decodeFinal(raw, rerr, &res); err != nil {
				return true, err
			}
			return true, res.Validate()
		},
	})
	calls, _ := os.ReadFile(log)
	return out, err, string(calls)
}

func TestInvokeCodexNeverResumes(t *testing.T) {
	out, err, calls := invokeFakeCodex(t, "", true)
	require.NoError(t, err)
	require.NoError(t, out.ParseErr)
	inv := out.Invocation
	assert.Equal(t, "codex", inv.Family)
	assert.True(t, inv.RequestedResume)
	assert.False(t, inv.Resumed)
	assert.False(t, inv.Fallback, "a family that cannot resume does not fall back")
	assert.Equal(t, contracts.PromptSentFull, inv.PromptSent)
	assert.Equal(t, "thread-elab", inv.SessionID)
	assert.Equal(t, 1, strings.Count(calls, "\n"))
}

func TestInvokeCodexRepairsWithTheValidationError(t *testing.T) {
	out, err, calls := invokeFakeCodex(t, "invalid-once", false)
	require.NoError(t, err)
	require.NoError(t, out.ParseErr)
	assert.True(t, out.Invocation.Repaired)
	require.Len(t, out.Invocation.Invocations, 2)
	step := out.Invocation.Invocations[1]
	assert.Equal(t, "repair", step.Label)
	assert.False(t, step.Resumed)
	assert.Equal(t, contracts.PromptSentFull, step.PromptSent)
	assert.Equal(t, 2, strings.Count(calls, "\n"))
}

func TestInvokeCodexInvalidAfterRepairLeavesTheParseError(t *testing.T) {
	out, err, _ := invokeFakeCodex(t, "invalid", false)
	require.NoError(t, err)
	require.Error(t, out.ParseErr)
	assert.True(t, out.Invocation.Repaired)
}

func TestInvokeCodexFailedRepairIsACLIFailure(t *testing.T) {
	out, err, _ := invokeFakeCodex(t, "fail-repair", false)
	require.NoError(t, err)
	require.Error(t, out.RepairErr)
	require.Error(t, out.ParseErr, "the first output stays")
	require.Len(t, out.Invocation.Invocations, 2)
	assert.Equal(t, "repair", out.Invocation.Invocations[1].Label)
	assert.NotEmpty(t, out.Invocation.Invocations[1].Error)
}

func codexWorker(t *testing.T) *Worker {
	fake, err := filepath.Abs("testdata/fake-codex.sh")
	require.NoError(t, err)
	return &Worker{cfg: Config{Workdir: t.TempDir(), CodexBin: fake}, hub: NewHub(), log: slog.New(slog.DiscardHandler)}
}

func TestRunReviewRepairsWithTheErrorAndFillsTheInvocation(t *testing.T) {
	t.Setenv("FAKE_CODEX_MODE", "invalid-once")
	w := codexWorker(t)
	action := &contracts.RunnerAction{ID: "wi3", StoryID: "idea1", Attempt: 1, Round: 1, Review: &contracts.ReviewSpec{
		Provider: "codex", Model: "gpt-5", Prompt: "Review the plan.", Input: "# Plan to review\nx",
	}}
	out, err := w.runReview(context.Background(), action, nil)
	require.NoError(t, err)
	require.NotNil(t, out.Invocation)
	inv := out.Invocation
	assert.Equal(t, "codex", inv.Family)
	assert.True(t, inv.Repaired)
	assert.False(t, inv.Resumed)
	assert.Equal(t, contracts.PromptSentFull, inv.PromptSent)
	require.Len(t, inv.Invocations, 2)
	assert.Equal(t, "main", inv.Invocations[0].Label)
	assert.Equal(t, "repair", inv.Invocations[1].Label)
	assert.Equal(t, "thread-fake", out.ThreadID)
	assert.Len(t, out.Result.Findings, 2)
	raw, _ := json.Marshal(contracts.ReviewOutput{})
	assert.NotContains(t, string(raw), "invocation")
}

func TestRunReviewFailedRepairIsAgentFailed(t *testing.T) {
	t.Setenv("FAKE_CODEX_MODE", "fail-repair")
	w := codexWorker(t)
	action := &contracts.RunnerAction{ID: "wi4", StoryID: "idea1", Attempt: 1, Round: 1, Review: &contracts.ReviewSpec{
		Provider: "codex", Model: "gpt-5", Prompt: "Review the plan.", Input: "# Plan to review\nx",
	}}
	_, err := w.runReview(context.Background(), action, nil)
	var de *deliveryError
	require.ErrorAs(t, err, &de)
	assert.Equal(t, "agent_failed", de.kind)
}

func TestRunElaborateCodexFillsTheInvocation(t *testing.T) {
	t.Setenv("FAKE_CODEX_MODE", "invalid-once")
	w := codexWorker(t)
	action := &contracts.RunnerAction{ID: "wi5", StoryID: "idea1", Attempt: 1, Round: 1, Elaborate: &contracts.ElaborateSpec{
		Tool: contracts.ChatToolCodex, Model: "gpt-5", Prompt: "hola", StatelessPrompt: "hola",
	}}
	out, err := w.runElaborate(context.Background(), action, nil)
	require.NoError(t, err)
	require.NotNil(t, out.Invocation)
	assert.Equal(t, "codex", out.Invocation.Family)
	assert.True(t, out.Invocation.Repaired)
	assert.True(t, out.Repaired)
	assert.Equal(t, contracts.PromptSentFull, out.Invocation.PromptSent)
	assert.Equal(t, contracts.RoundModeStateless, out.ModeUsed)
	require.Len(t, out.Invocation.Invocations, 2)
}

func TestInvokeClaudeFailedRepairKeepsTheParseError(t *testing.T) {
	out, err, _ := invokeFake(t, "fail-repair", false, "00000001-0000-4000-8000-000000000000")
	require.NoError(t, err)
	require.Error(t, out.ParseErr)
	require.Error(t, out.RepairErr)
	require.Len(t, out.Invocation.Invocations, 2)
}

func TestRunPlanFailedRepairIsInvalidOutput(t *testing.T) {
	fake, err := filepath.Abs("testdata/fake-claude-plan.sh")
	require.NoError(t, err)
	t.Setenv("FAKE_PLAN_MODE", "fail-repair")
	w := &Worker{cfg: Config{Workdir: t.TempDir(), ClaudeBin: fake}, hub: NewHub(), log: slog.New(slog.DiscardHandler)}
	action := &contracts.RunnerAction{ID: "wi6", StoryID: "idea1", Attempt: 1, Round: 1, MaxCorrections: 3, Plan: &contracts.PlanSpec{
		Model: "claude-opus-5-5", Mode: contracts.RoundModeStateless, SessionID: "00000001-0000-4000-8000-000000000000",
		Prompt: "full", StatelessPrompt: "full", PermissionMode: "plan",
	}}
	_, err = w.runPlan(context.Background(), action, nil)
	var de *deliveryError
	require.ErrorAs(t, err, &de)
	assert.Equal(t, "invalid_output", de.kind)
}
