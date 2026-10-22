package runner

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/pkg/client"
	"dor/pkg/contracts"
)

func TestSquashTask(t *testing.T) {
	ctx := context.Background()
	r := newRunnerRepo(t)
	dir, base := deliver(t, r, "T-1", "base.txt")

	// One commit stays as it is.
	one := commitFile(t, dir, "one.txt", "1\n")
	got, err := squashTask(ctx, dir, base)
	require.NoError(t, err)
	assert.Equal(t, one, got)

	// Several become one with the message of the first and every change.
	commitFile(t, dir, "two.txt", "2\n")
	commitFile(t, dir, "three.txt", "3\n")
	got, err = squashTask(ctx, dir, base)
	require.NoError(t, err)
	assert.Equal(t, got, mustGit(t, dir, "rev-parse", "HEAD"))
	assert.Equal(t, base, mustGit(t, dir, "rev-parse", "HEAD~1"))
	assert.Equal(t, "change one.txt", mustGit(t, dir, "log", "-1", "--format=%s"))
	assert.Equal(t, "one.txt\nthree.txt\ntwo.txt", mustGit(t, dir, "diff", "--name-only", base, "HEAD"))
	assert.Empty(t, mustGit(t, dir, "status", "--porcelain"))

	// No commit, a HEAD off the base or a merge are invalid deliveries.
	var de *deliveryError
	_, err = squashTask(ctx, dir, got)
	require.True(t, errors.As(err, &de))
	assert.Equal(t, "agent_delivery_invalid", de.kind)
	_, err = squashTask(ctx, dir, commitFile(t, r.clone, "elsewhere.txt", "x\n"))
	require.True(t, errors.As(err, &de))
	assert.Contains(t, de.msg, "does not descend")

	mustGit(t, dir, "checkout", "-q", "-b", "side", base)
	commitFile(t, dir, "side.txt", "s\n")
	mustGit(t, dir, "checkout", "-q", "forge/T-1")
	mustGit(t, dir, "merge", "-q", "--no-edit", "side")
	_, err = squashTask(ctx, dir, base)
	require.True(t, errors.As(err, &de))
	assert.Contains(t, de.msg, "merge")
}

func TestEffortArgs(t *testing.T) {
	assert.Equal(t, []string{"--effort", "high"}, effortArgs("  --effort <level>  Effort level", "high"))
	assert.Equal(t, []string{"--settings", `{"effortLevel":"max"}`}, effortArgs("  --model <model>", "max"))
}

func TestImplementPromptOfATask(t *testing.T) {
	action := &contracts.RunnerAction{Workspace: &contracts.Workspace{Branch: "forge/x"}, Agent: &contracts.AgentSpec{
		Spec:          "# Whole plan",
		Task:          &contracts.AgentTask{ID: "cli", Title: "Add the CLI", Index: 2, Total: 3, Spec: "Scope of the CLI"},
		PreviousTasks: []contracts.TaskSummary{{ID: "sub", Title: "Add Sub", Commit: "0123456789abcdef", Summary: "Sub added"}},
	}}
	p := implementPrompt(action, "/tmp/h.json")
	assert.Contains(t, p, "## The story\n\n# Whole plan")
	assert.NotContains(t, p, "Full plan")
	assert.Contains(t, p, "## Current task 2/3: Add the CLI\n\nScope of the CLI")
	assert.Contains(t, p, "## Tasks already done")
	assert.Contains(t, p, "1. Add Sub (0123456789) — Sub added")
	assert.Contains(t, p, "Implement ONLY this task")
	assert.NotContains(t, implementPrompt(&contracts.RunnerAction{Workspace: action.Workspace, Agent: &contracts.AgentSpec{Spec: "x"}}, "/h"), "unit")
	assert.Equal(t, "━━ implementación · Task 2/3 · por defecto/por defecto · ronda 0 · sesión  — Add the CLI", agentHeader("implementación", action))
}

// A prompt rendered by the server only lacks the handoff path; the rest of it
// is used as it is.
func TestServerPrompt(t *testing.T) {
	assert.Equal(t, "Write {{ spec }} to /tmp/h.json then /tmp/h.json", serverPrompt("Write {{ spec }} to {{handoff_path}} then {{handoff_path}}", "/tmp/h.json"))
}

func integrateTasks(t *testing.T, r runnerRepo, execution, commit string, tasks int) contracts.IntegrateOutput {
	t.Helper()
	w := &Worker{cfg: Config{Workdir: r.workdir, RepoRoot: r.clone}, hub: NewHub()}
	out, err := w.runIntegrate(context.Background(), &contracts.RunnerAction{
		Kind: contracts.KindIntegrate, ExecutionID: execution, StepID: "integrate", Workspace: r.ws(execution),
		Integrate: &contracts.IntegrateSpec{TargetBranch: "main", Commit: commit, Tasks: tasks},
	}, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	return out
}

// N units, N commits: the branch stays for a manual integration; one unit
// is still fast-forwarded.
func TestIntegrateTasks(t *testing.T) {
	r := newRunnerRepo(t)
	main := mustGit(t, r.clone, "rev-parse", "main")
	_, head := deliver(t, r, "T-1", "one.txt", "two.txt")
	out := integrateTasks(t, r, "T-1", head, 2)
	assert.Equal(t, contracts.IntegrateModeBranch, out.Mode)
	assert.Equal(t, 2, out.Commits)
	assert.Contains(t, out.Reason, "2 Tasks")
	assert.NotContains(t, out.Reason, "aviso")
	assert.Equal(t, main, mustGit(t, r.clone, "rev-parse", "main"))
	assert.Contains(t, integrationLine(out), "pendiente de integrar a mano")

	_, head = deliver(t, r, "T-2", "three.txt", "four.txt", "five.txt")
	out = integrateTasks(t, r, "T-2", head, 2)
	assert.Contains(t, out.Reason, "aviso: 3 commits para 2 Tasks")

	_, head = deliver(t, r, "T-3", "six.txt")
	out = integrateTasks(t, r, "T-3", head, 1)
	assert.Equal(t, contracts.IntegrateModeCommit, out.Mode)
	assert.Empty(t, out.Reason)
	assert.Equal(t, head, mustGit(t, r.clone, "rev-parse", "main"))
}

func TestClaudeFeatures(t *testing.T) {
	assert.Equal(t, []string{contracts.CapabilityBudgetCap, contracts.CapabilityDisallowTools, contracts.CapabilityEffort},
		claudeFeatures("--max-budget-usd <amount>\n--disallowedTools <tools>\n--effort <level>"))
	assert.Equal(t, []string{contracts.CapabilityEffort}, claudeFeatures("--settings <file>"))
	assert.Empty(t, claudeFeatures("usage: claude"))
}

func TestFeatureCapabilitiesOnlyForClaude(t *testing.T) {
	agents := []contracts.AgentInfo{
		{CLI: "claude", Features: []string{contracts.CapabilityBudgetCap}},
		{CLI: "codex", Features: []string{contracts.CapabilityEffort}},
	}
	assert.Equal(t, []string{contracts.CapabilityBudgetCap}, featureCapabilities(agents, "claude"))
}

func TestNewWorkerAnnouncesEnforcementForClaudeOnly(t *testing.T) {
	bin, err := exec.LookPath("sh")
	require.NoError(t, err)
	agents := []contracts.AgentInfo{
		{CLI: "claude", Models: []string{"claude-haiku-5-5"}, Features: []string{contracts.CapabilityBudgetCap, contracts.CapabilityDisallowTools, contracts.CapabilityEffort}},
		{CLI: "codex", Models: []string{"gpt-x"}, Features: []string{contracts.CapabilityBudgetCap}},
	}
	api, err := client.NewRunner("http://x", nil)
	require.NoError(t, err)
	w := NewWorker(Config{ClaudeBin: bin, Agents: agents}, api, slog.Default())
	for _, c := range []string{contracts.CapabilityBudgetCap, contracts.CapabilityDisallowTools, contracts.CapabilityEffort} {
		assert.Contains(t, w.Capabilities(), c)
	}
	assert.Equal(t, 1, countOf(w.Capabilities(), contracts.CapabilityBudgetCap), "codex features are never announced")

	// A CLI that probed nothing announces nothing.
	w = NewWorker(Config{ClaudeBin: bin, Agents: []contracts.AgentInfo{{CLI: "claude"}}}, api, slog.Default())
	assert.NotContains(t, w.Capabilities(), contracts.CapabilityBudgetCap)
}

func countOf(list []string, s string) int {
	n := 0
	for _, x := range list {
		if x == s {
			n++
		}
	}
	return n
}

func TestProbeClaudeFeaturesWithFakeCLI(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "claude")
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\necho '--max-budget-usd --disallowedTools --effort'\n"), 0o755))
	assert.Equal(t, []string{contracts.CapabilityBudgetCap, contracts.CapabilityDisallowTools, contracts.CapabilityEffort},
		ProbeClaudeFeatures(context.Background(), bin))
	assert.Empty(t, ProbeClaudeFeatures(context.Background(), filepath.Join(dir, "missing")))
}
