package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The plan proposal columns default to empty, roll back and apply again.
func TestPlanProposalsMigration(t *testing.T) {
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
	columns := func() map[string]string {
		rows, err := pool.Query(ctx, `SELECT column_name, column_default FROM information_schema.columns
			WHERE table_schema = current_schema() AND table_name = 'plan_versions' AND column_name IN ('proposed_title', 'proposed_branch') AND is_nullable = 'NO'`)
		require.NoError(t, err)
		defer rows.Close()
		got := map[string]string{}
		for rows.Next() {
			var name, def string
			require.NoError(t, rows.Scan(&name, &def))
			got[name] = def
		}
		require.NoError(t, rows.Err())
		return got
	}
	want := map[string]string{"proposed_title": "''::text", "proposed_branch": "''::text"}
	assert.Equal(t, want, columns())
	_, err = provider.DownTo(ctx, 8)
	require.NoError(t, err)
	assert.Empty(t, columns())
	_, err = provider.Up(ctx)
	require.NoError(t, err)
	assert.Equal(t, want, columns())
}
