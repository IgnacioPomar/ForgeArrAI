package circuit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"dor/internal/gitname"
	"dor/internal/work"
	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

// The publication of a unit (LifecycleStoryBranchV1) closes its stage: the
// publish_unit step of the flow, or the one the circuit adds after every
// other step of the stage when the flow has none (implicitPublish). It is a
// state machine (ExecutionTaskView.Publication): preparing → checking →
// advancing → done. Prepare squashes the approved tip of the unit into one
// commit on the published tip of the idea, the candidate, and moves
// nothing. The publish_unit gate decides what the candidate needs: the
// evidence of a check that passed on the same tree under the same
// configuration is reused (tree_identical, the usual case, as the squash
// has the tree of the unit), urgency skips the checks (never green) and
// the rest runs again, one tool at a time, in a worktree of the candidate
// (scope publish). A check that fails stops the publication: the idea does
// not move. Advance moves the branch of the idea with compare-and-swap, and
// the unit is done only once the platform recorded the new tip. The branch
// of the idea is held under a lease for the whole publication, which
// serializes it with any other operation on that branch.

// StepPublish is the id of the publish_unit step the circuit adds to the
// unit stage of a task with a branch per idea whose flow has none.
const StepPublish = "publish"

var publishSchema = work.Schema{Required: []string{"outcome"}, Properties: map[string]string{"outcome": "string", "candidate": "string",
	"candidate_tree": "string", "source_tree": "string", "story_tip": "string", "idea_tip": "string", "private_ref": "string", "reason": "string",
	"cleaned": "array", "warnings": "array"}}

// PublishedTask is a publication that ended, as the circuit records it: the
// unit TaskID of ExecutionID moved the branch of the idea StoryBranchID from
// ExpectedTip to Commit, its squash (OutcomePublished), or left it at
// ExpectedTip (OutcomeNoChanges, Commit empty). Its private tip SourceTip
// stays under PrivateRef; its branch TaskBranch is gone.
type PublishedTask struct {
	StoryBranchID string
	ExecutionID   string
	TaskID        string
	TaskBranch    string
	OperationID   string
	Outcome       string
	ExpectedTip   string
	Commit        string
	SourceTip     string
	PrivateRef    string
	// IntoBranch is the branch of the Task a Subtask was published into: the
	// story did not move, and Commit is the new tip of that branch.
	IntoBranch string
}

// Publications serializes and records the publications of units into the
// branches of their ideas. Its methods are called under the mutex of the
// circuit.
type Publications interface {
	// AcquireStoryBranchLease takes, or renews, the lease of the branch of
	// the idea for owner; false when another operation holds it.
	AcquireStoryBranchLease(ctx context.Context, storyBranchID, owner string) (bool, error)
	// ReleaseStoryBranchLease gives the lease back if owner still holds it.
	ReleaseStoryBranchLease(ctx context.Context, storyBranchID, owner string) error
	// RecordTaskPublication records a publication that ended: the new tip
	// of the branch of the idea, with compare-and-swap, and the outcome of
	// the branch of the unit. Recording it again is harmless.
	RecordTaskPublication(ctx context.Context, p PublishedTask) error
	// RecordParentBranch records the branch of a Task split into Subtasks the
	// runner created at the published tip of the story. Recording it again is
	// harmless.
	RecordParentBranch(ctx context.Context, b ParentBranch) error
	// RecordMergeReport stores the merge report of a publication and returns
	// its id: it creates the provisional report of the operation, replaces
	// it while it is provisional, or makes it final and immutable. A final
	// report is not changed by a later one.
	RecordMergeReport(ctx context.Context, r PublicationReport) (string, error)
	// RecordStoryFinalized records that the branch of the idea is ready to
	// integrate at its tip: the tip moves with compare-and-swap only when the
	// task worked on the branch of the idea itself. Recording it again is
	// harmless.
	RecordStoryFinalized(ctx context.Context, f FinalizedStory) error
	// RecordStorySynced records that the target was merged into the branch of
	// the idea: the tip moves from the expected one to the merge commit with
	// compare-and-swap. Recording it again is harmless.
	RecordStorySynced(ctx context.Context, s SyncedStory) error
}

// SyncedStory says that the branch StoryBranchID of ExecutionID moved from
// ExpectedTip to Tip, a merge of the target into it.
type SyncedStory struct {
	StoryBranchID string
	ExecutionID   string
	ExpectedTip   string
	Tip           string
}

// SetPublications sets where the publications of units are serialized and
// recorded. Without it they run without a lease and are only kept in the
// task.
func (c *Circuit) SetPublications(p Publications) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.publications = p
}

// implicitPublish adds to the unit stage of a task with a branch per idea
// and units, when its flow has no publish_unit step, the step that
// publishes each unit after every other step of the stage. A task without
// units works on the branch of the idea itself: it has nothing to publish.
func implicitPublish(req contracts.CreateExecutionRequest, def *workflowdef.Definition) {
	if contracts.EffectiveLifecycle(req.Lifecycle) != contracts.LifecycleStoryBranchV1 || len(req.Tasks) == 0 || len(def.Task) == 0 ||
		slices.ContainsFunc(def.Task, func(s workflowdef.Step) bool { return s.Kind == workflowdef.KindPublishTask }) {
		return
	}
	id := StepPublish
	for n := 2; slices.ContainsFunc(slices.Concat(def.Task, def.Final), func(s workflowdef.Step) bool { return s.ID == id }); n++ {
		id = fmt.Sprintf("%s_%d", StepPublish, n)
	}
	after := make([]string, 0, len(def.Task))
	for _, s := range def.Task {
		after = append(after, s.ID)
	}
	def.Task = append(slices.Clone(def.Task), workflowdef.Step{ID: id, Kind: workflowdef.KindPublishTask, After: after})
}

// publishStep is the publish_unit step of the unit stage, if any.
func (f *flowRun) publishStep() (workflowdef.Step, bool) {
	for _, s := range f.def.Task {
		if s.Kind == workflowdef.KindPublishTask {
			return s, true
		}
	}
	return workflowdef.Step{}, false
}

// pubTask is the unit whose work is published: the current unit or, in the
// final stage of a task with units, the unit of the final stage (the repair
// of the idea). nil before the final stage starts and without a branch per
// idea.
func (t *execution) pubTask() *contracts.ExecutionTaskView {
	if t.view.Flow == nil {
		return nil
	}
	if u := t.task(); u != nil {
		return u
	}
	if t.storyBranches() && t.stage() == workflowdef.StageFinal {
		return t.view.FinalTask
	}
	return nil
}

// publication is the publication in course: that of the unit being published
// (pubTask) or, once its last Subtask is in the branch of its Task, the merge
// of the Task into the story (merging); nil before it starts.
func (t *execution) publication() *contracts.TaskPublication {
	if m := t.merging(); m != nil {
		return m.Merge
	}
	if u := t.pubTask(); u != nil {
		return u.Publication
	}
	return nil
}

// publicationCandidate is the squash of the unit while the publication
// checks it or advances the idea to it: the head of the publish scope. It is
// "" otherwise.
func (t *execution) publicationCandidate() string {
	p := t.publication()
	if p == nil || (p.Phase != contracts.PublicationChecking && p.Phase != contracts.PublicationAdvancing) {
		return ""
	}
	return p.Candidate
}

// candidate is the commit the checks of a gate run on in a worktree apart:
// the squash of a unit while its publication checks it, or the tip of the
// idea while the finalize_idea gate does. It is "" otherwise.
func (t *execution) candidate() string {
	if c := t.publicationCandidate(); c != "" {
		return c
	}
	if f := t.view.Finalization; f != nil && f.Phase == contracts.FinalizationChecking && t.view.Flow != nil && t.stage() == workflowdef.StageFinal {
		return f.Tip
	}
	return ""
}

// closingStep is the step that closes the current stage with a branch per
// idea: publish_unit in the unit stage, finalize_idea in the final one.
func (t *execution) closingStep() (workflowdef.Step, bool) {
	if t.stage() == workflowdef.StageFinal {
		return t.flow.finalizeStep()
	}
	return t.flow.publishStep()
}

// taskComplexities are the complexities of the units of the task ([""]
// without them).
func (t *execution) taskComplexities() []string {
	out := []string{""}
	if len(t.req.Tasks) > 0 {
		out = out[:0]
		for _, u := range t.req.Tasks {
			out = append(out, u.Complexity)
		}
	}
	return out
}

// storyKey names the idea in the hidden refs of the repository: the idea of
// the task or, for a task created without one, the branch of the idea.
func (t *execution) storyKey() string {
	if t.req.StoryID != "" {
		return t.req.StoryID
	}
	return t.view.StoryBranchID
}

// publishOperation is the id of the publication of tip of unit into the
// branch of the idea storyBranchID: publishing the same tip of the same unit
// again is the same operation, with the same squash.
func publishOperation(storyBranchID, task, tip string) string {
	sum := sha256.Sum256([]byte(storyBranchID + "\x00" + task + "\x00" + tip))
	return "PU-" + hex.EncodeToString(sum[:8])
}

// taskTitle is the title of the squash of a unit: the first line of its
// title as it is, or its id when it has none.
func taskTitle(u contracts.ExecutionTaskView) string {
	for _, line := range strings.Split(u.Title, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return u.ID
}

// startPublication starts the publication of the current unit on its head,
// the commit whose evidence closed the stage. Run again after a pause, it
// prepares the same publication again, which finds out what was done.
func (c *Circuit) startPublication(ctx context.Context, t *execution, step workflowdef.Step) error {
	u, source := t.pubTask(), t.view.LastCommit
	pt := t.currentParent()
	if pt != nil && pt.Branch == "" {
		c.stopPublication(ctx, t, step, fmt.Sprintf("Subtask %s cannot be published: the branch of its Task %s was not created", u.ID, pt.ID), "")
		return nil
	}
	if pt != nil && t.lastSubtask() && u.Publication != nil && u.Publication.Phase == contracts.PublicationDone && u.Publication.SourceTip == source {
		// A retry of a merge that stopped: the Subtask is already in the
		// branch of its Task, only the merge is left.
		return c.startMerge(ctx, t, step, pt)
	}
	if u.TaskBranch == "" || source == "" || t.storyTip() == "" {
		c.stopPublication(ctx, t, step, fmt.Sprintf("unit %s cannot be published: the runner did not report its branch, its commit or the branch of the idea", u.ID), "")
		return nil
	}
	p := u.Publication
	if p == nil || p.SourceTip != source {
		op := publishOperation(t.view.StoryBranchID, u.ID, source)
		p = &contracts.TaskPublication{OperationID: op, SourceBranch: u.TaskBranch, SourceTip: source, PrivateRef: gitname.StoryTaskRef(t.storyKey(), op)}
		u.Publication = p
	}
	if p.PrivateRef == "" {
		c.stopPublication(ctx, t, step, fmt.Sprintf("the idea %q cannot name a ref of the repository", t.storyKey()), "")
		return nil
	}
	p.ExpectedTip, p.Reason = t.storyTip(), ""
	if pt != nil {
		p.ExpectedTip = pt.Tip
	}
	u.Status = contracts.TaskPublishing
	t.view.Status = contracts.ExecutionPublishing
	return c.preparePublication(ctx, t, step)
}

// preparePublication queues the prepare phase, under the lease.
func (c *Circuit) preparePublication(ctx context.Context, t *execution, step workflowdef.Step) error {
	if !c.holdStoryBranch(ctx, t, step) {
		return nil
	}
	p := t.publication()
	p.Phase, p.Candidate, p.CandidateTree, p.UrgentSkip = contracts.PublicationPreparing, "", "", false
	p.Preparations++
	_ = c.reportPublication(ctx, t, contracts.MergeOutcomeInProgress, "", false)
	return c.enqueuePublish(ctx, t, step, contracts.PublishPrepare)
}

// holdStoryBranch takes, or renews, the lease of the branch of the idea for
// the publication, and reports whether it holds it. When another operation
// holds it, or it cannot be taken, the publication stops: a retry tries
// again.
func (c *Circuit) holdStoryBranch(ctx context.Context, t *execution, step workflowdef.Step) bool {
	if c.publications == nil {
		return true
	}
	ok, err := c.publications.AcquireStoryBranchLease(ctx, t.view.StoryBranchID, t.publication().OperationID)
	switch {
	case err != nil:
		c.stopPublication(ctx, t, step, fmt.Sprintf("the lease of the branch of the idea %s could not be taken", t.view.Branch), err.Error())
	case !ok:
		c.stopPublication(ctx, t, step, fmt.Sprintf("the branch of the idea %s is held by another operation", t.view.Branch),
			"The publication waits for it to end: retry once it has.")
	}
	return err == nil && ok
}

// releaseStoryBranch gives back the lease of the publication, if any.
func (c *Circuit) releaseStoryBranch(ctx context.Context, t *execution) {
	if p := t.publication(); p != nil && c.publications != nil {
		// A lease left behind expires: the error changes nothing else.
		_ = c.publications.ReleaseStoryBranchLease(ctx, t.view.StoryBranchID, p.OperationID)
	}
}

// enqueuePublish queues a phase of the publication on the runner that holds
// the branches of the task; only a runner that runs publish_unit gets it.
func (c *Circuit) enqueuePublish(ctx context.Context, t *execution, step workflowdef.Step, phase string) error {
	if t.merging() != nil {
		return c.enqueueMerge(ctx, t, step, phase)
	}
	u, p := t.pubTask(), t.publication()
	spec := contracts.PublishTaskSpec{Phase: phase, OperationID: p.OperationID, StoryID: t.req.StoryID, TaskID: u.ID, Title: taskTitle(*u),
		StoryBranch: t.view.Branch, ExpectedTip: p.ExpectedTip, TaskBranch: p.SourceBranch, SourceTip: p.SourceTip, PrivateRef: p.PrivateRef}
	input := p.SourceTip
	if phase == contracts.PublishAdvance {
		spec.Candidate, input = p.Candidate, p.Candidate
	}
	if pt := t.currentParent(); pt != nil {
		spec.IntoBranch, spec.ParentTaskID = pt.Branch, pt.ID
	}
	return c.enqueue(ctx, t, step.ID, contracts.KindPublishTask, input, t.view.OwnerRunner, publishSchema,
		contracts.RunnerAction{PublishTask: &spec}, attempt{phase: phase})
}

// publishDone applies the result of a phase of the publication. Only the
// awaited phase counts.
func (c *Circuit) publishDone(ctx context.Context, t *execution, step workflowdef.Step, ex *attempt, out contracts.PublishTaskOutput) error {
	p := t.publication()
	if p == nil || p.Phase == contracts.PublicationDone || t.latest(step.ID) != ex || t.flowStep(step.ID).Status != string(workflowdef.StepRunning) {
		ex.message = "the publication no longer awaits this phase: result ignored"
		return nil
	}
	switch out.Outcome {
	case contracts.OutcomePrepared:
		if ex.phase != contracts.PublishPrepare || out.Candidate == "" || out.CandidateTree == "" {
			c.stopPublication(ctx, t, step, "the runner reported a prepared publication without its candidate", "")
			return nil
		}
		p.Candidate, p.CandidateTree, p.Phase = out.Candidate, out.CandidateTree, contracts.PublicationChecking
		demand, cand := t.publishDemand(), t.publishCandidate()
		l, _ := workflowdef.ApplyGate(t.ledger(), demand, cand, t.flow.hashes, c.clock())
		t.setLedger(l)
		p.UrgentSkip = workflowdef.GateSkipped(l, demand, cand)
		return c.checkPublication(ctx, t, step)
	case contracts.OutcomePublished:
		if out.Candidate == "" || (ex.phase == contracts.PublishAdvance && out.Candidate != p.Candidate) {
			c.stopPublication(ctx, t, step, fmt.Sprintf("the runner published %q instead of the candidate %s", out.Candidate, shortSHA(p.Candidate)), "")
			return nil
		}
		return c.published(ctx, t, step, out)
	case contracts.OutcomeNoChanges:
		return c.published(ctx, t, step, out)
	case contracts.OutcomeStoryMoved, contracts.OutcomeBlocked:
		c.stopPublication(ctx, t, step, fmt.Sprintf("unit %s was not published into %s", t.pubTask().ID, t.view.Branch), out.Reason)
		return nil
	}
	c.stopPublication(ctx, t, step, fmt.Sprintf("the runner reported the unknown publication outcome %q", out.Outcome), out.Reason)
	return nil
}

// publishDemand is what the publish_unit gate demands of the candidate of
// the current unit. Like the requirements of the unit, a check whose step
// was skipped by its condition is not demanded.
func (t *execution) publishDemand() workflowdef.GateDemand {
	complexities := []string{t.complexity()}
	if t.task() == nil {
		complexities = t.taskComplexities() // the repair of the final stage
	}
	d := workflowdef.GateRequirements(t.flow.def, workflowdef.GatePublishTask, t.req.Risk, complexities, t.view.UrgentSkipPublishChecks, t.publishSafeties()...)
	d.Checks = slices.DeleteFunc(d.Checks, func(r workflowdef.CheckView) bool {
		st := t.flowStep(r.StepID)
		return st != nil && st.Status == string(workflowdef.StepSkipped)
	})
	return d
}

// publishCandidate is the candidate the gate checks.
func (t *execution) publishCandidate() workflowdef.Candidate {
	p := t.publication()
	return workflowdef.Candidate{Unit: t.pubTask().ID, Commit: p.Candidate, Tree: p.CandidateTree}
}

// checkPublication runs the first check the candidate still lacks, in the
// order of the flow, one at a time, and advances the idea once none is
// left.
func (c *Circuit) checkPublication(ctx context.Context, t *execution, publish workflowdef.Step) error {
	_ = c.reportPublication(ctx, t, contracts.MergeOutcomeInProgress, "", false)
	pending := workflowdef.GatePending(t.ledger(), t.publishDemand(), t.publishCandidate(), t.flow.hashes)
	if len(pending) == 0 {
		return c.advancePublication(ctx, t, publish)
	}
	step, ok := t.flow.step(pending[0].StepID)
	if !ok || step.Kind != workflowdef.KindTool {
		c.stopPublication(ctx, t, publish, fmt.Sprintf("check %s of the publish_unit gate is not produced by a tool", pending[0].ID), "")
		return nil
	}
	return c.enqueueTool(ctx, t, step, attempt{})
}

// advancePublication queues the advance of the idea to the candidate, from
// the tip it was prepared on, under the lease.
func (c *Circuit) advancePublication(ctx context.Context, t *execution, step workflowdef.Step) error {
	if !c.holdStoryBranch(ctx, t, step) {
		return nil
	}
	t.publication().Phase = contracts.PublicationAdvancing
	_ = c.reportPublication(ctx, t, contracts.MergeOutcomeInProgress, "", false)
	return c.enqueuePublish(ctx, t, step, contracts.PublishAdvance)
}

// publishChecked applies the result of a check of the gate run on the
// candidate. Only the awaited run counts; one that fails, or that changes
// the candidate, stops the publication without moving the idea.
func (c *Circuit) publishChecked(ctx context.Context, t *execution, step workflowdef.Step, ex *attempt, output json.RawMessage) error {
	var out contracts.ToolOutput
	if err := json.Unmarshal(output, &out); err != nil {
		return err
	}
	ex.outcome = out.Outcome
	passed := out.Outcome == contracts.OutcomeTestsPassed
	diag := ""
	if !passed {
		diag = diagnostics(&out)
	}
	check := t.flow.checks[step.ID]
	verdict := c.recordCheck(t, step, ex, check, passed, diag, out.TargetCommit, out.TargetTree)
	p := t.publication()
	publish, ok := t.closingStep()
	awaited := ok && p != nil && p.Phase == contracts.PublicationChecking && t.view.Status == contracts.ExecutionPublishing && t.latest(step.ID) == ex
	switch {
	case !awaited || verdict == workflowdef.VerdictDuplicate:
		return nil
	case verdict == workflowdef.VerdictRejected:
		// Its evidence went stale while it ran: it runs again.
		return c.checkPublication(ctx, t, publish)
	case out.Commit != "" && out.Commit != out.TargetCommit:
		c.stopPublication(ctx, t, publish, fmt.Sprintf("%s changed the candidate %s of unit %s", step.ID, shortSHA(p.Candidate), t.pubTask().ID),
			fmt.Sprintf("A check of the candidate must not change it: %s committed %s on it.", step.ID, out.Commit))
		return nil
	case !passed:
		why := "failed"
		if out.Outcome != contracts.OutcomeTestsFailed {
			why = "could not run (" + out.Classification + ")"
		}
		c.stopPublication(ctx, t, publish, fmt.Sprintf("check %s %s on the candidate %s of unit %s (its squash on %s)",
			check.ID, why, shortSHA(p.Candidate), t.pubTask().ID, shortSHA(p.ExpectedTip)), diag)
		return nil
	}
	return c.checkPublication(ctx, t, publish)
}

// published ends the publication once the runner moved the idea to the
// candidate (or found nothing to publish): the platform records the new tip
// and the unit is done; if it cannot, the task waits for a person and a
// retry records it.
func (c *Circuit) published(ctx context.Context, t *execution, step workflowdef.Step, out contracts.PublishTaskOutput) error {
	if t.merging() != nil {
		return c.merged(ctx, t, step, out)
	}
	if pt := t.currentParent(); pt != nil {
		return c.publishedInParent(ctx, t, step, pt, out)
	}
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
			Outcome: out.Outcome, ExpectedTip: p.ExpectedTip, SourceTip: p.SourceTip, PrivateRef: p.PrivateRef}
		if out.Outcome == contracts.OutcomePublished {
			rec.Commit = tip
		}
		if err := c.publications.RecordTaskPublication(ctx, rec); err != nil {
			c.stopPublication(ctx, t, step, fmt.Sprintf("unit %s reached %s at %s, but the platform could not record it", u.ID, t.view.Branch, shortSHA(tip)),
				err.Error()+"\nA retry prepares the publication again: it finds the branch of the idea already there and records it.")
			return nil
		}
	}
	if err := c.reportPublication(ctx, t, mergeOutcome(out.Outcome), out.Reason, true); err != nil && c.publications != nil {
		c.stopPublication(ctx, t, step, fmt.Sprintf("unit %s reached %s at %s, but the platform could not record its merge report", u.ID, t.view.Branch, shortSHA(tip)),
			err.Error()+"\nA retry prepares the publication again: it finds the branch of the idea already there and reports it.")
		return nil
	}
	c.releaseStoryBranch(ctx, t)
	p.Phase, p.Outcome, p.Reason = contracts.PublicationDone, out.Outcome, out.Reason
	if out.Outcome == contracts.OutcomePublished {
		u.SquashCommit = tip
	}
	t.view.StoryTipSHA = tip
	switch {
	case out.Outcome == contracts.OutcomePublished && p.CandidateTree != "":
		t.view.StoryTipTree = p.CandidateTree
	case out.Outcome == contracts.OutcomeNoChanges && out.SourceTree != "":
		// A unit that changes nothing leaves the tree of the tip as its own.
		t.view.StoryTipTree = out.SourceTree
	}
	t.view.Events = append(t.view.Events, contracts.ExecutionEvent{At: c.clock(), Kind: contracts.EventPublication, Task: u.ID, StepID: step.ID,
		Reason: reason, OldCommit: p.ExpectedTip, NewCommit: tip})
	if step.Kind == workflowdef.KindFinalizeStory {
		// The repair of the final stage is in the idea: finalize it.
		t.view.LastCommit = tip
		t.carryFinalEvidence(p.SourceTip, tip, t.view.StoryTipTree, c.clock())
		return c.finalizeGate(ctx, t, step)
	}
	t.stepDone(step)
	return c.advance(ctx, t)
}

// stopPublication pauses the task on the publish step, which failed, and
// gives the lease back. Everything of the unit is kept: a retry prepares the
// publication again.
func (c *Circuit) stopPublication(ctx context.Context, t *execution, step workflowdef.Step, message, diagnostics string) {
	c.releaseStoryBranch(ctx, t)
	if p := t.publication(); p != nil {
		p.Reason = message
	}
	_ = c.reportPublication(ctx, t, contracts.MergeOutcomePaused, strings.TrimSpace(message+"\n"+diagnostics), false)
	t.flowStep(step.ID).Status = string(workflowdef.StepFailed)
	t.pause(contracts.ExecutionPause{Reason: contracts.PauseLimit, StepID: step.ID, Message: message + "; human intervention required",
		Diagnostics: diagnostics})
}

// publishing reports whether ex belongs to the publication of a unit: a
// phase of it, or a check of its gate.
func publishing(ex *attempt) bool {
	return ex.kind == contracts.KindPublishTask || ex.kind == contracts.KindMergeTask || ex.scope == workflowdef.ScopePublish
}

// mergeOutcome is the outcome of a merge report for the outcome of a
// publication that ended.
func mergeOutcome(outcome string) string {
	if outcome == contracts.OutcomePublished {
		return contracts.MergeOutcomePublished
	}
	return contracts.MergeOutcomeNoChanges
}

// taskSafety is the risk evaluation pinned in unit i of the task: its
// unit_risk level and the checks the policy requires for it. A unit without
// a snapshot (a legacy one) has an unknown level and no safeguards.
func (t *execution) taskSafety(i int) workflowdef.UnitSafety {
	if i < 0 || i >= len(t.req.Tasks) || t.req.Tasks[i].Selection == nil {
		return workflowdef.UnitSafety{}
	}
	s := t.req.Tasks[i].Selection
	return workflowdef.UnitSafety{Risk: s.Risk.Level, Safeguards: s.RequiredChecks}
}

// taskSafeties are the safeties of every unit of the task, aligned with
// taskComplexities (none without units).
func (t *execution) taskSafeties() []workflowdef.UnitSafety {
	out := make([]workflowdef.UnitSafety, len(t.req.Tasks))
	for i := range out {
		out[i] = t.taskSafety(i)
	}
	return out
}

// currentSafety is the safety of the unit being run (none in the final stage).
func (t *execution) currentSafety() workflowdef.UnitSafety {
	if t.task() == nil {
		return workflowdef.UnitSafety{}
	}
	return t.taskSafety(t.view.CurrentTask)
}

// publishSafeties are the safeties aligned with the complexities of
// publishDemand: the one of the current unit, or every unit's in the final
// stage.
func (t *execution) publishSafeties() []workflowdef.UnitSafety {
	if t.task() == nil {
		return t.taskSafeties()
	}
	return []workflowdef.UnitSafety{t.currentSafety()}
}

// unmetSafeguards are the events, one per unit and safeguard, for the
// safeguards pinned in the selections that no unit check of the flow
// satisfies: with this flow they demand nothing, and the task records it.
func unmetSafeguards(tasks []contracts.ExecutionTask, def workflowdef.Definition, at time.Time) []contracts.ExecutionEvent {
	var out []contracts.ExecutionEvent
	for _, u := range tasks {
		if u.Selection == nil {
			continue
		}
		for _, name := range workflowdef.UnmatchedSafeguards(def, u.Selection.RequiredChecks) {
			out = append(out, contracts.ExecutionEvent{At: at, Kind: contracts.EventSafeguardUnmet, Task: u.ID, CheckID: name,
				Reason: "no unit check of the flow satisfies the safeguard " + name})
		}
	}
	return out
}
