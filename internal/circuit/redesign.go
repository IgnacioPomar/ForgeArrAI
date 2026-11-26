package circuit

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

// A redesign request is answered with one of three decisions: reject
// resumes the session of the agent (see resume); continue and restart
// accept it. An accepted redesign leaves the task AWAITING_PLAN, queuing
// nothing, until the new plan of its idea is approved: then Replan keeps the
// completed units and replaces the rest (continue), or Supersede closes the
// task for a new one (restart). Planning drives both.

// redesignDecision reports whether decision accepts a redesign.
func redesignDecision(decision string) bool {
	return decision == contracts.DecisionContinue || decision == contracts.DecisionRestart
}

// completedTasks is the number of leading units the task finished: those
// before the current one, or every unit in the final stage.
func (t *execution) completedTasks() int {
	if t.view.Flow != nil && t.view.Flow.Stage == string(workflowdef.StageFinal) {
		return len(t.view.Tasks)
	}
	return min(max(t.view.CurrentTask, 0), len(t.view.Tasks))
}

// keptTasks is the number of leading units a continued redesign keeps: the
// completed ones, up to the last whose evidence is current on its commit.
// That is every completed one, as a unit only closes with it, unless the
// configuration of its checks changed since. With a branch per idea every
// completed unit is kept: its squash is published in the branch of the idea,
// where it stays, so the replanned units cannot start before it. The units
// whose evidence is not current are named in the warnings of the replan, and
// the finalize_idea gate checks the idea as a whole.
func (t *execution) keptTasks() int {
	kept := t.completedTasks()
	if t.storyBranches() {
		// The Subtasks of a Task not merged are only in its branch, which a
		// redesign drops.
		return min(kept, t.view.ClosedLeaves())
	}
	for kept > 0 && !t.taskVerified(kept-1) {
		kept--
	}
	return kept
}

// taskVerified reports whether every check unit i requires is current on
// its commit. A check never launched in the unit had its step skipped by
// its condition; a unit closed before the evidence existed has none and
// counts as verified, as it closed green.
func (t *execution) taskVerified(i int) bool {
	u := t.view.Tasks[i]
	if t.flow == nil || !slices.ContainsFunc(t.view.Checks, func(e contracts.CheckEvidence) bool {
		return e.Scope == workflowdef.ScopeUnit && e.Task == u.ID
	}) {
		return true
	}
	for _, r := range workflowdef.Requirements(t.flow.def, workflowdef.ScopeUnit, t.req.Risk, t.req.Tasks[i].Complexity, t.taskSafety(i)) {
		e, ok := workflowdef.FindEvidence(t.view.Checks, r.ID, r.Scope, u.ID)
		if ok && e.Status != contracts.CheckPending && !workflowdef.Current(e, u.Commit, t.flow.hashes[r.ID]) {
			return false
		}
	}
	return true
}

// replanBase is the commit the units after the first kept ones start from:
// the commit of the last kept unit, the last one with current evidence, or
// where the first unit started. With a branch per idea every unit starts
// from the published tip of the idea.
func (t *execution) replanBase(kept int) string {
	if t.storyBranches() {
		return t.storyTip()
	}
	if kept > 0 {
		return t.view.Tasks[kept-1].Commit
	}
	if len(t.view.Tasks) > 0 {
		return t.view.Tasks[0].BaseCommit
	}
	return ""
}

// checkContinue rejects continue on a task with nothing to continue from.
func (t *execution) checkContinue() error {
	if len(t.view.Tasks) == 0 {
		return fmt.Errorf("%w: the task has no units of development to keep: choose %q", ErrInvalid, contracts.DecisionRestart)
	}
	if t.replanBase(t.keptTasks()) == "" {
		return fmt.Errorf("%w: the commit the remaining units would start from is unknown: choose %q", ErrInvalid, contracts.DecisionRestart)
	}
	return nil
}

// awaitPlan accepts the redesign: the task waits for the new plan.
func (t *execution) awaitPlan(decision string) {
	t.view.Status = contracts.ExecutionAwaitingPlan
	t.view.RedesignMode = decision
	t.view.BlockedReason = taskPrefix(t) + fmt.Sprintf("redesign accepted (%s): waiting for the new plan", decision)
}

// changeRedesign records on the pause of the accepted redesign a later choice
// of the person: the agents of what follows must know it.
func (t *execution) changeRedesign(change contracts.ExecutionHumanResponse) {
	for i := len(t.view.PauseHistory) - 1; i >= 0; i-- {
		if p := &t.view.PauseHistory[i]; p.Redesign != nil && p.Response != nil {
			// A copy: the views already given share the old one.
			p.Changes = append(slices.Clone(p.Changes), change)
			return
		}
	}
}

// awaitingPlanResponse applies a response to a task waiting for its new
// plan: continue or restart change the choice, stop ends the task.
func (c *Circuit) awaitingPlanResponse(ctx context.Context, t *execution, resp contracts.ExecutionHumanResponse) (contracts.ExecutionView, error) {
	decision := strings.ToLower(strings.TrimSpace(resp.Decision))
	note := strings.TrimSpace(resp.Note)
	switch {
	case len(resp.Answers) > 0:
		return contracts.ExecutionView{}, fmt.Errorf("%w: the task waits for a new plan: it takes no answers", ErrInvalid)
	case decision == contracts.DecisionContinue:
		if err := t.checkContinue(); err != nil {
			return contracts.ExecutionView{}, err
		}
	case decision == contracts.DecisionRestart, decision == contracts.DecisionStop:
	default:
		return contracts.ExecutionView{}, fmt.Errorf("%w: a task waiting for its new plan takes the decision %q, %q or %q",
			ErrInvalid, contracts.DecisionContinue, contracts.DecisionRestart, contracts.DecisionStop)
	}
	t.view.UpdatedAt = c.clock()
	if decision == contracts.DecisionStop {
		t.view.Status = contracts.ExecutionBlockedHumanStep
		t.view.BlockedReason = taskPrefix(t) + "stopped by a person while waiting for the new plan"
		if note != "" {
			t.view.BlockedReason += ": " + note
		}
		t.failTask()
	} else {
		if decision != t.view.RedesignMode || note != "" {
			t.changeRedesign(contracts.ExecutionHumanResponse{Decision: decision, Note: note})
		}
		t.awaitPlan(decision)
	}
	if err := c.save(ctx, t); err != nil {
		return contracts.ExecutionView{}, err
	}
	return c.viewLocked(ctx, t), nil
}

// Replan continues a task waiting for its new plan (redesign accepted with
// continue) with the approved plan spec and its units: the completed units
// with current evidence and their commits are kept, and the rest are
// replaced, from the unit that requested the redesign on, by the units of
// the plan that are not completed ones (matched by id). The first of them
// starts in a new session on the commit of the last kept unit, to which the
// worktree goes back. A plan without units continues with one unit for the
// rest of the plan.
func (c *Circuit) Replan(ctx context.Context, id, spec string, tasks []contracts.ExecutionTask, said ...contracts.StoryContext) (contracts.ExecutionView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.executions[id]
	if !ok {
		return contracts.ExecutionView{}, ErrNotFound
	}
	if t.view.Status != contracts.ExecutionAwaitingPlan || t.view.RedesignMode != contracts.DecisionContinue {
		return contracts.ExecutionView{}, fmt.Errorf("%w: task %s does not wait for a plan to continue with (%s)", ErrConflict, id, t.view.Status)
	}
	if strings.TrimSpace(spec) == "" {
		return contracts.ExecutionView{}, fmt.Errorf("%w: the new plan is empty", ErrInvalid)
	}
	if err := t.checkContinue(); err != nil {
		return contracts.ExecutionView{}, err
	}
	kept := t.keptTasks()
	base := t.replanBase(kept)
	dropped := t.completedTasks() - kept
	from := ""
	if kept < len(t.view.Tasks) {
		from = t.view.Tasks[kept].ID
	}
	rest, warnings := t.remainingTasks(kept, tasks)
	// The units of the new plan are pinned now; the kept ones keep the
	// snapshot they ran with.
	rest, err := pinSelections(rest, t.flow.def)
	if err != nil {
		return contracts.ExecutionView{}, err
	}
	if dropped > 0 {
		warnings = append(warnings, fmt.Sprintf("%d completed Subtask(s) were only in the branch of their Task, which is not merged: the redesign drops them", dropped))
	}
	if t.storyBranches() {
		for i := range t.view.Tasks[:kept] {
			if !t.taskVerified(i) {
				warnings = append(warnings, fmt.Sprintf("unit %d (%s) is published in the branch of the idea and the configuration of its checks changed since: it stays, and the finalize_idea gate checks the idea again", i+1, t.view.Tasks[i].ID))
			}
		}
	}

	now := c.clock()
	t.view.UpdatedAt = now
	// The evidence of the units replaced, of the final stage and of an
	// integration candidate was produced on code the task goes back from.
	l := t.ledger()
	for _, u := range t.view.Tasks[kept:] {
		l = workflowdef.Invalidate(l, workflowdef.ScopeUnit, u.ID, u.Commit, base, contracts.ReasonReplan, now)
	}
	l = workflowdef.Invalidate(l, workflowdef.ScopeFinal, "", t.view.LastCommit, base, contracts.ReasonReplan, now)
	t.setLedger(workflowdef.Invalidate(l, workflowdef.ScopeIntegration, "", t.view.LastCommit, base, contracts.ReasonReplan, now))
	t.view.IntegrationState, t.view.Integration = nil, nil
	t.req.Spec = spec
	if len(said) > 0 {
		// Planning the redesign may have brought new notes and answers.
		t.req.StoryContext = &said[0]
	}
	t.req.Tasks = append(slices.Clone(t.req.Tasks[:kept]), rest...)
	views := taskViews(t.req.Tasks)
	copy(views, t.view.Tasks[:kept])
	t.view.Tasks = views
	t.resetParents()
	t.view.Replans = append(t.view.Replans, contracts.ExecutionReplan{
		FromTask: from, Kept: kept, Tasks: len(rest), BaseCommit: base, Warnings: warnings, At: now,
	})
	t.view.CurrentTask, t.view.Round = kept, 0
	t.view.LastCommit = base
	t.view.LastHandoff = nil
	if kept > 0 {
		t.view.LastHandoff = t.view.Tasks[kept-1].Handoff
	}
	t.view.Status, t.view.BlockedReason = contracts.ExecutionImplementing, ""
	t.resetStage(workflowdef.StageTask)
	t.resetStage(workflowdef.StageFinal)
	t.view.Flow.Stage = string(workflowdef.StageTask)
	t.view.FinalTask, t.view.Finalization = nil, nil
	if u := t.task(); u != nil {
		u.BaseCommit, u.SessionID = base, newUUID()
		t.view.SessionID = u.SessionID
		t.view.ResetTo = base
	} else {
		t.enterFinal()
	}
	err = c.advance(ctx, t)
	if serr := c.save(ctx, t); err == nil {
		err = serr
	}
	if err != nil {
		return contracts.ExecutionView{}, err
	}
	return c.viewLocked(ctx, t), nil
}

// remainingTasks are the units of the new plan that replace the ones after
// the first kept: those whose id is not the id of a completed unit. The
// warnings name the completed units the plan changes or drops.
func (t *execution) remainingTasks(kept int, tasks []contracts.ExecutionTask) (rest []contracts.ExecutionTask, warnings []string) {
	done := map[string]int{}
	for i, u := range t.view.Tasks[:kept] {
		done[u.ID] = i
	}
	seen := map[string]bool{}
	for _, u := range tasks {
		i, ok := done[u.ID]
		if !ok || u.ID == "" {
			rest = append(rest, u)
			continue
		}
		seen[u.ID] = true
		old := t.req.Tasks[i]
		if normalized(old.Title) != normalized(u.Title) || normalized(old.Spec) != normalized(u.Spec) {
			warnings = append(warnings, fmt.Sprintf("unit %d (%s) is completed and the new plan changes it: its commit is kept as it is", i+1, u.ID))
		}
	}
	for i, u := range t.view.Tasks[:kept] {
		if !seen[u.ID] {
			warnings = append(warnings, fmt.Sprintf("unit %d (%s) is completed and the new plan drops it: its commit is kept", i+1, u.ID))
		}
	}
	if len(tasks) == 0 {
		rest = []contracts.ExecutionTask{{ID: "replan", Title: "Rest of the plan"}}
	}
	return rest, warnings
}

func normalized(s string) string { return strings.Join(strings.Fields(s), " ") }

// Supersede closes a task waiting for its new plan (redesign accepted with
// restart): by is the task that implements the new plan.
func (c *Circuit) Supersede(ctx context.Context, id, by string) (contracts.ExecutionView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.executions[id]
	if !ok {
		return contracts.ExecutionView{}, ErrNotFound
	}
	if t.view.Status != contracts.ExecutionAwaitingPlan {
		return contracts.ExecutionView{}, fmt.Errorf("%w: task %s does not wait for a new plan (%s)", ErrConflict, id, t.view.Status)
	}
	t.view.UpdatedAt = c.clock()
	t.view.Status, t.view.SupersededBy = contracts.ExecutionSuperseded, by
	t.view.BlockedReason = "superseded by " + by + " after a redesign"
	c.cancelReports(ctx, t)
	if err := c.save(ctx, t); err != nil {
		return contracts.ExecutionView{}, err
	}
	return c.viewLocked(ctx, t), nil
}

// resetParents drops the Tasks split into Subtasks that were not merged when
// the plan changed: their branch is not used again (the number of the
// redesign tells it from the one a Task of the same id gets in the new plan).
func (t *execution) resetParents() {
	for i := range t.view.ParentTasks {
		p := &t.view.ParentTasks[i]
		if p.Status == contracts.ParentTaskMerged {
			continue
		}
		gen := p.Generation
		if p.Branch != "" {
			gen++
		}
		*p = contracts.ExecutionParentTask{ID: p.ID, Title: p.Title, Status: contracts.ParentTaskPending, Generation: gen}
	}
}
