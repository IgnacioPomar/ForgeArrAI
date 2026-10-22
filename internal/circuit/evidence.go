package circuit

import (
	"context"
	"fmt"
	"slices"
	"time"

	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

// The evidence of a task (contract checks/v1) lives in its view: the
// current evidence of every check per scope and unit, every result received
// and the events that changed them. The workflow package decides; the
// functions below apply its decisions to the task. No decision reads
// GreenCommit: it is derived from the evidence.

func (t *task) ledger() workflowdef.Ledger {
	return workflowdef.Ledger{Checks: t.view.Checks, Attempts: t.view.CheckAttempts, Events: t.view.Events}
}

func (t *task) setLedger(l workflowdef.Ledger) {
	t.view.Checks, t.view.CheckAttempts, t.view.Events = l.Checks, l.Attempts, l.Events
}

// scope is the scope of the checks of the current stage: the publish scope
// while the publication of the unit (or of the repair of the final stage)
// checks its candidate or advances the idea to it; in the final stage, the
// integration scope once the integration rebased the delivery its evidence
// is on.
func (t *task) scope() string {
	if t.publicationCandidate() != "" {
		return workflowdef.ScopePublish
	}
	if t.stage() != workflowdef.StageFinal {
		return workflowdef.ScopeUnit
	}
	if in := t.view.IntegrationState; in != nil && in.Commit != "" && t.head() != in.Commit {
		return workflowdef.ScopeIntegration
	}
	return workflowdef.ScopeFinal
}

// checkingCandidate reports whether the integrate step runs, or the
// publication of a unit checks its candidate: they run the checks the
// candidate lacks themselves, so nothing of the stage opens again meanwhile.
func (t *task) checkingCandidate() bool {
	if t.candidate() != "" {
		return true
	}
	in := t.view.IntegrationState
	return t.stage() == workflowdef.StageFinal && in != nil && in.Phase != contracts.IntegrationDone
}

// unitKey is the unit the evidence of the current stage is kept under: the
// id of the current unit; "" without units and in the final stage, except
// for the publish scope of the repair of the final stage (FinalUnitID).
func (t *task) unitKey() string {
	if u := t.unit(); u != nil {
		return u.ID
	}
	if t.publicationCandidate() != "" {
		return t.pubUnit().ID
	}
	return ""
}

// complexity is the one of the current unit; "" without units and in the
// final stage.
func (t *task) complexity() string {
	if t.unit() == nil {
		return ""
	}
	return t.req.Units[t.view.CurrentUnit].Complexity
}

// head is the commit the checks verify: the latest delivery, the candidate
// of the publication of the unit while it is checked, or the base ref a
// command-only task runs its command on.
func (t *task) head() string {
	if t.req.Spec == "" {
		return t.view.BaseRef
	}
	if c := t.candidate(); c != "" {
		return c
	}
	return t.view.LastCommit
}

// requirements are the checks the current scope requires for the risk of
// the task and the complexity of the unit (of every unit, on an integration
// candidate). A check whose step was skipped by its condition is not
// required on this head: only a v2 test step under a "when" can be, as a v3
// one runs whenever its check is required.
func (t *task) requirements() []workflowdef.CheckView {
	reqs := workflowdef.Requirements(t.flow.def, t.scope(), t.req.Risk, t.complexity(), t.currentSafety())
	if t.scope() == workflowdef.ScopeIntegration {
		complexities := []string{""}
		if len(t.req.Units) > 0 {
			complexities = complexities[:0]
			for _, u := range t.req.Units {
				complexities = append(complexities, u.Complexity)
			}
		}
		reqs = workflowdef.IntegrationRequirements(t.flow.def, t.req.Risk, complexities, t.unitSafeties()...)
	}
	var out []workflowdef.CheckView
	for _, r := range reqs {
		if st := t.flowStep(r.StepID); st != nil && st.Status == string(workflowdef.StepSkipped) {
			continue
		}
		out = append(out, r)
	}
	return out
}

// pendingChecks are the required checks of the current scope without
// current evidence on the head.
func (t *task) pendingChecks() []workflowdef.CheckView {
	return workflowdef.Pending(t.requirements(), t.view.Checks, t.unitKey(), t.head(), t.flow.hashes)
}

// blockOnPending blocks the task when a check the current scope requires
// has no current evidence on the head, and reports whether it did.
func (t *task) blockOnPending() bool {
	pending := t.pendingChecks()
	if len(pending) == 0 {
		return false
	}
	t.view.Status = contracts.TaskBlockedExecutionError
	t.view.BlockedReason = unitPrefix(t) + fmt.Sprintf("check %s pending on %s", pending[0].ID, t.head())
	t.failUnit()
	return true
}

// greenCommit is the head when the policy of the task has tests, every
// check the current scope requires is current on it, and so is at least one
// required test (of this scope, or of the last unit in the final stage).
func (t *task) greenCommit() string {
	head := t.head()
	if head == "" || t.flow.def.PolicyOf() == workflowdef.PolicyUntested || len(t.pendingChecks()) > 0 {
		return ""
	}
	for _, e := range t.view.Checks {
		if e.Required && e.Type != workflowdef.CheckReview && workflowdef.Current(e, head, t.flow.hashes[e.CheckID]) {
			return head
		}
	}
	return ""
}

// derive updates GreenCommit from the evidence. A task recorded before the
// evidence existed keeps it as it was.
func (t *task) derive() {
	if t.flow == nil || t.view.Flow == nil || t.view.ChecksVersion == "" {
		return
	}
	t.view.GreenCommit = t.greenCommit()
}

// seed adds the evidence of the checks of the current scope that have none
// yet: pending when required, not_required otherwise.
func (t *task) seed(at time.Time) {
	t.setLedger(workflowdef.Seed(t.ledger(), t.flow.def, t.scope(), t.unitKey(), t.req.Risk, t.complexity(), at, t.currentSafety()))
}

// codeChanged is the single point where the code of the task moves, from
// old to new, by stepID: a delivery, a tool that commits. The evidence of
// the current scope produced on another commit goes stale; the steps of the
// stage that produce a check, and the human steps approved on another
// commit, open again to run on new, and Evaluate schedules them after their
// dependencies. A step that only modifies code (a formatter, a cleaner) is
// not reopened: its pass is done. While the integrate step runs (a rebase
// of the delivery), nothing opens again: it checks its candidate itself.
func (t *task) codeChanged(stepID, old, new, reason string, at time.Time) {
	t.view.LastCommit = new
	if u := t.unit(); u != nil {
		u.Commit = new
	}
	unit := t.unitKey()
	t.view.Events = append(t.view.Events, contracts.TaskEvent{At: at, Kind: contracts.EventTransition, Unit: unit, StepID: stepID,
		Reason: reason, OldCommit: old, NewCommit: new})
	t.setLedger(workflowdef.Invalidate(t.ledger(), t.scope(), unit, old, new, reason, at))
	if t.checkingCandidate() {
		return
	}
	t.reopen(nil)
	for _, s := range t.flow.def.StageSteps(t.stage()) {
		st := t.flowStep(s.ID)
		if s.Kind == workflowdef.KindHuman && st.Status == string(workflowdef.StepDone) && st.Commit != new {
			t.view.Events = append(t.view.Events, contracts.TaskEvent{At: at, Kind: contracts.EventInvalidation, Unit: unit, StepID: s.ID,
				Reason: reason, OldCommit: st.Commit, NewCommit: new})
			st.Status = string(workflowdef.StepPending)
		}
	}
}

// reopen puts back to pending the steps of the current stage that produce a
// check (of checks only, when it is not nil) and already ended; none while
// the integrate step or a publication runs again the checks its candidate
// lacks.
func (t *task) reopen(checks map[string]bool) {
	if t.checkingCandidate() {
		return
	}
	for _, s := range t.flow.def.StageSteps(t.stage()) {
		c, ok := t.flow.checks[s.ID]
		if !ok || checks != nil && !checks[c.ID] {
			continue
		}
		st := t.flowStep(s.ID)
		switch workflowdef.StepStatus(st.Status) {
		case workflowdef.StepDone, workflowdef.StepSkipped, workflowdef.StepFailed:
			st.Status = string(workflowdef.StepPending)
		}
	}
}

// stepDone ends a step on the head. A step that produces a check stays
// pending while its evidence is not current on the head: the code moved
// after it ran (a reviewer that commits), so it runs again.
func (t *task) stepDone(step workflowdef.Step) {
	st := t.flowStep(step.ID)
	st.Status, st.Commit = string(workflowdef.StepDone), t.head()
	c, ok := t.flow.checks[step.ID]
	if !ok {
		return
	}
	if e, found := workflowdef.FindEvidence(t.view.Checks, c.ID, c.Scope, t.unitKey()); !found || !workflowdef.Current(e, t.head(), t.flow.hashes[c.ID]) {
		st.Status = string(workflowdef.StepPending)
	}
}

// countPass counts a run of step that moved the code from old to new. A
// step that is not a corrector changes the code once per unit, and once more
// after each correction of the stage (at most MaxCorrections): past that it
// loops, each of its changes making the checks run again (a reviewer that
// commits on every pass), and the task waits for a person. It reports
// whether it paused the task.
func (t *task) countPass(step workflowdef.Step, old, new string) bool {
	if t.flow.correctors[step.ID] {
		return false
	}
	st := t.flowStep(step.ID)
	st.Passes++
	corrections := t.stageFeedbacks()
	limit := 1 + min(corrections, t.view.MaxCorrections)
	if st.Passes <= limit {
		return false
	}
	t.pause(contracts.TaskPause{
		Reason: contracts.PauseLimit, StepID: step.ID,
		Message: fmt.Sprintf("%s changed the code %d times, over its limit of %d; human intervention required", step.ID, st.Passes, limit),
		Diagnostics: fmt.Sprintf("%s moved the code from %s to %s. Every change makes the checks run again: a step that is not a corrector "+
			"may change the code once per unit and once more per correction (%d so far).", step.ID, old, new, corrections),
	})
	return true
}

// recordResult stores the result of the run ex of check, which the runner reports
// on reported ("" for the target of ex), whose git tree is tree ("" when
// unknown). Only the awaited run of the check
// on the head becomes its evidence: any other result is kept as superseded
// with a result_rejected event and changes nothing else. It reports whether
// the result was accepted.
func (c *Circuit) recordResult(ctx context.Context, t *task, step workflowdef.Step, ex *execution, check workflowdef.CheckView, passed bool, diagnostics, reported, tree string) (bool, error) {
	switch c.recordCheck(t, step, ex, check, passed, diagnostics, reported, tree) {
	case workflowdef.VerdictAccepted:
		return true, nil
	case workflowdef.VerdictDuplicate:
		return false, nil
	}
	return false, c.rerun(ctx, t, step, ex)
}

// recordCheck stores the result of the run ex of check, in the scope it was
// launched in, and returns the verdict of the evidence engine.
func (c *Circuit) recordCheck(t *task, step workflowdef.Step, ex *execution, check workflowdef.CheckView, passed bool, diagnostics, reported, tree string) workflowdef.Verdict {
	return c.recordCheckOn(t, step, ex, check, passed, diagnostics, reported, tree, t.head())
}

// recordCheckOn is recordCheck with head, the commit the evidence of the
// check must be on to be accepted: the candidate of the integration of the
// idea, which is not the head of the task.
func (c *Circuit) recordCheckOn(t *task, step workflowdef.Step, ex *execution, check workflowdef.CheckView, passed bool, diagnostics, reported, tree, head string) workflowdef.Verdict {
	commit := ex.targetCommit
	if reported != "" && t.req.Spec != "" {
		commit = reported
	}
	if commit != reported {
		tree = "" // the tree reported is of another commit
	}
	scope := ex.scope
	if scope == "" {
		scope = check.Scope // launched before executions recorded it
	}
	l, verdict := workflowdef.Record(t.ledger(), workflowdef.Result{CheckID: check.ID, Scope: scope, Unit: ex.unit, StepID: step.ID,
		WorkItemID: ex.itemID, Attempt: ex.checkAttempt, Commit: commit, Tree: tree, Passed: passed, Diagnostics: diagnostics, At: c.clock()}, head)
	t.setLedger(l)
	switch verdict {
	case workflowdef.VerdictDuplicate:
		ex.message = "the result of this run of the check is already recorded: ignored"
	case workflowdef.VerdictRejected:
		ex.message = "result rejected (" + l.Events[len(l.Events)-1].Reason + "): it is not current evidence of the check on the head"
	}
	return verdict
}

// reject keeps out of the flow the result of a tool that is not a check,
// tested on another commit than the head.
func (c *Circuit) reject(ctx context.Context, t *task, step workflowdef.Step, ex *execution, tested string) error {
	t.view.Events = append(t.view.Events, contracts.TaskEvent{At: c.clock(), Kind: contracts.EventResultRejected, Unit: ex.unit, StepID: step.ID,
		Reason: contracts.ReasonCommitMismatch, OldCommit: tested, NewCommit: t.head()})
	ex.message = "result rejected (" + contracts.ReasonCommitMismatch + "): the tested commit is not the latest delivery"
	return c.rerun(ctx, t, step, ex)
}

// rerun runs a step again on the head when its awaited result was rejected
// (its evidence went stale while it ran, across a restart). The late result
// of an earlier run changes nothing.
func (c *Circuit) rerun(ctx context.Context, t *task, step workflowdef.Step, ex *execution) error {
	st := t.flowStep(step.ID)
	if st == nil || st.Status != string(workflowdef.StepRunning) || t.latest(step.ID) != ex {
		return nil
	}
	st.Status = string(workflowdef.StepPending)
	return c.advance(ctx, t)
}

// latest is the latest execution of a step.
func (t *task) latest(stepID string) *execution {
	for i := len(t.executions) - 1; i >= 0; i-- {
		if t.executions[i].stepID == stepID {
			return t.executions[i]
		}
	}
	return nil
}

// restoreEvidence brings the evidence of a restored task in flight up to
// date with its flow; a task that ended keeps its record as it was. One
// created before the evidence existed gets it rebuilt as pending, and the
// checks of its stage run again. Evidence produced under a configuration
// that is no longer the one its pinned request gives goes stale
// (config_changed), and its checks run again in the current stage.
func (c *Circuit) restoreEvidence(t *task) {
	if !inFlight(t.view.Status) {
		return
	}
	now := c.clock()
	if t.view.ChecksVersion == "" {
		t.view.ChecksVersion = contracts.ChecksVersion
		t.view.Policy, t.view.Flow.Policy = t.flow.def.PolicyOf(), t.flow.def.PolicyOf()
		t.seed(now)
		t.view.Events = append(t.view.Events, contracts.TaskEvent{At: now, Kind: contracts.EventTransition, Unit: t.unitKey(),
			Reason: contracts.ReasonChecksRebuilt, NewCommit: t.head()})
		t.reopen(nil)
		t.derive()
		return
	}
	before := slices.Clone(t.view.Checks)
	t.setLedger(workflowdef.Rehash(t.ledger(), t.flow.hashes, now))
	stale := map[string]bool{}
	for i, e := range t.view.Checks {
		if e.Status == contracts.CheckStale && before[i].Status != contracts.CheckStale && e.Scope == t.scope() && e.Unit == t.unitKey() {
			stale[e.CheckID] = true
		}
	}
	if len(stale) > 0 {
		t.reopen(stale)
	}
	t.derive()
}

// inFlight reports whether a task in status may still run steps.
func inFlight(status string) bool {
	return isActive(status) || status == contracts.TaskWaitingHuman || status == contracts.TaskAwaitingPlan
}

// treeAltered is called when a tool that modifies the tree failed leaving
// changes: the runner discarded them, but the tree was not as the evidence
// saw it, so every check of the scope goes stale (conservatively, on the
// same commit too) and the steps that produce one open again.
func (t *task) treeAltered(stepID string, at time.Time) {
	unit, head := t.unitKey(), t.head()
	t.view.Events = append(t.view.Events, contracts.TaskEvent{At: at, Kind: contracts.EventTransition, Unit: unit, StepID: stepID,
		Reason: contracts.ReasonToolDiscarded, OldCommit: head, NewCommit: head})
	// No commit equals "": nothing in the scope is spared.
	t.setLedger(workflowdef.Invalidate(t.ledger(), t.scope(), unit, head, "", contracts.ReasonToolDiscarded, at))
	t.reopen(nil)
}
