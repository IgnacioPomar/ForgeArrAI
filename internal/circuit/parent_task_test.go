package circuit_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/internal/work"
	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

// parentExecution has a Task "api" split into the Subtasks "api-1" and
// "api-2", followed by a plain Task "cli".
func parentExecution() contracts.CreateExecutionRequest {
	req := storyExecution()
	req.StoryID = "I-1"
	req.Tasks = []contracts.ExecutionTask{
		{ID: "api-1", Title: "API: model", Spec: "scope 1", ParentTaskID: "api", ParentTitle: "API"},
		{ID: "api-2", Title: "API: handlers", Spec: "scope 2", ParentTaskID: "api", ParentTitle: "API"},
		{ID: "cli", Title: "CLI", Spec: "scope cli"},
	}
	return req
}

func branchCaps() []string {
	return append(caps("opus", "haiku"), contracts.CapabilityTaskBranches)
}

// nextAction claims the next action as a runner that supports Task branches,
// checks its kind and step and completes it with output(action).
func nextAction(t *testing.T, c *circuit.Circuit, q *work.Queue, kind, stepID string, output func(contracts.RunnerAction) any) contracts.RunnerAction {
	t.Helper()
	lease, action := claimFor(t, q, "r1", branchCaps())
	require.Equal(t, kind, lease.Kind, lease.WorkItemID)
	require.Equal(t, stepID, action.StepID, lease.WorkItemID)
	complete(t, c, q, lease, output(action))
	return action
}

// implementSub delivers commit as the Subtask in course and passes its tests
// on tree; it returns the action of the agent.
func implementSub(t *testing.T, c *circuit.Circuit, q *work.Queue, commit, tree, branch, base string) contracts.RunnerAction {
	t.Helper()
	a := nextAction(t, c, q, "agent", "implement", func(a contracts.RunnerAction) any {
		out := delivered(commit, a.Agent.SessionID)
		out.TaskBase, out.TaskBranch = base, &contracts.TaskBranchCreated{Name: branch, BaseSHA: base}
		return out
	})
	nextAction(t, c, q, "tool", circuit.StepTests, func(contracts.RunnerAction) any { return passedTree(commit, tree) })
	return a
}

func publishStep(t *testing.T, c *circuit.Circuit, q *work.Queue, kind string, output any) contracts.RunnerAction {
	t.Helper()
	return nextAction(t, c, q, kind, circuit.StepPublish, func(contracts.RunnerAction) any { return output })
}

// A Task with Subtasks gets a branch from the published tip of the story; each
// Subtask starts at its tip and is squashed into it, the story does not move;
// after the last one the Task is merged into the story, the evidence of the
// tree being reused, and the next Task starts at the merge.
func TestSubtasksArePublishedIntoTheBranchOfTheirTaskAndMerged(t *testing.T) {
	c, q := setup(t)
	pubs := &fakePublications{}
	c.SetPublications(pubs)
	ctx := context.Background()
	execution, err := c.Create(ctx, parentExecution())
	require.NoError(t, err)
	assert.Equal(t, "api", execution.Tasks[1].ParentTaskID)

	create := nextAction(t, c, q, contracts.KindCreateTaskBranch, "implement", func(contracts.RunnerAction) any {
		return contracts.CreateTaskBranchOutput{
			StoryBranch: &contracts.StoryBranchCreated{Name: "forge/the_idea", Target: "main", BaseSHA: "b4se"},
			Outcome:     contracts.OutcomeCreated, Branch: "forge/the_idea-task-api", BaseSHA: "b4se", Tip: "b4se", StoryTip: "b4se"}
	})
	assert.Equal(t, "forge/the_idea-task-api", create.CreateTaskBranch.Branch)
	assert.Equal(t, "api", create.CreateTaskBranch.TaskID)
	assert.Equal(t, "forge/the_idea", create.CreateTaskBranch.StoryBranch)
	assert.Equal(t, []circuit.ParentBranch{{StoryBranchID: "IB-1", ExecutionID: execution.ID, TaskID: "api", Name: "forge/the_idea-task-api", BaseSHA: "b4se"}}, pubs.parents)
	mid := get(t, c, execution.ID)
	require.Len(t, mid.ParentTasks, 1)
	assert.Equal(t, contracts.ParentTaskOpen, mid.ParentTasks[0].Status)

	// First Subtask: it starts at the branch of its Task.
	a := implementSub(t, c, q, "c1", "t1", "agent_1", "b4se")
	assert.Equal(t, &contracts.WorkspaceTask{Index: 1, ID: "api-1", Base: "b4se", ParentBranch: "forge/the_idea-task-api"}, a.Workspace.Task)
	prepare := publishStep(t, c, q, contracts.KindPublishTask, prepared1("s1", "t1", "b4se")).PublishTask
	assert.Equal(t, "forge/the_idea-task-api", prepare.IntoBranch)
	assert.Equal(t, "api", prepare.ParentTaskID)
	assert.Equal(t, "b4se", prepare.ExpectedTip)
	adv := publishStep(t, c, q, contracts.KindPublishTask, publishedAt("s1", "t1")).PublishTask
	assert.Equal(t, contracts.PublishAdvance, adv.Phase)
	mid = get(t, c, execution.ID)
	assert.Equal(t, "b4se", mid.StoryTipSHA, "the story does not move")
	assert.Equal(t, "s1", mid.ParentTasks[0].Tip)
	require.Len(t, pubs.records, 1)
	assert.Equal(t, "forge/the_idea-task-api", pubs.records[0].IntoBranch)

	// Second Subtask: on top of the first one.
	a = implementSub(t, c, q, "c2", "t2", "agent_2", "s1")
	assert.Equal(t, &contracts.WorkspaceTask{Index: 2, ID: "api-2", Base: "s1", ParentBranch: "forge/the_idea-task-api"}, a.Workspace.Task)
	prepare = publishStep(t, c, q, contracts.KindPublishTask, prepared1("s2", "t2", "s1")).PublishTask
	assert.Equal(t, "s1", prepare.ExpectedTip)
	publishStep(t, c, q, contracts.KindPublishTask, publishedAt("s2", "t2"))
	mid = get(t, c, execution.ID)
	assert.Equal(t, "b4se", mid.StoryTipSHA)
	assert.Equal(t, contracts.ExecutionPublishing, mid.Status, "the Task is merged next")
	assert.Equal(t, contracts.ParentTaskMerging, mid.ParentTasks[0].Status)

	// The merge --no-ff of the Task into the story.
	merge := publishStep(t, c, q, contracts.KindMergeTask, contracts.MergeTaskOutput{Outcome: contracts.OutcomePrepared, Checkpoint: contracts.CheckpointCandidateCreated,
		Candidate: "m1", CandidateTree: "t2", SourceTree: "t2", StoryTip: "b4se"})
	spec := merge.MergeTask
	assert.Equal(t, contracts.PublishPrepare, spec.Phase)
	assert.Equal(t, contracts.MergeTaskSpec{Phase: contracts.PublishPrepare, OperationID: spec.OperationID, StoryID: "I-1", TaskID: "api", Title: "API",
		StoryBranch: "forge/the_idea", ExpectedTip: "b4se", TaskBranch: "forge/the_idea-task-api", SourceTip: "s2", PrivateRef: "refs/forge/stories/I-1/tasks/" + spec.OperationID}, *spec)
	assert.Regexp(t, `^MT-[0-9a-f]{16}$`, spec.OperationID)
	advance := publishStep(t, c, q, contracts.KindMergeTask, contracts.MergeTaskOutput{Outcome: contracts.OutcomeMerged, Checkpoint: contracts.CheckpointCompleted,
		Candidate: "m1", CandidateTree: "t2", SourceTree: "t2", StoryTip: "m1"})
	assert.Equal(t, contracts.PublishAdvance, advance.MergeTask.Phase)
	assert.Equal(t, "m1", advance.MergeTask.Candidate)

	mid = get(t, c, execution.ID)
	assert.Equal(t, "m1", mid.StoryTipSHA)
	assert.Equal(t, contracts.ParentTaskMerged, mid.ParentTasks[0].Status)
	assert.Equal(t, "m1", mid.ParentTasks[0].MergeCommit)
	assert.Equal(t, contracts.TaskDone, mid.Tasks[1].Status)
	last := pubs.records[len(pubs.records)-1]
	assert.Equal(t, circuit.PublishedTask{StoryBranchID: "IB-1", ExecutionID: execution.ID, TaskID: "api", TaskBranch: "forge/the_idea-task-api", OperationID: spec.OperationID,
		Outcome: contracts.OutcomePublished, ExpectedTip: "b4se", Commit: "m1", SourceTip: "s2", PrivateRef: spec.PrivateRef}, last)
	e := evidenceOf(t, mid, circuit.StepTests, workflowdef.ScopePublish, "api-2")
	assert.Equal(t, "m1", e.Commit, "the tests of the merged tree are reused, not run again")
	assert.Equal(t, "t2", e.TreeSHA)

	// The next Task starts at the merge and has no branch of its own.
	a = nextAction(t, c, q, "agent", "implement", func(a contracts.RunnerAction) any {
		out := delivered("c3", a.Agent.SessionID)
		out.TaskBase, out.TaskBranch = "m1", &contracts.TaskBranchCreated{Name: "agent_3", BaseSHA: "m1"}
		return out
	})
	assert.Equal(t, &contracts.WorkspaceTask{Index: 3, ID: "cli", Base: "m1"}, a.Workspace.Task)
	nextAction(t, c, q, "tool", circuit.StepTests, func(contracts.RunnerAction) any { return passedTree("c3", "t3") })
	prepare = publishStep(t, c, q, contracts.KindPublishTask, prepared1("s3", "t3", "m1")).PublishTask
	assert.Empty(t, prepare.IntoBranch)
	assert.Equal(t, "m1", prepare.ExpectedTip)
	publishStep(t, c, q, contracts.KindPublishTask, publishedAt("s3", "t3"))
	view := get(t, c, execution.ID)
	assert.Equal(t, contracts.ExecutionTestsGreen, view.Status, view.BlockedReason)
	assert.Equal(t, "s3", view.StoryTipSHA)
	noWork(t, q)
}

// firstSubtasksPublished runs the branch of "api" and its first Subtask until
// it is in the branch of the Task, and returns the execution.
func firstSubtaskPublished(t *testing.T, c *circuit.Circuit, q *work.Queue, req contracts.CreateExecutionRequest) contracts.ExecutionView {
	t.Helper()
	execution, err := c.Create(context.Background(), req)
	require.NoError(t, err)
	nextAction(t, c, q, contracts.KindCreateTaskBranch, "implement", func(contracts.RunnerAction) any {
		return contracts.CreateTaskBranchOutput{
			StoryBranch: &contracts.StoryBranchCreated{Name: "forge/the_idea", Target: "main", BaseSHA: "b4se"},
			Outcome:     contracts.OutcomeCreated, Branch: "forge/the_idea-task-api", BaseSHA: "b4se", Tip: "b4se"}
	})
	implementSub(t, c, q, "c1", "t1", "agent_1", "b4se")
	publishStep(t, c, q, contracts.KindPublishTask, prepared1("s1", "t1", "b4se"))
	publishStep(t, c, q, contracts.KindPublishTask, publishedAt("s1", "t1"))
	return execution
}

// A merge whose tree is not the one the tests passed on gets them run again,
// on the merge candidate; a merge in conflict moves nothing and stops the
// Task, and a retry merges again without publishing the Subtask once more.
func TestMergeOfATaskIsCheckedAndStopsOnConflicts(t *testing.T) {
	c, q := setup(t)
	pubs := &fakePublications{}
	c.SetPublications(pubs)
	ctx := context.Background()
	req := parentExecution()
	req.Tasks = req.Tasks[:1]
	execution := firstSubtaskPublished(t, c, q, req)

	op := publishStep(t, c, q, contracts.KindMergeTask, contracts.MergeTaskOutput{Outcome: contracts.OutcomeConflicts,
		Conflicts: []contracts.IntegrationConflict{{Path: "a.go"}}}).MergeTask.OperationID
	view := get(t, c, execution.ID)
	require.Equal(t, contracts.ExecutionWaitingHuman, view.Status)
	assert.Contains(t, view.Pause.Message, "conflicts with forge/the_idea")
	assert.Contains(t, view.Pause.Diagnostics, "a.go")
	assert.Equal(t, "b4se", view.StoryTipSHA)
	noWork(t, q)

	_, err := c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionRetry})
	require.NoError(t, err)
	merge := publishStep(t, c, q, contracts.KindMergeTask, contracts.MergeTaskOutput{Outcome: contracts.OutcomePrepared, Candidate: "m1", CandidateTree: "t9", SourceTree: "t1"})
	assert.Equal(t, op, merge.MergeTask.OperationID, "the same tip is the same merge")
	assert.Equal(t, 2, get(t, c, execution.ID).ParentTasks[0].Merge.Preparations)

	// Another tree than the tests passed on: they run on the candidate.
	action := nextAction(t, c, q, "tool", circuit.StepTests, func(contracts.RunnerAction) any { return passedTree("m1", "t9") })
	assert.Equal(t, &contracts.WorkspaceTask{Index: 1, ID: "api-1", Base: "b4se", Branch: "agent_1", Candidate: "m1"}, action.Workspace.Task,
		"in the worktree of the merge candidate, not of the branch of the Task")
	publishStep(t, c, q, contracts.KindMergeTask, contracts.MergeTaskOutput{Outcome: contracts.OutcomeMerged, Checkpoint: contracts.CheckpointCompleted,
		Candidate: "m1", CandidateTree: "t9", StoryTip: "m1"})
	view = get(t, c, execution.ID)
	assert.Equal(t, contracts.ExecutionTestsGreen, view.Status, view.BlockedReason)
	assert.Equal(t, "m1", view.StoryTipSHA)
	assert.Equal(t, contracts.ParentTaskMerged, view.ParentTasks[0].Status)
	assert.Equal(t, "MR-"+op, view.ParentTasks[0].MergeReportID)
	noWork(t, q)
}

// A merge whose cleanup failed after the story moved is recorded and its
// advance repeated, and the Task is merged.
func TestMergeCleanupIsRepeatedAfterTheStoryMoved(t *testing.T) {
	c, q := setup(t)
	pubs := &fakePublications{}
	c.SetPublications(pubs)
	req := parentExecution()
	req.Tasks = req.Tasks[:1]
	execution := firstSubtaskPublished(t, c, q, req)
	publishStep(t, c, q, contracts.KindMergeTask, contracts.MergeTaskOutput{Outcome: contracts.OutcomePrepared, Candidate: "m1", CandidateTree: "t1", SourceTree: "t1"})
	publishStep(t, c, q, contracts.KindMergeTask, contracts.MergeTaskOutput{Outcome: contracts.OutcomeMerged, Checkpoint: contracts.CheckpointRefAdvanced,
		Candidate: "m1", CandidateTree: "t1", StoryTip: "m1", Reason: "cleanup failed", Warnings: []string{"cleanup failed"}})
	require.Equal(t, "b4se", get(t, c, execution.ID).StoryTipSHA, "not done until the cleanup is")
	require.Len(t, pubs.records, 2, "the story moved: the platform has it")
	again := publishStep(t, c, q, contracts.KindMergeTask, contracts.MergeTaskOutput{Outcome: contracts.OutcomeMerged, Checkpoint: contracts.CheckpointCompleted,
		Candidate: "m1", CandidateTree: "t1", StoryTip: "m1"})
	assert.Equal(t, contracts.PublishAdvance, again.MergeTask.Phase)
	view := get(t, c, execution.ID)
	assert.Equal(t, "m1", view.StoryTipSHA)
	assert.Equal(t, contracts.ParentTaskMerged, view.ParentTasks[0].Status)
}

// A redesign continued while a Task is not merged drops its Subtasks, which
// are only in its branch: the new plan starts the Task over, on a branch of
// its own.
func TestRedesignContinueDropsTheSubtasksOfATaskNotMerged(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	execution := firstSubtaskPublished(t, c, q, parentExecution())
	nextAction(t, c, q, "agent", "implement", func(a contracts.RunnerAction) any {
		out := redesigns("c2wip", a.Agent.SessionID)
		out.TaskBranch = &contracts.TaskBranchCreated{Name: "agent_2", BaseSHA: "s1"}
		return out
	})
	_, err := c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionContinue})
	require.NoError(t, err)

	view, err := c.Replan(ctx, execution.ID, "the new plan", parentExecution().Tasks)
	require.NoError(t, err)
	require.Len(t, view.Replans, 1)
	assert.Equal(t, 0, view.Replans[0].Kept, "api-1 is only in the branch of its Task")
	assert.Contains(t, view.Replans[0].Warnings[0], "1 completed Subtask(s) were only in the branch of their Task")
	assert.Equal(t, 0, view.CurrentTask)
	require.Len(t, view.ParentTasks, 1)
	assert.Equal(t, contracts.ExecutionParentTask{ID: "api", Title: "API", Status: contracts.ParentTaskCreating, Generation: 1}, view.ParentTasks[0], "its branch is being created")

	lease, action := claimFor(t, q, "r1", branchCaps())
	assert.Equal(t, contracts.KindCreateTaskBranch, lease.Kind)
	assert.Equal(t, "api-r1", action.CreateTaskBranch.TaskID, "a branch of the new plan")
	assert.NotEqual(t, "forge/the_idea-task-api", action.CreateTaskBranch.Branch)
	assert.Equal(t, "b4se", action.CreateTaskBranch.ExpectedTip)
}

// The merge report of a Subtask says where the squash went: into the branch of
// its Task, with the tips of that branch, and the story keeps its tip; the
// report of the merge of the Task is the one that moves the story.
func TestMergeReportOfASubtaskDescribesTheBranchOfItsTask(t *testing.T) {
	c, q := setup(t)
	pubs := &fakePublications{}
	c.SetPublications(pubs)
	req := parentExecution()
	req.Tasks = req.Tasks[:2]
	execution := firstSubtaskPublished(t, c, q, req)

	var final *circuit.PublicationReport
	for i := range pubs.reports {
		if pubs.reports[i].Final {
			final = &pubs.reports[i]
		}
	}
	require.NotNil(t, final)
	got := final.Content
	assert.Equal(t, "api-1", got.Task.ID)
	assert.Equal(t, contracts.MergeOutcomePublished, got.Outcome)
	assert.Equal(t, "forge/the_idea", got.StoryBranch)
	assert.Equal(t, "forge/the_idea-task-api", got.IntoBranch)
	assert.Equal(t, "b4se", got.SHAs.StoryTipBefore)
	assert.Equal(t, "b4se", got.SHAs.StoryTipAfter, "the story did not move")
	assert.Equal(t, "b4se", got.SHAs.BranchTipBefore)
	assert.Equal(t, "s1", got.SHAs.BranchTipAfter)
	assert.Equal(t, "s1", got.SHAs.Commit)
	assert.Equal(t, "b4se", get(t, c, execution.ID).StoryTipSHA)

	// The second Subtask starts from the tip of the branch of the Task.
	implementSub(t, c, q, "c2", "t2", "agent_2", "s1")
	publishStep(t, c, q, contracts.KindPublishTask, prepared1("s2", "t2", "s1"))
	publishStep(t, c, q, contracts.KindPublishTask, publishedAt("s2", "t2"))
	var second circuit.PublicationReport
	for _, r := range pubs.reports {
		if r.Final && r.Content.Task.ID == "api-2" {
			second = r
		}
	}
	assert.Equal(t, "s1", second.Content.SHAs.BranchTipBefore)
	assert.Equal(t, "s2", second.Content.SHAs.BranchTipAfter)
	assert.Equal(t, "b4se", second.Content.SHAs.StoryTipAfter)

	// The merge of the Task is about the Task and does move the story.
	publishStep(t, c, q, contracts.KindMergeTask, contracts.MergeTaskOutput{Outcome: contracts.OutcomePrepared, Candidate: "m1", CandidateTree: "t2", SourceTree: "t2"})
	publishStep(t, c, q, contracts.KindMergeTask, contracts.MergeTaskOutput{Outcome: contracts.OutcomeMerged, Checkpoint: contracts.CheckpointCompleted,
		Candidate: "m1", CandidateTree: "t2", StoryTip: "m1"})
	var merge circuit.PublicationReport
	for _, r := range pubs.reports {
		if r.Final && r.Content.Task.ID == "api" {
			merge = r
		}
	}
	require.NotEmpty(t, merge.OperationID)
	assert.Empty(t, merge.Content.IntoBranch)
	assert.Equal(t, "forge/the_idea-task-api", merge.Content.Task.Branch)
	assert.Equal(t, "b4se", merge.Content.SHAs.StoryTipBefore, "the story did not move with the Subtasks")
	assert.Equal(t, "m1", merge.Content.SHAs.StoryTipAfter)
	assert.Equal(t, "m1", merge.Content.SHAs.Commit)
}

// A runner that keeps answering ref_advanced (the branch of the Task is never
// cleaned up) does not make the circuit repeat the advance for ever: after two
// repetitions the merge is recorded as done, with the warning, and nothing is
// queued again.
func TestMergeCleanupIsRepeatedAtMostTwice(t *testing.T) {
	c, q := setup(t)
	pubs := &fakePublications{}
	c.SetPublications(pubs)
	req := parentExecution()
	req.Tasks = req.Tasks[:1]
	execution := firstSubtaskPublished(t, c, q, req)
	publishStep(t, c, q, contracts.KindMergeTask, contracts.MergeTaskOutput{Outcome: contracts.OutcomePrepared, Candidate: "m1", CandidateTree: "t1", SourceTree: "t1"})
	stuck := contracts.MergeTaskOutput{Outcome: contracts.OutcomeMerged, Checkpoint: contracts.CheckpointRefAdvanced,
		Candidate: "m1", CandidateTree: "t1", StoryTip: "m1", Reason: "cleanup failed", Warnings: []string{"cleanup failed"}}
	for i := 0; i < 3; i++ {
		action := publishStep(t, c, q, contracts.KindMergeTask, stuck)
		assert.Equal(t, contracts.PublishAdvance, action.MergeTask.Phase)
	}
	noWork(t, q)
	view := get(t, c, execution.ID)
	assert.Equal(t, contracts.ParentTaskMerged, view.ParentTasks[0].Status)
	assert.Equal(t, "m1", view.StoryTipSHA)
	assert.Equal(t, 2, view.ParentTasks[0].Merge.Cleanups)
}

// The view the circuit returns does not share the state of the Tasks with
// Subtasks: whoever changes it (or serializes it while the circuit goes on)
// does not touch the circuit.
func TestViewDoesNotShareTheStateOfTheParentTasks(t *testing.T) {
	c, q := setup(t)
	c.SetPublications(&fakePublications{})
	req := parentExecution()
	req.Tasks = req.Tasks[:1]
	execution := firstSubtaskPublished(t, c, q, req)
	require.Equal(t, contracts.ParentTaskMerging, get(t, c, execution.ID).ParentTasks[0].Status)

	view := get(t, c, execution.ID)
	view.ParentTasks[0].Status, view.ParentTasks[0].Tip = "tampered", "x"
	view.ParentTasks[0].Merge.Phase, view.ParentTasks[0].Merge.Cleanups = "tampered", 9
	view.ParentTasks[0].Merge.Candidate = "x"

	again := get(t, c, execution.ID)
	assert.Equal(t, contracts.ParentTaskMerging, again.ParentTasks[0].Status)
	assert.Equal(t, "s1", again.ParentTasks[0].Tip)
	assert.Equal(t, contracts.PublicationPreparing, again.ParentTasks[0].Merge.Phase)
	assert.Zero(t, again.ParentTasks[0].Merge.Cleanups)
	assert.Empty(t, again.ParentTasks[0].Merge.Candidate)
}
