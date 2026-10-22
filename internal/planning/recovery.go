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
	ResumeFailure(context.Context, string, string) (contracts.ExecutionView, error)
}

// Called with the idea row locked, serializing recovery against relaunch,
// cancellation and duplicate HTTP requests. The old run/report stays immutable.
func (s *Service) resumeImplementation(ctx context.Context, q *db.Queries, story db.Story, failedItem string) (contracts.ExecutionView, error) {
	if story.ExecutionID == "" {
		return contracts.ExecutionView{}, conflictf("idea has no implementation task")
	}
	view, err := s.executions.Get(ctx, story.ExecutionID)
	if err != nil {
		return view, err
	}
	marker := "recovery:" + failedItem
	recoveryItem := ""
	for _, ex := range view.Attempts {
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
	if story.Status != contracts.StoryImplementationFailed {
		return view, conflictf("only the current failed implementation can resume")
	}
	resumer, ok := s.executions.(failureResumer)
	if !ok {
		return view, conflictf("task recovery is unavailable")
	}
	// The run uses the original spec, not a newly edited plan or flow.
	old, err := q.GetRunByExecution(ctx, view.ID)
	if err != nil {
		return view, err
	}
	blob, err := q.GetSkillBlob(ctx, old.PromptSha256)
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
	run, err := s.insertImplementationRun(ctx, q, story, view, nil, blob.Content, originalInput.Warnings, s.now())
	if err != nil {
		return view, err
	}
	// The action itself retains the original pinned model, flow and prompt.
	p := storyParams(story)
	if err = transitionImplementation(&p, contracts.StoryImplementing, "", s.now()); err != nil {
		return view, err
	}
	p.LastRunID = run.ID
	return view, q.UpdateStory(ctx, p)
}

// Route late/replayed transcript lines to the run that owned that step,
// rather than whichever recovery happens to be current now.
func (s *Service) runForExecutionItem(ctx context.Context, q *db.Queries, executionID, itemID string) (db.Run, error) {
	view, err := s.executions.Get(ctx, executionID)
	if err != nil {
		return db.Run{}, err
	}
	index := -1
	for i, ex := range view.Attempts {
		if ex.WorkItemID == itemID {
			index = i
			break
		}
	}
	for i := index; i >= 0; i-- {
		run, e := q.GetRunByWorkItem(ctx, view.Attempts[i].WorkItemID)
		if e == nil {
			return run, nil
		}
		if !store.IsNoRows(e) {
			return db.Run{}, e
		}
	}
	return q.GetRunByExecution(ctx, executionID) // legacy task without a run at its first step
}
