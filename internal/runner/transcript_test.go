package runner

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/pkg/contracts"
)

func readTranscript(t *testing.T, path string) *claudeTranscript {
	t.Helper()
	f, err := os.Open(path)
	require.NoError(t, err)
	defer f.Close()
	tr := newClaudeTranscript()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		tr.add(sc.Text())
	}
	require.NoError(t, sc.Err())
	return tr
}

// The fixture is a real Claude Code 2.1.294 transcript of the spike: a
// resumed plan-mode round that launched a background Explore subagent and
// emitted two result events.
func TestClaudeTranscriptFromSpike(t *testing.T) {
	tr := readTranscript(t, "testdata/claude-plan-round2.jsonl")
	assert.True(t, tr.sawInit)
	assert.Equal(t, 2, tr.results, "a background subagent produces a second result")
	require.NotNil(t, tr.last)

	res, repairable, err := planResult(tr.last)
	require.NoError(t, err)
	assert.True(t, repairable)
	assert.Equal(t, contracts.PlanReady, res.Status)
	assert.Equal(t, "sub_function_and_calc_cli", res.ProposedBranch)
	assert.NotEmpty(t, res.PlanMarkdown)

	subs := tr.subagentList()
	require.Len(t, subs, 1)
	sa := subs[0]
	assert.Equal(t, "Explore", sa.SubagentType)
	assert.Equal(t, "claude-sonnet-5-5", sa.Model, "resolved model of the subagent")
	assert.True(t, sa.Background)
	assert.Equal(t, "completed", sa.Status)
	assert.Positive(t, sa.ToolCalls)
	assert.Positive(t, sa.TotalTokens)
	assert.NotEmpty(t, sa.Summary)

	assert.True(t, slices.Contains(tr.modelList(), "claude-haiku-5-5"), "models come from the transcript, not the request: %v", tr.modelList())
}

func TestPlanResultErrors(t *testing.T) {
	_, repairable, err := planResult(nil)
	assert.Error(t, err)
	assert.False(t, repairable)

	_, repairable, err = planResult(&claudeResult{Subtype: "error_max_budget_usd", IsError: true})
	assert.Error(t, err)
	assert.False(t, repairable, "a CLI error is not repaired")

	_, repairable, err = planResult(&claudeResult{Subtype: "success", StructuredOutput: json.RawMessage("null")})
	assert.True(t, errors.Is(err, contracts.ErrInvalidPlanResult))
	assert.True(t, repairable)

	_, repairable, err = planResult(&claudeResult{Subtype: "success", StructuredOutput: json.RawMessage(`{"status":"needs_answers","plan_markdown":"x","questions":[]}`)})
	assert.ErrorIs(t, err, contracts.ErrInvalidPlanResult, "needs_answers without questions")
	assert.True(t, repairable)
}

func TestPlanArgs(t *testing.T) {
	spec := &contracts.PlanSpec{Model: "claude-opus-5-5", PermissionMode: "plan", SystemPrompt: "sys", OutputSchema: json.RawMessage(`{}`), MaxBudgetUSD: 2.5, DisallowedTools: []string{"Edit", "Write"}}
	args := planArgs(spec, "sid", true)
	assert.Equal(t, []string{
		"-p", "--output-format", "stream-json", "--verbose", "--model", "claude-opus-5-5",
		"--permission-mode", "plan", "--append-system-prompt", "sys", "--json-schema", "{}",
		"--max-budget-usd", "2.5", "--resume", "sid", "--disallowedTools", "Edit,Write",
	}, args)
	assert.Contains(t, planArgs(spec, "sid", false), "--session-id")
}

func TestCodexTranscript(t *testing.T) {
	tr := newCodexTranscript()
	for _, l := range []string{
		`{"type":"thread.started","thread_id":"th-1"}`,
		`{"type":"item.completed","item":{"type":"agent_message","text":"hi"}}`,
		`{"type":"turn.completed","usage":{"input_tokens":10,"output_tokens":2}}`,
		`{"type":"turn.completed","usage":{"input_tokens":5,"output_tokens":1}}`,
	} {
		tr.add(l)
	}
	assert.Equal(t, "th-1", tr.threadID)
	assert.Equal(t, 2, tr.turns)
	assert.Equal(t, int64(15), tr.usage["input_tokens"])
	assert.Equal(t, 1, tr.messages)
}
