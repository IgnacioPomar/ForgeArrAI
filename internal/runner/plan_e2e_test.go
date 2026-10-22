package runner_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/planning"
	"dor/internal/runner"
	"dor/internal/server"
	"dor/internal/store"
	"dor/internal/store/storetest"
	"dor/internal/work"
	"dor/pkg/client"
	"dor/pkg/contracts"
)

type planEnv struct {
	t       *testing.T
	pool    *pgxpool.Pool
	url     string
	repo    string
	workdir string
}

const testToken = "secret-api"

func newServer(t *testing.T, pool *pgxpool.Pool) *httptest.Server {
	return newServerWith(t, pool, planning.Config{PlanModels: []string{"claude-opus-5-5"}})
}

func newServerWith(t *testing.T, pool *pgxpool.Pool, cfg planning.Config) *httptest.Server {
	queue := work.New(store.NewWorkStore(pool), time.Now, 3*time.Second)
	plans := planning.New(pool, queue, cfg, time.Now, nil)
	ts := httptest.NewServer(server.NewHandler(server.Deps{Queue: queue, Planning: plans, APIToken: testToken, RunnerToken: "secret-runner"}))
	t.Cleanup(ts.Close)
	return ts
}

func startPlanning(t *testing.T) *planEnv {
	return startPlanningWith(t, "fake-claude-plan.sh", planning.Config{PlanModels: []string{"claude-opus-5-5"}}, []string{"claude-opus-5-5"})
}

// startPlanningWith starts a server with cfg and a runner whose claude is the
// fake script, announcing models.
func startPlanningWith(t *testing.T, claudeScript string, cfg planning.Config, models []string) *planEnv {
	t.Helper()
	return startPlanningCodex(t, claudeScript, cfg, models, nil)
}

// startPlanningCodex is startPlanningWith with the models the codex agent
// announces.
func startPlanningCodex(t *testing.T, claudeScript string, cfg planning.Config, models, codexModels []string) *planEnv {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.com")
	pool := storetest.New(t)
	ts := newServerWith(t, pool, cfg)

	claude, err := filepath.Abs("testdata/" + claudeScript)
	require.NoError(t, err)
	codex, err := filepath.Abs("testdata/fake-codex.sh")
	require.NoError(t, err)
	api, err := client.NewRunner(ts.URL, ts.Client())
	require.NoError(t, err)
	workdir := t.TempDir()
	w := runner.NewWorker(runner.Config{
		RunnerID: "runner-plan", Workdir: workdir, ClaudeBin: claude, CodexBin: codex, PollInterval: 20 * time.Millisecond,
		Agents: []contracts.AgentInfo{{CLI: "claude", Models: models}, {CLI: "codex", Models: codexModels}},
	}, api.WithToken("secret-runner"), slog.New(slog.DiscardHandler))
	require.Contains(t, w.Capabilities(), contracts.CapabilityPlanClaude)
	require.Contains(t, w.Capabilities(), contracts.CapabilityReviewCodex)
	require.Contains(t, w.Capabilities(), "plan:claude/claude-opus-5-5")
	require.Contains(t, w.Capabilities(), contracts.CapabilityIntegrateChecked)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = w.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return &planEnv{t: t, pool: pool, url: ts.URL, repo: demoRepo(t), workdir: workdir}
}

func (e *planEnv) call(method, path string, body, out any, wantStatus int) {
	e.t.Helper()
	var buf bytes.Buffer
	if body != nil {
		require.NoError(e.t, json.NewEncoder(&buf).Encode(body))
	}
	req, err := http.NewRequest(method, e.url+path, &buf)
	require.NoError(e.t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+testToken)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(e.t, err)
	defer resp.Body.Close()
	var raw json.RawMessage
	_ = json.NewDecoder(resp.Body).Decode(&raw)
	require.Equal(e.t, wantStatus, resp.StatusCode, "%s %s: %s", method, path, raw)
	if out != nil {
		require.NoError(e.t, json.Unmarshal(raw, out))
	}
}

func (e *planEnv) story(id string) contracts.StoryView {
	var v contracts.StoryView
	e.call(http.MethodGet, "/api/v1/stories/"+id, nil, &v, http.StatusOK)
	return v
}

// waitIdle waits until the idea has no active run and returns it.
func (e *planEnv) waitIdle(id string) contracts.StoryView {
	e.t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	var v contracts.StoryView
	for time.Now().Before(deadline) {
		v = e.story(id)
		if v.ActiveRun == nil {
			return v
		}
		time.Sleep(50 * time.Millisecond)
	}
	raw, _ := json.MarshalIndent(v, "", "  ")
	e.t.Fatalf("idea still has an active run:\n%s", raw)
	return v
}

func (e *planEnv) create(req contracts.CreateStoryRequest) contracts.StoryView {
	var v contracts.StoryView
	e.call(http.MethodPost, "/api/v1/stories", req, &v, http.StatusCreated)
	return v
}

func TestPlanPhaseEndToEnd(t *testing.T) {
	e := startPlanning(t)
	story := e.create(contracts.CreateStoryRequest{Title: "Sub and CLI", Body: "Add Sub(a, b) and a CLI that prints Sum and Sub.", RepoPath: e.repo, Branch: "main"})

	var run contracts.RunSummary
	e.call(http.MethodPost, "/api/v1/stories/"+story.ID+"/rounds", nil, &run, http.StatusAccepted)
	v := e.waitIdle(story.ID)
	require.Equal(t, contracts.StoryAwaitingAnswers, v.Status, v.StatusReason)
	assert.Len(t, v.BaseCommit, 40, "the runner records the base commit of the branch")
	assert.False(t, v.Stale)
	require.Len(t, v.Questions, 1)
	q := v.Questions[0]
	assert.Equal(t, "cli-input", q.ID)

	var detail contracts.RunDetail
	e.call(http.MethodGet, "/api/v1/runs/"+run.ID, nil, &detail, http.StatusOK)
	assert.Equal(t, contracts.RunSucceeded, detail.Status)
	assert.Equal(t, "runner-plan", detail.RunnerID)
	assert.Equal(t, 0.3, *detail.CostUSD, "metrics of the last result event")
	assert.Contains(t, detail.ModelsUsed, "claude-haiku-5-5")
	var subs []contracts.SubagentUse
	require.NoError(t, json.Unmarshal(detail.Subagents, &subs))
	require.Len(t, subs, 1)
	assert.Equal(t, "claude-haiku-5-5", subs[0].Model)
	assert.Equal(t, []string{"sum.go"}, subs[0].FilesRead)
	assert.Equal(t, "completed", subs[0].Status)
	var page contracts.RunEventsPage
	e.call(http.MethodGet, "/api/v1/runs/"+run.ID+"/events?limit=1000", nil, &page, http.StatusOK)
	assert.True(t, page.Done)
	streams := map[string]int{}
	for _, ev := range page.Events {
		streams[ev.Stream]++
	}
	assert.Equal(t, 1, streams["runner"])
	assert.Equal(t, 10, streams["claude"], "the whole transcript is stored")

	// Answer and run the next round in one call; the session is resumed.
	e.call(http.MethodPost, "/api/v1/stories/"+story.ID+"/answers", contracts.AnswersRequest{Round: 1, StartNextRound: true,
		Answers: []contracts.AnswerInput{{QuestionID: "cli-input", Selected: []string{"args"}}}}, nil, http.StatusOK)
	v = e.waitIdle(story.ID)
	require.Equal(t, contracts.StoryPlanReady, v.Status, v.StatusReason)
	require.Len(t, v.Runs, 2)
	assert.Equal(t, contracts.RoundModeResume, v.Runs[1].ModeUsed)
	assert.Equal(t, story.ID, v.ID)
	require.Len(t, v.Plans, 2)
	assert.Equal(t, "Sub y CLI", v.Plans[1].ProposedTitle, "the proposal travels from the planner to the plan")
	assert.Equal(t, "sub_y_cli", v.Plans[1].ProposedBranch)
	assert.Equal(t, v.SessionID, detail.SessionID, "same provider session")

	// Adversarial review of v2, triage and approval.
	e.call(http.MethodPost, "/api/v1/stories/"+story.ID+"/reviews", contracts.StartReviewRequest{PlanVersion: 2}, nil, http.StatusAccepted)
	v = e.waitIdle(story.ID)
	require.Len(t, v.Reviews, 1)
	require.Equal(t, contracts.RunSucceeded, v.Reviews[0].RunStatus)
	require.Len(t, v.Reviews[0].Findings, 2)
	var conflict contracts.ErrorResponse
	e.call(http.MethodPost, "/api/v1/stories/"+story.ID+"/approve", contracts.PlanVersionRequest{PlanVersion: 2}, &conflict, http.StatusConflict)
	assert.Contains(t, conflict.Message, "pending")
	for _, f := range v.Reviews[0].Findings {
		e.call(http.MethodPost, "/api/v1/findings/"+f.ID+"/triage", contracts.TriageRequest{Decision: contracts.TriageAccepted}, nil, http.StatusNoContent)
	}
	e.call(http.MethodPost, "/api/v1/stories/"+story.ID+"/approve", contracts.PlanVersionRequest{PlanVersion: 2}, &v, http.StatusOK)
	assert.Equal(t, contracts.StoryApproved, v.Status)

	// Nothing was written in the repository or the checkout.
	assert.Empty(t, gitStatus(t, e.repo))

	// A new server on the same database serves the same state.
	restarted := newServer(t, e.pool)
	e.url = restarted.URL
	after := e.story(story.ID)
	assert.Equal(t, contracts.StoryApproved, after.Status)
	assert.Len(t, after.Plans, 2)
	assert.Len(t, after.Runs, 3)
	e.call(http.MethodGet, "/api/v1/runs/"+run.ID+"/events?limit=1000", nil, &page, http.StatusOK)
	assert.Len(t, page.Events, 11, "the transcript survives the restart")
}

func TestPlanAuth(t *testing.T) {
	e := startPlanning(t)
	resp, err := http.Get(e.url + "/api/v1/stories")
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	resp, err = http.Get(e.url + "/api/v1/config")
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode, "the UI learns whether to ask for a token")
	resp, err = http.Post(e.url+"/runner/v1/next-action", "application/json", bytes.NewBufferString(`{"runner_id":"intruder"}`))
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
}

func secondRound(t *testing.T, e *planEnv, mode string) contracts.StoryView {
	t.Helper()
	story := e.create(contracts.CreateStoryRequest{Body: "# Sub\n\nAdd Sub.", RepoPath: e.repo})
	assert.Equal(t, "Sub", story.Title, "title from the first line")
	e.call(http.MethodPost, "/api/v1/stories/"+story.ID+"/rounds", nil, nil, http.StatusAccepted)
	v := e.waitIdle(story.ID)
	require.Equal(t, contracts.StoryAwaitingAnswers, v.Status, v.StatusReason)
	e.call(http.MethodPost, "/api/v1/stories/"+story.ID+"/answers", contracts.AnswersRequest{Round: 1,
		Answers: []contracts.AnswerInput{{QuestionID: "cli-input", FreeText: "stdin"}}}, nil, http.StatusOK)
	t.Setenv("FAKE_PLAN_MODE", mode)
	e.call(http.MethodPost, "/api/v1/stories/"+story.ID+"/rounds", nil, nil, http.StatusAccepted)
	return e.waitIdle(story.ID)
}

func TestResumeFailureFallsBackToStateless(t *testing.T) {
	e := startPlanning(t)
	v := secondRound(t, e, "resume-fails")
	require.Equal(t, contracts.StoryPlanReady, v.Status, v.StatusReason)
	r := v.Runs[1]
	assert.Equal(t, contracts.RoundModeResume, r.Mode)
	assert.Equal(t, contracts.RoundModeStateless, r.ModeUsed)
	assert.Contains(t, r.Fallback, "No conversation found")
	var d1, d2 contracts.RunDetail
	e.call(http.MethodGet, "/api/v1/runs/"+v.Runs[0].ID, nil, &d1, http.StatusOK)
	e.call(http.MethodGet, "/api/v1/runs/"+r.ID, nil, &d2, http.StatusOK)
	assert.NotEqual(t, d1.SessionID, d2.SessionID, "a new session")
	assert.Equal(t, d2.SessionID, v.SessionID, "the idea continues from the new session")
}

func TestInvalidOutputIsRepairedOnce(t *testing.T) {
	e := startPlanning(t)
	t.Setenv("FAKE_PLAN_MODE", "invalid-once")
	story := e.create(contracts.CreateStoryRequest{Body: "Add Sub."})
	e.call(http.MethodPost, "/api/v1/stories/"+story.ID+"/rounds", nil, nil, http.StatusAccepted)
	v := e.waitIdle(story.ID)
	require.Equal(t, contracts.StoryAwaitingAnswers, v.Status, v.StatusReason)
	var d contracts.RunDetail
	e.call(http.MethodGet, "/api/v1/runs/"+v.Runs[0].ID, nil, &d, http.StatusOK)
	var out contracts.PlanOutput
	require.NoError(t, json.Unmarshal(d.Output, &out))
	assert.True(t, out.Repaired)
	var usage []map[string]any
	require.NoError(t, json.Unmarshal(d.Usage, &usage))
	require.Len(t, usage, 2)
	assert.Equal(t, "repair", usage[1]["invocation"])
	assert.Equal(t, 0.6, *d.CostUSD, "both invocations are paid")
}

func TestReadOnlyViolationFailsTheRound(t *testing.T) {
	e := startPlanning(t)
	t.Setenv("FAKE_PLAN_MODE", "write")
	story := e.create(contracts.CreateStoryRequest{Body: "Add Sub.", RepoPath: e.repo})
	e.call(http.MethodPost, "/api/v1/stories/"+story.ID+"/rounds", nil, nil, http.StatusAccepted)
	v := e.waitIdle(story.ID)
	assert.Equal(t, contracts.StoryFailed, v.Status)
	assert.Contains(t, v.StatusReason, "readonly_violation")
	assert.Empty(t, v.Plans)
	assert.Equal(t, "readonly_violation", v.Runs[0].ErrorKind)
}

func TestCancelRunningPlan(t *testing.T) {
	e := startPlanning(t)
	t.Setenv("FAKE_PLAN_MODE", "slow")
	story := e.create(contracts.CreateStoryRequest{Body: "Add Sub."})
	var run contracts.RunSummary
	e.call(http.MethodPost, "/api/v1/stories/"+story.ID+"/rounds", nil, &run, http.StatusAccepted)
	deadline := time.Now().Add(10 * time.Second)
	for e.story(story.ID).Runs[0].Status != contracts.RunRunning {
		require.True(t, time.Now().Before(deadline), "run never started")
		time.Sleep(20 * time.Millisecond)
	}
	start := time.Now()
	e.call(http.MethodPost, "/api/v1/runs/"+run.ID+"/cancel", nil, nil, http.StatusAccepted)
	v := e.waitIdle(story.ID)
	assert.Less(t, time.Since(start), 10*time.Second)
	assert.Equal(t, contracts.RunCancelled, v.Runs[0].Status)
	assert.Equal(t, contracts.StoryDraft, v.Status)
}

func TestReviewInvalidOutputIsRetriedThenFails(t *testing.T) {
	e := startPlanning(t)
	story := e.create(contracts.CreateStoryRequest{Body: "Add Sub."})
	e.call(http.MethodPost, "/api/v1/stories/"+story.ID+"/rounds", nil, nil, http.StatusAccepted)
	e.waitIdle(story.ID)
	t.Setenv("FAKE_CODEX_MODE", "invalid")
	e.call(http.MethodPost, "/api/v1/stories/"+story.ID+"/reviews", contracts.StartReviewRequest{PlanVersion: 1}, nil, http.StatusAccepted)
	v := e.waitIdle(story.ID)
	require.Len(t, v.Reviews, 1)
	assert.Equal(t, contracts.RunFailed, v.Reviews[0].RunStatus)
	i := slices.IndexFunc(v.Runs, func(r contracts.RunSummary) bool { return r.Kind == contracts.KindReview })
	assert.Equal(t, "invalid_output", v.Runs[i].ErrorKind)
	assert.Equal(t, contracts.StoryAwaitingAnswers, v.Status, "a failed review does not change the plan loop")
}

func gitStatus(t *testing.T, dir string) string {
	t.Helper()
	cmd := exec.Command("git", "status", "--porcelain")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return string(out)
}
