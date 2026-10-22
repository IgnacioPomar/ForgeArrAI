package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/internal/store/db"
	"dor/pkg/contracts"
)

// The task store adds the new budget events of a task with it, once each,
// and only for a task that exists; the migration rolls back and applies
// again.
func TestUnitBudgetEventsMigrationAndSave(t *testing.T) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("DATABASE_URL not set")
	}
	ctx := context.Background()
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	schema := "test_" + hex.EncodeToString(b)
	pool, err := Open(ctx, url, schema)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		pool.Close()
	})
	require.NoError(t, Migrate(ctx, pool))

	now := time.Now().UTC().Truncate(time.Microsecond)
	q := db.New(pool)
	assert.Error(t, q.InsertTaskBudgetEvent(ctx, db.InsertTaskBudgetEventParams{ExecutionID: "T-missing", Seq: 1, TaskID: "a", Kind: "threshold", Payload: []byte(`{}`), CreatedAt: now}),
		"the task must exist")

	s := NewExecutionStore(pool)
	rec := circuit.Record{ID: "T-1", StoryID: "I-1", Req: json.RawMessage(`{}`), View: json.RawMessage(`{}`), Attempts: json.RawMessage(`[]`), CreatedAt: now, UpdatedAt: now,
		BudgetEvents: []contracts.TaskBudgetEvent{
			{Seq: 1, At: now, Task: "a", Kind: contracts.BudgetThreshold, Dimension: contracts.BudgetCost, Threshold: 0.5, SpentUSD: 1.6, LimitUSD: 3},
			{Seq: 2, At: now, Task: "a", Kind: contracts.BudgetPaused, Dimension: contracts.BudgetCost, SpentUSD: 3.1, LimitUSD: 3},
		}}
	require.NoError(t, s.Save(ctx, rec))
	rec.BudgetEvents = append(rec.BudgetEvents, contracts.TaskBudgetEvent{Seq: 3, At: now, Task: "a", Kind: contracts.BudgetExtended, ExtraUSD: 2, LimitUSD: 5, Author: "ana"})
	require.NoError(t, s.Save(ctx, rec), "saving an event again is harmless")
	rows, err := q.ListTaskBudgetEvents(ctx, "T-1")
	require.NoError(t, err)
	require.Len(t, rows, 3)
	assert.Equal(t, "I-1", rows[0].StoryID)
	assert.Equal(t, 0.5, rows[0].Threshold)
	assert.Equal(t, "paused", rows[1].Kind)
	assert.Equal(t, "ana", rows[2].Author)
	var e contracts.TaskBudgetEvent
	require.NoError(t, json.Unmarshal(rows[2].Payload, &e))
	assert.Equal(t, 2.0, e.ExtraUSD)

	rec.BudgetEvents = []contracts.TaskBudgetEvent{{Seq: 4, At: now, Task: "a", Kind: "bogus"}}
	require.Error(t, s.Save(ctx, rec), "an unknown kind")
	got, err := s.List(ctx)
	require.NoError(t, err)
	require.Len(t, got, 1, "the task was saved before, and the failed save rolled back")

	provider, err := goose.NewProvider(goose.DialectPostgres, stdlib.OpenDBFromPool(pool), mustSub(migrations, "migrations"))
	require.NoError(t, err)
	exists := func() bool {
		var n int
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables
			WHERE table_schema = current_schema() AND table_name = 'task_budget_events'`).Scan(&n))
		return n == 1
	}
	_, err = provider.DownTo(ctx, 23)
	require.NoError(t, err)
	assert.False(t, exists())
	_, err = provider.Up(ctx)
	require.NoError(t, err)
	assert.True(t, exists())
}
