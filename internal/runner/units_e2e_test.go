package runner_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/runner"
	"dor/pkg/contracts"
)

// A task with two units and different models: each unit runs with its model
// and effort, the first one is corrected and squashed, and the branch ends
// with one commit per unit, left for a manual integration.
func TestUnitsEndToEnd(t *testing.T) {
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

	task := createTask(t, e, contracts.CreateTaskRequest{
		RepoURL: "file://" + origin, BaseRef: "main", Spec: "# Plan\n\nSum and Unit2.", TestCommand: goTest(),
		Evaluator: contracts.EvaluatorGoTestJSON, MaxCorrections: intp(1), Integrate: true, Model: "m-big",
		Units: []contracts.TaskUnit{
			{ID: "sum", Title: "Fix Sum", Spec: "Make Sum add.", Model: "m-small", Effort: "low"},
			{ID: "unit2", Title: "Add Unit2", Spec: "Add Unit2.", Effort: "high"},
		},
	})
	view := waitFor(t, e, task.ID, contracts.TaskTestsGreen, contracts.TaskBlockedFailure, contracts.TaskBlockedCorrectionLimit, contracts.TaskBlockedExecutionError)
	require.Equal(t, contracts.TaskTestsGreen, view.Status, view.BlockedReason)
	require.Len(t, view.Units, 2)
	for _, u := range view.Units {
		assert.Equal(t, contracts.UnitDone, u.Status, u.ID)
	}
	assert.Equal(t, 1, view.Units[0].Round)
	require.NotNil(t, view.Integration)
	assert.Equal(t, contracts.IntegrateModeBranch, view.Integration.Mode)
	assert.Equal(t, 2, view.Integration.Commits, "one commit per unit")
	assert.Contains(t, view.Integration.Reason, "2 unidades")

	branch := "refs/heads/" + view.Branch
	assert.Equal(t, view.GreenCommit, gitOut(t, clone, "rev-parse", branch))
	assert.Equal(t, view.Units[1].Commit, gitOut(t, clone, "rev-parse", branch))
	assert.Equal(t, view.Units[0].Commit, gitOut(t, clone, "rev-parse", branch+"~1"))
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
