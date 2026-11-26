package circuit

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

// The integrate step is a state machine (ExecutionView.IntegrationState):
// preparing → checking → advancing → done. Prepare rebases the delivery on
// the current tip of the base without moving it. A candidate that is the
// delivery (the base did not move) keeps its evidence and advances; any
// other is a change of code (rebase) into the integration scope, where every
// required check a tool runs runs again on it, and a review is kept only if
// the candidate has the patch-id of the reviewed commit, or runs again. A
// check that fails pauses the task and the base does not move. Advance moves
// the base with compare-and-swap; a base that moved meanwhile voids the
// approval of the candidate, which is prepared again, at most
// MaxIntegrationMoves times.

// startIntegration starts the integrate step: the delivery, whose evidence
// the final stage made current, is prepared on the base. Run again after a
// pause, it goes on with the integration it started, on the code it left
// (the candidate it rebased), with a new budget of moves.
func (c *Circuit) startIntegration(ctx context.Context, t *execution, step workflowdef.Step) error {
	in := t.view.IntegrationState
	if in == nil {
		in = &contracts.ExecutionIntegration{Commit: t.head()}
		t.view.IntegrationState = in
	}
	in.Moves, in.Reason = 0, ""
	t.view.Integration = nil
	return c.prepare(ctx, t, step)
}

// prepare queues the prepare phase on the head: the delivery, or the
// candidate an earlier preparation left in the worktree.
func (c *Circuit) prepare(ctx context.Context, t *execution, step workflowdef.Step) error {
	in := t.view.IntegrationState
	in.Phase, in.Candidate, in.BaseTip, in.PatchID = contracts.IntegrationPreparing, "", "", ""
	in.Preparations++
	return c.enqueueIntegrate(ctx, t, step, contracts.IntegrateSpec{Phase: contracts.IntegratePrepare, Commit: t.head()})
}

// integrateDone applies the result of a phase of the integration. Only the
// awaited phase counts.
func (c *Circuit) integrateDone(ctx context.Context, t *execution, step workflowdef.Step, ex *attempt, out contracts.IntegrateOutput) error {
	if ex.phase == "" {
		// A one-shot integration queued before checked integration.
		return c.integrated(ctx, t, step, out)
	}
	in := t.view.IntegrationState
	if in == nil || t.latest(step.ID) != ex || t.flowStep(step.ID).Status != string(workflowdef.StepRunning) {
		ex.message = "the integration no longer awaits this phase: result ignored"
		return nil
	}
	switch {
	case ex.phase == contracts.IntegratePrepare:
		return c.prepared(ctx, t, step, ex, out)
	case out.Moved || out.Outcome == contracts.OutcomeBaseMoved:
		return c.baseMoved(ctx, t, step, out)
	}
	return c.integrated(ctx, t, step, out)
}

// prepared applies the candidate of a prepare phase.
func (c *Circuit) prepared(ctx context.Context, t *execution, step workflowdef.Step, ex *attempt, out contracts.IntegrateOutput) error {
	in := t.view.IntegrationState
	if out.Outcome != contracts.OutcomePrepared {
		// The delivery cannot be integrated as one commit (several, a
		// merge, a conflict, a base that is not a branch or cannot move):
		// the branch is left as it is and the base did not move.
		return c.integrated(ctx, t, step, out)
	}
	if out.Candidate == "" || out.BaseTip == "" {
		t.flowStep(step.ID).Status = string(workflowdef.StepFailed)
		t.view.Status = contracts.ExecutionBlockedError
		t.view.BlockedReason = step.ID + ": the prepared integration has no candidate or base tip"
		return nil
	}
	in.Candidate, in.BaseTip, in.PatchID = out.Candidate, out.BaseTip, out.PatchID
	if ex.targetCommit == in.Commit {
		in.CommitPatchID = out.CommitPatchID
	}
	if head := t.head(); out.Candidate != head {
		t.codeChanged(step.ID, head, out.Candidate, contracts.ReasonRebase, c.clock())
	}
	if t.scope() != workflowdef.ScopeIntegration {
		// The base did not move: the candidate is the delivery and its
		// evidence holds.
		return c.advanceBase(ctx, t, step)
	}
	samePatch := in.PatchID != "" && in.PatchID == in.CommitPatchID
	t.setLedger(workflowdef.KeepReviews(t.ledger(), t.requirements(), in.Commit, in.Candidate, samePatch, t.flow.hashes, c.clock()))
	in.Phase = contracts.IntegrationChecking
	return c.checkCandidate(ctx, t, step)
}

// checkCandidate runs the first check the candidate lacks, in the order of
// the flow, one at a time (they share the worktree), and advances the base
// once every one is current on it.
func (c *Circuit) checkCandidate(ctx context.Context, t *execution, integrate workflowdef.Step) error {
	pending := t.pendingChecks()
	if len(pending) == 0 {
		return c.advanceBase(ctx, t, integrate)
	}
	step, ok := t.flow.step(pending[0].StepID)
	if !ok {
		return fmt.Errorf("circuit: check %s has no step", pending[0].ID)
	}
	if step.Kind == workflowdef.KindAgent {
		// The reviewer reviews the candidate in a session of its own.
		t.flowStep(step.ID).SessionID = newUUID()
		return c.enqueueAgent(ctx, t, step, nil)
	}
	return c.enqueueTool(ctx, t, step, attempt{})
}

// advanceBase queues the advance of the base to the candidate, from the
// tip it was prepared on.
func (c *Circuit) advanceBase(ctx context.Context, t *execution, step workflowdef.Step) error {
	in := t.view.IntegrationState
	in.Phase = contracts.IntegrationAdvancing
	return c.enqueueIntegrate(ctx, t, step, contracts.IntegrateSpec{Phase: contracts.IntegrateAdvance, Commit: in.Candidate,
		ExpectedBase: in.BaseTip, Candidate: in.Candidate})
}

// baseMoved prepares the candidate again on the new tip of the base: its
// approval was for the tip that moved. Past MaxIntegrationMoves the task
// waits for a person.
func (c *Circuit) baseMoved(ctx context.Context, t *execution, step workflowdef.Step, out contracts.IntegrateOutput) error {
	in := t.view.IntegrationState
	in.Moves++
	t.view.Events = append(t.view.Events, contracts.ExecutionEvent{At: c.clock(), Kind: contracts.EventIntegration, StepID: step.ID,
		Reason: contracts.ReasonBaseMoved, OldCommit: in.BaseTip, NewCommit: out.BaseTip})
	if in.Moves > contracts.MaxIntegrationMoves {
		t.stopIntegration(step, fmt.Sprintf("%s moved %d times before it could advance to the candidate %s", t.view.BaseRef, in.Moves, shortSHA(in.Candidate)),
			fmt.Sprintf("Each time the base moved after the candidate was prepared, the candidate was prepared again and its checks ran again on it, "+
				"%d times at most. Last tip of %s: %s. %s", contracts.MaxIntegrationMoves, t.view.BaseRef, out.BaseTip, out.Reason))
		return nil
	}
	return c.prepare(ctx, t, step)
}

// integrated ends the integrate step with the result of the runner: the
// base advanced to the candidate, or the branch was left as it is.
func (c *Circuit) integrated(ctx context.Context, t *execution, step workflowdef.Step, out contracts.IntegrateOutput) error {
	t.view.Integration = &out
	if in := t.view.IntegrationState; in != nil {
		in.Phase, in.Reason = contracts.IntegrationDone, out.Reason
		if out.Mode == contracts.IntegrateModeCommit {
			t.view.Events = append(t.view.Events, contracts.ExecutionEvent{At: c.clock(), Kind: contracts.EventIntegration, StepID: step.ID,
				Reason: contracts.ReasonBaseAdvanced, OldCommit: in.BaseTip, NewCommit: out.Commit})
		}
	}
	t.stepDone(step)
	return c.advance(ctx, t)
}

// stopIntegration pauses the task on the integrate step, which failed: the
// base did not move. A retry prepares the candidate again and runs the
// checks it still lacks.
func (t *execution) stopIntegration(step workflowdef.Step, message, diagnostics string) {
	t.view.IntegrationState.Reason = message
	t.flowStep(step.ID).Status = string(workflowdef.StepFailed)
	t.pause(contracts.ExecutionPause{Reason: contracts.PauseLimit, StepID: step.ID, Message: message + "; the base did not move: human intervention required",
		Diagnostics: diagnostics})
}

// candidateChecked applies the result of a check run on the candidate of
// the integration. Only the awaited run of the check on the candidate
// counts: one that fails, or a reviewer that changes the code, stops the
// integration without moving the base.
func (c *Circuit) candidateChecked(ctx context.Context, t *execution, step workflowdef.Step, ex *attempt, output json.RawMessage) error {
	var (
		passed, execErr  bool
		diag, reported   string
		tree             string
		moved, whyFailed string
	)
	switch ex.kind {
	case "agent":
		var out contracts.AgentOutput
		if err := json.Unmarshal(output, &out); err != nil {
			return err
		}
		ex.outcome = out.Outcome
		severities := workflowdef.DefaultFindingSeverities
		if step.OnFindings != nil {
			severities = step.OnFindings.SeveritiesOrDefault()
		}
		blocking := blockingFindings(out.Findings, severities)
		passed, diag = len(blocking) == 0, findingsText(blocking)
		if out.Outcome == contracts.OutcomeNeedsHuman {
			// There is no session to resume in the middle of the
			// integration: a person decides with the request.
			passed, diag = false, needsHumanText(out.NeedsHuman)
		}
		if out.Commit != "" && out.Commit != ex.targetCommit && out.Outcome != contracts.OutcomeNeedsHuman {
			moved = out.Commit
		}
		whyFailed = "has findings"
	case "tool":
		var out contracts.ToolOutput
		if err := json.Unmarshal(output, &out); err != nil {
			return err
		}
		ex.outcome = out.Outcome
		passed, reported, tree = out.Outcome == contracts.OutcomeTestsPassed, out.TargetCommit, out.TargetTree
		if !passed {
			diag = diagnostics(&out)
			execErr = out.Outcome != contracts.OutcomeTestsFailed
			whyFailed = "failed"
			if execErr {
				whyFailed = "could not run (" + out.Classification + ")"
			}
		}
	}
	check := t.flow.checks[step.ID]
	verdict := c.recordCheck(t, step, ex, check, passed, diag, reported, tree)
	in := t.view.IntegrationState
	integrate, ok := t.flow.integrateStep()
	awaited := ok && in != nil && in.Phase == contracts.IntegrationChecking && t.view.Status == contracts.ExecutionIntegrating && t.latest(step.ID) == ex
	switch {
	case !awaited || verdict == workflowdef.VerdictDuplicate:
		return nil
	case verdict == workflowdef.VerdictRejected:
		// Its evidence went stale while it ran: it runs again.
		return c.checkCandidate(ctx, t, integrate)
	}
	candidate := t.head()
	switch {
	case moved != "":
		t.codeChanged(step.ID, candidate, moved, contracts.ReasonAgentCommit, c.clock())
		t.stopIntegration(integrate, fmt.Sprintf("%s changed the code of the integration candidate %s", step.ID, shortSHA(candidate)),
			fmt.Sprintf("A check of the candidate must not change it: %s committed %s on it.", step.ID, moved))
	case !passed:
		t.stopIntegration(integrate, fmt.Sprintf("check %s %s on the integration candidate %s (%s rebased on %s)",
			check.ID, whyFailed, shortSHA(candidate), shortSHA(in.Commit), shortSHA(in.BaseTip)), diag)
	default:
		return c.checkCandidate(ctx, t, integrate)
	}
	return nil
}

// needsHumanText renders the request of an agent that stopped for a person.
func needsHumanText(n *contracts.NeedsHuman) string {
	if n == nil {
		return "The agent stopped to ask a person."
	}
	var b strings.Builder
	b.WriteString("The agent stopped to ask a person.\n")
	for _, q := range n.Questions {
		b.WriteString("- " + q + "\n")
	}
	if r := n.Redesign; r != nil {
		fmt.Fprintf(&b, "Redesign requested: %s\nProposal: %s\n", r.Reason, r.Proposal)
	}
	return b.String()
}

// integrateStep is the integrate step of the final stage, if any.
func (f *flowRun) integrateStep() (workflowdef.Step, bool) {
	for _, s := range f.def.Final {
		if s.Kind == workflowdef.KindIntegrate {
			return s, true
		}
	}
	return workflowdef.Step{}, false
}

// ownerStep is the step whose progress an execution belongs to: the
// integrate step for a check run on its candidate, the publish step for a
// check run on the candidate of a unit.
func (t *execution) ownerStep(ex *attempt) string {
	if t.flow == nil {
		return ex.stepID
	}
	switch ex.scope {
	case workflowdef.ScopeIntegration:
		if s, ok := t.flow.integrateStep(); ok {
			return s.ID
		}
	case workflowdef.ScopePublish:
		if s, ok := t.closingStep(); ok {
			return s.ID
		}
	}
	if ex.gate == workflowdef.GateFinalizeStory {
		if s, ok := t.flow.finalizeStep(); ok {
			return s.ID
		}
	}
	return ex.stepID
}

// scopeRuns counts the runs of step in scope: on integration candidates, or
// on the candidates of the publications of units.
func (t *execution) scopeRuns(step, scope string) int {
	n := 0
	for _, ex := range t.attempts {
		if ex.stepID == step && ex.scope == scope {
			n++
		}
	}
	return n
}
