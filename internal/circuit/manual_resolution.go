package circuit

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"dor/pkg/contracts"
)

// A person who does not want the resolver's resolution, or who is left without
// one (a binary conflict, a budget spent, a question nobody can answer), can
// resolve the conflicts in their own copy: they merge the idea into the target
// (git merge --no-ff, first parent the target tip, second the idea tip),
// resolve, commit and push, and answer the pause with adopt_manual, giving the
// sha and the branch (IntegrationResponse.Commit and Branch). The runner
// verifies the commit (KindIntegrationAdopt: parents, markers, branch) and
// puts the candidate branch on it; the circuit takes it as the candidate of
// the operation as it does with an accepted attempt (takeAttempt): recorded
// with the event manual_resolution_adopted and the author in the decision, and
// checked by the whole integration gate. A commit the runner rejects leaves the
// resolution paused as it was, with the reason, so that the person pushes
// another one.

// adoptManual asks the runner to adopt the commit of resp, answering pause.
// While it verifies it the resolution is not paused (Adopting keeps the pause).
func (c *Circuit) adoptManual(ctx context.Context, t *execution, resp contracts.IntegrationResponse, pause contracts.IntegrationPause) {
	in := t.view.StoryIntegration
	r := in.Resolution
	p := pause
	p.Questions = slices.Clone(pause.Questions)
	r.Adopting = &p
	in.Status, in.Reason = contracts.IntegrationOpResolving, fmt.Sprintf("verifying the resolution %s that %s pushed to %s", shortSHA(resp.Commit), resp.By, resp.Branch)
	if !c.holdIntegrationLease(ctx, t) {
		r.Adopting = nil
		return
	}
	spec := contracts.IntegrationAdoptSpec{OperationID: in.OperationID, StoryID: t.req.StoryID, StoryBranch: t.view.Branch, StoryTip: in.StoryTip,
		Target: in.Target, TargetTip: in.TargetTip, CandidateRef: in.CandidateRef, Conflicts: slices.Clone(in.Conflicts),
		Commit: resp.Commit, Branch: resp.Branch, By: resp.By}
	if err := c.enqueue(ctx, t, stepIntegrationAdopt, contracts.KindIntegrationAdopt, resp.Commit, t.view.OwnerRunner, integrationAdoptSchema,
		contracts.RunnerAction{IntegrationAdopt: &spec}, attempt{operation: in.OperationID}); err != nil {
		c.adoptionFailed(ctx, t, "the verification of the manual resolution could not be queued", err.Error())
		return
	}
	// The next step records the state anyway.
	_ = c.recordIntegration(ctx, t)
	c.reportIntegration(ctx, t)
}

// adoptionResult applies the outcome of the verification of a manual
// resolution: a commit that holds becomes the candidate and goes to the gate;
// one the runner rejects leaves the resolution paused again.
func (c *Circuit) adoptionResult(ctx context.Context, t *execution, ex *attempt, out contracts.IntegrationAdoptOutput) error {
	in := t.view.StoryIntegration
	r := in.Resolution
	dec := lastDecision(r)
	what := fmt.Sprintf("the resolution %s that %s pushed to %s", shortSHA(dec.Commit), dec.By, dec.Branch)
	if out.Outcome != contracts.OutcomeAdopted {
		c.adoptionFailed(ctx, t, what+" was rejected: "+strings.TrimSpace(out.Reason), out.Diagnostics)
		return nil
	}
	if why := badResolution(in, contracts.ResolveConflictsOutput{Candidate: out.Candidate, CandidateTree: out.CandidateTree, TargetTip: out.TargetTip, StoryTip: out.StoryTip}); why != "" {
		c.adoptionFailed(ctx, t, what+" cannot be adopted: "+why, "")
		return nil
	}
	pause := contracts.ResolutionPauseBudget
	if r.Adopting != nil {
		pause = r.Adopting.Reason
	}
	r.Adopting = nil
	now := c.clock()
	r.Attempts = append(r.Attempts, contracts.ResolutionAttempt{N: len(r.Attempts) + 1, WorkItemID: ex.itemID, StartedAt: ex.createdAt, EndedAt: &now,
		Outcome: contracts.OutcomeResolved, Reason: fmt.Sprintf("resolved by hand by %s, pushed to %s", dec.By, dec.Branch),
		Candidate: out.Candidate, CandidateTree: out.CandidateTree, Manual: true})
	r.ChangedPaths, r.OutsidePaths = slices.Clone(out.ChangedPaths), slices.Clone(out.OutsidePaths)
	r.Resolutions, r.OutsideChanges = nil, nil
	r.Summary = fmt.Sprintf("Resolved by hand by %s and pushed to %s (%s); the platform only verified it.", dec.By, dec.Branch, shortSHA(out.Candidate))
	in.Warnings = append(in.Warnings, out.Warnings...)
	return c.takeAttempt(ctx, t, &r.Attempts[len(r.Attempts)-1], pause, contracts.ReasonManualResolutionAdopted)
}

// adoptionFailed puts the resolution back to waiting for a person, with the
// pause it had and why the manual resolution did not hold: the person can
// push another one, or choose anything else the pause allows.
func (c *Circuit) adoptionFailed(ctx context.Context, t *execution, what, diagnostics string) {
	in := t.view.StoryIntegration
	r := in.Resolution
	p := r.Adopting
	r.Adopting = nil
	if p == nil {
		p = &contracts.IntegrationPause{Reason: contracts.ResolutionPauseBudget}
		if d := lastDecision(r); d.Reason != "" {
			p.Reason = d.Reason
		}
	}
	if d := strings.TrimSpace(diagnostics); d != "" {
		in.Diagnostics = tail(d, 2000)
	}
	msg := what + ": push another resolution and adopt it, or choose anything else this pause allows"
	if prev := strings.TrimSpace(p.Message); prev != "" {
		msg += "\n\nBefore: " + prev
	}
	c.pauseResolution(ctx, t, p.Reason, msg, p.Questions)
}

// lastDecision is the latest decision of a person on the resolution, which is
// the one that asked for the adoption in flight.
func lastDecision(r *contracts.IntegrationResolution) contracts.IntegrationDecision {
	if len(r.Decisions) == 0 {
		return contracts.IntegrationDecision{}
	}
	return r.Decisions[len(r.Decisions)-1]
}
