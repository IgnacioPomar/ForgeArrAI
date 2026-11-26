package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/store/db"
)

// A unit selection belongs to an existing plan version and an event to an
// existing selection; the migration rolls back and applies again.
func TestUnitSelectionsMigration(t *testing.T) {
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
	provider, err := goose.NewProvider(goose.DialectPostgres, stdlib.OpenDBFromPool(pool), mustSub(migrations, "migrations"))
	require.NoError(t, err)

	tables := func() []string {
		rows, err := pool.Query(ctx, `SELECT table_name FROM information_schema.tables
			WHERE table_schema = current_schema() AND table_name IN ('task_selections', 'task_selection_events')
			ORDER BY table_name`)
		require.NoError(t, err)
		defer rows.Close()
		var got []string
		for rows.Next() {
			var name string
			require.NoError(t, rows.Scan(&name))
			got = append(got, name)
		}
		require.NoError(t, rows.Err())
		return got
	}
	hasColumn := func() bool {
		var n int
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
			WHERE table_schema = current_schema() AND table_name = 'plan_versions' AND column_name = 'selection_policy_version'`).Scan(&n))
		return n == 1
	}
	all := []string{"task_selection_events", "task_selections"}
	assert.Equal(t, all, tables())
	assert.True(t, hasColumn(), "plan versions record the policy version they were assessed with")

	q := db.New(pool)
	now := time.Now().UTC()
	assert.Error(t, q.InsertTaskSelection(ctx, db.InsertTaskSelectionParams{
		StoryID: "I-missing", PlanVersion: 1, TaskID: "a", Selection: []byte(`{}`), Status: "ready", CreatedAt: now,
	}), "the plan version must exist")
	assert.Error(t, q.InsertTaskSelectionEvent(ctx, db.InsertTaskSelectionEventParams{
		StoryID: "I-missing", PlanVersion: 1, TaskID: "a", Kind: "assessed", Author: "planner", Payload: []byte(`{}`), CreatedAt: now,
	}), "the selection must exist")

	_, err = provider.DownTo(ctx, 22)
	require.NoError(t, err)
	assert.Empty(t, tables())
	assert.False(t, hasColumn())
	_, err = provider.Up(ctx)
	require.NoError(t, err)
	assert.Equal(t, all, tables())
	assert.True(t, hasColumn())
}
