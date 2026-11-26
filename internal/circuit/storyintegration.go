package circuit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"dor/internal/gitname"
	"dor/internal/work"
	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

// The integration of an idea (LifecycleStoryBranchV1) into its target branch
// is an operation apart from the development of its task, which ended with
// the idea finalized and ready to integrate: it never changes the status of
// the task, and nothing moves in the target while it prepares. Its state is
// ExecutionView.StoryIntegration, the latest operation of the idea:
//
//   - preparing: the runner creates the candidate branch
//     forge/integrations/<op> at the tip of the target, with the merge
//     --no-ff of the idea (always a merge commit, the target first).
//   - The candidate is created (checkpoint candidate_created): the
//     integration gate decides what it needs. The evidence of a check that
//     passed on the same tree under the same configuration is reused
//     (tree_identical: the usual case when the target did not move, as the
//     merge has the tree of the idea), a review is kept while the candidate
//     holds exactly the reviewed change (KeepGateReviews), and the rest runs
//     on the candidate, one at a time, in a worktree apart.
//   - ready (checkpoint checked): the gate holds; the candidate waits to be
//     published.
//   - no_changes: the idea adds nothing to the target. resolving: the merge
//     stopped on conflicts, left in the worktree of the candidate for the
//     conflict resolver (resolve.go), whose resolution is the candidate the
//     gate checks. stale: the idea moved. failed: the candidate could not
//     be prepared (an operational error, told apart from a conflict, with
//     the diagnostic of git) or a check of the gate failed.
//
// The branch of the idea is held under a lease, owned by the operation,
// while the runner prepares and checks the candidate. Every change of the
// state is recorded (Integrations); one that cannot be recorded fails the
// operation.
//
// The publication of the candidate (PublishIntegration) is what moves the
// target, and nothing else does:
//
//   - publishing (checkpoint checked): under the lease of the branch of the
//     idea, the runner advances the target from the tip the candidate was
//     merged on to exactly the candidate, with compare-and-swap. A target
//     that already holds it (an earlier attempt whose result was lost) is
//     integrated without publishing again.
//   - ref_advanced: the runner reported the target at the candidate. The
//     platform records it, then the operation is integrated (completed) and
//     its idea archived. A record that fails leaves it at ref_advanced, and
//     ReconcileIntegrations completes it later, without publishing again.
//   - stale: the target, the idea or the candidate branch moved; no_changes
//     when the target already contains the idea. A target checked out with
//     uncommitted changes, or a run of the publication that failed, leaves
//     the candidate ready to be published again, with the reason.
//
// CancelIntegration ends an operation that is not publishing: its runs are
// cancelled and the runner removes its candidate branch and worktrees,
// without touching the target or the idea. Every operation has a merge
// report: provisional while it runs, final once it ended (once cancelled,
// when what it left was removed).

// Ids of the work items of an integration: they are not steps of the flow.
const (
	stepIntegrationPrepare = "integration_prepare"
	stepIntegrationPublish = "integration_publish"
	stepIntegrationCancel  = "integration_cancel"
	stepIntegrationAdopt   = "integration_adopt"
)

var (
	integrationPrepareSchema = work.Schema{Required: []string{"outcome"}, Properties: map[string]string{"outcome": "string",
		"candidate_ref": "string", "candidate": "string", "candidate_tree": "string", "story_tip": "string", "idea_tip": "string", "story_tree": "string", "idea_tree": "string",
		"target_tip": "string", "target_tree": "string", "merge_base": "string", "fast_forward": "boolean", "worktree": "string",
		"conflicts": "array", "reason": "string", "diagnostics": "string", "cleaned": "array", "warnings": "array"}}
	integrationPublishSchema = work.Schema{Required: []string{"outcome"}, Properties: map[string]string{"outcome": "string",
		"candidate": "string", "target_tip": "string", "story_tip": "string", "idea_tip": "string", "already_integrated": "boolean", "reason": "string",
		"cleaned": "array", "warnings": "array"}}
	integrationAdoptSchema = work.Schema{Required: []string{"outcome"}, Properties: map[string]string{"outcome": "string",
		"candidate": "string", "candidate_tree": "string", "target_tip": "string", "story_tip": "string", "idea_tip": "string", "auto_merge_tree": "string",
		"conflicted": "array", "changed_paths": "array", "outside_paths": "array", "reason": "string", "diagnostics": "string",
		"cleaned": "array", "warnings": "array"}}
	integrationCancelSchema = work.Schema{Required: []string{"outcome"}, Properties: map[string]string{"outcome": "string",
		"cleaned": "array", "warnings": "array"}}
)

// IntegrationRequest asks the circuit to prepare the integration operation
// OperationID of the idea of a task into the branch Target. StoryTip is the
// tip of the branch of the idea the platform recorded as ready to integrate
// (empty: the one of the task); Title the title of the merge commit (empty:
// "Merge branch '<idea>' into <target>").
type IntegrationRequest struct {
	OperationID string
	Target      string
	StoryTip    string
	Title       string
}

// IntegrationRecord is where the integration operation of the idea of ExecutionID
// stands, as the circuit records it.
type IntegrationRecord struct {
	StoryID       string
	StoryBranchID string
	ExecutionID   string
	Integration   contracts.ExecutionStoryIntegration
}

// Integrations records the integration operations of ideas. Its methods are
// called under the mutex of the circuit.
type Integrations interface {
	// RecordIntegration stores the state of an integration operation:
	// its status, checkpoint, tips and candidate. It fails when the
	// operation cannot move there (it is not recorded, or it already
	// ended otherwise); the circuit then fails the operation.
	RecordIntegration(ctx context.Context, r IntegrationRecord) error
}

// SetIntegrations sets where the integration operations are recorded.
// Without it they are only kept in the task.
func (c *Circuit) SetIntegrations(i Integrations) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.integrations = i
}

// PrepareIntegration starts the integration operation req of the idea of
// the task id, once the idea is finalized and the task ended: the runner
// that holds its branches prepares the candidate. Asked again for the same
// operation it returns the task as it is. It fails with ErrConflict while
// another operation is in flight, when the idea is not ready to integrate
// at req.StoryTip, or when another operation holds the branch of the idea.
func (c *Circuit) PrepareIntegration(ctx context.Context, id string, req IntegrationRequest) (contracts.ExecutionView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.executions[id]
	if !ok {
		return contracts.ExecutionView{}, ErrNotFound
	}
	if in := t.view.StoryIntegration; in != nil && in.OperationID == req.OperationID {
		return c.viewLocked(ctx, t), nil
	}
	if err := t.canIntegrate(&req); err != nil {
		return contracts.ExecutionView{}, err
	}
	if c.publications != nil {
		held, err := c.publications.AcquireStoryBranchLease(ctx, t.view.StoryBranchID, req.OperationID)
		if err != nil {
			return contracts.ExecutionView{}, err
		}
		if !held {
			return contracts.ExecutionView{}, fmt.Errorf("%w: the branch of the idea %s is held by another operation", ErrConflict, t.view.Branch)
		}
	}
	title := req.Title
	if title == "" {
		title = fmt.Sprintf("Merge branch '%s' into %s", t.view.Branch, req.Target)
	}
	prev := t.view.StoryIntegration
	t.view.StoryIntegration = &contracts.ExecutionStoryIntegration{OperationID: req.OperationID, Status: contracts.IntegrationOpPreparing,
		Target: req.Target, StoryTip: req.StoryTip, StoryTree: t.storyTreeAt(req.StoryTip), CandidateRef: gitname.IntegrationRef(req.OperationID), Title: title}
	if err := c.enqueueIntegrationPrepare(ctx, t); err != nil {
		t.view.StoryIntegration = prev
		c.releaseIntegrationLease(ctx, t, req.OperationID)
		return contracts.ExecutionView{}, err
	}
	t.view.UpdatedAt = c.clock()
	if err := c.save(ctx, t); err != nil {
		return contracts.ExecutionView{}, err
	}
	return c.viewLocked(ctx, t), nil
}

// canIntegrate checks that the idea of t can be integrated as req asks, and
// completes the tip of the idea req leaves empty.
func (t *execution) canIntegrate(req *IntegrationRequest) error {
	switch {
	case t.flow == nil || t.view.Flow == nil:
		return fmt.Errorf("%w: the flow of the task is not available", ErrConflict)
	case !t.storyBranches():
		return fmt.Errorf("%w: the task does not run with a branch per idea (%s)", ErrInvalid, t.view.Lifecycle)
	case gitname.IntegrationRef(req.OperationID) == "":
		return fmt.Errorf("%w: %q cannot name the candidate branch of an integration", ErrInvalid, req.OperationID)
	case !gitname.Valid(req.Target) || req.Target == "HEAD":
		return fmt.Errorf("%w: invalid target branch %q", ErrInvalid, req.Target)
	case !t.finalized() || (t.view.Status != contracts.ExecutionTestsGreen && t.view.Status != contracts.ExecutionDelivered):
		return fmt.Errorf("%w: the idea of task %s is not ready to integrate (%s)", ErrConflict, t.view.ID, t.view.Status)
	case t.view.StoryTipSHA == "":
		return fmt.Errorf("%w: the branch of the idea has no tip", ErrConflict)
	}
	if in := t.view.StoryIntegration; in != nil && integrationInFlight(in.Status) {
		return fmt.Errorf("%w: the integration %s of the idea is %s", ErrConflict, in.OperationID, in.Status)
	} else if in != nil && (in.Status == contracts.IntegrationOpIntegrated || in.Status == contracts.IntegrationOpNoChanges) {
		return fmt.Errorf("%w: the idea is already in %s (integration %s, %s)", ErrConflict, in.Target, in.OperationID, in.Status)
	}
	if req.StoryTip == "" {
		req.StoryTip = t.view.StoryTipSHA
	}
	if req.StoryTip != t.view.StoryTipSHA {
		return fmt.Errorf("%w: the idea is ready at %s, not at %s", ErrConflict, shortSHA(t.view.StoryTipSHA), shortSHA(req.StoryTip))
	}
	return nil
}

// integrationInFlight reports whether an integration operation in status
// has not ended.
func integrationInFlight(status string) bool {
	switch status {
	case contracts.IntegrationOpPreparing, contracts.IntegrationOpResolving, contracts.IntegrationOpReady, contracts.IntegrationOpPublishing:
		return true
	}
	return false
}

// storyTreeAt is the git tree of the tip of the idea, when the platform knows
// it ("" otherwise: the runner reports it).
func (t *execution) storyTreeAt(tip string) string {
	if f := t.view.Finalization; f != nil && f.Tip == tip && f.Tree != "" {
		return f.Tree
	}
	if tip == t.view.StoryTipSHA {
		return t.view.StoryTipTree
	}
	return ""
}

// enqueueIntegrationPrepare queues the preparation of the candidate on the
// runner that holds the branches of the task; only a runner that runs the
// kinds of the branches of ideas gets it.
func (c *Circuit) enqueueIntegrationPrepare(ctx context.Context, t *execution) error {
	in := t.view.StoryIntegration
	in.Status, in.Checkpoint, in.Reason, in.Diagnostics = contracts.IntegrationOpPreparing, "", "", ""
	in.Preparations++
	spec := contracts.IntegrationPrepareSpec{OperationID: in.OperationID, StoryID: t.req.StoryID, StoryBranch: t.view.Branch, StoryTip: in.StoryTip,
		Target: in.Target, CandidateRef: in.CandidateRef, Title: in.Title}
	return c.enqueue(ctx, t, stepIntegrationPrepare, contracts.KindIntegrationPrepare, in.StoryTip, t.view.OwnerRunner, integrationPrepareSchema,
		contracts.RunnerAction{IntegrationPrepare: &spec}, attempt{operation: in.OperationID})
}

// integrationWorkspace locates the code of an action of the integration:
// the repository of the task, with the branch of the idea and the target;
// for the checks of the gate, the candidate they run on.
func (t *execution) integrationWorkspace(check bool) *contracts.Workspace {
	in := t.view.StoryIntegration
	ws := &contracts.Workspace{RepoPath: t.view.RepoPath, RepoURL: t.view.RepoURL, Branch: t.view.Branch, BaseRef: in.Target,
		ContextRepos: t.req.ContextRepos, StoryBranch: true, StoryBaseSHA: t.view.StoryBaseSHA}
	if check {
		ws.Integration = &contracts.WorkspaceIntegration{OperationID: in.OperationID,
			CandidateBranch: strings.TrimPrefix(in.CandidateRef, "refs/heads/"), Candidate: in.Candidate}
	}
	return ws
}

// awaitsIntegration reports whether ex is the run the integration of the
// idea awaits: of its current operation, while it prepares (the latest
// preparation), checks its candidate (the latest run of the step), publishes
// it (the latest publication, until the target reached it) or, once
// cancelled, removes what it left (the latest removal).
func (t *execution) awaitsIntegration(ex *attempt) bool {
	in := t.view.StoryIntegration
	if in == nil || in.OperationID != ex.operation {
		return false
	}
	switch ex.kind {
	case contracts.KindIntegrationPrepare:
		return in.Status == contracts.IntegrationOpPreparing && in.Checkpoint == "" && t.latestOf(ex.operation, ex.kind) == ex
	case contracts.KindIntegrationPublish:
		return in.Status == contracts.IntegrationOpPublishing && in.Checkpoint == contracts.CheckpointChecked && t.latestOf(ex.operation, ex.kind) == ex
	case contracts.KindIntegrationCancel:
		return in.Status == contracts.IntegrationOpCancelled && t.latestOf(ex.operation, ex.kind) == ex
	case contracts.KindResolveConflicts:
		return in.Status == contracts.IntegrationOpResolving && in.Resolution != nil && in.Resolution.Pause == nil &&
			in.Resolution.Adopting == nil && t.latestOf(ex.operation, ex.kind) == ex
	case contracts.KindIntegrationAdopt:
		return in.Status == contracts.IntegrationOpResolving && in.Resolution != nil && in.Resolution.Pause == nil &&
			t.latestOf(ex.operation, ex.kind) == ex
	}
	return in.Status == contracts.IntegrationOpPreparing && in.Checkpoint == contracts.CheckpointCandidateCreated && t.latest(ex.stepID) == ex
}

// latestOf is the latest execution of kind of the integration operation op.
func (t *execution) latestOf(op, kind string) *attempt {
	for i := len(t.attempts) - 1; i >= 0; i-- {
		if ex := t.attempts[i]; ex.operation == op && ex.kind == kind {
			return ex
		}
	}
	return nil
}

// integrationResult applies the result of an execution of the integration
// of the idea: a preparation, a check of the gate on the candidate, its
// publication or the removal of what a cancelled operation left. Only the
// awaited run counts.
func (c *Circuit) integrationResult(ctx context.Context, t *execution, ex *attempt, output json.RawMessage) error {
	switch ex.kind {
	case contracts.KindIntegrationPrepare:
		var out contracts.IntegrationPrepareOutput
		if err := json.Unmarshal(output, &out); err != nil {
			return err
		}
		ex.outcome = out.Outcome
		if !t.awaitsIntegration(ex) {
			ex.message = "the integration no longer awaits this preparation: result ignored"
			return nil
		}
		return c.integrationPrepared(ctx, t, out)
	case contracts.KindIntegrationPublish:
		var out contracts.IntegrationPublishOutput
		if err := json.Unmarshal(output, &out); err != nil {
			return err
		}
		ex.outcome = out.Outcome
		if !t.awaitsIntegration(ex) {
			ex.message = "the integration no longer awaits this publication: result ignored"
			return nil
		}
		c.integrationPublished(ctx, t, out)
		return nil
	case contracts.KindIntegrationCancel:
		var out contracts.IntegrationCancelOutput
		if err := json.Unmarshal(output, &out); err != nil {
			return err
		}
		ex.outcome = out.Outcome
		if !t.awaitsIntegration(ex) {
			ex.message = "the integration no longer awaits this removal: result ignored"
			return nil
		}
		c.integrationDiscarded(ctx, t, out.Cleaned, out.Warnings)
		return nil
	case contracts.KindResolveConflicts:
		var out contracts.ResolveConflictsOutput
		if err := json.Unmarshal(output, &out); err != nil {
			return err
		}
		ex.outcome = out.Outcome
		if !t.awaitsIntegration(ex) {
			ex.message = "the integration no longer awaits this resolution: result ignored"
			return nil
		}
		return c.resolutionResult(ctx, t, ex, out)
	case contracts.KindIntegrationAdopt:
		var out contracts.IntegrationAdoptOutput
		if err := json.Unmarshal(output, &out); err != nil {
			return err
		}
		ex.outcome = out.Outcome
		if !t.awaitsIntegration(ex) {
			ex.message = "the integration no longer awaits this adoption: result ignored"
			return nil
		}
		return c.adoptionResult(ctx, t, ex, out)
	}
	step, ok := t.flow.step(ex.stepID)
	if !ok {
		ex.message = fmt.Sprintf("step %q is not in the flow of the task", ex.stepID)
		return nil
	}
	return c.integrationChecked(ctx, t, step, ex, output)
}

// integrationPrepared applies the outcome of the preparation: a candidate
// goes to the gate; any other outcome ends the preparation.
func (c *Circuit) integrationPrepared(ctx context.Context, t *execution, out contracts.IntegrationPrepareOutput) error {
	in := t.view.StoryIntegration
	in.TargetTip, in.MergeBase, in.FastForward = out.TargetTip, out.MergeBase, out.FastForward
	if out.StoryTree != "" {
		in.StoryTree = out.StoryTree
	}
	switch out.Outcome {
	case contracts.OutcomePrepared:
		if out.Candidate == "" || out.CandidateTree == "" || out.TargetTip == "" || out.CandidateRef != in.CandidateRef {
			c.stopIntegration(ctx, t, contracts.IntegrationOpFailed, "the runner reported a prepared candidate without its commit, tree, target tip or branch", "")
			return nil
		}
		in.Candidate, in.CandidateTree, in.Checkpoint = out.Candidate, out.CandidateTree, contracts.CheckpointCandidateCreated
		c.integrationEvent(t, contracts.ReasonCandidateCreated, out.TargetTip, out.Candidate)
		if err := c.recordIntegration(ctx, t); err != nil {
			c.stopIntegration(ctx, t, contracts.IntegrationOpFailed, fmt.Sprintf("the candidate %s was created, but the platform could not record it", shortSHA(out.Candidate)), err.Error())
			return nil
		}
		c.reportIntegration(ctx, t)
		demand, cand := t.integrationDemand(), t.integrationCandidate()
		l, _ := workflowdef.ApplyGate(t.ledger(), demand, cand, t.flow.hashes, c.clock())
		// The candidate holds exactly the reviewed change when it has the
		// tree of the idea: no conflict was resolved on a prepared one.
		l = workflowdef.KeepGateReviews(l, demand, cand, in.StoryTip, in.StoryTree != "" && in.CandidateTree == in.StoryTree, t.flow.hashes, c.clock())
		t.setLedger(l)
		return c.checkIntegration(ctx, t)
	case contracts.OutcomeNoChanges:
		in.Checkpoint = contracts.CheckpointCompleted
		c.stopIntegration(ctx, t, contracts.IntegrationOpNoChanges, out.Reason, out.Diagnostics)
	case contracts.OutcomeConflicts:
		in.Conflicts = slices.Clone(out.Conflicts)
		c.stopIntegration(ctx, t, contracts.IntegrationOpResolving, out.Reason, out.Diagnostics)
		c.startResolution(ctx, t)
	case contracts.OutcomeStoryMoved:
		c.stopIntegration(ctx, t, contracts.IntegrationOpStale, out.Reason, "")
	case contracts.OutcomeOperationalError:
		c.stopIntegration(ctx, t, contracts.IntegrationOpFailed, out.Reason, out.Diagnostics)
	default:
		c.stopIntegration(ctx, t, contracts.IntegrationOpFailed, fmt.Sprintf("the runner reported the unknown preparation outcome %q", out.Outcome),
			strings.TrimSpace(out.Reason+"\n"+out.Diagnostics))
	}
	return nil
}

// integrationDemand is what the integration gate demands of the candidate.
// Like the requirements of a stage, a check whose step was skipped by its
// condition is not demanded.
func (t *execution) integrationDemand() workflowdef.GateDemand {
	d := workflowdef.GateRequirements(t.flow.def, workflowdef.GateIntegration, t.req.Risk, t.taskComplexities(), false, t.taskSafeties()...)
	if t.resolvedCandidate() && !t.view.StoryIntegration.Resolution.ReviewApproved {
		// An adversary reviews the conflicts an agent resolved.
		d, _ = workflowdef.WithReviews(t.flow.def, d)
	} else if t.resolvedCandidate() {
		// A person accepted the resolution without the review (the flow has
		// none, or the adversary's findings were weighed): its other checks stay.
		d.Checks = slices.DeleteFunc(d.Checks, func(r workflowdef.CheckView) bool { return r.Type == workflowdef.CheckReview })
	}
	d.Checks = slices.DeleteFunc(d.Checks, func(r workflowdef.CheckView) bool {
		st := t.flowStep(r.StepID)
		return st != nil && st.Status == string(workflowdef.StepSkipped)
	})
	return d
}

// integrationCandidate is the candidate the gate checks: the merge commit.
func (t *execution) integrationCandidate() workflowdef.Candidate {
	in := t.view.StoryIntegration
	return workflowdef.Candidate{Commit: in.Candidate, Tree: in.CandidateTree}
}

// checkIntegration runs the first check the candidate still lacks, in the
// order of the flow, one at a time, renewing the lease of the branch of the
// idea; once none is left the candidate is ready.
func (c *Circuit) checkIntegration(ctx context.Context, t *execution) error {
	in := t.view.StoryIntegration
	pending := workflowdef.GatePending(t.ledger(), t.integrationDemand(), t.integrationCandidate(), t.flow.hashes)
	if len(pending) == 0 {
		return c.integrationReady(ctx, t)
	}
	if !c.holdIntegrationLease(ctx, t) {
		return nil
	}
	step, ok := t.flow.step(pending[0].StepID)
	switch {
	case ok && step.Kind == workflowdef.KindTool:
		tool := t.flow.tools[step.Tool]
		tool.Command, tool.TargetCommit, tool.TaskBase = slices.Clone(tool.Command), in.Candidate, ""
		return c.enqueue(ctx, t, step.ID, "tool", in.Candidate, t.view.OwnerRunner, toolSchema, contracts.RunnerAction{Tool: &tool},
			attempt{gate: workflowdef.GateIntegration, operation: in.OperationID})
	case ok && step.Kind == workflowdef.KindAgent:
		// The reviewer reviews the candidate in a session of its own.
		agentType := step.AgentType
		if agentType == "" {
			agentType = t.req.AgentType
		}
		spec := &contracts.AgentSpec{AgentType: agentType, Model: t.modelFor(step), Spec: t.req.Spec, SessionID: newUUID(),
			TestCommand: t.flow.testCommand, Output: step.Output}
		t.renderPrompt(step, spec, nil)
		spec.Instructions = t.instructions(step, spec, nil)
		if spec.Prompt != "" {
			spec.Prompt += t.checksAlreadyPassedNote()
		}
		if t.resolvedCandidate() && spec.Prompt != "" {
			spec.Prompt += resolutionReviewNote(in)
		}
		return c.enqueue(ctx, t, step.ID, "agent", in.Candidate, t.view.OwnerRunner, agentSchema, contracts.RunnerAction{Agent: spec},
			attempt{gate: workflowdef.GateIntegration, operation: in.OperationID, promptRef: spec.PromptRef, promptSha256: spec.PromptSha256})
	}
	c.stopIntegration(ctx, t, contracts.IntegrationOpFailed, fmt.Sprintf("check %s of the integration gate has no current evidence on the candidate %s and is not produced by a tool or an agent, so it cannot run on it",
		pending[0].ID, shortSHA(in.Candidate)), "")
	return nil
}

// integrationChecked applies the result of a check of the gate run on the
// candidate. Only the awaited run counts; one that fails, or that changes
// the candidate, fails the operation: the target did not move.
func (c *Circuit) integrationChecked(ctx context.Context, t *execution, step workflowdef.Step, ex *attempt, output json.RawMessage) error {
	var (
		passed                 bool
		diag, reported, tree   string
		changed, whyNotPassing string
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
		passed, diag, whyNotPassing = len(blocking) == 0, findingsText(blocking), "has findings"
		if out.Outcome == contracts.OutcomeNeedsHuman {
			// There is no session to resume in the middle of the
			// integration: a person decides with the request.
			passed, diag, whyNotPassing = false, needsHumanText(out.NeedsHuman), "stopped for a person"
		} else if out.Commit != "" && out.Commit != ex.targetCommit {
			changed = out.Commit
		}
	case "tool":
		var out contracts.ToolOutput
		if err := json.Unmarshal(output, &out); err != nil {
			return err
		}
		ex.outcome = out.Outcome
		passed, reported, tree = out.Outcome == contracts.OutcomeTestsPassed, out.TargetCommit, out.TargetTree
		if !passed {
			diag, whyNotPassing = diagnostics(&out), "failed"
			if out.Outcome != contracts.OutcomeTestsFailed {
				whyNotPassing = "could not run (" + out.Classification + ")"
			}
		}
		if out.Commit != "" && out.Commit != out.TargetCommit {
			changed = out.Commit
		}
	default:
		return nil
	}
	awaited := t.awaitsIntegration(ex)
	in := t.view.StoryIntegration
	head := ""
	if in != nil {
		head = in.Candidate
	}
	check := t.flow.checks[step.ID]
	verdict := c.recordCheckOn(t, step, ex, check, passed, diag, reported, tree, head)
	switch {
	case !awaited || verdict == workflowdef.VerdictDuplicate:
		if !awaited {
			ex.message = "the integration no longer awaits this check: result ignored"
		}
		return nil
	case verdict == workflowdef.VerdictRejected:
		// Its evidence went stale while it ran: it runs again.
		return c.checkIntegration(ctx, t)
	case changed != "":
		c.stopIntegration(ctx, t, contracts.IntegrationOpFailed, fmt.Sprintf("%s changed the candidate %s of the integration", step.ID, shortSHA(in.Candidate)),
			fmt.Sprintf("A check of the candidate must not change it: %s committed %s on it.", step.ID, changed))
		return nil
	case !passed && t.resolvedCandidate() && check.Type == workflowdef.CheckReview:
		// The resolution merges and its tests pass; only the adversary objects:
		// keep the candidate and let a person decide (accept it, ask the
		// resolver again or cancel), instead of looping on it or discarding it.
		c.pauseResolution(ctx, t, contracts.ResolutionPauseFindings, fmt.Sprintf("the adversary has findings on the resolution %s, which merges and passes its other checks: a person accepts it, asks for it again or cancels the integration\n\n%s",
			shortSHA(in.Candidate), tail(strings.TrimSpace(diag), 2000)), nil)
		return nil
	case !passed && t.resolvedCandidate() && in.Resolution.AcceptedAttempt != 0:
		// A person took this resolution: it does not go back to the resolver. The
		// operation fails with its candidate, which the person can still integrate
		// with a reason (or replace with a correction).
		c.stopIntegration(ctx, t, contracts.IntegrationOpFailed, fmt.Sprintf("check %s %s on the resolution %s that a person accepted (merge of %s into %s at %s)",
			check.ID, whyNotPassing, shortSHA(in.Candidate), t.view.Branch, in.Target, shortSHA(in.TargetTip)), diag)
		return nil
	case !passed && t.resolvedCandidate():
		// The resolution of the conflicts does not hold: the resolver
		// corrects it while its budget lasts.
		c.resolutionRejected(ctx, t, fmt.Sprintf("check %s %s on the resolved candidate %s", check.ID, whyNotPassing, shortSHA(in.Candidate)), diag)
		return nil
	case !passed:
		c.stopIntegration(ctx, t, contracts.IntegrationOpFailed, fmt.Sprintf("check %s %s on the candidate %s (merge of %s into %s at %s)",
			check.ID, whyNotPassing, shortSHA(in.Candidate), t.view.Branch, in.Target, shortSHA(in.TargetTip)), diag)
		return nil
	}
	return c.checkIntegration(ctx, t)
}

// integrationReady ends the preparation once the gate holds on the
// candidate: it waits to be published.
func (c *Circuit) integrationReady(ctx context.Context, t *execution) error {
	in := t.view.StoryIntegration
	in.Status, in.Checkpoint, in.Reason, in.Diagnostics = contracts.IntegrationOpReady, contracts.CheckpointChecked, "", ""
	if err := c.recordIntegration(ctx, t); err != nil {
		in.Checkpoint = contracts.CheckpointCandidateCreated
		if t.resolvedCandidate() {
			// The resolution passed its gate: a person records it again by accepting it.
			c.pauseRecord(ctx, t, fmt.Sprintf("the resolution %s passed its gate, but the platform could not record it", shortSHA(in.Candidate)), err)
			return nil
		}
		c.stopIntegration(ctx, t, contracts.IntegrationOpFailed, fmt.Sprintf("the candidate %s passed its gate, but the platform could not record it", shortSHA(in.Candidate)), err.Error())
		return nil
	}
	c.integrationEvent(t, contracts.ReasonCandidateChecked, in.TargetTip, in.Candidate)
	c.releaseIntegrationLease(ctx, t, in.OperationID)
	c.reportIntegration(ctx, t)
	return nil
}

// stopIntegration ends the preparation in status (no_changes, resolving,
// stale or failed): see endIntegration. A merge in conflict is left for its
// resolution; the target did not move.
func (c *Circuit) stopIntegration(ctx context.Context, t *execution, status, reason, diagnostics string) {
	event := map[string]string{contracts.IntegrationOpNoChanges: contracts.ReasonNoChanges, contracts.IntegrationOpResolving: contracts.ReasonConflicts,
		contracts.IntegrationOpStale: contracts.ReasonStoryMoved}[status]
	if event == "" {
		event = contracts.ReasonIntegrationFail
	}
	c.endIntegration(ctx, t, status, event, reason, diagnostics)
}

// endIntegration leaves the operation in status with the event: the lease of
// the branch of the idea is given back, the state recorded and the merge
// report brought up to date (final once the operation ended).
func (c *Circuit) endIntegration(ctx context.Context, t *execution, status, event, reason, diagnostics string) {
	in := t.view.StoryIntegration
	in.Status, in.Reason, in.Diagnostics = status, reason, diagnostics
	c.integrationEvent(t, event, in.TargetTip, in.Candidate)
	c.releaseIntegrationLease(ctx, t, in.OperationID)
	if err := c.recordIntegration(ctx, t); err != nil {
		in.Reason = strings.TrimSpace(in.Reason + " (the platform could not record it: " + err.Error() + ")")
	}
	c.reportIntegration(ctx, t)
}

// integrationEvent records a step of the integration in the events of the
// task, under the work item that took it: the preparation, the publication
// or the cancellation.
func (c *Circuit) integrationEvent(t *execution, reason, old, new string) {
	step := stepIntegrationPrepare
	switch in := t.view.StoryIntegration; {
	case reason == contracts.ReasonCancelled:
		step = stepIntegrationCancel
	case in != nil && in.Publications > 0:
		step = stepIntegrationPublish
	}
	t.view.Events = append(t.view.Events, contracts.ExecutionEvent{At: c.clock(), Kind: contracts.EventIntegration, StepID: step,
		Reason: reason, OldCommit: old, NewCommit: new})
}

// recordIntegration records the state of the integration, if the circuit
// records them.
func (c *Circuit) recordIntegration(ctx context.Context, t *execution) error {
	if c.integrations == nil {
		return nil
	}
	return c.integrations.RecordIntegration(ctx, IntegrationRecord{StoryID: t.req.StoryID, StoryBranchID: t.view.StoryBranchID, ExecutionID: t.view.ID,
		Integration: cloneIntegration(*t.view.StoryIntegration)})
}

// cloneIntegration copies an integration operation with its own slices.
func cloneIntegration(in contracts.ExecutionStoryIntegration) contracts.ExecutionStoryIntegration {
	in.Conflicts, in.Cleaned, in.Warnings = slices.Clone(in.Conflicts), slices.Clone(in.Cleaned), slices.Clone(in.Warnings)
	in.Resolution = cloneResolution(in.Resolution)
	if in.Override != nil {
		copied := *in.Override
		copied.Checks = slices.Clone(copied.Checks)
		in.Override = &copied
	}
	return in
}

// holdIntegrationLease renews the lease of the branch of the idea for the
// operation, and reports whether it holds it; when it does not, the
// operation fails.
func (c *Circuit) holdIntegrationLease(ctx context.Context, t *execution) bool {
	if c.publications == nil {
		return true
	}
	in := t.view.StoryIntegration
	held, err := c.publications.AcquireStoryBranchLease(ctx, t.view.StoryBranchID, in.OperationID)
	switch {
	case err != nil:
		c.stopIntegration(ctx, t, contracts.IntegrationOpFailed, fmt.Sprintf("the lease of the branch of the idea %s could not be renewed", t.view.Branch), err.Error())
	case !held:
		c.stopIntegration(ctx, t, contracts.IntegrationOpFailed, fmt.Sprintf("the branch of the idea %s is held by another operation", t.view.Branch), "")
	}
	return err == nil && held
}

// releaseIntegrationLease gives back the lease of the branch of the idea the
// operation op holds, if any.
func (c *Circuit) releaseIntegrationLease(ctx context.Context, t *execution, op string) {
	if c.publications != nil {
		// A lease left behind expires: the error changes nothing else.
		_ = c.publications.ReleaseStoryBranchLease(ctx, t.view.StoryBranchID, op)
	}
}

// integrationItemFailed applies the failure for good of the awaited run ex
// of the operation (the runner could not run it, or its lease expired with
// no attempts left): a preparation or a check fails the operation; a
// publication leaves the candidate ready to be published again, as nothing
// says whether the target moved; a removal ends the cancellation with what
// it could not remove.
func (c *Circuit) integrationItemFailed(ctx context.Context, t *execution, ex *attempt, reason, message string) {
	if !t.awaitsIntegration(ex) {
		return
	}
	if ex.endedAt == nil {
		now := c.clock()
		ex.endedAt = &now
	}
	switch ex.kind {
	case contracts.KindIntegrationPublish:
		c.publishHeld(ctx, t, fmt.Sprintf("%s: nothing says whether %s moved; publishing again finds out, without publishing twice", reason,
			t.view.StoryIntegration.Target), message)
	case contracts.KindResolveConflicts:
		c.resolutionFailed(ctx, t, ex, reason, message)
	case contracts.KindIntegrationAdopt:
		c.adoptionFailed(ctx, t, strings.TrimSpace("the manual resolution could not be verified ("+reason+") "+message), message)
	case contracts.KindIntegrationCancel:
		c.integrationDiscarded(ctx, t, nil, []string{strings.TrimSpace(fmt.Sprintf("the candidate branch and the worktrees of the operation could not be removed (%s): %s",
			reason, message))})
	default:
		c.stopIntegration(ctx, t, contracts.IntegrationOpFailed, reason, message)
	}
}

// IntegrationPublishRequest asks the circuit to publish Candidate, the
// checked candidate of the integration operation OperationID, into its
// target branch.
type IntegrationPublishRequest struct {
	OperationID string
	Candidate   string
}

// PublishIntegration publishes the checked candidate of the integration
// operation req.OperationID of the idea of the task id into its target: the
// runner that holds its branches advances the target to exactly that
// candidate, under the lease of the branch of the idea, and nothing is
// pushed. Asked again while it publishes, or once it is integrated, it
// returns the task as it is. It fails with ErrConflict when the operation is
// not the current one of the idea, the candidate is another one, it is not
// ready to be published, or another operation holds the branch of the idea.
func (c *Circuit) PublishIntegration(ctx context.Context, id string, req IntegrationPublishRequest) (contracts.ExecutionView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.executions[id]
	if !ok {
		return contracts.ExecutionView{}, ErrNotFound
	}
	in, err := t.currentIntegration(req.OperationID)
	if err != nil {
		return contracts.ExecutionView{}, err
	}
	if req.Candidate == "" || req.Candidate != in.Candidate {
		return contracts.ExecutionView{}, fmt.Errorf("%w: the candidate of the integration %s is %q, not %q", ErrConflict, in.OperationID, in.Candidate, req.Candidate)
	}
	switch in.Status {
	case contracts.IntegrationOpPublishing, contracts.IntegrationOpIntegrated:
		return c.viewLocked(ctx, t), nil
	case contracts.IntegrationOpReady:
	default:
		return contracts.ExecutionView{}, fmt.Errorf("%w: the integration %s is %s: only a checked candidate is published", ErrConflict, in.OperationID, in.Status)
	}
	if c.publications != nil {
		held, err := c.publications.AcquireStoryBranchLease(ctx, t.view.StoryBranchID, in.OperationID)
		if err != nil {
			return contracts.ExecutionView{}, err
		}
		if !held {
			return contracts.ExecutionView{}, fmt.Errorf("%w: the branch of the idea %s is held by another operation", ErrConflict, t.view.Branch)
		}
	}
	prev := cloneIntegration(*in)
	in.Status, in.Reason, in.Diagnostics = contracts.IntegrationOpPublishing, "", ""
	in.Publications++
	if err := c.enqueueIntegrationPublish(ctx, t); err != nil {
		*in = prev
		c.releaseIntegrationLease(ctx, t, in.OperationID)
		return contracts.ExecutionView{}, err
	}
	// The platform recorded the request already: this record only repeats
	// it, and the next step records the state anyway.
	_ = c.recordIntegration(ctx, t)
	c.reportIntegration(ctx, t)
	t.view.UpdatedAt = c.clock()
	if err := c.save(ctx, t); err != nil {
		return contracts.ExecutionView{}, err
	}
	return c.viewLocked(ctx, t), nil
}

// currentIntegration is the integration operation op of the idea of t, which
// must be its current one, with the flow of the task available.
func (t *execution) currentIntegration(op string) (*contracts.ExecutionStoryIntegration, error) {
	in := t.view.StoryIntegration
	switch {
	case t.flow == nil || t.view.Flow == nil:
		return nil, fmt.Errorf("%w: the flow of the task is not available", ErrConflict)
	case in == nil:
		return nil, fmt.Errorf("%w: the idea of task %s has no integration %s", ErrConflict, t.view.ID, op)
	case in.OperationID != op:
		return nil, fmt.Errorf("%w: the integration of the idea of task %s is %s, not %s", ErrConflict, t.view.ID, in.OperationID, op)
	}
	return in, nil
}

// enqueueIntegrationPublish queues the publication of the candidate on the
// runner that holds the branches of the task.
func (c *Circuit) enqueueIntegrationPublish(ctx context.Context, t *execution) error {
	in := t.view.StoryIntegration
	spec := contracts.IntegrationPublishSpec{OperationID: in.OperationID, StoryID: t.req.StoryID, StoryBranch: t.view.Branch, StoryTip: in.StoryTip,
		Target: in.Target, TargetTip: in.TargetTip, CandidateRef: in.CandidateRef, Candidate: in.Candidate,
		RepointCandidateRef: in.Resolution != nil && in.Resolution.AcceptedAttempt != 0}
	return c.enqueue(ctx, t, stepIntegrationPublish, contracts.KindIntegrationPublish, in.Candidate, t.view.OwnerRunner, integrationPublishSchema,
		contracts.RunnerAction{IntegrationPublish: &spec}, attempt{operation: in.OperationID})
}

// integrationPublished applies the outcome of the publication: a target that
// holds the candidate completes the operation; one that moved makes it stale,
// or leaves nothing to integrate when it already contains the idea; one that
// could not advance leaves the candidate ready to be published again.
func (c *Circuit) integrationPublished(ctx context.Context, t *execution, out contracts.IntegrationPublishOutput) {
	in := t.view.StoryIntegration
	switch out.Outcome {
	case contracts.OutcomeIntegrated:
		in.Result, in.Checkpoint = in.Candidate, contracts.CheckpointRefAdvanced
		in.Cleaned, in.Warnings = slices.Clone(out.Cleaned), slices.Clone(out.Warnings)
		c.integrationEvent(t, contracts.ReasonIntegrated, in.TargetTip, in.Candidate)
		c.completeIntegration(ctx, t)
	case contracts.OutcomeNoChanges:
		in.Checkpoint = contracts.CheckpointCompleted
		in.Cleaned, in.Warnings = slices.Clone(out.Cleaned), slices.Clone(out.Warnings)
		c.stopIntegration(ctx, t, contracts.IntegrationOpNoChanges, out.Reason, "")
	case contracts.OutcomeStale:
		in.Cleaned, in.Warnings = slices.Clone(out.Cleaned), slices.Clone(out.Warnings)
		c.endIntegration(ctx, t, contracts.IntegrationOpStale, contracts.ReasonStale, out.Reason, "")
	case contracts.OutcomeBlocked:
		c.publishHeld(ctx, t, out.Reason, "")
	default:
		c.publishHeld(ctx, t, fmt.Sprintf("the runner reported the unknown publication outcome %q: nothing says whether %s moved; publishing again finds out",
			out.Outcome, in.Target), out.Reason)
	}
}

// completeIntegration ends an operation whose target reached its candidate
// (checkpoint ref_advanced): the platform records it there, then integrated
// (checkpoint completed), which archives the idea; the lease is given back
// and the merge report is final. When a record fails the operation stays at
// ref_advanced: ReconcileIntegrations completes it later, without
// publishing again.
func (c *Circuit) completeIntegration(ctx context.Context, t *execution) {
	in := t.view.StoryIntegration
	if err := c.recordIntegration(ctx, t); err != nil {
		c.integrationUnrecorded(t, err)
		return
	}
	in.Status, in.Checkpoint, in.Reason, in.Diagnostics = contracts.IntegrationOpIntegrated, contracts.CheckpointCompleted, "", ""
	if err := c.recordIntegration(ctx, t); err != nil {
		in.Status, in.Checkpoint = contracts.IntegrationOpPublishing, contracts.CheckpointRefAdvanced
		c.integrationUnrecorded(t, err)
		return
	}
	c.releaseIntegrationLease(ctx, t, in.OperationID)
	c.reportIntegration(ctx, t)
}

// integrationUnrecorded says why an operation whose target reached the
// candidate waits at ref_advanced.
func (c *Circuit) integrationUnrecorded(t *execution, err error) {
	in := t.view.StoryIntegration
	in.Reason = fmt.Sprintf("%s reached the candidate %s, but the platform could not record it yet: it is completed later, without publishing again",
		in.Target, shortSHA(in.Candidate))
	in.Diagnostics = err.Error()
}

// publishHeld brings the operation back to ready when its candidate was not
// published: the target is checked out with uncommitted changes (nothing
// moved), or the run of the publication did not finish (and nothing says
// whether the target moved: publishing again finds out, and a target that
// already holds the candidate is integrated without publishing twice). The
// candidate is kept and the lease given back.
func (c *Circuit) publishHeld(ctx context.Context, t *execution, reason, diagnostics string) {
	in := t.view.StoryIntegration
	in.Status, in.Checkpoint, in.Reason, in.Diagnostics = contracts.IntegrationOpReady, contracts.CheckpointChecked, reason, diagnostics
	c.integrationEvent(t, contracts.ReasonNotPublished, in.TargetTip, in.Candidate)
	c.releaseIntegrationLease(ctx, t, in.OperationID)
	if err := c.recordIntegration(ctx, t); err != nil {
		in.Reason = strings.TrimSpace(in.Reason + " (the platform could not record it: " + err.Error() + ")")
	}
	c.reportIntegration(ctx, t)
}

// CancelIntegration cancels the integration operation op of the idea of the
// task id while it prepares, waits for its conflicts to be resolved or waits
// to be published: the operation is recorded as cancelled first (the idea is
// ready to integrate again), then its runs in flight are cancelled and the
// runner that holds its branches removes its candidate branch and
// worktrees, keeping what they held uncommitted under a hidden ref; neither
// the target nor the branch of the idea is touched. Asked again once
// cancelled, it returns the task as it is. It fails with ErrConflict while
// the candidate is being published or once the operation ended otherwise.
func (c *Circuit) CancelIntegration(ctx context.Context, id, op string) (contracts.ExecutionView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.executions[id]
	if !ok {
		return contracts.ExecutionView{}, ErrNotFound
	}
	in, err := t.currentIntegration(op)
	if err != nil {
		return contracts.ExecutionView{}, err
	}
	switch in.Status {
	case contracts.IntegrationOpCancelled:
		return c.viewLocked(ctx, t), nil
	case contracts.IntegrationOpPreparing, contracts.IntegrationOpResolving, contracts.IntegrationOpReady:
	case contracts.IntegrationOpPublishing:
		return contracts.ExecutionView{}, fmt.Errorf("%w: the candidate of the integration %s is being published into %s: it ends integrated, stale or ready again, and cannot be cancelled meanwhile",
			ErrConflict, op, in.Target)
	default:
		return contracts.ExecutionView{}, fmt.Errorf("%w: the integration %s already ended %s", ErrConflict, op, in.Status)
	}
	prev := cloneIntegration(*in)
	in.Status, in.Reason, in.Diagnostics = contracts.IntegrationOpCancelled, "cancelled by a person", ""
	if err := c.recordIntegration(ctx, t); err != nil {
		*in = prev
		return contracts.ExecutionView{}, fmt.Errorf("the cancellation of the integration %s could not be recorded: %w", op, err)
	}
	c.integrationEvent(t, contracts.ReasonCancelled, in.TargetTip, in.Candidate)
	c.releaseIntegrationLease(ctx, t, op)
	c.cancelIntegrationRuns(ctx, t, op)
	if err := c.enqueueIntegrationCancel(ctx, t); err != nil {
		in.Warnings = append(in.Warnings, fmt.Sprintf("the removal of the candidate could not be queued (%v): the cleanup of the idea removes it when it is archived", err))
	}
	c.reportIntegration(ctx, t)
	t.view.UpdatedAt = c.clock()
	if err := c.save(ctx, t); err != nil {
		return contracts.ExecutionView{}, err
	}
	return c.viewLocked(ctx, t), nil
}

// cancelIntegrationRuns cancels the runs of the operation op still in
// flight: one not taken yet fails at once; the runner of one in progress
// learns it on its next heartbeat and stops. Their results, if any arrive,
// are ignored.
func (c *Circuit) cancelIntegrationRuns(ctx context.Context, t *execution, op string) {
	now := c.clock()
	for _, ex := range t.attempts {
		if ex.operation != op || ex.endedAt != nil {
			continue
		}
		if immediate, err := c.queue.Cancel(ctx, ex.itemID); err == nil && immediate {
			ex.endedAt, ex.errorKind, ex.message = &now, "cancelled", "the integration was cancelled before the run started"
		}
	}
}

// enqueueIntegrationCancel queues the removal of what the cancelled
// operation left on the runner that holds the branches of the task.
func (c *Circuit) enqueueIntegrationCancel(ctx context.Context, t *execution) error {
	in := t.view.StoryIntegration
	spec := contracts.IntegrationCancelSpec{OperationID: in.OperationID, StoryID: t.req.StoryID, StoryBranch: t.view.Branch, Target: in.Target,
		CandidateRef: in.CandidateRef, Candidate: in.Candidate}
	return c.enqueue(ctx, t, stepIntegrationCancel, contracts.KindIntegrationCancel, in.StoryTip, t.view.OwnerRunner, integrationCancelSchema,
		contracts.RunnerAction{IntegrationCancel: &spec}, attempt{operation: in.OperationID})
}

// integrationDiscarded ends the cancellation with what the runner removed
// and what it left: the merge report becomes final.
func (c *Circuit) integrationDiscarded(ctx context.Context, t *execution, cleaned, warnings []string) {
	in := t.view.StoryIntegration
	in.Cleaned, in.Warnings = append(in.Cleaned, cleaned...), append(in.Warnings, warnings...)
	c.reportIntegration(ctx, t)
}

// discardEnded reports whether the removal of what a cancelled operation
// left ended (or was never queued).
func (t *execution) discardEnded() bool {
	ex := t.latestOf(t.view.StoryIntegration.OperationID, contracts.KindIntegrationCancel)
	return ex == nil || ex.endedAt != nil
}

// integrationOutcome is where the integration operation of the idea stands
// for its merge report, and whether the report is final: once the operation
// ended and, when cancelled, once what it left was removed.
func (t *execution) integrationOutcome() (string, bool) {
	in := t.view.StoryIntegration
	switch in.Status {
	case contracts.IntegrationOpIntegrated:
		return contracts.MergeOutcomeIntegrated, true
	case contracts.IntegrationOpNoChanges:
		return contracts.MergeOutcomeNoChanges, true
	case contracts.IntegrationOpStale:
		return contracts.MergeOutcomeStale, true
	case contracts.IntegrationOpFailed:
		return contracts.MergeOutcomeFailed, true
	case contracts.IntegrationOpCancelled:
		if t.discardEnded() {
			return contracts.MergeOutcomeCancelled, true
		}
	case contracts.IntegrationOpReady:
		if in.Reason != "" {
			return contracts.MergeOutcomePaused, false // a publication that did not finish waits for a person
		}
	case contracts.IntegrationOpResolving:
		if in.Resolution != nil && in.Resolution.Pause != nil {
			return contracts.MergeOutcomePaused, false // the resolution of the conflicts waits for a person
		}
	}
	return contracts.MergeOutcomeInProgress, false
}

// reportIntegration stores the merge report of the integration operation of
// the idea of t and keeps its id. A provisional report is a record of
// progress: when it cannot be stored the operation goes on. A final one is
// recorded once; when it cannot be, ReconcileIntegrations records it later.
func (c *Circuit) reportIntegration(ctx context.Context, t *execution) {
	in := t.view.StoryIntegration
	if c.publications == nil || in == nil || in.ReportFinal {
		return
	}
	outcome, final := t.integrationOutcome()
	id, err := c.publications.RecordMergeReport(ctx, t.integrationReport(outcome, final))
	if err == nil {
		in.MergeReportID, in.ReportFinal = id, final
	}
}

// ReconcileIntegrations applies what a restart of the server, or a step the
// platform could not record, left pending in the integration operations of
// ideas: the result or the failure of a run of an operation that was stored
// but never applied is applied now; an operation whose target already
// reached its candidate (ref_advanced) is completed, without publishing
// again; and the final merge report of an operation that ended is recorded
// if it was not. Repeating it changes nothing.
func (c *Circuit) ReconcileIntegrations(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	var errs []error
	for _, id := range c.order {
		t := c.executions[id]
		if t.flow == nil || t.view.Flow == nil || t.view.StoryIntegration == nil {
			continue
		}
		changed, err := c.reconcileIntegration(ctx, t)
		errs = append(errs, err)
		if changed {
			t.view.UpdatedAt = c.clock()
			errs = append(errs, c.save(ctx, t))
		}
	}
	return errors.Join(errs...)
}

// reconcileIntegration reconciles the integration operation of t (see
// ReconcileIntegrations) and reports whether it changed.
func (c *Circuit) reconcileIntegration(ctx context.Context, t *execution) (bool, error) {
	changed := false
	op := t.view.StoryIntegration.OperationID
	for _, ex := range slices.Clone(t.attempts) {
		if ex.operation != op || ex.endedAt != nil {
			continue
		}
		item, err := c.queue.Get(ctx, ex.itemID)
		if err != nil {
			return changed, err
		}
		switch item.Status {
		case work.ItemDone:
			output, err := c.queue.LatestOutput(ctx, ex.itemID)
			if err != nil {
				return changed, err
			}
			now := c.clock()
			ex.output, ex.endedAt, changed = output, &now, true
			if err := c.integrationResult(ctx, t, ex, output); err != nil {
				return changed, err
			}
		case work.ItemFailed:
			kind, message := "lease_expired", "the lease expired with no attempts left"
			if item.CancelRequested {
				kind, message = "cancelled", "the run was cancelled"
			}
			if ex.errorKind == "" {
				ex.errorKind, ex.message = kind, message
			}
			now := c.clock()
			ex.endedAt, changed = &now, true
			c.integrationItemFailed(ctx, t, ex, fmt.Sprintf("%s failed: %s", ex.stepID, ex.errorKind), ex.message)
		}
	}
	in := t.view.StoryIntegration
	if in.Status == contracts.IntegrationOpPublishing && in.Checkpoint == contracts.CheckpointRefAdvanced {
		c.completeIntegration(ctx, t)
		changed = true
	}
	if !integrationInFlight(in.Status) && !in.ReportFinal {
		if _, final := t.integrationOutcome(); final {
			c.reportIntegration(ctx, t)
			changed = changed || in.ReportFinal
		}
	}
	return changed, nil
}

// IntegrationOverrideRequest asks the circuit to accept Candidate, the
// candidate of the failed integration operation OperationID, although a check
// of its gate failed: By says who decides and Reason why.
type IntegrationOverrideRequest struct {
	OperationID string
	Candidate   string
	By          string
	Reason      string
}

// OverrideIntegration accepts the candidate of the failed integration
// operation req.OperationID of the idea of the task id: a person decided to
// integrate it although checks of its gate failed. The operation is ready to
// be published again, and publishing it goes through the same path as any
// other (compare-and-swap, lease). The checks stay failed in the evidence,
// and the merge report says who overrode them, when, why and what had
// failed; it is never presented as a pass. Only a failed operation whose
// candidate exists can be overridden, whatever made it fail; one that is
// already overridden is returned as it is. It fails with ErrConflict
// otherwise.
func (c *Circuit) OverrideIntegration(ctx context.Context, id string, req IntegrationOverrideRequest) (contracts.ExecutionView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.executions[id]
	if !ok {
		return contracts.ExecutionView{}, ErrNotFound
	}
	in, err := t.currentIntegration(req.OperationID)
	if err != nil {
		return contracts.ExecutionView{}, err
	}
	if req.Candidate == "" || req.Candidate != in.Candidate {
		return contracts.ExecutionView{}, fmt.Errorf("%w: the candidate of the integration %s is %q, not %q", ErrConflict, in.OperationID, in.Candidate, req.Candidate)
	}
	if strings.TrimSpace(req.Reason) == "" {
		return contracts.ExecutionView{}, fmt.Errorf("%w: a reason to integrate despite failed checks is required", ErrConflict)
	}
	switch in.Status {
	case contracts.IntegrationOpReady, contracts.IntegrationOpPublishing, contracts.IntegrationOpIntegrated:
		if in.Override != nil {
			return c.viewLocked(ctx, t), nil
		}
		return contracts.ExecutionView{}, fmt.Errorf("%w: the integration %s is %s: nothing to override", ErrConflict, in.OperationID, in.Status)
	case contracts.IntegrationOpFailed:
	default:
		return contracts.ExecutionView{}, fmt.Errorf("%w: the integration %s is %s: only a failed one can be overridden", ErrConflict, in.OperationID, in.Status)
	}
	failed := t.failedIntegrationChecks()
	if in.Checkpoint != contracts.CheckpointCandidateCreated {
		return contracts.ExecutionView{}, fmt.Errorf("%w: the integration %s failed before its candidate existed: there is nothing to accept", ErrConflict, in.OperationID)
	}
	prev := cloneIntegration(*in)
	failure := strings.TrimSpace(strings.TrimSpace(in.Reason) + "\n\n" + strings.TrimSpace(in.Diagnostics))
	in.Override = &contracts.IntegrationOverride{By: req.By, At: c.clock(), Reason: strings.TrimSpace(req.Reason), Checks: failed, Failure: failure}
	in.Status, in.Checkpoint, in.Reason, in.Diagnostics, in.ReportFinal = contracts.IntegrationOpReady, contracts.CheckpointChecked, "", "", false
	if err := c.recordIntegration(ctx, t); err != nil {
		*in = prev
		return contracts.ExecutionView{}, fmt.Errorf("the override of the integration %s could not be recorded: %w", in.OperationID, err)
	}
	c.integrationEvent(t, contracts.ReasonIntegrationOverride, in.TargetTip, in.Candidate)
	c.reportIntegration(ctx, t)
	t.view.UpdatedAt = c.clock()
	if err := c.save(ctx, t); err != nil {
		return contracts.ExecutionView{}, err
	}
	return c.viewLocked(ctx, t), nil
}

// failedIntegrationChecks lists the ids of the checks of the integration
// gate that failed on the candidate.
func (t *execution) failedIntegrationChecks() []string {
	var out []string
	cand := t.integrationCandidate()
	for _, r := range t.integrationDemand().Checks {
		if m := t.settledCheck(r, cand); m.Status == contracts.CheckFailed {
			out = append(out, m.ID)
		}
	}
	return out
}
