package store

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// task_selections gets a nullable parent_task_id without touching its rows;
// the migration rolls back and applies again.
func TestTaskSelectionsParentMigration(t *testing.T) {
	ctx, pool, provider := openIdeaBranchesSchema(t)

	hasColumn := func() bool {
		var n int
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
			WHERE table_schema = current_schema() AND table_name = 'task_selections' AND column_name = 'parent_task_id'
			AND data_type = 'text' AND is_nullable = 'YES'`).Scan(&n))
		return n == 1
	}
	assert.True(t, hasColumn())

	_, err := pool.Exec(ctx, `INSERT INTO skill_blobs (sha256, name, content) VALUES ('p-sel', 'prompt', 'x')`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO work_items (id, kind, status, available_at, output_schema)
		VALUES ('W-1', 'plan', 'DONE', now(), '{}')`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO runs (id, story_id, kind, round, work_item_id, status, provider,
		story_version, prompt_sha256, schema_sha256, input, created_at)
		VALUES ('R-1', 'I-1', 'plan', 1, 'W-1', 'succeeded', 'claude', 1, 'p-sel', 'p-sel', '{}', now())`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO plan_versions (story_id, version, run_id, status, summary, plan_md)
		VALUES ('I-1', 1, 'R-1', 'plan_ready', 's', 'p')`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO task_selections (story_id, plan_version, task_id, parent_task_id, selection, status)
		VALUES ('I-1', 1, 'leaf', 'parent', '{}', 'ready'), ('I-1', 1, 'plain', NULL, '{}', 'ready')`)
	require.NoError(t, err)

	_, err = provider.DownTo(ctx, 33)
	require.NoError(t, err)
	assert.False(t, hasColumn())
	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM task_selections`).Scan(&n))
	assert.Equal(t, 2, n, "the rows survive the rollback")

	_, err = provider.Up(ctx)
	require.NoError(t, err)
	assert.True(t, hasColumn())
}
