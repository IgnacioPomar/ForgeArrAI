package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"dor/internal/circuit"
	"dor/internal/gitname"
	"dor/internal/store"
	"dor/internal/store/db"
	"dor/internal/work"
	"dor/pkg/contracts"
)

// The cleanup of the local copy of an archived idea. Archiving an idea, by
// hand or because it was delivered or integrated, records in the same
// transaction that its cleanup is pending (requestCleanup). It is then
// queued (startCleanup) as a cleanup_idea action on the runner that holds
// the repository of its latest task (of its planning, for an idea that never
// ran), once no step of its tasks is in flight: until then it waits, saying
// why. The runner removes the worktrees, the branches of units and
// candidates, the hidden refs and the branches of the idea already contained
// in their target, and keeps the branch of an idea not integrated (see
// contracts.CleanupIdeaSpec). Its result makes the cleanup done (failed
// when a removal failed) and its merge report final. A cleanup is
// idempotent: archiving the idea again once it failed queues another one;
// one that is done is not repeated. Unarchiving the idea cancels a cleanup
// the runner did not take yet, and recreates nothing.

// cleanupPrefix starts the ids of the cleanups: they are the ids of their
// work items and of the operations of their merge reports.
const cleanupPrefix = "CL-"

var cleanupSchema = work.Schema{Required: []string{"outcome"}, Properties: map[string]string{"outcome": "string",
	"cleaned": "array", "kept": "array", "warnings": "array", "errors": "array", "removed_branches": "array"}}

// requestCleanup records, in the transaction that archives the idea, that
// its local copy is to be cleaned. A cleanup already pending stays as it is.
func requestCleanup(ctx context.Context, q *db.Queries, ideaID string, now time.Time) error {
	return q.RequestStoryCleanup(ctx, db.RequestStoryCleanupParams{StoryID: ideaID, UpdatedAt: now})
}

// kickCleanup queues the pending cleanup of an idea, if any. The archive is
// already recorded: an error is only logged, and the reconciliation tries
// again.
func (s *Service) kickCleanup(ctx context.Context, ideaID string) {
	if ideaID == "" {
		return
	}
	if err := s.startCleanup(ctx, ideaID); err != nil {
		s.log.Warn("the cleanup of the idea could not be queued", "idea_id", ideaID, "error", err)
	}
}

// startCleanup queues the pending cleanup of an archived idea that is not
// queued yet. While a step of one of its tasks is in flight it waits, and
// says why; an idea no longer archived has its cleanup cancelled.
func (s *Service) startCleanup(ctx context.Context, ideaID string) error {
	q := s.q()
	c, err := q.GetStoryCleanup(ctx, ideaID)
	if store.IsNoRows(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if c.State != contracts.CleanupPending || c.OperationID != "" {
		return nil
	}
	idea, err := q.GetStory(ctx, ideaID)
	if err != nil {
		return err
	}
	if idea.ArchivedAt == nil {
		return s.cancelCleanup(ctx, ideaID)
	}
	plan, wait, err := s.cleanupPlan(ctx, q, idea)
	if err != nil {
		return err
	}
	if wait != "" {
		return q.WaitStoryCleanup(ctx, db.WaitStoryCleanupParams{StoryID: ideaID, Error: wait, UpdatedAt: s.now()})
	}
	return s.tx(ctx, func(q *db.Queries) error {
		c, err := q.GetStoryCleanupForUpdate(ctx, ideaID)
		if err != nil {
			return err
		}
		if c.State != contracts.CleanupPending || c.OperationID != "" {
			return nil
		}
		now := s.now()
		op := fmt.Sprintf("%s%s-%d", cleanupPrefix, ideaID, c.Attempts+1)
		plan.spec.OperationID = op
		if rows, err := q.StartStoryCleanup(ctx, db.StartStoryCleanupParams{StoryID: ideaID, OperationID: op, RunnerID: plan.runner, UpdatedAt: now}); err != nil || rows == 0 {
			return err
		}
		c.OperationID, c.RunnerID, c.Attempts = op, plan.runner, c.Attempts+1
		if plan.runner == "" {
			// Nothing of the idea lives on a runner: nothing to remove.
			return s.finishCleanup(ctx, q, c, contracts.CleanupIdeaOutput{Outcome: contracts.OutcomeCleaned,
				Warnings: []string{"la idea no tiene copia local en ningún runner: no hay nada que limpiar"}}, "", false)
		}
		action := contracts.RunnerAction{IdeaID: ideaID, StepID: contracts.KindCleanupIdea, Workspace: plan.ws, CleanupIdea: &plan.spec}
		payload, err := json.Marshal(action)
		if err != nil {
			return err
		}
		if err := store.InsertWorkItem(ctx, q, work.WorkItem{
			ID: op, PhaseStepID: contracts.KindCleanupIdea, Kind: contracts.KindCleanupIdea, Status: work.ItemReady, AvailableAt: now,
			MaxAttempts: s.cfg.ItemMaxAttempts, OutputSchema: cleanupSchema, AffinityRunnerID: plan.runner,
			Capability: work.Capabilities(contracts.CapabilityIdeaBranches), Payload: payload,
		}); err != nil {
			return err
		}
		_, err = s.recordMergeReport(ctx, q, cleanupReport(c, plan.report, contracts.CleanupIdeaOutput{}, contracts.MergeOutcomeInProgress, "", false))
		return err
	})
}

// cleanupPlan is what the cleanup of an idea removes, on which runner and
// in which repository, and the merge report it belongs to.
type cleanupPlan struct {
	spec   contracts.CleanupIdeaSpec
	runner string
	ws     *contracts.Workspace
	report mergeReportInput
}

// cleanupPlan gathers what the platform recorded of the idea: its tasks,
// the branches of every generation and of its legacy tasks, the branches of
// its units and the candidates of its integrations. The cleanup runs on the
// runner that holds the latest of its tasks (or its planning checkout). It
// returns why the cleanup waits when a step of a task is in flight.
func (s *Service) cleanupPlan(ctx context.Context, q *db.Queries, idea db.Story) (cleanupPlan, string, error) {
	p := cleanupPlan{spec: contracts.CleanupIdeaSpec{IdeaID: idea.ID}, report: mergeReportInput{IdeaID: idea.ID}}
	ids, err := q.ListStoryExecutionIDs(ctx, idea.ID)
	if err != nil {
		return p, "", err
	}
	if idea.ExecutionID != "" && !slices.Contains(ids, idea.ExecutionID) {
		ids = append(ids, idea.ExecutionID)
	}
	seen := map[string]bool{}
	addBranch := func(name, target string) {
		if name != "" && !seen[name] {
			seen[name] = true
			p.spec.Branches = append(p.spec.Branches, contracts.CleanupBranch{Name: name, Target: target})
		}
	}
	for _, id := range ids {
		p.spec.Tasks = append(p.spec.Tasks, id)
		if s.tasks == nil {
			continue
		}
		view, err := s.tasks.Get(ctx, id)
		if errors.Is(err, circuit.ErrNotFound) {
			continue
		}
		if err != nil {
			return p, "", err
		}
		for _, ex := range view.Executions {
			if ex.Status == strings.ToLower(string(work.ItemReady)) || ex.Status == strings.ToLower(string(work.ItemLeased)) {
				return p, fmt.Sprintf("waiting for the task %s to stop: its step %s is %s", id, ex.StepID, ex.Status), nil
			}
		}
		if contracts.EffectiveLifecycle(view.Lifecycle) == contracts.LifecycleLegacyIntegrate {
			addBranch(view.Branch, view.BaseRef)
		}
		if view.OwnerRunner != "" {
			p.runner, p.report.TaskID = view.OwnerRunner, view.ID
			p.ws = &contracts.Workspace{RepoPath: view.RepoPath, RepoURL: view.RepoURL}
		}
	}
	branches, err := q.ListStoryBranches(ctx, idea.ID)
	if err != nil {
		return p, "", err
	}
	names := map[string]string{}
	for _, b := range branches {
		names[b.ID], p.report.IdeaBranchID = b.Name, b.ID
		if b.Status == contracts.IdeaBranchCleaned {
			continue
		}
		addBranch(b.Name, b.Target)
		units, err := q.ListTaskBranches(ctx, b.ID)
		if err != nil {
			return p, "", err
		}
		for _, u := range units {
			if u.Name != "" && u.Status != contracts.UnitBranchCleaned {
				p.spec.UnitBranches = append(p.spec.UnitBranches, u.Name)
			}
		}
	}
	ops, err := q.ListIntegrationOperations(ctx, idea.ID)
	if err != nil {
		return p, "", err
	}
	for _, op := range ops {
		if ref := gitname.IntegrationRef(op.ID); ref != "" {
			p.spec.Candidates = append(p.spec.Candidates, contracts.CleanupCandidate{OperationID: op.ID, Ref: ref, Candidate: op.CandidateSha,
				IdeaBranch: names[op.StoryBranchID], Target: op.Target})
		}
	}
	if p.runner == "" {
		// An idea that never ran on a runner: its planning checkout.
		runner, err := q.LatestPlanRunner(ctx, idea.ID)
		if err != nil && !store.IsNoRows(err) {
			return p, "", err
		}
		src, err := codeOf(ctx, q, idea)
		if err != nil {
			return p, "", err
		}
		if ws := workspace(idea, src); ws != nil && runner != "" {
			p.runner, p.ws = runner, &contracts.Workspace{RepoPath: ws.RepoPath, RepoURL: ws.RepoURL}
		}
	}
	return p, "", nil
}

// cleanupReport is the merge report of the cleanup c: the outcome, what was
// removed, what was kept and why, and what failed.
func cleanupReport(c db.StoryCleanup, in mergeReportInput, out contracts.CleanupIdeaOutput, outcome, reason string, final bool) mergeReportInput {
	in.Final = final
	in.Content = contracts.MergeReportContent{Operation: contracts.MergeOpCleanup, OperationID: c.OperationID, Outcome: outcome,
		Reason: reason, Attempts: int(c.Attempts), LocalOnly: true, Cleaned: out.Cleaned, Kept: out.Kept,
		Warnings: append(append([]string(nil), out.Warnings...), out.Errors...)}
	return in
}

// finishCleanup ends the pending cleanup c with what the runner did (out),
// or with why it did not run (failure; cancelled when it was cancelled):
// done when everything went, failed otherwise. The branches it removed are
// recorded as cleaned, and its merge report becomes final.
func (s *Service) finishCleanup(ctx context.Context, q *db.Queries, c db.StoryCleanup, out contracts.CleanupIdeaOutput, failure string, cancelled bool) error {
	state, outcome, reason := contracts.CleanupDone, contracts.MergeOutcomeCleaned, ""
	switch {
	case cancelled:
		state, outcome, reason = contracts.CleanupFailed, contracts.MergeOutcomeCancelled, "cancelled: "+failure
	case failure != "":
		state, outcome, reason = contracts.CleanupFailed, contracts.MergeOutcomeFailed, failure
	case len(out.Errors) > 0:
		state, outcome, reason = contracts.CleanupFailed, contracts.MergeOutcomeFailed, strings.Join(out.Errors, "\n")
	}
	now := s.now()
	rows, err := q.FinishStoryCleanup(ctx, db.FinishStoryCleanupParams{StoryID: c.StoryID, OperationID: c.OperationID, State: state,
		Error: tail(reason, 2000), UpdatedAt: now})
	if err != nil || rows == 0 {
		return err
	}
	if err := s.markCleaned(ctx, q, c.StoryID, out.RemovedBranches, now); err != nil {
		return err
	}
	if c.OperationID == "" {
		return nil // never queued: there is no operation to report
	}
	in := mergeReportInput{IdeaID: c.StoryID}
	if b, err := q.GetCurrentStoryBranch(ctx, c.StoryID); err == nil {
		in.IdeaBranchID, in.TaskID = b.ID, b.ExecutionID
	} else if !store.IsNoRows(err) {
		return err
	}
	_, err = s.recordMergeReport(ctx, q, cleanupReport(c, in, out, outcome, reason, true))
	return err
}

// markCleaned records as cleaned the branches of the idea, and of its
// units, the runner removed: their names are free again.
func (s *Service) markCleaned(ctx context.Context, q *db.Queries, ideaID string, removed []string, now time.Time) error {
	if len(removed) == 0 {
		return nil
	}
	gone := map[string]bool{}
	for _, name := range removed {
		gone[name] = true
	}
	branches, err := q.ListStoryBranches(ctx, ideaID)
	if err != nil {
		return err
	}
	for _, b := range branches {
		if gone[b.Name] && b.Status != contracts.IdeaBranchCleaned {
			if err := q.SetStoryBranchStatus(ctx, db.SetStoryBranchStatusParams{ID: b.ID, Status: contracts.IdeaBranchCleaned, UpdatedAt: now}); err != nil {
				return err
			}
		}
		units, err := q.ListTaskBranches(ctx, b.ID)
		if err != nil {
			return err
		}
		for _, u := range units {
			if gone[u.Name] && u.Status != contracts.UnitBranchCleaned {
				if err := q.SetTaskBranchStatus(ctx, db.SetTaskBranchStatusParams{ID: u.ID, Status: contracts.UnitBranchCleaned, UpdatedAt: now}); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// endCleanup ends the cleanup op, if it is still the pending one of its
// idea, with what the runner did or why it did not run.
func (s *Service) endCleanup(ctx context.Context, op string, out contracts.CleanupIdeaOutput, failure string, cancelled bool) error {
	return s.tx(ctx, func(q *db.Queries) error {
		c, err := q.GetStoryCleanupByOperation(ctx, op)
		if store.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if c, err = q.GetStoryCleanupForUpdate(ctx, c.StoryID); err != nil {
			return err
		}
		if c.OperationID != op || c.State != contracts.CleanupPending {
			return nil // an earlier cleanup: its result changes nothing
		}
		return s.finishCleanup(ctx, q, c, out, failure, cancelled)
	})
}

// cleanupResult applies the result of a cleanup work item, and reports
// whether workItemID is one.
func (s *Service) cleanupResult(ctx context.Context, workItemID string, output json.RawMessage) (bool, error) {
	if !strings.HasPrefix(workItemID, cleanupPrefix) {
		return false, nil
	}
	var out contracts.CleanupIdeaOutput
	if err := json.Unmarshal(output, &out); err != nil {
		return true, s.endCleanup(ctx, workItemID, out, fmt.Sprintf("invalid result of the runner: %v", err), false)
	}
	return true, s.endCleanup(ctx, workItemID, out, "", false)
}

// cleanupFailed applies the failure of a cleanup work item, and reports
// whether workItemID is one. A retryable failure is retried by the queue.
func (s *Service) cleanupFailed(ctx context.Context, workItemID, kind, message string) (bool, error) {
	if !strings.HasPrefix(workItemID, cleanupPrefix) {
		return false, nil
	}
	item, err := s.queue.Get(ctx, workItemID)
	if errors.Is(err, work.ErrNotFound) {
		return true, nil
	}
	if err != nil || item.Status != work.ItemFailed {
		return true, err
	}
	return true, s.endCleanup(ctx, workItemID, contracts.CleanupIdeaOutput{}, strings.TrimSpace(kind+": "+message), item.CancelRequested)
}

// cancelCleanup cancels the pending cleanup of an idea that was unarchived,
// unless the runner already took it: it then ends as it ends.
func (s *Service) cancelCleanup(ctx context.Context, ideaID string) error {
	c, err := s.q().GetStoryCleanup(ctx, ideaID)
	if store.IsNoRows(err) {
		return nil
	}
	if err != nil || c.State != contracts.CleanupPending {
		return err
	}
	if c.OperationID != "" {
		immediate, err := s.queue.Cancel(ctx, c.OperationID)
		if err != nil || !immediate {
			return err
		}
	}
	return s.tx(ctx, func(q *db.Queries) error {
		cur, err := q.GetStoryCleanupForUpdate(ctx, ideaID)
		if err != nil {
			return err
		}
		if cur.State != contracts.CleanupPending || cur.OperationID != c.OperationID {
			return nil
		}
		return s.finishCleanup(ctx, q, cur, contracts.CleanupIdeaOutput{}, "the idea was unarchived before its cleanup ran", true)
	})
}

// reconcileCleanups moves on the cleanups a restart, or a step that could
// not be recorded, left pending: one not queued yet is queued (or keeps
// waiting), and the result or the failure of one queued is applied.
func (s *Service) reconcileCleanups(ctx context.Context) error {
	list, err := s.q().ListPendingStoryCleanups(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, c := range list {
		if c.OperationID == "" {
			errs = append(errs, s.startCleanup(ctx, c.StoryID))
			continue
		}
		item, err := s.queue.Get(ctx, c.OperationID)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		switch item.Status {
		case work.ItemDone:
			output, err := s.queue.LatestOutput(ctx, c.OperationID)
			if err == nil {
				_, err = s.cleanupResult(ctx, c.OperationID, output)
			}
			errs = append(errs, err)
		case work.ItemFailed:
			kind, message := "lease_expired", "the lease expired with no attempts left"
			if item.CancelRequested {
				kind, message = "cancelled", "the cleanup was cancelled"
			}
			_, err := s.cleanupFailed(ctx, c.OperationID, kind, message)
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// cleanupState is the view of the cleanup of an idea, nil when it has none.
func cleanupState(ctx context.Context, q *db.Queries, ideaID string) (*contracts.CleanupState, error) {
	c, err := q.GetStoryCleanup(ctx, ideaID)
	if store.IsNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	v := &contracts.CleanupState{IdeaID: c.StoryID, State: c.State, Error: c.Error, OperationID: c.OperationID, RunnerID: c.RunnerID, UpdatedAt: c.UpdatedAt}
	if c.OperationID != "" {
		v.MergeReportID = mergeReportID(c.OperationID)
		if _, err := q.GetMergeReport(ctx, v.MergeReportID); store.IsNoRows(err) {
			v.MergeReportID = ""
		} else if err != nil {
			return nil, err
		}
	}
	return v, nil
}
