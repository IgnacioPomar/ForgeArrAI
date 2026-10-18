package planning

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"dor/internal/circuit"
	"dor/internal/store"
	"dor/internal/store/db"
	"dor/pkg/contracts"
)

// maxCorrectionText bounds the title and the spec of a correction unit.
const maxCorrectionText = 20000

// CreateCorrection starts the correction of the idea whose integration
// integrationID failed (or went stale): a unit, with the title and spec the
// person reviewed, is appended to its finished task once the target branch
// has been merged into the branch of the idea (see circuit.AppendCorrectionUnit).
// The sync runs first and the task is not touched until it exists, so a
// merge in conflict only leaves its report. Only a failed or stale
// operation can be corrected; one that is ready must be cancelled first, so
// that nothing is cancelled behind the person's back. It returns the sync;
// the idea goes back to IMPLEMENTING when the task reopens (followCorrection).
func (s *Service) CreateCorrection(ctx context.Context, ideaID, integrationID string, req contracts.CorrectionRequest) (contracts.TaskSync, error) {
	title, spec := strings.TrimSpace(redactSecrets(req.Title)), strings.TrimSpace(redactSecrets(req.Spec))
	switch {
	case s.tasks == nil:
		return contracts.TaskSync{}, conflictf("task execution is not enabled")
	case title == "" || strings.ContainsAny(title, "\r\n"):
		return contracts.TaskSync{}, invalidf("the title of the correction is one line that is not empty")
	case spec == "":
		return contracts.TaskSync{}, invalidf("the spec of the correction is empty")
	case len(title) > 300 || len(spec) > maxCorrectionText:
		return contracts.TaskSync{}, invalidf("the correction is too long")
	}
	q := s.q()
	op, err := q.GetIntegrationOperation(ctx, integrationID)
	if store.IsNoRows(err) || (err == nil && op.IdeaID != ideaID) {
		return contracts.TaskSync{}, ErrNotFound
	}
	if err != nil {
		return contracts.TaskSync{}, err
	}
	switch op.Status {
	case contracts.IntegrationOpFailed, contracts.IntegrationOpStale:
	case contracts.IntegrationOpReady:
		return contracts.TaskSync{}, conflictf("the integration %s is ready to be published: cancel it before correcting the idea", op.ID)
	default:
		return contracts.TaskSync{}, conflictf("the integration %s is %s: only a failed or stale one is corrected", op.ID, op.Status)
	}
	idea, err := q.GetIdea(ctx, ideaID)
	if err != nil {
		return contracts.TaskSync{}, err
	}
	if idea.Status != contracts.IdeaReadyToIntegrate {
		return contracts.TaskSync{}, conflictf("the idea is %s: only an idea ready to integrate is corrected", idea.Status)
	}
	branch, err := q.GetIdeaBranch(ctx, op.IdeaBranchID)
	if err != nil {
		return contracts.TaskSync{}, err
	}
	if cur, err := q.GetCurrentIdeaBranch(ctx, ideaID); err != nil || cur.ID != branch.ID || branch.Status != contracts.IdeaBranchReady || branch.TaskID == "" {
		return contracts.TaskSync{}, conflictf("the branch %s of the idea is not ready to be corrected", branch.Name)
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = orDefault(idea.ExecutionModel, idea.Model)
	}
	if err := s.checkModel(model); err != nil {
		return contracts.TaskSync{}, err
	}
	if err := s.checkRunnableAll(ctx, q, contracts.CapabilityImplement, []string{model}, nil); err != nil {
		return contracts.TaskSync{}, err
	}
	view, err := s.tasks.Get(ctx, branch.TaskID)
	if err != nil {
		return contracts.TaskSync{}, integrationTaskError(err, branch.TaskID)
	}
	unit := contracts.TaskUnit{ID: nextCorrectionID(view.Units), Title: title, Spec: spec, Model: model, Effort: strings.TrimSpace(req.Effort)}
	task, err := s.tasks.AppendCorrectionUnit(ctx, branch.TaskID, circuit.CorrectionRequest{
		SyncOperation: newID("SY"), Integration: op.ID, Target: branch.Target, Unit: unit})
	if err != nil {
		return contracts.TaskSync{}, integrationTaskError(err, branch.TaskID)
	}
	if task.Sync == nil {
		return contracts.TaskSync{}, fmt.Errorf("the correction of task %s left no sync", branch.TaskID)
	}
	return *task.Sync, nil
}

// nextCorrectionID is the id of the next correction unit: fix-1, fix-2…
func nextCorrectionID(units []contracts.TaskUnitView) string {
	n := 1
	for {
		id := fmt.Sprintf("%s%d", circuit.CorrectionUnitPrefix, n)
		if !slices.ContainsFunc(units, func(u contracts.TaskUnitView) bool { return u.ID == id }) {
			return id
		}
		n++
	}
}

// followCorrection reopens the idea of a task a correction unit reopened:
// the branch is active again, the idea is IMPLEMENTING and a new
// implementation run follows the task. It does nothing for an idea that
// already follows it, so repeating it is harmless.
func (s *Service) followCorrection(ctx context.Context, view contracts.TaskView) error {
	if view.IdeaID == "" || view.Sync == nil || !view.Sync.Reopened {
		return nil
	}
	return s.tx(ctx, func(q *db.Queries) error {
		idea, err := lockIdea(ctx, q, view.IdeaID)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil || idea.Status != contracts.IdeaReadyToIntegrate || idea.ExecutionTaskID != view.ID {
			return err
		}
		now := s.now()
		if view.IdeaBranchID != "" {
			b, err := q.GetIdeaBranchForUpdate(ctx, view.IdeaBranchID)
			if err != nil {
				return err
			}
			if b.Status == contracts.IdeaBranchReady {
				if err := q.SetIdeaBranchStatus(ctx, db.SetIdeaBranchStatusParams{ID: b.ID, Status: contracts.IdeaBranchActive, UpdatedAt: now}); err != nil {
					return err
				}
			}
		}
		var flow *contracts.FlowRef
		if f := view.Flow; f != nil && f.FlowID != "" {
			flow = &contracts.FlowRef{FlowID: f.FlowID, Name: f.Name, Version: f.Version}
		}
		spec := view.Sync.Unit
		if n := len(view.Units); n > 0 {
			spec = view.Units[n-1].Title
		}
		return s.startImplementation(ctx, q, idea, view, flow, spec, orDefault(idea.ExecutionModel, idea.Model), nil, now)
	})
}
