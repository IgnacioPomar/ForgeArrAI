package runner_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/runner"
	"dor/pkg/contracts"
)

// A task with a branch per idea and two units: each unit works on a branch
// agent_<timestamp> of its own, in a worktree of its own, created from the
// published tip of the idea, and keeps its commits, corrections included,
// until it is published: then it becomes one commit on the branch of the
// idea, titled with the unit, its tests are not run again on the squash
// (same tree), and its branch and worktree disappear, its tip kept under a
// hidden ref. The second unit starts where the first was published; neither
// the target moves nor anything is pushed.
func TestTasksOfAnStoryEndToEnd(t *testing.T) {
	argsLog := filepath.Join(t.TempDir(), "args.log")
	promptLog := filepath.Join(t.TempDir(), "prompts.log")
	t.Setenv("FAKE_CLAUDE_ARGS_LOG", argsLog)
	t.Setenv("FAKE_CLAUDE_PROMPT_LOG", promptLog)
	root := t.TempDir()
	clone := filepath.Join(root, "clone")
	var workdir string
	e := startWith(t, startOpts{config: func(c *runner.Config) { c.RepoRoot, workdir = clone, c.Workdir }})
	origin := filepath.Join(root, "origin.git")
	gitOut(t, root, "clone", "-q", "--bare", e.repo, origin)
	gitOut(t, root, "clone", "-q", origin, clone)
	before := gitOut(t, clone, "rev-parse", "main")

	execution := createExecution(t, e, contracts.CreateExecutionRequest{
		RepoURL: "file://" + origin, BaseRef: "main", Spec: "# Plan\n\nSum and Unit2.", TestCommand: goTest(),
		Evaluator: contracts.EvaluatorGoTestJSON, MaxCorrections: intp(1),
		Lifecycle: contracts.LifecycleStoryBranchV1, StoryBranchID: "IB-1", Branch: "forge/the_idea",
		Tasks: []contracts.ExecutionTask{
			{ID: "sum", Title: "Fix Sum", Spec: "Make Sum add."},
			{ID: "unit2", Title: "Add Unit2", Spec: "Add Unit2."},
		},
	})
	view := waitFor(t, e, execution.ID, contracts.ExecutionTestsGreen, contracts.ExecutionDelivered, contracts.ExecutionBlockedFailure, contracts.ExecutionBlockedCorrectionLimit, contracts.ExecutionBlockedError, contracts.ExecutionWaitingHuman)
	require.Equal(t, contracts.ExecutionTestsGreen, view.Status, view.BlockedReason)
	assert.Nil(t, view.Integration)
	assert.Equal(t, "forge/the_idea", view.Branch)
	assert.Equal(t, before, view.StoryBaseSHA)

	require.Len(t, view.Tasks, 2)
	agent := regexp.MustCompile(`^agent_\d{8}T\d{6}(_\d+)?$`)
	first, second := view.Tasks[0], view.Tasks[1]
	assert.Equal(t, 1, first.Round, "the first unit was corrected once")
	assert.Equal(t, 0, second.Round, "the second starts where Sum was already fixed")
	assert.Equal(t, before, first.BaseCommit)
	assert.Equal(t, first.SquashCommit, second.BaseCommit, "the next unit starts where the previous one was published")
	for i, u := range view.Tasks {
		assert.Equal(t, contracts.TaskDone, u.Status, u.ID)
		assert.Regexp(t, agent, u.TaskBranch)
		require.NotNil(t, u.Publication, u.ID)
		assert.Equal(t, contracts.OutcomePublished, u.Publication.Outcome)
		assert.Equal(t, u.Commit, u.Publication.SourceTip)
		assert.Equal(t, u.SquashCommit, u.Publication.Candidate)
		_, err := exec.Command("git", "-C", clone, "rev-parse", "--verify", "--quiet", "refs/heads/"+u.TaskBranch).Output()
		assert.Error(t, err, "the branch of unit %s is gone", u.ID)
		assert.NoDirExists(t, filepath.Join(workdir, "executions", execution.ID, "tasks", strconv.Itoa(i+1), "worktree"), "and so is its worktree")
		assert.Equal(t, u.Commit, gitOut(t, clone, "rev-parse", u.Publication.PrivateRef), "its tip is kept")
		assert.True(t, strings.HasPrefix(u.Publication.PrivateRef, "refs/forge/stories/IB-1/tasks/"), u.Publication.PrivateRef)
		assert.Equal(t, gitOut(t, clone, "rev-parse", u.Commit+"^{tree}"), gitOut(t, clone, "rev-parse", u.SquashCommit+"^{tree}"), "the squash is the tree of the unit")
		assert.Error(t, exec.Command("git", "-C", clone, "merge-base", "--is-ancestor", u.Commit, "forge/the_idea").Run(),
			"the commits of a unit are private to it")
	}
	assert.NotEqual(t, first.TaskBranch, second.TaskBranch)
	assert.Empty(t, gitOut(t, clone, "branch", "--list", "agent_*"))
	assert.NotContains(t, gitOut(t, clone, "worktree", "list"), filepath.Join(execution.ID, "tasks"))

	assert.Equal(t, []string{"Add Unit2", "Fix Sum"}, strings.Split(gitOut(t, clone, "log", "--format=%s", "main..forge/the_idea"), "\n"), "one commit per unit, titled with it")
	assert.Equal(t, []string{first.SquashCommit, before}, strings.Fields(gitOut(t, clone, "rev-list", "--parents", "-n", "1", first.SquashCommit)), "one parent: the published tip")
	assert.Equal(t, []string{second.SquashCommit, first.SquashCommit}, strings.Fields(gitOut(t, clone, "rev-list", "--parents", "-n", "1", second.SquashCommit)))
	assert.Equal(t, second.SquashCommit, gitOut(t, clone, "rev-parse", "forge/the_idea"))
	assert.Equal(t, second.SquashCommit, view.StoryTipSHA)
	assert.Equal(t, second.SquashCommit, view.GreenCommit, "the idea is green on its tip")
	msg := gitOut(t, clone, "log", "-1", "--format=%B", first.SquashCommit)
	assert.Contains(t, msg, "Forge-Task: sum\n")
	assert.Contains(t, msg, "Forge-Source-Branch: "+first.TaskBranch+"\n")
	assert.Contains(t, msg, "Forge-Source-Tip: "+first.Commit)
	assert.Equal(t, []string{"fixed Sum after failing tests", "first implementation of Sum"},
		strings.Split(gitOut(t, clone, "log", "--format=%s", "main.."+first.Publication.PrivateRef), "\n"), "the correction is not squashed in the unit")
	assert.Equal(t, []string{"unit 2: return 2", "unit 2: add Unit2"},
		strings.Split(gitOut(t, clone, "log", "--format=%s", first.SquashCommit+".."+second.Publication.PrivateRef), "\n"))
	assert.Equal(t, before, gitOut(t, clone, "rev-parse", "main"), "main is not touched")
	assert.Equal(t, before, gitOut(t, clone, "rev-parse", "origin/main"), "nothing is pushed")

	var steps []string
	for _, ex := range view.Attempts {
		steps = append(steps, ex.StepID+":"+ex.Outcome)
	}
	assert.Equal(t, []string{
		"implement:delivered", "tests:tests_failed", "implement:delivered", "tests:tests_passed", "publish:prepared", "publish:published",
		"implement:delivered", "tests:tests_passed", "publish:prepared", "publish:published",
	}, steps, "the tests do not run again on a squash of the same tree")
	for _, scope := range []string{"unit", "publish"} {
		for _, u := range view.Tasks {
			found := false
			for _, ev := range view.Checks {
				if ev.CheckID == "tests" && ev.Scope == scope && ev.Task == u.ID {
					found = true
					assert.Equal(t, contracts.CheckPassed, ev.Status, scope+"/"+u.ID)
				}
			}
			assert.True(t, found, scope+"/"+u.ID)
		}
	}

	raw, err := os.ReadFile(argsLog)
	require.NoError(t, err)
	assert.Len(t, strings.Split(strings.TrimSpace(string(raw)), "\n"), 3, "implement + fix of the first unit, implement of the second")
	raw, err = os.ReadFile(promptLog)
	require.NoError(t, err)
	prompts := strings.Split(strings.TrimSpace(string(raw)), "\n=====\n")
	require.Len(t, prompts, 3)
	assert.Contains(t, prompts[0], "on branch "+first.TaskBranch+".")
	assert.Contains(t, prompts[0], "publishes the unit as one commit on the branch of the idea")
	assert.Contains(t, prompts[0], "## Branches")
	assert.Contains(t, prompts[1], "## Branches", "the correction is told too")
	assert.Contains(t, prompts[2], "on branch "+second.TaskBranch+".")
	assert.Contains(t, prompts[2], "already published on the branch of the idea")
}

// An agent that moves the branch of the idea makes an invalid delivery: the
// branch is put back where it was and the moved tip is kept aside.
func TestTaskOfAnStoryThatMovesTheStoryBranchIsRejected(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_MOVE_REF", "refs/heads/forge/the_idea")
	e, clone, url := startInClone(t)
	before := gitOut(t, clone, "rev-parse", "main")
	execution := createExecution(t, e, contracts.CreateExecutionRequest{
		RepoURL: url, BaseRef: "main", Spec: "Implement Sum.", Branch: "forge/the_idea",
		Lifecycle: contracts.LifecycleStoryBranchV1, StoryBranchID: "IB-1",
		Tasks: []contracts.ExecutionTask{{ID: "sum", Title: "Fix Sum", Spec: "Make Sum add."}},
	})
	view := waitFor(t, e, execution.ID, contracts.ExecutionBlockedFailure, contracts.ExecutionDelivered, contracts.ExecutionTestsGreen)
	require.Equal(t, contracts.ExecutionBlockedFailure, view.Status)
	assert.Contains(t, view.BlockedReason, "agent_delivery_invalid")
	require.NotEmpty(t, view.Attempts)
	assert.Contains(t, view.Attempts[0].Message, "refs/heads/forge/the_idea moved")

	assert.Equal(t, before, gitOut(t, clone, "rev-parse", "forge/the_idea"), "restored")
	assert.Equal(t, before, gitOut(t, clone, "rev-parse", "main"))
	kept := gitOut(t, clone, "for-each-ref", "--format=%(refname)", "refs/forge/abandoned/"+execution.ID+"/")
	assert.NotEmpty(t, kept, "the tip the agent moved it to is kept")
}

// The legacy variant: a task with two units and different models, without a
// branch per idea. Each unit runs with its model and effort on the branch of
// the task, the first one is corrected and squashed, and the branch ends
// with one commit per unit, left for a manual integration.
func TestLegacyTasksEndToEnd(t *testing.T) {
	argsLog := filepath.Join(t.TempDir(), "args.log")
	t.Setenv("FAKE_CLAUDE_ARGS_LOG", argsLog)
	root := t.TempDir()
	clone := filepath.Join(root, "clone")
	agents := []contracts.AgentInfo{{CLI: "claude", Models: []string{"m-small", "m-big"}}}
	e := startWith(t, startOpts{config: func(c *runner.Config) { c.RepoRoot = clone; c.Agents = agents }})
	origin := filepath.Join(root, "origin.git")
	gitOut(t, root, "clone", "-q", "--bare", e.repo, origin)
	gitOut(t, root, "clone", "-q", origin, clone)
	before := gitOut(t, clone, "rev-parse", "main")

	execution := createExecution(t, e, contracts.CreateExecutionRequest{
		RepoURL: "file://" + origin, BaseRef: "main", Spec: "# Plan\n\nSum and Unit2.", TestCommand: goTest(),
		Evaluator: contracts.EvaluatorGoTestJSON, MaxCorrections: intp(1), Integrate: true, Model: "m-big",
		Tasks: []contracts.ExecutionTask{
			{ID: "sum", Title: "Fix Sum", Spec: "Make Sum add.", Model: "m-small", Effort: "low"},
			{ID: "unit2", Title: "Add Unit2", Spec: "Add Unit2.", Effort: "high"},
		},
	})
	view := waitFor(t, e, execution.ID, contracts.ExecutionTestsGreen, contracts.ExecutionBlockedFailure, contracts.ExecutionBlockedCorrectionLimit, contracts.ExecutionBlockedError, contracts.ExecutionWaitingHuman)
	require.Equal(t, contracts.ExecutionTestsGreen, view.Status, view.BlockedReason)
	require.Len(t, view.Tasks, 2)
	for _, u := range view.Tasks {
		assert.Equal(t, contracts.TaskDone, u.Status, u.ID)
	}
	assert.Equal(t, 1, view.Tasks[0].Round)
	require.NotNil(t, view.Integration)
	assert.Equal(t, contracts.IntegrateModeBranch, view.Integration.Mode)
	assert.Equal(t, 2, view.Integration.Commits, "one commit per unit")
	assert.Contains(t, view.Integration.Reason, "2 unidades")

	branch := "refs/heads/" + view.Branch
	assert.Equal(t, view.GreenCommit, gitOut(t, clone, "rev-parse", branch))
	assert.Equal(t, view.Tasks[1].Commit, gitOut(t, clone, "rev-parse", branch))
	assert.Equal(t, view.Tasks[0].Commit, gitOut(t, clone, "rev-parse", branch+"~1"))
	assert.Equal(t, before, gitOut(t, clone, "rev-parse", branch+"~2"))
	assert.Equal(t, "first implementation of Sum", gitOut(t, clone, "log", "-1", "--format=%s", branch+"~1"), "the correction is squashed into the unit")
	assert.Equal(t, before, gitOut(t, clone, "rev-parse", "main"), "main is not touched")

	raw, err := os.ReadFile(argsLog)
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	require.Len(t, lines, 3, "implement + fix of unit 1, implement of unit 2")
	assert.Contains(t, lines[0], "--model m-small --effort low")
	assert.Contains(t, lines[1], "--resume")
	assert.Contains(t, lines[1], "--model m-small --effort low")
	assert.Contains(t, lines[2], "--session-id")
	assert.Contains(t, lines[2], "--model m-big --effort high")
}

// The pinned flow end to end: the prompts come from the server, a formatter
// that modifies the tree commits, tests that fail go back to the same session,
// and an adversary reports findings without committing; the blocking one is
// fixed in the session of implement and the second review is clean.
func TestFlowWithFormatterAndAdversaryEndToEnd(t *testing.T) {
	promptLog := filepath.Join(t.TempDir(), "prompts.log")
	t.Setenv("FAKE_CLAUDE_PROMPT_LOG", promptLog)
	e := start(t)

	def := `{
  "schema_version": 3,
  "policy": "development",
  "checks": {
    "unit-tests": {"type": "unit", "scope": "unit", "required": true},
    "review": {"type": "review", "scope": "unit", "required": true}
  },
  "unit": [
    {"id": "implement", "kind": "agent", "prompt": "implementer@1", "session": "unit"},
    {"id": "fmt", "kind": "tool", "tool": "format", "after": ["implement"]},
    {"id": "unit_tests", "kind": "tool", "tool": "unit-tests", "after": ["fmt"], "check": "unit-tests",
     "on_fail": {"feedback_to": "implement", "max_attempts": 2}},
    {"id": "adversary", "kind": "agent", "prompt": "adversary@1", "session": "new", "after": ["unit_tests"], "check": "review",
     "output": "findings", "on_findings": {"feedback_to": "implement", "max_attempts": 1}}
  ],
  "tools": {
    "format": {"command": "sh -c 'echo \"// formatted\" >> sum.go'", "evaluator": "exit-code", "commit": true},
    "unit-tests": {"command": "go test -json -count=1 ./...", "evaluator": "go-test-json"}
  }
}`
	execution := createExecution(t, e, contracts.CreateExecutionRequest{
		RepoPath: e.repo, Spec: "# Plan\n\nSum.",
		Tasks: []contracts.ExecutionTask{{ID: "sum", Title: "Fix Sum", Spec: "Make Sum add."}},
		Flow: &contracts.FlowRef{
			FlowID: "F-1", Name: "fmt + adversary", Version: 1, Definition: json.RawMessage(def),
			Prompts: []contracts.PinnedPrompt{
				{Ref: "implementer@1", Sha256: "s1", Content: "FAKE_IMPL unit {{unit.title}}: {{unit.spec}}"},
				{Ref: "implementer-fix@1", Sha256: "s2", ResumeOf: "implementer@1", Content: "FAKE_RESUME round {{round}}\n{{diagnostics}}\n{{findings}}"},
				{Ref: "adversary@1", Sha256: "s3", Content: "FAKE_REVIEW unit {{unit.title}}. Handoff: {{handoff_path}}"},
			},
		},
	})
	view := waitFor(t, e, execution.ID, contracts.ExecutionTestsGreen, contracts.ExecutionBlockedFailure, contracts.ExecutionBlockedCorrectionLimit, contracts.ExecutionBlockedError, contracts.ExecutionBlockedHumanStep, contracts.ExecutionWaitingHuman)
	require.Equal(t, contracts.ExecutionTestsGreen, view.Status, view.BlockedReason)

	var steps []string
	for _, ex := range view.Attempts {
		steps = append(steps, ex.StepID+":"+ex.Outcome)
	}
	assert.Equal(t, []string{
		"implement:delivered", "fmt:tests_passed", "unit_tests:tests_failed",
		"implement:delivered", "fmt:tests_passed", "unit_tests:tests_passed",
		"adversary:delivered",
		"implement:delivered", "fmt:tests_passed", "unit_tests:tests_passed",
		"adversary:delivered",
	}, steps)

	// The formatter committed on top of the delivery of the agent.
	var fmtOut contracts.ToolOutput
	require.NoError(t, json.Unmarshal(view.Attempts[1].Output, &fmtOut))
	assert.NotEmpty(t, fmtOut.Commit)
	assert.NotEqual(t, fmtOut.TargetCommit, fmtOut.Commit)

	// The adversary found a blocker and a nit without committing; the second
	// review found nothing.
	var review, clean contracts.AgentOutput
	require.NoError(t, json.Unmarshal(view.Attempts[6].Output, &review))
	require.NoError(t, json.Unmarshal(view.Attempts[10].Output, &clean))
	require.Len(t, review.Findings, 2)
	assert.Equal(t, "blocker", review.Findings[0].Severity)
	assert.Equal(t, "sum.go", review.Findings[0].File)
	assert.Empty(t, clean.Findings)

	// Every call of an agent reports what the server writes in llm_calls: the
	// cost of the CLI and the own estimate of its tokens (the formatter and
	// the tests are commands, not calls).
	agents := 0
	for _, ex := range view.Attempts {
		if ex.Kind != "agent" {
			continue
		}
		agents++
		var out contracts.AgentOutput
		require.NoError(t, json.Unmarshal(ex.Output, &out))
		require.NotNil(t, out.CostUSD, ex.StepID)
		require.NotNil(t, out.Estimate, ex.StepID)
		assert.Equal(t, contracts.TokenEstimateMethod, out.Estimate.Method)
		assert.Positive(t, out.Estimate.InputTokens, ex.StepID)
		assert.Equal(t, ex.PromptRef != "", ex.PromptSha256 != "", "the prompt template is identified by ref and hash together")
	}
	assert.Equal(t, 5, agents)

	// Corrections resume the session of implement; the adversary has its own.
	session := func(i int) string {
		var out contracts.AgentOutput
		require.NoError(t, json.Unmarshal(view.Attempts[i].Output, &out))
		return out.SessionID
	}
	assert.Equal(t, session(0), session(3), "the failing tests go back to the same session")
	assert.Equal(t, session(0), session(7), "so do the findings")
	assert.NotEqual(t, session(0), session(6), "the adversary runs in a session of its own")

	// What each agent was told: the prompt of the server, completed with the
	// protocol it did not include, and the extract of the failure or findings.
	raw, err := os.ReadFile(promptLog)
	require.NoError(t, err)
	prompts := strings.Split(strings.TrimSpace(string(raw)), "\n=====\n")
	require.Len(t, prompts, 5, "implement, fix, adversary, findings fix, adversary")
	assert.True(t, strings.HasPrefix(prompts[0], "FAKE_IMPL unit Fix Sum: Make Sum add."), prompts[0])
	assert.Contains(t, prompts[0], "outcome\": \"needs_human", "the runner adds how to ask a person")
	assert.Contains(t, prompts[0], "Write the handoff as a JSON object to ", "...and where the handoff goes")
	assert.Contains(t, prompts[1], "FAKE_RESUME round 1")
	assert.Contains(t, prompts[1], "want 5", "the diagnostic of the failing test")
	assert.NotContains(t, prompts[1], "=== RUN")
	assert.Contains(t, prompts[2], "FAKE_REVIEW unit Fix Sum. Handoff: /")
	assert.Contains(t, prompts[2], `"severity": "blocker"`, "the format of the findings")
	assert.Contains(t, prompts[3], "[blocker] FAKE_FIX_FINDINGS missing review file (sum.go)")
	assert.NotContains(t, prompts[3], "naming", "a nit does not send the agent back")

	// The unit ends as one commit on top of the base, with the formatter and
	// the fixes squashed in.
	base := gitOut(t, e.repo, "rev-parse", "HEAD")
	assert.Equal(t, base, gitOut(t, e.repo, "rev-parse", view.Branch+"~1"))
	assert.Equal(t, view.LastCommit, gitOut(t, e.repo, "rev-parse", view.Branch))
	assert.Contains(t, gitOut(t, e.repo, "show", view.Branch+":sum.go"), "a + b")
	assert.Contains(t, gitOut(t, e.repo, "show", view.Branch+":sum.go"), "// formatted")
}
