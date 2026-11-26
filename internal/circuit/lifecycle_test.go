package circuit_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/internal/work"
	"dor/pkg/contracts"
)

func storyExecution() contracts.CreateExecutionRequest {
	req := devExecution(3)
	req.Lifecycle = contracts.LifecycleStoryBranchV1
	req.StoryBranchID = "IB-1"
	req.Branch = "forge/the_idea"
	return req
}

func TestExecutionWithoutLifecycleIsLegacy(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	view, err := c.Create(ctx, devExecution(3))
	require.NoError(t, err)
	assert.Equal(t, contracts.LifecycleLegacyIntegrate, view.Lifecycle)
	assert.Empty(t, view.StoryBranchID)
	assert.False(t, view.UrgentSkipPublishChecks)

	_, action := claim(t, q, "r1")
	assert.False(t, action.Workspace.StoryBranch, "the runner takes the branch as it finds it")
}

func TestCreateChecksTheLifecycle(t *testing.T) {
	c, _ := setup(t)
	ctx := context.Background()
	for name, mutate := range map[string]func(*contracts.CreateExecutionRequest){
		"unknown lifecycle":            func(r *contracts.CreateExecutionRequest) { r.Lifecycle = "other" },
		"idea branch without its id":   func(r *contracts.CreateExecutionRequest) { r.StoryBranchID = "" },
		"idea branch that integrates":  func(r *contracts.CreateExecutionRequest) { r.Integrate = true },
		"legacy with an idea branch":   func(r *contracts.CreateExecutionRequest) { r.Lifecycle = contracts.LifecycleLegacyIntegrate },
		"legacy with urgency":          func(r *contracts.CreateExecutionRequest) { *r = devExecution(3); r.UrgentSkipPublishChecks = true },
		"idea branch without a spec":   func(r *contracts.CreateExecutionRequest) { r.Spec = "" },
		"legacy empty with the id set": func(r *contracts.CreateExecutionRequest) { r.Lifecycle = "" },
	} {
		req := storyExecution()
		mutate(&req)
		_, err := c.Create(ctx, req)
		assert.ErrorIs(t, err, circuit.ErrInvalid, name)
	}
}

func TestUrgentSkipIsRecordedWithWhoAndWhen(t *testing.T) {
	c, _ := setup(t)
	req := storyExecution()
	req.UrgentSkipPublishChecks, req.UrgentSkipBy = true, "api"
	view, err := c.Create(context.Background(), req)
	require.NoError(t, err)
	assert.True(t, view.UrgentSkipPublishChecks)
	assert.Equal(t, "api", view.UrgentSkipBy)
	require.NotNil(t, view.UrgentSkipAt)
	assert.Equal(t, t0, *view.UrgentSkipAt)
}

// The runner creates the branch of the idea and reports the name it got and
// the commit of the target; the task goes on with that name.
func TestTheReportedStoryBranchIsRecordedAndUsedFromThenOn(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	var recorded []contracts.StoryBranchCreated
	var recordedFor []string
	c.SetStoryBranchRecorder(func(_ context.Context, id string, created contracts.StoryBranchCreated) error {
		recordedFor = append(recordedFor, id)
		recorded = append(recorded, created)
		return nil
	})
	execution, err := c.Create(ctx, storyExecution())
	require.NoError(t, err)
	assert.Equal(t, contracts.LifecycleStoryBranchV1, execution.Lifecycle)
	assert.Equal(t, "IB-1", execution.StoryBranchID)
	assert.Equal(t, "forge/the_idea", execution.Branch)

	lease, action := claim(t, q, "r1")
	assert.True(t, action.Workspace.StoryBranch)
	assert.Empty(t, action.Workspace.StoryBaseSHA)
	out := delivered("c1", execution.SessionID)
	out.StoryBranch = &contracts.StoryBranchCreated{Name: "forge/the_idea_2", Target: "main", BaseSHA: "b4se"}
	complete(t, c, q, lease, out)

	assert.Equal(t, []string{"IB-1"}, recordedFor)
	assert.Equal(t, []contracts.StoryBranchCreated{*out.StoryBranch}, recorded)
	got, err := c.Get(ctx, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, "forge/the_idea_2", got.Branch)
	assert.Equal(t, "b4se", got.StoryBaseSHA)

	_, action = claim(t, q, "r1")
	assert.Equal(t, circuit.StepTests, action.StepID)
	assert.Equal(t, "forge/the_idea_2", action.Workspace.Branch)
	assert.Equal(t, "b4se", action.Workspace.StoryBaseSHA, "the runner now only reuses the branch")
}

// A report that cannot be recorded is not applied, so the runner repeats it.
func TestAFailedRecordLeavesTheExecutionAsItWas(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	c.SetStoryBranchRecorder(func(context.Context, string, contracts.StoryBranchCreated) error { return errors.New("store down") })
	execution, err := c.Create(ctx, storyExecution())
	require.NoError(t, err)

	lease, _ := claim(t, q, "r1")
	out := delivered("c1", execution.SessionID)
	out.StoryBranch = &contracts.StoryBranchCreated{Name: "forge/the_idea", Target: "main", BaseSHA: "b4se"}
	raw, err := json.Marshal(out)
	require.NoError(t, err)
	_, err = q.Complete(ctx, work.ResultSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt,
		InputGitCommit: lease.InputGitCommit, IdempotencyKey: "k", Output: raw})
	require.NoError(t, err)
	require.Error(t, c.ResultAccepted(ctx, lease.WorkItemID, raw))

	got, err := c.Get(ctx, execution.ID)
	require.NoError(t, err)
	assert.Empty(t, got.StoryBaseSHA)
}

// A legacy task ignores a report: nothing records a branch of an idea.
func TestALegacyExecutionIgnoresAnStoryBranchReport(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	c.SetStoryBranchRecorder(func(context.Context, string, contracts.StoryBranchCreated) error {
		t.Error("nothing to record")
		return nil
	})
	execution, err := c.Create(ctx, devExecution(3))
	require.NoError(t, err)
	lease, _ := claim(t, q, "r1")
	out := delivered("c1", execution.SessionID)
	out.StoryBranch = &contracts.StoryBranchCreated{Name: "forge/x", Target: "main", BaseSHA: "b4se"}
	complete(t, c, q, lease, out)
	got, err := c.Get(ctx, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, "forge/"+execution.ID, got.Branch)
}

// The lifecycle, the branch and the base survive a restart; a task stored
// without a lifecycle is legacy.
func TestLifecycleSurvivesARestart(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	store := circuit.NewMemStore()
	require.NoError(t, c.Restore(ctx, store))
	execution, err := c.Create(ctx, storyExecution())
	require.NoError(t, err)
	lease, _ := claim(t, q, "r1")
	out := delivered("c1", execution.SessionID)
	out.StoryBranch = &contracts.StoryBranchCreated{Name: "forge/the_idea_3", Target: "trunk", BaseSHA: "b4se"}
	complete(t, c, q, lease, out)
	legacy, err := c.Create(ctx, devExecution(3))
	require.NoError(t, err)

	restored, _ := setup(t)
	require.NoError(t, restored.Restore(ctx, store))
	got, err := restored.Get(ctx, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.LifecycleStoryBranchV1, got.Lifecycle)
	assert.Equal(t, "IB-1", got.StoryBranchID)
	assert.Equal(t, "forge/the_idea_3", got.Branch)
	assert.Equal(t, "b4se", got.StoryBaseSHA)

	old, err := restored.Get(ctx, legacy.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.LifecycleLegacyIntegrate, old.Lifecycle)

	recs, err := store.List(ctx)
	require.NoError(t, err)
	for i := range recs {
		var view map[string]any
		require.NoError(t, json.Unmarshal(recs[i].View, &view))
		if recs[i].ID == legacy.ID {
			delete(view, "lifecycle")
		}
		recs[i].View, _ = json.Marshal(view)
		require.NoError(t, store.Save(ctx, recs[i]))
	}
	again, _ := setup(t)
	require.NoError(t, again.Restore(ctx, store))
	old, err = again.Get(ctx, legacy.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.LifecycleLegacyIntegrate, old.Lifecycle)
}

// With a branch per idea each unit works on a branch of its own: the runner
// is told the unit and the published tip it starts from, the branch it
// reports is recorded once, a tool that commits does not squash into the
// unit, and the next unit starts from the published tip of the idea, where
// the previous one was published, not from its commits.
func TestTasksOfAnStoryWorkOnBranchesOfTheirOwn(t *testing.T) {
	def := untestedFlow(`{"id": "fmt", "kind": "tool", "tool": "format", "after": ["implement"]}`, `"format": {"command": "gofmt -w .", "commit": true}`)
	c, q := setup(t)
	ctx := context.Background()
	type record struct {
		storyBranch, execution, task string
		created                      contracts.TaskBranchCreated
	}
	var recorded []record
	c.SetTaskBranchRecorder(func(_ context.Context, storyBranch, execution, task string, created contracts.TaskBranchCreated) error {
		recorded = append(recorded, record{storyBranch, execution, task, created})
		return nil
	})
	req := flowExecution(def)
	req.Integrate = false
	req.Lifecycle, req.StoryBranchID, req.Branch = contracts.LifecycleStoryBranchV1, "IB-1", "forge/the_idea"
	execution, err := c.Create(ctx, req)
	require.NoError(t, err)

	first, second := contracts.TaskBranchCreated{Name: "agent_20261015T080000", BaseSHA: "b4se"}, contracts.TaskBranchCreated{Name: "agent_20261015T080000_2", BaseSHA: "s1"}
	step(t, c, q, "implement", func(a contracts.RunnerAction) any {
		assert.Equal(t, &contracts.WorkspaceTask{Index: 1, ID: "sub"}, a.Workspace.Task, "nothing is created yet")
		out := deliveredFiles("c1", a.Agent.SessionID, "a.go")
		out.TaskBase = "b4se"
		out.StoryBranch = &contracts.StoryBranchCreated{Name: "forge/the_idea", Target: "main", BaseSHA: "b4se"}
		out.TaskBranch = &first
		return out
	})
	step(t, c, q, "fmt", func(a contracts.RunnerAction) any {
		assert.Equal(t, &contracts.WorkspaceTask{Index: 1, ID: "sub", Base: "b4se", Branch: first.Name}, a.Workspace.Task)
		assert.Empty(t, a.Tool.TaskBase, "the unit keeps its commits")
		return passed("c1")
	})
	step(t, c, q, circuit.StepPublish, func(contracts.RunnerAction) any {
		return contracts.PublishTaskOutput{Outcome: contracts.OutcomePrepared, Candidate: "s1", CandidateTree: "t1", StoryTip: "b4se"}
	})
	step(t, c, q, circuit.StepPublish, func(contracts.RunnerAction) any {
		return contracts.PublishTaskOutput{Outcome: contracts.OutcomePublished, Candidate: "s1", CandidateTree: "t1", StoryTip: "s1"}
	})
	step(t, c, q, "implement", func(a contracts.RunnerAction) any {
		assert.Equal(t, &contracts.WorkspaceTask{Index: 2, ID: "cli", Base: "s1"}, a.Workspace.Task)
		assert.Equal(t, "s1", a.Agent.TaskBase, "the published tip, not the commit of the first unit")
		out := deliveredFiles("c2", a.Agent.SessionID, "b.go")
		out.TaskBase = "s1"
		out.TaskBranch = &second
		return out
	})

	// A report of another branch for a unit that has one is refused.
	lease, action := claimFor(t, q, "r1", caps("opus"))
	require.Equal(t, "fmt", action.StepID)
	out := passed("c2")
	out.TaskBranch = &contracts.TaskBranchCreated{Name: "agent_other", BaseSHA: "b4se"}
	raw, err := json.Marshal(out)
	require.NoError(t, err)
	_, err = q.Complete(ctx, work.ResultSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt,
		InputGitCommit: lease.InputGitCommit, IdempotencyKey: "k", Output: raw})
	require.NoError(t, err)
	require.Error(t, c.ResultAccepted(ctx, lease.WorkItemID, raw))

	got, err := c.Get(ctx, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, first.Name, got.Tasks[0].TaskBranch)
	assert.Equal(t, second.Name, got.Tasks[1].TaskBranch)
	assert.Equal(t, "s1", got.Tasks[0].SquashCommit)
	assert.Equal(t, "c1", got.Tasks[0].Commit, "the unit keeps its own commit, private to its branch")
	assert.Equal(t, "s1", got.Tasks[1].BaseCommit)
	assert.Equal(t, "s1", got.StoryTipSHA)
	assert.Equal(t, []record{{"IB-1", execution.ID, "sub", first}, {"IB-1", execution.ID, "cli", second}}, recorded)
}

// A legacy task with units works on the branch of the task as before.
func TestLegacyTasksHaveNoBranchOfTheirOwn(t *testing.T) {
	c, q := setup(t)
	_, err := c.Create(context.Background(), taskExecution(3))
	require.NoError(t, err)
	_, action := claimFor(t, q, "r1", caps("haiku", "opus", "sonnet"))
	assert.Nil(t, action.Workspace.Task)
}

func TestSetUrgentSkipSwitchesThePublishChecks(t *testing.T) {
	c, _ := setup(t)
	ctx := context.Background()
	execution, err := c.Create(ctx, storyExecution())
	require.NoError(t, err)

	view, err := c.SetUrgentSkip(ctx, execution.ID, true, "ana")
	require.NoError(t, err)
	assert.True(t, view.UrgentSkipPublishChecks)
	assert.Equal(t, "ana", view.UrgentSkipBy)
	require.NotNil(t, view.UrgentSkipAt)

	view, err = c.SetUrgentSkip(ctx, execution.ID, false, "ana")
	require.NoError(t, err)
	assert.False(t, view.UrgentSkipPublishChecks)
	assert.Empty(t, view.UrgentSkipBy)
	assert.Nil(t, view.UrgentSkipAt)

	_, err = c.SetUrgentSkip(ctx, "T-nope", true, "ana")
	assert.ErrorIs(t, err, circuit.ErrNotFound)

	legacy, err := c.Create(ctx, devExecution(3))
	require.NoError(t, err)
	_, err = c.SetUrgentSkip(ctx, legacy.ID, true, "ana")
	assert.ErrorIs(t, err, circuit.ErrInvalid)
}
