package store

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"dor/internal/store/db"
	"dor/internal/work"
)

// WorkStore is the PostgreSQL work.Store. Claims use FOR UPDATE SKIP LOCKED;
// every method is one transaction.
type WorkStore struct {
	pool *pgxpool.Pool
}

func NewWorkStore(pool *pgxpool.Pool) *WorkStore { return &WorkStore{pool: pool} }

var _ work.Store = (*WorkStore)(nil)

func (s *WorkStore) Insert(ctx context.Context, item work.WorkItem) error {
	return InsertWorkItem(ctx, db.New(s.pool), item)
}

// InsertWorkItem inserts item with q, so that a caller can enqueue inside
// its own transaction.
func InsertWorkItem(ctx context.Context, q *db.Queries, item work.WorkItem) error {
	schema, err := json.Marshal(item.OutputSchema)
	if err != nil {
		return err
	}
	err = q.InsertWorkItem(ctx, db.InsertWorkItemParams{
		ID:               item.ID,
		PhaseStepID:      item.PhaseStepID,
		Kind:             item.Kind,
		Status:           string(item.Status),
		RunnerID:         item.RunnerID,
		LeaseExpiresAt:   timePtr(item.LeaseExpiresAt),
		AvailableAt:      item.AvailableAt,
		InputGitCommit:   item.InputGitCommit,
		AttemptCount:     int32(item.AttemptCount),
		MaxAttempts:      int32(item.MaxAttempts),
		OutputSchema:     schema,
		AffinityRunnerID: item.AffinityRunnerID,
		Capability:       item.Capability,
		CancelRequested:  item.CancelRequested,
		Payload:          item.Payload,
	})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return work.ErrDuplicate
	}
	return err
}

func (s *WorkStore) ClaimNext(ctx context.Context, runnerID string, caps []string, now, leaseUntil time.Time) (work.WorkItem, error) {
	var claimed work.WorkItem
	found := false
	// The transaction commits even when nothing is claimable: exhausted
	// leases must stay FAILED.
	err := InTx(ctx, s.pool, func(q *db.Queries) error {
		if err := q.FailExhaustedLeases(ctx, now); err != nil {
			return err
		}
		row, err := q.ClaimNextWorkItem(ctx, db.ClaimNextWorkItemParams{
			Now:           now,
			RunnerID:      runnerID,
			AnyCapability: caps == nil,
			Capabilities:  caps,
			LeaseUntil:    leaseUntil,
		})
		if IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		claimed, found = fromRow(row), true
		return nil
	})
	if err == nil && !found {
		err = work.ErrNoWork
	}
	return claimed, err
}

func (s *WorkStore) Get(ctx context.Context, id string) (work.WorkItem, error) {
	row, err := db.New(s.pool).GetWorkItem(ctx, id)
	if IsNoRows(err) {
		return work.WorkItem{}, work.ErrNotFound
	}
	if err != nil {
		return work.WorkItem{}, err
	}
	return fromRow(row), nil
}

func (s *WorkStore) Update(ctx context.Context, id string, fn func(*work.WorkItem) error) error {
	return InTx(ctx, s.pool, func(q *db.Queries) error {
		row, err := q.GetWorkItemForUpdate(ctx, id)
		if IsNoRows(err) {
			return work.ErrNotFound
		}
		if err != nil {
			return err
		}
		item := fromRow(row)
		if err := fn(&item); err != nil {
			return err
		}
		return update(ctx, q, item)
	})
}

func (s *WorkStore) CompleteItem(ctx context.Context, workItemID, idempotencyKey string, output []byte, check func(*work.WorkItem) error) (work.Receipt, error) {
	var receipt work.Receipt
	err := InTx(ctx, s.pool, func(q *db.Queries) error {
		row, err := q.GetWorkItemForUpdate(ctx, workItemID)
		if IsNoRows(err) {
			return work.ErrNotFound
		}
		if err != nil {
			return err
		}
		// The row lock serializes publications of the same item, so the
		// replay check below cannot race with a concurrent insert.
		prev, err := q.GetWorkResult(ctx, db.GetWorkResultParams{WorkItemID: workItemID, IdempotencyKey: idempotencyKey})
		if err == nil {
			receipt = work.Receipt{WorkItemID: workItemID, ResultVersion: int(prev.ResultVersion), Replayed: true}
			return nil
		}
		if !IsNoRows(err) {
			return err
		}
		item := fromRow(row)
		if err := check(&item); err != nil {
			return err
		}
		version, err := q.InsertWorkResult(ctx, db.InsertWorkResultParams{WorkItemID: workItemID, IdempotencyKey: idempotencyKey, Output: output})
		if err != nil {
			return err
		}
		item.Status = work.ItemDone
		if err := update(ctx, q, item); err != nil {
			return err
		}
		receipt = work.Receipt{WorkItemID: workItemID, ResultVersion: int(version)}
		return nil
	})
	return receipt, err
}

// LatestOutput returns the newest stored result of an item.
func (s *WorkStore) LatestOutput(ctx context.Context, workItemID string) (json.RawMessage, error) {
	row, err := db.New(s.pool).LatestWorkResult(ctx, workItemID)
	if IsNoRows(err) {
		return nil, work.ErrNotFound
	}
	return row.Output, err
}

func update(ctx context.Context, q *db.Queries, item work.WorkItem) error {
	schema, err := json.Marshal(item.OutputSchema)
	if err != nil {
		return err
	}
	return q.UpdateWorkItem(ctx, db.UpdateWorkItemParams{
		ID:               item.ID,
		Status:           string(item.Status),
		RunnerID:         item.RunnerID,
		LeaseExpiresAt:   timePtr(item.LeaseExpiresAt),
		AvailableAt:      item.AvailableAt,
		InputGitCommit:   item.InputGitCommit,
		AttemptCount:     int32(item.AttemptCount),
		MaxAttempts:      int32(item.MaxAttempts),
		OutputSchema:     schema,
		AffinityRunnerID: item.AffinityRunnerID,
		Capability:       item.Capability,
		CancelRequested:  item.CancelRequested,
		Payload:          item.Payload,
	})
}

func fromRow(row db.WorkItem) work.WorkItem {
	item := work.WorkItem{
		ID:               row.ID,
		PhaseStepID:      row.PhaseStepID,
		Kind:             row.Kind,
		Status:           work.ItemStatus(row.Status),
		RunnerID:         row.RunnerID,
		AvailableAt:      row.AvailableAt,
		InputGitCommit:   row.InputGitCommit,
		AttemptCount:     int(row.AttemptCount),
		MaxAttempts:      int(row.MaxAttempts),
		AffinityRunnerID: row.AffinityRunnerID,
		Capability:       row.Capability,
		CancelRequested:  row.CancelRequested,
		Payload:          row.Payload,
	}
	if row.LeaseExpiresAt != nil {
		item.LeaseExpiresAt = *row.LeaseExpiresAt
	}
	_ = json.Unmarshal(row.OutputSchema, &item.OutputSchema)
	return item
}

func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func mustSub(fsys fs.FS, dir string) fs.FS {
	sub, err := fs.Sub(fsys, dir)
	if err != nil {
		panic(err)
	}
	return sub
}
