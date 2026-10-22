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
func (c *Circuit) ResumeFailure(ctx context.Context, id, failedItem string) (contracts.TaskView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := c.tasks[id]
	if t == nil {
		return contracts.TaskView{}, ErrNotFound
	}
	marker := "recovery:" + failedItem
	for _, ex := range t.executions {
		if ex.feedbackFrom == marker {
			return c.viewLocked(ctx, t), nil
		}
	}
	c.viewLocked(ctx, t) // reconcile exhausted leases
	if t.view.Status != contracts.TaskBlockedFailure || t.flow == nil || len(t.executions) == 0 {
		return contracts.TaskView{}, fmt.Errorf("%w: only a failed task with its pinned flow can resume", ErrConflict)
	}
	ex := t.executions[len(t.executions)-1]
	if ex.itemID != failedItem {
		return contracts.TaskView{}, fmt.Errorf("%w: recovery requires the latest failed unit agent; integration, tools and redesign need their own recovery", ErrConflict)
	}
	rec, err := c.recoverable(ctx, t, ex)
	if err != nil {
		return contracts.TaskView{}, err
	}
	t.view.UpdatedAt = c.clock()
	if t.stoppedByBudget(ex, ex.errorKind, ex.message, ex.output) {
		// No invocation without balance: the task waits for a person to
		// extend the budget of the unit instead.
		if err = c.save(ctx, t); err != nil {
			return contracts.TaskView{}, err
		}
		return c.viewLocked(ctx, t), nil
	}
	if err = c.enqueueRecovery(ctx, t, ex, rec); err != nil {
		return contracts.TaskView{}, err
	}
	if err = c.save(ctx, t); err != nil {
		return contracts.TaskView{}, err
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
func (c *Circuit) recoverable(ctx context.Context, t *task, ex *execution) (recovery, error) {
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
	for _, other := range t.executions {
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
func (c *Circuit) enqueueRecovery(ctx context.Context, t *task, ex *execution, rec recovery) error {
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
	if action.Agent.Unit != nil && t.unit() != nil {
		// The pinned action carries the limits of the failed run; the retry
		// gets the balance that run left.
		action.Agent.Enforcement = t.unitEnforcement(rec.step, t.view.CurrentUnit)
	}
	marker := "recovery:" + ex.itemID
	extra := execution{feedbackFrom: marker, promptRef: ex.promptRef, promptSha256: ex.promptSha256}
	st := t.flowStep(rec.step.ID)
	st.Runs++
	if err := c.enqueue(ctx, t, ex.stepID, ex.kind, rec.item.InputGitCommit, rec.owner, rec.item.OutputSchema, action, extra); err != nil {
		st.Runs--
		return err
	}
	st.Status = string(workflowdef.StepRunning)
	t.view.Status = contracts.TaskImplementing
	t.view.BlockedReason = ""
	t.view.UpdatedAt = c.clock()
	t.view.Events = append(t.view.Events, contracts.TaskEvent{At: t.view.UpdatedAt, Kind: "recovery", Unit: ex.unit, StepID: ex.stepID, Reason: marker, OldCommit: t.view.LastCommit, NewCommit: t.view.LastCommit})
	if u := t.unit(); u != nil {
		u.Status = contracts.UnitImplementing
	}
	return nil
}
