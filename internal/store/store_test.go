package store_test

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/store"
	"dor/internal/store/storetest"
)

// Every table of the project, including the migration history, lives in the
// schema the pool is pinned to; nothing is created in public.
func TestTablesLiveInTheProjectSchema(t *testing.T) {
	pool := storetest.New(t)
	ctx := context.Background()
	var schema string
	require.NoError(t, pool.QueryRow(ctx, "SELECT current_schema()").Scan(&schema))
	assert.Equal(t, pool.Config().ConnConfig.RuntimeParams["search_path"], schema)

	// Other schemas of a shared database (other runs, demos) are not ours.
	rows, err := pool.Query(ctx, "SELECT schemaname FROM pg_tables WHERE tablename IN ('stories', 'work_items', 'goose_db_version') AND schemaname IN ($1, 'public')", schema)
	require.NoError(t, err)
	var schemas []string
	for rows.Next() {
		var s string
		require.NoError(t, rows.Scan(&s))
		schemas = append(schemas, s)
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, []string{schema, schema, schema}, schemas, "only in the project schema, never in public")
}

func TestOpenRejectsInvalidSchema(t *testing.T) {
	for _, name := range []string{"", "Forge", "a-b", "x; DROP TABLE y"} {
		_, err := store.Open(context.Background(), "postgres://unused", name)
		assert.Error(t, err, name)
	}
	if os.Getenv("DATABASE_URL") == "" {
		t.Skip("DATABASE_URL not set")
	}
}
