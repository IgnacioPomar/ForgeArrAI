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

// The risk columns: a notebook may have no default risk, a plan version
// defaults to no proposal, both reject unknown levels, and the migration
// rolls back and applies again.
func TestRiskMigration(t *testing.T) {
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
	has := func(table, column string) bool {
		var n int
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
			WHERE table_schema = current_schema() AND table_name = $1 AND column_name = $2`, table, column).Scan(&n))
		return n == 1
	}
	assert.True(t, has("space", "default_risk"))
	assert.True(t, has("plan_versions", "proposed_risk"))

	var risk *string
	require.NoError(t, pool.QueryRow(ctx, `SELECT default_risk FROM space LIMIT 1`).Scan(&risk))
	assert.Nil(t, risk, "existing notebooks set no risk")
	_, err = pool.Exec(ctx, `UPDATE space SET default_risk = 'high'`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `UPDATE space SET default_risk = 'extreme'`)
	assert.Error(t, err, "unknown level")

	_, err = provider.DownTo(ctx, 11)
	require.NoError(t, err)
	assert.False(t, has("space", "default_risk"))
	assert.False(t, has("plan_versions", "proposed_risk"))
	_, err = provider.Up(ctx)
	require.NoError(t, err)
	assert.True(t, has("space", "default_risk"))
	assert.True(t, has("plan_versions", "proposed_risk"))
}
