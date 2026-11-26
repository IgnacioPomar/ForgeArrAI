package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"dor/internal/circuit"
	"dor/internal/store"
	"dor/internal/store/db"
	"dor/pkg/contracts"
)

// A redesign requested by the task of an idea is accepted with continue or
// restart (reject goes straight to the circuit). Accepting it ends the
// implementation run, brings the idea back to the plan loop with a planner
// round whose note is the proposal, and leaves the task AWAITING_PLAN.
// Approving the new plan applies the choice: continue keeps the completed
// units of the task and replaces the rest (a new run on the same task),
// restart supersedes the task with a new one on the base branch.

// AcceptRedesign applies the decision (continue or restart) of a person
// on the redesign requested by a task. On a task already waiting for its
// new plan it changes the choice.
func (s *Service) AcceptRedesign(ctx context.Context, executionID string, resp contracts.ExecutionHumanResponse) (contracts.ExecutionView, error) {
	if s.executions == nil {
		return contracts.ExecutionView{}, conflictf("task execution is not enabled")
	}
	resp.Decision = strings.ToLower(strings.TrimSpace(resp.Decision))
	resp.Note = strings.TrimSpace(resp.Note)
	if resp.Decision != contracts.DecisionContinue && resp.Decision != contracts.DecisionRestart {
		return contracts.ExecutionView{}, invalidf("a redesign is accepted with %q or %q", contracts.DecisionContinue, contracts.DecisionRestart)
	}
	view, err := s.executions.Get(ctx, executionID)
	if err != nil {
		return contracts.ExecutionView{}, executionErr(err)
	}
	if view.Status == contracts.ExecutionAwaitingPlan {
		view, err = s.executions.Respond(ctx, executionID, resp)
		return view, executionErr(err)
	}
	if view.Status != contracts.ExecutionWaitingHuman || view.Pause == nil || view.Pause.Reason != contracts.PauseRedesign {
		return contracts.ExecutionView{}, conflictf("task %s does not wait for a decision on a redesign (%s)", executionID, view.Status)
	}
	if view.StoryID == "" {
		return contracts.ExecutionView{}, conflictf("task %s implements no idea: there is no plan to redesign; reject the redesign or stop the task", executionID)
	}
	err = s.tx(ctx, func(q *db.Queries) error {
		story, err := lockStory(ctx, q, view.StoryID)
		if err != nil {
			return err
		}
		if story.ExecutionID != executionID || story.Status != contracts.StoryPaused {
			return conflictf("the idea %s is not paused on task %s (%s)", story.ID, executionID, story.Status)
		}
		now := s.now()
		if err := s.endForRedesign(ctx, q, view, resp.Decision); err != nil {
			return err
		}
		prev, err := latestPlan(ctx, q, story.ID)
		if err != nil {
			return err
		}
		round := int32(0)
		if prev != nil {
			round = prev.Version
		}
		if err := q.InsertNote(ctx, db.InsertNoteParams{StoryID: story.ID, Round: round, Text: redesignNote(view, resp), Origin: noteOfPlatform, CreatedAt: now}); err != nil {
			return err
		}
		// A redesign is new input: it gets a round even past the limit.
		if round+1 > story.MaxRounds {
			story.MaxRounds = round + 1
		}
		var completed []completedTask
		if resp.Decision == contracts.DecisionContinue {
			completed = completedOf(view)
		}
		if _, err := s.startRound(ctx, q, story, "", contracts.StartRoundRequest{}, completed); err != nil {
			return err
		}
		// Last, so that a refused decision rolls everything back.
		view, err = s.executions.Respond(ctx, executionID, resp)
		return executionErr(err)
	})
	if err != nil {
		return contracts.ExecutionView{}, err
	}
	return view, nil
}

// endForRedesign ends the implementation run of a task whose redesign was
// accepted: the task goes on (continue) or is replaced (restart) with a run
// of its own once the new plan is approved.
func (s *Service) endForRedesign(ctx context.Context, q *db.Queries, view contracts.ExecutionView, decision string) error {
	r, err := q.GetRunByExecutionForUpdate(ctx, view.ID)
	if store.IsNoRows(err) {
		return nil
	}
	if err != nil || !isActive(r.Status) {
		return err
	}
	output, err := json.Marshal(view)
	if err != nil {
		return err
	}
	cost, turns := agentMetrics(view)
	now := s.now()
	if err := q.FinishRun(ctx, db.FinishRunParams{
		ID: r.ID, Status: contracts.RunCancelled, SessionID: view.SessionID, BranchHead: view.LastCommit, CostUsd: cost,
		NumTurns: turns, ModelsUsed: executionModels(view), Output: output, ErrorKind: "redesign",
		Message: fmt.Sprintf("redesign accepted (%s): the task waits for the new plan", decision), EndedAt: &now,
	}); err != nil {
		return err
	}
	return q.EndStepAttemptsOfRun(ctx, db.EndStepAttemptsOfRunParams{RunID: r.ID, EndedAt: &now})
}

// redesignNote is the note of the planner round that follows an accepted
// redesign: the request of the agent and the choice of the person.
func redesignNote(view contracts.ExecutionView, resp contracts.ExecutionHumanResponse) string {
	var b strings.Builder
	p := view.Pause
	where := ""
	for i, u := range view.Tasks {
		if u.ID == p.Task {
			where = fmt.Sprintf(" at unit %d/%d (%s)", i+1, len(view.Tasks), u.Title)
		}
	}
	fmt.Fprintf(&b, "The implementing agent requested a redesign%s.\nReason: %s\nProposal: %s\n",
		where, strings.TrimSpace(p.Redesign.Reason), strings.TrimSpace(p.Redesign.Proposal))
	if resp.Decision == contracts.DecisionContinue {
		b.WriteString("The user accepted it and the implementation continues from that unit: keep the units already implemented and replan the rest.")
	} else {
		b.WriteString("The user accepted it and the implementation restarts from the base branch with the new plan.")
		if view.Lifecycle == contracts.LifecycleStoryBranchV1 {
			b.WriteString(" The branch of the idea starts over too: the squashes already published stay on the earlier branch, which is not reused.")
		}
	}
	if resp.Note != "" {
		b.WriteString("\nNote of the user: " + resp.Note)
	}
	return b.String()
}

// completedOf lists the units a task finished, in order. With a branch per
// idea the commit of a unit is its squash in the branch of the idea, not its
// private tip; a unit that changed nothing has none.
func completedOf(view contracts.ExecutionView) []completedTask {
	var out []completedTask
	for _, u := range view.Tasks[:view.ClosedLeaves()] {
		commit := u.Commit
		if view.Lifecycle == contracts.LifecycleStoryBranchV1 {
			commit = u.SquashCommit
		}
		out = append(out, completedTask{ID: u.ID, Title: u.Title, Commit: commit})
	}
	return out
}

// discardTaskBranches records as discarded the branches of the units of a
// task that were not published when its redesign was accepted: their work is
// replaced. The branches stay in the repository, with what they hold, until
// the idea is archived.
func (s *Service) discardTaskBranches(ctx context.Context, q *db.Queries, executionID string) error {
	rows, err := q.ListExecutionTaskBranches(ctx, executionID)
	if err != nil {
		return err
	}
	now := s.now()
	for _, b := range rows {
		if b.Status != contracts.TaskBranchActive {
			continue
		}
		if err := q.SetTaskBranchStatus(ctx, db.SetTaskBranchStatusParams{ID: b.ID, Status: contracts.TaskBranchDiscarded, UpdatedAt: now}); err != nil {
			return err
		}
	}
	return nil
}

// redesignTasks are the completed units of the task of the idea when it
// waits for a plan to continue with, for every planner round until then.
func (s *Service) redesignTasks(ctx context.Context, story db.Story) ([]completedTask, error) {
	view, ok, err := s.awaitingExecution(ctx, story)
	if err != nil || !ok || view.RedesignMode != contracts.DecisionContinue {
		return nil, err
	}
	return completedOf(view), nil
}

// awaitingExecution returns the task of the idea when it waits for a new plan.
func (s *Service) awaitingExecution(ctx context.Context, story db.Story) (contracts.ExecutionView, bool, error) {
	if s.executions == nil || story.ExecutionID == "" {
		return contracts.ExecutionView{}, false, nil
	}
	view, err := s.executions.Get(ctx, story.ExecutionID)
	if errors.Is(err, circuit.ErrNotFound) {
		return contracts.ExecutionView{}, false, nil
	}
	if err != nil {
		return contracts.ExecutionView{}, false, err
	}
	return view, view.Status == contracts.ExecutionAwaitingPlan, nil
}

// applyRedesign applies the choice of the person once the new plan of the
// idea (already APPROVED) is approved: continue goes on with the same task,
// restart supersedes it with a new task. Nothing happens for an idea whose
// task does not wait for a plan.
func (s *Service) applyRedesign(ctx context.Context, q *db.Queries, story db.Story, plan db.GetPlanVersionRow) error {
	view, ok, err := s.awaitingExecution(ctx, story)
	if err != nil || !ok {
		return err
	}
	model := orDefault(story.ExecutionModel, story.Model)
	if view.RedesignMode == contracts.DecisionRestart {
		// The new task opens the next generation of the branch of the idea
		// from the target; the earlier generation is superseded and keeps
		// its branch, with the squashes it published.
		inherited := view.SaidWhileRunning()
		execution, err := s.launch(ctx, q, story, model, view.UrgentSkipPublishChecks, true, &inherited)
		if err != nil {
			return err
		}
		if _, err = s.executions.Supersede(ctx, view.ID, execution.ID); err != nil {
			return executionErr(err)
		}
		return s.discardTaskBranches(ctx, q, view.ID)
	}
	tasks, models, warnings, err := s.planExecutionTasks(ctx, q, plan, model)
	if err != nil {
		return err
	}
	if err := s.checkRunnableAll(ctx, q, contracts.CapabilityImplement, models, requiredCapabilities(tasks)); err != nil {
		return err
	}
	said, err := storyContext(ctx, q, view.StoryID)
	if err != nil {
		return err
	}
	execution, err := s.executions.Replan(ctx, view.ID, plan.PlanMd, tasks, said)
	if err != nil {
		return executionErr(err)
	}
	// The units published stay in the branch of the idea; the one that was
	// in progress is replaced and starts over on a branch of its own.
	if err := s.discardTaskBranches(ctx, q, view.ID); err != nil {
		return err
	}
	if n := len(execution.Replans); n > 0 {
		warnings = append(warnings, execution.Replans[n-1].Warnings...)
	}
	var flow *contracts.FlowRef
	if f := execution.Flow; f != nil && f.FlowID != "" {
		flow = &contracts.FlowRef{FlowID: f.FlowID, Name: f.Name, Version: f.Version}
	}
	return s.startImplementation(ctx, q, story, execution, flow, plan.PlanMd, model, warnings, s.now())
}

// stopAwaitingExecution stops the task of a cancelled idea that waits for a new
// plan.
func (s *Service) stopAwaitingExecution(ctx context.Context, story db.Story) error {
	view, ok, err := s.awaitingExecution(ctx, story)
	if err != nil || !ok {
		return err
	}
	_, err = s.executions.Respond(ctx, view.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionStop, Note: "the idea was cancelled"})
	return executionErr(err)
}

// executionErr maps the errors of the circuit to the errors of planning.
func executionErr(err error) error {
	switch {
	case errors.Is(err, circuit.ErrNotFound):
		return ErrNotFound
	case errors.Is(err, circuit.ErrInvalid):
		return invalidf("%v", err)
	case errors.Is(err, circuit.ErrConflict):
		return conflictf("%v", err)
	}
	return err
}
