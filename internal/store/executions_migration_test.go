package store

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func columnExists(t *testing.T, table, column string, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}) bool {
	t.Helper()
	var n int
	require.NoError(t, q.QueryRow(context.Background(), `SELECT count(*) FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = $1 AND column_name = $2`, table, column).Scan(&n))
	return n == 1
}

// The objects the migration renames, as old name, new name.
var (
	executionIndexes = [][2]string{
		{"tasks_pkey", "executions_pkey"},
		{"runs_task", "runs_execution"},
		{"idea_branches_task", "idea_branches_execution"},
		{"unit_branches_task_unit", "unit_branches_execution_unit"},
		{"task_urgent_skips_pkey", "execution_urgent_skips_pkey"},
		{"task_urgent_skips_task", "execution_urgent_skips_execution"},
		{"task_urgent_skips_id_seq", "execution_urgent_skips_id_seq"},
		{"step_attempts_task", "step_attempts_execution"},
		{"llm_calls_task", "llm_calls_execution"},
		{"command_runs_task", "command_runs_execution"},
	}
	executionConstraints = [][2]string{
		{"unit_budget_events_task_id_fkey", "unit_budget_events_execution_id_fkey"},
	}
	// Table, old column, new column.
	executionColumns = [][3]string{
		{"runs", "task_id", "execution_id"},
		{"idea_branches", "task_id", "execution_id"},
		{"unit_branches", "task_id", "execution_id"},
		{"merge_reports", "task_id", "execution_id"},
		{"execution_urgent_skips", "task_id", "execution_id"},
		{"unit_budget_events", "task_id", "execution_id"},
		{"step_attempts", "task_id", "execution_id"},
		{"llm_calls", "task_id", "execution_id"},
		{"command_runs", "task_id", "execution_id"},
		{"ideas", "execution_task_id", "execution_id"},
	}
)

// relationsNamed returns how many relations (tables, indexes, sequences) of
// the schema have the name.
func relationsNamed(t *testing.T, pool *pgxpool.Pool, name string) int {
	t.Helper()
	var n int
	require.NoError(t, pool.QueryRow(context.Background(), `SELECT count(*) FROM pg_class
		WHERE relname = $1 AND relnamespace = current_schema()::regnamespace`, name).Scan(&n))
	return n
}

// constraintsNamed returns how many constraints of the schema have the name.
func constraintsNamed(t *testing.T, pool *pgxpool.Pool, name string) int {
	t.Helper()
	var n int
	require.NoError(t, pool.QueryRow(context.Background(), `SELECT count(*) FROM pg_constraint
		WHERE conname = $1 AND connamespace = current_schema()::regnamespace`, name).Scan(&n))
	return n
}

// taskNamed lists the relations and constraints of the schema whose name has
// "task" in it.
func taskNamed(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT relname FROM pg_class WHERE relname ILIKE '%task%' AND relnamespace = current_schema()::regnamespace
		UNION ALL SELECT conname FROM pg_constraint WHERE conname ILIKE '%task%' AND connamespace = current_schema()::regnamespace
		ORDER BY 1`)
	require.NoError(t, err)
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	return names
}

// checkExecutionNames asserts that the renamed objects have the names of the
// new schema (renamed) or of the old one (not renamed), and only those.
func checkExecutionNames(t *testing.T, pool *pgxpool.Pool, renamed bool) {
	t.Helper()
	pick := func(p [2]string) (want, gone string) {
		if renamed {
			return p[1], p[0]
		}
		return p[0], p[1]
	}
	for _, p := range executionIndexes {
		want, gone := pick(p)
		assert.Equal(t, 1, relationsNamed(t, pool, want), want)
		assert.Equal(t, 0, relationsNamed(t, pool, gone), gone)
	}
	for _, p := range executionConstraints {
		want, gone := pick(p)
		assert.Equal(t, 1, constraintsNamed(t, pool, want), want)
		assert.Equal(t, 0, constraintsNamed(t, pool, gone), gone)
	}
	// The primary keys are constraints as well as indexes.
	for _, p := range [][2]string{{"tasks_pkey", "executions_pkey"}, {"task_urgent_skips_pkey", "execution_urgent_skips_pkey"}} {
		want, gone := pick(p)
		assert.Equal(t, 1, constraintsNamed(t, pool, want), want)
		assert.Equal(t, 0, constraintsNamed(t, pool, gone), gone)
	}
	for _, c := range executionColumns {
		table, want, gone := c[0], c[1], c[2]
		if renamed {
			want, gone = gone, want
		} else if table == "execution_urgent_skips" {
			table = "task_urgent_skips"
		}
		assert.True(t, columnExists(t, table, want, pool), table+"."+want)
		assert.False(t, columnExists(t, table, gone, pool), table+"."+gone)
	}
}

// The tasks of the circuit become executions: the rows, their JSON documents
// and the links of other tables survive the rename both ways.
func TestExecutionsMigration(t *testing.T) {
	ctx, pool, provider := openIdeaBranchesSchema(t)

	_, err := provider.DownTo(ctx, 29)
	require.NoError(t, err)
	assert.True(t, tableExists(t, ctx, pool, "tasks"))
	assert.False(t, tableExists(t, ctx, pool, "executions"))
	for _, sql := range []string{
		`UPDATE ideas SET execution_task_id = 'T-1' WHERE id = 'I-1'`,
		`INSERT INTO work_items (id, kind, status, available_at, output_schema) VALUES ('W-1', 'plan', 'LEASED', now(), '{}')`,
		`INSERT INTO tasks (id, idea_id, req, view, executions, created_at, updated_at)
			VALUES ('T-1', 'I-1', '{"a":1}', '{"b":2}', '[{"c":3}]', now(), now())`,
		`INSERT INTO unit_budget_events (task_id, seq, unit_id, kind, payload, created_at) VALUES ('T-1', 1, 'a', 'threshold', '{}', now())`,
		`INSERT INTO task_urgent_skips (task_id, enabled) VALUES ('T-1', true)`,
		`INSERT INTO llm_calls (task_id, work_item_id, lease_attempt, phase, role, status, started_at)
			VALUES ('T-1', 'W-1', 1, 'plan', 'planner', 'running', now())`,
	} {
		_, err = pool.Exec(ctx, sql)
		require.NoError(t, err, sql)
	}

	_, err = provider.UpTo(ctx, 30)
	require.NoError(t, err)
	assert.False(t, tableExists(t, ctx, pool, "tasks"))
	assert.False(t, tableExists(t, ctx, pool, "task_urgent_skips"))
	assert.True(t, tableExists(t, ctx, pool, "execution_urgent_skips"))
	var req, view, attempts, idea string
	require.NoError(t, pool.QueryRow(ctx, `SELECT req::text, view::text, attempts::text FROM executions WHERE id = 'T-1'`).Scan(&req, &view, &attempts))
	assert.JSONEq(t, `{"a":1}`, req)
	assert.JSONEq(t, `{"b":2}`, view)
	assert.JSONEq(t, `[{"c":3}]`, attempts)
	require.NoError(t, pool.QueryRow(ctx, `SELECT execution_id FROM ideas WHERE id = 'I-1'`).Scan(&idea))
	assert.Equal(t, "T-1", idea)
	checkExecutionNames(t, pool, true)
	assert.Empty(t, taskNamed(t, pool), "no relation or constraint keeps \"task\" in its name")
	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM unit_budget_events b JOIN executions e ON e.id = b.execution_id`).Scan(&n))
	assert.Equal(t, 1, n, "the budget events still point to their execution")
	_, err = pool.Exec(ctx, `INSERT INTO unit_budget_events (execution_id, seq, unit_id, kind, payload, created_at) VALUES ('T-none', 1, 'a', 'threshold', '{}', now())`)
	assert.Error(t, err, "the foreign key survives the rename")
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM llm_calls WHERE execution_id = 'T-1'`).Scan(&n))
	assert.Equal(t, 1, n)

	// It rolls back with the data and applies again.
	_, err = provider.DownTo(ctx, 29)
	require.NoError(t, err)
	checkExecutionNames(t, pool, false)
	require.NoError(t, pool.QueryRow(ctx, `SELECT execution_task_id FROM ideas WHERE id = 'I-1'`).Scan(&idea))
	assert.Equal(t, "T-1", idea)
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM llm_calls WHERE task_id = 'T-1'`).Scan(&n))
	assert.Equal(t, 1, n)
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM unit_budget_events WHERE task_id = 'T-1'`).Scan(&n))
	assert.Equal(t, 1, n)
	require.NoError(t, pool.QueryRow(ctx, `SELECT executions::text FROM tasks WHERE id = 'T-1'`).Scan(&attempts))
	assert.JSONEq(t, `[{"c":3}]`, attempts)
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM task_urgent_skips WHERE task_id = 'T-1'`).Scan(&n))
	assert.Equal(t, 1, n)
	_, err = provider.UpTo(ctx, 30)
	require.NoError(t, err)
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM executions`).Scan(&n))
	assert.Equal(t, 1, n)
	checkExecutionNames(t, pool, true)
}
