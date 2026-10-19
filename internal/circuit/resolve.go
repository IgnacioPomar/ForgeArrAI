package circuit

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"dor/internal/work"
	"dor/internal/workflow"
	"dor/pkg/contracts"
)

// The conflicts a merge of an idea stopped on are resolved by an agent, the
// conflict resolver (contracts.RoleConflictResolver), with the model and the
// versioned prompt fixed in the task, the same for every attempt:
//
//   - resolving: an attempt runs in the worktree of the candidate, in the
//     middle of the merge. The agent edits the files and the index and never
//     commits; the runner verifies its resolution and makes the merge commit
//     itself. A resolution the runner rejects (conflicts left, markers,
//     changes it does not explain, a ref it moved, the time limit) goes back
//     to the resolver with the reason, while its budget lasts.
//   - A resolution committed is the candidate (checkpoint candidate_created):
//     the integration gate checks it as any candidate, never reusing a
//     review (its tree is not the reviewed one), and always with an
//     adversarial review even if the gate declares none. A check that fails
//     on it goes back to the resolver too, which corrects the rejected
//     resolution.
//   - Paused for a person: binary conflicts (before any attempt), a
//     resolution the agent finds ambiguous, a budget exhausted (attempts or
//     time), a flow without a review to run, or a resolution the platform
//     could not record. The person retries with a new budget and their
//     decisions (RespondIntegration), approves the resolution without the
//     review the flow cannot run, accepts the resolution of an
//     attempt (the gate checks it; if it fails the operation fails with that
//     candidate and the person can integrate it with a reason), or cancels
//     the integration.
//
// Nothing moves in the target while it resolves.

// stepResolveConflicts is the id of the work items of the resolver.
const stepResolveConflicts = "resolve_conflicts"

// Budget of the resolver, renewed by every decision of a person.
const (
	defaultResolveAttempts = 3
	defaultResolveTimeout  = 30 * time.Minute
	defaultResolveBudget   = 90 * time.Minute
)

// mergeContextPlaceholder is filled by the runner with what only it reads:
// git status and the versions of each conflict.
const mergeContextPlaceholder = "{{merge_context}}"

var resolveSchema = work.Schema{Required: []string{"outcome"}, Properties: map[string]string{"outcome": "string",
	"candidate": "string", "candidate_tree": "string", "target_tip": "string", "idea_tip": "string", "auto_merge_tree": "string",
	"conflicted": "array", "changed_paths": "array", "outside_paths": "array", "resolutions": "array", "outside_changes": "array",
	"summary": "string", "needs_human": "object", "model": "string", "prompt_ref": "string", "session_id": "string",
	"reason": "string", "diagnostics": "string", "cleaned": "array", "warnings": "array", "logs_ref": "string"}}

// SetConflictResolver sets the conflict resolver of the tasks that were
// created without one (contracts.CreateTaskRequest.ConflictResolver): the
// default of the registry of roles.
func (c *Circuit) SetConflictResolver(r contracts.AgentRole) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.resolver = &r
}

// resolverFor is the conflict resolver of t: the one fixed in the task, else
// the default of the circuit (with the built-in prompt of the runner).
func (c *Circuit) resolverFor(t *task) contracts.AgentRole {
	switch {
	case t.req.ConflictResolver != nil:
		return *t.req.ConflictResolver
	case c.resolver != nil:
		return *c.resolver
	}
	return contracts.AgentRole{Role: contracts.RoleConflictResolver}
}

// startResolution starts resolving the conflicts the merge stopped on: binary
// conflicts wait for a person to say which version wins; otherwise the first
// attempt of the resolver runs.
func (c *Circuit) startResolution(ctx context.Context, t *task) {
	in := t.view.IdeaIntegration
	if in.Resolution == nil {
		role := c.resolverFor(t)
		r := &contracts.IntegrationResolution{Role: role.Role, Model: role.Model, MaxAttempts: defaultResolveAttempts,
			TimeoutSeconds: int(defaultResolveTimeout / time.Second), BudgetSeconds: int(defaultResolveBudget / time.Second)}
		if p := role.Prompt; p != nil {
			r.PromptRef, r.PromptSha256 = p.Ref, p.Sha256
		}
		in.Resolution = r
	}
	if bins := binaryConflicts(in.Conflicts); len(bins) > 0 && len(in.Resolution.Decisions) == 0 {
		c.pauseResolution(ctx, t, contracts.ResolutionPauseBinary,
			fmt.Sprintf("the merge stopped on binary conflicts (%s): a person decides which version of each one wins", strings.Join(bins, ", ")), nil)
		return
	}
	c.resolveNext(ctx, t, "")
}

// binaryConflicts are the paths of the binary conflicts.
func binaryConflicts(conflicts []contracts.IntegrationConflict) []string {
	var out []string
	for _, k := range conflicts {
		if k.Kind == contracts.ConflictBinary {
			out = append(out, k.Path)
		}
	}
	return out
}

// budgetUsed is what the attempts since the latest decision of a person
// used: how many ran (or run) and how long the ended ones took.
func budgetUsed(r *contracts.IntegrationResolution) (attempts int, spent time.Duration) {
	for _, a := range r.Attempts[min(r.Since, len(r.Attempts)):] {
		attempts++
		if a.EndedAt != nil {
			spent += a.EndedAt.Sub(a.StartedAt)
		}
	}
	return attempts, spent
}

// resolveNext runs the next attempt of the resolver, diag saying why the
// previous one was not accepted, or pauses the resolution for a person when
// its budget is exhausted.
func (c *Circuit) resolveNext(ctx context.Context, t *task, diag string) {
	in := t.view.IdeaIntegration
	r := in.Resolution
	in.Status, in.Checkpoint = contracts.IntegrationOpResolving, ""
	attempts, spent := budgetUsed(r)
	if attempts >= r.MaxAttempts || spent >= time.Duration(r.BudgetSeconds)*time.Second {
		why := fmt.Sprintf("%d attempts", attempts)
		if attempts < r.MaxAttempts {
			why = fmt.Sprintf("its time (%s of %s)", spent.Round(time.Second), time.Duration(r.BudgetSeconds)*time.Second)
		}
		msg := fmt.Sprintf("the conflict resolver used %s without a resolution that holds: a person decides", why)
		if last := strings.TrimSpace(diag); last != "" {
			msg += "\n\nLast: " + tail(last, 2000)
		}
		c.pauseResolution(ctx, t, contracts.ResolutionPauseBudget, msg, nil)
		return
	}
	if !c.holdIntegrationLease(ctx, t) {
		return
	}
	spec := c.resolveSpec(t, attempts+1, diag)
	if err := c.enqueue(ctx, t, stepResolveConflicts, contracts.KindResolveConflicts, in.TargetTip, t.view.OwnerRunner, resolveSchema,
		contracts.RunnerAction{ResolveConflicts: &spec},
		execution{operation: in.OperationID, promptRef: spec.PromptRef, promptSha256: spec.PromptSha256}); err != nil {
		c.stopIntegration(ctx, t, contracts.IntegrationOpFailed, "the conflict resolver could not be queued", err.Error())
		return
	}
	ex := t.executions[len(t.executions)-1]
	r.Attempts = append(r.Attempts, contracts.ResolutionAttempt{N: len(r.Attempts) + 1, WorkItemID: ex.itemID, Model: spec.Model,
		PromptRef: spec.PromptRef, PromptSha256: spec.PromptSha256, SessionID: spec.SessionID, StartedAt: c.clock()})
	if d := strings.TrimSpace(diag); d != "" {
		in.Diagnostics = d
	}
	c.integrationEvent(t, contracts.ReasonResolutionStarted, in.TargetTip, "")
	// The next step records the state anyway.
	_ = c.recordIntegration(ctx, t)
	c.reportIntegration(ctx, t)
}

// resolveSpec is the action of attempt n (of the current budget) of the
// resolver: the merge to resolve, the plan and the decisions of people,
// with the prompt pinned in the task rendered for it.
func (c *Circuit) resolveSpec(t *task, n int, diag string) contracts.ResolveConflictsSpec {
	in := t.view.IdeaIntegration
	r := in.Resolution
	spec := contracts.ResolveConflictsSpec{OperationID: in.OperationID, IdeaID: t.req.IdeaID, Strategy: contracts.IntegrationStrategyMergeNoFF,
		IdeaBranch: t.view.Branch, IdeaTip: in.IdeaTip, Target: in.Target, TargetTip: in.TargetTip, MergeBase: in.MergeBase,
		CandidateRef: in.CandidateRef, Title: in.Title, Conflicts: slices.Clone(in.Conflicts), PreviousCandidate: previousResolution(r),
		Attempt: n, MaxAttempts: r.MaxAttempts, TimeoutSeconds: r.TimeoutSeconds, Role: r.Role, Model: r.Model, SessionID: newUUID(),
		Spec: t.req.Spec, HumanDecisions: decisionLines(r), Diagnostics: strings.TrimSpace(diag)}
	if p := c.resolverFor(t).Prompt; p != nil && p.Ref == r.PromptRef {
		spec.Prompt, _ = workflow.RenderTemplate(p.Content, t.resolverVars(spec))
		spec.PromptRef, spec.PromptSha256 = p.Ref, p.Sha256
	}
	return spec
}

// previousResolution is the latest resolution an attempt committed, which
// the gate rejected: the next attempt corrects it.
func previousResolution(r *contracts.IntegrationResolution) string {
	for i := len(r.Attempts) - 1; i >= 0; i-- {
		if r.Attempts[i].Candidate != "" {
			return r.Attempts[i].Candidate
		}
	}
	return ""
}

// decisionLines are the decisions of people on the resolution, one per
// line, in order.
func decisionLines(r *contracts.IntegrationResolution) []string {
	var out []string
	for _, d := range r.Decisions {
		var parts []string
		if d.Note != "" {
			parts = append(parts, d.Note)
		}
		for _, a := range d.Answers {
			parts = append(parts, a)
		}
		if len(parts) > 0 {
			out = append(out, strings.Join(parts, " — "))
		}
	}
	return out
}

// resolverVars are the values of the variables of the prompt of the
// resolver. {{merge_context}} and {{handoff_path}} stay for the runner.
func (t *task) resolverVars(spec contracts.ResolveConflictsSpec) map[string]string {
	vars := map[string]string{
		"branch":          spec.IdeaBranch,
		"target":          spec.Target,
		"target_tip":      spec.TargetTip,
		"idea_tip":        spec.IdeaTip,
		"merge_base":      spec.MergeBase,
		"strategy":        spec.Strategy,
		"conflicts":       conflictList(spec.Conflicts),
		"merge_context":   mergeContextPlaceholder,
		"handoff_path":    handoffPlaceholder,
		"attempt":         strconv.Itoa(spec.Attempt),
		"max_attempts":    strconv.Itoa(spec.MaxAttempts),
		"spec":            t.req.Spec,
		"previous_units":  previousUnitsSection(previousUnits(t, len(t.view.Units))),
		"context_repos":   contextRepos(t.req.ContextRepos),
		"human_decisions": "",
		"diagnostics":     "",
	}
	if len(spec.HumanDecisions) > 0 {
		vars["human_decisions"] = "## Decisions of people\n\nFollow them; they prevail over the rest:\n\n- " + strings.Join(spec.HumanDecisions, "\n- ") + "\n"
	}
	if spec.Diagnostics != "" {
		vars["diagnostics"] = "## Why the previous attempt was not accepted\n\n```\n" + spec.Diagnostics + "\n```\n"
		if spec.PreviousCandidate != "" {
			vars["diagnostics"] += "\nThe worktree holds that resolution again, staged: correct it.\n"
		}
	}
	return vars
}

// tail keeps the last n bytes of s.
func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}

// conflictList lists the conflicts for a prompt.
func conflictList(conflicts []contracts.IntegrationConflict) string {
	var b strings.Builder
	for _, k := range conflicts {
		fmt.Fprintf(&b, "- %s (%s, %s)\n", k.Path, k.Kind, k.Code)
	}
	return b.String()
}

// cloneResolution copies a resolution with its own slices.
func cloneResolution(r *contracts.IntegrationResolution) *contracts.IntegrationResolution {
	if r == nil {
		return nil
	}
	c := *r
	c.Attempts, c.Decisions = slices.Clone(r.Attempts), slices.Clone(r.Decisions)
	c.ChangedPaths, c.OutsidePaths = slices.Clone(r.ChangedPaths), slices.Clone(r.OutsidePaths)
	c.Resolutions, c.OutsideChanges = slices.Clone(r.Resolutions), slices.Clone(r.OutsideChanges)
	if r.Pause != nil {
		p := *r.Pause
		p.Questions = slices.Clone(r.Pause.Questions)
		c.Pause = &p
	}
	if r.Adopting != nil {
		p := *r.Adopting
		p.Questions = slices.Clone(r.Adopting.Questions)
		c.Adopting = &p
	}
	return &c
}

// attemptOf is the attempt of the resolver run by the work item id.
func attemptOf(r *contracts.IntegrationResolution, id string) *contracts.ResolutionAttempt {
	for i := range r.Attempts {
		if r.Attempts[i].WorkItemID == id {
			return &r.Attempts[i]
		}
	}
	return nil
}

// resolutionResult applies the outcome of an attempt of the resolver: a
// resolution committed is checked by the gate; a question pauses for a
// person; anything else goes back to the resolver while its budget lasts.
func (c *Circuit) resolutionResult(ctx context.Context, t *task, ex *execution, out contracts.ResolveConflictsOutput) error {
	in := t.view.IdeaIntegration
	r := in.Resolution
	now := c.clock()
	a := attemptOf(r, ex.itemID)
	if a == nil {
		r.Attempts = append(r.Attempts, contracts.ResolutionAttempt{N: len(r.Attempts) + 1, WorkItemID: ex.itemID, StartedAt: ex.createdAt})
		a = &r.Attempts[len(r.Attempts)-1]
	}
	a.EndedAt, a.Outcome, a.Reason = &now, out.Outcome, strings.TrimSpace(out.Reason)
	if out.SessionID != "" {
		a.SessionID = out.SessionID
	}
	in.Warnings = append(in.Warnings, out.Warnings...)
	switch out.Outcome {
	case contracts.OutcomeResolved:
		if why := badResolution(in, out); why != "" {
			a.Outcome, a.Reason = contracts.OutcomeResolutionRejected, why
			c.integrationEvent(t, contracts.ReasonResolutionRejected, in.TargetTip, out.Candidate)
			c.resolveNext(ctx, t, why)
			return nil
		}
		a.Candidate, a.CandidateTree = out.Candidate, out.CandidateTree
		r.Resolved, r.ReviewApproved = true, false
		r.ChangedPaths, r.OutsidePaths = slices.Clone(out.ChangedPaths), slices.Clone(out.OutsidePaths)
		r.Resolutions, r.OutsideChanges, r.Summary = slices.Clone(out.Resolutions), slices.Clone(out.OutsideChanges), strings.TrimSpace(out.Summary)
		in.Candidate, in.CandidateTree = out.Candidate, out.CandidateTree
		in.Status, in.Checkpoint, in.Reason, in.Diagnostics = contracts.IntegrationOpPreparing, contracts.CheckpointCandidateCreated, "", ""
		c.integrationEvent(t, contracts.ReasonConflictsResolved, in.TargetTip, out.Candidate)
		if err := c.recordIntegration(ctx, t); err != nil {
			c.pauseRecord(ctx, t, fmt.Sprintf("the conflicts were resolved in %s, but the platform could not record it", shortSHA(out.Candidate)), err)
			return nil
		}
		c.reportIntegration(ctx, t)
		return c.checkResolution(ctx, t)
	case contracts.OutcomeNeedsHuman:
		var questions []string
		if out.NeedsHuman != nil {
			questions = slices.Clone(out.NeedsHuman.Questions)
		}
		c.pauseResolution(ctx, t, contracts.ResolutionPauseAmbiguous,
			fmt.Sprintf("the conflict resolver finds the resolution ambiguous and asks %d question(s)", len(questions)), questions)
	default:
		why := strings.TrimSpace(out.Reason + "\n\n" + out.Diagnostics)
		if out.Outcome != contracts.OutcomeResolutionRejected {
			why = strings.TrimSpace(fmt.Sprintf("the runner reported the unknown resolution outcome %q\n\n%s", out.Outcome, why))
		}
		c.integrationEvent(t, contracts.ReasonResolutionRejected, in.TargetTip, "")
		c.resolveNext(ctx, t, why)
	}
	return nil
}

// badResolution says why a resolution the runner reports committed cannot
// be the candidate: it lacks its commit or tree, or it merged other tips.
func badResolution(in *contracts.TaskIdeaIntegration, out contracts.ResolveConflictsOutput) string {
	switch {
	case out.Candidate == "" || out.CandidateTree == "":
		return "the runner reported a resolution without its commit or tree"
	case out.TargetTip != "" && out.TargetTip != in.TargetTip, out.IdeaTip != "" && out.IdeaTip != in.IdeaTip:
		return fmt.Sprintf("the resolution merged %s and %s, not %s and %s", shortSHA(out.TargetTip), shortSHA(out.IdeaTip),
			shortSHA(in.TargetTip), shortSHA(in.IdeaTip))
	}
	return ""
}

// checkResolution hands a committed resolution to the integration gate,
// with an adversarial review; a flow without a review to run waits for a
// person to accept the resolution without it.
func (c *Circuit) checkResolution(ctx context.Context, t *task) error {
	r := t.view.IdeaIntegration.Resolution
	if _, ok := workflow.WithReviews(t.flow.def, workflow.GateDemand{Gate: workflow.GateIntegration}); !ok && !r.ReviewApproved {
		c.pauseResolution(ctx, t, contracts.ResolutionPauseNoReview,
			"the flow has no review to check the resolution of the conflicts: a person approves it, retries it or cancels the integration", nil)
		return nil
	}
	in := t.view.IdeaIntegration
	in.Status, in.Checkpoint = contracts.IntegrationOpPreparing, contracts.CheckpointCandidateCreated
	l, _ := workflow.ApplyGate(t.ledger(), t.integrationDemand(), t.integrationCandidate(), t.flow.hashes, c.clock())
	t.setLedger(l)
	return c.checkIntegration(ctx, t)
}

// budgetSpent reports whether the resolver has no attempt or time left.
func budgetSpent(r *contracts.IntegrationResolution) bool {
	attempts, spent := budgetUsed(r)
	return attempts >= r.MaxAttempts || spent >= time.Duration(r.BudgetSeconds)*time.Second
}

// resolutionRejected sends a resolved candidate the gate rejected back to
// the resolver, with why: the next attempt corrects that resolution.
func (c *Circuit) resolutionRejected(ctx context.Context, t *task, reason, diagnostics string) {
	in := t.view.IdeaIntegration
	r := in.Resolution
	for i := len(r.Attempts) - 1; i >= 0; i-- {
		if a := &r.Attempts[i]; a.Candidate == in.Candidate {
			a.Outcome, a.Reason = contracts.OutcomeResolutionRejected, reason
			break
		}
	}
	rejected := in.Candidate
	r.Resolved, r.AcceptedAttempt = false, 0
	in.Candidate, in.CandidateTree = "", ""
	c.integrationEvent(t, contracts.ReasonResolutionRejected, in.TargetTip, rejected)
	c.resolveNext(ctx, t, strings.TrimSpace(reason+"\n\n"+diagnostics))
}

// resolvedCandidate reports whether the candidate of the integration is a
// resolution of the resolver.
func (t *task) resolvedCandidate() bool {
	in := t.view.IdeaIntegration
	return in != nil && in.Resolution != nil && in.Resolution.Resolved && in.Candidate != ""
}

// resolutionFailed applies an attempt of the resolver that could not run
// (the runner failed it, or its lease expired with no attempts left): it
// counts against the budget, and the next one runs.
func (c *Circuit) resolutionFailed(ctx context.Context, t *task, ex *execution, reason, message string) {
	in := t.view.IdeaIntegration
	why := strings.TrimSpace(reason + ": " + message)
	if a := attemptOf(in.Resolution, ex.itemID); a != nil {
		now := c.clock()
		a.EndedAt, a.Outcome, a.Reason = &now, "failed", why
	}
	c.integrationEvent(t, contracts.ReasonResolutionRejected, in.TargetTip, "")
	c.resolveNext(ctx, t, why)
}

// checksAlreadyPassedNote tells the reviewer of the candidate which checks
// already passed on this exact commit, so that it reads the diff instead of
// running the whole test suite again. Empty when none did.
func (t *task) checksAlreadyPassedNote() string {
	in := t.view.IdeaIntegration
	var ids []string
	for _, e := range t.view.Checks {
		if e.Scope == workflow.ScopeIntegration && e.Status == contracts.CheckPassed && e.Commit == in.Candidate && e.Type != workflow.CheckReview {
			ids = append(ids, fmt.Sprintf("%s (%s)", e.CheckID, e.Type))
		}
	}
	if len(ids) == 0 {
		return ""
	}
	return "\n\n## Checks already passed on this commit\n\nThe platform already ran these on exactly this commit and they passed: " + strings.Join(ids, ", ") +
		". Do not run the whole test suite again; review the change itself, and run only a targeted test if a specific doubt needs it.\n"
}

// resolutionReviewNote tells the reviewer of a resolved candidate what it
// reviews: the merge of the idea, whose conflicts an agent resolved.
func resolutionReviewNote(in *contracts.TaskIdeaIntegration) string {
	r := in.Resolution
	var b strings.Builder
	who := fmt.Sprintf("an agent (%s)", r.Role)
	if n := r.AcceptedAttempt; n > 0 && n <= len(r.Attempts) && r.Attempts[n-1].Manual {
		// A person resolved it by hand; the platform only verified its structure
		// (parents, markers), not its content.
		who = "a person by hand"
		if d := lastDecision(r); d.Decision == contracts.ResolutionAdoptManual {
			who = fmt.Sprintf("%s by hand on the branch %s", d.By, d.Branch)
		}
		who += ", and the platform only verified it structurally (parents, no conflict markers)"
	}
	fmt.Fprintf(&b, "\n\n## Conflict resolution under review\n\nHEAD is the merge commit %s of the idea (%s, second parent) into %s (%s, first parent). "+
		"Its conflicts were resolved by %s: review that resolution above all, against both parents (git diff HEAD^1 HEAD, git diff HEAD^2 HEAD). "+
		"A side whose change was lost, a behaviour combined wrongly or a change outside the conflicts that is not needed is a blocker.\n\nConflicted paths:\n\n",
		in.Candidate, shortSHA(in.IdeaTip), in.Target, shortSHA(in.TargetTip), who)
	b.WriteString(conflictList(in.Conflicts))
	if len(r.OutsidePaths) > 0 {
		b.WriteString("\nPaths changed outside the conflicts:\n\n- " + strings.Join(r.OutsidePaths, "\n- ") + "\n")
	}
	if summary, err := json.Marshal(r.Resolutions); err == nil && len(r.Resolutions) > 0 {
		b.WriteString("\nWhat the resolver says it did (not verified):\n\n```json\n" + string(summary) + "\n```\n")
	}
	return b.String()
}

// pauseRecord stops a resolution that holds (the runner verified it, or its
// gate passed) because the platform could not record it: the candidate is
// kept, and a person accepts it to record it again, or asks for another.
func (c *Circuit) pauseRecord(ctx context.Context, t *task, what string, cause error) {
	in := t.view.IdeaIntegration
	in.Checkpoint = contracts.CheckpointCandidateCreated
	in.Diagnostics = cause.Error()
	c.pauseResolution(ctx, t, contracts.ResolutionPauseRecord,
		what+": a person accepts the resolution to record it again, asks the resolver for another or cancels the integration", nil)
}

// acceptableAttempt is the attempt a person accepts: n, or the latest one
// that committed a resolution when n is zero. It needs its commit and tree.
// The candidate branch may hold the resolution of another attempt (or none);
// the publication moves it (IntegrationPublishSpec.RepointCandidateRef).
func acceptableAttempt(r *contracts.IntegrationResolution, n int) (*contracts.ResolutionAttempt, error) {
	if n == 0 {
		for i := len(r.Attempts); i > 0 && n == 0; i-- {
			if r.Attempts[i-1].Candidate != "" {
				n = i
			}
		}
		if n == 0 {
			return nil, fmt.Errorf("no attempt of the resolver committed a resolution a person could accept")
		}
	}
	if n < 0 || n > len(r.Attempts) {
		return nil, fmt.Errorf("there is no attempt %d (the resolver made %d)", n, len(r.Attempts))
	}
	a := &r.Attempts[n-1]
	switch {
	case a.Candidate == "":
		return nil, fmt.Errorf("attempt %d did not commit a resolution", n)
	case a.CandidateTree == "":
		return nil, fmt.Errorf("attempt %d (%s) was recorded without the tree of its resolution", n, shortSHA(a.Candidate))
	}
	return a, nil
}

// acceptAttempt takes the resolution of attempt a as the candidate of the
// integration, on the decision of a person: it is checked by the gate again
// (the evidence it already has holds) and, if a check fails, the operation
// fails with the candidate instead of going back to the resolver, so that
// the person can still integrate it with a reason. Accepting the resolution
// that waits for its review or for a record (the candidate already is a)
// is also the approval of its review.
func (c *Circuit) acceptAttempt(ctx context.Context, t *task, a *contracts.ResolutionAttempt, pause string) error {
	return c.takeAttempt(ctx, t, a, pause, contracts.ReasonResolutionAccepted)
}

// takeAttempt is acceptAttempt with the event that records it: the resolution
// of an attempt, or the one a person made by hand and the runner adopted
// (adoptionResult).
func (c *Circuit) takeAttempt(ctx context.Context, t *task, a *contracts.ResolutionAttempt, pause, event string) error {
	in := t.view.IdeaIntegration
	r := in.Resolution
	same := r.Resolved && in.Candidate == a.Candidate
	if latest := latestCommitted(r); latest != nil && latest.N != a.N {
		// What the resolver said and the runner found belongs to its latest
		// resolution, not to this one.
		r.ChangedPaths, r.OutsidePaths, r.Resolutions, r.OutsideChanges, r.Summary = nil, nil, nil, nil, ""
	}
	if !same {
		r.ReviewApproved = false
	} else if pause == contracts.ResolutionPauseNoReview || pause == contracts.ResolutionPauseFindings {
		r.ReviewApproved = true
	}
	if a.Outcome != contracts.OutcomeResolved {
		a.Reason = strings.TrimSpace("accepted by a person after: " + a.Outcome + " " + a.Reason)
		a.Outcome = contracts.OutcomeResolved
	}
	if _, ok := workflow.WithReviews(t.flow.def, workflow.GateDemand{Gate: workflow.GateIntegration}); !ok {
		// The flow has no review to run: accepting the attempt is the approval
		// checkResolution would otherwise ask for again.
		r.ReviewApproved = true
	}
	r.Resolved, r.AcceptedAttempt = true, a.N
	in.Candidate, in.CandidateTree = a.Candidate, a.CandidateTree
	in.Status, in.Checkpoint, in.Reason, in.Diagnostics = contracts.IntegrationOpPreparing, contracts.CheckpointCandidateCreated, "", ""
	c.integrationEvent(t, event, in.TargetTip, a.Candidate)
	if err := c.recordIntegration(ctx, t); err != nil {
		c.pauseRecord(ctx, t, fmt.Sprintf("the resolution %s was accepted, but the platform could not record it", shortSHA(a.Candidate)), err)
		return nil
	}
	c.reportIntegration(ctx, t)
	return c.checkResolution(ctx, t)
}

// latestCommitted is the latest attempt that committed a resolution.
func latestCommitted(r *contracts.IntegrationResolution) *contracts.ResolutionAttempt {
	for i := len(r.Attempts) - 1; i >= 0; i-- {
		if r.Attempts[i].Candidate != "" {
			return &r.Attempts[i]
		}
	}
	return nil
}
