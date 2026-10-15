package circuit

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"dor/internal/gitname"
	"dor/internal/work"
	"dor/internal/workflow"
	"dor/pkg/contracts"
)

// The integration of an idea (LifecycleIdeaBranchV1) into its target branch
// is an operation apart from the development of its task, which ended with
// the idea finalized and ready to integrate: it never changes the status of
// the task, and nothing moves in the target while it prepares. Its state is
// TaskView.IdeaIntegration, the latest operation of the idea:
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
//     stopped on conflicts, left in the worktree of the candidate for whoever
//     resolves them. stale: the idea moved. failed: the candidate could not
//     be prepared (an operational error, told apart from a conflict, with
//     the diagnostic of git) or a check of the gate failed.
//
// The branch of the idea is held under a lease, owned by the operation,
// while the runner prepares and checks the candidate. Every change of the
// state is recorded (Integrations); one that cannot be recorded fails the
// operation.

// stepIntegrationPrepare names the work items of the preparation of an
// integration: it is not a step of the flow.
const stepIntegrationPrepare = "integration_prepare"

var integrationPrepareSchema = work.Schema{Required: []string{"outcome"}, Properties: map[string]string{"outcome": "string",
	"candidate_ref": "string", "candidate": "string", "candidate_tree": "string", "idea_tip": "string", "idea_tree": "string",
	"target_tip": "string", "target_tree": "string", "merge_base": "string", "fast_forward": "boolean", "worktree": "string",
	"conflicts": "array", "reason": "string", "diagnostics": "string", "cleaned": "array", "warnings": "array"}}

// IntegrationRequest asks the circuit to prepare the integration operation
// OperationID of the idea of a task into the branch Target. IdeaTip is the
// tip of the branch of the idea the platform recorded as ready to integrate
// (empty: the one of the task); Title the title of the merge commit (empty:
// "Merge branch '<idea>' into <target>").
type IntegrationRequest struct {
	OperationID string
	Target      string
	IdeaTip     string
	Title       string
}

// IntegrationRecord is where the integration operation of the idea of TaskID
// stands, as the circuit records it.
type IntegrationRecord struct {
	IdeaID       string
	IdeaBranchID string
	TaskID       string
	Integration  contracts.TaskIdeaIntegration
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
// at req.IdeaTip, or when another operation holds the branch of the idea.
func (c *Circuit) PrepareIntegration(ctx context.Context, id string, req IntegrationRequest) (contracts.TaskView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.tasks[id]
	if !ok {
		return contracts.TaskView{}, ErrNotFound
	}
	if in := t.view.IdeaIntegration; in != nil && in.OperationID == req.OperationID {
		return c.viewLocked(ctx, t), nil
	}
	if err := t.canIntegrate(&req); err != nil {
		return contracts.TaskView{}, err
	}
	if c.publications != nil {
		held, err := c.publications.AcquireIdeaBranchLease(ctx, t.view.IdeaBranchID, req.OperationID)
		if err != nil {
			return contracts.TaskView{}, err
		}
		if !held {
			return contracts.TaskView{}, fmt.Errorf("%w: the branch of the idea %s is held by another operation", ErrConflict, t.view.Branch)
		}
	}
	title := req.Title
	if title == "" {
		title = fmt.Sprintf("Merge branch '%s' into %s", t.view.Branch, req.Target)
	}
	prev := t.view.IdeaIntegration
	t.view.IdeaIntegration = &contracts.TaskIdeaIntegration{OperationID: req.OperationID, Status: contracts.IntegrationOpPreparing,
		Target: req.Target, IdeaTip: req.IdeaTip, IdeaTree: t.ideaTreeAt(req.IdeaTip), CandidateRef: gitname.IntegrationRef(req.OperationID), Title: title}
	if err := c.enqueueIntegrationPrepare(ctx, t); err != nil {
		t.view.IdeaIntegration = prev
		c.releaseIntegrationLease(ctx, t, req.OperationID)
		return contracts.TaskView{}, err
	}
	t.view.UpdatedAt = c.clock()
	if err := c.save(ctx, t); err != nil {
		return contracts.TaskView{}, err
	}
	return c.viewLocked(ctx, t), nil
}

// canIntegrate checks that the idea of t can be integrated as req asks, and
// completes the tip of the idea req leaves empty.
func (t *task) canIntegrate(req *IntegrationRequest) error {
	switch {
	case t.flow == nil || t.view.Flow == nil:
		return fmt.Errorf("%w: the flow of the task is not available", ErrConflict)
	case !t.ideaBranches():
		return fmt.Errorf("%w: the task does not run with a branch per idea (%s)", ErrInvalid, t.view.Lifecycle)
	case gitname.IntegrationRef(req.OperationID) == "":
		return fmt.Errorf("%w: %q cannot name the candidate branch of an integration", ErrInvalid, req.OperationID)
	case !gitname.Valid(req.Target) || req.Target == "HEAD":
		return fmt.Errorf("%w: invalid target branch %q", ErrInvalid, req.Target)
	case !t.finalized() || (t.view.Status != contracts.TaskTestsGreen && t.view.Status != contracts.TaskDelivered):
		return fmt.Errorf("%w: the idea of task %s is not ready to integrate (%s)", ErrConflict, t.view.ID, t.view.Status)
	case t.view.IdeaTipSHA == "":
		return fmt.Errorf("%w: the branch of the idea has no tip", ErrConflict)
	}
	if in := t.view.IdeaIntegration; in != nil && integrationInFlight(in.Status) {
		return fmt.Errorf("%w: the integration %s of the idea is %s", ErrConflict, in.OperationID, in.Status)
	}
	if req.IdeaTip == "" {
		req.IdeaTip = t.view.IdeaTipSHA
	}
	if req.IdeaTip != t.view.IdeaTipSHA {
		return fmt.Errorf("%w: the idea is ready at %s, not at %s", ErrConflict, shortSHA(t.view.IdeaTipSHA), shortSHA(req.IdeaTip))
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

// ideaTreeAt is the git tree of the tip of the idea, when the platform knows
// it ("" otherwise: the runner reports it).
func (t *task) ideaTreeAt(tip string) string {
	if f := t.view.Finalization; f != nil && f.Tip == tip && f.Tree != "" {
		return f.Tree
	}
	if tip == t.view.IdeaTipSHA {
		return t.view.IdeaTipTree
	}
	return ""
}

// enqueueIntegrationPrepare queues the preparation of the candidate on the
// runner that holds the branches of the task; only a runner that runs the
// kinds of the branches of ideas gets it.
func (c *Circuit) enqueueIntegrationPrepare(ctx context.Context, t *task) error {
	in := t.view.IdeaIntegration
	in.Status, in.Checkpoint, in.Reason, in.Diagnostics = contracts.IntegrationOpPreparing, "", "", ""
	in.Preparations++
	spec := contracts.IntegrationPrepareSpec{OperationID: in.OperationID, IdeaID: t.req.IdeaID, IdeaBranch: t.view.Branch, IdeaTip: in.IdeaTip,
		Target: in.Target, CandidateRef: in.CandidateRef, Title: in.Title}
	return c.enqueue(ctx, t, stepIntegrationPrepare, contracts.KindIntegrationPrepare, in.IdeaTip, t.view.OwnerRunner, integrationPrepareSchema,
		contracts.RunnerAction{IntegrationPrepare: &spec}, execution{operation: in.OperationID})
}

// integrationWorkspace locates the code of an action of the integration:
// the repository of the task, with the branch of the idea and the target;
// for the checks of the gate, the candidate they run on.
func (t *task) integrationWorkspace(check bool) *contracts.Workspace {
	in := t.view.IdeaIntegration
	ws := &contracts.Workspace{RepoPath: t.view.RepoPath, RepoURL: t.view.RepoURL, Branch: t.view.Branch, BaseRef: in.Target,
		ContextRepos: t.req.ContextRepos, IdeaBranch: true, IdeaBaseSHA: t.view.IdeaBaseSHA}
	if check {
		ws.Integration = &contracts.WorkspaceIntegration{OperationID: in.OperationID,
			CandidateBranch: strings.TrimPrefix(in.CandidateRef, "refs/heads/"), Candidate: in.Candidate}
	}
	return ws
}

// awaitsIntegration reports whether ex is the run the integration of the
// idea awaits: of its current operation, while it prepares (the latest
// preparation) or checks its candidate (the latest run of the step).
func (t *task) awaitsIntegration(ex *execution) bool {
	in := t.view.IdeaIntegration
	if in == nil || in.OperationID != ex.operation || in.Status != contracts.IntegrationOpPreparing {
		return false
	}
	if ex.kind == contracts.KindIntegrationPrepare {
		return in.Checkpoint == "" && t.latestOf(ex.operation, contracts.KindIntegrationPrepare) == ex
	}
	return in.Checkpoint == contracts.CheckpointCandidateCreated && t.latest(ex.stepID) == ex
}

// latestOf is the latest execution of kind of the integration operation op.
func (t *task) latestOf(op, kind string) *execution {
	for i := len(t.executions) - 1; i >= 0; i-- {
		if ex := t.executions[i]; ex.operation == op && ex.kind == kind {
			return ex
		}
	}
	return nil
}

// integrationResult applies the result of an execution of the integration
// of the idea: a preparation, or a check of the gate on the candidate. Only
// the awaited run counts.
func (c *Circuit) integrationResult(ctx context.Context, t *task, ex *execution, output json.RawMessage) error {
	if ex.kind == contracts.KindIntegrationPrepare {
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
func (c *Circuit) integrationPrepared(ctx context.Context, t *task, out contracts.IntegrationPrepareOutput) error {
	in := t.view.IdeaIntegration
	in.TargetTip, in.MergeBase, in.FastForward = out.TargetTip, out.MergeBase, out.FastForward
	if out.IdeaTree != "" {
		in.IdeaTree = out.IdeaTree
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
		demand, cand := t.integrationDemand(), t.integrationCandidate()
		l, _ := workflow.ApplyGate(t.ledger(), demand, cand, t.flow.hashes, c.clock())
		// The candidate holds exactly the reviewed change when it has the
		// tree of the idea: no conflict was resolved on a prepared one.
		l = workflow.KeepGateReviews(l, demand, cand, in.IdeaTip, in.IdeaTree != "" && in.CandidateTree == in.IdeaTree, t.flow.hashes, c.clock())
		t.setLedger(l)
		return c.checkIntegration(ctx, t)
	case contracts.OutcomeNoChanges:
		in.Checkpoint = contracts.CheckpointCompleted
		c.stopIntegration(ctx, t, contracts.IntegrationOpNoChanges, out.Reason, out.Diagnostics)
	case contracts.OutcomeConflicts:
		in.Conflicts = slices.Clone(out.Conflicts)
		c.stopIntegration(ctx, t, contracts.IntegrationOpResolving, out.Reason, out.Diagnostics)
	case contracts.OutcomeIdeaMoved:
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
func (t *task) integrationDemand() workflow.GateDemand {
	d := workflow.GateRequirements(t.flow.def, workflow.GateIntegration, t.req.Risk, t.unitComplexities(), false)
	d.Checks = slices.DeleteFunc(d.Checks, func(r workflow.CheckView) bool {
		st := t.flowStep(r.StepID)
		return st != nil && st.Status == string(workflow.StepSkipped)
	})
	return d
}

// integrationCandidate is the candidate the gate checks: the merge commit.
func (t *task) integrationCandidate() workflow.Candidate {
	in := t.view.IdeaIntegration
	return workflow.Candidate{Commit: in.Candidate, Tree: in.CandidateTree}
}

// checkIntegration runs the first check the candidate still lacks, in the
// order of the flow, one at a time, renewing the lease of the branch of the
// idea; once none is left the candidate is ready.
func (c *Circuit) checkIntegration(ctx context.Context, t *task) error {
	in := t.view.IdeaIntegration
	pending := workflow.GatePending(t.ledger(), t.integrationDemand(), t.integrationCandidate(), t.flow.hashes)
	if len(pending) == 0 {
		return c.integrationReady(ctx, t)
	}
	if !c.holdIntegrationLease(ctx, t) {
		return nil
	}
	step, ok := t.flow.step(pending[0].StepID)
	switch {
	case ok && step.Kind == workflow.KindTool:
		tool := t.flow.tools[step.Tool]
		tool.Command, tool.TargetCommit, tool.UnitBase = slices.Clone(tool.Command), in.Candidate, ""
		return c.enqueue(ctx, t, step.ID, "tool", in.Candidate, t.view.OwnerRunner, toolSchema, contracts.RunnerAction{Tool: &tool},
			execution{gate: workflow.GateIntegration, operation: in.OperationID})
	case ok && step.Kind == workflow.KindAgent:
		// The reviewer reviews the candidate in a session of its own.
		agentType := step.AgentType
		if agentType == "" {
			agentType = t.req.AgentType
		}
		spec := &contracts.AgentSpec{AgentType: agentType, Model: t.modelFor(step), Spec: t.req.Spec, SessionID: newUUID(),
			TestCommand: t.flow.testCommand, Output: step.Output}
		t.renderPrompt(step, spec, nil)
		return c.enqueue(ctx, t, step.ID, "agent", in.Candidate, t.view.OwnerRunner, agentSchema, contracts.RunnerAction{Agent: spec},
			execution{gate: workflow.GateIntegration, operation: in.OperationID, promptRef: spec.PromptRef, promptSha256: spec.PromptSha256})
	}
	c.stopIntegration(ctx, t, contracts.IntegrationOpFailed, fmt.Sprintf("check %s of the integration gate has no current evidence on the candidate %s and is not produced by a tool or an agent, so it cannot run on it",
		pending[0].ID, shortSHA(in.Candidate)), "")
	return nil
}

// integrationChecked applies the result of a check of the gate run on the
// candidate. Only the awaited run counts; one that fails, or that changes
// the candidate, fails the operation: the target did not move.
func (c *Circuit) integrationChecked(ctx context.Context, t *task, step workflow.Step, ex *execution, output json.RawMessage) error {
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
		severities := workflow.DefaultFindingSeverities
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
	in := t.view.IdeaIntegration
	head := ""
	if in != nil {
		head = in.Candidate
	}
	check := t.flow.checks[step.ID]
	verdict := c.recordCheckOn(t, step, ex, check, passed, diag, reported, tree, head)
	switch {
	case !awaited || verdict == workflow.VerdictDuplicate:
		if !awaited {
			ex.message = "the integration no longer awaits this check: result ignored"
		}
		return nil
	case verdict == workflow.VerdictRejected:
		// Its evidence went stale while it ran: it runs again.
		return c.checkIntegration(ctx, t)
	case changed != "":
		c.stopIntegration(ctx, t, contracts.IntegrationOpFailed, fmt.Sprintf("%s changed the candidate %s of the integration", step.ID, shortSHA(in.Candidate)),
			fmt.Sprintf("A check of the candidate must not change it: %s committed %s on it.", step.ID, changed))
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
func (c *Circuit) integrationReady(ctx context.Context, t *task) error {
	in := t.view.IdeaIntegration
	in.Status, in.Checkpoint, in.Reason, in.Diagnostics = contracts.IntegrationOpReady, contracts.CheckpointChecked, "", ""
	if err := c.recordIntegration(ctx, t); err != nil {
		in.Checkpoint = contracts.CheckpointCandidateCreated
		c.stopIntegration(ctx, t, contracts.IntegrationOpFailed, fmt.Sprintf("the candidate %s passed its gate, but the platform could not record it", shortSHA(in.Candidate)), err.Error())
		return nil
	}
	c.integrationEvent(t, contracts.ReasonCandidateChecked, in.TargetTip, in.Candidate)
	c.releaseIntegrationLease(ctx, t, in.OperationID)
	return nil
}

// stopIntegration ends the preparation in status (no_changes, resolving,
// stale or failed): the lease of the branch of the idea is given back and
// the state recorded. A merge in conflict is left for its resolution; the
// target did not move.
func (c *Circuit) stopIntegration(ctx context.Context, t *task, status, reason, diagnostics string) {
	in := t.view.IdeaIntegration
	in.Status, in.Reason, in.Diagnostics = status, reason, diagnostics
	event := map[string]string{contracts.IntegrationOpNoChanges: contracts.ReasonNoChanges, contracts.IntegrationOpResolving: contracts.ReasonConflicts,
		contracts.IntegrationOpStale: contracts.ReasonIdeaMoved}[status]
	if event == "" {
		event = contracts.ReasonIntegrationFail
	}
	c.integrationEvent(t, event, in.TargetTip, in.Candidate)
	c.releaseIntegrationLease(ctx, t, in.OperationID)
	if err := c.recordIntegration(ctx, t); err != nil {
		in.Reason = strings.TrimSpace(in.Reason + " (the platform could not record it: " + err.Error() + ")")
	}
}

// integrationEvent records a step of the integration in the events of the
// task.
func (c *Circuit) integrationEvent(t *task, reason, old, new string) {
	t.view.Events = append(t.view.Events, contracts.TaskEvent{At: c.clock(), Kind: contracts.EventIntegration, StepID: stepIntegrationPrepare,
		Reason: reason, OldCommit: old, NewCommit: new})
}

// recordIntegration records the state of the integration, if the circuit
// records them.
func (c *Circuit) recordIntegration(ctx context.Context, t *task) error {
	if c.integrations == nil {
		return nil
	}
	in := *t.view.IdeaIntegration
	in.Conflicts = slices.Clone(in.Conflicts)
	return c.integrations.RecordIntegration(ctx, IntegrationRecord{IdeaID: t.req.IdeaID, IdeaBranchID: t.view.IdeaBranchID, TaskID: t.view.ID, Integration: in})
}

// holdIntegrationLease renews the lease of the branch of the idea for the
// operation, and reports whether it holds it; when it does not, the
// operation fails.
func (c *Circuit) holdIntegrationLease(ctx context.Context, t *task) bool {
	if c.publications == nil {
		return true
	}
	in := t.view.IdeaIntegration
	held, err := c.publications.AcquireIdeaBranchLease(ctx, t.view.IdeaBranchID, in.OperationID)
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
func (c *Circuit) releaseIntegrationLease(ctx context.Context, t *task, op string) {
	if c.publications != nil {
		// A lease left behind expires: the error changes nothing else.
		_ = c.publications.ReleaseIdeaBranchLease(ctx, t.view.IdeaBranchID, op)
	}
}

// integrationItemFailed fails the operation whose awaited run ex failed for
// good (the runner could not run it, or its lease expired with no attempts
// left).
func (c *Circuit) integrationItemFailed(ctx context.Context, t *task, ex *execution, reason, message string) {
	if !t.awaitsIntegration(ex) {
		return
	}
	c.stopIntegration(ctx, t, contracts.IntegrationOpFailed, reason, message)
}
