package store

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5/pgxpool"

	"dor/internal/circuit"
	"dor/internal/store/db"
	"dor/pkg/contracts"
)

// ExecutionStore is the PostgreSQL circuit.Store.
type ExecutionStore struct {
	pool *pgxpool.Pool
}

func NewExecutionStore(pool *pgxpool.Pool) *ExecutionStore { return &ExecutionStore{pool: pool} }

var _ circuit.Store = (*ExecutionStore)(nil)

// Save upserts the task and adds its new budget events to
// unit_budget_events, in one transaction: the table never holds an event the
// task does not.
func (s *ExecutionStore) Save(ctx context.Context, rec circuit.Record) error {
	return InTx(ctx, s.pool, func(q *db.Queries) error {
		if err := q.UpsertExecution(ctx, db.UpsertExecutionParams{
			ID: rec.ID, StoryID: rec.StoryID, Req: rec.Req, View: rec.View, Attempts: rec.Attempts,
			CreatedAt: rec.CreatedAt, UpdatedAt: rec.UpdatedAt,
		}); err != nil {
			return err
		}
		for _, e := range rec.BudgetEvents {
			payload, err := json.Marshal(e)
			if err != nil {
				return err
			}
			if err := q.InsertTaskBudgetEvent(ctx, db.InsertTaskBudgetEventParams{
				ExecutionID: rec.ID, Seq: int32(e.Seq), StoryID: rec.StoryID, TaskID: e.Task, Kind: e.Kind, Dimension: e.Dimension,
				Threshold: e.Threshold, SpentUsd: e.SpentUSD, LimitUsd: e.LimitUSD, ElapsedMs: e.ElapsedMS, LimitMinutes: int32(e.LimitMinutes),
				Author: e.Author, Payload: payload, CreatedAt: e.At,
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *ExecutionStore) List(ctx context.Context) ([]circuit.Record, error) {
	rows, err := db.New(s.pool).ListExecutions(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]circuit.Record, 0, len(rows))
	for _, r := range rows {
		out = append(out, circuit.Record{ID: r.ID, StoryID: r.StoryID, Req: r.Req, View: r.View, Attempts: r.Attempts, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt})
	}
	return out, nil
}

// Views returns the units of the tasks that match the filter, for the
// calibration report; the rest of each view is not read.
func (s *ExecutionStore) Views(ctx context.Context, f contracts.CalibrationFilter) ([]contracts.ExecutionView, error) {
	rows, err := db.New(s.pool).ListExecutionTaskViews(ctx, db.ListExecutionTaskViewsParams{StoryID: f.StoryID, Since: f.Since})
	if err != nil {
		return nil, err
	}
	out := make([]contracts.ExecutionView, 0, len(rows))
	for _, r := range rows {
		var v contracts.ExecutionView
		if err := json.Unmarshal(r.View, &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}
