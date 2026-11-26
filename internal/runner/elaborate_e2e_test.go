package runner_test

import (
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/planning"
	"dor/internal/runner"
	"dor/pkg/client"
	"dor/pkg/contracts"
)

func startElaboration(t *testing.T) *planEnv {
	t.Helper()
	cfg := planning.Config{PlanModels: []string{"claude-opus-5-5", "claude-sonnet-5-5"}}
	return startPlanningWith(t, "fake-claude-elaborate.sh", cfg, []string{"claude-opus-5-5", "claude-sonnet-5-5"})
}

func (e *planEnv) chat(id string) contracts.StoryChatView {
	var v contracts.StoryChatView
	e.call(http.MethodGet, "/api/v1/stories/"+id+"/chat", nil, &v, http.StatusOK)
	return v
}

// waitTurn waits until the conversation has no turn in flight.
func (e *planEnv) waitTurn(id string) contracts.StoryChatView {
	e.t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if v := e.chat(id); !v.Busy {
			return v
		}
		time.Sleep(50 * time.Millisecond)
	}
	e.t.Fatal("the conversation still has a turn in flight")
	return contracts.StoryChatView{}
}

func (e *planEnv) say(id, text, model string) contracts.StoryChatView {
	e.t.Helper()
	var v contracts.StoryChatView
	e.call(http.MethodPost, "/api/v1/stories/"+id+"/chat/messages", contracts.PostChatMessageRequest{ContentMD: text, Model: model}, &v, http.StatusOK)
	return e.waitTurn(id)
}

func lastMessage(t *testing.T, v contracts.StoryChatView) contracts.ChatMessageView {
	t.Helper()
	require.NotEmpty(t, v.Messages)
	m := v.Messages[len(v.Messages)-1]
	require.Equal(t, contracts.ChatRoleAssistant, m.Role)
	return m
}

func (e *planEnv) run(id string) contracts.RunDetail {
	var d contracts.RunDetail
	e.call(http.MethodGet, "/api/v1/runs/"+id, nil, &d, http.StatusOK)
	return d
}

func (e *planEnv) startChat(withRepo bool) (string, contracts.StoryChatView) {
	req := contracts.CreateStoryRequest{Body: "Add Sub(a, b) to the demo package."}
	if withRepo {
		req.RepoPath, req.Branch = e.repo, "main"
	}
	story := e.create(req)
	var v contracts.StoryChatView
	e.call(http.MethodPost, "/api/v1/stories/"+story.ID+"/chat", contracts.StartChatRequest{Tool: "claude", Model: "claude-opus-5-5"}, &v, http.StatusCreated)
	return story.ID, v
}

func TestElaborateTurnsResumeAndSwitchModel(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "calls.log")
	t.Setenv("FAKE_ELAB_LOG", logPath)
	e := startElaboration(t)
	id, _ := e.startChat(true)

	v := e.say(id, "Which package should Sub live in?", "")
	m := lastMessage(t, v)
	require.Equal(t, contracts.ChatDone, m.Status, m.Error)
	assert.Equal(t, "turn resume=0 model=claude-opus-5-5", m.ContentMD)
	assert.Equal(t, "claude-opus-5-5", m.ModelUsed, "the model that answered, not the subagent's")
	require.NotNil(t, m.Output)
	assert.Equal(t, contracts.VerificationVerified, m.Output.Verification.Status)
	require.Len(t, m.Output.References, 1)
	assert.Equal(t, "sum.go", m.Output.References[0].Path)
	assert.Nil(t, m.Output.DraftMD)
	require.NotEmpty(t, m.RunID)
	first := e.run(m.RunID)
	assert.Equal(t, contracts.RunSucceeded, first.Status)
	assert.Equal(t, contracts.RoundModeStateless, first.ModeUsed)
	assert.Equal(t, 0.1, *first.CostUSD)

	// Same model: the provider session is resumed.
	v = e.say(id, "REDACTA la historia.", "")
	m = lastMessage(t, v)
	require.Equal(t, contracts.ChatDone, m.Status, m.Error)
	assert.Equal(t, "turn resume=1 model=claude-opus-5-5", m.ContentMD)
	require.NotNil(t, v.Draft, "the turn proposed a draft")
	assert.Contains(t, v.Draft.ContentMD, "Sub(a, b int) int")
	assert.Equal(t, contracts.RoundModeResume, e.run(m.RunID).ModeUsed)

	// Another model: a new session with the whole context.
	v = e.say(id, "And with Sonnet?", "claude-sonnet-5-5")
	m = lastMessage(t, v)
	require.Equal(t, contracts.ChatDone, m.Status, m.Error)
	assert.Equal(t, "turn resume=0 model=claude-sonnet-5-5", m.ContentMD)
	assert.Equal(t, "claude-sonnet-5-5", v.Model)
	assert.Equal(t, contracts.RoundModeStateless, e.run(m.RunID).ModeUsed)

	raw, err := os.ReadFile(logPath)
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	require.Len(t, lines, 3)
	assert.Contains(t, lines[1], " 1 ", "the second turn resumed")
	assert.Contains(t, lines[2], " 0 ")

	story := e.story(id)
	assert.Equal(t, contracts.StoryDraft, story.Status, "elaborating does not plan")
	assert.Empty(t, story.Plans)
	for _, r := range story.Runs {
		assert.NotEqual(t, contracts.KindPlan, r.Kind)
	}
}

func TestElaborateResumeFailureFallsBackToStateless(t *testing.T) {
	e := startElaboration(t)
	id, _ := e.startChat(true)
	e.say(id, "First.", "")
	t.Setenv("FAKE_ELAB_MODE", "resume-fails")
	v := e.say(id, "Second.", "")
	m := lastMessage(t, v)
	require.Equal(t, contracts.ChatDone, m.Status, m.Error)
	assert.Equal(t, "turn resume=0 model=claude-opus-5-5", m.ContentMD)
	d := e.run(m.RunID)
	assert.Equal(t, contracts.RoundModeResume, d.Mode)
	assert.Equal(t, contracts.RoundModeStateless, d.ModeUsed)
	assert.Contains(t, d.Fallback, "No conversation found")
}

func TestElaborateInvalidOutputIsRepairedOnce(t *testing.T) {
	e := startElaboration(t)
	id, _ := e.startChat(true)
	t.Setenv("FAKE_ELAB_MODE", "invalid-once")
	m := lastMessage(t, e.say(id, "Go.", ""))
	require.Equal(t, contracts.ChatDone, m.Status, m.Error)
	d := e.run(m.RunID)
	assert.Contains(t, string(d.Usage), `"repair"`)
	assert.Equal(t, 0.2, *d.CostUSD, "both invocations are paid")
}

func TestElaborateInvalidOutputFailsTheTurn(t *testing.T) {
	e := startElaboration(t)
	id, _ := e.startChat(true)
	t.Setenv("FAKE_ELAB_MODE", "invalid-kind")
	m := lastMessage(t, e.say(id, "Go.", ""))
	assert.Equal(t, contracts.ChatFailed, m.Status)
	d := e.run(m.RunID)
	assert.Equal(t, contracts.RunFailed, d.Status)
	assert.Equal(t, "invalid_output", d.ErrorKind)
}

func TestElaborateReadOnlyViolationFailsTheTurn(t *testing.T) {
	e := startElaboration(t)
	id, _ := e.startChat(true)
	t.Setenv("FAKE_ELAB_MODE", "write")
	m := lastMessage(t, e.say(id, "Go.", ""))
	assert.Equal(t, contracts.ChatFailed, m.Status)
	assert.Equal(t, "readonly_violation", e.run(m.RunID).ErrorKind)
	assert.Nil(t, e.chat(id).Draft)
}

func TestElaborateWithoutRepositoryCannotVerify(t *testing.T) {
	e := startElaboration(t)
	id, v := e.startChat(false)
	assert.False(t, v.HasCode)
	m := lastMessage(t, e.say(id, "Go.", ""))
	require.Equal(t, contracts.ChatDone, m.Status, m.Error)
	assert.Equal(t, contracts.VerificationNotPossible, m.Output.Verification.Status, "the fake claims verified; the server knows there was no code")
}

func TestCancelRunningElaborateTurn(t *testing.T) {
	e := startElaboration(t)
	id, _ := e.startChat(true)
	t.Setenv("FAKE_ELAB_MODE", "slow")
	var v contracts.StoryChatView
	e.call(http.MethodPost, "/api/v1/stories/"+id+"/chat/messages", contracts.PostChatMessageRequest{ContentMD: "Go."}, &v, http.StatusOK)
	m := lastMessage(t, v)
	deadline := time.Now().Add(10 * time.Second)
	for lastMessage(t, e.chat(id)).Status != contracts.ChatRunning {
		require.True(t, time.Now().Before(deadline), "the turn never started")
		time.Sleep(20 * time.Millisecond)
	}
	start := time.Now()
	e.call(http.MethodPost, "/api/v1/stories/"+id+"/chat/messages/"+m.ID+"/cancel", nil, nil, http.StatusOK)
	v = e.waitTurn(id)
	assert.Less(t, time.Since(start), 10*time.Second)
	assert.Equal(t, contracts.ChatCancelled, lastMessage(t, v).Status)
}

func TestWorkerAnnouncesElaborateCapabilities(t *testing.T) {
	claude, err := filepath.Abs("testdata/fake-claude-elaborate.sh")
	require.NoError(t, err)
	api, err := client.NewRunner("http://127.0.0.1:0", http.DefaultClient)
	require.NoError(t, err)
	w := runner.NewWorker(runner.Config{ClaudeBin: claude, Agents: []contracts.AgentInfo{{CLI: "claude", Models: []string{"claude-opus-5-5"}}}}, api, slog.New(slog.DiscardHandler))
	assert.Contains(t, w.Capabilities(), contracts.CapabilityElaborateClaude)
	assert.Contains(t, w.Capabilities(), "elaborate:claude/claude-opus-5-5")
	assert.NotContains(t, w.Capabilities(), contracts.CapabilityElaborateCodex, "no codex binary")

	codex, err := filepath.Abs("testdata/fake-codex.sh")
	require.NoError(t, err)
	w = runner.NewWorker(runner.Config{CodexBin: codex, Agents: []contracts.AgentInfo{{CLI: "codex", Models: []string{"gpt-5"}}}}, api, slog.New(slog.DiscardHandler))
	assert.Contains(t, w.Capabilities(), contracts.CapabilityElaborateCodex)
	assert.Contains(t, w.Capabilities(), "elaborate:codex/gpt-5")

	w = runner.NewWorker(runner.Config{CodexBin: codex, Agents: []contracts.AgentInfo{{CLI: "codex"}}}, api, slog.New(slog.DiscardHandler))
	assert.Contains(t, w.Capabilities(), contracts.CapabilityElaborateCodex)
	for _, c := range w.Capabilities() {
		assert.False(t, strings.HasPrefix(c, "elaborate:codex/"), "a codex agent without models announces only the base: %s", c)
	}
}

func TestElaborateTurnTimesOut(t *testing.T) {
	cfg := planning.Config{PlanModels: []string{"claude-opus-5-5"}, ElaborateTimeout: time.Second}
	e := startPlanningWith(t, "fake-claude-elaborate.sh", cfg, []string{"claude-opus-5-5"})
	id, _ := e.startChat(true)
	t.Setenv("FAKE_ELAB_MODE", "slow")
	start := time.Now()
	m := lastMessage(t, e.say(id, "Go.", ""))
	assert.Less(t, time.Since(start), 20*time.Second)
	assert.Equal(t, contracts.ChatFailed, m.Status)
	assert.Contains(t, m.Error, "the assistant did not finish in 1s")
	d := e.run(m.RunID)
	assert.Equal(t, contracts.RunFailed, d.Status)
	assert.Equal(t, "timeout", d.ErrorKind)
}

func startCodexElaboration(t *testing.T, timeout time.Duration) (*planEnv, string) {
	t.Helper()
	cfg := planning.Config{PlanModels: []string{"claude-opus-5-5"}, ElaborateModels: map[string][]string{contracts.ChatToolCodex: {"gpt-5"}}, ElaborateTimeout: timeout}
	e := startPlanningCodex(t, "fake-claude-elaborate.sh", cfg, []string{"claude-opus-5-5"}, []string{"gpt-5"})
	story := e.create(contracts.CreateStoryRequest{Body: "Add Sub(a, b) to the demo package.", RepoPath: e.repo, Branch: "main"})
	e.call(http.MethodPost, "/api/v1/stories/"+story.ID+"/chat", contracts.StartChatRequest{Tool: "codex", Model: "gpt-5"}, nil, http.StatusCreated)
	return e, story.ID
}

func TestElaborateWithCodexIsStatelessWithModelAndContext(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "codex.log")
	t.Setenv("FAKE_CODEX_LOG", logPath)
	e, id := startCodexElaboration(t, 0)
	system := e.chat(id).Prompt.Content
	require.NotEmpty(t, system)

	v := e.say(id, "REDACTA la historia.", "")
	m := lastMessage(t, v)
	require.Equal(t, contracts.ChatDone, m.Status, m.Error)
	assert.Equal(t, "codex turn model=gpt-5", m.ContentMD)
	assert.Equal(t, contracts.VerificationNotPossible, m.Output.Verification.Status)
	require.NotNil(t, v.Draft)
	assert.Equal(t, contracts.RoundModeStateless, e.run(m.RunID).ModeUsed)

	m = lastMessage(t, e.say(id, "Otra vez.", ""))
	require.Equal(t, contracts.ChatDone, m.Status, m.Error)
	assert.Equal(t, contracts.RoundModeStateless, e.run(m.RunID).ModeUsed, "codex never resumes")
	raw, err := os.ReadFile(logPath)
	require.NoError(t, err)
	assert.Equal(t, "elaborate model=gpt-5\nelaborate model=gpt-5\n", string(raw), "-m is passed")

	first, err := os.ReadFile(logPath + ".1")
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(string(first), system), "the system prompt precedes the context")
	assert.Contains(t, string(first), "Add Sub(a, b) to the demo package.")
	assert.Contains(t, string(first), "REDACTA la historia.")
	second, err := os.ReadFile(logPath + ".2")
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(string(second), system))
	assert.Contains(t, string(second), "REDACTA la historia.", "the history travels in the prompt")
	assert.Contains(t, string(second), "codex turn model=gpt-5", "the previous answer travels in the prompt")
	assert.Contains(t, string(second), "Otra vez.")
	assert.Equal(t, contracts.StoryDraft, e.story(id).Status)
}

func TestElaborateWithCodexInvalidOutputFailsTheTurn(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "codex.log")
	t.Setenv("FAKE_CODEX_LOG", logPath)
	t.Setenv("FAKE_CODEX_MODE", "invalid")
	e, id := startCodexElaboration(t, 0)
	m := lastMessage(t, e.say(id, "Go.", ""))
	assert.Equal(t, contracts.ChatFailed, m.Status)
	assert.Equal(t, "invalid_output", e.run(m.RunID).ErrorKind)
	raw, err := os.ReadFile(logPath)
	require.NoError(t, err)
	assert.Len(t, strings.Split(strings.TrimSpace(string(raw)), "\n"), 2, "one retry")
}

func TestElaborateWithCodexRepairsOnce(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "codex.log")
	t.Setenv("FAKE_CODEX_LOG", logPath)
	t.Setenv("FAKE_CODEX_MODE", "invalid-once")
	e, id := startCodexElaboration(t, 0)
	m := lastMessage(t, e.say(id, "Go.", ""))
	require.Equal(t, contracts.ChatDone, m.Status, m.Error)
	second, err := os.ReadFile(logPath + ".2")
	require.NoError(t, err)
	assert.Contains(t, string(second), "rejected by the platform", "the reason travels in the second invocation")
}

func TestElaborateWithCodexReadOnlyViolationFailsTheTurn(t *testing.T) {
	t.Setenv("FAKE_CODEX_MODE", "write")
	e, id := startCodexElaboration(t, 0)
	m := lastMessage(t, e.say(id, "Go.", ""))
	assert.Equal(t, contracts.ChatFailed, m.Status)
	assert.Equal(t, "readonly_violation", e.run(m.RunID).ErrorKind)
	assert.Nil(t, e.chat(id).Draft)
}

func TestElaborateWithCodexTimesOut(t *testing.T) {
	t.Setenv("FAKE_CODEX_MODE", "slow")
	e, id := startCodexElaboration(t, time.Second)
	start := time.Now()
	m := lastMessage(t, e.say(id, "Go.", ""))
	assert.Less(t, time.Since(start), 20*time.Second)
	assert.Equal(t, contracts.ChatFailed, m.Status)
	assert.Equal(t, "timeout", e.run(m.RunID).ErrorKind)
}
