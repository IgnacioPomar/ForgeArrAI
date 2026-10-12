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

// The runner registry migration rolls back and applies again.
func TestRunnerRegistryMigrationDown(t *testing.T) {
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
	exists := func() bool {
		var ok bool
		require.NoError(t, pool.QueryRow(ctx, `SELECT to_regclass('runner_processes') IS NOT NULL`).Scan(&ok))
		return ok
	}
	require.True(t, exists())
	_, err = provider.DownTo(ctx, 6)
	require.NoError(t, err)
	assert.False(t, exists())
	_, err = provider.Up(ctx)
	require.NoError(t, err)
	assert.True(t, exists())
}
