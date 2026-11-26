package store

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// implementation_reports gets the Task a report is about, the final report of
// a run stays one per run, and task-reporter@1 is seeded as a published skill.
// The migration rolls back and applies again.
func TestTaskReportsMigration(t *testing.T) {
	ctx, pool, provider := openIdeaBranchesSchema(t)

	count := func(query string) int {
		var n int
		require.NoError(t, pool.QueryRow(ctx, query).Scan(&n))
		return n
	}
	column := `SELECT count(*) FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = 'implementation_reports' AND column_name = 'task_id'`
	indexes := `SELECT count(*) FROM pg_indexes WHERE schemaname = current_schema()
		AND indexname IN ('implementation_reports_run', 'implementation_reports_task')`
	runKey := `SELECT count(*) FROM pg_constraint c JOIN pg_namespace n ON n.oid = c.connamespace
		WHERE n.nspname = current_schema() AND c.conname = 'implementation_reports_run_id_key'`
	skill := `SELECT count(*) FROM skill_versions v JOIN skill_blobs b ON b.sha256 = v.sha256
		WHERE v.key = 'task-reporter' AND v.version = 1 AND v.status = 'published' AND b.name = 'task-reporter@1'`

	assert.Equal(t, 1, count(column))
	assert.Equal(t, 2, count(indexes))
	assert.Equal(t, 0, count(runKey))
	assert.Equal(t, 1, count(skill))

	_, err := provider.DownTo(ctx, 35)
	require.NoError(t, err)
	assert.Equal(t, 0, count(column))
	assert.Equal(t, 0, count(indexes))
	assert.Equal(t, 1, count(runKey))
	assert.Equal(t, 0, count(skill))
	assert.Equal(t, 0, count(`SELECT count(*) FROM skills WHERE key = 'task-reporter'`))

	_, err = provider.Up(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, count(column))
	assert.Equal(t, 2, count(indexes))
	assert.Equal(t, 1, count(skill))
}
