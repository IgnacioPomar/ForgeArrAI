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
	"dor/pkg/contracts"
)

// maxIdempotencyKey bounds the Idempotency-Key of an integration request.
const maxIdempotencyKey = 200

// integrationTransitions are the idea status changes driven by the
// integration of an idea ready to integrate: it is integrating while one of
// its integration operations is in flight, and goes back to ready to
// integrate when the operation ends without integrating it.
var integrationTransitions = map[string][]string{
	contracts.IdeaReadyToIntegrate: {contracts.IdeaIntegrating},
	contracts.IdeaIntegrating:      {contracts.IdeaReadyToIntegrate},
}

// transitionIntegration moves p to status to; neither status archives the
// idea.
func transitionIntegration(p *db.UpdateIdeaParams, to, reason string, now time.Time) error {
	if !slices.Contains(integrationTransitions[p.Status], to) {
		return conflictf("invalid status transition %s → %s", p.Status, to)
	}
	p.Status, p.StatusReason, p.UpdatedAt, p.ArchivedAt = to, reason, now, nil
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
func (s *Service) PrepareIntegration(ctx context.Context, ideaID, idempotencyKey string) (contracts.IntegrationOperation, error) {
	if s.tasks == nil {
		return contracts.IntegrationOperation{}, conflictf("task execution is not enabled")
	}
	if len(idempotencyKey) > maxIdempotencyKey {
		return contracts.IntegrationOperation{}, invalidf("the idempotency key is longer than %d characters", maxIdempotencyKey)
	}
	var op db.IntegrationOperation
	err := s.tx(ctx, func(q *db.Queries) error {
		idea, err := lockIdea(ctx, q, ideaID)
		if err != nil {
			return err
		}
		if idempotencyKey != "" {
			prev, err := q.GetIntegrationOperationByKey(ctx, db.GetIntegrationOperationByKeyParams{IdeaID: ideaID, IdempotencyKey: idempotencyKey})
			switch {
			case err == nil:
				op = prev
				return nil
			case !store.IsNoRows(err):
				return err
			}
		}
		switch idea.Status {
		case contracts.IdeaReadyToIntegrate:
		case contracts.IdeaIntegrating:
			return conflictf("an integration of the idea is in flight")
		case contracts.IdeaIntegrated:
			return conflictf("the idea is already integrated")
		default:
			return conflictf("only an idea ready to integrate can be integrated (it is %s)", idea.Status)
		}
		branch, err := q.GetCurrentIdeaBranch(ctx, ideaID)
		if store.IsNoRows(err) {
			return conflictf("the idea has no branch to integrate")
		}
		if err != nil {
			return err
		}
		if branch.Status != contracts.IdeaBranchReady || branch.TaskID == "" || branch.TipSha == "" {
			return conflictf("the branch %s of the idea is not ready to integrate (%s)", branch.Name, branch.Status)
		}
		if prev, err := q.GetInFlightIntegrationOperation(ctx, ideaID); err == nil {
			return conflictf("the integration %s of the idea is %s", prev.ID, prev.Status)
		} else if !store.IsNoRows(err) {
			return err
		}
		now := s.now()
		id := newID("IO")
		if err := q.InsertIntegrationOperation(ctx, db.InsertIntegrationOperationParams{
			ID: id, IdeaID: ideaID, IdeaBranchID: branch.ID, Strategy: contracts.IntegrationStrategyMergeNoFF, Target: branch.Target,
			IdeaTip: branch.TipSha, Status: contracts.IntegrationOpPreparing, IdempotencyKey: idempotencyKey, CreatedAt: now,
		}); err != nil {
			return err
		}
		p := ideaParams(idea)
		if err := transitionIntegration(&p, contracts.IdeaIntegrating, "", now); err != nil {
			return err
		}
		if err := q.UpdateIdea(ctx, p); err != nil {
			return err
		}
		_, err = s.tasks.PrepareIntegration(ctx, branch.TaskID, circuit.IntegrationRequest{OperationID: id, Target: branch.Target, IdeaTip: branch.TipSha})
		switch {
		case errors.Is(err, circuit.ErrNotFound):
			return conflictf("the task %s of the branch of the idea is gone", branch.TaskID)
		case errors.Is(err, circuit.ErrConflict):
			return conflictf("%v", err)
		case errors.Is(err, circuit.ErrInvalid):
			return invalidf("%v", err)
		case err != nil:
			return err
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
// (circuit.Integrations): status, checkpoint, tips and candidate, raising its
// revision when something changed. An operation that ended otherwise, or
// that is not the one of the idea and branch the circuit names, is refused.
// When it ends without integrating the idea, the idea is ready to integrate
// again. Recording the same state again is harmless.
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
		if op.IdeaID != r.IdeaID || op.IdeaBranchID != r.IdeaBranchID {
			return fmt.Errorf("the integration operation %s is of the branch %s of the idea %s, not of %s of %s", op.ID, op.IdeaBranchID, op.IdeaID, r.IdeaBranchID, r.IdeaID)
		}
		if !integrationInFlight(op.Status) && op.Status != in.Status {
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
		p := db.UpdateIntegrationOperationParams{ID: op.ID, ExpectedRevision: op.Revision, IdeaTip: in.IdeaTip, TargetTip: in.TargetTip,
			CandidateRef: ref, CandidateSha: in.Candidate, ResultSha: op.ResultSha, Status: in.Status, Checkpoint: in.Checkpoint,
			Reason: integrationReason(in), MergeReportID: op.MergeReportID, UpdatedAt: now, CompletedAt: completed}
		if p.IdeaTip == op.IdeaTip && p.TargetTip == op.TargetTip && p.CandidateRef == op.CandidateRef && p.CandidateSha == op.CandidateSha &&
			p.Status == op.Status && p.Checkpoint == op.Checkpoint && p.Reason == op.Reason {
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
		return s.integrationEnded(ctx, q, op.IdeaID, fmt.Sprintf("integration %s ended %s: %s", op.ID, in.Status, tail(in.Reason, 300)), now)
	})
}

// integrationEnded brings an integrating idea back to ready to integrate
// once none of its operations is in flight.
func (s *Service) integrationEnded(ctx context.Context, q *db.Queries, ideaID, reason string, now time.Time) error {
	idea, err := lockIdea(ctx, q, ideaID)
	if err != nil {
		return err
	}
	if idea.Status != contracts.IdeaIntegrating {
		return nil
	}
	if _, err := q.GetInFlightIntegrationOperation(ctx, ideaID); err == nil {
		return nil
	} else if !store.IsNoRows(err) {
		return err
	}
	p := ideaParams(idea)
	if err := transitionIntegration(&p, contracts.IdeaReadyToIntegrate, reason, now); err != nil {
		return err
	}
	return q.UpdateIdea(ctx, p)
}

// integrationReason is the reason recorded for an operation: why it
// stopped, with what git or the check said.
func integrationReason(in contracts.TaskIdeaIntegration) string {
	reason := strings.TrimSpace(in.Reason)
	if d := strings.TrimSpace(in.Diagnostics); d != "" {
		reason = strings.TrimSpace(reason + "\n\n" + tail(d, 4000))
	}
	return reason
}

// IntegrationOperations lists the integration operations of an idea, newest
// first.
func (s *Service) IntegrationOperations(ctx context.Context, ideaID string) ([]contracts.IntegrationOperation, error) {
	rows, err := s.q().ListIntegrationOperations(ctx, ideaID)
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
func (s *Service) IntegrationOperation(ctx context.Context, ideaID, id string) (contracts.IntegrationOperation, error) {
	op, err := s.q().GetIntegrationOperation(ctx, id)
	if store.IsNoRows(err) || (err == nil && op.IdeaID != ideaID) {
		return contracts.IntegrationOperation{}, ErrNotFound
	}
	if err != nil {
		return contracts.IntegrationOperation{}, err
	}
	return integrationOperationView(op), nil
}

func integrationOperationView(op db.IntegrationOperation) contracts.IntegrationOperation {
	return contracts.IntegrationOperation{
		ID: op.ID, IdeaID: op.IdeaID, IdeaBranchID: op.IdeaBranchID, Strategy: op.Strategy, Target: op.Target, IdeaTip: op.IdeaTip,
		TargetTip: op.TargetTip, CandidateRef: op.CandidateRef, CandidateSHA: op.CandidateSha, ResultSHA: op.ResultSha, Status: op.Status,
		Checkpoint: op.Checkpoint, Revision: int(op.Revision), IdempotencyKey: op.IdempotencyKey, Reason: op.Reason,
		MergeReportID: op.MergeReportID, CreatedAt: op.CreatedAt, UpdatedAt: op.UpdatedAt, CompletedAt: op.CompletedAt,
	}
}
