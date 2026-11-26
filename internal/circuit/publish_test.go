package circuit_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/internal/work"
	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

// passedTree is a test that passed on commit, whose tree is tree.
func passedTree(commit, tree string) contracts.ToolOutput {
	out := passed(commit)
	out.TargetTree = tree
	return out
}

// publishExecution is a task of the idea I-1 with a branch per idea, the
// built-in flow (implement, tests) and two units: each unit is published
// after its tests.
func publishExecution() contracts.CreateExecutionRequest {
	req := storyExecution()
	req.StoryID = "I-1"
	req.Tasks = []contracts.ExecutionTask{{ID: "sub", Title: "Add Sub", Spec: "scope sub"}, {ID: "cli", Title: "  Add the CLI\nwith its flags", Spec: "scope cli"}}
	return req
}

// fakePublications records what the circuit asks of the platform. other
// makes another operation hold the lease; failRecord fails the next record.
type fakePublications struct {
	other              bool
	failRecord         error
	acquired, released []string
	records            []circuit.PublishedTask
	reports            []circuit.PublicationReport
	failReport         error
	finalized          []circuit.FinalizedStory
	failFinalize       error
	synced             []circuit.SyncedStory
	failSync           error
	parents            []circuit.ParentBranch
}

// RecordStorySynced keeps every sync it is given; failSync fails the next one.
func (f *fakePublications) RecordStorySynced(_ context.Context, s circuit.SyncedStory) error {
	if err := f.failSync; err != nil {
		f.failSync = nil
		return err
	}
	f.synced = append(f.synced, s)
	return nil
}

func (f *fakePublications) AcquireStoryBranchLease(_ context.Context, storyBranchID, owner string) (bool, error) {
	if f.other {
		return false, nil
	}
	f.acquired = append(f.acquired, storyBranchID+"/"+owner)
	return true, nil
}

func (f *fakePublications) ReleaseStoryBranchLease(_ context.Context, storyBranchID, owner string) error {
	f.released = append(f.released, storyBranchID+"/"+owner)
	return nil
}

// RecordMergeReport keeps every report it is given, in order; failReport
// fails the next final one.
func (f *fakePublications) RecordMergeReport(_ context.Context, r circuit.PublicationReport) (string, error) {
	if err := f.failReport; err != nil && r.Final {
		f.failReport = nil
		return "", err
	}
	f.reports = append(f.reports, r)
	return "MR-" + r.OperationID, nil
}

// RecordStoryFinalized keeps what it is given; failFinalize fails the next one.
func (f *fakePublications) RecordStoryFinalized(_ context.Context, r circuit.FinalizedStory) error {
	if err := f.failFinalize; err != nil {
		f.failFinalize = nil
		return err
	}
	f.finalized = append(f.finalized, r)
	return nil
}

func (f *fakePublications) RecordTaskPublication(_ context.Context, p circuit.PublishedTask) error {
	if err := f.failRecord; err != nil {
		f.failRecord = nil
		return err
	}
	f.records = append(f.records, p)
	return nil
}

// implementTask delivers commit as the implementation of the current unit,
// on its branch started at base, and passes its tests on tree.
func implementTask(t *testing.T, c *circuit.Circuit, q *work.Queue, commit, branch, base, tree string) {
	t.Helper()
	step(t, c, q, "implement", func(a contracts.RunnerAction) any {
		out := delivered(commit, a.Agent.SessionID)
		out.TaskBase = base
		out.StoryBranch = &contracts.StoryBranchCreated{Name: "forge/the_idea", Target: "main", BaseSHA: "b4se"}
		out.TaskBranch = &contracts.TaskBranchCreated{Name: branch, BaseSHA: base}
		return out
	})
	step(t, c, q, circuit.StepTests, func(contracts.RunnerAction) any { return passedTree(commit, tree) })
}

// publishPhase runs the next publication item, which must be of phase, with
// output, and returns its spec.
func publishPhase(t *testing.T, c *circuit.Circuit, q *work.Queue, phase string, output contracts.PublishTaskOutput) contracts.RunnerAction {
	t.Helper()
	lease, action := claimFor(t, q, "r1", caps("opus", "haiku"))
	require.Equal(t, circuit.StepPublish, action.StepID, lease.WorkItemID)
	require.Equal(t, contracts.KindPublishTask, lease.Kind)
	require.NotNil(t, action.PublishTask)
	require.Equal(t, phase, action.PublishTask.Phase)
	complete(t, c, q, lease, output)
	return action
}

func prepared1(candidate, tree, tip string) contracts.PublishTaskOutput {
	return contracts.PublishTaskOutput{Outcome: contracts.OutcomePrepared, Candidate: candidate, CandidateTree: tree, SourceTree: tree, StoryTip: tip}
}

func publishedAt(candidate, tree string) contracts.PublishTaskOutput {
	return contracts.PublishTaskOutput{Outcome: contracts.OutcomePublished, Candidate: candidate, CandidateTree: tree, SourceTree: tree, StoryTip: candidate,
		Cleaned: []string{"units/1/worktree", "refs/heads/agent_1"}}
}

func evidenceOf(t *testing.T, v contracts.ExecutionView, check, scope, task string) contracts.CheckEvidence {
	t.Helper()
	e, ok := workflowdef.FindEvidence(v.Checks, check, scope, task)
	require.True(t, ok, "evidence of %s in %s/%s", check, scope, task)
	return e
}

// Each unit is squashed into one commit on the published tip of the idea:
// the squash has the tree its tests passed on, so they are not run again
// (tree_identical); the idea advances under the lease, the platform records
// it, and the next unit starts there. The task ends green on the last
// squash.
func TestTasksArePublishedReusingTheEvidenceOfTheirTree(t *testing.T) {
	c, q := setup(t)
	pubs := &fakePublications{}
	c.SetPublications(pubs)
	ctx := context.Background()
	execution, err := c.Create(ctx, publishExecution())
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"implement": "RUNNING", "tests": "PENDING", "publish": "PENDING", "finalize": "PENDING"}, flowStatus(t, execution))

	implementTask(t, c, q, "c1", "agent_1", "b4se", "t1")
	prepare := publishPhase(t, c, q, contracts.PublishPrepare, prepared1("s1", "t1", "b4se")).PublishTask
	op := prepare.OperationID
	assert.Regexp(t, `^PU-[0-9a-f]{16}$`, op)
	assert.Equal(t, contracts.PublishTaskSpec{Phase: contracts.PublishPrepare, OperationID: op, StoryID: "I-1", TaskID: "sub", Title: "Add Sub",
		StoryBranch: "forge/the_idea", ExpectedTip: "b4se", TaskBranch: "agent_1", SourceTip: "c1", PrivateRef: "refs/forge/stories/I-1/tasks/" + op}, *prepare)
	mid := get(t, c, execution.ID)
	assert.Equal(t, contracts.ExecutionPublishing, mid.Status)
	assert.Equal(t, contracts.TaskPublishing, mid.Tasks[0].Status)
	assert.Equal(t, contracts.PublicationAdvancing, mid.Tasks[0].Publication.Phase, "nothing to check: the tests passed on the same tree")

	lease, action := claimFor(t, q, "r1", caps("opus", "haiku"))
	item, err := q.Get(ctx, lease.WorkItemID)
	require.NoError(t, err)
	assert.Equal(t, contracts.CapabilityStoryBranches, item.Capability, "only a runner that publishes units gets it")
	assert.Equal(t, "r1", item.AffinityRunnerID, "the runner that holds the branches of the task")
	assert.Equal(t, contracts.PublishAdvance, action.PublishTask.Phase)
	assert.Equal(t, "s1", action.PublishTask.Candidate)
	assert.Equal(t, "b4se", action.PublishTask.ExpectedTip)
	complete(t, c, q, lease, publishedAt("s1", "t1"))

	view := get(t, c, execution.ID)
	u := view.Tasks[0]
	assert.Equal(t, contracts.TaskDone, u.Status)
	assert.Equal(t, "c1", u.Commit, "the unit keeps its own commit")
	assert.Equal(t, "s1", u.SquashCommit)
	assert.Equal(t, &contracts.TaskPublication{OperationID: op, Phase: contracts.PublicationDone, Outcome: contracts.OutcomePublished, SourceBranch: "agent_1",
		SourceTip: "c1", ExpectedTip: "b4se", Candidate: "s1", CandidateTree: "t1", PrivateRef: "refs/forge/stories/I-1/tasks/" + op, Preparations: 1}, u.Publication)
	assert.Equal(t, "s1", view.StoryTipSHA)
	e := evidenceOf(t, view, circuit.StepTests, workflowdef.ScopePublish, "sub")
	assert.Equal(t, contracts.CheckPassed, e.Status)
	assert.Equal(t, "s1", e.Commit)
	assert.Equal(t, "t1", e.TreeSHA)
	gate := eventsOf(view, contracts.EventGate)
	require.Len(t, gate, 1)
	assert.Equal(t, contracts.ReasonTreeIdentical, gate[0].Reason)
	assert.Equal(t, "c1", gate[0].OldCommit)
	assert.Equal(t, "s1", gate[0].NewCommit)
	publications := eventsOf(view, contracts.EventPublication)
	require.Len(t, publications, 1)
	assert.Equal(t, contracts.ExecutionEvent{At: t0, Kind: contracts.EventPublication, Task: "sub", StepID: circuit.StepPublish, Reason: contracts.ReasonPublished,
		OldCommit: "b4se", NewCommit: "s1"}, publications[0])
	assert.Equal(t, []circuit.PublishedTask{{StoryBranchID: "IB-1", ExecutionID: execution.ID, TaskID: "sub", TaskBranch: "agent_1", OperationID: op,
		Outcome: contracts.OutcomePublished, ExpectedTip: "b4se", Commit: "s1", SourceTip: "c1", PrivateRef: "refs/forge/stories/I-1/tasks/" + op}}, pubs.records)
	assert.Equal(t, []string{"IB-1/" + op, "IB-1/" + op}, pubs.acquired, "taken to prepare and renewed to advance")
	assert.Equal(t, []string{"IB-1/" + op}, pubs.released)
	var ran []string
	for _, ex := range view.Attempts {
		if ex.Task == "sub" {
			ran = append(ran, ex.StepID+":"+ex.Outcome)
		}
	}
	assert.Equal(t, []string{"implement:delivered", "tests:tests_passed", "publish:prepared", "publish:published"}, ran, "no test ran on the squash")

	step(t, c, q, "implement", func(a contracts.RunnerAction) any {
		assert.Equal(t, &contracts.WorkspaceTask{Index: 2, ID: "cli", Base: "s1"}, a.Workspace.Task, "the next unit starts where this one was published")
		assert.Equal(t, "s1", a.Agent.TaskBase)
		out := delivered("c2", a.Agent.SessionID)
		out.TaskBase, out.TaskBranch = "s1", &contracts.TaskBranchCreated{Name: "agent_2", BaseSHA: "s1"}
		return out
	})
	step(t, c, q, circuit.StepTests, func(contracts.RunnerAction) any { return passedTree("c2", "t2") })
	second := publishPhase(t, c, q, contracts.PublishPrepare, prepared1("s2", "t2", "s1")).PublishTask
	assert.Equal(t, "Add the CLI", second.Title, "one line, as it is")
	assert.Equal(t, "s1", second.ExpectedTip)
	assert.Equal(t, "c2", second.SourceTip)
	assert.NotEqual(t, op, second.OperationID)
	publishPhase(t, c, q, contracts.PublishAdvance, publishedAt("s2", "t2"))

	view = get(t, c, execution.ID)
	assert.Equal(t, contracts.ExecutionTestsGreen, view.Status, view.BlockedReason)
	assert.Equal(t, "s2", view.GreenCommit, "the idea is green on its tip")
	assert.Equal(t, "s2", view.LastCommit)
	assert.Equal(t, "s2", view.StoryTipSHA)
	assert.Equal(t, "s2", view.Tasks[1].SquashCommit)
	require.Len(t, pubs.records, 2)
	noWork(t, q)
}

// singleTaskExecution is publishExecution with its first unit only.
func singleTaskExecution() contracts.CreateExecutionRequest {
	req := publishExecution()
	req.Tasks = req.Tasks[:1]
	return req
}

// A squash whose tree is not the one the tests passed on gets them run
// again, on the candidate, in a worktree of its own, before the idea moves.
func TestPublicationChecksACandidateOfAnotherTree(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	execution, err := c.Create(ctx, singleTaskExecution())
	require.NoError(t, err)
	implementTask(t, c, q, "c1", "agent_1", "b4se", "t1")
	publishPhase(t, c, q, contracts.PublishPrepare, prepared1("s1", "t9", "b4se"))

	action := step(t, c, q, circuit.StepTests, func(a contracts.RunnerAction) any { return passedTree("s1", "t9") })
	assert.Equal(t, "s1", action.Tool.TargetCommit)
	assert.Equal(t, &contracts.WorkspaceTask{Index: 1, ID: "sub", Base: "b4se", Branch: "agent_1", Candidate: "s1"}, action.Workspace.Task,
		"it runs in the worktree of the candidate")
	mid := get(t, c, execution.ID)
	e := evidenceOf(t, mid, circuit.StepTests, workflowdef.ScopePublish, "sub")
	assert.Equal(t, contracts.CheckPassed, e.Status)
	assert.Equal(t, "s1", e.Commit)
	assert.Equal(t, "t9", e.TreeSHA)
	assert.Empty(t, eventsOf(mid, contracts.EventGate), "nothing was reused")
	assert.Equal(t, contracts.CheckPassed, evidenceOf(t, mid, circuit.StepTests, workflowdef.ScopeUnit, "sub").Status, "the evidence of the unit stays")

	publishPhase(t, c, q, contracts.PublishAdvance, publishedAt("s1", "t9"))
	view := get(t, c, execution.ID)
	assert.Equal(t, contracts.ExecutionTestsGreen, view.Status, view.BlockedReason)
	assert.Equal(t, "s1", view.GreenCommit)
}

// A check that fails on the candidate stops the publication: the idea does
// not move, the lease is given back and the task waits for a person; a
// retry prepares the same publication again.
func TestFailingCheckOnTheCandidateStopsThePublication(t *testing.T) {
	c, q := setup(t)
	pubs := &fakePublications{}
	c.SetPublications(pubs)
	ctx := context.Background()
	execution, err := c.Create(ctx, singleTaskExecution())
	require.NoError(t, err)
	implementTask(t, c, q, "c1", "agent_1", "b4se", "t1")
	op := publishPhase(t, c, q, contracts.PublishPrepare, prepared1("s1", "t9", "b4se")).PublishTask.OperationID
	step(t, c, q, circuit.StepTests, func(contracts.RunnerAction) any { return tested(contracts.OutcomeTestsFailed, "s1") })

	view := get(t, c, execution.ID)
	require.Equal(t, contracts.ExecutionWaitingHuman, view.Status)
	require.NotNil(t, view.Pause)
	assert.Equal(t, circuit.StepPublish, view.Pause.StepID)
	assert.Equal(t, contracts.PauseLimit, view.Pause.Reason)
	assert.Contains(t, view.Pause.Message, "check tests failed on the candidate s1 of unit sub")
	assert.Contains(t, view.Pause.Diagnostics, "--- FAIL: TestSum")
	assert.Equal(t, contracts.TaskWaiting, view.Tasks[0].Status)
	assert.Equal(t, "b4se", view.StoryTipSHA, "the idea did not move")
	assert.Empty(t, view.Tasks[0].SquashCommit)
	assert.Equal(t, "FAILED", flowStatus(t, view)[circuit.StepPublish])
	assert.Equal(t, []string{"IB-1/" + op}, pubs.released)
	assert.Empty(t, pubs.records)
	noWork(t, q)

	_, err = c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionRetry})
	require.NoError(t, err)
	again := publishPhase(t, c, q, contracts.PublishPrepare, prepared1("s1", "t9", "b4se")).PublishTask
	assert.Equal(t, op, again.OperationID, "the same tip is the same publication")
	assert.Equal(t, 2, get(t, c, execution.ID).Tasks[0].Publication.Preparations)
}

// With the urgency switched on, the checks of the gate are skipped: the
// unit is published without them, recorded as skipped and never green. The
// tests of the unit itself still ran.
func TestUrgencySkipsTheChecksOfThePublication(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	req := singleTaskExecution()
	req.UrgentSkipPublishChecks, req.UrgentSkipBy = true, "api"
	execution, err := c.Create(ctx, req)
	require.NoError(t, err)
	implementTask(t, c, q, "c1", "agent_1", "b4se", "t1")
	publishPhase(t, c, q, contracts.PublishPrepare, prepared1("s1", "t9", "b4se"))
	publishPhase(t, c, q, contracts.PublishAdvance, publishedAt("s1", "t9"))

	view := get(t, c, execution.ID)
	assert.Equal(t, contracts.ExecutionDelivered, view.Status, "published without its checks: not green")
	assert.Empty(t, view.GreenCommit)
	assert.True(t, view.Tasks[0].Publication.UrgentSkip)
	e := evidenceOf(t, view, circuit.StepTests, workflowdef.ScopePublish, "sub")
	assert.Equal(t, contracts.CheckSkipped, e.Status)
	assert.Equal(t, "s1", e.Commit)
	gate := eventsOf(view, contracts.EventGate)
	require.Len(t, gate, 1)
	assert.Equal(t, contracts.ReasonUrgentSkip, gate[0].Reason)
	assert.Equal(t, contracts.CheckPassed, evidenceOf(t, view, circuit.StepTests, workflowdef.ScopeUnit, "sub").Status, "the tests of the unit ran")
}

// A unit that leaves the tree of the idea as it was is not committed: it
// ends as no_changes, the idea stays where it was and the next unit starts
// there.
func TestTaskWithoutChangesIsNotCommitted(t *testing.T) {
	c, q := setup(t)
	pubs := &fakePublications{}
	c.SetPublications(pubs)
	ctx := context.Background()
	execution, err := c.Create(ctx, publishExecution())
	require.NoError(t, err)
	implementTask(t, c, q, "c1", "agent_1", "b4se", "t0")
	publishPhase(t, c, q, contracts.PublishPrepare, contracts.PublishTaskOutput{Outcome: contracts.OutcomeNoChanges, SourceTree: "t0", StoryTip: "b4se",
		Reason: "la unidad deja el árbol de la idea como estaba"})

	view := get(t, c, execution.ID)
	u := view.Tasks[0]
	assert.Equal(t, contracts.TaskDone, u.Status)
	assert.Empty(t, u.SquashCommit, "no empty commit")
	assert.Equal(t, contracts.OutcomeNoChanges, u.Publication.Outcome)
	assert.Equal(t, "la unidad deja el árbol de la idea como estaba", u.Publication.Reason)
	assert.Equal(t, "b4se", view.StoryTipSHA)
	require.Len(t, pubs.records, 1)
	assert.Equal(t, contracts.OutcomeNoChanges, pubs.records[0].Outcome)
	assert.Empty(t, pubs.records[0].Commit)
	publications := eventsOf(view, contracts.EventPublication)
	require.Len(t, publications, 1)
	assert.Equal(t, contracts.ReasonNoChanges, publications[0].Reason)

	_, action := claimFor(t, q, "r1", caps("opus"))
	assert.Equal(t, &contracts.WorkspaceTask{Index: 2, ID: "cli", Base: "b4se"}, action.Workspace.Task)
}

// An idea that is not where the platform published it, or that cannot
// advance, stops the publication with the reason of the runner; a retry
// prepares it again.
func TestMovedStoryStopsThePublication(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	execution, err := c.Create(ctx, singleTaskExecution())
	require.NoError(t, err)
	implementTask(t, c, q, "c1", "agent_1", "b4se", "t1")
	publishPhase(t, c, q, contracts.PublishPrepare, prepared1("s1", "t1", "b4se"))
	publishPhase(t, c, q, contracts.PublishAdvance, contracts.PublishTaskOutput{Outcome: contracts.OutcomeStoryMoved, Candidate: "s1", StoryTip: "x9",
		Reason: "la rama de la idea forge/the_idea está en x9, no en su punta publicada b4se: no se toca"})

	view := get(t, c, execution.ID)
	require.Equal(t, contracts.ExecutionWaitingHuman, view.Status)
	assert.Equal(t, "unit sub was not published into forge/the_idea; human intervention required", view.Pause.Message)
	assert.Contains(t, view.Pause.Diagnostics, "está en x9")
	assert.Equal(t, "b4se", view.StoryTipSHA)

	_, err = c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionRetry})
	require.NoError(t, err)
	publishPhase(t, c, q, contracts.PublishPrepare, contracts.PublishTaskOutput{Outcome: contracts.OutcomeBlocked, Candidate: "s1", StoryTip: "b4se",
		Reason: "forge/the_idea está desprotegida en /repo con cambios sin confirmar"})
	assert.Contains(t, get(t, c, execution.ID).Pause.Diagnostics, "desprotegida")
}

// The publication waits while another operation holds the branch of the
// idea, and the unit is only done once the platform recorded it: a record
// that fails pauses the task, and the retry finds the idea already at the
// squash (the runner reports it published) and records it then.
func TestPublicationWaitsForTheLeaseAndForItsRecord(t *testing.T) {
	c, q := setup(t)
	pubs := &fakePublications{other: true}
	c.SetPublications(pubs)
	ctx := context.Background()
	execution, err := c.Create(ctx, singleTaskExecution())
	require.NoError(t, err)
	implementTask(t, c, q, "c1", "agent_1", "b4se", "t1")

	view := get(t, c, execution.ID)
	require.Equal(t, contracts.ExecutionWaitingHuman, view.Status)
	assert.Contains(t, view.Pause.Message, "the branch of the idea forge/the_idea is held by another operation")
	noWork(t, q)

	pubs.other = false
	_, err = c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionRetry})
	require.NoError(t, err)
	publishPhase(t, c, q, contracts.PublishPrepare, prepared1("s1", "t1", "b4se"))
	pubs.failRecord = errors.New("database unavailable")
	publishPhase(t, c, q, contracts.PublishAdvance, publishedAt("s1", "t1"))

	view = get(t, c, execution.ID)
	require.Equal(t, contracts.ExecutionWaitingHuman, view.Status)
	assert.Contains(t, view.Pause.Message, "unit sub reached forge/the_idea at s1, but the platform could not record it")
	assert.Contains(t, view.Pause.Diagnostics, "database unavailable")
	assert.Equal(t, "b4se", view.StoryTipSHA, "not done until recorded")
	assert.Empty(t, view.Tasks[0].SquashCommit)

	_, err = c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionRetry})
	require.NoError(t, err)
	publishPhase(t, c, q, contracts.PublishPrepare, publishedAt("s1", "t1"))
	view = get(t, c, execution.ID)
	assert.Equal(t, contracts.ExecutionTestsGreen, view.Status, view.BlockedReason)
	assert.Equal(t, "s1", view.Tasks[0].SquashCommit)
	require.Len(t, pubs.records, 1)
	assert.Equal(t, "s1", pubs.records[0].Commit)
}

// A publication in flight survives a restart of the server: the circuit
// goes on with the phase it awaited.
func TestPublicationSurvivesARestart(t *testing.T) {
	ctx := context.Background()
	c, q := setup(t)
	store := circuit.NewMemStore()
	require.NoError(t, c.Restore(ctx, store))
	execution, err := c.Create(ctx, singleTaskExecution())
	require.NoError(t, err)
	implementTask(t, c, q, "c1", "agent_1", "b4se", "t1")
	publishPhase(t, c, q, contracts.PublishPrepare, prepared1("s1", "t1", "b4se"))
	before := get(t, c, execution.ID)

	c = circuit.New(q, func() time.Time { return t0 })
	require.NoError(t, c.Restore(ctx, store))
	after := get(t, c, execution.ID)
	assert.Equal(t, before.Tasks, after.Tasks)
	assert.Equal(t, before.Checks, after.Checks)

	publishPhase(t, c, q, contracts.PublishAdvance, publishedAt("s1", "t1"))
	assert.Equal(t, contracts.ExecutionTestsGreen, get(t, c, execution.ID).Status)
}

// A task with a branch per idea created before units were published gets
// the publish step when it is restored: its current unit is published when
// its stage ends.
func TestRestoredStoryExecutionGetsThePublishStep(t *testing.T) {
	ctx := context.Background()
	c, q := setup(t)
	store := circuit.NewMemStore()
	require.NoError(t, c.Restore(ctx, store))
	execution, err := c.Create(ctx, singleTaskExecution())
	require.NoError(t, err)
	rewriteView(t, store, execution.ID, func(v *contracts.ExecutionView) {
		v.Flow.Steps = slicesWithout(v.Flow.Steps, circuit.StepPublish)
	})

	c = circuit.New(q, func() time.Time { return t0 })
	require.NoError(t, c.Restore(ctx, store))
	assert.Equal(t, []string{"implement", "tests", "publish", "finalize"}, stepIDs(get(t, c, execution.ID)))
	implementTask(t, c, q, "c1", "agent_1", "b4se", "t1")
	publishPhase(t, c, q, contracts.PublishPrepare, prepared1("s1", "t1", "b4se"))
}

// A flow that publishes its units with a step of its own is not given
// another one, and a legacy task or one without units has none.
func TestOnlyTasksOfAnStoryArePublished(t *testing.T) {
	c, _ := setup(t)
	ctx := context.Background()
	legacy, err := c.Create(ctx, taskExecution(3))
	require.NoError(t, err)
	assert.NotContains(t, stepIDs(legacy), circuit.StepPublish)
	whole, err := c.Create(ctx, storyExecution())
	require.NoError(t, err)
	assert.NotContains(t, stepIDs(whole), circuit.StepPublish, "without units the work is on the branch of the idea itself")

	def := untestedFlow(`{"id": "publish", "kind": "tool", "tool": "noop", "after": ["implement"]}`, `"noop": {"command": "true"}`)
	req := flowExecution(def)
	req.Integrate = false
	req.Lifecycle, req.StoryBranchID, req.Branch = contracts.LifecycleStoryBranchV1, "IB-1", "forge/the_idea"
	named, err := c.Create(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, []string{"implement", "publish", "publish_2", "finalize"}, stepIDs(named), "a free id after every step of the unit")
}

func stepIDs(v contracts.ExecutionView) []string {
	var ids []string
	for _, s := range v.Flow.Steps {
		ids = append(ids, s.ID)
	}
	return ids
}

func slicesWithout(steps []contracts.FlowStepView, id string) []contracts.FlowStepView {
	var out []contracts.FlowStepView
	for _, s := range steps {
		if s.ID != id {
			out = append(out, s)
		}
	}
	return out
}

// The publication result is validated against its schema.
func TestPublishOutputIsValidated(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	_, err := c.Create(ctx, singleTaskExecution())
	require.NoError(t, err)
	implementTask(t, c, q, "c1", "agent_1", "b4se", "t1")
	lease, _ := claimFor(t, q, "r1", caps("opus"))
	raw, _ := json.Marshal(map[string]any{"candidate": "s1"})
	_, err = q.Complete(ctx, work.ResultSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt,
		InputGitCommit: lease.InputGitCommit, IdempotencyKey: "k", Output: raw})
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "outcome"), err.Error())
}

// A runner without agile-v1 answers with the old names (idea_branch,
// unit_branch, unit_base, idea_tip): the circuit reads them as it reads the
// new ones, and the schemas of the results check the type of either.
func TestTaskIsPublishedFromTheResultsOfARunnerWithoutAgileV1(t *testing.T) {
	c, q := setup(t)
	pubs := &fakePublications{}
	c.SetPublications(pubs)
	ctx := context.Background()
	execution, err := c.Create(ctx, publishExecution())
	require.NoError(t, err)

	step(t, c, q, "implement", func(a contracts.RunnerAction) any {
		return json.RawMessage(`{"outcome":"delivered","commit":"c1","session_id":"` + a.Agent.SessionID + `","handoff":{"summary":"done","commit":"c1"},
			"unit_base":"b4se","idea_branch":{"name":"forge/the_idea","target":"main","base_sha":"b4se"},"unit_branch":{"name":"agent_1","base_sha":"b4se"}}`)
	})
	step(t, c, q, circuit.StepTests, func(contracts.RunnerAction) any { return passedTree("c1", "t1") })

	lease, action := claimFor(t, q, "r1", caps("opus", "haiku"))
	require.Equal(t, circuit.StepPublish, action.StepID)
	bad, err := json.Marshal(map[string]any{"outcome": "prepared", "idea_tip": 7})
	require.NoError(t, err)
	_, err = q.Complete(ctx, work.ResultSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt,
		InputGitCommit: lease.InputGitCommit, IdempotencyKey: "bad", Output: bad})
	require.ErrorIs(t, err, work.ErrInvalidResult, "idea_tip is a string")
	bad, err = json.Marshal(map[string]any{"outcome": "prepared", "story_tip": 7})
	require.NoError(t, err)
	_, err = q.Complete(ctx, work.ResultSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt,
		InputGitCommit: lease.InputGitCommit, IdempotencyKey: "bad2", Output: bad})
	require.ErrorIs(t, err, work.ErrInvalidResult, "and so is story_tip")
	complete(t, c, q, lease, json.RawMessage(`{"outcome":"prepared","candidate":"s1","candidate_tree":"t1","source_tree":"t1","idea_tip":"b4se"}`))

	lease, action = claimFor(t, q, "r1", caps("opus", "haiku"))
	require.Equal(t, contracts.PublishAdvance, action.PublishTask.Phase)
	complete(t, c, q, lease, json.RawMessage(`{"outcome":"published","candidate":"s1","candidate_tree":"t1","source_tree":"t1","idea_tip":"s1","cleaned":[]}`))

	view := get(t, c, execution.ID)
	assert.Equal(t, contracts.TaskDone, view.Tasks[0].Status)
	assert.Equal(t, "s1", view.StoryTipSHA)
	assert.Equal(t, "agent_1", view.Tasks[0].Publication.SourceBranch, "the branch of the unit was reported with the old name")
	require.Len(t, pubs.records, 1)
	assert.Equal(t, contracts.OutcomePublished, pubs.records[0].Outcome)
}

// RecordParentBranch keeps the branches of Tasks with Subtasks it is given.
func (f *fakePublications) RecordParentBranch(_ context.Context, b circuit.ParentBranch) error {
	f.parents = append(f.parents, b)
	return nil
}
