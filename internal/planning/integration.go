package planning

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"dor/internal/circuit"
	"dor/internal/store"
	"dor/internal/store/db"
	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

// maxIdempotencyKey bounds the Idempotency-Key of an integration request.
const maxIdempotencyKey = 200

// integrationTransitions are the idea status changes driven by the
// integration of an idea ready to integrate: it is integrating while one of
// its integration operations is in flight; it goes back to ready to
// integrate when the operation ends without integrating it, and it is
// integrated when its candidate reached the target or the target already
// held it.
var integrationTransitions = map[string][]string{
	contracts.StoryReadyToIntegrate: {contracts.StoryIntegrating},
	contracts.StoryIntegrating:      {contracts.StoryReadyToIntegrate, contracts.StoryIntegrated},
}

// transitionIntegration moves p to status to; an integrated idea is
// archived.
func transitionIntegration(p *db.UpdateStoryParams, to, reason string, now time.Time) error {
	if !slices.Contains(integrationTransitions[p.Status], to) {
		return conflictf("invalid status transition %s → %s", p.Status, to)
	}
	p.Status, p.StatusReason, p.UpdatedAt, p.ArchivedAt = to, reason, now, nil
	if to == contracts.StoryIntegrated {
		p.ArchivedAt = &now
	}
	return nil
}

// integrationInFlight reports whether an integration operation in status
// has not ended: at most one of an idea is.
func integrationInFlight(status string) bool {
	switch status {
	case contracts.IntegrationOpPreparing, contracts.IntegrationOpResolving, contracts.IntegrationOpReady, contracts.IntegrationOpPublishing:
		return true
	}
	return false
}

// PrepareIntegration starts the integration of an idea ready to integrate
// into its target branch, with the merge --no-ff strategy: an integration
// operation fixes the tip of the branch of the idea and its target, and the
// runner that holds the branches prepares the candidate
// forge/integrations/<op> (see circuit.PrepareIntegration); the target
// does not move. The idea is integrating while the operation is in flight.
// A repeated request with the same idempotency key returns the same
// operation; another one while an operation is in flight is a conflict.
func (s *Service) PrepareIntegration(ctx context.Context, storyID, idempotencyKey string) (contracts.IntegrationOperation, error) {
	if s.executions == nil {
		return contracts.IntegrationOperation{}, conflictf("task execution is not enabled")
	}
	if len(idempotencyKey) > maxIdempotencyKey {
		return contracts.IntegrationOperation{}, invalidf("the idempotency key is longer than %d characters", maxIdempotencyKey)
	}
	var op db.IntegrationOperation
	err := s.tx(ctx, func(q *db.Queries) error {
		story, err := lockStory(ctx, q, storyID)
		if err != nil {
			return err
		}
		if idempotencyKey != "" {
			prev, err := q.GetIntegrationOperationByKey(ctx, db.GetIntegrationOperationByKeyParams{StoryID: storyID, IdempotencyKey: idempotencyKey})
			switch {
			case err == nil:
				op = prev
				return nil
			case !store.IsNoRows(err):
				return err
			}
		}
		switch story.Status {
		case contracts.StoryReadyToIntegrate:
		case contracts.StoryIntegrating:
			return conflictf("an integration of the idea is in flight")
		case contracts.StoryIntegrated:
			return conflictf("the idea is already integrated")
		default:
			return conflictf("only an idea ready to integrate can be integrated (it is %s)", story.Status)
		}
		branch, err := q.GetCurrentStoryBranch(ctx, storyID)
		if store.IsNoRows(err) {
			return conflictf("the idea has no branch to integrate")
		}
		if err != nil {
			return err
		}
		if branch.Status != contracts.StoryBranchReady || branch.ExecutionID == "" || branch.TipSha == "" {
			return conflictf("the branch %s of the idea is not ready to integrate (%s)", branch.Name, branch.Status)
		}
		if prev, err := q.GetInFlightIntegrationOperation(ctx, storyID); err == nil {
			return conflictf("the integration %s of the idea is %s", prev.ID, prev.Status)
		} else if !store.IsNoRows(err) {
			return err
		}
		now := s.now()
		id := newID("IO")
		if err := q.InsertIntegrationOperation(ctx, db.InsertIntegrationOperationParams{
			ID: id, StoryID: storyID, StoryBranchID: branch.ID, Strategy: contracts.IntegrationStrategyMergeNoFF, Target: branch.Target,
			StoryTip: branch.TipSha, Status: contracts.IntegrationOpPreparing, IdempotencyKey: idempotencyKey, CreatedAt: now,
		}); err != nil {
			return err
		}
		p := storyParams(story)
		if err := transitionIntegration(&p, contracts.StoryIntegrating, "", now); err != nil {
			return err
		}
		if err := q.UpdateStory(ctx, p); err != nil {
			return err
		}
		_, err = s.executions.PrepareIntegration(ctx, branch.ExecutionID, circuit.IntegrationRequest{OperationID: id, Target: branch.Target, StoryTip: branch.TipSha})
		if err != nil {
			return integrationExecutionError(err, branch.ExecutionID)
		}
		op, err = q.GetIntegrationOperation(ctx, id)
		return err
	})
	if err != nil {
		return contracts.IntegrationOperation{}, err
	}
	return integrationOperationView(op), nil
}

// RecordIntegration records where an integration operation stands
// (circuit.Integrations): status, checkpoint, tips, candidate and the tip
// the target reached, raising its revision when something changed. An
// operation that ended otherwise, or that is not the one of the idea and
// branch the circuit names, is refused; a record behind the end it reached
// (the target at the candidate, once it is recorded integrated) is harmless.
// When the operation integrates the idea, or finds it already in the
// target, the idea is integrated and archived; when it ends otherwise, the
// idea is ready to integrate again. Recording the same state again is
// harmless.
func (s *Service) RecordIntegration(ctx context.Context, r circuit.IntegrationRecord) error {
	in := r.Integration
	return s.tx(ctx, func(q *db.Queries) error {
		now := s.now()
		op, err := q.GetIntegrationOperationForUpdate(ctx, in.OperationID)
		if store.IsNoRows(err) {
			return fmt.Errorf("the integration operation %s is not recorded", in.OperationID)
		}
		if err != nil {
			return err
		}
		if op.StoryID != r.StoryID || op.StoryBranchID != r.StoryBranchID {
			return fmt.Errorf("the integration operation %s is of the branch %s of the idea %s, not of %s of %s", op.ID, op.StoryBranchID, op.StoryID, r.StoryBranchID, r.StoryID)
		}
		if !integrationInFlight(op.Status) && op.Status != in.Status {
			if op.Status == contracts.IntegrationOpIntegrated && in.Status == contracts.IntegrationOpPublishing && in.Checkpoint == contracts.CheckpointRefAdvanced {
				return nil // the task lost the end the platform recorded: it completes it again
			}
			return fmt.Errorf("the integration operation %s already ended %s", op.ID, op.Status)
		}
		ref := ""
		if in.Candidate != "" || in.Status == contracts.IntegrationOpResolving {
			ref = in.CandidateRef // it exists in the repository
		}
		completed := op.CompletedAt
		if !integrationInFlight(in.Status) && completed == nil {
			completed = &now
		}
		p := db.UpdateIntegrationOperationParams{ID: op.ID, ExpectedRevision: op.Revision, StoryTip: in.StoryTip, TargetTip: in.TargetTip,
			CandidateRef: ref, CandidateSha: in.Candidate, ResultSha: orDefault(in.Result, op.ResultSha), Status: in.Status, Checkpoint: in.Checkpoint,
			Reason: integrationReason(in), MergeReportID: orDefault(in.MergeReportID, op.MergeReportID), UpdatedAt: now, CompletedAt: completed}
		if p.StoryTip == op.StoryTip && p.TargetTip == op.TargetTip && p.CandidateRef == op.CandidateRef && p.CandidateSha == op.CandidateSha &&
			p.ResultSha == op.ResultSha && p.Status == op.Status && p.Checkpoint == op.Checkpoint && p.Reason == op.Reason && p.MergeReportID == op.MergeReportID {
			return nil
		}
		rows, err := q.UpdateIntegrationOperation(ctx, p)
		if err != nil {
			return err
		}
		if rows == 0 {
			return fmt.Errorf("the integration operation %s changed meanwhile", op.ID)
		}
		if integrationInFlight(in.Status) {
			return nil
		}
		return s.integrationEnded(ctx, q, op, in.Status, p.ResultSha, in.Reason, now)
	})
}

// integrationEnded moves an integrating idea once none of its operations is
// in flight, after op ended in status: integrated, and archived, when the
// candidate reached the target (at result) or the target already held the
// idea, with its branch recorded as integrated and its cleanup pending;
// ready to integrate again otherwise.
func (s *Service) integrationEnded(ctx context.Context, q *db.Queries, op db.IntegrationOperation, status, result, why string, now time.Time) error {
	story, err := lockStory(ctx, q, op.StoryID)
	if err != nil {
		return err
	}
	if story.Status != contracts.StoryIntegrating {
		return nil
	}
	if _, err := q.GetInFlightIntegrationOperation(ctx, op.StoryID); err == nil {
		return nil
	} else if !store.IsNoRows(err) {
		return err
	}
	p := storyParams(story)
	switch status {
	case contracts.IntegrationOpIntegrated, contracts.IntegrationOpNoChanges:
		reason := fmt.Sprintf("integrated into %s at %s by the integration %s", op.Target, result, op.ID)
		if status == contracts.IntegrationOpNoChanges {
			reason = fmt.Sprintf("%s already holds the idea, as the integration %s found: %s", op.Target, op.ID, tail(why, 300))
		}
		if err := transitionIntegration(&p, contracts.StoryIntegrated, reason, now); err != nil {
			return err
		}
		if err := q.SetStoryBranchStatus(ctx, db.SetStoryBranchStatusParams{ID: op.StoryBranchID, Status: contracts.StoryBranchIntegrated, UpdatedAt: now}); err != nil {
			return err
		}
		// Integrated and archived: its local copy is no longer needed.
		if err := requestCleanup(ctx, q, op.StoryID, now); err != nil {
			return err
		}
	default:
		if err := transitionIntegration(&p, contracts.StoryReadyToIntegrate, fmt.Sprintf("integration %s ended %s: %s", op.ID, status, tail(why, 300)), now); err != nil {
			return err
		}
	}
	return q.UpdateStory(ctx, p)
}

// PublishIntegration publishes the checked candidate of the integration
// operation id of an idea into its target branch (see
// circuit.PublishIntegration): req names the candidate and the revision of
// the operation the caller saw, so that nothing it did not see is
// published. The target advances to exactly that candidate with
// compare-and-swap, and nothing is pushed; once the target holds it the
// idea is integrated and archived. A repeated request with the same
// idempotency key returns the operation as it stands; one whose candidate,
// revision or status no longer holds is a conflict. When the task cannot
// start it, the candidate is ready again.
func (s *Service) PublishIntegration(ctx context.Context, storyID, id string, req contracts.PublishIntegrationRequest, idempotencyKey string) (contracts.IntegrationOperation, error) {
	switch {
	case s.executions == nil:
		return contracts.IntegrationOperation{}, conflictf("task execution is not enabled")
	case len(idempotencyKey) > maxIdempotencyKey:
		return contracts.IntegrationOperation{}, invalidf("the idempotency key is longer than %d characters", maxIdempotencyKey)
	case strings.TrimSpace(req.CandidateSHA) == "":
		return contracts.IntegrationOperation{}, invalidf("candidate_sha is required")
	case req.ExpectedRevision <= 0:
		return contracts.IntegrationOperation{}, invalidf("expected_revision is required")
	}
	var (
		executionID string
		replay      bool
	)
	err := s.tx(ctx, func(q *db.Queries) error {
		op, err := q.GetIntegrationOperationForUpdate(ctx, id)
		if store.IsNoRows(err) || (err == nil && op.StoryID != storyID) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if idempotencyKey != "" && op.PublishKey == idempotencyKey {
			if op.CandidateSha != req.CandidateSHA {
				return conflictf("the idempotency key published the candidate %s, not %s", op.CandidateSha, req.CandidateSHA)
			}
			replay = true
			return nil
		}
		switch {
		case op.Status != contracts.IntegrationOpReady:
			return conflictf("the integration %s is %s: only a checked candidate is published", op.ID, op.Status)
		case op.CandidateSha != req.CandidateSHA:
			return conflictf("the candidate of the integration %s is %s, not %s", op.ID, op.CandidateSha, req.CandidateSHA)
		case int(op.Revision) != req.ExpectedRevision:
			return conflictf("the integration %s changed: it is at revision %d, not %d", op.ID, op.Revision, req.ExpectedRevision)
		}
		branch, err := q.GetStoryBranch(ctx, op.StoryBranchID)
		if err != nil {
			return err
		}
		executionID = branch.ExecutionID
		rows, err := q.StartIntegrationPublish(ctx, db.StartIntegrationPublishParams{ID: op.ID, PublishKey: idempotencyKey, UpdatedAt: s.now(),
			ExpectedRevision: op.Revision, CandidateSha: op.CandidateSha})
		if err != nil {
			return err
		}
		if rows == 0 {
			return conflictf("the integration %s changed meanwhile", op.ID)
		}
		return nil
	})
	if err != nil {
		return contracts.IntegrationOperation{}, err
	}
	if !replay {
		// Outside the transaction: the circuit records the steps of the
		// operation itself.
		_, err := s.executions.PublishIntegration(ctx, executionID, circuit.IntegrationPublishRequest{OperationID: id, Candidate: req.CandidateSHA})
		if err != nil {
			s.abortPublish(ctx, id, idempotencyKey, fmt.Sprintf("the publication could not start: %v", err))
			return contracts.IntegrationOperation{}, integrationExecutionError(err, executionID)
		}
	}
	return s.IntegrationOperation(ctx, storyID, id)
}

// abortPublish leaves the candidate ready again, with its key free, when its
// publication could not start.
func (s *Service) abortPublish(ctx context.Context, id, key, reason string) {
	if _, err := s.q().AbortIntegrationPublish(ctx, db.AbortIntegrationPublishParams{ID: id, PublishKey: key, Reason: reason, UpdatedAt: s.now()}); err != nil {
		s.log.Warn("the publication of an integration that did not start is still recorded as publishing", "operation", id, "error", err)
	}
}

// CancelIntegration cancels the integration operation id of an idea while
// it prepares, waits for its conflicts to be resolved or waits to be
// published (see circuit.CancelIntegration): the operation is cancelled, the
// idea is ready to integrate again, and the runner removes the candidate
// branch and its worktrees, keeping the branch of the idea and whatever is
// not the operation's. Cancelling it again returns it as it is; an
// operation that publishes or ended otherwise is a conflict. An operation
// its task does not hold (one the platform lost) is cancelled here, as
// nothing runs for it.
func (s *Service) CancelIntegration(ctx context.Context, storyID, id string) (contracts.IntegrationOperation, error) {
	if s.executions == nil {
		return contracts.IntegrationOperation{}, conflictf("task execution is not enabled")
	}
	op, err := s.q().GetIntegrationOperation(ctx, id)
	if store.IsNoRows(err) || (err == nil && op.StoryID != storyID) {
		return contracts.IntegrationOperation{}, ErrNotFound
	}
	if err != nil {
		return contracts.IntegrationOperation{}, err
	}
	switch op.Status {
	case contracts.IntegrationOpCancelled:
		return integrationOperationView(op), nil
	case contracts.IntegrationOpPreparing, contracts.IntegrationOpResolving, contracts.IntegrationOpReady:
	case contracts.IntegrationOpPublishing:
		return contracts.IntegrationOperation{}, conflictf("the candidate of the integration %s is being published: it cannot be cancelled", op.ID)
	default:
		return contracts.IntegrationOperation{}, conflictf("the integration %s already ended %s", op.ID, op.Status)
	}
	branch, err := s.q().GetStoryBranch(ctx, op.StoryBranchID)
	if err != nil {
		return contracts.IntegrationOperation{}, err
	}
	if s.executionHolds(ctx, branch.ExecutionID, op.ID) {
		if _, err := s.executions.CancelIntegration(ctx, branch.ExecutionID, op.ID); err != nil {
			return contracts.IntegrationOperation{}, integrationExecutionError(err, branch.ExecutionID)
		}
	} else if err := s.endLostIntegration(ctx, op.ID, contracts.IntegrationOpCancelled, "cancelled by a person; its task did not hold it"); err != nil {
		return contracts.IntegrationOperation{}, err
	}
	return s.IntegrationOperation(ctx, storyID, id)
}

// RespondIntegration applies the decision of a person to the resolution of
// the conflicts of the integration operation id of an idea, paused for one
// (see circuit.RespondIntegration): retry runs the conflict resolver again
// with a new budget and the decision as its guide; approve accepts a
// resolution the flow cannot review; accept_attempt takes the resolution of
// an attempt as the candidate; adopt_manual takes the merge the person
// resolved and pushed (commit and branch). To give up, the operation is
// cancelled. An operation that is not resolving, or whose resolution does
// not wait for a person, is a conflict.
func (s *Service) RespondIntegration(ctx context.Context, storyID, id string, resp contracts.IntegrationResponse) (contracts.IntegrationOperation, error) {
	if s.executions == nil {
		return contracts.IntegrationOperation{}, conflictf("task execution is not enabled")
	}
	op, err := s.q().GetIntegrationOperation(ctx, id)
	if store.IsNoRows(err) || (err == nil && op.StoryID != storyID) {
		return contracts.IntegrationOperation{}, ErrNotFound
	}
	if err != nil {
		return contracts.IntegrationOperation{}, err
	}
	if op.Status != contracts.IntegrationOpResolving {
		return contracts.IntegrationOperation{}, conflictf("the integration %s is %s: only a resolution of its conflicts waits for a person", op.ID, op.Status)
	}
	branch, err := s.q().GetStoryBranch(ctx, op.StoryBranchID)
	if err != nil {
		return contracts.IntegrationOperation{}, err
	}
	if _, err := s.executions.RespondIntegration(ctx, branch.ExecutionID, op.ID, resp); err != nil {
		return contracts.IntegrationOperation{}, integrationExecutionError(err, branch.ExecutionID)
	}
	return s.IntegrationOperation(ctx, storyID, id)
}

// executionHolds reports whether the task executionID holds the integration operation
// op (it is its current one).
func (s *Service) executionHolds(ctx context.Context, executionID, op string) bool {
	view, err := s.executions.Get(ctx, executionID)
	return err == nil && view.StoryIntegration != nil && view.StoryIntegration.OperationID == op
}

// endLostIntegration ends in status, with reason, an operation in flight
// that its task does not hold: nothing runs for it, so it is ended here, and
// the idea moves as when its task ends it.
func (s *Service) endLostIntegration(ctx context.Context, id, status, reason string) error {
	return s.tx(ctx, func(q *db.Queries) error {
		op, err := q.GetIntegrationOperationForUpdate(ctx, id)
		if err != nil {
			return err
		}
		if !integrationInFlight(op.Status) {
			return nil
		}
		now := s.now()
		rows, err := q.UpdateIntegrationOperation(ctx, db.UpdateIntegrationOperationParams{ID: op.ID, ExpectedRevision: op.Revision, StoryTip: op.StoryTip,
			TargetTip: op.TargetTip, CandidateRef: op.CandidateRef, CandidateSha: op.CandidateSha, ResultSha: op.ResultSha, Status: status,
			Checkpoint: op.Checkpoint, Reason: reason, MergeReportID: op.MergeReportID, UpdatedAt: now, CompletedAt: &now})
		if err != nil {
			return err
		}
		if rows == 0 {
			return fmt.Errorf("the integration operation %s changed meanwhile", op.ID)
		}
		return s.integrationEnded(ctx, q, op, status, op.ResultSha, reason, now)
	})
}

// integrationGrace is how long an operation in flight may disagree with its
// task before the reconciliation lets it go: longer than a request takes
// between recording it and handing it to the task.
const integrationGrace = time.Minute

// reconcileIntegrations keeps the integration operations in step with the
// tasks they live in, after a restart or a step the platform could not
// record: the circuit first applies the results and failures it missed and
// completes the operations whose target already reached the candidate;
// then each operation in flight is compared with its task.
func (s *Service) reconcileIntegrations(ctx context.Context) error {
	if s.executions == nil {
		return nil
	}
	errs := []error{s.executions.ReconcileIntegrations(ctx)}
	ops, err := s.q().ListIntegrationOperationsInFlight(ctx)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	for _, op := range ops {
		errs = append(errs, s.reconcileIntegration(ctx, op))
	}
	return errors.Join(errs...)
}

// reconcileIntegration brings an operation in flight back in step with its
// task: an end its task reached but could not record is recorded; once they
// have disagreed for longer than integrationGrace, a publication its task
// never started leaves the candidate ready again, and an operation its task
// does not hold fails.
func (s *Service) reconcileIntegration(ctx context.Context, op db.IntegrationOperation) error {
	settled := !s.now().Before(op.UpdatedAt.Add(integrationGrace))
	branch, err := s.q().GetStoryBranch(ctx, op.StoryBranchID)
	if err != nil {
		return err
	}
	view, err := s.executions.Get(ctx, branch.ExecutionID)
	if err != nil && !errors.Is(err, circuit.ErrNotFound) {
		return err
	}
	in := view.StoryIntegration
	switch {
	case err != nil || in == nil || in.OperationID != op.ID:
		if !settled {
			return nil
		}
		return s.endLostIntegration(ctx, op.ID, contracts.IntegrationOpFailed,
			fmt.Sprintf("the task %s of the branch of the idea does not hold the operation: the platform lost it", branch.ExecutionID))
	case !integrationInFlight(in.Status):
		return s.RecordIntegration(ctx, circuit.IntegrationRecord{StoryID: op.StoryID, StoryBranchID: op.StoryBranchID, ExecutionID: view.ID, Integration: *in})
	case op.Status == contracts.IntegrationOpPublishing && in.Status == contracts.IntegrationOpReady && settled:
		reason := in.Reason
		if reason == "" {
			reason = "the publication did not start in its task: publish the candidate again"
		}
		_, err := s.q().AbortIntegrationPublish(ctx, db.AbortIntegrationPublishParams{ID: op.ID, PublishKey: op.PublishKey, Reason: reason, UpdatedAt: s.now()})
		return err
	}
	return nil
}

// integrationExecutionError maps an error of the circuit about the integration
// of the idea of the task executionID.
func integrationExecutionError(err error, executionID string) error {
	switch {
	case errors.Is(err, circuit.ErrNotFound):
		return conflictf("the task %s of the branch of the idea is gone", executionID)
	case errors.Is(err, circuit.ErrConflict):
		return conflictf("%v", err)
	case errors.Is(err, circuit.ErrInvalid):
		return invalidf("%v", err)
	}
	return err
}

// integrationReason is the reason recorded for an operation: why it
// stopped, with what git or the check said.
func integrationReason(in contracts.ExecutionStoryIntegration) string {
	reason := strings.TrimSpace(in.Reason)
	if d := strings.TrimSpace(in.Diagnostics); d != "" {
		reason = strings.TrimSpace(reason + "\n\n" + tail(d, 4000))
	}
	return reason
}

// IntegrationOperations lists the integration operations of an idea, newest
// first.
func (s *Service) IntegrationOperations(ctx context.Context, storyID string) ([]contracts.IntegrationOperation, error) {
	rows, err := s.q().ListIntegrationOperations(ctx, storyID)
	if err != nil {
		return nil, err
	}
	out := make([]contracts.IntegrationOperation, 0, len(rows))
	for _, r := range rows {
		out = append(out, integrationOperationView(r))
	}
	return out, nil
}

// IntegrationOperation returns the integration operation id of an idea.
func (s *Service) IntegrationOperation(ctx context.Context, storyID, id string) (contracts.IntegrationOperation, error) {
	op, err := s.q().GetIntegrationOperation(ctx, id)
	if store.IsNoRows(err) || (err == nil && op.StoryID != storyID) {
		return contracts.IntegrationOperation{}, ErrNotFound
	}
	if err != nil {
		return contracts.IntegrationOperation{}, err
	}
	return integrationOperationView(op), nil
}

func integrationOperationView(op db.IntegrationOperation) contracts.IntegrationOperation {
	v := contracts.IntegrationOperation{
		ID: op.ID, StoryID: op.StoryID, StoryBranchID: op.StoryBranchID, Strategy: op.Strategy, Target: op.Target, StoryTip: op.StoryTip,
		TargetTip: op.TargetTip, CandidateRef: op.CandidateRef, CandidateSHA: op.CandidateSha, ResultSHA: op.ResultSha, Status: op.Status,
		Checkpoint: op.Checkpoint, Revision: int(op.Revision), IdempotencyKey: op.IdempotencyKey, Reason: op.Reason,
		PublishKey: op.PublishKey, MergeReportID: op.MergeReportID, CreatedAt: op.CreatedAt, UpdatedAt: op.UpdatedAt, CompletedAt: op.CompletedAt,
	}
	if v.Override = nil; op.OverrideAt != nil {
		v.Override = &contracts.IntegrationOverride{By: op.OverrideBy, At: *op.OverrideAt, Reason: op.OverrideReason}
	}
	return v
}

// UpdateExecution switches the urgent skip of the publish_unit checks of a task
// on or off for the units it publishes from then on. The switch is recorded
// with who and why; it never affects the checks of the unit cycle,
// finalize_idea or the integration.
func (s *Service) UpdateExecution(ctx context.Context, executionID string, req contracts.UpdateExecutionRequest) (contracts.ExecutionView, error) {
	if s.executions == nil {
		return contracts.ExecutionView{}, conflictf("task execution is not enabled")
	}
	if req.UrgentSkipPublishChecks == nil {
		return contracts.ExecutionView{}, invalidf("urgent_skip_publish_checks is required")
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "by request"
	}
	view, err := s.executions.SetUrgentSkip(ctx, executionID, *req.UrgentSkipPublishChecks, urgentSkipActor)
	if err != nil {
		switch {
		case errors.Is(err, circuit.ErrNotFound):
			return contracts.ExecutionView{}, ErrNotFound
		case errors.Is(err, circuit.ErrInvalid):
			return contracts.ExecutionView{}, invalidf("%v", err)
		}
		return contracts.ExecutionView{}, err
	}
	if err := s.q().InsertExecutionUrgentSkip(ctx, db.InsertExecutionUrgentSkipParams{ExecutionID: executionID, Enabled: *req.UrgentSkipPublishChecks,
		Actor: urgentSkipActor, Reason: reason, CreatedAt: s.now()}); err != nil {
		return contracts.ExecutionView{}, err
	}
	return view, nil
}

// IntegrationTranscript returns the transcript lines of the integration
// operation id of an idea after the cursor: those of the work items the
// operation ran (the preparation, the checks of its gate, the resolver, the
// publication or the cancellation), in order. They are stored in the run of
// the task (or the one that owned the step), so a failed or ended operation keeps them. The page is done
// when the operation ended and nothing is left after the cursor.
func (s *Service) IntegrationTranscript(ctx context.Context, storyID, id string, after int64, limit int) (contracts.RunEventsPage, error) {
	if s.executions == nil {
		return contracts.RunEventsPage{}, conflictf("task execution is not enabled")
	}
	q := s.q()
	op, err := q.GetIntegrationOperation(ctx, id)
	if store.IsNoRows(err) || (err == nil && op.StoryID != storyID) {
		return contracts.RunEventsPage{}, ErrNotFound
	}
	if err != nil {
		return contracts.RunEventsPage{}, err
	}
	branch, err := q.GetStoryBranch(ctx, op.StoryBranchID)
	if err != nil {
		return contracts.RunEventsPage{}, err
	}
	empty := contracts.RunEventsPage{Events: []contracts.RunEventView{}, Next: after}
	if branch.ExecutionID == "" {
		empty.Done = !integrationInFlight(op.Status)
		return empty, nil
	}
	view, err := s.executions.Get(ctx, branch.ExecutionID)
	if err != nil {
		return contracts.RunEventsPage{}, err
	}
	var items []string
	for _, ex := range view.Attempts {
		if ex.Operation == id {
			items = append(items, ex.WorkItemID)
		}
	}
	if len(items) == 0 {
		empty.Done = !integrationInFlight(op.Status)
		return empty, nil
	}
	if limit <= 0 || limit > 2000 {
		limit = 500
	}
	rows, err := q.ListRunEventsOfItems(ctx, db.ListRunEventsOfItemsParams{WorkItemIds: items, After: after, MaxRows: int32(limit)})
	if err != nil {
		return contracts.RunEventsPage{}, err
	}
	page := empty
	for _, e := range rows {
		page.Events = append(page.Events, contracts.RunEventView{ID: e.ID, Attempt: int(e.Attempt), Seq: int(e.Seq), Time: e.Ts, Stream: e.Stream, Line: e.Line, WorkItemID: e.WorkItemID, StepAttemptID: attemptID(e.StepAttemptID)})
		page.Next = e.ID
	}
	page.Done = len(rows) < limit && !integrationInFlight(op.Status)
	return page, nil
}

// maxIntegrationComment bounds the text of a comment on an operation.
const maxIntegrationComment = 8000

func commentView(c db.IntegrationComment) contracts.IntegrationComment {
	return contracts.IntegrationComment{ID: c.ID, Author: c.Author, Body: c.Body, Kind: c.Kind, CreatedAt: c.CreatedAt}
}

func (s *Service) integrationComments(ctx context.Context, q *db.Queries, op string) ([]contracts.IntegrationComment, error) {
	rows, err := q.ListIntegrationComments(ctx, op)
	if err != nil {
		return nil, err
	}
	var out []contracts.IntegrationComment
	for _, r := range rows {
		out = append(out, commentView(r))
	}
	return out, nil
}

// IntegrationComments lists what people said about the integration
// operation id of an idea, oldest first.
func (s *Service) IntegrationComments(ctx context.Context, storyID, id string) ([]contracts.IntegrationComment, error) {
	if _, err := s.IntegrationOperation(ctx, storyID, id); err != nil {
		return nil, err
	}
	out, err := s.integrationComments(ctx, s.q(), id)
	if out == nil {
		out = []contracts.IntegrationComment{}
	}
	return out, err
}

// AddIntegrationComment records a comment of a person on the operation, in
// any status. Credentials in it are masked. The final merge report of the
// operation copies the comments made until then; the API keeps listing
// them live afterwards.
func (s *Service) AddIntegrationComment(ctx context.Context, storyID, id string, req contracts.AddIntegrationCommentRequest) (contracts.IntegrationComment, error) {
	body := strings.TrimSpace(redactSecrets(req.Body))
	if body == "" {
		return contracts.IntegrationComment{}, invalidf("the comment is empty")
	}
	if len(body) > maxIntegrationComment {
		return contracts.IntegrationComment{}, invalidf("the comment is longer than %d characters", maxIntegrationComment)
	}
	if _, err := s.IntegrationOperation(ctx, storyID, id); err != nil {
		return contracts.IntegrationComment{}, err
	}
	row, err := s.q().InsertIntegrationComment(ctx, db.InsertIntegrationCommentParams{
		OperationID: id, Author: strings.TrimSpace(req.Author), Body: body, Kind: contracts.CommentKindComment, CreatedAt: s.now(),
	})
	if err != nil {
		return contracts.IntegrationComment{}, err
	}
	return commentView(row), nil
}

// OverrideIntegration accepts the candidate of the failed integration
// operation id of an idea although checks of its gate failed ("ignorar e
// integrar"): the person states the candidate and the revision they saw and
// the reason, which is recorded as a comment of the operation and in its
// merge report, with the checks that failed. The operation is ready to be
// published again and, when asked to publish, the candidate is published
// through the same path as any other (compare-and-swap, lease): nothing the
// person did not see is integrated. The failed checks stay failed. It fails
// with a conflict when the operation did not fail on its checks, its
// candidate or revision are not the ones the caller saw, or the idea is not
// ready to integrate (another operation is in flight). When the publication
// cannot start, the candidate stays ready, ready to be published by hand.
func (s *Service) OverrideIntegration(ctx context.Context, storyID, id string, req contracts.OverrideIntegrationRequest, publish bool, idempotencyKey string) (contracts.IntegrationOperation, error) {
	reason := strings.TrimSpace(redactSecrets(req.Reason))
	switch {
	case s.executions == nil:
		return contracts.IntegrationOperation{}, conflictf("task execution is not enabled")
	case reason == "":
		return contracts.IntegrationOperation{}, invalidf("a reason to integrate despite failed checks is required")
	case len(reason) > maxIntegrationComment:
		return contracts.IntegrationOperation{}, invalidf("the reason is longer than %d characters", maxIntegrationComment)
	case strings.TrimSpace(req.CandidateSHA) == "":
		return contracts.IntegrationOperation{}, invalidf("candidate_sha is required")
	case req.ExpectedRevision <= 0:
		return contracts.IntegrationOperation{}, invalidf("expected_revision is required")
	}
	if !req.AcknowledgeFailingTests {
		if failing, err := s.failingTests(ctx, storyID, id, req.CandidateSHA); err != nil {
			return contracts.IntegrationOperation{}, err
		} else if len(failing) > 0 {
			return contracts.IntegrationOperation{}, conflictf("the tests %s failed on the candidate: integrating it leaves %s with failing tests; create a correction unit instead, or acknowledge_failing_tests to integrate anyway",
				strings.Join(failing, ", "), "the target")
		}
	}
	author := strings.TrimSpace(req.Author)
	var (
		prev        db.IntegrationOperation
		executionID string
		applied     bool
	)
	err := s.tx(ctx, func(q *db.Queries) error {
		op, err := q.GetIntegrationOperationForUpdate(ctx, id)
		if store.IsNoRows(err) || (err == nil && op.StoryID != storyID) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		prev = op
		applied = false
		if op.OverrideBy != "" || op.OverrideReason != "" {
			// Asked again: the platform recorded it already. The circuit
			// applies it if a crash left it half done, or answers as it is.
			branch, err := q.GetStoryBranch(ctx, op.StoryBranchID)
			executionID = branch.ExecutionID
			return err
		}
		switch {
		case op.Status != contracts.IntegrationOpFailed:
			return conflictf("the integration %s is %s: only a failed one can be integrated despite its checks", op.ID, op.Status)
		case op.CandidateSha == "" || op.CandidateSha != req.CandidateSHA:
			return conflictf("the candidate of the integration %s is %q, not %s", op.ID, op.CandidateSha, req.CandidateSHA)
		case int(op.Revision) != req.ExpectedRevision:
			return conflictf("the integration %s changed: it is at revision %d, not %d", op.ID, op.Revision, req.ExpectedRevision)
		}
		story, err := lockStory(ctx, q, storyID)
		if err != nil {
			return err
		}
		if story.Status != contracts.StoryReadyToIntegrate {
			return conflictf("the idea is %s: only an idea ready to integrate can integrate a candidate despite its checks", story.Status)
		}
		if other, err := q.GetInFlightIntegrationOperation(ctx, storyID); err == nil {
			return conflictf("the integration %s of the idea is %s", other.ID, other.Status)
		} else if !store.IsNoRows(err) {
			return err
		}
		branch, err := q.GetStoryBranch(ctx, op.StoryBranchID)
		if err != nil {
			return err
		}
		if branch.Status != contracts.StoryBranchReady {
			return conflictf("the branch %s of the idea is not ready to integrate (%s)", branch.Name, branch.Status)
		}
		executionID = branch.ExecutionID
		now := s.now()
		by := author
		if by == "" {
			by = "una persona"
		}
		rows, err := q.OverrideIntegrationOperation(ctx, db.OverrideIntegrationOperationParams{ID: op.ID, OverrideBy: by, OverrideReason: reason,
			OverrideAt: &now, UpdatedAt: now, ExpectedRevision: op.Revision, CandidateSha: op.CandidateSha})
		if err != nil {
			return err
		}
		if rows == 0 {
			return conflictf("the integration %s changed meanwhile", op.ID)
		}
		p := storyParams(story)
		if err := transitionIntegration(&p, contracts.StoryIntegrating, "", now); err != nil {
			return err
		}
		if err := q.UpdateStory(ctx, p); err != nil {
			return err
		}
		if _, err := q.InsertIntegrationComment(ctx, db.InsertIntegrationCommentParams{OperationID: op.ID, Author: author, Body: reason,
			Kind: contracts.CommentKindOverrideReason, CreatedAt: now}); err != nil {
			return err
		}
		applied = true
		_, err = q.ReopenIntegrationReport(ctx, op.ID)
		return err
	})
	if err != nil {
		return contracts.IntegrationOperation{}, err
	}
	// Outside the transaction: the circuit records the steps itself.
	if _, err := s.executions.OverrideIntegration(ctx, executionID, circuit.IntegrationOverrideRequest{OperationID: id, Candidate: req.CandidateSHA, By: orDefault(author, "una persona"), Reason: reason}); err != nil {
		if applied {
			s.undoOverride(ctx, prev)
		}
		return contracts.IntegrationOperation{}, integrationExecutionError(err, executionID)
	}
	op, err := s.IntegrationOperation(ctx, storyID, id)
	if err != nil || !publish || op.Status != contracts.IntegrationOpReady {
		return op, err
	}
	return s.PublishIntegration(ctx, storyID, id, contracts.PublishIntegrationRequest{CandidateSHA: op.CandidateSHA, ExpectedRevision: op.Revision}, idempotencyKey)
}

// undoOverride leaves the operation failed again when the circuit could not
// apply its override, and the idea ready to integrate.
func (s *Service) undoOverride(ctx context.Context, prev db.IntegrationOperation) {
	err := s.tx(ctx, func(q *db.Queries) error {
		now := s.now()
		if _, err := q.UndoIntegrationOverride(ctx, db.UndoIntegrationOverrideParams{ID: prev.ID, Checkpoint: prev.Checkpoint, Reason: prev.Reason, CompletedAt: &now, UpdatedAt: now}); err != nil {
			return err
		}
		story, err := lockStory(ctx, q, prev.StoryID)
		if err != nil || story.Status != contracts.StoryIntegrating {
			return err
		}
		p := storyParams(story)
		if err := transitionIntegration(&p, contracts.StoryReadyToIntegrate, "the override of the integration "+prev.ID+" could not be applied", now); err != nil {
			return err
		}
		return q.UpdateStory(ctx, p)
	})
	if err != nil {
		s.log.Warn("the override of an integration that could not be applied is still recorded", "operation", prev.ID, "error", err)
	}
}

// failingTests lists the checks of tests (unit, system or mutation) that
// failed on the candidate of the integration operation id; none when the
// operation or its task cannot be read (the override then reports why).
func (s *Service) failingTests(ctx context.Context, storyID, id, candidate string) ([]string, error) {
	op, err := s.q().GetIntegrationOperation(ctx, id)
	if store.IsNoRows(err) || (err == nil && op.StoryID != storyID) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	branch, err := s.q().GetStoryBranch(ctx, op.StoryBranchID)
	if err != nil || branch.ExecutionID == "" {
		return nil, nil
	}
	view, err := s.executions.Get(ctx, branch.ExecutionID)
	if err != nil {
		return nil, nil
	}
	return workflowdef.FailedTests(view.Checks, workflowdef.ScopeIntegration, candidate), nil
}
