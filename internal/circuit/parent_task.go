package circuit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"dor/internal/gitname"
	"dor/internal/work"
	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

// A Task split into Subtasks (ExecutionTaskView.ParentTaskID) runs on a
// branch of its own, <branch of the story>-task-<id>, that the circuit asks
// the runner to create before the first Subtask starts (create_task_branch,
// at the published tip of the story). Each Subtask starts at the tip of that
// branch and is published into it with the same state machine as a Task
// without Subtasks, but the story does not move. After the last Subtask the
// publication of the Task goes on: merge_task, a merge --no-ff of the branch
// into the story that is again prepared, checked by the publish_task gate on
// the merged tree (the evidence of the tree of the branch is reused when the
// trees are equal) and advanced with compare-and-swap, under the lease of
// the story. Only then is the last Subtask done and the Task merged.

var (
	createBranchSchema = work.Schema{Required: []string{"outcome"}, Properties: map[string]string{"outcome": "string", "branch": "string",
		"base_sha": "string", "tip": "string", "story_tip": "string", "reason": "string"}}
	mergeSchema = work.Schema{Required: []string{"outcome"}, Properties: map[string]string{"outcome": "string", "checkpoint": "string", "candidate": "string",
		"candidate_tree": "string", "source_tree": "string", "story_tip": "string", "private_ref": "string", "reason": "string", "conflicts": "array",
		"cleaned": "array", "warnings": "array"}}
)

// maxMergeCleanups is how many times (TaskPublication.Cleanups counts them) the circuit repeats the advance of a
// merge whose story already moved, to finish the cleanup of the branch of the
// Task. The merge is recorded either way.
const maxMergeCleanups = 2

// parentOf is the entry of the Task the leaf u is a Subtask of, created when
// the first of its Subtasks is reached; nil for a leaf that is not a Subtask
// or in a task without a branch per story.
func (t *execution) parentOf(u *contracts.ExecutionTaskView) *contracts.ExecutionParentTask {
	if u == nil || u.ParentTaskID == "" || !t.storyBranches() {
		return nil
	}
	if p := t.view.ParentTask(u.ParentTaskID); p != nil {
		return p
	}
	title := u.ParentTaskID
	for _, r := range t.req.Tasks {
		if r.ParentTaskID == u.ParentTaskID && r.ParentTitle != "" {
			title = r.ParentTitle
			break
		}
	}
	t.view.ParentTasks = append(t.view.ParentTasks, contracts.ExecutionParentTask{ID: u.ParentTaskID, Title: title, Status: contracts.ParentTaskPending})
	return &t.view.ParentTasks[len(t.view.ParentTasks)-1]
}

// currentParent is the Task of the current leaf when it is a Subtask.
func (t *execution) currentParent() *contracts.ExecutionParentTask {
	return t.parentOf(t.task())
}

// lastSubtask reports whether the current leaf is the last Subtask of its
// Task.
func (t *execution) lastSubtask() bool {
	u := t.task()
	if u == nil || u.ParentTaskID == "" {
		return false
	}
	next := t.view.CurrentTask + 1
	return next >= len(t.view.Tasks) || t.view.Tasks[next].ParentTaskID != u.ParentTaskID
}

// branchID is the id of the Task in the repository: its own, or with the
// number of the redesign that dropped an earlier branch of the same id.
func branchID(p *contracts.ExecutionParentTask) string {
	if p.Generation == 0 {
		return p.ID
	}
	return fmt.Sprintf("%s-r%d", p.ID, p.Generation)
}

// merging is the Task whose merge into the story is the publication in
// course: the Task of the current Subtask once its last one is published.
func (t *execution) merging() *contracts.ExecutionParentTask {
	if p := t.currentParent(); p != nil && p.Merge != nil && p.Status == contracts.ParentTaskMerging {
		return p
	}
	return nil
}

// parentOperation is the id of an operation on the branch of a Task at a tip:
// the same tip of the same Task is the same operation, with the same merge.
func parentOperation(prefix, storyBranchID, task, tip string) string {
	sum := sha256.Sum256([]byte(storyBranchID + "\x00" + task + "\x00" + tip))
	return prefix + "-" + hex.EncodeToString(sum[:8])
}

// startParentBranch asks the runner to create the branch of the Task of the
// current Subtask when it has none, instead of starting step. It reports
// whether it did: the step runs once the branch is recorded.
func (c *Circuit) startParentBranch(ctx context.Context, t *execution, step workflowdef.Step) (bool, error) {
	p := t.currentParent()
	if p == nil || p.Branch != "" || t.stage() != workflowdef.StageTask {
		return false, nil
	}
	st := t.flowStep(step.ID)
	name := gitname.TaskBranchName(t.view.Branch, branchID(p))
	if name == "" {
		st.Status = string(workflowdef.StepFailed)
		t.pause(contracts.ExecutionPause{Reason: contracts.PauseLimit, StepID: step.ID,
			Message: fmt.Sprintf("the Task %s cannot get a branch name from %q; human intervention required", p.ID, t.view.Branch)})
		return true, nil
	}
	st.Status = string(workflowdef.StepRunning)
	p.Status = contracts.ParentTaskCreating
	t.view.Status = contracts.ExecutionImplementing
	spec := contracts.CreateTaskBranchSpec{OperationID: parentOperation("TB", t.view.StoryBranchID, branchID(p), t.storyTip()), StoryID: t.req.StoryID,
		TaskID: branchID(p), StoryBranch: t.view.Branch, ExpectedTip: t.storyTip(), Branch: name}
	return true, c.enqueue(ctx, t, step.ID, contracts.KindCreateTaskBranch, t.storyTip(), t.view.OwnerRunner, createBranchSchema,
		contracts.RunnerAction{CreateTaskBranch: &spec}, attempt{})
}

// parentBranchDone applies the result of create_task_branch: the branch is
// recorded and the step that waited for it runs.
func (c *Circuit) parentBranchDone(ctx context.Context, t *execution, step workflowdef.Step, ex *attempt, runnerID string, out contracts.CreateTaskBranchOutput) error {
	p := t.currentParent()
	if p == nil || p.Status != contracts.ParentTaskCreating || t.latest(step.ID) != ex {
		ex.message = "the branch of the Task is no longer awaited: result ignored"
		return nil
	}
	if err := c.storyBranchCreated(ctx, t, out.StoryBranch); err != nil {
		return err
	}
	if t.view.OwnerRunner == "" {
		t.view.OwnerRunner = runnerID
	}
	if out.Outcome != contracts.OutcomeCreated || out.Branch == "" || out.BaseSHA == "" {
		msg := fmt.Sprintf("the branch of the Task %s was not created (%s)", p.ID, out.Outcome)
		p.Status = contracts.ParentTaskPending
		t.flowStep(step.ID).Status = string(workflowdef.StepFailed)
		t.pause(contracts.ExecutionPause{Reason: contracts.PauseLimit, StepID: step.ID, Message: msg + "; human intervention required", Diagnostics: out.Reason})
		return nil
	}
	if c.publications != nil {
		rec := ParentBranch{StoryBranchID: t.view.StoryBranchID, ExecutionID: t.view.ID, TaskID: branchID(p), Name: out.Branch, BaseSHA: out.BaseSHA}
		if err := c.publications.RecordParentBranch(ctx, rec); err != nil {
			return fmt.Errorf("record the branch %s of the Task %s: %w", out.Branch, p.ID, err)
		}
	}
	p.Branch, p.BaseSHA, p.Tip, p.Status = out.Branch, out.BaseSHA, out.BaseSHA, contracts.ParentTaskOpen
	if out.Tip != "" {
		p.Tip = out.Tip
	}
	u := t.task()
	u.BaseCommit = p.Tip
	t.flowStep(step.ID).Status = string(workflowdef.StepPending)
	return c.advance(ctx, t)
}

// startMerge goes on with the publication of the last Subtask: the merge of
// the branch of its Task into the story, prepared under the lease of the
// story.
func (c *Circuit) startMerge(ctx context.Context, t *execution, step workflowdef.Step, p *contracts.ExecutionParentTask) error {
	if t.storyTip() == "" {
		c.stopPublication(ctx, t, step, fmt.Sprintf("the Task %s cannot be merged: the branch of the story is not known", p.ID), "")
		return nil
	}
	op := parentOperation("MT", t.view.StoryBranchID, branchID(p), p.Tip)
	ref := gitname.StoryTaskRef(t.storyKey(), op)
	if ref == "" {
		c.stopPublication(ctx, t, step, fmt.Sprintf("the story %q cannot name a ref of the repository", t.storyKey()), "")
		return nil
	}
	p.Status = contracts.ParentTaskMerging
	if p.Merge == nil || p.Merge.OperationID != op {
		p.Merge = &contracts.TaskPublication{OperationID: op, SourceBranch: p.Branch, SourceTip: p.Tip, PrivateRef: ref}
	}
	p.Merge.ExpectedTip, p.Merge.Reason = t.storyTip(), ""
	p.Merge.Cleanups = 0
	t.task().Status = contracts.TaskPublishing
	t.view.Status = contracts.ExecutionPublishing
	return c.preparePublication(ctx, t, step)
}

// enqueueMerge queues a phase of the merge of the Task into the story.
func (c *Circuit) enqueueMerge(ctx context.Context, t *execution, step workflowdef.Step, phase string) error {
	pt, p := t.merging(), t.publication()
	spec := contracts.MergeTaskSpec{Phase: phase, OperationID: p.OperationID, StoryID: t.req.StoryID, TaskID: branchID(pt), Title: parentTitle(pt),
		StoryBranch: t.view.Branch, ExpectedTip: p.ExpectedTip, TaskBranch: p.SourceBranch, SourceTip: p.SourceTip, PrivateRef: p.PrivateRef}
	input := p.SourceTip
	if phase == contracts.PublishAdvance {
		spec.Candidate, input = p.Candidate, p.Candidate
	}
	return c.enqueue(ctx, t, step.ID, contracts.KindMergeTask, input, t.view.OwnerRunner, mergeSchema,
		contracts.RunnerAction{MergeTask: &spec}, attempt{phase: phase})
}

// parentTitle is the title of the merge commit of a Task: the first line of
// its title, or its id.
func parentTitle(p *contracts.ExecutionParentTask) string {
	for _, line := range strings.Split(p.Title, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return p.ID
}

// mergeDone applies the result of a phase of the merge of a Task. It is read
// as the result of a publication: merged is published, and a merge in
// conflict stops it without moving the story. A merge whose story moved but
// whose cleanup failed is recorded and its advance repeated (to finish the
// cleanup) up to maxMergeCleanups times.
func (c *Circuit) mergeDone(ctx context.Context, t *execution, step workflowdef.Step, ex *attempt, out contracts.MergeTaskOutput) error {
	p := t.publication()
	if p == nil || t.merging() == nil || p.Phase == contracts.PublicationDone || t.latest(step.ID) != ex || t.flowStep(step.ID).Status != string(workflowdef.StepRunning) {
		ex.message = "the merge no longer awaits this phase: result ignored"
		return nil
	}
	if out.Outcome == contracts.OutcomeConflicts {
		files := make([]string, 0, len(out.Conflicts))
		for _, cf := range out.Conflicts {
			files = append(files, cf.Path)
		}
		c.stopPublication(ctx, t, step, fmt.Sprintf("the Task %s conflicts with %s; nothing moved", t.merging().ID, t.view.Branch), strings.TrimSpace(out.Reason+"\n"+strings.Join(files, "\n")))
		return nil
	}
	po := contracts.PublishTaskOutput{Outcome: out.Outcome, Candidate: out.Candidate, CandidateTree: out.CandidateTree, SourceTree: out.SourceTree,
		StoryTip: out.StoryTip, PrivateRef: out.PrivateRef, Reason: out.Reason, Cleaned: out.Cleaned, Warnings: out.Warnings}
	if out.Outcome != contracts.OutcomeMerged {
		return c.publishDone(ctx, t, step, ex, po)
	}
	po.Outcome = contracts.OutcomePublished
	if out.Checkpoint != contracts.CheckpointCompleted && p.Cleanups < maxMergeCleanups {
		// The story is at the merge; the branch of the Task is still there.
		// Record it and repeat the advance, which only cleans up.
		if err := c.recordMerge(ctx, t, step, po); err != nil {
			return nil
		}
		p.Cleanups++
		p.Candidate, p.Phase = out.Candidate, contracts.PublicationAdvancing
		return c.enqueueMerge(ctx, t, step, contracts.PublishAdvance)
	}
	return c.publishDone(ctx, t, step, ex, po)
}

// recordMerge records on the platform that the story moved to the merge of
// the Task.
func (c *Circuit) recordMerge(ctx context.Context, t *execution, step workflowdef.Step, out contracts.PublishTaskOutput) error {
	pt, p := t.merging(), t.publication()
	if c.publications == nil || out.Candidate == "" {
		return nil
	}
	rec := PublishedTask{StoryBranchID: t.view.StoryBranchID, ExecutionID: t.view.ID, TaskID: branchID(pt), TaskBranch: p.SourceBranch, OperationID: p.OperationID,
		Outcome: contracts.OutcomePublished, ExpectedTip: p.ExpectedTip, Commit: out.Candidate, SourceTip: p.SourceTip, PrivateRef: p.PrivateRef}
	if err := c.publications.RecordTaskPublication(ctx, rec); err != nil {
		c.stopPublication(ctx, t, step, fmt.Sprintf("the Task %s reached %s at %s, but the platform could not record it", pt.ID, t.view.Branch, shortSHA(out.Candidate)),
			err.Error()+"\nA retry merges again: it finds the branch of the story already there and records it.")
		return err
	}
	return nil
}

// merged ends the merge of the Task once the story is at the merge commit (or
// the Task changed nothing): the story and the Task are updated and the last
// Subtask is done.
func (c *Circuit) merged(ctx context.Context, t *execution, step workflowdef.Step, out contracts.PublishTaskOutput) error {
	pt, p := t.merging(), t.publication()
	u := t.task()
	tip, reason := p.ExpectedTip, contracts.ReasonNoChanges
	if out.Outcome == contracts.OutcomePublished {
		p.Candidate, tip, reason = out.Candidate, out.Candidate, contracts.ReasonPublished
		if out.CandidateTree != "" {
			p.CandidateTree = out.CandidateTree
		}
		if err := c.recordMerge(ctx, t, step, out); err != nil {
			return nil
		}
	} else if c.publications != nil {
		rec := PublishedTask{StoryBranchID: t.view.StoryBranchID, ExecutionID: t.view.ID, TaskID: branchID(pt), TaskBranch: p.SourceBranch, OperationID: p.OperationID,
			Outcome: out.Outcome, ExpectedTip: p.ExpectedTip, SourceTip: p.SourceTip, PrivateRef: p.PrivateRef}
		if err := c.publications.RecordTaskPublication(ctx, rec); err != nil {
			c.stopPublication(ctx, t, step, fmt.Sprintf("the Task %s changed nothing, but the platform could not record it", pt.ID), err.Error())
			return nil
		}
	}
	if err := c.reportPublication(ctx, t, mergeOutcome(out.Outcome), out.Reason, true); err != nil && c.publications != nil {
		c.stopPublication(ctx, t, step, fmt.Sprintf("the Task %s reached %s at %s, but the platform could not record its merge report", pt.ID, t.view.Branch, shortSHA(tip)),
			err.Error()+"\nA retry merges again: it finds the branch of the story already there and reports it.")
		return nil
	}
	c.releaseStoryBranch(ctx, t)
	p.Phase, p.Outcome, p.Reason = contracts.PublicationDone, out.Outcome, out.Reason
	pt.Status = contracts.ParentTaskMerged
	if out.Outcome == contracts.OutcomePublished {
		pt.MergeCommit = tip
		u.SquashCommit = tip
	}
	t.view.StoryTipSHA = tip
	switch {
	case out.Outcome == contracts.OutcomePublished && p.CandidateTree != "":
		t.view.StoryTipTree = p.CandidateTree
	case out.Outcome == contracts.OutcomeNoChanges && out.SourceTree != "":
		t.view.StoryTipTree = out.SourceTree
	}
	t.view.Events = append(t.view.Events, contracts.ExecutionEvent{At: c.clock(), Kind: contracts.EventPublication, Task: pt.ID, StepID: step.ID,
		Reason: reason, OldCommit: p.ExpectedTip, NewCommit: tip})
	c.startReport(ctx, t, pt)
	t.stepDone(step)
	return c.advance(ctx, t)
}

// publishedInParent ends the publication of a Subtask into the branch of its
// Task: the Task moves to the squash, the story does not. After the last
// Subtask the merge of the Task goes on.
func (c *Circuit) publishedInParent(ctx context.Context, t *execution, step workflowdef.Step, pt *contracts.ExecutionParentTask, out contracts.PublishTaskOutput) error {
	u, p := t.pubTask(), t.publication()
	tip, reason := p.ExpectedTip, contracts.ReasonNoChanges
	if out.Outcome == contracts.OutcomePublished {
		p.Candidate, tip, reason = out.Candidate, out.Candidate, contracts.ReasonPublished
		if out.CandidateTree != "" {
			p.CandidateTree = out.CandidateTree
		}
	}
	if c.publications != nil {
		rec := PublishedTask{StoryBranchID: t.view.StoryBranchID, ExecutionID: t.view.ID, TaskID: u.ID, TaskBranch: p.SourceBranch, OperationID: p.OperationID,
			Outcome: out.Outcome, ExpectedTip: p.ExpectedTip, SourceTip: p.SourceTip, PrivateRef: p.PrivateRef, IntoBranch: pt.Branch}
		if out.Outcome == contracts.OutcomePublished {
			rec.Commit = tip
		}
		if err := c.publications.RecordTaskPublication(ctx, rec); err != nil {
			c.stopPublication(ctx, t, step, fmt.Sprintf("Subtask %s reached %s at %s, but the platform could not record it", u.ID, pt.Branch, shortSHA(tip)),
				err.Error()+"\nA retry prepares the publication again: it finds the branch already there and records it.")
			return nil
		}
	}
	if err := c.reportPublication(ctx, t, mergeOutcome(out.Outcome), out.Reason, true); err != nil && c.publications != nil {
		c.stopPublication(ctx, t, step, fmt.Sprintf("Subtask %s reached %s at %s, but the platform could not record its merge report", u.ID, pt.Branch, shortSHA(tip)),
			err.Error()+"\nA retry prepares the publication again: it finds the branch already there and reports it.")
		return nil
	}
	c.releaseStoryBranch(ctx, t)
	p.Phase, p.Outcome, p.Reason = contracts.PublicationDone, out.Outcome, out.Reason
	if out.Outcome == contracts.OutcomePublished {
		u.SquashCommit = tip
		pt.Tip = tip
		if p.CandidateTree != "" {
			pt.TipTree = p.CandidateTree
		}
	}
	t.view.Events = append(t.view.Events, contracts.ExecutionEvent{At: c.clock(), Kind: contracts.EventPublication, Task: u.ID, StepID: step.ID,
		Reason: reason, OldCommit: p.ExpectedTip, NewCommit: tip})
	if t.lastSubtask() {
		return c.startMerge(ctx, t, step, pt)
	}
	t.stepDone(step)
	return c.advance(ctx, t)
}

// ParentBranch is the branch of a Task split into Subtasks, as the runner
// created it: Name, at BaseSHA, the published tip of the story.
type ParentBranch struct {
	StoryBranchID string
	ExecutionID   string
	TaskID        string
	Name          string
	BaseSHA       string
}
