package circuit

import (
	"context"
	"encoding/json"
	"fmt"

	"dor/internal/work"
	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

// ResumeFailure retries exactly one failed execution, retaining the pinned
// action and every previous execution. The failed item is the compare-and-set
// token: replaying an old request can never retry a later failure. A unit
// whose budget the failed run left spent is not retried: the task waits for a
// person to extend the budget, which then recovers the run.
func (c *Circuit) ResumeFailure(ctx context.Context, id, failedItem string) (contracts.ExecutionView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := c.executions[id]
	if t == nil {
		return contracts.ExecutionView{}, ErrNotFound
	}
	marker := "recovery:" + failedItem
	for _, ex := range t.attempts {
		if ex.feedbackFrom == marker {
			return c.viewLocked(ctx, t), nil
		}
	}
	c.viewLocked(ctx, t) // reconcile exhausted leases
	if t.view.Status != contracts.ExecutionBlockedFailure || t.flow == nil || len(t.attempts) == 0 {
		return contracts.ExecutionView{}, fmt.Errorf("%w: only a failed task with its pinned flow can resume", ErrConflict)
	}
	ex := t.attempts[len(t.attempts)-1]
	if ex.itemID != failedItem {
		return contracts.ExecutionView{}, fmt.Errorf("%w: recovery requires the latest failed unit agent; integration, tools and redesign need their own recovery", ErrConflict)
	}
	rec, err := c.recoverable(ctx, t, ex)
	if err != nil {
		return contracts.ExecutionView{}, err
	}
	t.view.UpdatedAt = c.clock()
	if t.stoppedByBudget(ex, ex.errorKind, ex.message, ex.output) {
		// No invocation without balance: the task waits for a person to
		// extend the budget of the unit instead.
		if err = c.save(ctx, t); err != nil {
			return contracts.ExecutionView{}, err
		}
		return c.viewLocked(ctx, t), nil
	}
	if err = c.enqueueRecovery(ctx, t, ex, rec); err != nil {
		return contracts.ExecutionView{}, err
	}
	if err = c.save(ctx, t); err != nil {
		return contracts.ExecutionView{}, err
	}
	return c.viewLocked(ctx, t), nil
}

// recovery is a failed agent execution that can be recovered: its work item,
// the runner that holds its worktree and its step.
type recovery struct {
	item  work.WorkItem
	owner string
	step  workflowdef.Step
}

// recoverable checks that the failed agent execution ex of a unit can be
// recovered: it failed (not cancelled) on a runner that holds its worktree,
// and nothing else of the task is queued or running.
func (c *Circuit) recoverable(ctx context.Context, t *execution, ex *attempt) (recovery, error) {
	if ex.kind != "agent" || ex.scope == workflowdef.ScopeIntegration || t.view.ResetTo != "" {
		return recovery{}, fmt.Errorf("%w: recovery requires the latest failed unit agent; integration, tools and redesign need their own recovery", ErrConflict)
	}
	item, err := c.queue.Get(ctx, ex.itemID)
	if err != nil {
		return recovery{}, err
	}
	owner := item.RunnerID
	if owner == "" {
		owner = item.AffinityRunnerID
	}
	if owner == "" {
		owner = t.view.OwnerRunner
	}
	if item.Status != work.ItemFailed || item.CancelRequested || owner == "" {
		return recovery{}, fmt.Errorf("%w: failed execution must be stopped, uncancelled and owned by a runner", ErrConflict)
	}
	for _, other := range t.attempts {
		it, e := c.queue.Get(ctx, other.itemID)
		if e != nil {
			return recovery{}, e
		}
		if it.Status == work.ItemReady || it.Status == work.ItemLeased {
			return recovery{}, fmt.Errorf("%w: task still has active work", ErrConflict)
		}
	}
	step, ok := t.flow.stepOK(ex.stepID)
	if !ok || t.flowStep(step.ID) == nil {
		return recovery{}, fmt.Errorf("%w: failed step unavailable", ErrConflict)
	}
	return recovery{item: item, owner: owner, step: step}, nil
}

// enqueueRecovery queues the recovery of the failed execution ex: its pinned
// action again, in its worktree, as a recovery that keeps the partial work.
func (c *Circuit) enqueueRecovery(ctx context.Context, t *execution, ex *attempt, rec recovery) error {
	var action contracts.RunnerAction
	if err := json.Unmarshal(rec.item.Payload, &action); err != nil {
		return err
	}
	if action.Agent == nil {
		return fmt.Errorf("%w: original agent context missing", ErrConflict)
	}
	action.Agent.Recovery = true
	action.Agent.Resume = action.Agent.SessionID != ""
	if action.Agent.SessionID == "" {
		action.Agent.SessionID = newUUID()
	}
	action.Agent.ResetTo = ""
	if action.Agent.Task != nil && t.task() != nil {
		// The pinned action carries the limits of the failed run; the retry
		// gets the balance that run left.
		action.Agent.Enforcement = t.taskEnforcement(rec.step, t.view.CurrentTask)
	}
	marker := "recovery:" + ex.itemID
	extra := attempt{feedbackFrom: marker, promptRef: ex.promptRef, promptSha256: ex.promptSha256}
	st := t.flowStep(rec.step.ID)
	st.Runs++
	if err := c.enqueue(ctx, t, ex.stepID, ex.kind, rec.item.InputGitCommit, rec.owner, rec.item.OutputSchema, action, extra); err != nil {
		st.Runs--
		return err
	}
	st.Status = string(workflowdef.StepRunning)
	t.view.Status = contracts.ExecutionImplementing
	t.view.BlockedReason = ""
	t.view.UpdatedAt = c.clock()
	t.view.Events = append(t.view.Events, contracts.ExecutionEvent{At: t.view.UpdatedAt, Kind: "recovery", Task: ex.task, StepID: ex.stepID, Reason: marker, OldCommit: t.view.LastCommit, NewCommit: t.view.LastCommit})
	if u := t.task(); u != nil {
		u.Status = contracts.TaskImplementing
	}
	return nil
}
