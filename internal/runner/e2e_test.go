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
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/internal/runner"
	"dor/internal/server"
	"dor/internal/work"
	"dor/pkg/client"
	"dor/pkg/contracts"
)

// demoRepo creates a Go module whose test needs a Sum function.
func demoRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"go.mod": "module demo\n\ngo 1.26\n",
		"sum_test.go": `package demo

import "testing"

func TestSum(t *testing.T) {
	if got := Sum(2, 3); got != 5 {
		t.Fatalf("Sum(2, 3) = %d, want 5", got)
	}
}
`,
		"sum.go": "package demo\n\nfunc Sum(a, b int) int { return 0 }\n",
	}
	for name, body := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644))
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "."}, {"commit", "-q", "-m", "initial"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}
	return dir
}

type env struct {
	url  string
	repo string
	hub  *runner.Hub
}

func start(t *testing.T) env {
	t.Helper()
	return startWith(t, startOpts{})
}

// startOpts customize the runner and the server of an end-to-end test.
type startOpts struct {
	log    *slog.Logger                    // default: discarded
	config func(*runner.Config)            // adjusts the worker configuration
	wrap   func(http.Handler) http.Handler // wraps the server handler
}

func startWith(t *testing.T, opts startOpts) env {
	t.Helper()
	// Isolate git from the developer configuration (signing, hooks).
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.com")

	queue := work.New(work.NewMemStore(), time.Now, 5*time.Second)
	tasks := circuit.New(queue, time.Now)
	var handler http.Handler = server.NewHandler(server.Deps{Queue: queue, Tasks: tasks})
	if opts.wrap != nil {
		handler = opts.wrap(handler)
	}
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)

	fake, err := filepath.Abs("testdata/fake-claude.sh")
	require.NoError(t, err)
	api, err := client.NewRunner(ts.URL, ts.Client())
	require.NoError(t, err)
	cfg := runner.Config{
		RunnerID:     "runner-test",
		Workdir:      t.TempDir(),
		ClaudeBin:    fake,
		PollInterval: 20 * time.Millisecond,
	}
	if opts.config != nil {
		opts.config(&cfg)
	}
	log := opts.log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	w := runner.NewWorker(cfg, api, log)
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
	return env{url: ts.URL, repo: demoRepo(t), hub: w.Hub()}
}

func createTask(t *testing.T, e env, req contracts.CreateTaskRequest) contracts.TaskView {
	t.Helper()
	body, err := json.Marshal(req)
	require.NoError(t, err)
	resp, err := http.Post(e.url+"/api/v1/tasks", "application/json", bytes.NewReader(body))
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusCreated, resp.StatusCode)
	var view contracts.TaskView
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&view))
	return view
}

func waitFor(t *testing.T, e env, id string, statuses ...string) contracts.TaskView {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	var view contracts.TaskView
	for time.Now().Before(deadline) {
		resp, err := http.Get(e.url + "/api/v1/tasks/" + id)
		require.NoError(t, err)
		view = contracts.TaskView{}
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&view))
		resp.Body.Close()
		for _, s := range statuses {
			if view.Status == s {
				return view
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	raw, _ := json.MarshalIndent(view, "", "  ")
	t.Fatalf("task did not reach %v:\n%s", statuses, raw)
	return view
}

func intp(n int) *int { return &n }

func goTest() []string { return []string{"go", "test", "-json", "-count=1", "./..."} }

func TestImplementFailCorrectGreen(t *testing.T) {
	e := start(t)
	task := createTask(t, e, contracts.CreateTaskRequest{
		RepoPath: e.repo, Spec: "Implement Sum(a, b int) int returning a + b.",
		TestCommand: goTest(), Evaluator: contracts.EvaluatorGoTestJSON, MaxCorrections: intp(3),
	})
	view := waitFor(t, e, task.ID, contracts.TaskTestsGreen, contracts.TaskBlockedFailure, contracts.TaskBlockedExecutionError, contracts.TaskBlockedCorrectionLimit, contracts.TaskWaitingHuman)
	require.Equal(t, contracts.TaskTestsGreen, view.Status, view.BlockedReason)
	assert.Equal(t, 1, view.Round)
	require.Len(t, view.Executions, 4)

	steps := []string{}
	for _, ex := range view.Executions {
		steps = append(steps, ex.StepID+":"+ex.Outcome)
		assert.Equal(t, "done", ex.Status)
	}
	assert.Equal(t, []string{"implement:delivered", "tests:tests_failed", "implement:delivered", "tests:tests_passed"}, steps)
	assert.Equal(t, "tests", view.Executions[2].FeedbackFrom, "the correction resumes implement with the failure of tests")

	var failed, passed contracts.ToolOutput
	require.NoError(t, json.Unmarshal(view.Executions[1].Output, &failed))
	require.NoError(t, json.Unmarshal(view.Executions[3].Output, &passed))
	assert.Equal(t, "test", failed.Classification)
	assert.Contains(t, failed.Diagnostic, "want 5")
	assert.NotEqual(t, failed.TargetCommit, passed.TargetCommit, "each run is tied to its commit")
	assert.Equal(t, view.LastCommit, passed.TargetCommit)
	assert.Equal(t, view.GreenCommit, passed.TargetCommit)

	var fix contracts.AgentOutput
	require.NoError(t, json.Unmarshal(view.Executions[2].Output, &fix))
	assert.Equal(t, task.SessionID, fix.SessionID, "the correction resumed the same session")

	snapshot, _, cancel := e.hub.Subscribe()
	cancel()
	panels := map[string]int{}
	for _, ev := range snapshot {
		panels[ev.Panel]++
	}
	assert.Positive(t, panels[runner.PanelAgent])
	assert.Positive(t, panels[runner.PanelTools])
}

// Out of corrections the task waits for a person, who may stop it.
func TestCorrectionLimitPauses(t *testing.T) {
	e := start(t)
	task := createTask(t, e, contracts.CreateTaskRequest{
		RepoPath: e.repo, Spec: "Implement Sum.", TestCommand: goTest(),
		Evaluator: contracts.EvaluatorGoTestJSON, MaxCorrections: intp(0),
	})
	view := waitFor(t, e, task.ID, contracts.TaskWaitingHuman, contracts.TaskTestsGreen, contracts.TaskBlockedFailure)
	require.Equal(t, contracts.TaskWaitingHuman, view.Status)
	assert.Len(t, view.Executions, 2)
	assert.Equal(t, contracts.PauseLimit, view.Pause.Reason)

	status, _ := respond(t, e, task.ID, contracts.TaskHumanResponse{Decision: contracts.DecisionApprove})
	assert.Equal(t, http.StatusBadRequest, status)
	status, view = respond(t, e, task.ID, contracts.TaskHumanResponse{Decision: contracts.DecisionStop})
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, contracts.TaskBlockedCorrectionLimit, view.Status)
	status, _ = respond(t, e, task.ID, contracts.TaskHumanResponse{Decision: contracts.DecisionStop})
	assert.Equal(t, http.StatusConflict, status)
}

func TestCommandOnlyTask(t *testing.T) {
	e := start(t)
	task := createTask(t, e, contracts.CreateTaskRequest{RepoPath: e.repo, TestCommand: []string{"git", "log", "--oneline"}})
	view := waitFor(t, e, task.ID, contracts.TaskTestsGreen, circuit.TaskTestsFailed, contracts.TaskBlockedExecutionError)
	require.Equal(t, contracts.TaskTestsGreen, view.Status)
	var out contracts.ToolOutput
	require.NoError(t, json.Unmarshal(view.Executions[0].Output, &out))
	assert.Equal(t, 0, out.ExitCode)
	assert.NotEmpty(t, out.TargetCommit)
}

func TestFailingCommandIsRecorded(t *testing.T) {
	e := start(t)
	task := createTask(t, e, contracts.CreateTaskRequest{RepoPath: e.repo, TestCommand: []string{"go", "test", "./..."}})
	view := waitFor(t, e, task.ID, circuit.TaskTestsFailed, contracts.TaskTestsGreen, contracts.TaskBlockedExecutionError)
	assert.Equal(t, circuit.TaskTestsFailed, view.Status)
	var out contracts.ToolOutput
	require.NoError(t, json.Unmarshal(view.Executions[0].Output, &out))
	assert.Equal(t, 1, out.ExitCode)
	assert.Equal(t, "ambiguous", out.Classification)
}

func TestMissingCommandIsExecutionError(t *testing.T) {
	e := start(t)
	task := createTask(t, e, contracts.CreateTaskRequest{RepoPath: e.repo, TestCommand: []string{"definitely-not-a-command"}})
	view := waitFor(t, e, task.ID, contracts.TaskBlockedExecutionError, circuit.TaskTestsFailed, contracts.TaskTestsGreen)
	assert.Equal(t, contracts.TaskBlockedExecutionError, view.Status)
}

func TestDeliveryWithoutCommitIsRejected(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_MODE", "no-commit")
	e := start(t)
	task := createTask(t, e, contracts.CreateTaskRequest{RepoPath: e.repo, Spec: "Implement Sum.", TestCommand: goTest(), Evaluator: contracts.EvaluatorGoTestJSON})
	view := waitFor(t, e, task.ID, contracts.TaskBlockedFailure, contracts.TaskTesting)
	assert.Equal(t, contracts.TaskBlockedFailure, view.Status)
	assert.Equal(t, "agent_delivery_invalid", view.Executions[0].ErrorKind)
	assert.Len(t, view.Executions, 1, "no tests are enabled without a valid delivery")
}

// syncBuffer is a console the worker writes to from several goroutines.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestProgressOnConsoleAndTestOutputInTranscript(t *testing.T) {
	console := &syncBuffer{}
	var (
		mu     sync.Mutex
		events []contracts.EventsRequest
	)
	e := startWith(t, startOpts{
		log: slog.New(slog.NewTextHandler(console, nil)),
		config: func(c *runner.Config) {
			c.ProgressInterval = 20 * time.Millisecond
		},
		// The memory server has no transcripts: record them here instead.
		wrap: func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/runner/v1/events" {
					next.ServeHTTP(w, r)
					return
				}
				var req contracts.EventsRequest
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				mu.Lock()
				events = append(events, req)
				mu.Unlock()
				w.WriteHeader(http.StatusNoContent)
			})
		},
	})
	task := createTask(t, e, contracts.CreateTaskRequest{
		RepoPath: e.repo, Spec: "Implement Sum(a, b int) int returning a + b.",
		TestCommand: goTest(), Evaluator: contracts.EvaluatorGoTestJSON, MaxCorrections: intp(3),
	})
	view := waitFor(t, e, task.ID, contracts.TaskTestsGreen, contracts.TaskBlockedFailure, contracts.TaskBlockedExecutionError, contracts.TaskBlockedCorrectionLimit, contracts.TaskWaitingHuman)
	require.Equal(t, contracts.TaskTestsGreen, view.Status, view.BlockedReason)

	out := console.String()
	assert.Contains(t, out, `msg="action started"`)
	assert.Contains(t, out, `msg="still running"`)
	assert.Contains(t, out, `msg="action finished"`)
	assert.Contains(t, out, `tool=Write file=sum.go`)
	assert.Contains(t, out, "status=tests_failed")
	assert.Contains(t, out, "status=tests_passed")
	assert.Contains(t, out, "task_id="+task.ID)

	mu.Lock()
	defer mu.Unlock()
	streams := map[string]int{}
	testItems := map[string]bool{}
	for _, req := range events {
		for _, ev := range req.Events {
			streams[ev.Stream]++
			if ev.Stream == "tool-stdout" {
				testItems[req.WorkItemID] = true
			}
		}
	}
	assert.Positive(t, streams["claude"])
	assert.Positive(t, streams["tool-stdout"])
	assert.Positive(t, streams["runner"])
	assert.Len(t, testItems, 2, "both test steps published their output")
}

// startInClone starts a runner inside a clone of the demo repository whose
// origin is a bare repository; it returns the env, the clone and the URL of
// origin.
func startInClone(t *testing.T) (e env, clone, url string) {
	t.Helper()
	root := t.TempDir()
	clone = filepath.Join(root, "clone")
	e = startWith(t, startOpts{config: func(c *runner.Config) { c.RepoRoot = clone }})
	origin := filepath.Join(root, "origin.git")
	for _, args := range [][]string{{"clone", "-q", "--bare", e.repo, origin}, {"clone", "-q", origin, clone}} {
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	return e, clone, "file://" + origin
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	require.NoError(t, err)
	return string(bytes.TrimSpace(out))
}

func TestDeliveryIsIntegratedIntoTheRunnerRepository(t *testing.T) {
	e, clone, url := startInClone(t)
	before := gitOut(t, clone, "rev-parse", "main")
	task := createTask(t, e, contracts.CreateTaskRequest{RepoURL: url, BaseRef: "main", Spec: "Implement Sum.", Integrate: true})
	view := waitFor(t, e, task.ID, contracts.TaskDelivered, contracts.TaskBlockedFailure)
	require.Equal(t, contracts.TaskDelivered, view.Status, view.BlockedReason)
	require.NotNil(t, view.Integration)
	assert.Equal(t, contracts.IntegrateModeCommit, view.Integration.Mode)
	assert.Equal(t, view.Integration.Commit, gitOut(t, clone, "rev-parse", "main"), "main advanced in the runner repository")
	assert.Equal(t, before, gitOut(t, clone, "rev-parse", "main~1"))
	assert.Equal(t, before, gitOut(t, clone, "rev-parse", "origin/main"), "nothing is pushed")
	assert.Empty(t, gitOut(t, clone, "branch", "--list", view.Branch), "the task branch is deleted")
	assert.NotContains(t, gitOut(t, clone, "worktree", "list"), task.ID)
}

func TestSeveralCommitsStayAsABranch(t *testing.T) {
	e, clone, url := startInClone(t)
	before := gitOut(t, clone, "rev-parse", "main")
	task := createTask(t, e, contracts.CreateTaskRequest{
		RepoURL: url, BaseRef: "main", Spec: "Implement Sum.", TestCommand: goTest(),
		Evaluator: contracts.EvaluatorGoTestJSON, MaxCorrections: intp(1), Integrate: true,
	})
	view := waitFor(t, e, task.ID, contracts.TaskTestsGreen, contracts.TaskBlockedFailure, contracts.TaskBlockedCorrectionLimit, contracts.TaskBlockedExecutionError, contracts.TaskWaitingHuman)
	require.Equal(t, contracts.TaskTestsGreen, view.Status, view.BlockedReason)
	require.NotNil(t, view.Integration)
	assert.Equal(t, contracts.IntegrateModeBranch, view.Integration.Mode)
	assert.Equal(t, 2, view.Integration.Commits)
	assert.Equal(t, view.GreenCommit, gitOut(t, clone, "rev-parse", "refs/heads/"+view.Branch))
	assert.Equal(t, before, gitOut(t, clone, "rev-parse", "main"))
	assert.Equal(t, "integrate", view.Executions[len(view.Executions)-1].StepID)
}

func TestAnotherOriginFailsAtOnce(t *testing.T) {
	e, _, _ := startInClone(t)
	task := createTask(t, e, contracts.CreateTaskRequest{RepoURL: "https://git.example.com/other.git", BaseRef: "main", Spec: "Implement Sum.", Integrate: true})
	view := waitFor(t, e, task.ID, contracts.TaskBlockedFailure, contracts.TaskDelivered)
	require.Equal(t, contracts.TaskBlockedFailure, view.Status)
	assert.Equal(t, "repo_mismatch", view.Executions[0].ErrorKind)
	assert.Equal(t, 1, view.Executions[0].Attempt, "not retried")
}

// An agent that asks a person pauses the task without a commit: the questions
// reach the server in the output of the execution and in the pause.
func TestAgentNeedsHumanQuestions(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_MODE", "ask")
	e := start(t)
	task := createTask(t, e, contracts.CreateTaskRequest{RepoPath: e.repo, Spec: "Implement Sum.", TestCommand: goTest(), Evaluator: contracts.EvaluatorGoTestJSON})
	view := waitFor(t, e, task.ID, contracts.TaskWaitingHuman, contracts.TaskBlockedFailure, contracts.TaskTestsGreen)
	require.Equal(t, contracts.TaskWaitingHuman, view.Status, view.BlockedReason)
	require.Len(t, view.Executions, 1, "no tests run on a request for help")
	require.NotNil(t, view.Pause)
	assert.Equal(t, []string{"Which storage?", "Which port?"}, view.Pause.Questions)
	assert.Equal(t, contracts.OutcomeNeedsHuman, view.Executions[0].Outcome)

	var out contracts.AgentOutput
	require.NoError(t, json.Unmarshal(view.Executions[0].Output, &out))
	require.NotNil(t, out.NeedsHuman)
	assert.Equal(t, []string{"Which storage?", "Which port?"}, out.NeedsHuman.Questions)
	assert.Nil(t, out.NeedsHuman.Redesign)
	assert.NotEmpty(t, out.SessionID, "the session is kept to resume it with the answer")
	assert.Equal(t, gitOut(t, e.repo, "rev-parse", "HEAD"), out.Commit, "no new commit")
}

func TestAgentRequestsRedesign(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_MODE", "redesign")
	e := start(t)
	task := createTask(t, e, contracts.CreateTaskRequest{RepoPath: e.repo, Spec: "Implement Sum.", TestCommand: goTest(), Evaluator: contracts.EvaluatorGoTestJSON})
	view := waitFor(t, e, task.ID, contracts.TaskWaitingHuman, contracts.TaskBlockedFailure, contracts.TaskTestsGreen)
	require.Equal(t, contracts.TaskWaitingHuman, view.Status, view.BlockedReason)
	require.NotNil(t, view.Pause)
	assert.Equal(t, contracts.PauseRedesign, view.Pause.Reason)
	var out contracts.AgentOutput
	require.NoError(t, json.Unmarshal(view.Executions[0].Output, &out))
	require.NotNil(t, out.NeedsHuman)
	assert.Equal(t, &contracts.RedesignRequest{Reason: "the plan needs a queue", Proposal: "add a queue unit first"}, out.NeedsHuman.Redesign)
	assert.Empty(t, out.NeedsHuman.Questions)
}

// respond posts the response of a person to a paused task and returns the
// HTTP status and the task.
func respond(t *testing.T, e env, id string, resp contracts.TaskHumanResponse) (int, contracts.TaskView) {
	t.Helper()
	body, err := json.Marshal(resp)
	require.NoError(t, err)
	r, err := http.Post(e.url+"/api/v1/tasks/"+id+"/respond", "application/json", bytes.NewReader(body))
	require.NoError(t, err)
	defer r.Body.Close()
	var view contracts.TaskView
	if r.StatusCode == http.StatusOK {
		require.NoError(t, json.NewDecoder(r.Body).Decode(&view))
	}
	return r.StatusCode, view
}

// While one task waits for a person, the runner goes on with another one in
// its own worktree until it is green; the answers then resume the session of
// the paused task, which ends green too.
func TestPausedTaskLetsTheRunnerGoOn(t *testing.T) {
	prompts := filepath.Join(t.TempDir(), "prompts.log")
	t.Setenv("FAKE_CLAUDE_PROMPT_LOG", prompts)
	e := start(t)
	paused := createTask(t, e, contracts.CreateTaskRequest{RepoPath: e.repo, Spec: "Implement Sum. FAKE_ASK", TestCommand: goTest(), Evaluator: contracts.EvaluatorGoTestJSON})
	view := waitFor(t, e, paused.ID, contracts.TaskWaitingHuman, contracts.TaskBlockedFailure, contracts.TaskTestsGreen)
	require.Equal(t, contracts.TaskWaitingHuman, view.Status, view.BlockedReason)
	stoppedAt := view.Pause.Commit

	other := createTask(t, e, contracts.CreateTaskRequest{RepoPath: e.repo, Spec: "Implement Sum.", TestCommand: goTest(), Evaluator: contracts.EvaluatorGoTestJSON})
	done := waitFor(t, e, other.ID, contracts.TaskTestsGreen, contracts.TaskBlockedFailure, contracts.TaskBlockedExecutionError, contracts.TaskWaitingHuman)
	require.Equal(t, contracts.TaskTestsGreen, done.Status, done.BlockedReason)
	view = waitFor(t, e, paused.ID, contracts.TaskWaitingHuman)
	assert.Len(t, view.Executions, 1, "nothing of the paused task ran meanwhile")

	status, resumed := respond(t, e, paused.ID, contracts.TaskHumanResponse{Answers: []string{"Postgres", "8080"}})
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, contracts.TaskImplementing, resumed.Status)
	view = waitFor(t, e, paused.ID, contracts.TaskTestsGreen, contracts.TaskBlockedFailure, contracts.TaskBlockedExecutionError, contracts.TaskWaitingHuman)
	require.Equal(t, contracts.TaskTestsGreen, view.Status, view.BlockedReason)

	reply := view.Executions[1]
	assert.Equal(t, "implement", reply.StepID)
	assert.Equal(t, "human", reply.FeedbackFrom)
	assert.Equal(t, stoppedAt, reply.TargetCommit)
	var first, second contracts.AgentOutput
	require.NoError(t, json.Unmarshal(view.Executions[0].Output, &first))
	require.NoError(t, json.Unmarshal(reply.Output, &second))
	assert.Equal(t, first.SessionID, second.SessionID, "the same session goes on")
	require.Len(t, view.PauseHistory, 1)

	log, err := os.ReadFile(prompts)
	require.NoError(t, err)
	assert.Contains(t, string(log), "1. Which storage?\n   Answer: Postgres\n2. Which port?\n   Answer: 8080")
	assert.Contains(t, string(log), "Go on from where you stopped")
}
