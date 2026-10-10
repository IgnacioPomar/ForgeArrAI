package store

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"

	"dor/internal/circuit"
	"dor/internal/store/db"
)

// TaskStore is the PostgreSQL circuit.Store.
type TaskStore struct {
	pool *pgxpool.Pool
}

func NewTaskStore(pool *pgxpool.Pool) *TaskStore { return &TaskStore{pool: pool} }

var _ circuit.Store = (*TaskStore)(nil)

func (s *TaskStore) Save(ctx context.Context, rec circuit.Record) error {
	return db.New(s.pool).UpsertTask(ctx, db.UpsertTaskParams{
		ID: rec.ID, IdeaID: rec.IdeaID, Req: rec.Req, View: rec.View, Executions: rec.Executions,
		CreatedAt: rec.CreatedAt, UpdatedAt: rec.UpdatedAt,
	})
}

func (s *TaskStore) List(ctx context.Context) ([]circuit.Record, error) {
	rows, err := db.New(s.pool).ListTasks(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]circuit.Record, 0, len(rows))
	for _, r := range rows {
		out = append(out, circuit.Record{ID: r.ID, IdeaID: r.IdeaID, Req: r.Req, View: r.View, Executions: r.Executions, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt})
	}
	return out, nil
}
