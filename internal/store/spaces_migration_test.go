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

// Ideas that existed before the notebooks move to Personal › Inbox.
func TestSpacesMigrationMovesExistingIdeasToInbox(t *testing.T) {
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
	_, err = provider.UpTo(ctx, 4)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO ideas (id, title, status, model, round_mode, max_rounds) VALUES ('I-old', 'old', 'DRAFT', 'm', 'resume', 3)`)
	require.NoError(t, err)
	_, err = provider.Up(ctx)
	require.NoError(t, err)

	var space, name, parent, typ string
	require.NoError(t, pool.QueryRow(ctx, `SELECT i.space_id, s.name, s.parent_id, s.type FROM stories i JOIN space s ON s.id = i.space_id WHERE i.id = 'I-old'`).Scan(&space, &name, &parent, &typ))
	assert.Equal(t, "Inbox", name)
	assert.Equal(t, "sandbox", typ)
	assert.Equal(t, "01900000-0000-7000-8000-000000000001", parent)
}
