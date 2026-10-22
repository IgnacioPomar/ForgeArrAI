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
)

// Ideas whose plan was already executed follow their task: delivered ones
// are archived on the date of the delivery.
func TestImplementationMigrationBackfillsIdeas(t *testing.T) {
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
	_, err = pool.Exec(ctx, "CREATE SCHEMA "+schema)
	require.NoError(t, err)
	provider, err := goose.NewProvider(goose.DialectPostgres, stdlib.OpenDBFromPool(pool), mustSub(migrations, "migrations"))
	require.NoError(t, err)
	_, err = provider.UpTo(ctx, 5)
	require.NoError(t, err)

	delivered := time.Date(2026, 9, 1, 10, 0, 0, 0, time.UTC)
	for _, row := range []struct{ idea, status, task, taskStatus string }{
		{"I-del", "APPROVED", "T-del", "DELIVERED"},
		{"I-green", "APPROVED", "T-green", "TESTS_GREEN"},
		{"I-run", "APPROVED", "T-run", "TESTING"},
		{"I-blk", "APPROVED", "T-blk", "BLOCKED_FAILURE"},
		{"I-plan", "PLAN_READY", "", ""},
	} {
		_, err = pool.Exec(ctx, `INSERT INTO ideas (id, title, status, model, round_mode, max_rounds, space_id, execution_task_id)
			VALUES ($1, 't', $2, 'm', 'resume', 3, '01900000-0000-7000-8000-000000000001', $3)`, row.idea, row.status, row.task)
		require.NoError(t, err)
		if row.task != "" {
			_, err = pool.Exec(ctx, `INSERT INTO tasks (id, idea_id, req, view, created_at, updated_at)
				VALUES ($1, $2, '{}', jsonb_build_object('status', $3::text, 'blocked_reason', 'implement failed'), $4, $4)`, row.task, row.idea, row.taskStatus, delivered)
			require.NoError(t, err)
		}
	}
	_, err = provider.Up(ctx)
	require.NoError(t, err)

	type state struct {
		status   string
		archived *time.Time
	}
	get := func(id string) state {
		var s state
		require.NoError(t, pool.QueryRow(ctx, `SELECT status, archived_at FROM stories WHERE id = $1`, id).Scan(&s.status, &s.archived))
		return s
	}
	for _, id := range []string{"I-del", "I-green"} {
		s := get(id)
		assert.Equal(t, "DELIVERED", s.status, id)
		require.NotNil(t, s.archived, id)
		assert.True(t, delivered.Equal(*s.archived), id)
	}
	assert.Equal(t, state{status: "IMPLEMENTING"}, get("I-run"))
	assert.Equal(t, state{status: "IMPLEMENTATION_FAILED"}, get("I-blk"))
	assert.Equal(t, state{status: "PLAN_READY"}, get("I-plan"))

	var def string
	require.NoError(t, pool.QueryRow(ctx, `SELECT pg_get_constraintdef(oid) FROM pg_constraint WHERE conname = 'runs_kind_check' AND connamespace = $1::regnamespace`, schema).Scan(&def))
	assert.Contains(t, def, "implementation")

	// The migration can be rolled back and applied again (later migrations
	// go first).
	_, err = provider.DownTo(ctx, 5)
	require.NoError(t, err)
	assert.Equal(t, "APPROVED", func() string {
		var s string
		require.NoError(t, pool.QueryRow(ctx, `SELECT status FROM ideas WHERE id = 'I-del'`).Scan(&s))
		return s
	}())
	_, err = provider.Up(ctx)
	require.NoError(t, err)
	assert.Equal(t, "DELIVERED", get("I-del").status)
}
