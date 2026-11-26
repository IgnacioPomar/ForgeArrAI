package planning

import (
	"context"

	"dor/internal/store"
	"dor/internal/store/db"
	"dor/pkg/contracts"
)

func attemptID(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

func stepAttemptView(a db.StepAttempt) contracts.StepAttemptView {
	return contracts.StepAttemptView{
		ID: a.ID, RunID: a.RunID, ExecutionID: a.ExecutionID, TaskID: a.TaskID, StepID: a.StepID, OperationID: a.OperationID,
		WorkItemID: a.WorkItemID, LeaseAttempt: int(a.LeaseAttempt), Number: int(a.Number), StartedAt: a.StartedAt, EndedAt: a.EndedAt,
	}
}

// RegisterStepAttempt gives the attempt of a work item (a lease) of a task
// its own identity. It is idempotent: the same lease always yields the same
// attempt. The unit, step and operation come from the execution the task
// recorded for the work item, never from the text of its id. A work item that
// is not a step of a task has no attempt (the second result is false).
func (s *Service) RegisterStepAttempt(ctx context.Context, workItemID string, leaseAttempt int) (contracts.StepAttemptView, bool, error) {
	var out *db.StepAttempt
	err := s.tx(ctx, func(q *db.Queries) error {
		var err error
		out, err = s.registerStepAttempt(ctx, q, workItemID, leaseAttempt)
		return err
	})
	if err != nil || out == nil {
		return contracts.StepAttemptView{}, false, err
	}
	return stepAttemptView(*out), true, nil
}

func (s *Service) registerStepAttempt(ctx context.Context, q *db.Queries, workItemID string, leaseAttempt int) (*db.StepAttempt, error) {
	if leaseAttempt <= 0 {
		return nil, nil
	}
	existing, err := q.GetStepAttemptByLease(ctx, db.GetStepAttemptByLeaseParams{WorkItemID: workItemID, LeaseAttempt: int32(leaseAttempt)})
	if err == nil {
		return &existing, nil
	}
	if !store.IsNoRows(err) {
		return nil, err
	}
	executionID := s.executionOf(workItemID)
	if executionID == "" {
		return nil, nil
	}
	view, err := s.executions.Get(ctx, executionID)
	if err != nil {
		return nil, err
	}
	var ex *contracts.AttemptView
	for i := range view.Attempts {
		if view.Attempts[i].WorkItemID == workItemID {
			ex = &view.Attempts[i]
			break
		}
	}
	if ex == nil {
		s.log.Warn("step attempt not registered: the task has no such execution", "task_id", executionID, "work_item_id", workItemID)
		return nil, nil
	}
	run, err := s.runForExecutionItem(ctx, q, executionID, workItemID)
	if err != nil {
		return nil, err
	}
	// The ordinal is computed per step; concurrent registrations of the same
	// task are serialised so two attempts never share one.
	if err := q.LockExecutionAttempts(ctx, executionID); err != nil {
		return nil, err
	}
	created, err := q.InsertStepAttempt(ctx, db.InsertStepAttemptParams{
		RunID: run.ID, ExecutionID: executionID, TaskID: ex.Task, StepID: ex.StepID, OperationID: ex.Operation,
		WorkItemID: workItemID, LeaseAttempt: int32(leaseAttempt), StartedAt: s.now(),
	})
	if store.IsNoRows(err) { // registered meanwhile by another request
		created, err = q.GetStepAttemptByLease(ctx, db.GetStepAttemptByLeaseParams{WorkItemID: workItemID, LeaseAttempt: int32(leaseAttempt)})
	} else if err == nil {
		// A lease that expired without a failure or result never closed its
		// attempt: the new lease ends it.
		err = q.EndSupersededStepAttempts(ctx, db.EndSupersededStepAttemptsParams{WorkItemID: workItemID, LeaseAttempt: int32(leaseAttempt), EndedAt: &created.StartedAt})
	}
	if err != nil {
		return nil, err
	}
	return &created, nil
}

// endStepAttempts closes the attempts of a work item of a task when its
// result or failure is recorded. A step whose lease was never registered
// (the claim hook failed) gets its attempt now, so no step is left without
// one. Failing here must not undo the result: the record is supplementary.
func (s *Service) endStepAttempts(ctx context.Context, workItemID string) {
	err := s.tx(ctx, func(q *db.Queries) error {
		known, err := q.ListStepAttemptsOfItem(ctx, workItemID)
		if err != nil {
			return err
		}
		if len(known) == 0 && s.queue != nil {
			item, err := s.queue.Get(ctx, workItemID)
			if err == nil {
				if _, err := s.registerStepAttempt(ctx, q, workItemID, item.AttemptCount); err != nil {
					return err
				}
			}
		}
		return q.EndStepAttempts(ctx, db.EndStepAttemptsParams{WorkItemID: workItemID, EndedAt: ptrTime(s.now())})
	})
	if err != nil {
		s.log.Warn("step attempt not closed", "work_item_id", workItemID, "error", err)
	}
}

// StepAttemptTranscript returns the transcript lines of one attempt of a
// step of a task after the cursor. Only the lines of that attempt are
// returned, whatever other attempts the work item or the step has.
func (s *Service) StepAttemptTranscript(ctx context.Context, executionID string, attemptID int64, after int64, limit int) (contracts.RunEventsPage, error) {
	q := s.q()
	a, err := q.GetStepAttempt(ctx, attemptID)
	if store.IsNoRows(err) || (err == nil && a.ExecutionID != executionID) {
		return contracts.RunEventsPage{}, ErrNotFound
	}
	if err != nil {
		return contracts.RunEventsPage{}, err
	}
	if limit <= 0 || limit > 2000 {
		limit = 500
	}
	rows, err := q.ListStepAttemptEvents(ctx, db.ListStepAttemptEventsParams{StepAttemptID: &attemptID, After: after, MaxRows: int32(limit)})
	if err != nil {
		return contracts.RunEventsPage{}, err
	}
	page := contracts.RunEventsPage{Events: make([]contracts.RunEventView, 0, len(rows)), Next: after}
	for _, e := range rows {
		page.Events = append(page.Events, contracts.RunEventView{ID: e.ID, Attempt: int(e.Attempt), Seq: int(e.Seq), Time: e.Ts, Stream: e.Stream, Line: e.Line, WorkItemID: e.WorkItemID, StepAttemptID: attemptID})
		page.Next = e.ID
	}
	// The attempt is over when it was closed, or when the run that owns it
	// ended without closing it.
	over := a.EndedAt != nil
	if !over {
		r, err := q.GetRun(ctx, a.RunID)
		if err != nil {
			return contracts.RunEventsPage{}, err
		}
		over = !isActive(r.Status)
	}
	page.Done = len(rows) < limit && over
	return page, nil
}
