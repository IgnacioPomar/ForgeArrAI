package circuit

import (
	"context"
	"encoding/json"
	"fmt"

	"dor/internal/work"
	"dor/internal/workflow"
	"dor/pkg/contracts"
)

// ResumeFailure retries exactly one failed execution, retaining the pinned
// action and every previous execution. The failed item is the compare-and-set
// token: replaying an old request can never retry a later failure.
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
	if ex.itemID != failedItem || ex.kind != "agent" || ex.scope == workflow.ScopeIntegration || t.view.ResetTo != "" {
		return contracts.TaskView{}, fmt.Errorf("%w: recovery requires the latest failed unit agent; integration, tools and redesign need their own recovery", ErrConflict)
	}
	item, err := c.queue.Get(ctx, failedItem)
	if err != nil {
		return contracts.TaskView{}, err
	}
	owner := item.RunnerID
	if owner == "" {
		owner = item.AffinityRunnerID
	}
	if owner == "" {
		owner = t.view.OwnerRunner
	}
	if item.Status != work.ItemFailed || item.CancelRequested || owner == "" {
		return contracts.TaskView{}, fmt.Errorf("%w: failed execution must be stopped, uncancelled and owned by a runner", ErrConflict)
	}
	for _, other := range t.executions {
		it, e := c.queue.Get(ctx, other.itemID)
		if e != nil {
			return contracts.TaskView{}, e
		}
		if it.Status == work.ItemReady || it.Status == work.ItemLeased {
			return contracts.TaskView{}, fmt.Errorf("%w: task still has active work", ErrConflict)
		}
	}
	step, ok := t.flow.stepOK(ex.stepID)
	if !ok || t.flowStep(step.ID) == nil {
		return contracts.TaskView{}, fmt.Errorf("%w: failed step unavailable", ErrConflict)
	}
	var action contracts.RunnerAction
	if err = json.Unmarshal(item.Payload, &action); err != nil {
		return contracts.TaskView{}, err
	}
	if action.Agent == nil {
		return contracts.TaskView{}, fmt.Errorf("%w: original agent context missing", ErrConflict)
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
		action.Agent.Enforcement = t.unitEnforcement(step, t.view.CurrentUnit)
	}
	extra := execution{feedbackFrom: marker, promptRef: ex.promptRef, promptSha256: ex.promptSha256}
	st := t.flowStep(step.ID)
	st.Runs++
	if err = c.enqueue(ctx, t, ex.stepID, ex.kind, item.InputGitCommit, owner, item.OutputSchema, action, extra); err != nil {
		st.Runs--
		return contracts.TaskView{}, err
	}
	st.Status = string(workflow.StepRunning)
	t.view.Status = contracts.TaskImplementing
	t.view.BlockedReason = ""
	t.view.UpdatedAt = c.clock()
	t.view.Events = append(t.view.Events, contracts.TaskEvent{At: t.view.UpdatedAt, Kind: "recovery", Unit: ex.unit, StepID: ex.stepID, Reason: marker, OldCommit: t.view.LastCommit, NewCommit: t.view.LastCommit})
	if u := t.unit(); u != nil {
		u.Status = contracts.UnitImplementing
	}
	if err = c.save(ctx, t); err != nil {
		return contracts.TaskView{}, err
	}
	return c.viewLocked(ctx, t), nil
}
