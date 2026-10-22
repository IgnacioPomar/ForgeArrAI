package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"dor/internal/gitname"
	"dor/internal/store"
	"dor/internal/store/db"
	"dor/internal/work"
	"dor/pkg/contracts"
)

func isActive(status string) bool {
	return status == contracts.RunQueued || status == contracts.RunRunning
}

// Leased marks the run of a leased work item as running.
func (s *Service) Leased(ctx context.Context, lease *work.Lease) {
	if executionID := s.executionOf(lease.WorkItemID); executionID != "" {
		if _, _, err := s.RegisterStepAttempt(ctx, lease.WorkItemID, lease.Attempt); err != nil {
			s.log.Warn("step attempt not registered", "work_item_id", lease.WorkItemID, "attempt", lease.Attempt, "error", err)
		}
		if err := s.startExecutionCall(ctx, executionID, lease); err != nil {
			s.log.Warn("task call not registered as running", "work_item_id", lease.WorkItemID, "attempt", lease.Attempt, "error", err)
		}
		err := s.q().MarkExecutionRunLeased(ctx, db.MarkExecutionRunLeasedParams{ExecutionID: executionID, RunnerID: lease.RunnerID, Attempt: int32(lease.Attempt), StartedAt: ptrTime(s.now())})
		if err != nil {
			s.log.Warn("implementation run not marked as running", "work_item_id", lease.WorkItemID, "error", err)
		}
		return
	}
	err := s.q().MarkRunLeased(ctx, db.MarkRunLeasedParams{ID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: int32(lease.Attempt), StartedAt: ptrTime(s.now())})
	if err != nil {
		s.log.Warn("run not marked as running", "work_item_id", lease.WorkItemID, "error", err)
	}
	if err := s.startRunCall(ctx, lease); err != nil {
		s.log.Warn("call not registered as running", "work_item_id", lease.WorkItemID, "attempt", lease.Attempt, "error", err)
	}
	s.chatTurnLeased(ctx, lease.WorkItemID)
}

// ResultAccepted applies a stored result. It is idempotent: a result for a
// run that already ended (a replay, or a stale publication after a cancel)
// changes nothing. Work items of other services are ignored, except the
// steps of a development task, which may end its implementation run.
func (s *Service) ResultAccepted(ctx context.Context, workItemID string, output json.RawMessage) error {
	if executionID := s.executionOf(workItemID); executionID != "" {
		s.endStepAttempts(ctx, workItemID)
		s.recordExecutionResult(ctx, executionID, workItemID, output)
		return s.syncExecution(ctx, executionID)
	}
	if handled, err := s.cleanupResult(ctx, workItemID, output); handled {
		return err
	}
	var invalidErr error
	err := s.tx(ctx, func(q *db.Queries) error {
		r, err := q.GetRunByWorkItemForUpdate(ctx, workItemID)
		if store.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if !isActive(r.Status) || r.Kind == contracts.KindImplementation {
			s.log.Info("result for an ended run ignored", "run_id", r.ID, "status", r.Status)
			return nil
		}
		story, err := lockStory(ctx, q, r.StoryID)
		if err != nil {
			return err
		}
		switch r.Kind {
		case contracts.KindPlan:
			invalidErr = s.applyPlan(ctx, q, story, r, output)
		case contracts.KindElaborate:
			invalidErr = s.applyElaborate(ctx, q, story, r, output)
		default:
			invalidErr = s.applyReview(ctx, q, story, r, output)
		}
		if invalidErr != nil {
			return invalidErr
		}
		return nil
	})
	if errors.Is(invalidErr, contracts.ErrInvalidPlanResult) {
		// The runner validates before publishing; this is the server-side
		// guard. The run fails, the stored work result is kept for analysis.
		return s.runFailed(ctx, workItemID, "invalid_output", invalidErr.Error(), false, outputMetrics(output), outputInfo(output))
	}
	return err
}

func (s *Service) applyPlan(ctx context.Context, q *db.Queries, story db.Story, r db.Run, raw json.RawMessage) error {
	var out contracts.PlanOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		return fmt.Errorf("%w: %v", contracts.ErrInvalidPlanResult, err)
	}
	if err := out.Result.Validate(); err != nil {
		return err
	}
	now := s.now()
	assumptions, _ := json.Marshal(nonNil(out.Result.Assumptions))
	tasks, splits, warnings := normalizeTasks(out.Result.Tasks, out.Result.SplitSuggestions)
	for _, w := range warnings {
		s.log.Warn("plan tasks corrected", "idea_id", story.ID, "round", r.Round, "warning", w)
	}
	// The server assigns model, effort and budget with the active policy;
	// the plan keeps the selection the policy computed when it arrived.
	pol, polVersion, polOK, err := activePolicy(ctx, q)
	if err != nil {
		return err
	}
	// The policy assesses the leaves: the tasks without subtasks and each
	// subtask. The tree keeps the selection the policy gave each leaf.
	sels := selectTasks(contracts.PlanLeaves(tasks), pol, polVersion, polOK)
	leaves := make([]contracts.PlanTask, len(sels))
	for i := range sels {
		leaves[i] = sels[i].task
	}
	tasks = contracts.WithLeaves(tasks, leaves)
	tasksJSON, _ := json.Marshal(tasks)
	splitsJSON, _ := json.Marshal(splits)
	// NOTE: the title/branch proposal piggybacks on the planner round for now.
	// If ideas are restructured (e.g. an idea tree), move this proposal to
	// wherever ideas are created or reorganized.
	if err := q.InsertPlanVersion(ctx, db.InsertPlanVersionParams{
		StoryID: story.ID, Version: r.Round, RunID: r.ID, Status: out.Result.Status, Summary: out.Result.Summary,
		PlanMd: out.Result.PlanMarkdown, Assumptions: assumptions,
		ProposedTitle: strings.TrimSpace(out.Result.ProposedTitle), ProposedBranch: gitname.Slug(out.Result.ProposedBranch),
		ProposedRisk: out.Result.ProposedRisk,
		Tasks:        tasksJSON, SplitSuggestions: splitsJSON, CreatedAt: now,
	}); err != nil {
		return err
	}
	// The plan version is assessed under the policy, whatever its units:
	// it no longer follows the legacy rules of the plans that predate it.
	if err := q.SetPlanSelectionPolicyVersion(ctx, db.SetPlanSelectionPolicyVersionParams{StoryID: story.ID, Version: r.Round, SelectionPolicyVersion: ptr32(polVersion)}); err != nil {
		return err
	}
	if err := s.storeSelections(ctx, q, story, r, out.Result.Status, sels, now); err != nil {
		return err
	}
	for i, qq := range out.Result.Questions {
		opts, _ := json.Marshal(qq.Options)
		if err := q.InsertQuestion(ctx, db.InsertQuestionParams{
			StoryID: story.ID, Round: r.Round, Key: qq.ID, Text: qq.Text, Why: qq.Why, Options: opts,
			Recommended: qq.Recommended, AllowFreeText: qq.AllowFreeText, MultiSelect: qq.MultiSelect, Blocking: qq.Blocking,
			Position: int32(i),
		}); err != nil {
			return err
		}
	}
	subagents, _ := json.Marshal(nonNil(out.Subagents))
	if err := q.FinishRun(ctx, finishParams(r, contracts.RunSucceeded, out.SessionID, out.ModeUsed, out.Fallback, out.BaseCommit, out.BranchHead, out.Metrics, subagents, raw, ptr32(int(r.Round)), now)); err != nil {
		return err
	}
	if err := s.recordRunCall(ctx, q, r, contracts.RunSucceeded, "", metricsOfRun(out.Metrics), nil, infoOfInvocation(out.Invocation, out.SessionID, out.ModeUsed, out.Fallback), now); err != nil {
		return err
	}

	p := storyParams(story)
	if out.SessionID != "" {
		p.SessionID = out.SessionID
	}
	// The base of the idea is the commit its latest round read; each plan
	// keeps its own in its run.
	if out.BaseCommit != "" {
		p.BaseCommit = out.BaseCommit
	}
	if out.BranchHead != "" {
		p.BranchHead = out.BranchHead
	}
	p.Status = statusAfterPlan(out.Result.Status, false, int(r.Round), int(story.MaxRounds))
	p.StatusReason = ""
	if p.Status == contracts.StoryRoundLimit {
		p.StatusReason = roundLimitReason(int(story.MaxRounds))
	}
	p.UpdatedAt = now
	return q.UpdateStory(ctx, p)
}

func (s *Service) applyReview(ctx context.Context, q *db.Queries, story db.Story, r db.Run, raw json.RawMessage) error {
	var out contracts.ReviewOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		return fmt.Errorf("%w: %v", contracts.ErrInvalidPlanResult, err)
	}
	if err := out.Result.Validate(); err != nil {
		return err
	}
	now := s.now()
	reviewID := newID("V")
	if err := q.InsertReview(ctx, db.InsertReviewParams{ID: reviewID, StoryID: story.ID, PlanVersion: deref32(r.PlanVersion), RunID: r.ID, Summary: out.Result.Summary, CreatedAt: now}); err != nil {
		return err
	}
	for i, f := range out.Result.Findings {
		key := f.ID
		if key == "" {
			key = fmt.Sprintf("F%d", i+1)
		}
		if err := q.InsertFinding(ctx, db.InsertFindingParams{
			ID: newID("F"), ReviewID: reviewID, StoryID: story.ID, Key: key, Severity: f.Severity,
			PlanSection: f.PlanSection, Title: f.Title, Detail: f.Detail, Suggestion: f.Suggestion, Position: int32(i),
		}); err != nil {
			return err
		}
	}
	if out.Model != "" {
		out.Metrics.ModelsUsed = append(out.Metrics.ModelsUsed, out.Model)
	}
	if err := q.FinishRun(ctx, finishParams(r, contracts.RunSucceeded, out.ThreadID, "", "", out.BaseCommit, "", out.Metrics, nil, raw, nil, now)); err != nil {
		return err
	}
	findings := len(out.Result.Findings)
	if err := s.recordRunCall(ctx, q, r, contracts.RunSucceeded, "", metricsOfRun(out.Metrics), &findings, infoOfInvocation(out.Invocation, out.ThreadID, "", ""), now); err != nil {
		return err
	}
	p := storyParams(story)
	p.UpdatedAt = now
	return q.UpdateStory(ctx, p)
}

func finishParams(r db.Run, status, sessionID, modeUsed, fallback, baseCommit, branchHead string, m contracts.RunMetrics, subagents, output json.RawMessage, planVersion *int32, now time.Time) db.FinishRunParams {
	cost, dur, turns := m.CostUSD, m.DurationMS, int32(m.NumTurns)
	return db.FinishRunParams{
		ID: r.ID, Status: status, SessionID: sessionID, ModeUsed: modeUsed, Fallback: fallback,
		BaseCommit: baseCommit, BranchHead: branchHead, CostUsd: &cost, DurationMs: &dur, NumTurns: &turns,
		Usage: m.Usage, ModelUsage: m.ModelUsage, ModelsUsed: nonNil(m.ModelsUsed), Subagents: subagents,
		Output: output, PlanVersion: planVersion, EndedAt: &now,
	}
}

// FailureRecorded applies a typed failure recorded by the queue. A
// retryable failure puts the run back in the queue; a final one ends it.
func (s *Service) FailureRecorded(ctx context.Context, sub work.FailureSubmission, message string) error {
	if executionID := s.executionOf(sub.WorkItemID); executionID != "" {
		s.endStepAttempts(ctx, sub.WorkItemID)
		s.recordExecutionFailure(ctx, executionID, sub)
		return s.syncExecution(ctx, executionID)
	}
	if handled, err := s.cleanupFailed(ctx, sub.WorkItemID, sub.ErrorKind, message); handled {
		return err
	}
	item, err := s.queue.Get(ctx, sub.WorkItemID)
	if errors.Is(err, work.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if item.Status != work.ItemFailed {
		return s.runRequeued(ctx, sub, message)
	}
	cancelled := sub.ErrorKind == "cancelled" && item.CancelRequested
	return s.runFailed(ctx, sub.WorkItemID, sub.ErrorKind, message, cancelled, sub.Metrics, callInfo{})
}

// runRequeued puts the run of a retryable failure back in the queue. The
// attempt that failed still made a call: its row is closed as failed, with
// what the failure reports, and the next attempt opens its own.
func (s *Service) runRequeued(ctx context.Context, sub work.FailureSubmission, message string) error {
	requeued := false
	err := s.tx(ctx, func(q *db.Queries) error {
		r, err := q.GetRunByWorkItemForUpdate(ctx, sub.WorkItemID)
		if store.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := q.RequeueRun(ctx, db.RequeueRunParams{ID: sub.WorkItemID, ErrorKind: sub.ErrorKind, Message: message}); store.IsNoRows(err) {
			return nil
		} else if err != nil {
			return err
		}
		requeued = true
		if r.Kind == contracts.KindImplementation {
			return nil
		}
		return s.recordRunCall(ctx, q, r, contracts.RunFailed, sub.ErrorKind, metricsOfFailure(sub.Metrics), nil, callInfo{}, s.now())
	})
	if requeued {
		s.chatTurnRequeued(ctx, sub.WorkItemID)
	}
	return err
}

// runFailed ends an active run as failed or cancelled. A failed planner
// round marks the idea FAILED (a technical failure, not a plan with
// questions); a cancelled one restores the status of the latest plan.
func (s *Service) runFailed(ctx context.Context, workItemID, kind, message string, cancelled bool, metrics json.RawMessage, info callInfo) error {
	return s.tx(ctx, func(q *db.Queries) error {
		r, err := q.GetRunByWorkItemForUpdate(ctx, workItemID)
		if store.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if !isActive(r.Status) || r.Kind == contracts.KindImplementation {
			return nil
		}
		story, err := lockStory(ctx, q, r.StoryID)
		if err != nil {
			return err
		}
		now := s.now()
		status := contracts.RunFailed
		if cancelled {
			status = contracts.RunCancelled
		}
		if err := q.FinishRun(ctx, db.FinishRunParams{
			ID: r.ID, Status: status, SessionID: r.SessionID, ModeUsed: r.ModeUsed, Fallback: r.Fallback, BaseCommit: r.BaseCommit,
			BranchHead: r.BranchHead, ModelsUsed: r.ModelsUsed, ErrorKind: kind, Message: message, EndedAt: &now,
		}); err != nil {
			return err
		}
		if err := s.recordRunCall(ctx, q, r, status, kind, metricsOfFailure(metrics), nil, info, now); err != nil {
			return err
		}
		// Earlier attempts that never reported (a lease that expired) end with the run.
		staleStatus, staleKind := contracts.RunFailed, errLeaseLost
		if cancelled {
			staleStatus, staleKind = contracts.RunCancelled, "cancelled"
		}
		if err := s.closeStaleCalls(ctx, q, workItemID, math.MaxInt32, staleStatus, staleKind); err != nil {
			return err
		}
		if r.Kind == contracts.KindElaborate {
			return s.chatTurnEnded(ctx, q, r, status, kind, message)
		}
		if r.Kind != contracts.KindPlan {
			return nil
		}
		p := storyParams(story)
		p.UpdatedAt = now
		if cancelled {
			p.Status, p.StatusReason = contracts.StoryDraft, ""
			if prev, err := latestPlan(ctx, q, story.ID); err != nil {
				return err
			} else if prev != nil {
				p.Status = statusAfterPlan(prev.Status, prev.ForcedReady, int(prev.Version), int(story.MaxRounds))
			}
		} else {
			p.Status = contracts.StoryFailed
			p.StatusReason = fmt.Sprintf("round %d failed (%s): %s", r.Round, kind, tail(message, 500))
		}
		return q.UpdateStory(ctx, p)
	})
}

// Reconcile repairs runs whose transition was lost: a result stored but not
// applied (e.g. the server stopped in between), or a work item that failed
// because its lease expired with no attempts left. Implementation runs also
// fail when their runner stops sending heartbeats. The integration
// operations of ideas are brought back in step with their tasks
// (reconcileIntegrations), and the cleanups of archived ideas move on
// (reconcileCleanups).
func (s *Service) Reconcile(ctx context.Context) error {
	q := s.q()
	runs, err := q.ListActiveRuns(ctx)
	if err != nil {
		return err
	}
	errs := []error{s.reconcileIntegrations(ctx), s.reconcileCleanups(ctx)}
	for _, r := range runs {
		if r.Kind == contracts.KindImplementation {
			errs = append(errs, s.reconcileImplementation(ctx, r))
			continue
		}
		item, err := s.queue.Get(ctx, r.WorkItemID)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		switch item.Status {
		case work.ItemDone:
			res, err := q.LatestWorkResult(ctx, r.WorkItemID)
			if err == nil {
				err = s.ResultAccepted(ctx, r.WorkItemID, res.Output)
			}
			errs = append(errs, err)
		case work.ItemFailed:
			kind, msg := "lease_expired", "the lease expired with no attempts left"
			if item.CancelRequested {
				kind, msg = "cancelled", "cancelled by the user"
			}
			errs = append(errs, s.runFailed(ctx, r.WorkItemID, kind, msg, item.CancelRequested, nil, callInfo{}))
		case work.ItemLeased:
			// A lease that expired lost its call: the runner can no longer report it.
			if !s.now().Before(item.LeaseExpiresAt) {
				errs = append(errs, s.closeStaleCalls(ctx, q, r.WorkItemID, int32(item.AttemptCount)+1, contracts.RunFailed, errLeaseLost))
				continue
			}
			if r.Status == contracts.RunQueued {
				s.Leased(ctx, &work.Lease{WorkItemID: item.ID, RunnerID: item.RunnerID, Attempt: item.AttemptCount})
			}
		}
	}
	return errors.Join(errs...)
}

func ptrTime(t time.Time) *time.Time { return &t }

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func deref32(p *int32) int32 {
	if p == nil {
		return 0
	}
	return *p
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}

// normalizeTasks cleans the tasks (with their subtasks) and split suggestions
// of a planner result. There is no limit on their number. A task or subtask
// without a title is dropped; ids become unique slugs across the whole plan,
// since the selection of a leaf is keyed by its id. A task with subtasks
// carries no assessment, model or effort of its own: they belong to its
// subtasks, and a subtask cannot have subtasks. A model or effort proposed by
// the planner is only reported here: selectTasks ignores it. Nothing here
// fails the round: each correction is a warning.
func normalizeTasks(tasks []contracts.PlanTask, splits []contracts.SplitSuggestion) ([]contracts.PlanTask, []contracts.SplitSuggestion, []string) {
	var warnings []string
	seen := map[string]bool{}
	outTasks := []contracts.PlanTask{}
	for i, t := range tasks {
		label := fmt.Sprintf("task %d", i+1)
		t, ok := normalizeTask(t, label, len(seen)+1, seen, &warnings)
		if !ok {
			continue
		}
		subtasks := make([]contracts.PlanTask, 0, len(t.Subtasks))
		for j, st := range t.Subtasks {
			sl := fmt.Sprintf("%s, subtask %d", label, j+1)
			if len(st.Subtasks) > 0 {
				warnings = append(warnings, fmt.Sprintf("%s: its own subtasks are dropped; there is one level only", sl))
				st.Subtasks = nil
			}
			if st, ok := normalizeTask(st, sl, len(seen)+1, seen, &warnings); ok {
				subtasks = append(subtasks, st)
			}
		}
		t.Subtasks = nil
		if len(subtasks) > 0 {
			t.Subtasks = subtasks
			t.Assessment, t.Complexity, t.ComplexityReason, t.Model, t.Effort = nil, "", "", "", ""
		}
		outTasks = append(outTasks, t)
	}
	outSplits := []contracts.SplitSuggestion{}
	for i, s := range splits {
		s.Title, s.Body, s.Reason = strings.TrimSpace(s.Title), strings.TrimSpace(s.Body), strings.TrimSpace(s.Reason)
		if s.Title == "" || s.Body == "" {
			warnings = append(warnings, fmt.Sprintf("split suggestion %d dropped: no title or text", i+1))
			continue
		}
		outSplits = append(outSplits, s)
	}
	return outTasks, outSplits, warnings
}

// planTasks decodes the units stored with a plan version.
func planTasks(raw json.RawMessage) []contracts.PlanTask {
	tasks := []contracts.PlanTask{}
	_ = json.Unmarshal(raw, &tasks)
	if tasks == nil {
		tasks = []contracts.PlanTask{}
	}
	return tasks
}

// planSplits decodes the split suggestions stored with a plan version.
func planSplits(raw json.RawMessage) []contracts.SplitSuggestion {
	splits := []contracts.SplitSuggestion{}
	_ = json.Unmarshal(raw, &splits)
	if splits == nil {
		splits = []contracts.SplitSuggestion{}
	}
	return splits
}

// normalizeTask cleans one task or subtask and gives it an id that is not in
// seen (which records it); ok is false for one without a title. n numbers the
// ids made up for one without a usable id or title.
func normalizeTask(u contracts.PlanTask, label string, n int, seen map[string]bool, warnings *[]string) (contracts.PlanTask, bool) {
	u.Title = strings.TrimSpace(u.Title)
	if u.Title == "" {
		*warnings = append(*warnings, fmt.Sprintf("%s dropped: no title", label))
		return u, false
	}
	id := gitname.Slug(u.ID)
	if id == "" {
		id = gitname.Slug(u.Title)
	}
	if id == "" {
		id = fmt.Sprintf("task_%d", n)
	}
	base := id
	for k := 2; seen[id]; k++ {
		id = fmt.Sprintf("%s_%d", base, k)
	}
	seen[id] = true
	u.ID = id
	u.Parent = nil
	u.Goal = strings.TrimSpace(u.Goal)
	u.ScopeMarkdown = strings.TrimSpace(u.ScopeMarkdown)
	u.ComplexityReason = strings.TrimSpace(u.ComplexityReason)
	u.Model = strings.TrimSpace(u.Model)
	u.Effort = strings.ToLower(strings.TrimSpace(u.Effort))
	if u.Model != "" || u.Effort != "" {
		*warnings = append(*warnings, fmt.Sprintf("task %q: the proposed model %q and effort %q are ignored; the selection policy assigns them", id, u.Model, u.Effort))
	}
	return u, true
}
