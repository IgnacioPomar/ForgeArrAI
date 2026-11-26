package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"dor/internal/circuit"
	"dor/internal/store"
	"dor/internal/store/db"
	"dor/internal/work"
	"dor/pkg/contracts"
)

// implementationTransitions are the idea status changes driven by the
// implementation of its approved plan. transitionImplementation is the only
// way to reach these statuses.
var implementationTransitions = map[string][]string{
	contracts.StoryApproved:             {contracts.StoryImplementing},
	contracts.StoryImplementationFailed: {contracts.StoryImplementing}, // retry
	contracts.StoryImplementing:         {contracts.StoryDelivered, contracts.StoryReadyToIntegrate, contracts.StoryImplementationFailed, contracts.StoryPaused},
	// A correction unit reopens a finalized idea.
	contracts.StoryReadyToIntegrate: {contracts.StoryImplementing},
	// The task waits for a person, then goes on or ends.
	contracts.StoryPaused: {contracts.StoryImplementing, contracts.StoryDelivered, contracts.StoryReadyToIntegrate, contracts.StoryImplementationFailed},
}

// transitionImplementation moves p to status to. A delivery archives the
// idea; a finalized idea (LifecycleStoryBranchV1) is ready to integrate and
// stays in the list until its integration archives it; a launch (or retry)
// brings it back to the list; a failure is not archived.
func transitionImplementation(p *db.UpdateStoryParams, to, reason string, now time.Time) error {
	if !slices.Contains(implementationTransitions[p.Status], to) {
		return conflictf("invalid status transition %s → %s", p.Status, to)
	}
	p.Status, p.StatusReason, p.UpdatedAt = to, reason, now
	switch to {
	case contracts.StoryDelivered:
		p.ArchivedAt = &now
	case contracts.StoryImplementing, contracts.StoryReadyToIntegrate:
		p.ArchivedAt = nil
	}
	return nil
}

// implementationStatus reports whether the idea is past the approval of its
// plan: the plan loop is closed.
func implementationStatus(status string) bool {
	switch status {
	case contracts.StoryImplementing, contracts.StoryPaused, contracts.StoryDelivered, contracts.StoryImplementationFailed,
		contracts.StoryReadyToIntegrate, contracts.StoryIntegrating, contracts.StoryIntegrated:
		return true
	}
	return false
}

// executionOutcome maps the status of a development task to the outcome of its
// implementation run; "" while the task is still going.
func executionOutcome(status string) string {
	switch {
	case status == contracts.ExecutionDelivered || status == contracts.ExecutionTestsGreen:
		return contracts.ReportDelivered
	case strings.HasPrefix(status, "BLOCKED") || status == circuit.ExecutionTestsFailed:
		return contracts.ReportFailed
	}
	return ""
}

var implementSchemaBlob = blob{"implement/agent_output.schema.json", `{
  "type": "object",
  "required": ["outcome", "commit", "session_id", "handoff"],
  "properties": {
    "outcome": {"type": "string"},
    "commit": {"type": "string"},
    "session_id": {"type": "string"},
    "handoff": {
      "type": "object",
      "required": ["summary", "commit"],
      "properties": {
        "summary": {"type": "string"},
        "commit": {"type": "string"},
        "files_changed": {"type": "array", "items": {"type": "string"}},
        "notes": {"type": "string"},
        "report_md": {"type": "string"}
      }
    }
  }
}
`}

// insertImplementationRun records the run that follows task. Its prompt is
// the approved plan given to the agent as the spec. warnings are kept in
// its input for the report (e.g. a unit whose model fell back to the default),
// with the flow pinned in the task. Its work item is the latest of the task:
// a task continued after a redesign gets a new run.
func (s *Service) insertImplementationRun(ctx context.Context, q *db.Queries, story db.Story, execution contracts.ExecutionView, flow *contracts.FlowRef, spec string, warnings []string, now time.Time) (db.Run, error) {
	if len(execution.Attempts) == 0 {
		return db.Run{}, fmt.Errorf("task %s has no work item", execution.ID)
	}
	prompt := blob{"implement/spec.md", spec}
	for _, b := range []blob{prompt, implementSchemaBlob} {
		if err := q.UpsertSkillBlob(ctx, db.UpsertSkillBlobParams{Sha256: b.ref().SHA256, Name: b.name, Content: b.content}); err != nil {
			return db.Run{}, err
		}
	}
	n, err := q.CountImplementationRuns(ctx, story.ID)
	if err != nil {
		return db.Run{}, err
	}
	inputDoc := map[string]any{
		"task_id": execution.ID, "branch": execution.Branch, "base_ref": execution.BaseRef, "repo_path": execution.RepoPath,
		"repo_url": execution.RepoURL, "model": execution.Model, "plan_version": story.ApprovedPlanVersion,
		"models": executionModels(execution), "units": len(execution.Tasks), "warnings": nonNil(warnings), "flow": flowInput(flow),
	}
	last := execution.Attempts[len(execution.Attempts)-1]
	if strings.HasPrefix(last.FeedbackFrom, "recovery:") {
		inputDoc["resume_failed_item"] = strings.TrimPrefix(last.FeedbackFrom, "recovery:")
		if execution.Flow != nil {
			inputDoc["flow"] = map[string]any{"flow_id": execution.Flow.FlowID, "name": execution.Flow.Name, "version": execution.Flow.Version}
		}
	}
	input, err := json.Marshal(inputDoc)
	if err != nil {
		return db.Run{}, err
	}
	id := newID("R")
	if err := q.InsertRun(ctx, db.InsertRunParams{
		ID: id, StoryID: story.ID, Kind: contracts.KindImplementation, Round: int32(n) + 1, WorkItemID: execution.Attempts[len(execution.Attempts)-1].WorkItemID,
		Status: contracts.RunQueued, Provider: "claude", Model: execution.Model, StoryVersion: story.CurrentVersion,
		PlanVersion: story.ApprovedPlanVersion, PromptSha256: prompt.ref().SHA256, SchemaSha256: implementSchemaBlob.ref().SHA256,
		Input: input, ExecutionID: execution.ID, CreatedAt: now,
	}); err != nil {
		return db.Run{}, err
	}
	return q.GetRun(ctx, id)
}

// flowInput identifies the pinned flow in the input of the run (nil: the
// built-in flow of the circuit).
func flowInput(flow *contracts.FlowRef) map[string]any {
	if flow == nil {
		return nil
	}
	return map[string]any{"flow_id": flow.FlowID, "name": flow.Name, "version": flow.Version}
}

// executionOf returns the development task that owns a work item, or "".
func (s *Service) executionOf(workItemID string) string {
	if s.executions == nil {
		return ""
	}
	return s.executions.ExecutionOfItem(workItemID)
}

// syncExecution ends the implementation run of a task that reached a final
// status. The circuit applies its own transition first (the server notifies
// it before planning).
func (s *Service) syncExecution(ctx context.Context, executionID string) error {
	view, err := s.executions.Get(ctx, executionID)
	if errors.Is(err, circuit.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	// The idea may have been archived by this step (delivered or integrated),
	// or wait for it to stop to be cleaned.
	defer s.kickCleanup(ctx, view.StoryID)
	if err := s.followCorrection(ctx, view); err != nil {
		return err
	}
	outcome := executionOutcome(view.Status)
	if outcome == "" {
		return s.followPause(ctx, view)
	}
	kind := ""
	for _, ex := range view.Attempts {
		if ex.ErrorKind != "" {
			kind = ex.ErrorKind
		}
		// A step cancelled before a runner took it fails without a report.
		if item, err := s.queue.Get(ctx, ex.WorkItemID); err == nil && item.Status == work.ItemFailed && item.CancelRequested {
			kind = "cancelled"
		}
	}
	// The task ended: a call its runner never closed (the lease expired with no
	// attempts left, or it was cancelled and the runner is gone) ends with it.
	s.closeExecutionCalls(ctx, view)
	if outcome != contracts.ReportFailed {
		kind = ""
	}
	return s.finishImplementation(ctx, view, outcome, kind, view.BlockedReason)
}

// ExecutionChanged follows a task changed outside a result: a person responded to
// its pause, so its idea goes on implementing or ends.
func (s *Service) ExecutionChanged(ctx context.Context, executionID string) error {
	if s.executions == nil {
		return nil
	}
	return s.syncExecution(ctx, executionID)
}

// followPause moves the idea of a task waiting for a person to PAUSED, with
// the reason of the pause, and back to IMPLEMENTING when the task goes on.
// Only the task the idea executes moves it; its run stays active meanwhile.
func (s *Service) followPause(ctx context.Context, view contracts.ExecutionView) error {
	if view.StoryID == "" {
		return nil
	}
	waiting := view.Status == contracts.ExecutionWaitingHuman
	return s.tx(ctx, func(q *db.Queries) error {
		story, err := lockStory(ctx, q, view.StoryID)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil || story.ExecutionID != view.ID {
			return err
		}
		p := storyParams(story)
		switch {
		case waiting && story.Status == contracts.StoryImplementing:
			err = transitionImplementation(&p, contracts.StoryPaused, view.BlockedReason, s.now())
		case !waiting && story.Status == contracts.StoryPaused:
			err = transitionImplementation(&p, contracts.StoryImplementing, "", s.now())
		default:
			return nil
		}
		if err != nil {
			return err
		}
		return q.UpdateStory(ctx, p)
	})
}

// finishImplementation ends the run of the task in one transaction: its
// result, its report and the transition of the idea. A run that already
// ended is left as it is. Only the latest run of the idea moves it.
func (s *Service) finishImplementation(ctx context.Context, view contracts.ExecutionView, outcome, errKind, message string) error {
	if view.StoryID == "" {
		return nil
	}
	return s.tx(ctx, func(q *db.Queries) error {
		now := s.now()
		r, err := q.GetRunByExecutionForUpdate(ctx, view.ID)
		if err != nil && !store.IsNoRows(err) {
			return err
		}
		story, ierr := lockStory(ctx, q, view.StoryID)
		if errors.Is(ierr, ErrNotFound) {
			return nil
		}
		if ierr != nil {
			return ierr
		}
		if err != nil {
			// A task started before runs followed implementations.
			if r, err = s.legacyRun(ctx, q, story, view, now); err != nil || r.ID == "" {
				return err
			}
		}
		if !isActive(r.Status) {
			return nil
		}

		status := contracts.RunSucceeded
		if outcome == contracts.ReportFailed {
			status = contracts.RunFailed
			if errKind == "cancelled" {
				status = contracts.RunCancelled
			}
		}
		last, err := s.lastAgentMessage(ctx, q, r.ID)
		if err != nil {
			return err
		}
		output, err := json.Marshal(view)
		if err != nil {
			return err
		}
		metricsView := view
		// A recovery run accounts only for interventions from its first item.
		for i, ex := range view.Attempts {
			if ex.WorkItemID == r.WorkItemID {
				metricsView.Attempts = view.Attempts[i:]
				break
			}
		}
		cost, turns := agentMetrics(metricsView)
		var dur *int64
		if r.StartedAt != nil {
			d := now.Sub(*r.StartedAt).Milliseconds()
			dur = &d
		}
		models := executionModels(view)
		if err := q.FinishRun(ctx, db.FinishRunParams{
			ID: r.ID, Status: status, SessionID: view.SessionID, BranchHead: view.LastCommit, CostUsd: cost, DurationMs: dur,
			NumTurns: turns, ModelsUsed: models, Output: output, ErrorKind: errKind, Message: message, EndedAt: &now,
		}); err != nil {
			return err
		}
		// Whatever way the task ended (delivered, blocked, cancelled, no
		// heartbeat), no attempt of its run is left open.
		if err := q.EndStepAttemptsOfRun(ctx, db.EndStepAttemptsOfRunParams{RunID: r.ID, EndedAt: &now}); err != nil {
			return err
		}
		var input struct {
			Warnings []string `json:"warnings"`
		}
		_ = json.Unmarshal(r.Input, &input)
		content := buildReport(reportInput{Outcome: outcome, Execution: view, RunID: r.ID, ErrorKind: errKind, Reason: message, LastAgentMessage: last, Warnings: input.Warnings})
		if err := q.InsertImplementationReport(ctx, db.InsertImplementationReportParams{
			ID: newID("IR"), StoryID: story.ID, RunID: r.ID, Outcome: outcome, ContentMd: content, CreatedAt: now,
		}); err != nil {
			return err
		}

		if story.LastRunID != "" && story.LastRunID != r.ID {
			return nil // a newer run moves the idea
		}
		p := storyParams(story)
		to, reason := contracts.StoryDelivered, ""
		if outcome == contracts.ReportDelivered && view.Lifecycle == contracts.LifecycleStoryBranchV1 {
			// Finished and checked on its branch: the target branch is not
			// touched until a person integrates it.
			to = contracts.StoryReadyToIntegrate
		}
		if outcome == contracts.ReportFailed {
			to = contracts.StoryImplementationFailed
			reason = fmt.Sprintf("the implementation failed (%s): %s", orDefault(errKind, view.Status), tail(message, 500))
		}
		if err := transitionImplementation(&p, to, reason, now); err != nil {
			s.log.Warn("idea not moved by its implementation", "idea_id", story.ID, "run_id", r.ID, "error", err)
			return nil
		}
		p.LastRunID = r.ID
		if err := q.UpdateStory(ctx, p); err != nil {
			return err
		}
		if p.ArchivedAt != nil && story.ArchivedAt == nil {
			// Delivered and archived: its local copy is no longer needed.
			return requestCleanup(ctx, q, story.ID, now)
		}
		return nil
	})
}

// legacyRun creates the run of a task launched before implementation runs
// existed, so that its end is recorded like any other.
func (s *Service) legacyRun(ctx context.Context, q *db.Queries, story db.Story, view contracts.ExecutionView, now time.Time) (db.Run, error) {
	if story.ApprovedPlanVersion == nil || story.ExecutionID != view.ID {
		return db.Run{}, nil
	}
	plan, err := q.GetPlanVersion(ctx, db.GetPlanVersionParams{StoryID: story.ID, Version: *story.ApprovedPlanVersion})
	if err != nil {
		return db.Run{}, err
	}
	r, err := s.insertImplementationRun(ctx, q, story, view, nil, plan.PlanMd, nil, now)
	if err != nil {
		return db.Run{}, err
	}
	if story.LastRunID == "" {
		if err := q.UpdateStory(ctx, withLastRun(story, r.ID)); err != nil {
			return db.Run{}, err
		}
	}
	return r, nil
}

func withLastRun(story db.Story, runID string) db.UpdateStoryParams {
	p := storyParams(story)
	p.LastRunID = runID
	return p
}

// lastAgentMessage is the final message of the agent in the transcript (the
// result of its last turn), used when the agent wrote no report.
func (s *Service) lastAgentMessage(ctx context.Context, q *db.Queries, runID string) (string, error) {
	rows, err := q.ListLastRunEvents(ctx, db.ListLastRunEventsParams{RunID: runID, MaxRows: 200})
	if err != nil {
		return "", err
	}
	for _, e := range rows { // newest first
		var ev struct {
			Type   string `json:"type"`
			Result string `json:"result"`
		}
		if json.Unmarshal([]byte(e.Line), &ev) == nil && ev.Type == "result" && strings.TrimSpace(ev.Result) != "" {
			return strings.TrimSpace(ev.Result), nil
		}
	}
	return "", nil
}

// agentMetrics adds up the cost and turns the agent reported on each
// intervention.
func agentMetrics(view contracts.ExecutionView) (*float64, *int32) {
	var cost float64
	var turns int32
	seen := false
	for _, ex := range view.Attempts {
		if ex.Kind != "agent" || len(ex.Output) == 0 {
			continue
		}
		var out contracts.AgentOutput
		if json.Unmarshal(ex.Output, &out) != nil {
			continue
		}
		if out.CostUSD != nil {
			cost += *out.CostUSD
			seen = true
		}
		if out.NumTurns != nil {
			turns += int32(*out.NumTurns)
			seen = true
		}
	}
	if !seen {
		return nil, nil
	}
	return &cost, &turns
}

// executionModels lists the models a task runs its agents with: those of its
// units (the model of the task for a unit without one), or the model of the
// task.
func executionModels(view contracts.ExecutionView) []string {
	models := []string{}
	add := func(m string) {
		if m != "" && !slices.Contains(models, m) {
			models = append(models, m)
		}
	}
	for _, u := range view.Tasks {
		add(orDefault(u.Model, view.Model))
	}
	if len(view.Tasks) == 0 {
		add(view.Model)
	}
	return models
}

// taskCosts adds up the cost the agent reported on each unit, by unit id.
func taskCosts(view contracts.ExecutionView) map[string]float64 {
	costs := map[string]float64{}
	for _, ex := range view.Attempts {
		if ex.Kind != "agent" || ex.Task == "" || len(ex.Output) == 0 {
			continue
		}
		var out contracts.AgentOutput
		if json.Unmarshal(ex.Output, &out) == nil && out.CostUSD != nil {
			costs[ex.Task] += *out.CostUSD
		}
	}
	return costs
}

// reconcileImplementation ends the run of a task that reached a final
// status, or whose runner stopped sending heartbeats for longer than
// HeartbeatGrace after its lease expired.
func (s *Service) reconcileImplementation(ctx context.Context, r db.Run) error {
	if s.executions == nil {
		return nil
	}
	view, err := s.executions.Get(ctx, r.ExecutionID)
	if errors.Is(err, circuit.ErrNotFound) {
		lost := contracts.ExecutionView{ID: r.ExecutionID, StoryID: r.StoryID, Status: "LOST"}
		return s.finishImplementation(ctx, lost, contracts.ReportFailed, "task_lost", "the development task of this run no longer exists")
	}
	if err != nil {
		return err
	}
	if executionOutcome(view.Status) != "" || view.Status == contracts.ExecutionWaitingHuman {
		return s.syncExecution(ctx, view.ID)
	}
	if len(view.Attempts) == 0 {
		return nil
	}
	last := view.Attempts[len(view.Attempts)-1]
	item, err := s.queue.Get(ctx, last.WorkItemID)
	if err != nil {
		return err
	}
	if item.Status != work.ItemLeased || s.now().Before(item.LeaseExpiresAt.Add(s.cfg.HeartbeatGrace)) {
		return nil
	}
	// Tell the runner to stop if it ever comes back.
	status, callKind, _ := orphanedCallEnd(item, s.now())
	if _, err := s.queue.Cancel(ctx, item.ID); err != nil {
		return err
	}
	if err := s.closeStaleCalls(ctx, s.q(), item.ID, math.MaxInt32, status, callKind); err != nil {
		return err
	}
	msg := fmt.Sprintf("no heartbeat from runner %s since %s", item.RunnerID, item.LeaseExpiresAt.UTC().Format(time.RFC3339))
	return s.finishImplementation(ctx, view, contracts.ReportFailed, "heartbeat_timeout", msg)
}

// cancelImplementation asks the runner to stop the step in progress of the
// task; a step still in the queue is cancelled at once.
func (s *Service) cancelImplementation(ctx context.Context, r db.Run) error {
	if s.executions == nil {
		return conflictf("task execution is not enabled")
	}
	view, err := s.executions.Get(ctx, r.ExecutionID)
	if err != nil {
		return err
	}
	if view.Status == contracts.ExecutionWaitingHuman {
		// Nothing runs: the person stops the task instead of answering.
		stopped, err := s.executions.Respond(ctx, view.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionStop, Note: "the run was cancelled"})
		if err != nil {
			return err
		}
		return s.finishImplementation(ctx, stopped, contracts.ReportFailed, "cancelled", stopped.BlockedReason)
	}
	for _, ex := range view.Attempts {
		if ex.Status == strings.ToLower(string(work.ItemReady)) || ex.Status == strings.ToLower(string(work.ItemLeased)) {
			if _, err := s.queue.Cancel(ctx, ex.WorkItemID); err != nil {
				return err
			}
		}
	}
	return s.syncExecution(ctx, r.ExecutionID)
}

// ArchiveStory hides the idea from the default list (archived) or brings it
// back. The status does not change. Archiving it cleans its local copy (see
// startCleanup); archiving again an archived idea whose cleanup failed, or
// that never had one, repeats it. Bringing it back recreates nothing, and
// cancels a cleanup no runner took yet.
func (s *Service) ArchiveStory(ctx context.Context, id string, archived bool) (contracts.StoryView, error) {
	var clean, cancel bool
	err := s.tx(ctx, func(q *db.Queries) error {
		story, err := lockStory(ctx, q, id)
		if err != nil {
			return err
		}
		now := s.now()
		if (story.ArchivedAt != nil) == archived {
			if !archived {
				return nil
			}
			c, err := q.GetStoryCleanup(ctx, id)
			if err == nil && c.State != contracts.CleanupFailed {
				return nil
			}
			if err != nil && !store.IsNoRows(err) {
				return err
			}
			clean = true
			return requestCleanup(ctx, q, id, now)
		}
		var at *time.Time
		if archived {
			at = &now
		}
		if err := q.SetStoryArchived(ctx, db.SetStoryArchivedParams{ID: id, ArchivedAt: at}); err != nil {
			return err
		}
		if !archived {
			cancel = true
			return nil
		}
		clean = true
		return requestCleanup(ctx, q, id, now)
	})
	if err != nil {
		return contracts.StoryView{}, err
	}
	switch {
	case clean:
		s.kickCleanup(ctx, id)
	case cancel:
		if err := s.cancelCleanup(ctx, id); err != nil {
			s.log.Warn("the cleanup of an unarchived idea could not be cancelled", "idea_id", id, "error", err)
		}
	}
	return s.GetStory(ctx, id)
}

// ListReports returns the implementation reports of an idea, newest first.
func (s *Service) ListReports(ctx context.Context, storyID string) ([]contracts.ImplementationReportView, error) {
	q := s.q()
	if _, err := q.GetStory(ctx, storyID); store.IsNoRows(err) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, err
	}
	rows, err := q.ListImplementationReports(ctx, storyID)
	if err != nil {
		return nil, err
	}
	out := make([]contracts.ImplementationReportView, 0, len(rows))
	for _, r := range rows {
		out = append(out, reportView(r))
	}
	return out, nil
}

// GetReport returns one implementation report.
func (s *Service) GetReport(ctx context.Context, id string) (contracts.ImplementationReportView, error) {
	r, err := s.q().GetImplementationReport(ctx, id)
	if store.IsNoRows(err) {
		return contracts.ImplementationReportView{}, ErrNotFound
	}
	if err != nil {
		return contracts.ImplementationReportView{}, err
	}
	return reportView(r), nil
}

func reportView(r db.ImplementationReport) contracts.ImplementationReportView {
	return contracts.ImplementationReportView{ID: r.ID, StoryID: r.StoryID, RunID: r.RunID, Outcome: r.Outcome, ContentMD: r.ContentMd, CreatedAt: r.CreatedAt, TaskID: optString(r.TaskID)}
}

// ListRuns returns the runs of every idea, newest first, optionally of one
// kind, one idea and one task.
func (s *Service) ListRuns(ctx context.Context, kind, storyID, executionID string, limit int) ([]contracts.RunListItem, error) {
	if kind != "" && kind != contracts.KindPlan && kind != contracts.KindReview && kind != contracts.KindImplementation && kind != contracts.KindElaborate {
		return nil, invalidf("unknown run type %q", kind)
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.q().ListRuns(ctx, db.ListRunsParams{Kind: kind, StoryID: storyID, ExecutionID: executionID, MaxRows: int32(limit)})
	if err != nil {
		return nil, err
	}
	out := make([]contracts.RunListItem, 0, len(rows))
	for _, r := range rows {
		out = append(out, contracts.RunListItem{RunSummary: s.runSummary(ctx, r.Run), StoryTitle: r.StoryTitle})
	}
	return out, nil
}

// implementationResult is the result of an implementation run, from the task
// stored when it ended (or the live task while it runs).
func (s *Service) implementationResult(ctx context.Context, q *db.Queries, r db.Run) *contracts.ImplementationResult {
	var view contracts.ExecutionView
	if len(r.Output) > 0 {
		_ = json.Unmarshal(r.Output, &view)
	} else if s.executions != nil {
		view, _ = s.executions.Get(ctx, r.ExecutionID)
	}
	res := &contracts.ImplementationResult{Branch: view.Branch, Commit: view.LastCommit, ExecutionStatus: view.Status, Error: view.BlockedReason, Integration: view.Integration}
	if res.Error == "" && r.ErrorKind != "" {
		res.Error = r.ErrorKind + ": " + r.Message
	}
	if rep, err := q.GetImplementationReportByRun(ctx, r.ID); err == nil {
		res.ReportID = rep.ID
	}
	return res
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func optString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
