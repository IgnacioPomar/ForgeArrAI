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
	url        string
	repo       string
	hub        *runner.Hub
	executions *circuit.Circuit // the same circuit the HTTP API serves, for what only the planning drives
	queue      *work.Queue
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
	executions := circuit.New(queue, time.Now)
	var handler http.Handler = server.NewHandler(server.Deps{Queue: queue, Executions: executions})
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
	return env{url: ts.URL, repo: demoRepo(t), hub: w.Hub(), executions: executions, queue: queue}
}

func createExecution(t *testing.T, e env, req contracts.CreateExecutionRequest) contracts.ExecutionView {
	t.Helper()
	body, err := json.Marshal(req)
	require.NoError(t, err)
	resp, err := http.Post(e.url+"/api/v1/executions", "application/json", bytes.NewReader(body))
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusCreated, resp.StatusCode)
	var view contracts.ExecutionView
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&view))
	return view
}

func waitFor(t *testing.T, e env, id string, statuses ...string) contracts.ExecutionView {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	var view contracts.ExecutionView
	for time.Now().Before(deadline) {
		resp, err := http.Get(e.url + "/api/v1/executions/" + id)
		require.NoError(t, err)
		view = contracts.ExecutionView{}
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
	execution := createExecution(t, e, contracts.CreateExecutionRequest{
		RepoPath: e.repo, Spec: "Implement Sum(a, b int) int returning a + b.",
		TestCommand: goTest(), Evaluator: contracts.EvaluatorGoTestJSON, MaxCorrections: intp(3),
	})
	view := waitFor(t, e, execution.ID, contracts.ExecutionTestsGreen, contracts.ExecutionBlockedFailure, contracts.ExecutionBlockedError, contracts.ExecutionBlockedCorrectionLimit, contracts.ExecutionWaitingHuman)
	require.Equal(t, contracts.ExecutionTestsGreen, view.Status, view.BlockedReason)
	assert.Equal(t, 1, view.Round)
	require.Len(t, view.Attempts, 4)

	steps := []string{}
	for _, ex := range view.Attempts {
		steps = append(steps, ex.StepID+":"+ex.Outcome)
		assert.Equal(t, "done", ex.Status)
	}
	assert.Equal(t, []string{"implement:delivered", "tests:tests_failed", "implement:delivered", "tests:tests_passed"}, steps)
	assert.Equal(t, "tests", view.Attempts[2].FeedbackFrom, "the correction resumes implement with the failure of tests")

	var failed, passed contracts.ToolOutput
	require.NoError(t, json.Unmarshal(view.Attempts[1].Output, &failed))
	require.NoError(t, json.Unmarshal(view.Attempts[3].Output, &passed))
	assert.Equal(t, "test", failed.Classification)
	assert.Contains(t, failed.Diagnostic, "want 5")
	assert.NotEqual(t, failed.TargetCommit, passed.TargetCommit, "each run is tied to its commit")
	assert.Equal(t, view.LastCommit, passed.TargetCommit)
	assert.Equal(t, view.GreenCommit, passed.TargetCommit)
	assert.NotEmpty(t, passed.TargetTree)
	tested := 0
	for _, e := range view.Checks {
		if e.CheckID == "tests" {
			tested++
			assert.Equal(t, contracts.CheckPassed, e.Status)
			assert.Equal(t, passed.TargetTree, e.TreeSHA, "the evidence keeps the tree tested")
		}
	}
	assert.Equal(t, 1, tested)

	var fix contracts.AgentOutput
	require.NoError(t, json.Unmarshal(view.Attempts[2].Output, &fix))
	assert.Equal(t, execution.SessionID, fix.SessionID, "the correction resumed the same session")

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
	execution := createExecution(t, e, contracts.CreateExecutionRequest{
		RepoPath: e.repo, Spec: "Implement Sum.", TestCommand: goTest(),
		Evaluator: contracts.EvaluatorGoTestJSON, MaxCorrections: intp(0),
	})
	view := waitFor(t, e, execution.ID, contracts.ExecutionWaitingHuman, contracts.ExecutionTestsGreen, contracts.ExecutionBlockedFailure)
	require.Equal(t, contracts.ExecutionWaitingHuman, view.Status)
	assert.Len(t, view.Attempts, 2)
	assert.Equal(t, contracts.PauseLimit, view.Pause.Reason)

	status, _ := respond(t, e, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionApprove})
	assert.Equal(t, http.StatusBadRequest, status)
	status, view = respond(t, e, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionStop})
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, contracts.ExecutionBlockedCorrectionLimit, view.Status)
	status, _ = respond(t, e, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionStop})
	assert.Equal(t, http.StatusConflict, status)
}

func TestCommandOnlyExecution(t *testing.T) {
	e := start(t)
	execution := createExecution(t, e, contracts.CreateExecutionRequest{RepoPath: e.repo, TestCommand: []string{"git", "log", "--oneline"}})
	view := waitFor(t, e, execution.ID, contracts.ExecutionTestsGreen, circuit.ExecutionTestsFailed, contracts.ExecutionBlockedError)
	require.Equal(t, contracts.ExecutionTestsGreen, view.Status)
	var out contracts.ToolOutput
	require.NoError(t, json.Unmarshal(view.Attempts[0].Output, &out))
	assert.Equal(t, 0, out.ExitCode)
	assert.NotEmpty(t, out.TargetCommit)
}

func TestFailingCommandIsRecorded(t *testing.T) {
	e := start(t)
	execution := createExecution(t, e, contracts.CreateExecutionRequest{RepoPath: e.repo, TestCommand: []string{"go", "test", "./..."}})
	view := waitFor(t, e, execution.ID, circuit.ExecutionTestsFailed, contracts.ExecutionTestsGreen, contracts.ExecutionBlockedError)
	assert.Equal(t, circuit.ExecutionTestsFailed, view.Status)
	var out contracts.ToolOutput
	require.NoError(t, json.Unmarshal(view.Attempts[0].Output, &out))
	assert.Equal(t, 1, out.ExitCode)
	assert.Equal(t, "ambiguous", out.Classification)
}

func TestMissingCommandIsExecutionError(t *testing.T) {
	e := start(t)
	execution := createExecution(t, e, contracts.CreateExecutionRequest{RepoPath: e.repo, TestCommand: []string{"definitely-not-a-command"}})
	view := waitFor(t, e, execution.ID, contracts.ExecutionBlockedError, circuit.ExecutionTestsFailed, contracts.ExecutionTestsGreen)
	assert.Equal(t, contracts.ExecutionBlockedError, view.Status)
}

func TestDeliveryWithoutCommitIsRejected(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_MODE", "no-commit")
	e := start(t)
	execution := createExecution(t, e, contracts.CreateExecutionRequest{RepoPath: e.repo, Spec: "Implement Sum.", TestCommand: goTest(), Evaluator: contracts.EvaluatorGoTestJSON})
	view := waitFor(t, e, execution.ID, contracts.ExecutionBlockedFailure, contracts.ExecutionTesting)
	assert.Equal(t, contracts.ExecutionBlockedFailure, view.Status)
	assert.Equal(t, "agent_delivery_invalid", view.Attempts[0].ErrorKind)
	assert.Len(t, view.Attempts, 1, "no tests are enabled without a valid delivery")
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
	execution := createExecution(t, e, contracts.CreateExecutionRequest{
		RepoPath: e.repo, Spec: "Implement Sum(a, b int) int returning a + b.",
		TestCommand: goTest(), Evaluator: contracts.EvaluatorGoTestJSON, MaxCorrections: intp(3),
	})
	view := waitFor(t, e, execution.ID, contracts.ExecutionTestsGreen, contracts.ExecutionBlockedFailure, contracts.ExecutionBlockedError, contracts.ExecutionBlockedCorrectionLimit, contracts.ExecutionWaitingHuman)
	require.Equal(t, contracts.ExecutionTestsGreen, view.Status, view.BlockedReason)

	out := console.String()
	assert.Contains(t, out, `msg="action started"`)
	assert.Contains(t, out, `msg="still running"`)
	assert.Contains(t, out, `msg="action finished"`)
	assert.Contains(t, out, `tool=Write file=sum.go`)
	assert.Contains(t, out, "status=tests_failed")
	assert.Contains(t, out, "status=tests_passed")
	assert.Contains(t, out, "task_id="+execution.ID)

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
	execution := createExecution(t, e, contracts.CreateExecutionRequest{RepoURL: url, BaseRef: "main", Spec: "Implement Sum.", Integrate: true})
	view := waitFor(t, e, execution.ID, contracts.ExecutionDelivered, contracts.ExecutionBlockedFailure)
	require.Equal(t, contracts.ExecutionDelivered, view.Status, view.BlockedReason)
	require.NotNil(t, view.Integration)
	assert.Equal(t, contracts.IntegrateModeCommit, view.Integration.Mode)
	assert.Equal(t, view.Integration.Commit, gitOut(t, clone, "rev-parse", "main"), "main advanced in the runner repository")
	assert.Equal(t, before, gitOut(t, clone, "rev-parse", "main~1"))
	assert.Equal(t, before, gitOut(t, clone, "rev-parse", "origin/main"), "nothing is pushed")
	assert.Empty(t, gitOut(t, clone, "branch", "--list", view.Branch), "the task branch is deleted")
	assert.NotContains(t, gitOut(t, clone, "worktree", "list"), execution.ID)
}

func TestSeveralCommitsStayAsABranch(t *testing.T) {
	e, clone, url := startInClone(t)
	before := gitOut(t, clone, "rev-parse", "main")
	execution := createExecution(t, e, contracts.CreateExecutionRequest{
		RepoURL: url, BaseRef: "main", Spec: "Implement Sum.", TestCommand: goTest(),
		Evaluator: contracts.EvaluatorGoTestJSON, MaxCorrections: intp(1), Integrate: true,
	})
	view := waitFor(t, e, execution.ID, contracts.ExecutionTestsGreen, contracts.ExecutionBlockedFailure, contracts.ExecutionBlockedCorrectionLimit, contracts.ExecutionBlockedError, contracts.ExecutionWaitingHuman)
	require.Equal(t, contracts.ExecutionTestsGreen, view.Status, view.BlockedReason)
	require.NotNil(t, view.Integration)
	assert.Equal(t, contracts.IntegrateModeBranch, view.Integration.Mode)
	assert.Equal(t, 2, view.Integration.Commits)
	assert.Equal(t, view.GreenCommit, gitOut(t, clone, "rev-parse", "refs/heads/"+view.Branch))
	assert.Equal(t, before, gitOut(t, clone, "rev-parse", "main"))
	assert.Equal(t, "integrate", view.Attempts[len(view.Attempts)-1].StepID)
}

func TestAnotherOriginFailsAtOnce(t *testing.T) {
	e, _, _ := startInClone(t)
	execution := createExecution(t, e, contracts.CreateExecutionRequest{RepoURL: "https://git.example.com/other.git", BaseRef: "main", Spec: "Implement Sum.", Integrate: true})
	view := waitFor(t, e, execution.ID, contracts.ExecutionBlockedFailure, contracts.ExecutionDelivered)
	require.Equal(t, contracts.ExecutionBlockedFailure, view.Status)
	assert.Equal(t, "repo_mismatch", view.Attempts[0].ErrorKind)
	assert.Equal(t, 1, view.Attempts[0].Attempt, "not retried")
}

// An agent that asks a person pauses the task without a commit: the questions
// reach the server in the output of the execution and in the pause.
func TestAgentNeedsHumanQuestions(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_MODE", "ask")
	e := start(t)
	execution := createExecution(t, e, contracts.CreateExecutionRequest{RepoPath: e.repo, Spec: "Implement Sum.", TestCommand: goTest(), Evaluator: contracts.EvaluatorGoTestJSON})
	view := waitFor(t, e, execution.ID, contracts.ExecutionWaitingHuman, contracts.ExecutionBlockedFailure, contracts.ExecutionTestsGreen)
	require.Equal(t, contracts.ExecutionWaitingHuman, view.Status, view.BlockedReason)
	require.Len(t, view.Attempts, 1, "no tests run on a request for help")
	require.NotNil(t, view.Pause)
	assert.Equal(t, []string{"Which storage?", "Which port?"}, view.Pause.Questions)
	assert.Equal(t, contracts.OutcomeNeedsHuman, view.Attempts[0].Outcome)

	var out contracts.AgentOutput
	require.NoError(t, json.Unmarshal(view.Attempts[0].Output, &out))
	require.NotNil(t, out.NeedsHuman)
	assert.Equal(t, []string{"Which storage?", "Which port?"}, out.NeedsHuman.Questions)
	assert.Nil(t, out.NeedsHuman.Redesign)
	assert.NotEmpty(t, out.SessionID, "the session is kept to resume it with the answer")
	assert.Equal(t, gitOut(t, e.repo, "rev-parse", "HEAD"), out.Commit, "no new commit")
}

func TestAgentRequestsRedesign(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_MODE", "redesign")
	e := start(t)
	execution := createExecution(t, e, contracts.CreateExecutionRequest{RepoPath: e.repo, Spec: "Implement Sum.", TestCommand: goTest(), Evaluator: contracts.EvaluatorGoTestJSON})
	view := waitFor(t, e, execution.ID, contracts.ExecutionWaitingHuman, contracts.ExecutionBlockedFailure, contracts.ExecutionTestsGreen)
	require.Equal(t, contracts.ExecutionWaitingHuman, view.Status, view.BlockedReason)
	require.NotNil(t, view.Pause)
	assert.Equal(t, contracts.PauseRedesign, view.Pause.Reason)
	var out contracts.AgentOutput
	require.NoError(t, json.Unmarshal(view.Attempts[0].Output, &out))
	require.NotNil(t, out.NeedsHuman)
	assert.Equal(t, &contracts.RedesignRequest{Reason: "the plan needs a queue", Proposal: "add a queue unit first"}, out.NeedsHuman.Redesign)
	assert.Empty(t, out.NeedsHuman.Questions)
}

// respond posts the response of a person to a paused task and returns the
// HTTP status and the task.
func respond(t *testing.T, e env, id string, resp contracts.ExecutionHumanResponse) (int, contracts.ExecutionView) {
	t.Helper()
	body, err := json.Marshal(resp)
	require.NoError(t, err)
	r, err := http.Post(e.url+"/api/v1/executions/"+id+"/respond", "application/json", bytes.NewReader(body))
	require.NoError(t, err)
	defer r.Body.Close()
	var view contracts.ExecutionView
	if r.StatusCode == http.StatusOK {
		require.NoError(t, json.NewDecoder(r.Body).Decode(&view))
	}
	return r.StatusCode, view
}

// While one task waits for a person, the runner goes on with another one in
// its own worktree until it is green; the answers then resume the session of
// the paused task, which ends green too.
func TestPausedExecutionLetsTheRunnerGoOn(t *testing.T) {
	prompts := filepath.Join(t.TempDir(), "prompts.log")
	t.Setenv("FAKE_CLAUDE_PROMPT_LOG", prompts)
	e := start(t)
	paused := createExecution(t, e, contracts.CreateExecutionRequest{RepoPath: e.repo, Spec: "Implement Sum. FAKE_ASK", TestCommand: goTest(), Evaluator: contracts.EvaluatorGoTestJSON})
	view := waitFor(t, e, paused.ID, contracts.ExecutionWaitingHuman, contracts.ExecutionBlockedFailure, contracts.ExecutionTestsGreen)
	require.Equal(t, contracts.ExecutionWaitingHuman, view.Status, view.BlockedReason)
	stoppedAt := view.Pause.Commit

	other := createExecution(t, e, contracts.CreateExecutionRequest{RepoPath: e.repo, Spec: "Implement Sum.", TestCommand: goTest(), Evaluator: contracts.EvaluatorGoTestJSON})
	done := waitFor(t, e, other.ID, contracts.ExecutionTestsGreen, contracts.ExecutionBlockedFailure, contracts.ExecutionBlockedError, contracts.ExecutionWaitingHuman)
	require.Equal(t, contracts.ExecutionTestsGreen, done.Status, done.BlockedReason)
	view = waitFor(t, e, paused.ID, contracts.ExecutionWaitingHuman)
	assert.Len(t, view.Attempts, 1, "nothing of the paused task ran meanwhile")

	status, resumed := respond(t, e, paused.ID, contracts.ExecutionHumanResponse{Answers: []string{"Postgres", "8080"}})
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, contracts.ExecutionImplementing, resumed.Status)
	view = waitFor(t, e, paused.ID, contracts.ExecutionTestsGreen, contracts.ExecutionBlockedFailure, contracts.ExecutionBlockedError, contracts.ExecutionWaitingHuman)
	require.Equal(t, contracts.ExecutionTestsGreen, view.Status, view.BlockedReason)

	reply := view.Attempts[1]
	assert.Equal(t, "implement", reply.StepID)
	assert.Equal(t, "human", reply.FeedbackFrom)
	assert.Equal(t, stoppedAt, reply.TargetCommit)
	var first, second contracts.AgentOutput
	require.NoError(t, json.Unmarshal(view.Attempts[0].Output, &first))
	require.NoError(t, json.Unmarshal(reply.Output, &second))
	assert.Equal(t, first.SessionID, second.SessionID, "the same session goes on")
	require.Len(t, view.PauseHistory, 1)

	log, err := os.ReadFile(prompts)
	require.NoError(t, err)
	assert.Contains(t, string(log), "1. Which storage?\n   Answer: Postgres\n2. Which port?\n   Answer: 8080")
	assert.Contains(t, string(log), "Go on from where you stopped")
}

// checkScript writes a test command that runs inject the first time only
// (or every time with always) and then the tests of the worktree. inject
// runs with $CLONE set to the runner repository.
func checkScript(t *testing.T, clone, inject string, always bool) string {
	t.Helper()
	dir := t.TempDir()
	script := filepath.Join(dir, "check.sh")
	body := "#!/bin/sh\nset -e\nCLONE='" + clone + "'\n"
	if always {
		body += inject + "\n"
	} else {
		body += "if [ ! -f '" + filepath.Join(dir, "injected") + "' ]; then\n  touch '" + filepath.Join(dir, "injected") + "'\n" + inject + "\nfi\n"
	}
	body += "exec go test -json -count=1 ./...\n"
	require.NoError(t, os.WriteFile(script, []byte(body), 0o755))
	return script
}

// reviewedFlow tests the unit with command and reviews it with the fake
// adversary (a blocker the first time, nothing afterwards), then integrates
// it.
func reviewedFlow(command string) *contracts.FlowRef {
	def := `{
  "schema_version": 3,
  "policy": "development",
  "checks": {
    "unit-tests": {"type": "unit", "scope": "unit", "required": true},
    "review": {"type": "review", "scope": "unit", "required": true}
  },
  "unit": [
    {"id": "implement", "kind": "agent", "prompt": "implementer@1", "session": "unit"},
    {"id": "unit_tests", "kind": "tool", "tool": "unit-tests", "after": ["implement"], "check": "unit-tests",
     "on_fail": {"feedback_to": "implement", "max_attempts": 2}},
    {"id": "adversary", "kind": "agent", "prompt": "adversary@1", "after": ["unit_tests"], "check": "review",
     "output": "findings", "on_findings": {"feedback_to": "implement", "max_attempts": 1}}
  ],
  "final": [{"id": "integrate", "kind": "integrate"}],
  "tools": {"unit-tests": {"command": "sh '` + command + `'", "evaluator": "go-test-json"}}
}`
	return &contracts.FlowRef{
		FlowID: "F-1", Name: "reviewed", Version: 1, Definition: json.RawMessage(def),
		Prompts: []contracts.PinnedPrompt{
			{Ref: "implementer@1", Sha256: "s1", Content: "FAKE_IMPL unit {{unit.title}}: {{unit.spec}}"},
			{Ref: "implementer-fix@1", Sha256: "s2", ResumeOf: "implementer@1", Content: "FAKE_RESUME round {{round}}\n{{diagnostics}}\n{{findings}}"},
			{Ref: "adversary@1", Sha256: "s3", Content: "FAKE_REVIEW. Handoff: {{handoff_path}}"},
		},
	}
}

// integrationRun is how a task ended its integration: the runs of the
// review, the evidence on the candidate and the base branch.
type integrationRun struct {
	view    contracts.ExecutionView
	reviews int
	checks  map[string]string
}

func integrationOf(view contracts.ExecutionView) integrationRun {
	run := integrationRun{view: view, checks: map[string]string{}}
	for _, ex := range view.Attempts {
		if ex.StepID == "adversary" {
			run.reviews++
		}
	}
	for _, e := range view.Checks {
		if e.Scope == "integration" {
			run.checks[e.CheckID] = e.Status
		}
	}
	return run
}

// The base advances, while the task is implemented, with a commit that
// breaks the delivery once combined: the rebased candidate fails its tests
// and the base is left as it was. The commit added a file, so the patch is
// the same and the review is not repeated.
func TestCandidateWithARegressionLeavesTheBase(t *testing.T) {
	e, clone, url := startInClone(t)
	inject := `cat > "$CLONE/neg_test.go" <<'GO'
package demo

import "testing"

func TestSumOfNegatives(t *testing.T) {
	if got := Sum(-2, -3); got != -6 {
		t.Fatalf("Sum(-2, -3) = %d, want -6", got)
	}
}
GO
git -C "$CLONE" add neg_test.go
git -C "$CLONE" commit -q -m "base: test negatives"`
	execution := createExecution(t, e, contracts.CreateExecutionRequest{
		RepoURL: url, BaseRef: "main", Spec: "# Plan\n\nSum.", Integrate: true,
		Tasks: []contracts.ExecutionTask{{ID: "sum", Title: "Fix Sum", Spec: "Make Sum add."}},
		Flow:  reviewedFlow(checkScript(t, clone, inject, false)),
	})
	view := waitFor(t, e, execution.ID, contracts.ExecutionWaitingHuman, contracts.ExecutionTestsGreen, contracts.ExecutionBlockedFailure, contracts.ExecutionBlockedError, contracts.ExecutionBlockedCorrectionLimit)
	require.Equal(t, contracts.ExecutionWaitingHuman, view.Status, view.BlockedReason)
	require.NotNil(t, view.Pause)
	assert.Equal(t, "integrate", view.Pause.StepID)
	assert.Contains(t, view.Pause.Diagnostics, "want -6")
	require.NotNil(t, view.IntegrationState)
	candidate := view.IntegrationState.Candidate
	assert.Equal(t, candidate, view.LastCommit)
	assert.NotEqual(t, view.IntegrationState.Commit, candidate)

	run := integrationOf(view)
	assert.Equal(t, map[string]string{"unit-tests": contracts.CheckFailed, "review": contracts.CheckPassed}, run.checks)
	assert.Equal(t, 2, run.reviews, "same patch: the review of the unit holds")
	assert.Equal(t, "base: test negatives", gitOut(t, clone, "log", "-1", "--format=%s", "main"), "the base did not move")
	assert.Equal(t, gitOut(t, clone, "rev-parse", "main"), gitOut(t, clone, "rev-parse", candidate+"~1"), "the candidate is on the tip of the base")
	assert.Nil(t, view.Integration)
}

// The base advances with a change next to the code of the delivery: the
// candidate passes its tests, but its patch is another one, so it is
// reviewed again before the base advances to it.
func TestCandidateWithAnotherPatchIsReviewedAgain(t *testing.T) {
	e, clone, url := startInClone(t)
	inject := `{ printf '// Package demo sums numbers.\n'; cat "$CLONE/sum.go"; } > "$CLONE/sum.go.new"
mv "$CLONE/sum.go.new" "$CLONE/sum.go"
git -C "$CLONE" commit -q -am "base: document the package"`
	execution := createExecution(t, e, contracts.CreateExecutionRequest{
		RepoURL: url, BaseRef: "main", Spec: "# Plan\n\nSum.", Integrate: true,
		Tasks: []contracts.ExecutionTask{{ID: "sum", Title: "Fix Sum", Spec: "Make Sum add."}},
		Flow:  reviewedFlow(checkScript(t, clone, inject, false)),
	})
	view := waitFor(t, e, execution.ID, contracts.ExecutionTestsGreen, contracts.ExecutionWaitingHuman, contracts.ExecutionBlockedFailure, contracts.ExecutionBlockedError, contracts.ExecutionBlockedCorrectionLimit)
	require.Equal(t, contracts.ExecutionTestsGreen, view.Status, view.BlockedReason)
	require.NotNil(t, view.Integration)
	assert.Equal(t, contracts.IntegrateModeCommit, view.Integration.Mode)

	run := integrationOf(view)
	assert.Equal(t, map[string]string{"unit-tests": contracts.CheckPassed, "review": contracts.CheckPassed}, run.checks)
	assert.Equal(t, 3, run.reviews, "another patch: the candidate is reviewed again")
	candidate := view.IntegrationState.Candidate
	assert.NotEqual(t, view.IntegrationState.PatchID, view.IntegrationState.CommitPatchID)
	assert.Equal(t, candidate, gitOut(t, clone, "rev-parse", "main"), "the base advanced to the checked candidate")
	assert.Equal(t, "base: document the package", gitOut(t, clone, "log", "-1", "--format=%s", "main~1"))
	assert.Equal(t, candidate, view.GreenCommit)
	assert.Contains(t, gitOut(t, clone, "show", "main:sum.go"), "a + b")
}

// The base moves every time the candidate is checked: it is prepared again
// on the new tip, up to the limit, and then the task waits for a person
// with the base untouched.
func TestBaseMovingRepeatedlyPausesTheIntegration(t *testing.T) {
	e, clone, url := startInClone(t)
	script := checkScript(t, clone, `git -C "$CLONE" commit -q --allow-empty -m moved`, true)
	execution := createExecution(t, e, contracts.CreateExecutionRequest{
		RepoURL: url, BaseRef: "main", Spec: "# Plan\n\nSum.", Integrate: true, MaxCorrections: intp(1),
		TestCommand: []string{"sh", script}, Evaluator: contracts.EvaluatorGoTestJSON,
		Tasks: []contracts.ExecutionTask{{ID: "sum", Title: "Fix Sum", Spec: "Make Sum add."}},
	})
	view := waitFor(t, e, execution.ID, contracts.ExecutionWaitingHuman, contracts.ExecutionTestsGreen, contracts.ExecutionBlockedFailure, contracts.ExecutionBlockedError, contracts.ExecutionBlockedCorrectionLimit)
	require.Equal(t, contracts.ExecutionWaitingHuman, view.Status, view.BlockedReason)
	require.NotNil(t, view.Pause)
	assert.Equal(t, "integrate", view.Pause.StepID)
	assert.Equal(t, contracts.PauseLimit, view.Pause.Reason)
	require.NotNil(t, view.IntegrationState)
	assert.Equal(t, contracts.MaxIntegrationMoves+1, view.IntegrationState.Moves)
	assert.Equal(t, contracts.MaxIntegrationMoves+1, view.IntegrationState.Preparations)
	assert.Equal(t, "moved", gitOut(t, clone, "log", "-1", "--format=%s", "main"))
	_, err := exec.Command("git", "-C", clone, "merge-base", "--is-ancestor", view.LastCommit, "main").Output()
	assert.Error(t, err, "no candidate reached the base")
	assert.Nil(t, view.Integration)
}

// A task with a branch per idea gets its branch from the exact tip of the
// target, reports it, and is delivered on it without touching the target.
func TestStoryBranchExecutionIsDeliveredOnItsOwnBranch(t *testing.T) {
	e, clone, url := startInClone(t)
	main := gitOut(t, clone, "rev-parse", "main")
	// The name the server reserved is taken in the repository without it
	// knowing: the runner takes the next free one and reports it.
	gitOut(t, clone, "branch", "forge/the_idea", main)

	execution := createExecution(t, e, contracts.CreateExecutionRequest{
		RepoURL: url, BaseRef: "main", Spec: "Implement Sum.", Branch: "forge/the_idea",
		Lifecycle: contracts.LifecycleStoryBranchV1, StoryBranchID: "IB-1",
	})
	view := waitFor(t, e, execution.ID, contracts.ExecutionDelivered, contracts.ExecutionBlockedFailure)
	require.Equal(t, contracts.ExecutionDelivered, view.Status, view.BlockedReason)

	assert.Equal(t, "forge/the_idea_2", view.Branch)
	assert.Equal(t, main, view.StoryBaseSHA)
	assert.Nil(t, view.Integration)
	assert.Equal(t, main, gitOut(t, clone, "rev-parse", "main"), "the target did not move")
	assert.Equal(t, main, gitOut(t, clone, "rev-parse", "forge/the_idea"), "the branch that was there did not move")
	assert.Equal(t, main, gitOut(t, clone, "rev-parse", "forge/the_idea_2~1"), "the idea branch starts at the tip of the target")
	assert.Equal(t, main, gitOut(t, clone, "rev-parse", "origin/main"), "nothing is pushed")
}
