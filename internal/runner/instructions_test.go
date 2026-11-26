package runner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dor/pkg/contracts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The runner writes the instructions outside the worktree, which stays clean,
// and appends them to the system prompt of Claude, also on the new session a
// lost resume falls back to.
func TestAgentGetsTheInstructionsFile(t *testing.T) {
	in := &contracts.AgentInstructions{StoryID: "I-1", TaskID: "sub", StoryContext: contracts.StoryContext{Notes: []string{"No new dependencies"}}}
	out, err, calls := correction(t, "lost", func(s *contracts.AgentSpec) { s.Instructions = in })
	require.NoError(t, err)
	assert.Equal(t, in.Sha256(), out.InstructionsSha256)
	assert.Equal(t, 2, strings.Count(calls, "--append-system-prompt # Instructions for this task"), calls)
	assert.Contains(t, calls, "No new dependencies")
}

func TestInstructionsAreWrittenUnderTheStory(t *testing.T) {
	wd := t.TempDir()
	in := &contracts.AgentInstructions{StoryID: "I-1", TaskID: "sub", StoryContext: contracts.StoryContext{Decisions: []string{"go on"}}}
	path, system, err := writeInstructions(wd, "T-1", in)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(wd, "stories", "I-1", "instructions", "sub.md"), path)
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, in.Render(), string(raw))
	assert.Equal(t, string(raw), system)

	// Too long for one argument: the CLI is told to read the file.
	in.Decisions = []string{strings.Repeat("x", maxSystemPromptArg)}
	_, system, err = writeInstructions(wd, "T-1", in)
	require.NoError(t, err)
	assert.Less(t, len(system), 1000)
	assert.Contains(t, system, path)

	_, _, err = writeInstructions(wd, "T-1", &contracts.AgentInstructions{StoryID: "I-1", TaskID: "../escape"})
	assert.Error(t, err)
}

// Codex reads the instructions of the request ahead of its prompt on stdin,
// also on the repair turn; the system prompt of a read-only caller is not
// repeated.
func TestCodexGetsTheInstructionsAheadOfStdin(t *testing.T) {
	dir := t.TempDir()
	cli, calls := filepath.Join(dir, "codex"), filepath.Join(dir, "calls")
	require.NoError(t, os.WriteFile(cli, []byte("#!/bin/sh\n{ cat; printf '\\n=====\\n'; } >> '"+calls+"'\n"), 0o755))
	log, err := os.Create(filepath.Join(dir, "log"))
	require.NoError(t, err)
	defer log.Close()
	w := &Worker{cfg: Config{CodexBin: cli}, hub: NewHub()}
	run := func(instructions string) []string {
		require.NoError(t, os.RemoveAll(calls))
		parsed := 0
		_, err := w.Invoke(context.Background(), &eventSink{}, Request{
			Family: &codexFamily{runDir: dir}, Dir: dir, Log: log, Acc: &metricsAcc{},
			SystemPrompt: "recorded only", Instructions: instructions, FullPrompt: "the prompt",
			Header: func(string, string) string { return "" },
			Parse: func(Transcript) (bool, error) {
				if parsed++; parsed == 1 {
					return true, errors.New("bad output")
				}
				return false, nil
			},
		})
		require.NoError(t, err)
		raw, err := os.ReadFile(calls)
		require.NoError(t, err)
		sent := strings.Split(strings.TrimSuffix(string(raw), "\n=====\n"), "\n=====\n")
		require.Len(t, sent, 2, "the main turn and the repair")
		return sent
	}
	sent := run("the rules")
	assert.Equal(t, "the rules\n---\n\nthe prompt", sent[0])
	assert.True(t, strings.HasPrefix(sent[1], "the rules\n---\n\nthe prompt"), sent[1])
	assert.Contains(t, sent[1], "bad output")
	assert.Equal(t, 1, strings.Count(sent[1], "the rules"))
	assert.Equal(t, "the prompt", run("")[0])
}

// A failure confirms the instructions only when the CLI ran with them.
func TestAFailedAgentConfirmsTheInstructionsTheCLIRanWith(t *testing.T) {
	in := &contracts.AgentInstructions{StoryID: "I-1", StoryContext: contracts.StoryContext{Notes: []string{"n"}}}
	_, err, _ := correction(t, "overbudget", func(s *contracts.AgentSpec) {
		s.Instructions, s.Enforcement = in, &contracts.AgentEnforcement{MaxBudgetUSD: 0.4}
	})
	var me *meteredError
	require.ErrorAs(t, err, &me)
	assert.Equal(t, in.Sha256(), me.metrics.InstructionsSha256)

	plain := &deliveryError{"agent_failed", "x"}
	assert.Same(t, plain, confirmInstructions(plain, "", 1))
}

// A CLI whose process never starts applied nothing: the failure carries no
// hash, nor metrics that would not exist without it.
func TestACLIThatDoesNotStartConfirmsNoInstructions(t *testing.T) {
	r := newRunnerRepo(t)
	ctx := context.Background()
	ws := r.ws("T-none")
	tw, err := prepareExecutionWorkspace(ctx, r.workdir, r.clone, "T-none", ws)
	require.NoError(t, err)
	head := mustGit(t, tw.dir, "rev-parse", "HEAD")
	w := &Worker{cfg: Config{Workdir: r.workdir, RepoRoot: r.clone, ClaudeBin: filepath.Join(t.TempDir(), "missing")}, hub: NewHub()}
	for _, resume := range []bool{false, true} {
		spec := &contracts.AgentSpec{Spec: "build", SessionID: "s", Resume: resume, TestCommand: []string{"go", "test"},
			Instructions: &contracts.AgentInstructions{StoryID: "I-1", StoryContext: contracts.StoryContext{Notes: []string{"n"}}}}
		_, err = w.runAgent(ctx, &contracts.RunnerAction{ID: "a", ExecutionID: "T-none", Attempt: 1, Workspace: ws, InputGitCommit: head, Agent: spec}, &eventSink{})
		var de *deliveryError
		require.ErrorAs(t, err, &de)
		assert.Equal(t, "agent_failed", de.kind)
		var me *meteredError
		if errors.As(err, &me) {
			assert.Empty(t, me.metrics.InstructionsSha256)
			assert.Positive(t, me.metrics.DurationMS, "only the metrics the run had on its own")
		}
	}
}
