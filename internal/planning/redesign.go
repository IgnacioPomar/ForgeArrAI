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
func (s *Service) AcceptRedesign(ctx context.Context, taskID string, resp contracts.TaskHumanResponse) (contracts.TaskView, error) {
	if s.tasks == nil {
		return contracts.TaskView{}, conflictf("task execution is not enabled")
	}
	resp.Decision = strings.ToLower(strings.TrimSpace(resp.Decision))
	resp.Note = strings.TrimSpace(resp.Note)
	if resp.Decision != contracts.DecisionContinue && resp.Decision != contracts.DecisionRestart {
		return contracts.TaskView{}, invalidf("a redesign is accepted with %q or %q", contracts.DecisionContinue, contracts.DecisionRestart)
	}
	view, err := s.tasks.Get(ctx, taskID)
	if err != nil {
		return contracts.TaskView{}, taskErr(err)
	}
	if view.Status == contracts.TaskAwaitingPlan {
		view, err = s.tasks.Respond(ctx, taskID, resp)
		return view, taskErr(err)
	}
	if view.Status != contracts.TaskWaitingHuman || view.Pause == nil || view.Pause.Reason != contracts.PauseRedesign {
		return contracts.TaskView{}, conflictf("task %s does not wait for a decision on a redesign (%s)", taskID, view.Status)
	}
	if view.IdeaID == "" {
		return contracts.TaskView{}, conflictf("task %s implements no idea: there is no plan to redesign; reject the redesign or stop the task", taskID)
	}
	err = s.tx(ctx, func(q *db.Queries) error {
		idea, err := lockIdea(ctx, q, view.IdeaID)
		if err != nil {
			return err
		}
		if idea.ExecutionID != taskID || idea.Status != contracts.IdeaPaused {
			return conflictf("the idea %s is not paused on task %s (%s)", idea.ID, taskID, idea.Status)
		}
		now := s.now()
		if err := s.endForRedesign(ctx, q, view, resp.Decision); err != nil {
			return err
		}
		prev, err := latestPlan(ctx, q, idea.ID)
		if err != nil {
			return err
		}
		round := int32(0)
		if prev != nil {
			round = prev.Version
		}
		if err := q.InsertNote(ctx, db.InsertNoteParams{StoryID: idea.ID, Round: round, Text: redesignNote(view, resp), CreatedAt: now}); err != nil {
			return err
		}
		// A redesign is new input: it gets a round even past the limit.
		if round+1 > idea.MaxRounds {
			idea.MaxRounds = round + 1
		}
		var completed []completedUnit
		if resp.Decision == contracts.DecisionContinue {
			completed = completedOf(view)
		}
		if _, err := s.startRound(ctx, q, idea, "", contracts.StartRoundRequest{}, completed); err != nil {
			return err
		}
		// Last, so that a refused decision rolls everything back.
		view, err = s.tasks.Respond(ctx, taskID, resp)
		return taskErr(err)
	})
	if err != nil {
		return contracts.TaskView{}, err
	}
	return view, nil
}

// endForRedesign ends the implementation run of a task whose redesign was
// accepted: the task goes on (continue) or is replaced (restart) with a run
// of its own once the new plan is approved.
func (s *Service) endForRedesign(ctx context.Context, q *db.Queries, view contracts.TaskView, decision string) error {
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
		NumTurns: turns, ModelsUsed: taskModels(view), Output: output, ErrorKind: "redesign",
		Message: fmt.Sprintf("redesign accepted (%s): the task waits for the new plan", decision), EndedAt: &now,
	}); err != nil {
		return err
	}
	return q.EndStepAttemptsOfRun(ctx, db.EndStepAttemptsOfRunParams{RunID: r.ID, EndedAt: &now})
}

// redesignNote is the note of the planner round that follows an accepted
// redesign: the request of the agent and the choice of the person.
func redesignNote(view contracts.TaskView, resp contracts.TaskHumanResponse) string {
	var b strings.Builder
	p := view.Pause
	where := ""
	for i, u := range view.Units {
		if u.ID == p.Unit {
			where = fmt.Sprintf(" at unit %d/%d (%s)", i+1, len(view.Units), u.Title)
		}
	}
	fmt.Fprintf(&b, "The implementing agent requested a redesign%s.\nReason: %s\nProposal: %s\n",
		where, strings.TrimSpace(p.Redesign.Reason), strings.TrimSpace(p.Redesign.Proposal))
	if resp.Decision == contracts.DecisionContinue {
		b.WriteString("The user accepted it and the implementation continues from that unit: keep the units already implemented and replan the rest.")
	} else {
		b.WriteString("The user accepted it and the implementation restarts from the base branch with the new plan.")
		if view.Lifecycle == contracts.LifecycleIdeaBranchV1 {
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
func completedOf(view contracts.TaskView) []completedUnit {
	var out []completedUnit
	for _, u := range view.Units {
		if u.Status != contracts.UnitDone {
			break
		}
		commit := u.Commit
		if view.Lifecycle == contracts.LifecycleIdeaBranchV1 {
			commit = u.SquashCommit
		}
		out = append(out, completedUnit{ID: u.ID, Title: u.Title, Commit: commit})
	}
	return out
}

// discardUnitBranches records as discarded the branches of the units of a
// task that were not published when its redesign was accepted: their work is
// replaced. The branches stay in the repository, with what they hold, until
// the idea is archived.
func (s *Service) discardUnitBranches(ctx context.Context, q *db.Queries, taskID string) error {
	rows, err := q.ListExecutionUnitBranches(ctx, taskID)
	if err != nil {
		return err
	}
	now := s.now()
	for _, b := range rows {
		if b.Status != contracts.UnitBranchActive {
			continue
		}
		if err := q.SetUnitBranchStatus(ctx, db.SetUnitBranchStatusParams{ID: b.ID, Status: contracts.UnitBranchDiscarded, UpdatedAt: now}); err != nil {
			return err
		}
	}
	return nil
}

// redesignUnits are the completed units of the task of the idea when it
// waits for a plan to continue with, for every planner round until then.
func (s *Service) redesignUnits(ctx context.Context, idea db.Story) ([]completedUnit, error) {
	view, ok, err := s.awaitingTask(ctx, idea)
	if err != nil || !ok || view.RedesignMode != contracts.DecisionContinue {
		return nil, err
	}
	return completedOf(view), nil
}

// awaitingTask returns the task of the idea when it waits for a new plan.
func (s *Service) awaitingTask(ctx context.Context, idea db.Story) (contracts.TaskView, bool, error) {
	if s.tasks == nil || idea.ExecutionID == "" {
		return contracts.TaskView{}, false, nil
	}
	view, err := s.tasks.Get(ctx, idea.ExecutionID)
	if errors.Is(err, circuit.ErrNotFound) {
		return contracts.TaskView{}, false, nil
	}
	if err != nil {
		return contracts.TaskView{}, false, err
	}
	return view, view.Status == contracts.TaskAwaitingPlan, nil
}

// applyRedesign applies the choice of the person once the new plan of the
// idea (already APPROVED) is approved: continue goes on with the same task,
// restart supersedes it with a new task. Nothing happens for an idea whose
// task does not wait for a plan.
func (s *Service) applyRedesign(ctx context.Context, q *db.Queries, idea db.Story, plan db.GetPlanVersionRow) error {
	view, ok, err := s.awaitingTask(ctx, idea)
	if err != nil || !ok {
		return err
	}
	model := orDefault(idea.ExecutionModel, idea.Model)
	if view.RedesignMode == contracts.DecisionRestart {
		// The new task opens the next generation of the branch of the idea
		// from the target; the earlier generation is superseded and keeps
		// its branch, with the squashes it published.
		task, err := s.launch(ctx, q, idea, model, view.UrgentSkipPublishChecks, true)
		if err != nil {
			return err
		}
		if _, err = s.tasks.Supersede(ctx, view.ID, task.ID); err != nil {
			return taskErr(err)
		}
		return s.discardUnitBranches(ctx, q, view.ID)
	}
	units, models, warnings, err := s.planTaskUnits(ctx, q, plan, model)
	if err != nil {
		return err
	}
	if err := s.checkRunnableAll(ctx, q, contracts.CapabilityImplement, models, requiredCapabilities(units)); err != nil {
		return err
	}
	task, err := s.tasks.Replan(ctx, view.ID, plan.PlanMd, units)
	if err != nil {
		return taskErr(err)
	}
	// The units published stay in the branch of the idea; the one that was
	// in progress is replaced and starts over on a branch of its own.
	if err := s.discardUnitBranches(ctx, q, view.ID); err != nil {
		return err
	}
	if n := len(task.Replans); n > 0 {
		warnings = append(warnings, task.Replans[n-1].Warnings...)
	}
	var flow *contracts.FlowRef
	if f := task.Flow; f != nil && f.FlowID != "" {
		flow = &contracts.FlowRef{FlowID: f.FlowID, Name: f.Name, Version: f.Version}
	}
	return s.startImplementation(ctx, q, idea, task, flow, plan.PlanMd, model, warnings, s.now())
}

// stopAwaitingTask stops the task of a cancelled idea that waits for a new
// plan.
func (s *Service) stopAwaitingTask(ctx context.Context, idea db.Story) error {
	view, ok, err := s.awaitingTask(ctx, idea)
	if err != nil || !ok {
		return err
	}
	_, err = s.tasks.Respond(ctx, view.ID, contracts.TaskHumanResponse{Decision: contracts.DecisionStop, Note: "the idea was cancelled"})
	return taskErr(err)
}

// taskErr maps the errors of the circuit to the errors of planning.
func taskErr(err error) error {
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
