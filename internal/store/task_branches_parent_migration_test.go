package store

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// task_branches gets parent_task_id and kind with defaults that keep the rows that
// exist as leaves without a parent. The migration rolls back and applies again.
func TestTaskBranchesParentMigration(t *testing.T) {
	ctx, pool, provider := openIdeaBranchesSchema(t)

	columns := func() int {
		var n int
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
			WHERE table_schema = current_schema() AND table_name = 'task_branches' AND column_name IN ('parent_task_id', 'kind')`).Scan(&n))
		return n
	}
	assert.Equal(t, 2, columns())

	_, err := provider.DownTo(ctx, 34)
	require.NoError(t, err)
	assert.Equal(t, 0, columns())

	_, err = provider.Up(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, columns())
}
