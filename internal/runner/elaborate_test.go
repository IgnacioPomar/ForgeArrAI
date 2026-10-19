package runner

import (
	"context"
	"log/slog"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/pkg/client"
	"dor/pkg/contracts"
)

func TestElaborateArgsAreReadOnly(t *testing.T) {
	spec := &contracts.ElaborateSpec{Model: "claude-sonnet-5-5", SystemPrompt: "sys", OutputSchema: []byte(`{"type":"object"}`),
		MaxBudgetUSD: 3, DisallowedTools: []string{"Edit", "Write"}}
	args := elaborateArgs(spec, "sid", true)
	assert.Equal(t, []string{"-p", "--output-format", "stream-json", "--verbose", "--model", "claude-sonnet-5-5",
		"--permission-mode", "plan", "--append-system-prompt", "sys", "--json-schema", `{"type":"object"}`,
		"--max-budget-usd", "3", "--resume", "sid", "--disallowedTools", "Edit,Write"}, args, "plan mode even if the server sets none")
	assert.Contains(t, elaborateArgs(spec, "sid", false), "--session-id")
}

func TestElaborationResult(t *testing.T) {
	ok := &claudeResult{Subtype: "success", StructuredOutput: []byte(`{"reply_md":"hi","references":[],"verification":{"status":"partial","note":""},"classification":{"confirmed":[],"suggestions":[],"open_questions":[]},"draft_md":null}`)}
	res, repairable, err := elaborationResult(ok)
	require.NoError(t, err)
	assert.True(t, repairable)
	assert.Equal(t, "hi", res.ReplyMD)

	_, repairable, err = elaborationResult(&claudeResult{Subtype: "success"})
	assert.ErrorIs(t, err, contracts.ErrInvalidPlanResult)
	assert.True(t, repairable)

	_, repairable, err = elaborationResult(&claudeResult{Subtype: "error_max_budget_usd", IsError: true})
	assert.Error(t, err)
	assert.False(t, repairable, "asking again would not help")

	_, _, err = elaborationResult(nil)
	assert.Error(t, err)

	bad := &claudeResult{Subtype: "success", StructuredOutput: []byte(`{"reply_md":"","verification":{"status":"verified"}}`)}
	_, repairable, err = elaborationResult(bad)
	assert.ErrorIs(t, err, contracts.ErrInvalidPlanResult)
	assert.True(t, repairable)
}

func TestModelListMainFirst(t *testing.T) {
	tr := newClaudeTranscript()
	tr.add(`{"type":"assistant","parent_tool_use_id":null,"message":{"model":"claude-sonnet-5-5","content":[]}}`)
	tr.add(`{"type":"result","subtype":"success","modelUsage":{"claude-haiku-5-5":{},"claude-sonnet-5-5":{}}}`)
	assert.Equal(t, []string{"claude-sonnet-5-5", "claude-haiku-5-5"}, tr.modelListMainFirst())
	assert.Equal(t, []string{"claude-haiku-5-5", "claude-sonnet-5-5"}, tr.modelList())
}

func TestElaborateRejectsOtherTools(t *testing.T) {
	api, err := client.NewRunner("http://127.0.0.1:0", http.DefaultClient)
	require.NoError(t, err)
	w := NewWorker(Config{ClaudeBin: "claude-not-installed"}, api, slog.New(slog.DiscardHandler))
	_, err = w.runElaborate(context.Background(), &contracts.RunnerAction{IdeaID: "I-1", Elaborate: &contracts.ElaborateSpec{Tool: contracts.ChatToolCodex}}, nil)
	var de *deliveryError
	require.ErrorAs(t, err, &de)
	assert.Equal(t, "unsupported_action", de.kind)
}
