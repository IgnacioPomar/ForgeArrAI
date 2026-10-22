package circuit

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

// The finalization of an idea (LifecycleIdeaBranchV1) closes the final stage:
// the finalize_idea step of the flow, or the one the circuit adds after every
// other step of the stage when the flow has none (implicitFinalize). It
// leaves the idea ready to integrate on its branch; the target branch is not
// touched and nothing is merged.
//
//   - The steps of the final stage work, like a unit, on a branch
//     agent_<timestamp> of their own, in a worktree of their own
//     (TaskView.FinalUnit). Whatever they change is the repair of the idea.
//   - A repair is published into the branch of the idea as one squash commit
//     with the machinery that publishes a unit (publish.go), checked by the
//     publish_unit gate.
//   - The finalize_idea gate then runs on the tip of the idea, in a worktree
//     apart (TaskView.Finalization): the evidence of the same tree and
//     configuration is reused (tree_identical), the checks it still lacks run
//     one tool at a time, and one that fails stops the finalization.
//
// Once the gate holds, the platform records the idea as ready (the branch of
// the idea, at its tip) and the task ends.

// StepFinalize is the id of the finalize_idea step the circuit adds to the
// final stage of a task with a branch per idea whose flow has none.
const StepFinalize = "finalize"

// finalUnitTitle is the title of the squash commit of the repair of the
// final stage.
const finalUnitTitle = "Reparación final de la idea"

// implicitFinalize adds to the final stage of a task with a branch per idea,
// when its flow has no finalize_idea step, the step that finalizes the idea
// after every other step of the stage.
func implicitFinalize(req contracts.CreateTaskRequest, def *workflowdef.Definition) {
	if contracts.EffectiveLifecycle(req.Lifecycle) != contracts.LifecycleIdeaBranchV1 ||
		slices.ContainsFunc(def.Final, func(s workflowdef.Step) bool { return s.Kind == workflowdef.KindFinalizeIdea }) {
		return
	}
	id := StepFinalize
	for n := 2; slices.ContainsFunc(slices.Concat(def.Unit, def.Final), func(s workflowdef.Step) bool { return s.ID == id }); n++ {
		id = fmt.Sprintf("%s_%d", StepFinalize, n)
	}
	after := make([]string, 0, len(def.Final))
	for _, s := range def.Final {
		after = append(after, s.ID)
	}
	def.Final = append(slices.Clone(def.Final), workflowdef.Step{ID: id, Kind: workflowdef.KindFinalizeIdea, After: after})
}

// finalizeStep is the finalize_idea step of the final stage, if any.
func (f *flowRun) finalizeStep() (workflowdef.Step, bool) {
	for _, s := range f.def.Final {
		if s.Kind == workflowdef.KindFinalizeIdea {
			return s, true
		}
	}
	return workflowdef.Step{}, false
}

// enterFinal starts the final stage. With a branch per idea and units, the
// stage gets the unit where its steps work, which starts at the published tip
// of the idea.
func (t *task) enterFinal() {
	t.view.Flow.Stage = string(workflowdef.StageFinal)
	t.view.FinalUnit, t.view.Finalization = nil, nil
	if t.ideaBranches() && len(t.view.Units) > 0 {
		t.view.FinalUnit = &contracts.TaskUnitView{ID: contracts.FinalUnitID, Title: finalUnitTitle, Status: contracts.UnitPending, BaseCommit: t.ideaTip()}
	}
}

// finalized reports whether the idea passed its finalize_idea gate.
func (t *task) finalized() bool {
	f := t.view.Finalization
	return f != nil && f.Phase == contracts.FinalizationDone
}

// repairPending reports whether the steps of the final stage worked on a
// branch of their own that is not published into the idea yet.
func (t *task) repairPending() bool {
	u := t.view.FinalUnit
	return u != nil && u.UnitBranch != "" && (u.Publication == nil || u.Publication.Phase != contracts.PublicationDone)
}

// finalWorkspaceUnit is the unit the runner works in during the final stage:
// the branch of the repair until it is published, a worktree apart for the
// checks of the gate. nil when the stage has neither (a task without units
// works on the branch of the idea itself).
func (t *task) finalWorkspaceUnit() *contracts.WorkspaceUnit {
	candidate := t.candidate()
	u := t.view.FinalUnit
	if u == nil {
		if candidate == "" {
			return nil
		}
		return &contracts.WorkspaceUnit{Index: 1, ID: contracts.FinalUnitID, Candidate: candidate}
	}
	base, branch := u.BaseCommit, u.UnitBranch
	if p := u.Publication; p != nil && p.Phase == contracts.PublicationDone {
		base, branch = t.ideaTip(), ""
	}
	if base == "" {
		base = t.ideaTip()
	}
	return &contracts.WorkspaceUnit{Index: len(t.view.Units) + 1, ID: u.ID, Base: base, Branch: branch, Candidate: candidate}
}

// startFinalization starts the finalize_idea step: the repair, if the steps
// of the final stage left one, is published first; then the gate runs on the
// tip of the idea. Run again after a pause, it picks up where it stopped.
func (c *Circuit) startFinalization(ctx context.Context, t *task, step workflowdef.Step) error {
	if t.repairPending() {
		return c.startPublication(ctx, t, step)
	}
	return c.finalizeGate(ctx, t, step)
}

// finalizeTip is the tip of the idea the gate checks: the published tip, or
// the last commit of a task without units, which works on the branch of the
// idea itself.
func (t *task) finalizeTip() string {
	if len(t.view.Units) == 0 && t.view.LastCommit != "" {
		return t.view.LastCommit
	}
	return t.ideaTip()
}

// finalizeGate applies the finalize_idea gate to the tip of the idea: the
// evidence of the same tree is reused and the checks it still lacks run.
func (c *Circuit) finalizeGate(ctx context.Context, t *task, step workflowdef.Step) error {
	tip := t.finalizeTip()
	if tip == "" {
		c.stopFinalization(ctx, t, step, "the idea cannot be finalized: the runner did not report the branch of the idea", "")
		return nil
	}
	f := &contracts.TaskFinalization{Phase: contracts.FinalizationChecking, Tip: tip}
	if prev := t.view.Finalization; prev != nil {
		f.Runs = prev.Runs
	}
	f.Runs++
	if tip == t.view.IdeaTipSHA {
		f.Tree = t.view.IdeaTipTree
	}
	t.view.Finalization = f
	t.view.LastCommit = tip
	l, _ := workflowdef.ApplyGate(t.ledger(), t.finalizeDemand(), t.finalizeCandidate(), t.flow.hashes, c.clock())
	t.setLedger(l)
	return c.checkFinalization(ctx, t, step)
}

// finalizeDemand is what the finalize_idea gate demands of the tip of the
// idea. Like the requirements of the final stage, a check whose step was
// skipped by its condition is not demanded.
func (t *task) finalizeDemand() workflowdef.GateDemand {
	d := workflowdef.GateRequirements(t.flow.def, workflowdef.GateFinalizeIdea, t.req.Risk, t.unitComplexities(), false, t.unitSafeties()...)
	d.Checks = slices.DeleteFunc(d.Checks, func(r workflowdef.CheckView) bool {
		st := t.flowStep(r.StepID)
		return st != nil && st.Status == string(workflowdef.StepSkipped)
	})
	return d
}

// finalizeCandidate is the candidate the gate checks: the tip of the idea.
func (t *task) finalizeCandidate() workflowdef.Candidate {
	f := t.view.Finalization
	return workflowdef.Candidate{Commit: f.Tip, Tree: f.Tree}
}

// checkFinalization runs the first check the tip of the idea still lacks, in
// the order of the flow, one at a time, in the worktree apart of the
// candidate; once none is left the idea is finalized.
func (c *Circuit) checkFinalization(ctx context.Context, t *task, finalize workflowdef.Step) error {
	pending := workflowdef.GatePending(t.ledger(), t.finalizeDemand(), t.finalizeCandidate(), t.flow.hashes)
	if len(pending) == 0 {
		return c.finalized(ctx, t, finalize)
	}
	step, ok := t.flow.step(pending[0].StepID)
	if !ok || step.Kind != workflowdef.KindTool {
		c.stopFinalization(ctx, t, finalize, fmt.Sprintf("check %s of the finalize_idea gate has no current evidence on the tip %s of the idea and is not produced by a tool, so it cannot run on it",
			pending[0].ID, shortSHA(t.view.Finalization.Tip)), "")
		return nil
	}
	t.view.Status = contracts.TaskTesting
	return c.enqueueTool(ctx, t, step, execution{gate: workflowdef.GateFinalizeIdea})
}

// finalizeChecked applies the result of a check of the gate run on the tip of
// the idea. Only the awaited run counts; one that fails, or that changes the
// tip, stops the finalization.
func (c *Circuit) finalizeChecked(ctx context.Context, t *task, step workflowdef.Step, ex *execution, output json.RawMessage) error {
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
	finalize, ok := t.flow.finalizeStep()
	f := t.view.Finalization
	awaited := ok && f != nil && f.Phase == contracts.FinalizationChecking && t.flowStep(finalize.ID).Status == string(workflowdef.StepRunning) && t.latest(step.ID) == ex
	switch {
	case !awaited || verdict == workflowdef.VerdictDuplicate:
		return nil
	case verdict == workflowdef.VerdictRejected:
		// Its evidence went stale while it ran: it runs again.
		return c.checkFinalization(ctx, t, finalize)
	case out.Commit != "" && out.Commit != out.TargetCommit:
		c.stopFinalization(ctx, t, finalize, fmt.Sprintf("%s changed the tip %s of the idea", step.ID, shortSHA(f.Tip)),
			fmt.Sprintf("A check of the finalize_idea gate must not change the idea: %s committed %s on it.", step.ID, out.Commit))
		return nil
	case !passed:
		why := "failed"
		if out.Outcome != contracts.OutcomeTestsFailed {
			why = "could not run (" + out.Classification + ")"
		}
		c.stopFinalization(ctx, t, finalize, fmt.Sprintf("check %s %s on the tip %s of the idea", check.ID, why, shortSHA(f.Tip)), diag)
		return nil
	}
	return c.checkFinalization(ctx, t, finalize)
}

// finalized ends the finalization once the gate holds: the platform records
// the idea as ready to integrate at its tip and the step is done. If it
// cannot, the task waits for a person and a retry records it.
func (c *Circuit) finalized(ctx context.Context, t *task, step workflowdef.Step) error {
	f := t.view.Finalization
	if c.publications != nil {
		rec := FinalizedIdea{IdeaBranchID: t.view.IdeaBranchID, TaskID: t.view.ID, ExpectedTip: t.view.IdeaTipSHA, Tip: f.Tip}
		if err := c.publications.RecordIdeaFinalized(ctx, rec); err != nil {
			c.stopFinalization(ctx, t, step, fmt.Sprintf("the idea reached %s at %s, but the platform could not record it as ready", t.view.Branch, shortSHA(f.Tip)),
				err.Error()+"\nA retry checks the gate again, which holds, and records it.")
			return nil
		}
	}
	f.Phase, f.Reason = contracts.FinalizationDone, ""
	t.view.IdeaTipSHA, t.view.LastCommit = f.Tip, f.Tip
	t.view.Events = append(t.view.Events, contracts.TaskEvent{At: c.clock(), Kind: contracts.EventFinalization, StepID: step.ID, NewCommit: f.Tip})
	t.stepDone(step)
	return c.advance(ctx, t)
}

// stopFinalization pauses the task on the finalize_idea step, which failed.
// Nothing is lost: the idea stays where it is and a retry runs the gate (and
// a repair not yet published) again.
func (c *Circuit) stopFinalization(ctx context.Context, t *task, step workflowdef.Step, message, diagnostics string) {
	if f := t.view.Finalization; f != nil {
		f.Phase, f.Reason = contracts.FinalizationStopped, message
	}
	t.flowStep(step.ID).Status = string(workflowdef.StepFailed)
	t.pause(contracts.TaskPause{Reason: contracts.PauseLimit, StepID: step.ID, Message: message + "; human intervention required",
		Diagnostics: diagnostics})
}

// carryFinalEvidence moves to the squash commit, whose git tree is the one
// of the tip of the repair it replaces, the evidence of the final scope that
// held on that tip: the squash has the same tree on the same base, so the
// checks (and the reviews, which have no tree of their own) hold on it.
func (t *task) carryFinalEvidence(from, to, tree string, at time.Time) {
	if from == "" || to == "" || from == to {
		return
	}
	l := t.ledger()
	for i := range l.Checks {
		e := &l.Checks[i]
		if e.Scope != workflowdef.ScopeFinal || e.Status != contracts.CheckPassed || e.Commit != from {
			continue
		}
		e.Commit, e.UpdatedAt = to, at
		if tree != "" {
			e.TreeSHA = tree
		}
		for j := range l.Attempts {
			if a := &l.Attempts[j]; a.CheckID == e.CheckID && a.Scope == e.Scope && a.Unit == e.Unit && !a.Superseded {
				a.Superseded, a.StaleReason = true, contracts.ReasonSuperseded
			}
		}
		l.Attempts = append(l.Attempts, contracts.CheckAttempt{CheckEvidence: *e})
		l.Events = append(l.Events, contracts.TaskEvent{At: at, Kind: contracts.EventGate, CheckID: e.CheckID,
			Reason: contracts.ReasonTreeIdentical, OldCommit: from, NewCommit: to})
	}
	t.setLedger(l)
}

// FinalizedIdea is an idea whose finalize_idea gate holds: the branch of the
// idea IdeaBranchID of TaskID is ready to integrate at Tip. ExpectedTip is
// the tip the platform has recorded, which differs only for a task without
// units that worked on the branch of the idea itself.
type FinalizedIdea struct {
	IdeaBranchID string
	TaskID       string
	ExpectedTip  string
	Tip          string
}
