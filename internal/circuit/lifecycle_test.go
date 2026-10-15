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

func ideaTask() contracts.CreateTaskRequest {
	req := devTask(3)
	req.Lifecycle = contracts.LifecycleIdeaBranchV1
	req.IdeaBranchID = "IB-1"
	req.Branch = "forge/the_idea"
	return req
}

func TestTaskWithoutLifecycleIsLegacy(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	view, err := c.Create(ctx, devTask(3))
	require.NoError(t, err)
	assert.Equal(t, contracts.LifecycleLegacyIntegrate, view.Lifecycle)
	assert.Empty(t, view.IdeaBranchID)
	assert.False(t, view.UrgentSkipPublishChecks)

	_, action := claim(t, q, "r1")
	assert.False(t, action.Workspace.IdeaBranch, "the runner takes the branch as it finds it")
}

func TestCreateChecksTheLifecycle(t *testing.T) {
	c, _ := setup(t)
	ctx := context.Background()
	for name, mutate := range map[string]func(*contracts.CreateTaskRequest){
		"unknown lifecycle":            func(r *contracts.CreateTaskRequest) { r.Lifecycle = "other" },
		"idea branch without its id":   func(r *contracts.CreateTaskRequest) { r.IdeaBranchID = "" },
		"idea branch that integrates":  func(r *contracts.CreateTaskRequest) { r.Integrate = true },
		"legacy with an idea branch":   func(r *contracts.CreateTaskRequest) { r.Lifecycle = contracts.LifecycleLegacyIntegrate },
		"legacy with urgency":          func(r *contracts.CreateTaskRequest) { *r = devTask(3); r.UrgentSkipPublishChecks = true },
		"idea branch without a spec":   func(r *contracts.CreateTaskRequest) { r.Spec = "" },
		"legacy empty with the id set": func(r *contracts.CreateTaskRequest) { r.Lifecycle = "" },
	} {
		req := ideaTask()
		mutate(&req)
		_, err := c.Create(ctx, req)
		assert.ErrorIs(t, err, circuit.ErrInvalid, name)
	}
}

func TestUrgentSkipIsRecordedWithWhoAndWhen(t *testing.T) {
	c, _ := setup(t)
	req := ideaTask()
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
func TestTheReportedIdeaBranchIsRecordedAndUsedFromThenOn(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	var recorded []contracts.IdeaBranchCreated
	var recordedFor []string
	c.SetIdeaBranchRecorder(func(_ context.Context, id string, created contracts.IdeaBranchCreated) error {
		recordedFor = append(recordedFor, id)
		recorded = append(recorded, created)
		return nil
	})
	task, err := c.Create(ctx, ideaTask())
	require.NoError(t, err)
	assert.Equal(t, contracts.LifecycleIdeaBranchV1, task.Lifecycle)
	assert.Equal(t, "IB-1", task.IdeaBranchID)
	assert.Equal(t, "forge/the_idea", task.Branch)

	lease, action := claim(t, q, "r1")
	assert.True(t, action.Workspace.IdeaBranch)
	assert.Empty(t, action.Workspace.IdeaBaseSHA)
	out := delivered("c1", task.SessionID)
	out.IdeaBranch = &contracts.IdeaBranchCreated{Name: "forge/the_idea_2", Target: "main", BaseSHA: "b4se"}
	complete(t, c, q, lease, out)

	assert.Equal(t, []string{"IB-1"}, recordedFor)
	assert.Equal(t, []contracts.IdeaBranchCreated{*out.IdeaBranch}, recorded)
	got, err := c.Get(ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, "forge/the_idea_2", got.Branch)
	assert.Equal(t, "b4se", got.IdeaBaseSHA)

	_, action = claim(t, q, "r1")
	assert.Equal(t, circuit.StepTests, action.StepID)
	assert.Equal(t, "forge/the_idea_2", action.Workspace.Branch)
	assert.Equal(t, "b4se", action.Workspace.IdeaBaseSHA, "the runner now only reuses the branch")
}

// A report that cannot be recorded is not applied, so the runner repeats it.
func TestAFailedRecordLeavesTheTaskAsItWas(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	c.SetIdeaBranchRecorder(func(context.Context, string, contracts.IdeaBranchCreated) error { return errors.New("store down") })
	task, err := c.Create(ctx, ideaTask())
	require.NoError(t, err)

	lease, _ := claim(t, q, "r1")
	out := delivered("c1", task.SessionID)
	out.IdeaBranch = &contracts.IdeaBranchCreated{Name: "forge/the_idea", Target: "main", BaseSHA: "b4se"}
	raw, err := json.Marshal(out)
	require.NoError(t, err)
	_, err = q.Complete(ctx, work.ResultSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt,
		InputGitCommit: lease.InputGitCommit, IdempotencyKey: "k", Output: raw})
	require.NoError(t, err)
	require.Error(t, c.ResultAccepted(ctx, lease.WorkItemID, raw))

	got, err := c.Get(ctx, task.ID)
	require.NoError(t, err)
	assert.Empty(t, got.IdeaBaseSHA)
}

// A legacy task ignores a report: nothing records a branch of an idea.
func TestALegacyTaskIgnoresAnIdeaBranchReport(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	c.SetIdeaBranchRecorder(func(context.Context, string, contracts.IdeaBranchCreated) error {
		t.Error("nothing to record")
		return nil
	})
	task, err := c.Create(ctx, devTask(3))
	require.NoError(t, err)
	lease, _ := claim(t, q, "r1")
	out := delivered("c1", task.SessionID)
	out.IdeaBranch = &contracts.IdeaBranchCreated{Name: "forge/x", Target: "main", BaseSHA: "b4se"}
	complete(t, c, q, lease, out)
	got, err := c.Get(ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, "forge/"+task.ID, got.Branch)
}

// The lifecycle, the branch and the base survive a restart; a task stored
// without a lifecycle is legacy.
func TestLifecycleSurvivesARestart(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	store := circuit.NewMemStore()
	require.NoError(t, c.Restore(ctx, store))
	task, err := c.Create(ctx, ideaTask())
	require.NoError(t, err)
	lease, _ := claim(t, q, "r1")
	out := delivered("c1", task.SessionID)
	out.IdeaBranch = &contracts.IdeaBranchCreated{Name: "forge/the_idea_3", Target: "trunk", BaseSHA: "b4se"}
	complete(t, c, q, lease, out)
	legacy, err := c.Create(ctx, devTask(3))
	require.NoError(t, err)

	restored, _ := setup(t)
	require.NoError(t, restored.Restore(ctx, store))
	got, err := restored.Get(ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.LifecycleIdeaBranchV1, got.Lifecycle)
	assert.Equal(t, "IB-1", got.IdeaBranchID)
	assert.Equal(t, "forge/the_idea_3", got.Branch)
	assert.Equal(t, "b4se", got.IdeaBaseSHA)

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
func TestUnitsOfAnIdeaWorkOnBranchesOfTheirOwn(t *testing.T) {
	def := untestedFlow(`{"id": "fmt", "kind": "tool", "tool": "format", "after": ["implement"]}`, `"format": {"command": "gofmt -w .", "commit": true}`)
	c, q := setup(t)
	ctx := context.Background()
	type record struct {
		ideaBranch, task, unit string
		created                contracts.UnitBranchCreated
	}
	var recorded []record
	c.SetUnitBranchRecorder(func(_ context.Context, ideaBranch, task, unit string, created contracts.UnitBranchCreated) error {
		recorded = append(recorded, record{ideaBranch, task, unit, created})
		return nil
	})
	req := flowTask(def)
	req.Integrate = false
	req.Lifecycle, req.IdeaBranchID, req.Branch = contracts.LifecycleIdeaBranchV1, "IB-1", "forge/the_idea"
	task, err := c.Create(ctx, req)
	require.NoError(t, err)

	first, second := contracts.UnitBranchCreated{Name: "agent_20261015T080000", BaseSHA: "b4se"}, contracts.UnitBranchCreated{Name: "agent_20261015T080000_2", BaseSHA: "s1"}
	step(t, c, q, "implement", func(a contracts.RunnerAction) any {
		assert.Equal(t, &contracts.WorkspaceUnit{Index: 1, ID: "sub"}, a.Workspace.Unit, "nothing is created yet")
		out := deliveredFiles("c1", a.Agent.SessionID, "a.go")
		out.UnitBase = "b4se"
		out.IdeaBranch = &contracts.IdeaBranchCreated{Name: "forge/the_idea", Target: "main", BaseSHA: "b4se"}
		out.UnitBranch = &first
		return out
	})
	step(t, c, q, "fmt", func(a contracts.RunnerAction) any {
		assert.Equal(t, &contracts.WorkspaceUnit{Index: 1, ID: "sub", Base: "b4se", Branch: first.Name}, a.Workspace.Unit)
		assert.Empty(t, a.Tool.UnitBase, "the unit keeps its commits")
		return passed("c1")
	})
	step(t, c, q, circuit.StepPublish, func(contracts.RunnerAction) any {
		return contracts.PublishUnitOutput{Outcome: contracts.OutcomePrepared, Candidate: "s1", CandidateTree: "t1", IdeaTip: "b4se"}
	})
	step(t, c, q, circuit.StepPublish, func(contracts.RunnerAction) any {
		return contracts.PublishUnitOutput{Outcome: contracts.OutcomePublished, Candidate: "s1", CandidateTree: "t1", IdeaTip: "s1"}
	})
	step(t, c, q, "implement", func(a contracts.RunnerAction) any {
		assert.Equal(t, &contracts.WorkspaceUnit{Index: 2, ID: "cli", Base: "s1"}, a.Workspace.Unit)
		assert.Equal(t, "s1", a.Agent.UnitBase, "the published tip, not the commit of the first unit")
		out := deliveredFiles("c2", a.Agent.SessionID, "b.go")
		out.UnitBase = "s1"
		out.UnitBranch = &second
		return out
	})

	// A report of another branch for a unit that has one is refused.
	lease, action := claimFor(t, q, "r1", caps("opus"))
	require.Equal(t, "fmt", action.StepID)
	out := passed("c2")
	out.UnitBranch = &contracts.UnitBranchCreated{Name: "agent_other", BaseSHA: "b4se"}
	raw, err := json.Marshal(out)
	require.NoError(t, err)
	_, err = q.Complete(ctx, work.ResultSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt,
		InputGitCommit: lease.InputGitCommit, IdempotencyKey: "k", Output: raw})
	require.NoError(t, err)
	require.Error(t, c.ResultAccepted(ctx, lease.WorkItemID, raw))

	got, err := c.Get(ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, first.Name, got.Units[0].UnitBranch)
	assert.Equal(t, second.Name, got.Units[1].UnitBranch)
	assert.Equal(t, "s1", got.Units[0].SquashCommit)
	assert.Equal(t, "c1", got.Units[0].Commit, "the unit keeps its own commit, private to its branch")
	assert.Equal(t, "s1", got.Units[1].BaseCommit)
	assert.Equal(t, "s1", got.IdeaTipSHA)
	assert.Equal(t, []record{{"IB-1", task.ID, "sub", first}, {"IB-1", task.ID, "cli", second}}, recorded)
}

// A legacy task with units works on the branch of the task as before.
func TestLegacyUnitsHaveNoBranchOfTheirOwn(t *testing.T) {
	c, q := setup(t)
	_, err := c.Create(context.Background(), unitTask(3))
	require.NoError(t, err)
	_, action := claimFor(t, q, "r1", caps("haiku", "opus", "sonnet"))
	assert.Nil(t, action.Workspace.Unit)
}

func TestSetUrgentSkipSwitchesThePublishChecks(t *testing.T) {
	c, _ := setup(t)
	ctx := context.Background()
	task, err := c.Create(ctx, ideaTask())
	require.NoError(t, err)

	view, err := c.SetUrgentSkip(ctx, task.ID, true, "ana")
	require.NoError(t, err)
	assert.True(t, view.UrgentSkipPublishChecks)
	assert.Equal(t, "ana", view.UrgentSkipBy)
	require.NotNil(t, view.UrgentSkipAt)

	view, err = c.SetUrgentSkip(ctx, task.ID, false, "ana")
	require.NoError(t, err)
	assert.False(t, view.UrgentSkipPublishChecks)
	assert.Empty(t, view.UrgentSkipBy)
	assert.Nil(t, view.UrgentSkipAt)

	_, err = c.SetUrgentSkip(ctx, "T-nope", true, "ana")
	assert.ErrorIs(t, err, circuit.ErrNotFound)

	legacy, err := c.Create(ctx, devTask(3))
	require.NoError(t, err)
	_, err = c.SetUrgentSkip(ctx, legacy.ID, true, "ana")
	assert.ErrorIs(t, err, circuit.ErrInvalid)
}
