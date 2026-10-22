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
	contracts.IdeaApproved:             {contracts.IdeaImplementing},
	contracts.IdeaImplementationFailed: {contracts.IdeaImplementing}, // retry
	contracts.IdeaImplementing:         {contracts.IdeaDelivered, contracts.IdeaReadyToIntegrate, contracts.IdeaImplementationFailed, contracts.IdeaPaused},
	// A correction unit reopens a finalized idea.
	contracts.IdeaReadyToIntegrate: {contracts.IdeaImplementing},
	// The task waits for a person, then goes on or ends.
	contracts.IdeaPaused: {contracts.IdeaImplementing, contracts.IdeaDelivered, contracts.IdeaReadyToIntegrate, contracts.IdeaImplementationFailed},
}

// transitionImplementation moves p to status to. A delivery archives the
// idea; a finalized idea (LifecycleIdeaBranchV1) is ready to integrate and
// stays in the list until its integration archives it; a launch (or retry)
// brings it back to the list; a failure is not archived.
func transitionImplementation(p *db.UpdateStoryParams, to, reason string, now time.Time) error {
	if !slices.Contains(implementationTransitions[p.Status], to) {
		return conflictf("invalid status transition %s → %s", p.Status, to)
	}
	p.Status, p.StatusReason, p.UpdatedAt = to, reason, now
	switch to {
	case contracts.IdeaDelivered:
		p.ArchivedAt = &now
	case contracts.IdeaImplementing, contracts.IdeaReadyToIntegrate:
		p.ArchivedAt = nil
	}
	return nil
}

// implementationStatus reports whether the idea is past the approval of its
// plan: the plan loop is closed.
func implementationStatus(status string) bool {
	switch status {
	case contracts.IdeaImplementing, contracts.IdeaPaused, contracts.IdeaDelivered, contracts.IdeaImplementationFailed,
		contracts.IdeaReadyToIntegrate, contracts.IdeaIntegrating, contracts.IdeaIntegrated:
		return true
	}
	return false
}

// taskOutcome maps the status of a development task to the outcome of its
// implementation run; "" while the task is still going.
func taskOutcome(status string) string {
	switch {
	case status == contracts.TaskDelivered || status == contracts.TaskTestsGreen:
		return contracts.ReportDelivered
	case strings.HasPrefix(status, "BLOCKED") || status == circuit.TaskTestsFailed:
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
func (s *Service) insertImplementationRun(ctx context.Context, q *db.Queries, idea db.Story, task contracts.TaskView, flow *contracts.FlowRef, spec string, warnings []string, now time.Time) (db.Run, error) {
	if len(task.Executions) == 0 {
		return db.Run{}, fmt.Errorf("task %s has no work item", task.ID)
	}
	prompt := blob{"implement/spec.md", spec}
	for _, b := range []blob{prompt, implementSchemaBlob} {
		if err := q.UpsertPromptBlob(ctx, db.UpsertPromptBlobParams{Sha256: b.ref().SHA256, Name: b.name, Content: b.content}); err != nil {
			return db.Run{}, err
		}
	}
	n, err := q.CountImplementationRuns(ctx, idea.ID)
	if err != nil {
		return db.Run{}, err
	}
	inputDoc := map[string]any{
		"task_id": task.ID, "branch": task.Branch, "base_ref": task.BaseRef, "repo_path": task.RepoPath,
		"repo_url": task.RepoURL, "model": task.Model, "plan_version": idea.ApprovedPlanVersion,
		"models": taskModels(task), "units": len(task.Units), "warnings": nonNil(warnings), "flow": flowInput(flow),
	}
	last := task.Executions[len(task.Executions)-1]
	if strings.HasPrefix(last.FeedbackFrom, "recovery:") {
		inputDoc["resume_failed_item"] = strings.TrimPrefix(last.FeedbackFrom, "recovery:")
		if task.Flow != nil {
			inputDoc["flow"] = map[string]any{"flow_id": task.Flow.FlowID, "name": task.Flow.Name, "version": task.Flow.Version}
		}
	}
	input, err := json.Marshal(inputDoc)
	if err != nil {
		return db.Run{}, err
	}
	id := newID("R")
	if err := q.InsertRun(ctx, db.InsertRunParams{
		ID: id, StoryID: idea.ID, Kind: contracts.KindImplementation, Round: int32(n) + 1, WorkItemID: task.Executions[len(task.Executions)-1].WorkItemID,
		Status: contracts.RunQueued, Provider: "claude", Model: task.Model, StoryVersion: idea.CurrentVersion,
		PlanVersion: idea.ApprovedPlanVersion, PromptSha256: prompt.ref().SHA256, SchemaSha256: implementSchemaBlob.ref().SHA256,
		Input: input, ExecutionID: task.ID, CreatedAt: now,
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

// taskOf returns the development task that owns a work item, or "".
func (s *Service) taskOf(workItemID string) string {
	if s.tasks == nil {
		return ""
	}
	return s.tasks.TaskOfItem(workItemID)
}

// syncTask ends the implementation run of a task that reached a final
// status. The circuit applies its own transition first (the server notifies
// it before planning).
func (s *Service) syncTask(ctx context.Context, taskID string) error {
	view, err := s.tasks.Get(ctx, taskID)
	if errors.Is(err, circuit.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	// The idea may have been archived by this step (delivered or integrated),
	// or wait for it to stop to be cleaned.
	defer s.kickCleanup(ctx, view.IdeaID)
	if err := s.followCorrection(ctx, view); err != nil {
		return err
	}
	outcome := taskOutcome(view.Status)
	if outcome == "" {
		return s.followPause(ctx, view)
	}
	kind := ""
	for _, ex := range view.Executions {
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
	s.closeTaskCalls(ctx, view)
	if outcome != contracts.ReportFailed {
		kind = ""
	}
	return s.finishImplementation(ctx, view, outcome, kind, view.BlockedReason)
}

// TaskChanged follows a task changed outside a result: a person responded to
// its pause, so its idea goes on implementing or ends.
func (s *Service) TaskChanged(ctx context.Context, taskID string) error {
	if s.tasks == nil {
		return nil
	}
	return s.syncTask(ctx, taskID)
}

// followPause moves the idea of a task waiting for a person to PAUSED, with
// the reason of the pause, and back to IMPLEMENTING when the task goes on.
// Only the task the idea executes moves it; its run stays active meanwhile.
func (s *Service) followPause(ctx context.Context, view contracts.TaskView) error {
	if view.IdeaID == "" {
		return nil
	}
	waiting := view.Status == contracts.TaskWaitingHuman
	return s.tx(ctx, func(q *db.Queries) error {
		idea, err := lockIdea(ctx, q, view.IdeaID)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil || idea.ExecutionID != view.ID {
			return err
		}
		p := ideaParams(idea)
		switch {
		case waiting && idea.Status == contracts.IdeaImplementing:
			err = transitionImplementation(&p, contracts.IdeaPaused, view.BlockedReason, s.now())
		case !waiting && idea.Status == contracts.IdeaPaused:
			err = transitionImplementation(&p, contracts.IdeaImplementing, "", s.now())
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
func (s *Service) finishImplementation(ctx context.Context, view contracts.TaskView, outcome, errKind, message string) error {
	if view.IdeaID == "" {
		return nil
	}
	return s.tx(ctx, func(q *db.Queries) error {
		now := s.now()
		r, err := q.GetRunByExecutionForUpdate(ctx, view.ID)
		if err != nil && !store.IsNoRows(err) {
			return err
		}
		idea, ierr := lockIdea(ctx, q, view.IdeaID)
		if errors.Is(ierr, ErrNotFound) {
			return nil
		}
		if ierr != nil {
			return ierr
		}
		if err != nil {
			// A task started before runs followed implementations.
			if r, err = s.legacyRun(ctx, q, idea, view, now); err != nil || r.ID == "" {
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
		for i, ex := range view.Executions {
			if ex.WorkItemID == r.WorkItemID {
				metricsView.Executions = view.Executions[i:]
				break
			}
		}
		cost, turns := agentMetrics(metricsView)
		var dur *int64
		if r.StartedAt != nil {
			d := now.Sub(*r.StartedAt).Milliseconds()
			dur = &d
		}
		models := taskModels(view)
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
		content := buildReport(reportInput{Outcome: outcome, Task: view, RunID: r.ID, ErrorKind: errKind, Reason: message, LastAgentMessage: last, Warnings: input.Warnings})
		if err := q.InsertImplementationReport(ctx, db.InsertImplementationReportParams{
			ID: newID("IR"), StoryID: idea.ID, RunID: r.ID, Outcome: outcome, ContentMd: content, CreatedAt: now,
		}); err != nil {
			return err
		}

		if idea.LastRunID != "" && idea.LastRunID != r.ID {
			return nil // a newer run moves the idea
		}
		p := ideaParams(idea)
		to, reason := contracts.IdeaDelivered, ""
		if outcome == contracts.ReportDelivered && view.Lifecycle == contracts.LifecycleIdeaBranchV1 {
			// Finished and checked on its branch: the target branch is not
			// touched until a person integrates it.
			to = contracts.IdeaReadyToIntegrate
		}
		if outcome == contracts.ReportFailed {
			to = contracts.IdeaImplementationFailed
			reason = fmt.Sprintf("the implementation failed (%s): %s", orDefault(errKind, view.Status), tail(message, 500))
		}
		if err := transitionImplementation(&p, to, reason, now); err != nil {
			s.log.Warn("idea not moved by its implementation", "idea_id", idea.ID, "run_id", r.ID, "error", err)
			return nil
		}
		p.LastRunID = r.ID
		if err := q.UpdateStory(ctx, p); err != nil {
			return err
		}
		if p.ArchivedAt != nil && idea.ArchivedAt == nil {
			// Delivered and archived: its local copy is no longer needed.
			return requestCleanup(ctx, q, idea.ID, now)
		}
		return nil
	})
}

// legacyRun creates the run of a task launched before implementation runs
// existed, so that its end is recorded like any other.
func (s *Service) legacyRun(ctx context.Context, q *db.Queries, idea db.Story, view contracts.TaskView, now time.Time) (db.Run, error) {
	if idea.ApprovedPlanVersion == nil || idea.ExecutionID != view.ID {
		return db.Run{}, nil
	}
	plan, err := q.GetPlanVersion(ctx, db.GetPlanVersionParams{StoryID: idea.ID, Version: *idea.ApprovedPlanVersion})
	if err != nil {
		return db.Run{}, err
	}
	r, err := s.insertImplementationRun(ctx, q, idea, view, nil, plan.PlanMd, nil, now)
	if err != nil {
		return db.Run{}, err
	}
	if idea.LastRunID == "" {
		if err := q.UpdateStory(ctx, withLastRun(idea, r.ID)); err != nil {
			return db.Run{}, err
		}
	}
	return r, nil
}

func withLastRun(idea db.Story, runID string) db.UpdateStoryParams {
	p := ideaParams(idea)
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
func agentMetrics(view contracts.TaskView) (*float64, *int32) {
	var cost float64
	var turns int32
	seen := false
	for _, ex := range view.Executions {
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

// taskModels lists the models a task runs its agents with: those of its
// units (the model of the task for a unit without one), or the model of the
// task.
func taskModels(view contracts.TaskView) []string {
	models := []string{}
	add := func(m string) {
		if m != "" && !slices.Contains(models, m) {
			models = append(models, m)
		}
	}
	for _, u := range view.Units {
		add(orDefault(u.Model, view.Model))
	}
	if len(view.Units) == 0 {
		add(view.Model)
	}
	return models
}

// unitCosts adds up the cost the agent reported on each unit, by unit id.
func unitCosts(view contracts.TaskView) map[string]float64 {
	costs := map[string]float64{}
	for _, ex := range view.Executions {
		if ex.Kind != "agent" || ex.Unit == "" || len(ex.Output) == 0 {
			continue
		}
		var out contracts.AgentOutput
		if json.Unmarshal(ex.Output, &out) == nil && out.CostUSD != nil {
			costs[ex.Unit] += *out.CostUSD
		}
	}
	return costs
}

// reconcileImplementation ends the run of a task that reached a final
// status, or whose runner stopped sending heartbeats for longer than
// HeartbeatGrace after its lease expired.
func (s *Service) reconcileImplementation(ctx context.Context, r db.Run) error {
	if s.tasks == nil {
		return nil
	}
	view, err := s.tasks.Get(ctx, r.ExecutionID)
	if errors.Is(err, circuit.ErrNotFound) {
		lost := contracts.TaskView{ID: r.ExecutionID, IdeaID: r.StoryID, Status: "LOST"}
		return s.finishImplementation(ctx, lost, contracts.ReportFailed, "task_lost", "the development task of this run no longer exists")
	}
	if err != nil {
		return err
	}
	if taskOutcome(view.Status) != "" || view.Status == contracts.TaskWaitingHuman {
		return s.syncTask(ctx, view.ID)
	}
	if len(view.Executions) == 0 {
		return nil
	}
	last := view.Executions[len(view.Executions)-1]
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
	if s.tasks == nil {
		return conflictf("task execution is not enabled")
	}
	view, err := s.tasks.Get(ctx, r.ExecutionID)
	if err != nil {
		return err
	}
	if view.Status == contracts.TaskWaitingHuman {
		// Nothing runs: the person stops the task instead of answering.
		stopped, err := s.tasks.Respond(ctx, view.ID, contracts.TaskHumanResponse{Decision: contracts.DecisionStop, Note: "the run was cancelled"})
		if err != nil {
			return err
		}
		return s.finishImplementation(ctx, stopped, contracts.ReportFailed, "cancelled", stopped.BlockedReason)
	}
	for _, ex := range view.Executions {
		if ex.Status == strings.ToLower(string(work.ItemReady)) || ex.Status == strings.ToLower(string(work.ItemLeased)) {
			if _, err := s.queue.Cancel(ctx, ex.WorkItemID); err != nil {
				return err
			}
		}
	}
	return s.syncTask(ctx, r.ExecutionID)
}

// ArchiveIdea hides the idea from the default list (archived) or brings it
// back. The status does not change. Archiving it cleans its local copy (see
// startCleanup); archiving again an archived idea whose cleanup failed, or
// that never had one, repeats it. Bringing it back recreates nothing, and
// cancels a cleanup no runner took yet.
func (s *Service) ArchiveIdea(ctx context.Context, id string, archived bool) (contracts.IdeaView, error) {
	var clean, cancel bool
	err := s.tx(ctx, func(q *db.Queries) error {
		idea, err := lockIdea(ctx, q, id)
		if err != nil {
			return err
		}
		now := s.now()
		if (idea.ArchivedAt != nil) == archived {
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
		return contracts.IdeaView{}, err
	}
	switch {
	case clean:
		s.kickCleanup(ctx, id)
	case cancel:
		if err := s.cancelCleanup(ctx, id); err != nil {
			s.log.Warn("the cleanup of an unarchived idea could not be cancelled", "idea_id", id, "error", err)
		}
	}
	return s.GetIdea(ctx, id)
}

// ListReports returns the implementation reports of an idea, newest first.
func (s *Service) ListReports(ctx context.Context, ideaID string) ([]contracts.ImplementationReportView, error) {
	q := s.q()
	if _, err := q.GetStory(ctx, ideaID); store.IsNoRows(err) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, err
	}
	rows, err := q.ListImplementationReports(ctx, ideaID)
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
	return contracts.ImplementationReportView{ID: r.ID, IdeaID: r.StoryID, RunID: r.RunID, Outcome: r.Outcome, ContentMD: r.ContentMd, CreatedAt: r.CreatedAt}
}

// ListRuns returns the runs of every idea, newest first, optionally of one
// kind, one idea and one task.
func (s *Service) ListRuns(ctx context.Context, kind, ideaID, taskID string, limit int) ([]contracts.RunListItem, error) {
	if kind != "" && kind != contracts.KindPlan && kind != contracts.KindReview && kind != contracts.KindImplementation && kind != contracts.KindElaborate {
		return nil, invalidf("unknown run type %q", kind)
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.q().ListRuns(ctx, db.ListRunsParams{Kind: kind, StoryID: ideaID, ExecutionID: taskID, MaxRows: int32(limit)})
	if err != nil {
		return nil, err
	}
	out := make([]contracts.RunListItem, 0, len(rows))
	for _, r := range rows {
		out = append(out, contracts.RunListItem{RunSummary: s.runSummary(ctx, r.Run), IdeaTitle: r.StoryTitle})
	}
	return out, nil
}

// implementationResult is the result of an implementation run, from the task
// stored when it ended (or the live task while it runs).
func (s *Service) implementationResult(ctx context.Context, q *db.Queries, r db.Run) *contracts.ImplementationResult {
	var view contracts.TaskView
	if len(r.Output) > 0 {
		_ = json.Unmarshal(r.Output, &view)
	} else if s.tasks != nil {
		view, _ = s.tasks.Get(ctx, r.ExecutionID)
	}
	res := &contracts.ImplementationResult{Branch: view.Branch, Commit: view.LastCommit, TaskStatus: view.Status, Error: view.BlockedReason, Integration: view.Integration}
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
