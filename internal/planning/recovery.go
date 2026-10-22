package planning

import (
	"context"
	"encoding/json"
	"errors"

	"dor/internal/circuit"
	"dor/internal/store"

	"dor/internal/store/db"
	"dor/pkg/contracts"
)

type failureResumer interface {
	ResumeFailure(context.Context, string, string) (contracts.TaskView, error)
}

// Called with the idea row locked, serializing recovery against relaunch,
// cancellation and duplicate HTTP requests. The old run/report stays immutable.
func (s *Service) resumeImplementation(ctx context.Context, q *db.Queries, idea db.Story, failedItem string) (contracts.TaskView, error) {
	if idea.ExecutionID == "" {
		return contracts.TaskView{}, conflictf("idea has no implementation task")
	}
	view, err := s.tasks.Get(ctx, idea.ExecutionID)
	if err != nil {
		return view, err
	}
	marker := "recovery:" + failedItem
	recoveryItem := ""
	for _, ex := range view.Executions {
		if ex.FeedbackFrom == marker {
			recoveryItem = ex.WorkItemID
		}
	}
	if recoveryItem != "" {
		_, e := q.GetRunByWorkItem(ctx, recoveryItem)
		if e == nil {
			return view, nil
		}
	}
	if idea.Status != contracts.IdeaImplementationFailed {
		return view, conflictf("only the current failed implementation can resume")
	}
	resumer, ok := s.tasks.(failureResumer)
	if !ok {
		return view, conflictf("task recovery is unavailable")
	}
	// The run uses the original spec, not a newly edited plan or flow.
	old, err := q.GetRunByExecution(ctx, view.ID)
	if err != nil {
		return view, err
	}
	blob, err := q.GetPromptBlob(ctx, old.PromptSha256)
	if err != nil {
		return view, err
	}
	view, err = resumer.ResumeFailure(ctx, view.ID, failedItem)
	if errors.Is(err, circuit.ErrConflict) {
		return view, conflictf("%s", err)
	}
	if err != nil {
		return view, err
	}
	var originalInput struct {
		Warnings []string `json:"warnings"`
	}
	_ = json.Unmarshal(old.Input, &originalInput)
	run, err := s.insertImplementationRun(ctx, q, idea, view, nil, blob.Content, originalInput.Warnings, s.now())
	if err != nil {
		return view, err
	}
	// The action itself retains the original pinned model, flow and prompt.
	p := ideaParams(idea)
	if err = transitionImplementation(&p, contracts.IdeaImplementing, "", s.now()); err != nil {
		return view, err
	}
	p.LastRunID = run.ID
	return view, q.UpdateStory(ctx, p)
}

// Route late/replayed transcript lines to the run that owned that step,
// rather than whichever recovery happens to be current now.
func (s *Service) runForTaskItem(ctx context.Context, q *db.Queries, taskID, itemID string) (db.Run, error) {
	view, err := s.tasks.Get(ctx, taskID)
	if err != nil {
		return db.Run{}, err
	}
	index := -1
	for i, ex := range view.Executions {
		if ex.WorkItemID == itemID {
			index = i
			break
		}
	}
	for i := index; i >= 0; i-- {
		run, e := q.GetRunByWorkItem(ctx, view.Executions[i].WorkItemID)
		if e == nil {
			return run, nil
		}
		if !store.IsNoRows(e) {
			return db.Run{}, e
		}
	}
	return q.GetRunByExecution(ctx, taskID) // legacy task without a run at its first step
}
