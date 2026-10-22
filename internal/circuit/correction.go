package circuit

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"dor/internal/gitname"
	"dor/internal/work"
	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

// A correction unit reopens the finished task of an idea whose integration
// failed. Before the unit starts, the target branch is merged into the
// branch of the idea (sync_target, mechanical), so that the unit works on
// the state the integration failed on and the tests can fail the same way.
// The sync runs with the task as it was; only when the merge exists the unit
// is appended and the task goes on from the unit stage, and then the final
// stage runs again on the new tip. A sync that cannot be done (a merge in
// conflict, an idea that moved) leaves the task untouched.

const (
	// stepSyncTarget names the sync in the executions of the task; it is
	// not a step of the flow.
	stepSyncTarget = "sync_target"
	// phaseSyncTarget marks the executions of the sync.
	phaseSyncTarget = "sync_target"
	// CorrectionTaskPrefix starts the id of the correction units; there are
	// at most MaxCorrectionTasks per task.
	CorrectionTaskPrefix = "fix-"
	MaxCorrectionTasks   = 3
)

var syncSchema = work.Schema{Required: []string{"outcome"}, Properties: map[string]string{"outcome": "string",
	"candidate": "string", "candidate_tree": "string", "story_tip": "string", "story_tree": "string", "idea_tip": "string", "idea_tree": "string", "target_tip": "string",
	"conflicts": "array", "reason": "string", "warnings": "array"}}

// CorrectionRequest asks the circuit to append Unit, a correction, to the
// finished task of an idea whose integration Integration failed, after the
// sync SyncOperation of Target into the branch of the idea.
type CorrectionRequest struct {
	SyncOperation string
	Integration   string
	Target        string
	Task          contracts.ExecutionTask
}

// CorrectionUnits is the number of correction units of the task.
func correctionTasks(tasks []contracts.ExecutionTaskView) int {
	n := 0
	for _, u := range tasks {
		if strings.HasPrefix(u.ID, CorrectionTaskPrefix) {
			n++
		}
	}
	return n
}

// AppendCorrectionTask starts the correction of the idea of the task id:
// it queues the sync of req.Target into the branch of the idea, under the
// lease of the branch, and the unit is appended when it is done. It returns
// the task as it is; asked again for the same sync while it runs it answers
// the same. It fails with ErrConflict when the task is not a finished one
// with a branch per idea, an integration of the idea is in flight, another
// sync runs, the task has all its correction units, or the unit's id is
// taken; with ErrInvalid when the unit or the target are not valid.
func (c *Circuit) AppendCorrectionTask(ctx context.Context, id string, req CorrectionRequest) (contracts.ExecutionView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.executions[id]
	if !ok {
		return contracts.ExecutionView{}, ErrNotFound
	}
	if s := t.view.Sync; s != nil && s.Status == contracts.SyncRunning {
		if s.OperationID == req.SyncOperation {
			return c.viewLocked(ctx, t), nil
		}
		if c.syncInFlight(ctx, t) {
			return contracts.ExecutionView{}, fmt.Errorf("%w: the sync %s of task %s is running", ErrConflict, s.OperationID, id)
		}
		// Its item ended and the result was never applied (a restart lost it):
		// the new correction supersedes it.
		c.syncStopped(ctx, t, nil, contracts.SyncFailed, "superseded by the sync "+req.SyncOperation+": its result was never applied", "")
	}
	if err := t.canCorrect(&req); err != nil {
		return contracts.ExecutionView{}, err
	}
	if c.publications != nil {
		held, err := c.publications.AcquireStoryBranchLease(ctx, t.view.StoryBranchID, req.SyncOperation)
		if err != nil {
			return contracts.ExecutionView{}, err
		}
		if !held {
			return contracts.ExecutionView{}, fmt.Errorf("%w: the branch of the idea %s is held by another operation", ErrConflict, t.view.Branch)
		}
	}
	task := req.Task
	t.view.Sync = &contracts.ExecutionSync{OperationID: req.SyncOperation, Integration: req.Integration, Task: task.ID, Target: req.Target,
		Status: contracts.SyncRunning, ExpectedTip: t.view.StoryTipSHA, PendingTask: &task, CreatedAt: c.clock()}
	t.view.Events = append(t.view.Events, contracts.ExecutionEvent{At: c.clock(), Kind: contracts.EventCorrection, Task: task.ID, Reason: contracts.ReasonCorrectionAsked,
		OldCommit: t.view.StoryTipSHA})
	if err := c.enqueueSync(ctx, t); err != nil {
		t.view.Sync = nil
		t.view.Events = t.view.Events[:len(t.view.Events)-1]
		c.releaseSyncLease(ctx, t, req.SyncOperation)
		return contracts.ExecutionView{}, err
	}
	_ = c.reportSync(ctx, t, "", false)
	t.view.UpdatedAt = c.clock()
	if err := c.save(ctx, t); err != nil {
		return contracts.ExecutionView{}, err
	}
	return c.viewLocked(ctx, t), nil
}

// syncInFlight reports whether the item of the running sync is still to be
// taken or being run.
func (c *Circuit) syncInFlight(ctx context.Context, t *execution) bool {
	for i := len(t.attempts) - 1; i >= 0; i-- {
		if ex := t.attempts[i]; ex.phase == phaseSyncTarget {
			item, err := c.queue.Get(ctx, ex.itemID)
			return err == nil && (item.Status == work.ItemReady || item.Status == work.ItemLeased)
		}
	}
	return false
}

// canCorrect checks that the task can take a correction unit now.
func (t *execution) canCorrect(req *CorrectionRequest) error {
	switch {
	case t.flow == nil || t.view.Flow == nil:
		return fmt.Errorf("%w: the flow of the task is not available", ErrConflict)
	case !t.storyBranches():
		return fmt.Errorf("%w: the task does not run with a branch per idea (%s)", ErrInvalid, t.view.Lifecycle)
	case req.SyncOperation == "":
		return fmt.Errorf("%w: a correction needs the id of its sync", ErrInvalid)
	case !gitname.Valid(req.Target) || req.Target == "HEAD":
		return fmt.Errorf("%w: invalid target branch %q", ErrInvalid, req.Target)
	case !strings.HasPrefix(req.Task.ID, CorrectionTaskPrefix):
		return fmt.Errorf("%w: the id of a correction unit starts with %q", ErrInvalid, CorrectionTaskPrefix)
	case strings.TrimSpace(req.Task.Title) == "" || strings.TrimSpace(req.Task.Spec) == "":
		return fmt.Errorf("%w: a correction unit needs a title and a spec", ErrInvalid)
	case req.Task.Selection != nil && !req.Task.Selection.Legacy && (req.Task.Selection.Status != contracts.SelectionReady || req.Task.Selection.Model == ""):
		return fmt.Errorf("%w: the selection of the correction unit is %s and assigns model %q: it cannot run", ErrInvalid, req.Task.Selection.Status, req.Task.Selection.Model)
	case !t.finalized() || (t.view.Status != contracts.ExecutionTestsGreen && t.view.Status != contracts.ExecutionDelivered):
		return fmt.Errorf("%w: the idea of task %s is not finished (%s)", ErrConflict, t.view.ID, t.view.Status)
	case t.view.StoryTipSHA == "" || t.view.OwnerRunner == "":
		return fmt.Errorf("%w: the branch of the idea has no tip or no runner holds it", ErrConflict)
	case correctionTasks(t.view.Tasks) >= MaxCorrectionTasks:
		return fmt.Errorf("%w: task %s has all its %d correction units", ErrConflict, t.view.ID, MaxCorrectionTasks)
	}
	if in := t.view.StoryIntegration; in != nil && integrationInFlight(in.Status) {
		return fmt.Errorf("%w: the integration %s of the idea is %s: cancel it first", ErrConflict, in.OperationID, in.Status)
	} else if in != nil && (in.Status == contracts.IntegrationOpIntegrated || in.Status == contracts.IntegrationOpNoChanges) {
		return fmt.Errorf("%w: the idea is already in %s (integration %s, %s)", ErrConflict, in.Target, in.OperationID, in.Status)
	}
	for _, u := range t.view.Tasks {
		if u.ID == req.Task.ID {
			return fmt.Errorf("%w: unit %s already exists", ErrConflict, u.ID)
		}
	}
	return nil
}

// enqueueSync queues the sync on the runner that holds the branches.
func (c *Circuit) enqueueSync(ctx context.Context, t *execution) error {
	s := t.view.Sync
	spec := contracts.SyncTargetSpec{OperationID: s.OperationID, StoryID: t.req.StoryID, StoryBranch: t.view.Branch, ExpectedTip: s.ExpectedTip, Target: s.Target}
	return c.enqueue(ctx, t, stepSyncTarget, contracts.KindSyncTarget, s.ExpectedTip, t.view.OwnerRunner, syncSchema,
		contracts.RunnerAction{SyncTarget: &spec}, attempt{phase: phaseSyncTarget})
}

// awaitsSync reports whether ex is the latest sync execution of a sync that
// still runs.
func (t *execution) awaitsSync(ex *attempt) bool {
	if s := t.view.Sync; s == nil || s.Status != contracts.SyncRunning {
		return false
	}
	for i := len(t.attempts) - 1; i >= 0; i-- {
		if t.attempts[i].phase == phaseSyncTarget {
			return t.attempts[i] == ex
		}
	}
	return false
}

// syncResult applies the result of the sync.
func (c *Circuit) syncResult(ctx context.Context, t *execution, ex *attempt, output json.RawMessage) error {
	var out contracts.SyncTargetOutput
	if err := json.Unmarshal(output, &out); err != nil {
		return err
	}
	ex.outcome = out.Outcome
	if !t.awaitsSync(ex) {
		ex.message = "the correction no longer awaits this sync: result ignored"
		return nil
	}
	s := t.view.Sync
	s.TargetTip = out.TargetTip
	switch out.Outcome {
	case contracts.OutcomeSynced, contracts.OutcomeNoChanges:
		tip, tree := out.StoryTip, out.StoryTree
		if out.Outcome == contracts.OutcomeSynced {
			tip, tree = out.Candidate, out.CandidateTree
			if tip == "" || tree == "" || out.StoryTip != out.Candidate {
				c.syncStopped(ctx, t, ex, contracts.SyncFailed, "the runner reported a sync without its merge commit", "")
				return nil
			}
		}
		if tip == "" {
			tip = s.ExpectedTip
		}
		if tip != s.ExpectedTip && c.publications != nil {
			if err := c.publications.RecordStorySynced(ctx, SyncedStory{StoryBranchID: t.view.StoryBranchID, ExecutionID: t.view.ID, ExpectedTip: s.ExpectedTip, Tip: tip}); err != nil {
				c.syncStopped(ctx, t, ex, contracts.SyncFailed, fmt.Sprintf("the idea reached %s at %s, but the platform could not record it", t.view.Branch, shortSHA(tip)), err.Error())
				return nil
			}
		}
		s.Tip, s.TipTree = tip, tree
		t.view.StoryTipSHA, t.view.StoryTipTree = tip, tree
		return c.reopenWithCorrection(ctx, t)
	case contracts.OutcomeConflicts:
		s.Conflicts = out.Conflicts
		c.syncStopped(ctx, t, ex, contracts.SyncConflicts, out.Reason, "")
	default:
		reason := out.Reason
		if reason == "" {
			reason = "the sync ended " + out.Outcome
		}
		c.syncStopped(ctx, t, ex, contracts.SyncFailed, reason, "")
	}
	return nil
}

// reopenWithCorrection appends the unit of the correction, now that the
// target is in the branch of the idea, and takes the task back to the unit
// stage: the evidence of the final stage and of the integration is stale, the
// unit starts on the new tip and the final stage runs again after it.
func (c *Circuit) reopenWithCorrection(ctx context.Context, t *execution) error {
	s := t.view.Sync
	now := c.clock()
	tip := s.Tip
	oldTip := s.ExpectedTip
	// The unit runs with its selection as the units of the plan do; a unit
	// without one keeps the model and effort it was asked with.
	task, err := pinSelection(*s.PendingTask, t.flow.def)
	if err != nil { // canCorrect refused it before the sync
		return fmt.Errorf("correction unit %s: %w", s.PendingTask.ID, err)
	}
	t.req.Tasks = append(t.req.Tasks, task)
	views := taskViews(t.req.Tasks)
	copy(views, t.view.Tasks)
	t.view.Tasks = views

	l := t.ledger()
	l = workflowdef.Invalidate(l, workflowdef.ScopeFinal, "", oldTip, tip, contracts.ReasonCorrection, now)
	t.setLedger(workflowdef.Invalidate(l, workflowdef.ScopeIntegration, "", oldTip, tip, contracts.ReasonCorrection, now))

	t.view.CurrentTask, t.view.Round = len(views)-1, 0
	t.view.LastCommit = tip
	t.view.LastHandoff = nil
	if n := len(views); n > 1 {
		t.view.LastHandoff = views[n-2].Handoff
	}
	t.view.Status, t.view.BlockedReason = contracts.ExecutionImplementing, ""
	t.view.Pause = nil
	t.resetStage(workflowdef.StageTask)
	t.resetStage(workflowdef.StageFinal)
	t.view.Flow.Stage = string(workflowdef.StageTask)
	t.view.FinalTask, t.view.Finalization = nil, nil
	u := t.task()
	u.BaseCommit, u.SessionID = tip, newUUID()
	t.view.SessionID = u.SessionID

	s.Status, s.Reopened, s.PendingTask, s.EndedAt = contracts.SyncDone, true, nil, &now
	t.view.Events = append(t.view.Events, contracts.ExecutionEvent{At: now, Kind: contracts.EventCorrection, Task: task.ID, Reason: contracts.ReasonCorrectionReopened,
		OldCommit: oldTip, NewCommit: tip})
	c.releaseSyncLease(ctx, t, s.OperationID)
	_ = c.reportSync(ctx, t, syncOutcome(s), true)
	t.view.UpdatedAt = now
	return c.advance(ctx, t)
}

// syncStopped ends a sync that did not reach the merge: the task stays as
// it was, the lease is given back and the report says why.
func (c *Circuit) syncStopped(ctx context.Context, t *execution, ex *attempt, status, reason, diagnostics string) {
	s := t.view.Sync
	if s == nil || s.Status != contracts.SyncRunning {
		return
	}
	now := c.clock()
	if ex != nil && ex.endedAt == nil {
		ex.endedAt = &now
	}
	s.Status, s.Reason, s.EndedAt = status, strings.TrimSpace(reason+"\n"+diagnostics), &now
	t.view.Events = append(t.view.Events, contracts.ExecutionEvent{At: now, Kind: contracts.EventCorrection, Task: s.Task, Reason: contracts.ReasonCorrectionStopped,
		OldCommit: s.ExpectedTip})
	c.releaseSyncLease(ctx, t, s.OperationID)
	_ = c.reportSync(ctx, t, syncOutcome(s), true)
	t.view.UpdatedAt = now
}

func (c *Circuit) releaseSyncLease(ctx context.Context, t *execution, op string) {
	if c.publications != nil {
		// A lease left behind expires: the error changes nothing else.
		_ = c.publications.ReleaseStoryBranchLease(ctx, t.view.StoryBranchID, op)
	}
}

// reportOutcome is the outcome of the merge report of the sync.
func syncOutcome(s *contracts.ExecutionSync) string {
	switch {
	case s.Status == contracts.SyncRunning:
		return contracts.MergeOutcomeInProgress
	case s.Status == contracts.SyncConflicts:
		return contracts.MergeOutcomeConflicts
	case s.Status == contracts.SyncDone && s.Tip != "" && s.Tip != s.ExpectedTip:
		return contracts.MergeOutcomeSynced
	case s.Status == contracts.SyncDone:
		return contracts.MergeOutcomeNoChanges
	}
	return contracts.MergeOutcomeFailed
}

// reportSync stores the merge report of the sync (final once it ended).
func (c *Circuit) reportSync(ctx context.Context, t *execution, outcome string, final bool) error {
	s := t.view.Sync
	if c.publications == nil || s == nil {
		return nil
	}
	if outcome == "" {
		outcome = syncOutcome(s)
	}
	content := contracts.MergeReportContent{
		Version: contracts.MergeReportVersion, Operation: contracts.MergeOpSyncTarget, OperationID: s.OperationID, Outcome: outcome,
		Reason: s.Reason, StoryID: t.req.StoryID, ExecutionID: t.view.ID, StoryBranch: t.view.Branch, Target: s.Target, LocalOnly: true,
		SHAs:      contracts.MergeReportSHAs{StoryBase: t.view.StoryBaseSHA, StoryTipBefore: s.ExpectedTip, TargetTipBefore: s.TargetTip},
		Conflicts: slices.Clone(s.Conflicts),
	}
	if final && s.Tip != "" {
		content.SHAs.StoryTipAfter, content.SHAs.Candidate, content.SHAs.CandidateTree = s.Tip, s.Tip, s.TipTree
		if outcome == contracts.MergeOutcomeSynced {
			content.SHAs.Commit = s.Tip
		}
	} else if final {
		content.SHAs.StoryTipAfter = s.ExpectedTip
	}
	id, err := c.publications.RecordMergeReport(ctx, PublicationReport{StoryBranchID: t.view.StoryBranchID, StoryID: t.req.StoryID, ExecutionID: t.view.ID,
		OperationID: s.OperationID, Final: final, Content: content})
	if err == nil {
		s.MergeReportID = id
	}
	return err
}

func cloneSync(s *contracts.ExecutionSync) *contracts.ExecutionSync {
	if s == nil {
		return nil
	}
	c := *s
	c.Conflicts = slices.Clone(s.Conflicts)
	if s.PendingTask != nil {
		u := *s.PendingTask
		c.PendingTask = &u
	}
	return &c
}
