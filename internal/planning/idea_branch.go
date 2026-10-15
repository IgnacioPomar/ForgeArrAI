package planning

import (
	"context"
	"fmt"
	"time"

	"dor/internal/store"
	"dor/internal/store/db"
	"dor/pkg/contracts"
)

// urgentSkipActor is recorded as who switched the publish_unit checks off
// when the request comes in through the API: the platform has no users yet,
// only the bearer token of the API.
const urgentSkipActor = "api"

// reserveIdeaBranch records the branch of the idea of a task just created
// (LifecycleIdeaBranchV1) under the name the circuit reserved for it, in the
// next generation of the idea: an earlier generation that did not end
// integrated is superseded and keeps its branch. The runner creates the
// branch in the repository from the exact tip of the target branch and
// reports it (RecordIdeaBranch), which completes the target and the commits;
// until then they are empty. A switched-off urgency is recorded with who and
// when.
func (s *Service) reserveIdeaBranch(ctx context.Context, q *db.Queries, id, ideaID string, task contracts.TaskView, target string, urgentSkip bool, now time.Time) error {
	generation := int32(1)
	prev, err := q.GetCurrentIdeaBranch(ctx, ideaID)
	switch {
	case store.IsNoRows(err):
	case err != nil:
		return err
	default:
		generation = prev.Generation + 1
		if prev.Status == contracts.IdeaBranchActive || prev.Status == contracts.IdeaBranchReady {
			if err := q.SetIdeaBranchStatus(ctx, db.SetIdeaBranchStatusParams{ID: prev.ID, Status: contracts.IdeaBranchSuperseded, UpdatedAt: now}); err != nil {
				return err
			}
		}
	}
	if err := q.InsertIdeaBranch(ctx, db.InsertIdeaBranchParams{
		ID: id, IdeaID: ideaID, TaskID: task.ID, Generation: generation, Name: task.Branch, Target: target,
		Status: contracts.IdeaBranchActive, CreatedAt: now,
	}); err != nil {
		return fmt.Errorf("reserve the branch %s of the idea: %w", task.Branch, err)
	}
	if urgentSkip {
		return q.InsertTaskUrgentSkip(ctx, db.InsertTaskUrgentSkipParams{TaskID: task.ID, Enabled: true, Actor: urgentSkipActor, Reason: "at execution", CreatedAt: now})
	}
	return nil
}

// RecordIdeaBranch stores what the runner reported when it created the
// branch of an idea: the effective name (suffixed if the repository already
// had one), the target it started from and the exact commit of the target.
// It is recorded once; repeating it is harmless. The circuit calls it.
func (s *Service) RecordIdeaBranch(ctx context.Context, ideaBranchID string, created contracts.IdeaBranchCreated) error {
	rows, err := s.q().RecordIdeaBranchCreated(ctx, db.RecordIdeaBranchCreatedParams{
		ID: ideaBranchID, Name: created.Name, Target: created.Target, BaseSha: created.BaseSHA, UpdatedAt: s.now(),
	})
	if err != nil {
		return err
	}
	if rows == 0 {
		// Already recorded: it must be the same branch.
		b, err := s.q().GetIdeaBranch(ctx, ideaBranchID)
		if err != nil {
			return err
		}
		if b.Name != created.Name || b.BaseSha != created.BaseSHA {
			return fmt.Errorf("the idea branch %s was recorded as %s at %s, not %s at %s", ideaBranchID, b.Name, b.BaseSha, created.Name, created.BaseSHA)
		}
	}
	return nil
}

// IdeaBranchTaken reports whether a branch of an idea still exists under
// name, so that a new task is not given it. The circuit asks for it; when
// the store fails it answers false, since the circuit would otherwise look
// for a free name for ever: the unique index of the names rejects a clash.
func (s *Service) IdeaBranchTaken(name string) bool {
	taken, err := s.q().IdeaBranchNameTaken(context.Background(), name)
	return err == nil && taken
}

// RecordUnitBranch stores the branch of a unit the runner reported when it
// created it: the effective name and the published tip of the idea it
// started from. It is recorded once; repeating it is harmless, and a branch
// already recorded for another unit or base is refused. The circuit calls
// it.
func (s *Service) RecordUnitBranch(ctx context.Context, ideaBranchID, taskID, unitID string, created contracts.UnitBranchCreated) error {
	rows, err := s.q().ListTaskUnitBranches(ctx, taskID)
	if err != nil {
		return err
	}
	for _, b := range rows {
		if b.Name != created.Name {
			continue
		}
		if b.UnitID != unitID || b.BaseSha != created.BaseSHA || b.IdeaBranchID != ideaBranchID {
			return fmt.Errorf("the unit branch %s was recorded for unit %s at %s, not for unit %s at %s", b.Name, b.UnitID, b.BaseSha, unitID, created.BaseSHA)
		}
		return nil
	}
	return s.q().InsertUnitBranch(ctx, db.InsertUnitBranchParams{
		ID: newID("UB"), IdeaBranchID: ideaBranchID, TaskID: taskID, UnitID: unitID, Name: created.Name,
		BaseSha: created.BaseSHA, TipSha: created.BaseSHA, Status: contracts.UnitBranchActive, CreatedAt: s.now(),
	})
}
