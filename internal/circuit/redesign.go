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

// completedUnits is the number of leading units the task finished: those
// before the current one, or every unit in the final stage.
func (t *task) completedUnits() int {
	if t.view.Flow != nil && t.view.Flow.Stage == string(workflowdef.StageFinal) {
		return len(t.view.Units)
	}
	return min(max(t.view.CurrentUnit, 0), len(t.view.Units))
}

// keptUnits is the number of leading units a continued redesign keeps: the
// completed ones, up to the last whose evidence is current on its commit.
// That is every completed one, as a unit only closes with it, unless the
// configuration of its checks changed since. With a branch per idea every
// completed unit is kept: its squash is published in the branch of the idea,
// where it stays, so the replanned units cannot start before it. The units
// whose evidence is not current are named in the warnings of the replan, and
// the finalize_idea gate checks the idea as a whole.
func (t *task) keptUnits() int {
	kept := t.completedUnits()
	if t.ideaBranches() {
		return kept
	}
	for kept > 0 && !t.unitVerified(kept-1) {
		kept--
	}
	return kept
}

// unitVerified reports whether every check unit i requires is current on
// its commit. A check never launched in the unit had its step skipped by
// its condition; a unit closed before the evidence existed has none and
// counts as verified, as it closed green.
func (t *task) unitVerified(i int) bool {
	u := t.view.Units[i]
	if t.flow == nil || !slices.ContainsFunc(t.view.Checks, func(e contracts.CheckEvidence) bool {
		return e.Scope == workflowdef.ScopeUnit && e.Unit == u.ID
	}) {
		return true
	}
	for _, r := range workflowdef.Requirements(t.flow.def, workflowdef.ScopeUnit, t.req.Risk, t.req.Units[i].Complexity, t.unitSafety(i)) {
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
func (t *task) replanBase(kept int) string {
	if t.ideaBranches() {
		return t.ideaTip()
	}
	if kept > 0 {
		return t.view.Units[kept-1].Commit
	}
	if len(t.view.Units) > 0 {
		return t.view.Units[0].BaseCommit
	}
	return ""
}

// checkContinue rejects continue on a task with nothing to continue from.
func (t *task) checkContinue() error {
	if len(t.view.Units) == 0 {
		return fmt.Errorf("%w: the task has no units of development to keep: choose %q", ErrInvalid, contracts.DecisionRestart)
	}
	if t.replanBase(t.keptUnits()) == "" {
		return fmt.Errorf("%w: the commit the remaining units would start from is unknown: choose %q", ErrInvalid, contracts.DecisionRestart)
	}
	return nil
}

// awaitPlan accepts the redesign: the task waits for the new plan.
func (t *task) awaitPlan(decision string) {
	t.view.Status = contracts.TaskAwaitingPlan
	t.view.RedesignMode = decision
	t.view.BlockedReason = unitPrefix(t) + fmt.Sprintf("redesign accepted (%s): waiting for the new plan", decision)
}

// awaitingPlanResponse applies a response to a task waiting for its new
// plan: continue or restart change the choice, stop ends the task.
func (c *Circuit) awaitingPlanResponse(ctx context.Context, t *task, resp contracts.TaskHumanResponse) (contracts.TaskView, error) {
	decision := strings.ToLower(strings.TrimSpace(resp.Decision))
	note := strings.TrimSpace(resp.Note)
	switch {
	case len(resp.Answers) > 0:
		return contracts.TaskView{}, fmt.Errorf("%w: the task waits for a new plan: it takes no answers", ErrInvalid)
	case decision == contracts.DecisionContinue:
		if err := t.checkContinue(); err != nil {
			return contracts.TaskView{}, err
		}
	case decision == contracts.DecisionRestart, decision == contracts.DecisionStop:
	default:
		return contracts.TaskView{}, fmt.Errorf("%w: a task waiting for its new plan takes the decision %q, %q or %q",
			ErrInvalid, contracts.DecisionContinue, contracts.DecisionRestart, contracts.DecisionStop)
	}
	t.view.UpdatedAt = c.clock()
	if decision == contracts.DecisionStop {
		t.view.Status = contracts.TaskBlockedHumanStep
		t.view.BlockedReason = unitPrefix(t) + "stopped by a person while waiting for the new plan"
		if note != "" {
			t.view.BlockedReason += ": " + note
		}
		t.failUnit()
	} else {
		t.awaitPlan(decision)
	}
	if err := c.save(ctx, t); err != nil {
		return contracts.TaskView{}, err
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
func (c *Circuit) Replan(ctx context.Context, id, spec string, units []contracts.TaskUnit) (contracts.TaskView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.tasks[id]
	if !ok {
		return contracts.TaskView{}, ErrNotFound
	}
	if t.view.Status != contracts.TaskAwaitingPlan || t.view.RedesignMode != contracts.DecisionContinue {
		return contracts.TaskView{}, fmt.Errorf("%w: task %s does not wait for a plan to continue with (%s)", ErrConflict, id, t.view.Status)
	}
	if strings.TrimSpace(spec) == "" {
		return contracts.TaskView{}, fmt.Errorf("%w: the new plan is empty", ErrInvalid)
	}
	if err := t.checkContinue(); err != nil {
		return contracts.TaskView{}, err
	}
	kept := t.keptUnits()
	base := t.replanBase(kept)
	from := ""
	if kept < len(t.view.Units) {
		from = t.view.Units[kept].ID
	}
	rest, warnings := t.remainingUnits(kept, units)
	// The units of the new plan are pinned now; the kept ones keep the
	// snapshot they ran with.
	rest, err := pinSelections(rest, t.flow.def)
	if err != nil {
		return contracts.TaskView{}, err
	}
	if t.ideaBranches() {
		for i := range t.view.Units[:kept] {
			if !t.unitVerified(i) {
				warnings = append(warnings, fmt.Sprintf("unit %d (%s) is published in the branch of the idea and the configuration of its checks changed since: it stays, and the finalize_idea gate checks the idea again", i+1, t.view.Units[i].ID))
			}
		}
	}

	now := c.clock()
	t.view.UpdatedAt = now
	// The evidence of the units replaced, of the final stage and of an
	// integration candidate was produced on code the task goes back from.
	l := t.ledger()
	for _, u := range t.view.Units[kept:] {
		l = workflowdef.Invalidate(l, workflowdef.ScopeUnit, u.ID, u.Commit, base, contracts.ReasonReplan, now)
	}
	l = workflowdef.Invalidate(l, workflowdef.ScopeFinal, "", t.view.LastCommit, base, contracts.ReasonReplan, now)
	t.setLedger(workflowdef.Invalidate(l, workflowdef.ScopeIntegration, "", t.view.LastCommit, base, contracts.ReasonReplan, now))
	t.view.IntegrationState, t.view.Integration = nil, nil
	t.req.Spec = spec
	t.req.Units = append(slices.Clone(t.req.Units[:kept]), rest...)
	views := unitViews(t.req.Units)
	copy(views, t.view.Units[:kept])
	t.view.Units = views
	t.view.Replans = append(t.view.Replans, contracts.TaskReplan{
		FromUnit: from, Kept: kept, Units: len(rest), BaseCommit: base, Warnings: warnings, At: now,
	})
	t.view.CurrentUnit, t.view.Round = kept, 0
	t.view.LastCommit = base
	t.view.LastHandoff = nil
	if kept > 0 {
		t.view.LastHandoff = t.view.Units[kept-1].Handoff
	}
	t.view.Status, t.view.BlockedReason = contracts.TaskImplementing, ""
	t.resetStage(workflowdef.StageUnit)
	t.resetStage(workflowdef.StageFinal)
	t.view.Flow.Stage = string(workflowdef.StageUnit)
	t.view.FinalUnit, t.view.Finalization = nil, nil
	if u := t.unit(); u != nil {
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
		return contracts.TaskView{}, err
	}
	return c.viewLocked(ctx, t), nil
}

// remainingUnits are the units of the new plan that replace the ones after
// the first kept: those whose id is not the id of a completed unit. The
// warnings name the completed units the plan changes or drops.
func (t *task) remainingUnits(kept int, units []contracts.TaskUnit) (rest []contracts.TaskUnit, warnings []string) {
	done := map[string]int{}
	for i, u := range t.view.Units[:kept] {
		done[u.ID] = i
	}
	seen := map[string]bool{}
	for _, u := range units {
		i, ok := done[u.ID]
		if !ok || u.ID == "" {
			rest = append(rest, u)
			continue
		}
		seen[u.ID] = true
		old := t.req.Units[i]
		if normalized(old.Title) != normalized(u.Title) || normalized(old.Spec) != normalized(u.Spec) {
			warnings = append(warnings, fmt.Sprintf("unit %d (%s) is completed and the new plan changes it: its commit is kept as it is", i+1, u.ID))
		}
	}
	for i, u := range t.view.Units[:kept] {
		if !seen[u.ID] {
			warnings = append(warnings, fmt.Sprintf("unit %d (%s) is completed and the new plan drops it: its commit is kept", i+1, u.ID))
		}
	}
	if len(units) == 0 {
		rest = []contracts.TaskUnit{{ID: "replan", Title: "Rest of the plan"}}
	}
	return rest, warnings
}

func normalized(s string) string { return strings.Join(strings.Fields(s), " ") }

// Supersede closes a task waiting for its new plan (redesign accepted with
// restart): by is the task that implements the new plan.
func (c *Circuit) Supersede(ctx context.Context, id, by string) (contracts.TaskView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.tasks[id]
	if !ok {
		return contracts.TaskView{}, ErrNotFound
	}
	if t.view.Status != contracts.TaskAwaitingPlan {
		return contracts.TaskView{}, fmt.Errorf("%w: task %s does not wait for a new plan (%s)", ErrConflict, id, t.view.Status)
	}
	t.view.UpdatedAt = c.clock()
	t.view.Status, t.view.SupersededBy = contracts.TaskSuperseded, by
	t.view.BlockedReason = "superseded by " + by + " after a redesign"
	if err := c.save(ctx, t); err != nil {
		return contracts.TaskView{}, err
	}
	return c.viewLocked(ctx, t), nil
}
