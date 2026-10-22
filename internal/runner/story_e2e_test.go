package runner_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/internal/runner"
	"dor/internal/work"
	"dor/pkg/contracts"
)

// The whole life of an idea with a branch per idea, with real repositories,
// the server circuit and a runner: its units are published as squashes on
// forge/<idea>, the idea is finalized, its integration is prepared as a
// merge --no-ff candidate, published into the target and the cleanup leaves
// no trace in the local copy. The circuit is driven directly where the
// planning would: the integration and the cleanup requests.

// storyRepo is a runner inside a clone of the demo repository (origin is a
// bare repository) with the tests of its units counted in a log.
type storyRepo struct {
	env    env
	clone  string
	url    string
	work   string // workdir of the runner
	count  string // one line per run of the test command
	script string // the test command: go test, recording its runs in count
	origin string
}

// agents are what the runner announces; a selection policy needs the CLI to
// enforce its limits (the features), none by default.
func startStoryRepo(t *testing.T, agents ...contracts.AgentInfo) storyRepo {
	t.Helper()
	root := t.TempDir()
	clone := filepath.Join(root, "clone")
	r := storyRepo{clone: clone, count: filepath.Join(root, "test-runs.log"), origin: filepath.Join(root, "origin.git")}
	fake, err := filepath.Abs("testdata/fake-claude-idea.sh")
	require.NoError(t, err)
	r.env = startWith(t, startOpts{config: func(c *runner.Config) {
		c.RepoRoot, c.ClaudeBin, r.work, c.Agents = clone, fake, c.Workdir, agents
	}})
	gitOut(t, root, "clone", "-q", "--bare", r.env.repo, r.origin)
	gitOut(t, root, "clone", "-q", r.origin, clone)
	r.url = "file://" + r.origin
	r.script = filepath.Join(root, "run-tests.sh")
	require.NoError(t, os.WriteFile(r.script, []byte("#!/bin/sh\necho run >> "+r.count+"\nexec go test -json -count=1 ./...\n"), 0o755))
	return r
}

// testCommand runs the tests of the demo module and records the run.
func (r storyRepo) testCommand() []string {
	return []string{r.script}
}

func (r storyRepo) testRuns(t *testing.T) int {
	t.Helper()
	raw, err := os.ReadFile(r.count)
	if os.IsNotExist(err) {
		return 0
	}
	require.NoError(t, err)
	return len(strings.Fields(string(raw)))
}

// startStory runs the two units of an idea to its finalization. The idea
// branch is forge/the_idea.
func (r storyRepo) startStory(t *testing.T, mutate func(*contracts.CreateExecutionRequest)) contracts.ExecutionView {
	t.Helper()
	req := contracts.CreateExecutionRequest{
		RepoURL: r.url, BaseRef: "main", Spec: "# Plan\n\nSum and Unit2.", TestCommand: r.testCommand(),
		Evaluator: contracts.EvaluatorGoTestJSON, MaxCorrections: intp(1),
		Lifecycle: contracts.LifecycleStoryBranchV1, StoryBranchID: "IB-1", StoryID: "I-1", Branch: "forge/the_idea",
		Tasks: []contracts.ExecutionTask{
			{ID: "sum", Title: "Fix Sum", Spec: "Make Sum add."},
			{ID: "unit2", Title: "Add Unit2", Spec: "Add Unit2."},
		},
	}
	if mutate != nil {
		mutate(&req)
	}
	execution := createExecution(t, r.env, req)
	view := waitFor(t, r.env, execution.ID, contracts.ExecutionTestsGreen, contracts.ExecutionDelivered, contracts.ExecutionBlockedFailure,
		contracts.ExecutionBlockedCorrectionLimit, contracts.ExecutionBlockedError, contracts.ExecutionWaitingHuman)
	require.Contains(t, []string{contracts.ExecutionTestsGreen, contracts.ExecutionDelivered}, view.Status, view.BlockedReason)
	require.NotNil(t, view.Finalization, "the idea is finalized")
	return view
}

// integrationStates waits until the integration operation of the task ends
// up in one of the statuses.
func (r storyRepo) waitIntegration(t *testing.T, id string, statuses ...string) contracts.ExecutionStoryIntegration {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	var view contracts.ExecutionView
	for time.Now().Before(deadline) {
		var err error
		view, err = r.env.executions.Get(context.Background(), id)
		require.NoError(t, err)
		if in := view.StoryIntegration; in != nil {
			for _, s := range statuses {
				if in.Status == s {
					return *in
				}
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	raw, _ := json.MarshalIndent(view.StoryIntegration, "", "  ")
	t.Fatalf("the integration did not reach %v:\n%s", statuses, raw)
	return contracts.ExecutionStoryIntegration{}
}

func (r storyRepo) prepare(t *testing.T, id, op, target string) {
	t.Helper()
	_, err := r.env.executions.PrepareIntegration(context.Background(), id, circuit.IntegrationRequest{OperationID: op, Target: target})
	require.NoError(t, err)
}

func (r storyRepo) publish(t *testing.T, id string, in contracts.ExecutionStoryIntegration) {
	t.Helper()
	_, err := r.env.executions.PublishIntegration(context.Background(), id, circuit.IntegrationPublishRequest{OperationID: in.OperationID, Candidate: in.Candidate})
	require.NoError(t, err)
}

// moveTarget commits a file on the target in the clone, as a person would
// while the idea was being developed.
func (r storyRepo) moveTarget(t *testing.T, name, body string) string {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(r.clone, name), []byte(body), 0o644))
	gitOut(t, r.clone, "add", name)
	gitOut(t, r.clone, "commit", "-q", "-m", "target: "+name)
	return gitOut(t, r.clone, "rev-parse", "HEAD")
}

// cleanupSpec is what the planning would ask to clean the idea, from what it
// recorded: the branch of the idea, the branches of its units and the
// candidates of its integrations.
func cleanupSpec(view contracts.ExecutionView, ops ...string) contracts.CleanupStorySpec {
	spec := contracts.CleanupStorySpec{OperationID: "CL-1", StoryID: "I-1", Executions: []string{view.ID},
		Branches: []contracts.CleanupBranch{{Name: view.Branch, Target: "main"}}}
	for _, u := range view.Tasks {
		if u.TaskBranch != "" {
			spec.TaskBranches = append(spec.TaskBranches, u.TaskBranch)
		}
	}
	for _, op := range ops {
		spec.Candidates = append(spec.Candidates, contracts.CleanupCandidate{OperationID: op, Ref: "refs/heads/forge/integrations/" + op,
			StoryBranch: view.Branch, Target: "main"})
	}
	return spec
}

// cleanup queues the cleanup of the idea on the runner and waits for it.
func (r storyRepo) cleanup(t *testing.T, view contracts.ExecutionView, spec contracts.CleanupStorySpec) contracts.CleanupStoryOutput {
	t.Helper()
	ctx := context.Background()
	action := contracts.RunnerAction{StoryID: spec.StoryID, StepID: contracts.KindCleanupStory,
		Workspace: &contracts.Workspace{RepoPath: view.RepoPath, RepoURL: view.RepoURL}, CleanupStory: &spec}
	payload, err := json.Marshal(action)
	require.NoError(t, err)
	id := spec.OperationID
	require.NoError(t, r.env.queue.Enqueue(ctx, work.WorkItem{ID: id, PhaseStepID: contracts.KindCleanupStory, Kind: contracts.KindCleanupStory,
		MaxAttempts: 1, OutputSchema: work.Schema{Required: []string{"outcome"}, Properties: map[string]string{"outcome": "string"}},
		AffinityRunnerID: view.OwnerRunner, Capability: work.Capabilities(contracts.CapabilityStoryBranches), Payload: payload}))
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		item, err := r.env.queue.Get(ctx, id)
		require.NoError(t, err)
		if item.Status == work.ItemDone {
			raw, err := r.env.queue.LatestOutput(ctx, id)
			require.NoError(t, err)
			var out contracts.CleanupStoryOutput
			require.NoError(t, json.Unmarshal(raw, &out))
			return out
		}
		require.NotEqual(t, work.ItemFailed, item.Status, "the cleanup failed")
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the cleanup did not finish")
	return contracts.CleanupStoryOutput{}
}

func (r storyRepo) branches(t *testing.T) []string {
	t.Helper()
	return strings.Fields(gitOut(t, r.clone, "branch", "--format=%(refname:short)"))
}

func (r storyRepo) worktrees(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, line := range strings.Split(gitOut(t, r.clone, "worktree", "list", "--porcelain"), "\n") {
		if dir, ok := strings.CutPrefix(line, "worktree "); ok && dir != gitOut(t, r.clone, "rev-parse", "--show-toplevel") {
			out = append(out, dir)
		}
	}
	return out
}

func parentsOf(t *testing.T, dir, rev string) []string {
	t.Helper()
	return strings.Fields(gitOut(t, dir, "rev-list", "--parents", "-n", "1", rev))[1:]
}

func gateEvents(view contracts.ExecutionView, reason string) (n int) {
	for _, ev := range view.Events {
		if ev.Kind == contracts.EventGate && ev.Reason == reason {
			n++
		}
	}
	return n
}

// An idea from its units to a clean local copy: two units published as
// squashes, the idea finalized without running the tests again, the
// integration prepared as a merge of two parents that reuses the evidence
// (the target did not move), published into main by compare-and-swap, and
// the cleanup after the integration leaves no worktree, no branch but main
// and no hidden ref, while git log keeps the merge and the squashes.
func TestStoryFromTasksToACleanLocalCopyEndToEnd(t *testing.T) {
	r := startStoryRepo(t)
	before := gitOut(t, r.clone, "rev-parse", "main")
	view := r.startStory(t, nil)
	assert.Equal(t, 3, r.testRuns(t), "the tests ran for the unit cycle only (two runs for the first unit): neither the squashes nor the finalization repeat them")
	tip := view.StoryTipSHA
	assert.Equal(t, tip, gitOut(t, r.clone, "rev-parse", "forge/the_idea"))
	assert.Equal(t, before, gitOut(t, r.clone, "rev-parse", "main"), "developing the idea does not touch the target")
	assert.NotEmpty(t, gitOut(t, r.clone, "for-each-ref", "refs/forge/stories/I-1/tasks/"), "the private tips of the units are kept until the idea is archived")

	r.prepare(t, view.ID, "IO-1", "main")
	in := r.waitIntegration(t, view.ID, contracts.IntegrationOpReady, contracts.IntegrationOpFailed, contracts.IntegrationOpNoChanges)
	require.Equal(t, contracts.IntegrationOpReady, in.Status, in.Reason+" "+in.Diagnostics)
	assert.Equal(t, 3, r.testRuns(t), "the target did not move: the candidate has the tree of the idea and its evidence is reused")
	assert.Equal(t, []string{before, tip}, parentsOf(t, r.clone, in.Candidate), "merge --no-ff: the target first, the idea second, even if a fast-forward was possible")
	assert.Equal(t, in.Candidate, gitOut(t, r.clone, "rev-parse", "forge/integrations/IO-1"))
	assert.Equal(t, before, gitOut(t, r.clone, "rev-parse", "main"), "preparing does not touch the target")
	assert.Equal(t, gitOut(t, r.clone, "rev-parse", tip+"^{tree}"), in.CandidateTree)
	assert.Equal(t, "Merge branch 'forge/the_idea' into main", gitOut(t, r.clone, "log", "-1", "--format=%s", in.Candidate))

	r.publish(t, view.ID, in)
	in = r.waitIntegration(t, view.ID, contracts.IntegrationOpIntegrated, contracts.IntegrationOpFailed, contracts.IntegrationOpStale)
	require.Equal(t, contracts.IntegrationOpIntegrated, in.Status, in.Reason+" "+in.Diagnostics)
	assert.Equal(t, in.Candidate, gitOut(t, r.clone, "rev-parse", "main"), "the target advances exactly to the candidate that was checked")
	assert.Equal(t, before, gitOut(t, r.clone, "rev-parse", "origin/main"), "nothing is pushed")
	assert.Equal(t, []string{"Merge branch 'forge/the_idea' into main", "Add Unit2", "Fix Sum"},
		strings.Split(gitOut(t, r.clone, "log", "--topo-order", "--format=%s", before+"..main"), "\n"))
	assert.Equal(t, 3, r.testRuns(t))

	// The idea is archived: its local copy goes away.
	view, err := r.env.executions.Get(context.Background(), view.ID)
	require.NoError(t, err)
	out := r.cleanup(t, view, cleanupSpec(view, "IO-1"))
	assert.Empty(t, out.Errors)
	assert.Equal(t, []string{"main"}, r.branches(t))
	assert.Empty(t, r.worktrees(t))
	assert.Empty(t, gitOut(t, r.clone, "for-each-ref", "refs/forge"))
	assert.Equal(t, in.Candidate, gitOut(t, r.clone, "rev-parse", "main"), "the cleanup does not touch the target")
	assert.Equal(t, []string{"Merge branch 'forge/the_idea' into main", "Add Unit2", "Fix Sum"},
		strings.Split(gitOut(t, r.clone, "log", "--topo-order", "--format=%s", before+"..main"), "\n"), "the history stays in git log")
	assert.Empty(t, gitOut(t, r.clone, "status", "--porcelain"))
	assert.NoDirExists(t, filepath.Join(r.work, "executions", view.ID, "tasks"))
}

// A target that moved while the idea was developed: the merge has a tree
// the tests never saw, so the integration gate runs them again on the
// candidate, which keeps both histories.
func TestIntegrationOnATargetThatMovedRunsTheTestsAgain(t *testing.T) {
	r := startStoryRepo(t)
	view := r.startStory(t, nil)
	require.Equal(t, 3, r.testRuns(t))
	moved := r.moveTarget(t, "notes.txt", "a note\n")

	r.prepare(t, view.ID, "IO-1", "main")
	in := r.waitIntegration(t, view.ID, contracts.IntegrationOpReady, contracts.IntegrationOpFailed)
	require.Equal(t, contracts.IntegrationOpReady, in.Status, in.Reason+" "+in.Diagnostics)
	assert.Equal(t, []string{moved, view.StoryTipSHA}, parentsOf(t, r.clone, in.Candidate))
	assert.Equal(t, 4, r.testRuns(t), "the tree of the merge is a new one: the tests run on it")

	r.publish(t, view.ID, in)
	in = r.waitIntegration(t, view.ID, contracts.IntegrationOpIntegrated, contracts.IntegrationOpFailed, contracts.IntegrationOpStale)
	require.Equal(t, contracts.IntegrationOpIntegrated, in.Status, in.Reason+" "+in.Diagnostics)
	assert.Equal(t, in.Candidate, gitOut(t, r.clone, "rev-parse", "main"))
	assert.Equal(t, "a note", gitOut(t, r.clone, "show", "main:notes.txt"))
	assert.Contains(t, gitOut(t, r.clone, "show", "main:sum.go"), "a + b")
}

// The target moves after the candidate was checked: publishing it would
// overwrite what a person did, so the candidate goes stale and the target
// stays where the person left it; the integration is prepared again on the
// new tip and then published.
func TestPublishingACandidateWhoseTargetMovedLeavesItAlone(t *testing.T) {
	r := startStoryRepo(t)
	view := r.startStory(t, nil)
	r.prepare(t, view.ID, "IO-1", "main")
	first := r.waitIntegration(t, view.ID, contracts.IntegrationOpReady, contracts.IntegrationOpFailed)
	require.Equal(t, contracts.IntegrationOpReady, first.Status, first.Reason)

	moved := r.moveTarget(t, "late.txt", "late\n")
	r.publish(t, view.ID, first)
	stale := r.waitIntegration(t, view.ID, contracts.IntegrationOpStale, contracts.IntegrationOpIntegrated, contracts.IntegrationOpFailed)
	require.Equal(t, contracts.IntegrationOpStale, stale.Status, stale.Reason)
	assert.Equal(t, moved, gitOut(t, r.clone, "rev-parse", "main"), "the target is not touched")

	r.prepare(t, view.ID, "IO-2", "main")
	second := r.waitIntegration(t, view.ID, contracts.IntegrationOpReady, contracts.IntegrationOpFailed)
	require.Equal(t, "IO-2", second.OperationID)
	require.Equal(t, contracts.IntegrationOpReady, second.Status, second.Reason+" "+second.Diagnostics)
	assert.NotEqual(t, first.Candidate, second.Candidate)
	assert.Equal(t, []string{moved, view.StoryTipSHA}, parentsOf(t, r.clone, second.Candidate))
	r.publish(t, view.ID, second)
	done := r.waitIntegration(t, view.ID, contracts.IntegrationOpIntegrated, contracts.IntegrationOpFailed, contracts.IntegrationOpStale)
	require.Equal(t, contracts.IntegrationOpIntegrated, done.Status, done.Reason)
	assert.Equal(t, second.Candidate, gitOut(t, r.clone, "rev-parse", "main"))

	// Both candidates go away with the cleanup, the stale one too.
	view, err := r.env.executions.Get(context.Background(), view.ID)
	require.NoError(t, err)
	out := r.cleanup(t, view, cleanupSpec(view, "IO-1", "IO-2"))
	assert.Empty(t, out.Errors)
	assert.Equal(t, []string{"main"}, r.branches(t))
	assert.Empty(t, gitOut(t, r.clone, "for-each-ref", "refs/forge"))
}

// Cancelling a prepared integration removes its candidate and its worktree
// and keeps the branch of the idea and what is not the operation's.
func TestCancellingTheIntegrationKeepsTheStory(t *testing.T) {
	r := startStoryRepo(t)
	view := r.startStory(t, nil)
	before := gitOut(t, r.clone, "rev-parse", "main")
	r.prepare(t, view.ID, "IO-1", "main")
	in := r.waitIntegration(t, view.ID, contracts.IntegrationOpReady, contracts.IntegrationOpFailed)
	require.Equal(t, contracts.IntegrationOpReady, in.Status, in.Reason)

	_, err := r.env.executions.CancelIntegration(context.Background(), view.ID, "IO-1")
	require.NoError(t, err)
	in = r.waitIntegration(t, view.ID, contracts.IntegrationOpCancelled)
	// The runner removes the candidate once it takes the cancellation.
	require.Eventually(t, func() bool { return len(r.branches(t)) == 2 && len(r.worktrees(t)) == 0 }, 30*time.Second, 50*time.Millisecond)
	assert.Equal(t, []string{"forge/the_idea", "main"}, r.branches(t))
	assert.Equal(t, before, gitOut(t, r.clone, "rev-parse", "main"))
	assert.Equal(t, view.StoryTipSHA, gitOut(t, r.clone, "rev-parse", "forge/the_idea"))
	assert.Equal(t, 3, r.testRuns(t))
}

// An idea archived without being integrated keeps its branch, with its
// squashes, and nothing else: no unit branch, no worktree, no hidden ref.
func TestAnStoryNotIntegratedKeepsOnlyItsBranch(t *testing.T) {
	r := startStoryRepo(t)
	view := r.startStory(t, nil)
	before := gitOut(t, r.clone, "rev-parse", "main")

	out := r.cleanup(t, view, cleanupSpec(view))
	assert.Empty(t, out.Errors)
	assert.Equal(t, []string{"forge/the_idea", "main"}, r.branches(t))
	assert.Empty(t, r.worktrees(t))
	assert.Empty(t, gitOut(t, r.clone, "for-each-ref", "refs/forge"))
	assert.Equal(t, view.StoryTipSHA, gitOut(t, r.clone, "rev-parse", "forge/the_idea"))
	assert.Equal(t, []string{"Add Unit2", "Fix Sum"}, strings.Split(gitOut(t, r.clone, "log", "--format=%s", before+"..forge/the_idea"), "\n"))
	assert.Equal(t, before, gitOut(t, r.clone, "rev-parse", "main"))
	assert.NotEmpty(t, out.Kept, "it says what it kept")

	// Repeating it finds nothing left.
	spec := cleanupSpec(view)
	spec.OperationID = "CL-2"
	again := r.cleanup(t, view, spec)
	assert.Empty(t, again.Cleaned)
	assert.Empty(t, again.Errors)
}

// The urgency switch skips the tests when the units are published and says
// so: the squashes carry no evidence, the events say "urgent_skip" and no
// check is green by it. The tests of the unit cycle, the finalization and the
// integration are not skipped.
func TestUrgentSkipOnlyAffectsThePublicationOfTheTasks(t *testing.T) {
	r := startStoryRepo(t)
	view := r.startStory(t, func(req *contracts.CreateExecutionRequest) {
		req.UrgentSkipPublishChecks, req.UrgentSkipBy = true, "ana"
	})
	assert.Equal(t, contracts.ExecutionDelivered, view.Status, "without green evidence on the squashes the idea is delivered, never green")
	assert.True(t, view.UrgentSkipPublishChecks)
	assert.Equal(t, "ana", view.UrgentSkipBy)
	for _, u := range view.Tasks {
		require.NotNil(t, u.Publication, u.ID)
		assert.Equal(t, contracts.OutcomePublished, u.Publication.Outcome)
		assert.True(t, u.Publication.UrgentSkip, "the publication of "+u.ID+" says its tests were skipped by urgency")
	}
	assert.Equal(t, 2, gateEvents(view, contracts.ReasonUrgentSkip), "one per published unit")
	for _, ev := range view.Checks {
		if ev.Scope == "publish" {
			assert.Equal(t, contracts.CheckSkipped, ev.Status, "never green: "+ev.Task)
		}
	}
	assert.Equal(t, 3, r.testRuns(t), "the unit cycle ran its tests anyway")
}

// A conflict the merge stops on goes to the conflict resolver, which edits
// and stages without committing; the runner verifies and commits the merge
// and the integration gate, which always reviews a resolution, checks it. The
// target moves to that commit when it is published.
func TestIntegrationWithAConflictIsResolvedEndToEnd(t *testing.T) {
	t.Setenv("FAKE_RESOLVE", "theirs")
	r := startStoryRepo(t)
	view := r.startStory(t, func(req *contracts.CreateExecutionRequest) {
		req.Flow, req.MaxCorrections = reviewedStoryFlow(r.testCommand()), intp(3) // one for the tests, one for the review
	})
	// The target changes the same line of sum.go the first unit fixed.
	require.NoError(t, os.WriteFile(filepath.Join(r.clone, "sum.go"), []byte("package demo\n\nfunc Sum(a, b int) int { return b + a }\n"), 0o644))
	gitOut(t, r.clone, "commit", "-q", "-am", "target: commutes Sum")
	moved := gitOut(t, r.clone, "rev-parse", "main")

	r.prepare(t, view.ID, "IO-1", "main")
	in := r.waitIntegration(t, view.ID, contracts.IntegrationOpReady, contracts.IntegrationOpFailed)
	require.Equal(t, contracts.IntegrationOpReady, in.Status, in.Reason+" "+in.Diagnostics)
	require.NotNil(t, in.Resolution)
	assert.Equal(t, contracts.RoleConflictResolver, in.Resolution.Role)
	assert.NotEmpty(t, in.Conflicts)
	assert.True(t, in.Resolution.Resolved)
	assert.Equal(t, []string{moved, view.StoryTipSHA}, parentsOf(t, r.clone, in.Candidate), "the runner commits the merge: the target, then the idea")
	assert.Contains(t, gitOut(t, r.clone, "log", "-1", "--format=%B", in.Candidate), "Forge-Conflicts-Resolved-By: "+contracts.RoleConflictResolver)
	assert.Equal(t, moved, gitOut(t, r.clone, "rev-parse", "main"), "the target does not move while it resolves")
	assert.Contains(t, gitOut(t, r.clone, "show", in.Candidate+":sum.go"), "a + b", "the resolver took the version of the idea")

	r.publish(t, view.ID, in)
	done := r.waitIntegration(t, view.ID, contracts.IntegrationOpIntegrated, contracts.IntegrationOpFailed, contracts.IntegrationOpStale)
	require.Equal(t, contracts.IntegrationOpIntegrated, done.Status, done.Reason)
	assert.Equal(t, in.Candidate, gitOut(t, r.clone, "rev-parse", "main"))
}

// reviewedStoryFlow is a v4 flow with tests and an adversarial review in the
// unit cycle, and the integration gate that repeats both.
func reviewedStoryFlow(command []string) *contracts.FlowRef {
	quoted, _ := json.Marshal(strings.Join(command, " "))
	def := `{
  "schema_version": 4,
  "policy": "development",
  "checks": {
    "unit-tests": {"type": "unit", "scope": "unit", "required": true},
    "review": {"type": "review", "scope": "unit", "required": true}
  },
  "unit": [
    {"id": "implement", "kind": "agent", "prompt": "implementer@1", "session": "unit"},
    {"id": "unit_tests", "kind": "tool", "tool": "unit-tests", "after": ["implement"], "check": "unit-tests",
     "on_fail": {"feedback_to": "implement", "max_attempts": 2}},
    {"id": "adversary", "kind": "agent", "prompt": "adversary@1", "session": "new", "after": ["unit_tests"], "check": "review",
     "output": "findings", "on_findings": {"feedback_to": "implement", "max_attempts": 1}},
    {"id": "publish_unit", "kind": "publish_unit", "after": ["adversary"]}
  ],
  "final": [{"id": "finalize_idea", "kind": "finalize_idea"}],
  "tools": {"unit-tests": {"command": ` + string(quoted) + `, "evaluator": "go-test-json"}}
}`
	return &contracts.FlowRef{FlowID: "F-1", Name: "review", Version: 1, Definition: json.RawMessage(def),
		Prompts: []contracts.PinnedPrompt{
			{Ref: "implementer@1", Sha256: "s1", Content: "FAKE_IMPL Current unit {{unit.index}}/{{unit.total}}: {{unit.title}}: {{unit.spec}}"},
			{Ref: "implementer-fix@1", Sha256: "s2", ResumeOf: "implementer@1", Content: "FAKE_RESUME round {{round}}\n{{diagnostics}}\n{{findings}}"},
			{Ref: "adversary@1", Sha256: "s3", Content: "FAKE_REVIEW unit {{unit.title}}. Handoff: {{handoff_path}}"},
		}}
}

// A target checked out with uncommitted changes is never overwritten: the
// publication is held, the candidate stays ready with the reason, the change
// of the person is untouched and publishing again after they commit or
// discard it integrates the same candidate.
func TestPublishingIntoADirtyTargetIsHeld(t *testing.T) {
	r := startStoryRepo(t)
	view := r.startStory(t, nil)
	before := gitOut(t, r.clone, "rev-parse", "main")
	r.prepare(t, view.ID, "IO-1", "main")
	in := r.waitIntegration(t, view.ID, contracts.IntegrationOpReady, contracts.IntegrationOpFailed)
	require.Equal(t, contracts.IntegrationOpReady, in.Status, in.Reason)

	dirty := filepath.Join(r.clone, "sum.go")
	require.NoError(t, os.WriteFile(dirty, []byte("package demo\n\n// my local edit\n"), 0o644))
	r.publish(t, view.ID, in)
	require.Eventually(t, func() bool {
		v, err := r.env.executions.Get(context.Background(), view.ID)
		require.NoError(t, err)
		return v.StoryIntegration.Status == contracts.IntegrationOpReady && v.StoryIntegration.Reason != ""
	}, 30*time.Second, 50*time.Millisecond)
	held, err := r.env.executions.Get(context.Background(), view.ID)
	require.NoError(t, err)
	assert.Contains(t, held.StoryIntegration.Reason, "cambios sin confirmar")
	assert.Equal(t, in.Candidate, held.StoryIntegration.Candidate, "the candidate is kept")
	assert.Equal(t, before, gitOut(t, r.clone, "rev-parse", "main"), "the target did not move")
	raw, err := os.ReadFile(dirty)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "my local edit", "the local change is untouched")

	gitOut(t, r.clone, "checkout", "--", "sum.go")
	r.publish(t, view.ID, *held.StoryIntegration)
	done := r.waitIntegration(t, view.ID, contracts.IntegrationOpIntegrated, contracts.IntegrationOpFailed, contracts.IntegrationOpStale)
	require.Equal(t, contracts.IntegrationOpIntegrated, done.Status, done.Reason)
	assert.Equal(t, in.Candidate, gitOut(t, r.clone, "rev-parse", "main"))
}

// A correction unit, with real repositories and a runner: the target (which
// moved) is merged into the branch of the idea mechanically, the unit starts
// on the merge, is published as a squash on top of it, the final stage runs
// again on the new tip and the idea is integrated from there, the target
// holding both histories and the unit's change.
func TestCorrectionTaskEndToEnd(t *testing.T) {
	r := startStoryRepo(t)
	view := r.startStory(t, nil)
	oldTip := view.StoryTipSHA
	moved := r.moveTarget(t, "notes.txt", "a note\n")

	_, err := r.env.executions.AppendCorrectionTask(context.Background(), view.ID, circuit.CorrectionRequest{SyncOperation: "SY-1", Integration: "IO-1",
		Target: "main", Task: contracts.ExecutionTask{ID: "fix-1", Title: "Fix the merge", Spec: "Make the merge work."}})
	require.NoError(t, err)

	deadline := time.Now().Add(120 * time.Second)
	var got contracts.ExecutionView
	for time.Now().Before(deadline) {
		got, err = r.env.executions.Get(context.Background(), view.ID)
		require.NoError(t, err)
		if s := got.Sync; s != nil && s.Status != contracts.SyncRunning && !s.Reopened {
			t.Fatalf("the sync ended %s: %s", s.Status, s.Reason)
		}
		if got.Sync != nil && got.Sync.Reopened && len(got.Tasks) == 3 && got.Tasks[2].Status == contracts.TaskDone &&
			got.Finalization != nil && got.Finalization.Phase == contracts.FinalizationDone &&
			(got.Status == contracts.ExecutionTestsGreen || got.Status == contracts.ExecutionDelivered) {
			break
		}
		if got.Status == contracts.ExecutionBlockedFailure || got.Status == contracts.ExecutionBlockedCorrectionLimit || got.Status == contracts.ExecutionBlockedError {
			t.Fatalf("the task blocked: %s", got.BlockedReason)
		}
		time.Sleep(100 * time.Millisecond)
	}
	require.NotNil(t, got.Sync)
	require.True(t, got.Sync.Reopened, "the task did not finish again: %s %s", got.Status, got.BlockedReason)
	require.Equal(t, contracts.TaskDone, got.Tasks[2].Status, got.BlockedReason)

	syncTip := got.Sync.Tip
	assert.Equal(t, []string{oldTip, moved}, parentsOf(t, r.clone, syncTip), "the idea first, the target second")
	assert.Equal(t, moved, gitOut(t, r.clone, "rev-parse", "main"), "the target did not move")
	assert.NotEqual(t, oldTip, got.StoryTipSHA)
	assert.Equal(t, []string{syncTip}, parentsOf(t, r.clone, got.StoryTipSHA), "the unit is one squash on top of the merge")
	assert.Equal(t, got.StoryTipSHA, gitOut(t, r.clone, "rev-parse", "forge/the_idea"))
	assert.Equal(t, "a note", gitOut(t, r.clone, "show", "forge/the_idea:notes.txt"))
	assert.Contains(t, gitOut(t, r.clone, "ls-tree", "--name-only", "forge/the_idea"), "unit3.go")
	assert.NotContains(t, strings.Join(r.worktrees(t), "\n"), "agent_", "no unit worktree is left")
	assert.NotContains(t, strings.Join(r.branches(t), "\n"), "agent_", "no unit branch is left")

	// The idea integrates from the corrected tip: a merge whose tree is the idea's.
	r.prepare(t, view.ID, "IO-1", "main")
	in := r.waitIntegration(t, view.ID, contracts.IntegrationOpReady, contracts.IntegrationOpFailed)
	require.Equal(t, contracts.IntegrationOpReady, in.Status, in.Reason+" "+in.Diagnostics)
	assert.Equal(t, []string{moved, got.StoryTipSHA}, parentsOf(t, r.clone, in.Candidate))
	r.publish(t, view.ID, in)
	in = r.waitIntegration(t, view.ID, contracts.IntegrationOpIntegrated, contracts.IntegrationOpFailed, contracts.IntegrationOpStale)
	require.Equal(t, contracts.IntegrationOpIntegrated, in.Status, in.Reason+" "+in.Diagnostics)
	assert.Equal(t, in.Candidate, gitOut(t, r.clone, "rev-parse", "main"))
	assert.Contains(t, gitOut(t, r.clone, "ls-tree", "--name-only", "main"), "unit3.go")
	assert.Equal(t, "a note", gitOut(t, r.clone, "show", "main:notes.txt"))
}

// F3.pause / F3.accept: the flow has no review to check a resolution, so each
// resolution waits for a person. A person asks again: a second real attempt
// commits another resolution and the candidate branch moves to it. They then
// accept attempt 1, not the latest: the real gate runs its tests on that
// commit with the branch elsewhere, the publication moves the branch to it
// (repoint_candidate_ref) and the target ends up exactly at that commit.
func TestAcceptingAnEarlierAttemptRunsTheGateAndPublishesItEndToEnd(t *testing.T) {
	t.Setenv("FAKE_RESOLVE", "theirs")
	t.Setenv("FAKE_EXPLAIN", "sum.go") // the second attempt starts from the staged resolution: nothing is unmerged to explain
	r := startStoryRepo(t)
	view := r.startStory(t, nil)
	require.NoError(t, os.WriteFile(filepath.Join(r.clone, "sum.go"), []byte("package demo\n\nfunc Sum(a, b int) int { return b + a }\n"), 0o644))
	gitOut(t, r.clone, "commit", "-q", "-am", "target: commutes Sum")

	// pausedWith waits for the resolution to wait for a person after n attempts.
	pausedWith := func(n int) contracts.ExecutionStoryIntegration {
		t.Helper()
		var in contracts.ExecutionStoryIntegration
		ok := assert.Eventually(t, func() bool {
			v, err := r.env.executions.Get(context.Background(), view.ID)
			if err != nil || v.StoryIntegration == nil {
				return false
			}
			in = *v.StoryIntegration
			return in.Status == contracts.IntegrationOpFailed || (in.Resolution != nil && in.Resolution.Pause != nil && len(in.Resolution.Attempts) == n)
		}, 20*time.Second, 50*time.Millisecond)
		if !ok {
			raw, _ := json.MarshalIndent(in, "", " ")
			t.Log(string(raw))
			t.FailNow()
		}
		require.Equal(t, contracts.IntegrationOpResolving, in.Status, in.Reason+" "+in.Diagnostics)
		require.Equal(t, contracts.ResolutionPauseNoReview, in.Resolution.Pause.Reason)
		return in
	}
	r.prepare(t, view.ID, "IO-1", "main")
	one := pausedWith(1)
	first := one.Resolution.Attempts[0].Candidate
	require.NotEmpty(t, first)

	time.Sleep(1100 * time.Millisecond) // the second merge commit gets another timestamp, so another sha
	_, err := r.env.executions.RespondIntegration(context.Background(), view.ID, "IO-1", contracts.IntegrationResponse{Decision: contracts.ResolutionRetry, By: "ana"})
	require.NoError(t, err)
	two := pausedWith(2)
	second := two.Resolution.Attempts[1].Candidate
	require.NotEmpty(t, second)
	require.NotEqual(t, first, second, "two attempts, two resolutions")
	const ref = "refs/heads/forge/integrations/IO-1"
	require.Equal(t, second, gitOut(t, r.clone, "rev-parse", ref), "the branch holds the latest attempt")

	runs := r.testRuns(t)
	_, err = r.env.executions.RespondIntegration(context.Background(), view.ID, "IO-1",
		contracts.IntegrationResponse{Decision: contracts.ResolutionAcceptAttempt, Attempt: 1, By: "ana"})
	require.NoError(t, err)
	in := r.waitIntegration(t, view.ID, contracts.IntegrationOpReady, contracts.IntegrationOpFailed)
	require.Equal(t, contracts.IntegrationOpReady, in.Status, in.Reason+" "+in.Diagnostics)
	assert.Equal(t, first, in.Candidate)
	assert.Equal(t, 1, in.Resolution.AcceptedAttempt)
	after, err := r.env.executions.Get(context.Background(), view.ID)
	require.NoError(t, err)
	gated := 0
	for _, e := range after.Checks {
		if e.Scope == "integration" && e.Commit == first {
			assert.Equal(t, contracts.CheckPassed, e.Status, e.CheckID)
			gated++
		}
	}
	assert.NotZero(t, gated, "the integration gate has evidence on the accepted commit")
	// The resolution has the tree of the idea, whose tests already passed: the gate reuses
	// that evidence (tree_identical) and does not run them again.
	assert.Equal(t, runs, r.testRuns(t), "the tests of the idea tree were reused, not run again")
	assert.Equal(t, second, gitOut(t, r.clone, "rev-parse", ref), "the branch is still apart until the publication")

	r.publish(t, view.ID, in)
	done := r.waitIntegration(t, view.ID, contracts.IntegrationOpIntegrated, contracts.IntegrationOpFailed, contracts.IntegrationOpStale)
	require.Equal(t, contracts.IntegrationOpIntegrated, done.Status, done.Reason)
	assert.Equal(t, first, gitOut(t, r.clone, "rev-parse", "main"), "the target is exactly at the accepted attempt")
	assert.NotEqual(t, second, gitOut(t, r.clone, "rev-parse", "main"))
}

// F2.Q: the merge is clean but the tree it makes fails the tests of the
// integration gate (the target gained a test the idea breaks). The operation
// fails keeping its candidate, the target does not move, and a person who
// integrates it anyway gives a reason: the override makes it ready, the checks
// stay failed in the evidence and publishing it moves the target to the very
// candidate that was checked.
func TestACleanMergeWithTheGateRedIsIntegratedWithAnOverrideEndToEnd(t *testing.T) {
	r := startStoryRepo(t)
	view := r.startStory(t, nil)
	moved := r.moveTarget(t, "late_test.go", "package demo\n\nimport \"testing\"\n\nfunc TestLate(t *testing.T) { t.Fatal(\"the target demands more\") }\n")

	r.prepare(t, view.ID, "IO-1", "main")
	failed := r.waitIntegration(t, view.ID, contracts.IntegrationOpFailed, contracts.IntegrationOpReady)
	require.Equal(t, contracts.IntegrationOpFailed, failed.Status, "the gate is red: "+failed.Reason)
	require.NotEmpty(t, failed.Candidate, "the candidate is kept")
	assert.Equal(t, []string{moved, view.StoryTipSHA}, parentsOf(t, r.clone, failed.Candidate), "a clean merge: the target, then the idea")
	assert.Nil(t, failed.Resolution, "there was nothing to resolve")
	assert.Equal(t, moved, gitOut(t, r.clone, "rev-parse", "main"), "a red gate does not move the target")

	_, err := r.env.executions.OverrideIntegration(context.Background(), view.ID, circuit.IntegrationOverrideRequest{
		OperationID: "IO-1", Candidate: failed.Candidate, By: "ana", Reason: "TestLate is the target's own work in progress"})
	require.NoError(t, err)
	ready := r.waitIntegration(t, view.ID, contracts.IntegrationOpReady)
	require.NotNil(t, ready.Override)
	assert.Equal(t, "ana", ready.Override.By)
	assert.NotEmpty(t, ready.Override.Checks, "what had failed stays recorded")
	assert.Equal(t, failed.Candidate, ready.Candidate)

	r.publish(t, view.ID, ready)
	done := r.waitIntegration(t, view.ID, contracts.IntegrationOpIntegrated, contracts.IntegrationOpFailed, contracts.IntegrationOpStale)
	require.Equal(t, contracts.IntegrationOpIntegrated, done.Status, done.Reason+" "+done.Diagnostics)
	require.NotNil(t, done.Override, "the integration says it was an override")
	assert.Equal(t, failed.Candidate, gitOut(t, r.clone, "rev-parse", "main"))
}

// F3.pause (budget_exhausted) / F3.accept / F3.R11: the target multiplies where
// the idea adds and the resolver, which always takes the version of the
// target, never makes the tests pass. The attempts run out and the resolution
// waits for a person, who accepts the latest attempt although the gate will
// not like it: the real gate fails on that commit but, as a person chose it,
// the operation is not sent back to the resolver, it fails keeping the
// candidate. They integrate it with a reason through the override of the
// circuit (the harness does not go through planning, which is the one that
// asks to acknowledge the failing tests: see
// TestOverrideOfACandidateWithFailingTestsNeedsAnAcknowledgement) and the target
// ends up exactly at that commit, with the evidence still failed.
func TestAcceptingARedResolutionIsIntegratedWithAnOverrideEndToEnd(t *testing.T) {
	t.Setenv("FAKE_RESOLVE", "ours")
	t.Setenv("FAKE_EXPLAIN", "sum.go") // the later attempts start from the staged resolution: nothing is unmerged to explain
	r := startStoryRepo(t)
	view := r.startStory(t, func(req *contracts.CreateExecutionRequest) {
		req.Flow, req.MaxCorrections = reviewedStoryFlow(r.testCommand()), intp(3)
	})
	require.NoError(t, os.WriteFile(filepath.Join(r.clone, "sum.go"), []byte("package demo\n\nfunc Sum(a, b int) int { return a * b }\n"), 0o644))
	gitOut(t, r.clone, "commit", "-q", "-am", "target: multiplies")
	moved := gitOut(t, r.clone, "rev-parse", "main")

	r.prepare(t, view.ID, "IO-1", "main")
	var paused contracts.ExecutionStoryIntegration
	require.Eventually(t, func() bool {
		v, err := r.env.executions.Get(context.Background(), view.ID)
		require.NoError(t, err)
		if v.StoryIntegration == nil || v.StoryIntegration.Resolution == nil || v.StoryIntegration.Resolution.Pause == nil {
			return false
		}
		paused = *v.StoryIntegration
		return true
	}, 60*time.Second, 50*time.Millisecond)
	assert.Equal(t, contracts.ResolutionPauseBudget, paused.Resolution.Pause.Reason)
	assert.Len(t, paused.Resolution.Attempts, 3, "the resolver used its attempts")
	assert.Equal(t, contracts.OutcomeResolutionRejected, paused.Resolution.Attempts[0].Outcome)
	assert.Contains(t, paused.Resolution.Attempts[0].Reason, "unit-tests failed", "the tests of the gate rejected it")
	assert.Equal(t, moved, gitOut(t, r.clone, "rev-parse", "main"), "the target does not move while it resolves")

	_, err := r.env.executions.RespondIntegration(context.Background(), view.ID, "IO-1",
		contracts.IntegrationResponse{Decision: contracts.ResolutionAcceptAttempt, Attempt: 1, By: "ana"})
	require.NoError(t, err)
	failed := r.waitIntegration(t, view.ID, contracts.IntegrationOpFailed, contracts.IntegrationOpReady)
	require.Equal(t, contracts.IntegrationOpFailed, failed.Status, "the red gate fails the accepted resolution: "+failed.Reason)
	assert.Equal(t, paused.Resolution.Attempts[0].Candidate, failed.Candidate, "it keeps the commit the person accepted")
	assert.Equal(t, 1, failed.Resolution.AcceptedAttempt)
	assert.Equal(t, []string{moved, view.StoryTipSHA}, parentsOf(t, r.clone, failed.Candidate))
	assert.Equal(t, moved, gitOut(t, r.clone, "rev-parse", "main"))

	_, err = r.env.executions.OverrideIntegration(context.Background(), view.ID, circuit.IntegrationOverrideRequest{
		OperationID: "IO-1", Candidate: failed.Candidate, By: "ana", Reason: "I fix the tests after the merge"})
	require.NoError(t, err)
	ready := r.waitIntegration(t, view.ID, contracts.IntegrationOpReady)
	require.NotNil(t, ready.Override)
	assert.Contains(t, ready.Override.Checks, "unit-tests")

	r.publish(t, view.ID, ready)
	done := r.waitIntegration(t, view.ID, contracts.IntegrationOpIntegrated, contracts.IntegrationOpFailed, contracts.IntegrationOpStale)
	require.Equal(t, contracts.IntegrationOpIntegrated, done.Status, done.Reason+" "+done.Diagnostics)
	assert.Equal(t, failed.Candidate, gitOut(t, r.clone, "rev-parse", "main"))
	assert.Contains(t, gitOut(t, r.clone, "show", "main:sum.go"), "a * b", "what the person accepted")
}

// F3.manual: the resolver cannot be reviewed (the flow has no review), the
// person merges the idea into the target in a copy of their own, pushes the
// resolution and says its sha and branch. A first push that still has the
// conflict markers is rejected by the runner with the reason and the
// resolution waits again; a second one, a merge of the same two parents, is
// adopted: the candidate branch moves to it, the real gate checks it, it is
// published and the target ends up exactly at the person's commit.
func TestAManualResolutionIsAdoptedAndIntegratedEndToEnd(t *testing.T) {
	t.Setenv("FAKE_RESOLVE", "theirs")
	r := startStoryRepo(t)
	view := r.startStory(t, nil)
	require.NoError(t, os.WriteFile(filepath.Join(r.clone, "sum.go"), []byte("package demo\n\nfunc Sum(a, b int) int { return b + a }\n"), 0o644))
	gitOut(t, r.clone, "commit", "-q", "-am", "target: commutes Sum")
	moved := gitOut(t, r.clone, "rev-parse", "main")

	r.prepare(t, view.ID, "IO-1", "main")
	var paused contracts.ExecutionStoryIntegration
	require.Eventually(t, func() bool {
		v, err := r.env.executions.Get(context.Background(), view.ID)
		require.NoError(t, err)
		if v.StoryIntegration == nil || v.StoryIntegration.Resolution == nil || v.StoryIntegration.Resolution.Pause == nil {
			return false
		}
		paused = *v.StoryIntegration
		return true
	}, 30*time.Second, 50*time.Millisecond)
	require.Equal(t, contracts.ResolutionPauseNoReview, paused.Resolution.Pause.Reason)

	// The person resolves it in their own copy, as the panel tells them to.
	dir := filepath.Join(t.TempDir(), "ana")
	gitOut(t, filepath.Dir(dir), "clone", "-q", r.clone, dir)
	gitOut(t, dir, "checkout", "-q", "-b", "ana/merge", paused.TargetTip)
	_, _ = exec.Command("git", "-C", dir, "merge", "--no-ff", "--no-commit", paused.StoryTip).CombinedOutput()
	push := func(content string, amend bool) string {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "sum.go"), []byte(content), 0o644))
		gitOut(t, dir, "add", "-A")
		if amend {
			gitOut(t, dir, "commit", "-q", "--amend", "-m", "resolved by hand")
		} else {
			gitOut(t, dir, "commit", "-q", "-m", "resolved by hand")
		}
		gitOut(t, dir, "push", "-q", "-f", r.origin, "ana/merge")
		return gitOut(t, dir, "rev-parse", "HEAD")
	}
	adopt := func(commit string) {
		t.Helper()
		_, err := r.env.executions.RespondIntegration(context.Background(), view.ID, "IO-1",
			contracts.IntegrationResponse{Decision: contracts.ResolutionAdoptManual, Commit: commit, Branch: "ana/merge", By: "ana"})
		require.NoError(t, err)
	}

	marked := push("package demo\n\n<<<<<<< HEAD\nfunc Sum(a, b int) int { return b + a }\n=======\nfunc Sum(a, b int) int { return a + b }\n>>>>>>> forge/the_idea\n", false)
	adopt(marked)
	require.Eventually(t, func() bool {
		v, err := r.env.executions.Get(context.Background(), view.ID)
		require.NoError(t, err)
		in := v.StoryIntegration
		return in != nil && in.Resolution != nil && in.Resolution.Pause != nil && in.Resolution.Adopting == nil &&
			strings.Contains(in.Resolution.Pause.Message, "marcadores")
	}, 30*time.Second, 50*time.Millisecond, "the markers are rejected and the resolution waits for the person again")
	assert.Equal(t, paused.Candidate, gitOut(t, r.clone, "rev-parse", "forge/integrations/IO-1"), "the candidate branch did not move to the rejected commit")
	assert.Equal(t, moved, gitOut(t, r.clone, "rev-parse", "main"))

	good := push("package demo\n\nfunc Sum(a, b int) int { return a + b }\n", true)
	require.NotEqual(t, marked, good)
	adopt(good)
	in := r.waitIntegration(t, view.ID, contracts.IntegrationOpReady, contracts.IntegrationOpFailed)
	require.Equal(t, contracts.IntegrationOpReady, in.Status, in.Reason+" "+in.Diagnostics)
	assert.Equal(t, good, in.Candidate)
	assert.Equal(t, []string{moved, view.StoryTipSHA}, parentsOf(t, r.clone, in.Candidate))
	assert.Equal(t, good, gitOut(t, r.clone, "rev-parse", "forge/integrations/IO-1"))
	last := in.Resolution.Attempts[len(in.Resolution.Attempts)-1]
	assert.True(t, last.Manual, "the attempt says that a person resolved it")
	assert.Equal(t, last.N, in.Resolution.AcceptedAttempt)
	after, err := r.env.executions.Get(context.Background(), view.ID)
	require.NoError(t, err)
	adopted := 0
	for _, ev := range after.Events {
		if ev.Reason == contracts.ReasonManualResolutionAdopted {
			adopted++
		}
	}
	assert.Equal(t, 1, adopted, "the adoption is in the events, once (the rejected commit is not)")
	gated := 0
	for _, e := range after.Checks {
		if e.Scope == "integration" && e.Commit == good {
			assert.Equal(t, contracts.CheckPassed, e.Status, e.CheckID)
			gated++
		}
	}
	assert.NotZero(t, gated, "the integration gate has evidence on the commit of the person")

	r.publish(t, view.ID, in)
	done := r.waitIntegration(t, view.ID, contracts.IntegrationOpIntegrated, contracts.IntegrationOpFailed, contracts.IntegrationOpStale)
	require.Equal(t, contracts.IntegrationOpIntegrated, done.Status, done.Reason)
	assert.Equal(t, good, gitOut(t, r.clone, "rev-parse", "main"), "the target is exactly at the commit of the person")
}

// F4.stale, the complete cycle with a conflict: the candidate is a resolution
// the resolver made and the gate approved, the target moves before it is
// published, so the publication leaves everything alone and the operation is
// stale. Preparing again merges the idea into the new tip, the conflict is
// resolved again by the resolver (a resolution is not reused across targets),
// the gate checks that candidate and its publication integrates it.
func TestAStaleResolvedCandidateIsPreparedAgainAndIntegratedEndToEnd(t *testing.T) {
	t.Setenv("FAKE_RESOLVE", "theirs")
	r := startStoryRepo(t)
	view := r.startStory(t, func(req *contracts.CreateExecutionRequest) {
		req.Flow, req.MaxCorrections = reviewedStoryFlow(r.testCommand()), intp(3)
	})
	require.NoError(t, os.WriteFile(filepath.Join(r.clone, "sum.go"), []byte("package demo\n\nfunc Sum(a, b int) int { return b + a }\n"), 0o644))
	gitOut(t, r.clone, "commit", "-q", "-am", "target: commutes Sum")

	r.prepare(t, view.ID, "IO-1", "main")
	first := r.waitIntegration(t, view.ID, contracts.IntegrationOpReady, contracts.IntegrationOpFailed)
	require.Equal(t, contracts.IntegrationOpReady, first.Status, first.Reason+" "+first.Diagnostics)
	require.NotNil(t, first.Resolution)

	moved := r.moveTarget(t, "late.txt", "late\n")
	r.publish(t, view.ID, first)
	stale := r.waitIntegration(t, view.ID, contracts.IntegrationOpStale, contracts.IntegrationOpIntegrated, contracts.IntegrationOpFailed)
	require.Equal(t, contracts.IntegrationOpStale, stale.Status, stale.Reason)
	assert.Equal(t, moved, gitOut(t, r.clone, "rev-parse", "main"), "the target stays where the person left it")

	r.prepare(t, view.ID, "IO-2", "main")
	second := r.waitIntegration(t, view.ID, contracts.IntegrationOpReady, contracts.IntegrationOpFailed)
	require.Equal(t, "IO-2", second.OperationID)
	require.Equal(t, contracts.IntegrationOpReady, second.Status, second.Reason+" "+second.Diagnostics)
	require.NotNil(t, second.Resolution, "the new merge conflicts again and is resolved again")
	assert.NotEqual(t, first.Candidate, second.Candidate)
	assert.Equal(t, []string{moved, view.StoryTipSHA}, parentsOf(t, r.clone, second.Candidate), "merged into the new tip")
	assert.Equal(t, "late", gitOut(t, r.clone, "show", second.Candidate+":late.txt"))

	r.publish(t, view.ID, second)
	done := r.waitIntegration(t, view.ID, contracts.IntegrationOpIntegrated, contracts.IntegrationOpFailed, contracts.IntegrationOpStale)
	require.Equal(t, contracts.IntegrationOpIntegrated, done.Status, done.Reason+" "+done.Diagnostics)
	assert.Equal(t, second.Candidate, gitOut(t, r.clone, "rev-parse", "main"))
}

// P2.retry: an untracked file of the person is where the candidate adds one.
// Git would refuse to overwrite it, and the publication does not even try: the
// candidate stays ready with a reason that names the file, the target does not
// move and the file is untouched. An untracked file elsewhere does not matter.
// After the person removes it, publishing again integrates the same candidate.
func TestPublishingOverAnUntrackedFileIsBlockedUntilItIsCleanedEndToEnd(t *testing.T) {
	r := startStoryRepo(t)
	view := r.startStory(t, nil)
	before := gitOut(t, r.clone, "rev-parse", "main")
	r.prepare(t, view.ID, "IO-1", "main")
	in := r.waitIntegration(t, view.ID, contracts.IntegrationOpReady, contracts.IntegrationOpFailed)
	require.Equal(t, contracts.IntegrationOpReady, in.Status, in.Reason)

	mine := filepath.Join(r.clone, "unit2.go")
	require.NoError(t, os.WriteFile(mine, []byte("// my draft\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(r.clone, "scratch.txt"), []byte("not in the way\n"), 0o644))
	r.publish(t, view.ID, in)
	require.Eventually(t, func() bool {
		v, err := r.env.executions.Get(context.Background(), view.ID)
		require.NoError(t, err)
		return v.StoryIntegration.Status == contracts.IntegrationOpReady && v.StoryIntegration.Reason != ""
	}, 30*time.Second, 50*time.Millisecond)
	held, err := r.env.executions.Get(context.Background(), view.ID)
	require.NoError(t, err)
	assert.Contains(t, held.StoryIntegration.Reason, "unit2.go", "the reason names the file in the way")
	assert.NotContains(t, held.StoryIntegration.Reason, "scratch.txt", "the one that does not collide is not mentioned")
	assert.Equal(t, in.Candidate, held.StoryIntegration.Candidate, "the candidate is kept")
	assert.Equal(t, before, gitOut(t, r.clone, "rev-parse", "main"), "the target did not move")
	raw, err := os.ReadFile(mine)
	require.NoError(t, err)
	assert.Equal(t, "// my draft\n", string(raw), "the file of the person is untouched")

	require.NoError(t, os.Remove(mine))
	r.publish(t, view.ID, *held.StoryIntegration)
	done := r.waitIntegration(t, view.ID, contracts.IntegrationOpIntegrated, contracts.IntegrationOpFailed, contracts.IntegrationOpStale)
	require.Equal(t, contracts.IntegrationOpIntegrated, done.Status, done.Reason)
	assert.Equal(t, in.Candidate, gitOut(t, r.clone, "rev-parse", "main"))
	assert.FileExists(t, filepath.Join(r.clone, "scratch.txt"), "what did not collide stays")
}

// P1.cut (the runner and circuit half of P1.nopolicy): a correction unit pinned
// with a legacy snapshot (a cap of $1, enforced) reaches the runner with the
// cost cap of the CLI and, when its first run spends more than the cap while
// its tests are still red, no second run is launched: the task pauses for
// budget on fix-1 and a person decides whether to extend it. The snapshot is a
// copy by hand of the shape planning builds without a policy
// (correctionSelection is not exported): that shape is checked by the planning
// test TestCorrectionWithoutAPolicyIsLegacyWithAnEnforcedBudget, not by this
// one, so if correctionSelection changes this copy must change with it.
func TestACorrectionThatSpendsItsBudgetIsCutEndToEnd(t *testing.T) {
	r := startStoryRepo(t, contracts.AgentInfo{CLI: "claude", Models: []string{"claude-sonnet-5-5"},
		Features: []string{contracts.CapabilityBudgetCap, contracts.CapabilityDisallowTools, contracts.CapabilityEffort}})
	view := r.startStory(t, nil)
	r.moveTarget(t, "notes.txt", "a note\n")

	// From now on the tests are red wherever unit3.go (what the correction adds) exists, and each run costs $1.2.
	red := "package demo\n\nimport \"testing\"\n\nfunc TestRed(t *testing.T) { t.Fatal(\"red\") }\n"
	require.NoError(t, os.WriteFile(r.script, []byte("#!/bin/sh\necho run >> "+r.count+"\n[ -e unit3.go ] && printf '"+strings.ReplaceAll(red, "\n", "\\n")+"' > red_test.go\n"+
		"go test -json -count=1 ./...\nrc=$?\nrm -f red_test.go\nexit $rc\n"), 0o755))
	argsLog := filepath.Join(t.TempDir(), "args.log")
	t.Setenv("FAKE_CLAUDE_ARGS_LOG", argsLog)
	t.Setenv("FAKE_CLAUDE_COST", "1.2")

	sel := &contracts.SelectionSnapshot{
		TaskSelection: contracts.TaskSelection{Model: "claude-sonnet-5-5", Effort: "medium", Budget: contracts.TaskBudget{MaxCostUSD: 1, MaxMinutes: 60}, Status: contracts.SelectionLegacy},
		BudgetEnforce: true, Legacy: true,
	}
	_, err := r.env.executions.AppendCorrectionTask(context.Background(), view.ID, circuit.CorrectionRequest{SyncOperation: "SY-1", Integration: "IO-1",
		Target: "main", Task: contracts.ExecutionTask{ID: "fix-1", Title: "Fix the merge", Spec: "Make the merge work.", Model: sel.Model, Effort: sel.Effort, Selection: sel}})
	require.NoError(t, err)

	// The task was green before the correction: wait for its pause, not for a status.
	var paused contracts.ExecutionView
	require.Eventually(t, func() bool {
		var err error
		paused, err = r.env.executions.Get(context.Background(), view.ID)
		require.NoError(t, err)
		return paused.Pause != nil || paused.Status == contracts.ExecutionBlockedFailure || paused.Status == contracts.ExecutionBlockedError
	}, 60*time.Second, 50*time.Millisecond)
	require.Equal(t, contracts.ExecutionWaitingHuman, paused.Status, paused.BlockedReason)
	require.NotNil(t, paused.Pause)
	assert.Equal(t, contracts.PauseLimit, paused.Pause.Reason)
	require.NotNil(t, paused.Pause.Budget, "the pause is for budget")
	assert.Equal(t, contracts.BudgetCost, paused.Pause.Budget.Dimension)
	assert.Equal(t, "fix-1", paused.Pause.Task)
	require.Len(t, paused.Tasks, 3)
	require.NotNil(t, paused.Tasks[2].Budget)
	assert.True(t, paused.Tasks[2].Budget.Enforced, "a legacy correction is enforced")
	assert.True(t, paused.Tasks[2].Budget.Exhausted)
	assert.InDelta(t, 1.0, paused.Tasks[2].Budget.LimitUSD, 1e-9)

	raw, err := os.ReadFile(argsLog)
	require.NoError(t, err)
	var fix []string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if strings.Contains(line, "--max-budget-usd") {
			fix = append(fix, line)
		}
	}
	require.Len(t, fix, 1, "the only run with a cap is the first of the correction; the one that would follow was not launched:\n%s", raw)
	assert.Contains(t, fix[0], "--max-budget-usd 1")
	assert.Contains(t, fix[0], "--model claude-sonnet-5-5")
}
