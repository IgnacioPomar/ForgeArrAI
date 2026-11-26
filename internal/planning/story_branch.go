package planning

import (
	"context"
	"fmt"
	"time"

	"dor/internal/circuit"
	"dor/internal/store"
	"dor/internal/store/db"
	"dor/pkg/contracts"
)

// urgentSkipActor is recorded as who switched the publish_unit checks off
// when the request comes in through the API: the platform has no users yet,
// only the bearer token of the API.
const urgentSkipActor = "api"

// reserveStoryBranch records the branch of the idea of a task just created
// (LifecycleStoryBranchV1) under the name the circuit reserved for it, in the
// next generation of the idea: an earlier generation that did not end
// integrated is superseded and keeps its branch. The runner creates the
// branch in the repository from the exact tip of the target branch and
// reports it (RecordStoryBranch), which completes the target and the commits;
// until then they are empty. A switched-off urgency is recorded with who and
// when.
func (s *Service) reserveStoryBranch(ctx context.Context, q *db.Queries, id, storyID string, execution contracts.ExecutionView, target string, urgentSkip bool, now time.Time) error {
	generation := int32(1)
	prev, err := q.GetCurrentStoryBranch(ctx, storyID)
	switch {
	case store.IsNoRows(err):
	case err != nil:
		return err
	default:
		generation = prev.Generation + 1
		if prev.Status == contracts.StoryBranchActive || prev.Status == contracts.StoryBranchReady {
			if err := q.SetStoryBranchStatus(ctx, db.SetStoryBranchStatusParams{ID: prev.ID, Status: contracts.StoryBranchSuperseded, UpdatedAt: now}); err != nil {
				return err
			}
		}
	}
	if err := q.InsertStoryBranch(ctx, db.InsertStoryBranchParams{
		ID: id, StoryID: storyID, ExecutionID: execution.ID, Generation: generation, Name: execution.Branch, Target: target,
		Status: contracts.StoryBranchActive, CreatedAt: now,
	}); err != nil {
		return fmt.Errorf("reserve the branch %s of the idea: %w", execution.Branch, err)
	}
	if urgentSkip {
		return q.InsertExecutionUrgentSkip(ctx, db.InsertExecutionUrgentSkipParams{ExecutionID: execution.ID, Enabled: true, Actor: urgentSkipActor, Reason: "at execution", CreatedAt: now})
	}
	return nil
}

// RecordStoryBranch stores what the runner reported when it created the
// branch of an idea: the effective name (suffixed if the repository already
// had one), the target it started from and the exact commit of the target.
// It is recorded once; repeating it is harmless. The circuit calls it.
func (s *Service) RecordStoryBranch(ctx context.Context, storyBranchID string, created contracts.StoryBranchCreated) error {
	rows, err := s.q().RecordStoryBranchCreated(ctx, db.RecordStoryBranchCreatedParams{
		ID: storyBranchID, Name: created.Name, Target: created.Target, BaseSha: created.BaseSHA, UpdatedAt: s.now(),
	})
	if err != nil {
		return err
	}
	if rows == 0 {
		// Already recorded: it must be the same branch.
		b, err := s.q().GetStoryBranch(ctx, storyBranchID)
		if err != nil {
			return err
		}
		if b.Name != created.Name || b.BaseSha != created.BaseSHA {
			return fmt.Errorf("the idea branch %s was recorded as %s at %s, not %s at %s", storyBranchID, b.Name, b.BaseSha, created.Name, created.BaseSHA)
		}
	}
	return nil
}

// StoryBranchTaken reports whether a branch of an idea still exists under
// name, so that a new task is not given it. The circuit asks for it; when
// the store fails it answers false, since the circuit would otherwise look
// for a free name for ever: the unique index of the names rejects a clash.
func (s *Service) StoryBranchTaken(name string) bool {
	taken, err := s.q().StoryBranchNameTaken(context.Background(), name)
	return err == nil && taken
}

// RecordTaskBranch stores the branch of a unit the runner reported when it
// created it: the effective name and the published tip of the idea it
// started from. It is recorded once; repeating it is harmless, and a branch
// already recorded for another unit or base is refused. The circuit calls
// it.
func (s *Service) RecordTaskBranch(ctx context.Context, storyBranchID, executionID, taskID string, created contracts.TaskBranchCreated) error {
	rows, err := s.q().ListExecutionTaskBranches(ctx, executionID)
	if err != nil {
		return err
	}
	for _, b := range rows {
		if b.Name != created.Name {
			continue
		}
		if b.TaskID != taskID || b.BaseSha != created.BaseSHA || b.StoryBranchID != storyBranchID {
			return fmt.Errorf("the unit branch %s was recorded for unit %s at %s, not for unit %s at %s", b.Name, b.TaskID, b.BaseSha, taskID, created.BaseSHA)
		}
		if b.Status == contracts.TaskBranchDiscarded {
			// A unit replanned after a redesign that kept its id works on
			// its branch again, taken back to the published tip.
			return s.q().SetTaskBranchStatus(ctx, db.SetTaskBranchStatusParams{ID: b.ID, Status: contracts.TaskBranchActive, UpdatedAt: s.now()})
		}
		return nil
	}
	return s.q().InsertTaskBranch(ctx, db.InsertTaskBranchParams{
		ID: newID("UB"), StoryBranchID: storyBranchID, ExecutionID: executionID, TaskID: taskID, ParentTaskID: created.ParentTaskID, Kind: taskBranchLeaf,
		Name: created.Name, BaseSha: created.BaseSHA, TipSha: created.BaseSHA, Status: contracts.TaskBranchActive, CreatedAt: s.now(),
	})
}

// storyBranchLease is how long a publication holds the branch of its idea
// without renewing it. It renews it at each of its phases, and a lease left
// behind by a server that stopped expires.
const storyBranchLease = time.Hour

// AcquireStoryBranchLease takes, or renews, the lease of the branch of an
// idea for owner, the operation that moves it (circuit.Publications). It
// reports false when another operation holds it, or the branch is not
// recorded.
func (s *Service) AcquireStoryBranchLease(ctx context.Context, storyBranchID, owner string) (bool, error) {
	now := s.now()
	expires := now.Add(storyBranchLease)
	rows, err := s.q().AcquireStoryBranchLease(ctx, db.AcquireStoryBranchLeaseParams{ID: storyBranchID, Owner: owner, ExpiresAt: &expires, Now: now})
	return rows == 1, err
}

// ReleaseStoryBranchLease gives the lease of the branch of an idea back, if
// owner still holds it.
func (s *Service) ReleaseStoryBranchLease(ctx context.Context, storyBranchID, owner string) error {
	return s.q().ReleaseStoryBranchLease(ctx, db.ReleaseStoryBranchLeaseParams{ID: storyBranchID, Owner: owner, Now: s.now()})
}

// RecordTaskPublication records a publication of a unit that ended
// (circuit.Publications): the branch of the idea advances from the expected
// tip to the squash with compare-and-swap, and the branch of the unit keeps
// its outcome, its private tip, the ref that holds it and its squash.
// Recording it again is harmless; a branch of the idea recorded at another
// tip, or a unit branch that is not recorded, is refused.
func (s *Service) RecordTaskPublication(ctx context.Context, p circuit.PublishedTask) error {
	status := contracts.TaskBranchPublished
	if p.Outcome == contracts.OutcomeNoChanges {
		status = contracts.TaskBranchNoChanges
	}
	return s.tx(ctx, func(q *db.Queries) error {
		now := s.now()
		b, err := q.GetStoryBranchForUpdate(ctx, p.StoryBranchID)
		if err != nil {
			return fmt.Errorf("the branch of the idea %s: %w", p.StoryBranchID, err)
		}
		if status == contracts.TaskBranchPublished && p.IntoBranch == "" && b.TipSha != p.Commit {
			rows, err := q.AdvanceStoryBranchTip(ctx, db.AdvanceStoryBranchTipParams{ID: b.ID, NewTip: p.Commit, ExpectedTip: p.ExpectedTip, UpdatedAt: now})
			if err != nil {
				return err
			}
			if rows == 0 {
				return fmt.Errorf("the branch %s of the idea is recorded at %s, not at %s where unit %s was published", b.Name, b.TipSha, p.ExpectedTip, p.TaskID)
			}
		}
		tasks, err := q.ListExecutionTaskBranches(ctx, p.ExecutionID)
		if err != nil {
			return err
		}
		if p.IntoBranch != "" && status == contracts.TaskBranchPublished {
			// A Subtask moved the branch of its Task, not the story. It is
			// done before the branch of the Subtask is found: the rows come
			// in no fixed order.
			for _, u := range tasks {
				if u.Name == p.IntoBranch && u.Kind == taskBranchTask {
					if err := q.SetTaskBranchTip(ctx, db.SetTaskBranchTipParams{ID: u.ID, TipSha: p.Commit, UpdatedAt: now}); err != nil {
						return err
					}
				}
			}
		}
		for _, u := range tasks {
			if u.Name == p.TaskBranch && u.TaskID == p.TaskID {
				return q.PublishTaskBranch(ctx, db.PublishTaskBranchParams{ID: u.ID, Status: status, TipSha: p.SourceTip, SquashCommit: p.Commit,
					PrivateRef: p.PrivateRef, UpdatedAt: now})
			}
		}
		return fmt.Errorf("the branch %s of unit %s is not recorded", p.TaskBranch, p.TaskID)
	})
}

// RecordStoryFinalized records that the branch of an idea is ready to
// integrate (circuit.Publications): its finalize_idea gate holds at the tip
// of the branch. The tip moves with compare-and-swap only when it is not the
// recorded one, which happens for a task without units that worked on the
// branch of the idea itself; the branch becomes ready. Recording it again is
// harmless; a branch recorded at another tip is refused.
func (s *Service) RecordStoryFinalized(ctx context.Context, f circuit.FinalizedStory) error {
	return s.tx(ctx, func(q *db.Queries) error {
		now := s.now()
		b, err := q.GetStoryBranchForUpdate(ctx, f.StoryBranchID)
		if err != nil {
			return fmt.Errorf("the branch of the idea %s: %w", f.StoryBranchID, err)
		}
		if b.TipSha != f.Tip {
			rows, err := q.AdvanceStoryBranchTip(ctx, db.AdvanceStoryBranchTipParams{ID: b.ID, NewTip: f.Tip, ExpectedTip: f.ExpectedTip, UpdatedAt: now})
			if err != nil {
				return err
			}
			if rows == 0 {
				return fmt.Errorf("the branch %s of the idea is recorded at %s, not at %s where the idea was finalized", b.Name, b.TipSha, f.ExpectedTip)
			}
		}
		if b.Status == contracts.StoryBranchReady {
			return nil
		}
		return q.SetStoryBranchStatus(ctx, db.SetStoryBranchStatusParams{ID: b.ID, Status: contracts.StoryBranchReady, UpdatedAt: now})
	})
}

// RecordStorySynced records that the target branch was merged into the branch
// of an idea (circuit.Publications): the tip moves from the expected one to
// the merge commit with compare-and-swap. Recording it again is harmless; a
// branch recorded at another tip is refused.
func (s *Service) RecordStorySynced(ctx context.Context, y circuit.SyncedStory) error {
	return s.tx(ctx, func(q *db.Queries) error {
		b, err := q.GetStoryBranchForUpdate(ctx, y.StoryBranchID)
		if err != nil {
			return fmt.Errorf("the branch of the idea %s: %w", y.StoryBranchID, err)
		}
		if b.TipSha == y.Tip {
			return nil
		}
		rows, err := q.AdvanceStoryBranchTip(ctx, db.AdvanceStoryBranchTipParams{ID: b.ID, NewTip: y.Tip, ExpectedTip: y.ExpectedTip, UpdatedAt: s.now()})
		if err != nil {
			return err
		}
		if rows == 0 {
			return fmt.Errorf("the branch %s of the idea is recorded at %s, not at %s where the target was merged into it", b.Name, b.TipSha, y.ExpectedTip)
		}
		return nil
	})
}

// Kinds of the rows of task_branches: the agent_ branch of a leaf that runs,
// and the branch of a Task split into Subtasks.
const (
	taskBranchLeaf = "leaf"
	taskBranchTask = "task"
)

// RecordParentBranch stores the branch of a Task split into Subtasks the
// runner created at the published tip of the story (circuit.Publications).
// It is recorded once; repeating it is harmless, a branch already recorded for
// another Task or base is refused, and one discarded by a redesign is not
// reused.
func (s *Service) RecordParentBranch(ctx context.Context, b circuit.ParentBranch) error {
	rows, err := s.q().ListExecutionTaskBranches(ctx, b.ExecutionID)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.Name != b.Name {
			continue
		}
		if row.TaskID != b.TaskID || row.BaseSha != b.BaseSHA || row.StoryBranchID != b.StoryBranchID || row.Kind != taskBranchTask {
			return fmt.Errorf("the branch %s was recorded for %s at %s, not for the Task %s at %s", row.Name, row.TaskID, row.BaseSha, b.TaskID, b.BaseSHA)
		}
		return nil
	}
	return s.q().InsertTaskBranch(ctx, db.InsertTaskBranchParams{
		ID: newID("UB"), StoryBranchID: b.StoryBranchID, ExecutionID: b.ExecutionID, TaskID: b.TaskID, Kind: taskBranchTask,
		Name: b.Name, BaseSha: b.BaseSHA, TipSha: b.BaseSHA, Status: contracts.TaskBranchActive, CreatedAt: s.now(),
	})
}
