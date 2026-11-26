package runner

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/pkg/client"
	"dor/pkg/contracts"
)

// claudeRun runs the fake CLI doing nothing (no-commit, unless the test sets another mode) with enf and returns
// the stream, the error and the arguments the CLI received (empty if it did
// not run).
func claudeRun(t *testing.T, ctx context.Context, enf *contracts.AgentEnforcement) (*claudeStream, error, string) {
	t.Helper()
	fake, err := filepath.Abs("testdata/fake-claude.sh")
	require.NoError(t, err)
	argsLog := filepath.Join(t.TempDir(), "args.log")
	t.Setenv("FAKE_CLAUDE_ARGS_LOG", argsLog)
	if os.Getenv("FAKE_CLAUDE_MODE") == "" {
		t.Setenv("FAKE_CLAUDE_MODE", "no-commit")
	}
	w := &Worker{cfg: Config{Workdir: t.TempDir(), ClaudeBin: fake}, hub: NewHub(), log: slog.New(slog.DiscardHandler)}
	logFile, err := os.Create(filepath.Join(t.TempDir(), "agent.jsonl"))
	require.NoError(t, err)
	defer logFile.Close()
	stream, _, runErr := w.invokeAgent(ctx, agentCall{dir: t.TempDir(), model: "claude-haiku-5-5", sessionID: "00000001-0000-4000-8000-000000000000",
		full: "implement", handoffPath: filepath.Join(t.TempDir(), "handoff.json"), log: logFile, enforcement: enf,
		header: func(label, _ string) string { return label }})
	logged, _ := os.ReadFile(argsLog)
	return stream, runErr, string(logged)
}

func TestInvokeAgentImposesTheSnapshotLimits(t *testing.T) {
	enf := &contracts.AgentEnforcement{MaxBudgetUSD: 2.5, TimeoutSeconds: 60, DisallowedTools: []string{"Task", "Agent"}}
	stream, err, args := claudeRun(t, context.Background(), enf)
	require.NoError(t, err)
	assert.True(t, stream.done)
	assert.Equal(t, "--session-id 00000001-0000-4000-8000-000000000000 --model claude-haiku-5-5 --max-budget-usd 2.5 --disallowedTools Task,Agent\n", args,
		"the cost cap carries the balance and the variadic tool ban goes last")
}

func TestInvokeAgentWithoutEnforcementPassesNoLimits(t *testing.T) {
	_, err, args := claudeRun(t, context.Background(), nil)
	require.NoError(t, err)
	assert.Equal(t, "--session-id 00000001-0000-4000-8000-000000000000 --model claude-haiku-5-5\n", args)
	_, err, args = claudeRun(t, context.Background(), &contracts.AgentEnforcement{TimeoutSeconds: 60})
	require.NoError(t, err)
	assert.NotContains(t, args, "--max-budget-usd")
	assert.NotContains(t, args, "--disallowedTools", "subagents allowed: no ban")
}

func TestInvokeAgentRefusesWhatTheCLICannotImpose(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_NO_ENFORCE", "1")
	var de *deliveryError
	_, err, args := claudeRun(t, context.Background(), &contracts.AgentEnforcement{MaxBudgetUSD: 1, DisallowedTools: []string{"Task"}})
	require.True(t, errors.As(err, &de))
	assert.Equal(t, "capability_missing", de.kind)
	assert.Contains(t, de.msg, contracts.CapabilityBudgetCap)
	assert.Contains(t, de.msg, contracts.CapabilityDisallowTools)
	assert.Empty(t, args, "the CLI is not run without the control")

	// What is not set is not required.
	_, err, _ = claudeRun(t, context.Background(), &contracts.AgentEnforcement{TimeoutSeconds: 60})
	require.NoError(t, err)
}

func TestInvokeAgentStopsAtTheTimeLimit(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_SLEEP", "30")
	start := time.Now()
	var de *deliveryError
	_, err, _ := claudeRun(t, context.Background(), &contracts.AgentEnforcement{TimeoutSeconds: 1})
	require.True(t, errors.As(err, &de), "%v", err)
	assert.Equal(t, "time_limit", de.kind)
	assert.Less(t, time.Since(start), 20*time.Second, "the process is killed")

	// A stop of the runner is not the time limit.
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(300*time.Millisecond, cancel)
	_, err, _ = claudeRun(t, ctx, &contracts.AgentEnforcement{TimeoutSeconds: 60})
	require.Error(t, err)
	assert.False(t, errors.As(err, &de))
}

func TestInvokeAgentReportsTheCostCapAsBudgetExhausted(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_MODE", "over-budget")
	var de *deliveryError
	stream, err, _ := claudeRun(t, context.Background(), &contracts.AgentEnforcement{MaxBudgetUSD: 0.4})
	require.True(t, errors.As(err, &de), "%v", err)
	assert.Equal(t, "budget_exhausted", de.kind)
	assert.Contains(t, de.msg, "$0.4")
	assert.Contains(t, de.msg, "0.5000", "the message carries the cost the CLI reported")
	assert.Equal(t, 0.5, stream.costUSD)

	// Without a cap the same ending is a plain failure.
	_, err, _ = claudeRun(t, context.Background(), nil)
	require.Error(t, err)
	assert.False(t, errors.As(err, &de))
}

func TestInvokeAgentReportsModelUsage(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_MODEL_USAGE", `{"claude-sonnet-5-5":{"costUSD":0.01},"claude-haiku-5-5":{"costUSD":0.002}}`)
	stream, err, _ := claudeRun(t, context.Background(), nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"claude-haiku-5-5", "claude-sonnet-5-5"}, stream.models)
	assert.JSONEq(t, `{"claude-sonnet-5-5":{"costUSD":0.01},"claude-haiku-5-5":{"costUSD":0.002}}`, string(stream.modelUsage))
}

func TestDisallowedToolsFlagSpelling(t *testing.T) {
	assert.Equal(t, "--disallowedTools", disallowedToolsFlag("  --disallowedTools, --disallowed-tools <tools...>"))
	assert.Equal(t, "--disallowed-tools", disallowedToolsFlag("  --disallowed-tools <tools...>  Tools to deny"))
	assert.Empty(t, disallowedToolsFlag("  --allowedTools <tools...>"))

	enf := &contracts.AgentEnforcement{MaxBudgetUSD: 0.5, DisallowedTools: []string{"Task", "Agent"}}
	budget, tools := enforcementArgs("--max-budget-usd --disallowed-tools", enf)
	assert.Equal(t, []string{"--max-budget-usd", "0.5"}, budget)
	assert.Equal(t, []string{"--disallowed-tools", "Task,Agent"}, tools, "the spelling of the installed CLI")
}

// A partial CLI is reported by what it lacks, and only for the controls set.
func TestCheckEnforcementReportsOnlyTheMissingCapability(t *testing.T) {
	enf := &contracts.AgentEnforcement{MaxBudgetUSD: 1, DisallowedTools: []string{"Task"}}
	assert.NoError(t, checkEnforcement("--max-budget-usd --disallowed-tools", enf), "either spelling of the ban is enough")
	assert.NoError(t, checkEnforcement("", nil))

	var de *deliveryError
	err := checkEnforcement("--max-budget-usd", enf)
	require.True(t, errors.As(err, &de))
	assert.Equal(t, "capability_missing", de.kind)
	assert.Contains(t, de.msg, contracts.CapabilityDisallowTools)
	assert.NotContains(t, de.msg, contracts.CapabilityBudgetCap)

	err = checkEnforcement("--disallowedTools", enf)
	require.True(t, errors.As(err, &de))
	assert.Contains(t, de.msg, contracts.CapabilityBudgetCap)
	assert.NotContains(t, de.msg, contracts.CapabilityDisallowTools)

	// What is not set is not required.
	assert.NoError(t, checkEnforcement("", &contracts.AgentEnforcement{TimeoutSeconds: 5}))
	assert.NoError(t, checkEnforcement("--disallowedTools", &contracts.AgentEnforcement{DisallowedTools: []string{"Task"}}))
}

// agentAction is an implementation of the fake CLI in a worktree of a task
// repository, with the enforcement enf.
func agentAction(t *testing.T, r runnerRepo, enf *contracts.AgentEnforcement) (*Worker, *contracts.RunnerAction) {
	t.Helper()
	fake, err := filepath.Abs("testdata/fake-claude.sh")
	require.NoError(t, err)
	w := &Worker{cfg: Config{Workdir: r.workdir, RepoRoot: r.clone, ClaudeBin: fake}, hub: NewHub(), log: slog.New(slog.DiscardHandler)}
	action := &contracts.RunnerAction{ID: "wi-1", ExecutionID: "T-1", StepID: "implement", Attempt: 1, Workspace: r.ws("T-1"),
		Agent: &contracts.AgentSpec{Spec: "sum", SessionID: "00000001-0000-4000-8000-000000000000", Enforcement: enf}}
	return w, action
}

// Through runAgent: the enforcement of the spec reaches the CLI, and the
// delivery carries the models the CLI reported, also when the agent stops to
// ask a person.
func TestRunAgentImposesTheSpecAndReportsModelUsage(t *testing.T) {
	usage := `{"claude-sonnet-5-5":{"costUSD":0.01},"claude-haiku-5-5":{"costUSD":0.002}}`
	for _, mode := range []string{"deliver", "ask"} {
		t.Run(mode, func(t *testing.T) {
			r := newRunnerRepo(t)
			argsLog := filepath.Join(t.TempDir(), "args.log")
			t.Setenv("FAKE_CLAUDE_ARGS_LOG", argsLog)
			t.Setenv("FAKE_CLAUDE_MODEL_USAGE", usage)
			t.Setenv("FAKE_CLAUDE_USAGE", `{"input_tokens":5,"output_tokens":3}`)
			want := contracts.OutcomeDelivered
			if mode == "ask" {
				t.Setenv("FAKE_CLAUDE_MODE", "ask")
				want = contracts.OutcomeNeedsHuman
			}
			w, action := agentAction(t, r, &contracts.AgentEnforcement{MaxBudgetUSD: 2, TimeoutSeconds: 60, DisallowedTools: []string{"Task", "Agent"}})
			out, err := w.runAgent(context.Background(), action, nil)
			require.NoError(t, err)
			assert.Equal(t, want, out.Outcome)
			assert.Equal(t, []string{"claude-haiku-5-5", "claude-sonnet-5-5"}, out.ModelsUsed)
			assert.JSONEq(t, usage, string(out.ModelUsage))
			assert.JSONEq(t, `{"input_tokens":5,"output_tokens":3}`, string(out.Usage))
			logged, err := os.ReadFile(argsLog)
			require.NoError(t, err)
			assert.Contains(t, string(logged), "--max-budget-usd 2 --disallowedTools Task,Agent")
		})
	}
}

// A run cut at the cost cap or the time limit keeps its kind (not
// agent_failed) and carries the metrics of the run.
func TestRunAgentFailsWithTheKindAndMetricsOfACutRun(t *testing.T) {
	t.Run("cost cap", func(t *testing.T) {
		r := newRunnerRepo(t)
		t.Setenv("FAKE_CLAUDE_MODE", "over-budget")
		t.Setenv("FAKE_CLAUDE_MODEL_USAGE", `{"claude-haiku-5-5":{"costUSD":0.5}}`)
		w, action := agentAction(t, r, &contracts.AgentEnforcement{MaxBudgetUSD: 0.4})
		_, err := w.runAgent(context.Background(), action, nil)
		var de *deliveryError
		var me *meteredError
		require.True(t, errors.As(err, &de), "%v", err)
		assert.Equal(t, "budget_exhausted", de.kind)
		require.True(t, errors.As(err, &me))
		require.NotNil(t, me.metrics.CostUSD)
		assert.Equal(t, 0.5, *me.metrics.CostUSD)
		assert.Equal(t, []string{"claude-haiku-5-5"}, me.metrics.ModelsUsed)
	})
	t.Run("time limit", func(t *testing.T) {
		r := newRunnerRepo(t)
		t.Setenv("FAKE_CLAUDE_SLEEP", "30")
		w, action := agentAction(t, r, &contracts.AgentEnforcement{TimeoutSeconds: 1})
		_, err := w.runAgent(context.Background(), action, nil)
		var de *deliveryError
		var me *meteredError
		require.True(t, errors.As(err, &de), "%v", err)
		assert.Equal(t, "time_limit", de.kind)
		require.True(t, errors.As(err, &me))
		assert.Nil(t, me.metrics.CostUSD, "a killed run reports no cost")
		assert.Equal(t, 0.0, me.metrics.CostCapUSD, "no cap, none to count")
		assert.GreaterOrEqual(t, me.metrics.DurationMS, int64(900))
	})
	t.Run("capability missing carries no metrics", func(t *testing.T) {
		r := newRunnerRepo(t)
		t.Setenv("FAKE_CLAUDE_NO_ENFORCE", "1")
		w, action := agentAction(t, r, &contracts.AgentEnforcement{MaxBudgetUSD: 1})
		_, err := w.runAgent(context.Background(), action, nil)
		var de *deliveryError
		var me *meteredError
		require.True(t, errors.As(err, &de), "%v", err)
		assert.Equal(t, "capability_missing", de.kind)
		assert.False(t, errors.As(err, &me))
	})
}

// The recovery that opens another session because the original is gone keeps
// the limits of the spec.
func TestRecoveryFallbackKeepsTheEnforcement(t *testing.T) {
	r := newRunnerRepo(t)
	ctx := context.Background()
	ws := r.ws("T-recovery")
	tw, err := prepareExecutionWorkspace(ctx, r.workdir, r.clone, "T-recovery", ws)
	require.NoError(t, err)
	base := mustGit(t, tw.dir, "rev-parse", "HEAD")
	calls := filepath.Join(t.TempDir(), "calls")
	t.Setenv("RECOVERY_TEST_CALLS", calls)
	cli := filepath.Join(t.TempDir(), "fake-claude")
	require.NoError(t, os.WriteFile(cli, []byte(`#!/bin/sh
if [ "$1" = "--help" ]; then echo "--max-budget-usd --disallowedTools"; exit 0; fi
skip=0; out=""
for a in "$@"; do
  if [ $skip = 1 ]; then skip=0; continue; fi
  if [ "$a" = -p ]; then skip=1; continue; fi
  out="$out $a"
done
echo "$out" >> "$RECOVERY_TEST_CALLS"
case "$*" in
  *--resume*) echo 'No conversation found with session ID: old' >&2; exit 1 ;;
esac
echo done > done.txt
git add done.txt
git commit -qm 'finish'
printf '{"summary":"recovered","commit":"%s"}' "$(git rev-parse HEAD)" > "$FORGE_HANDOFF_PATH"
printf '{"type":"result","subtype":"success","session_id":"new","total_cost_usd":0.25,"num_turns":1}\n'
`), 0o755))
	w := &Worker{cfg: Config{Workdir: r.workdir, RepoRoot: r.clone, ClaudeBin: cli}, hub: NewHub(), log: slog.New(slog.DiscardHandler)}
	enf := &contracts.AgentEnforcement{MaxBudgetUSD: 1.5, DisallowedTools: []string{"Task"}}
	_, err = w.runAgent(ctx, &contracts.RunnerAction{ID: "retry", ExecutionID: "T-recovery", Attempt: 1, Workspace: ws, InputGitCommit: base,
		Agent: &contracts.AgentSpec{Spec: "finish", SessionID: "old", Recovery: true, Resume: true, Enforcement: enf}}, nil)
	require.NoError(t, err)
	raw, err := os.ReadFile(calls)
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	require.Len(t, lines, 2, "the resume and the new session")
	assert.Contains(t, lines[0], "--resume old")
	assert.Contains(t, lines[1], "--session-id")
	for _, l := range lines {
		assert.Contains(t, l, "--max-budget-usd 1.5")
		assert.Contains(t, l, "--disallowedTools Task")
	}
}

// The metrics of a failed run travel in the failure the runner publishes.
func TestPublishFailureCarriesTheMetrics(t *testing.T) {
	var got contracts.FailureRequest
	ts := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		require.NoError(t, json.NewDecoder(req.Body).Decode(&got))
		rw.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(ts.Close)
	api, err := client.NewRunner(ts.URL, ts.Client())
	require.NoError(t, err)
	w := &Worker{cfg: Config{RunnerID: "r1"}, api: api, hub: NewHub()}
	cost := 0.5
	w.publishFailure(&contracts.RunnerAction{ID: "wi-1", Attempt: 2}, "budget_exhausted", false, "cap", slog.New(slog.DiscardHandler),
		&contracts.FailureMetrics{CostUSD: &cost, DurationMS: 7, ModelsUsed: []string{"m"}})
	assert.Equal(t, "budget_exhausted", got.ErrorKind)
	require.NotNil(t, got.Metrics)
	assert.Equal(t, 0.5, *got.Metrics.CostUSD)
	assert.Equal(t, []string{"m"}, got.Metrics.ModelsUsed)
}

// A delivery that fails after the CLI ran (no commit, dirty tree, bad
// handoff) still spent: its failure carries the metrics of the run and the
// cap it ran with.
func TestRunAgentDeliveryFailuresCarryTheMetrics(t *testing.T) {
	r := newRunnerRepo(t)
	t.Setenv("FAKE_CLAUDE_MODE", "no-commit")
	t.Setenv("FAKE_CLAUDE_COST", "0.3")
	t.Setenv("FAKE_CLAUDE_USAGE", `{"input_tokens":9}`)
	t.Setenv("FAKE_CLAUDE_MODEL_USAGE", `{"claude-haiku-5-5":{"costUSD":0.3}}`)
	w, action := agentAction(t, r, &contracts.AgentEnforcement{MaxBudgetUSD: 2})
	_, err := w.runAgent(context.Background(), action, nil)
	var de *deliveryError
	var me *meteredError
	require.True(t, errors.As(err, &de), "%v", err)
	assert.Equal(t, "agent_delivery_invalid", de.kind)
	assert.Contains(t, de.msg, "did not create a new commit")
	require.True(t, errors.As(err, &me), "the metrics of the run go with the failure")
	require.NotNil(t, me.metrics.CostUSD)
	assert.Equal(t, 0.3, *me.metrics.CostUSD)
	assert.Equal(t, 2.0, me.metrics.CostCapUSD)
	assert.JSONEq(t, `{"input_tokens":9}`, string(me.metrics.Usage))
	assert.Equal(t, []string{"claude-haiku-5-5"}, me.metrics.ModelsUsed)
}

// Only a run the runner killed at the time limit is charged the cost cap it
// ran with; a CLI that fails without a result sends the time it ran, no cap.
func TestFailureMetricsChargeTheCapOnlyToAKilledRun(t *testing.T) {
	t.Run("killed at the time limit with a cap", func(t *testing.T) {
		r := newRunnerRepo(t)
		t.Setenv("FAKE_CLAUDE_SLEEP", "30")
		w, action := agentAction(t, r, &contracts.AgentEnforcement{MaxBudgetUSD: 1.5, TimeoutSeconds: 1})
		_, err := w.runAgent(context.Background(), action, nil)
		var me *meteredError
		require.True(t, errors.As(err, &me), "%v", err)
		assert.Equal(t, "time_limit", me.kind)
		assert.Nil(t, me.metrics.CostUSD)
		assert.Equal(t, 1.5, me.metrics.CostCapUSD)
	})
	t.Run("crash without a result", func(t *testing.T) {
		r := newRunnerRepo(t)
		t.Setenv("FAKE_CLAUDE_MODE", "crash")
		t.Setenv("FAKE_CLAUDE_SLEEP", "0.1")
		w, action := agentAction(t, r, &contracts.AgentEnforcement{MaxBudgetUSD: 1.5, TimeoutSeconds: 60})
		_, err := w.runAgent(context.Background(), action, nil)
		var me *meteredError
		require.True(t, errors.As(err, &me), "%v", err)
		assert.Equal(t, "agent_failed", me.kind)
		assert.Nil(t, me.metrics.CostUSD)
		assert.Zero(t, me.metrics.CostCapUSD, "a run that spent nothing is not charged the cap")
		assert.Positive(t, me.metrics.DurationMS)
	})
}

// A run cut at the cost cap or the time limit leaves what the agent did not
// commit in a WIP commit on its branch, so that the session resumes there
// once a person extends the budget; the failure names the commit and the
// base of the unit. Another failure commits nothing.
func TestRunAgentCommitsTheWorkInProgressOfACutRun(t *testing.T) {
	for _, tc := range []struct {
		name, kind string
		env        map[string]string
		enf        *contracts.AgentEnforcement
	}{
		{"cost cap", "budget_exhausted", map[string]string{"FAKE_CLAUDE_MODE": "over-budget"}, &contracts.AgentEnforcement{MaxBudgetUSD: 0.4}},
		{"time limit", "time_limit", map[string]string{"FAKE_CLAUDE_SLEEP": "30"}, &contracts.AgentEnforcement{TimeoutSeconds: 1}},
		{"crash", "agent_failed", map[string]string{"FAKE_CLAUDE_MODE": "crash", "FAKE_CLAUDE_SLEEP": "0.1"}, &contracts.AgentEnforcement{MaxBudgetUSD: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRunnerRepo(t)
			t.Setenv("FAKE_CLAUDE_DIRTY", "1")
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			w, action := agentAction(t, r, tc.enf)
			action.Agent.Task = &contracts.AgentTask{ID: "a", Title: "A", Index: 1, Total: 1}
			dir := filepath.Join(r.workdir, "executions", "T-1", "worktree")
			_, err := w.runAgent(context.Background(), action, nil)
			var me *meteredError
			require.True(t, errors.As(err, &me), "%v", err)
			assert.Equal(t, tc.kind, me.kind)
			if tc.kind == "agent_failed" {
				assert.Empty(t, me.metrics.WIPCommit)
				assert.Contains(t, mustGit(t, dir, "status", "--porcelain"), "wip.txt", "left as it was")
				return
			}
			head := mustGit(t, dir, "rev-parse", "HEAD")
			assert.Equal(t, head, me.metrics.WIPCommit)
			assert.Empty(t, mustGit(t, dir, "status", "--porcelain"), "nothing left uncommitted")
			assert.Contains(t, mustGit(t, dir, "log", "-1", "--format=%s"), "wip(implement)")
			assert.Equal(t, mustGit(t, dir, "rev-parse", "HEAD~1"), me.metrics.TaskBase)
		})
	}
}

// The calls to the tools that launch subagents are counted from the stream,
// in a delivery and in the metrics of a failed run: the circuit only checks
// the models of a run that delegated.
func TestRunAgentCountsTheDelegations(t *testing.T) {
	t.Run("delivery", func(t *testing.T) {
		r := newRunnerRepo(t)
		t.Setenv("FAKE_CLAUDE_DELEGATE", "Task Read Agent Bash")
		w, action := agentAction(t, r, &contracts.AgentEnforcement{MaxBudgetUSD: 2})
		out, err := w.runAgent(context.Background(), action, nil)
		require.NoError(t, err)
		assert.Equal(t, 2, out.Delegations)
	})
	t.Run("none", func(t *testing.T) {
		r := newRunnerRepo(t)
		t.Setenv("FAKE_CLAUDE_DELEGATE", "Read Bash")
		w, action := agentAction(t, r, nil)
		out, err := w.runAgent(context.Background(), action, nil)
		require.NoError(t, err)
		assert.Zero(t, out.Delegations)
	})
	t.Run("failed run", func(t *testing.T) {
		r := newRunnerRepo(t)
		t.Setenv("FAKE_CLAUDE_DELEGATE", "Task")
		t.Setenv("FAKE_CLAUDE_MODE", "over-budget")
		w, action := agentAction(t, r, &contracts.AgentEnforcement{MaxBudgetUSD: 0.4})
		_, err := w.runAgent(context.Background(), action, nil)
		var me *meteredError
		require.True(t, errors.As(err, &me), "%v", err)
		assert.Equal(t, 1, me.metrics.Delegations)
	})
}

// The models of the subagents are read from the events of the stream that
// belong to a delegation: not the main agent, not the synthetic messages of
// the CLI, nor the auxiliary models that only appear in modelUsage.
func TestRunAgentReportsTheModelsOfTheSubagents(t *testing.T) {
	r := newRunnerRepo(t)
	t.Setenv("FAKE_CLAUDE_DELEGATE", "Task")
	t.Setenv("FAKE_CLAUDE_SUBAGENT_MODELS", "claude-sonnet-5-5 <synthetic> claude-opus-5-5 claude-sonnet-5-5")
	t.Setenv("FAKE_CLAUDE_MODEL_USAGE", `{"claude-sonnet-5-5":{},"claude-opus-5-5":{},"claude-haiku-5-5":{}}`)
	w, action := agentAction(t, r, nil)
	out, err := w.runAgent(context.Background(), action, nil)
	require.NoError(t, err)
	assert.Equal(t, 1, out.Delegations)
	assert.Equal(t, []string{"claude-opus-5-5", "claude-sonnet-5-5"}, out.SubagentModels)
	assert.Equal(t, []string{"claude-haiku-5-5", "claude-opus-5-5", "claude-sonnet-5-5"}, out.ModelsUsed, "the whole run, with the auxiliary model")
}
