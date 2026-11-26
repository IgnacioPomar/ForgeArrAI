package store

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Tables that change name, as old name, new name.
var taskTables = [][2]string{
	{"prompt_blobs", "skill_blobs"},
	{"prompt_templates", "skills"},
	{"prompt_versions", "skill_versions"},
	{"flows", "workflows"},
	{"flow_versions", "workflow_versions"},
	{"unit_branches", "task_branches"},
	{"unit_budget_events", "task_budget_events"},
	{"unit_selection_events", "task_selection_events"},
	{"unit_selections", "task_selections"},
}

// Indexes and sequences that change name, as old name, new name.
var taskRelations = [][2]string{
	{"unit_selection_events_id_seq", "task_selection_events_id_seq"},
	{"flows_pkey", "workflows_pkey"},
	{"flows_name", "workflows_name"},
	{"flows_global_default", "workflows_global_default"},
	{"flow_versions_pkey", "workflow_versions_pkey"},
	{"flow_versions_draft", "workflow_versions_draft"},
	{"prompt_blobs_pkey", "skill_blobs_pkey"},
	{"prompt_templates_pkey", "skills_pkey"},
	{"prompt_versions_pkey", "skill_versions_pkey"},
	{"prompt_versions_draft", "skill_versions_draft"},
	{"stories_flow", "stories_workflow"},
	{"unit_branches_pkey", "task_branches_pkey"},
	{"unit_branches_name", "task_branches_name"},
	{"unit_branches_story_branch", "task_branches_story_branch"},
	{"unit_branches_execution_unit", "task_branches_execution_task"},
	{"unit_budget_events_pkey", "task_budget_events_pkey"},
	{"unit_budget_events_story", "task_budget_events_story"},
	{"unit_selections_pkey", "task_selections_pkey"},
	{"unit_selection_events_pkey", "task_selection_events_pkey"},
	{"unit_selection_events_unit", "task_selection_events_task"},
}

var taskConstraints = [][2]string{
	{"flows_name_check", "workflows_name_check"},
	{"flows_space_id_fkey", "workflows_space_id_fkey"},
	{"flow_versions_flow_id_fkey", "workflow_versions_workflow_id_fkey"},
	{"flow_versions_status_check", "workflow_versions_status_check"},
	{"prompt_templates_key_check", "skills_key_check"},
	{"prompt_versions_key_fkey", "skill_versions_key_fkey"},
	{"prompt_versions_sha256_fkey", "skill_versions_sha256_fkey"},
	{"prompt_versions_status_check", "skill_versions_status_check"},
	{"stories_flow_id_fkey", "stories_workflow_id_fkey"},
	{"space_default_flow_id_fkey", "space_default_workflow_id_fkey"},
	{"space_elaboration_prompt_key_fkey", "space_elaboration_skill_key_fkey"},
	{"story_chats_prompt_sha256_fkey", "story_chats_skill_sha256_fkey"},
	{"story_chats_prompt_version_check", "story_chats_skill_version_check"},
	{"unit_branches_status_check", "task_branches_status_check"},
	{"unit_branches_story_branch_id_fkey", "task_branches_story_branch_id_fkey"},
	{"unit_budget_events_execution_id_fkey", "task_budget_events_execution_id_fkey"},
	{"unit_budget_events_kind_check", "task_budget_events_kind_check"},
	{"unit_selections_status_check", "task_selections_status_check"},
	{"unit_selections_story_id_plan_version_fkey", "task_selections_story_id_plan_version_fkey"},
	{"unit_selection_events_kind_check", "task_selection_events_kind_check"},
	{"unit_selection_events_story_id_plan_version_unit_id_fkey", "task_selection_events_story_id_plan_version_task_id_fkey"},
}

// Table (with its new name), old column, new column.
var taskColumns = [][3]string{
	{"command_runs", "unit_id", "task_id"},
	{"llm_calls", "unit_id", "task_id"},
	{"step_attempts", "unit_id", "task_id"},
	{"task_branches", "unit_id", "task_id"},
	{"task_budget_events", "unit_id", "task_id"},
	{"task_selection_events", "unit_id", "task_id"},
	{"task_selections", "unit_id", "task_id"},
	{"plan_versions", "units", "tasks"},
	{"workflow_versions", "flow_id", "workflow_id"},
	{"stories", "flow_id", "workflow_id"},
	{"space", "default_flow_id", "default_workflow_id"},
	{"space", "elaboration_prompt_key", "elaboration_skill_key"},
	{"story_chats", "prompt_key", "skill_key"},
	{"story_chats", "prompt_version", "skill_version"},
	{"story_chats", "prompt_sha256", "skill_sha256"},
}

// Columns that keep their name: they describe the prompt that was sent to a
// model, not the skill that produced it.
var promptColumns = [][2]string{
	{"llm_calls", "prompt_sha256"},
	{"llm_calls", "prompt_ref"},
	{"llm_calls", "prompt_sent"},
	{"runs", "prompt_sha256"},
}

// oldNamed lists what the schema still names after the units, prompts and
// flows (the pattern is a regular expression on the name).
func oldNamed(t *testing.T, pool *pgxpool.Pool, pattern string) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT relname FROM pg_class WHERE relname ~* $1 AND relnamespace = current_schema()::regnamespace
		UNION ALL SELECT conname FROM pg_constraint WHERE conname ~* $1 AND connamespace = current_schema()::regnamespace
		UNION ALL SELECT tgname FROM pg_trigger WHERE tgname ~* $1 AND NOT tgisinternal AND tgrelid::regclass::text = ANY (SELECT relname FROM pg_class WHERE relnamespace = current_schema()::regnamespace)
		UNION ALL SELECT table_name || '.' || column_name FROM information_schema.columns WHERE column_name ~* $1 AND table_schema = current_schema()
		ORDER BY 1`, pattern)
	require.NoError(t, err)
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	return names
}

// checkTaskNames asserts that every renamed object has the name of the new
// schema (renamed) or of the old one (not renamed), and not the other.
func checkTaskNames(t *testing.T, pool *pgxpool.Pool, renamed bool) {
	t.Helper()
	pick := func(p [2]string) (want, gone string) {
		if renamed {
			return p[1], p[0]
		}
		return p[0], p[1]
	}
	for _, p := range append(append([][2]string{}, taskTables...), taskRelations...) {
		want, gone := pick(p)
		assert.Equal(t, 1, relationsNamed(t, pool, want), want)
		assert.Equal(t, 0, relationsNamed(t, pool, gone), gone)
	}
	for _, p := range taskConstraints {
		want, gone := pick(p)
		assert.Equal(t, 1, constraintsNamed(t, pool, want), want)
		assert.Equal(t, 0, constraintsNamed(t, pool, gone), gone)
	}
	for _, c := range taskColumns {
		table, want, gone := c[0], c[2], c[1]
		if !renamed {
			table = tableBeforeTasks(table)
			want, gone = gone, want
		}
		assert.True(t, columnExists(t, table, want, pool), table+"."+want)
		assert.False(t, columnExists(t, table, gone, pool), table+"."+gone)
	}
	for _, c := range promptColumns {
		assert.True(t, columnExists(t, c[0], c[1], pool), c[0]+"."+c[1])
	}
}

func tableBeforeTasks(table string) string {
	for _, p := range taskTables {
		if p[1] == table {
			return p[0]
		}
	}
	return table
}

// The units become tasks, the prompts skills and the flows workflows: the rows
// and the links of other tables survive the rename both ways, published
// versions stay immutable and nothing keeps the old words in its name.
func TestTasksSkillsWorkflowsMigration(t *testing.T) {
	ctx, pool, provider := openIdeaBranchesSchema(t)
	checkTaskNames(t, pool, true)
	assert.Empty(t, oldNamed(t, pool, "unit"), "nothing keeps \"unit\" in its name")
	assert.Empty(t, oldNamed(t, pool, "prompt_(blobs|templates|versions|key|version)|^prompt_(blobs|templates|versions)|story_chats_prompt"), "the skills are not named prompts")
	assert.Empty(t, oldNamed(t, pool, "(^|[^k])flow"), "nothing is named flow but the workflows")
	seedTraceRun(t, ctx, pool)

	_, err := provider.DownTo(ctx, 31)
	require.NoError(t, err)
	checkTaskNames(t, pool, false)
	for _, sql := range []string{
		`INSERT INTO plan_versions (story_id, version, run_id, status, summary, plan_md, units) VALUES ('I-1', 1, 'R-1', 'needs_answers', 's', 'p', '[{"id":"a"}]')`,
		`INSERT INTO unit_selections (story_id, plan_version, unit_id, selection, status) VALUES ('I-1', 1, 'a', '{}', 'ready')`,
		`INSERT INTO unit_selection_events (story_id, plan_version, unit_id, kind, author, payload) VALUES ('I-1', 1, 'a', 'assessed', 'x', '{}')`,
		`INSERT INTO story_branches (id, story_id, generation, name, target, base_sha, tip_sha, status)
			VALUES ('IB-1', 'I-1', 1, 'forge/x', 'main', 'a', 'b', 'ready')`,
		`INSERT INTO executions (id, story_id, req, view, attempts, created_at, updated_at) VALUES ('T-1', 'I-1', '{}', '{}', '[]', now(), now())`,
		`INSERT INTO unit_branches (id, story_branch_id, execution_id, unit_id, name, base_sha, tip_sha, status)
			VALUES ('UB-1', 'IB-1', 'T-1', 'a', 'agent_1', 'a', 'b', 'active')`,
		`INSERT INTO unit_budget_events (execution_id, seq, story_id, unit_id, kind, payload, created_at) VALUES ('T-1', 1, 'I-1', 'a', 'threshold', '{}', now())`,
		`INSERT INTO llm_calls (story_id, execution_id, work_item_id, lease_attempt, phase, role, unit_id, status, started_at, prompt_sha256, prompt_ref)
			VALUES ('I-1', 'T-1', 'W-1', 1, 'implementation', 'executor', 'a', 'running', now(), 'p-trace', 'implementer@1')`,
		`INSERT INTO flows (id, name) VALUES ('01900000-0000-7000-8000-0000000000e1', 'Mine')`,
		`INSERT INTO flow_versions (flow_id, version, status, definition_json, published_at)
			VALUES ('01900000-0000-7000-8000-0000000000e1', 1, 'published', '{}', now())`,
		`INSERT INTO prompt_templates (key, name, role) VALUES ('mine', 'Mine', 'executor')`,
		`INSERT INTO prompt_versions (key, version, status, sha256, published_at) VALUES ('mine', 1, 'published', 'p-trace', now())`,
		`UPDATE stories SET flow_id = '01900000-0000-7000-8000-0000000000e1' WHERE id = 'I-1'`,
		`INSERT INTO story_chats (id, story_id, tool, model, prompt_key, prompt_version, prompt_sha256)
			VALUES ('01900000-0000-7000-8000-0000000000c1', 'I-1', 'claude', 'm', 'mine', 1, 'p-trace')`,
	} {
		_, err = pool.Exec(ctx, sql)
		require.NoError(t, err, sql)
	}

	_, err = provider.UpTo(ctx, 32)
	require.NoError(t, err)
	checkTaskNames(t, pool, true)
	assert.Empty(t, oldNamed(t, pool, "unit"), "nothing keeps \"unit\" in its name")
	var n int
	for table, where := range map[string]string{
		"plan_versions": "tasks = '[{\"id\":\"a\"}]'::jsonb", "task_selections": "task_id = 'a'", "task_selection_events": "task_id = 'a'",
		"task_branches": "task_id = 'a'", "task_budget_events": "task_id = 'a'", "llm_calls": "task_id = 'a' AND prompt_ref = 'implementer@1'",
		"workflows": "name = 'Mine'", "workflow_versions": "workflow_id = '01900000-0000-7000-8000-0000000000e1'",
		"skills": "key = 'mine'", "skill_versions": "key = 'mine' AND sha256 = 'p-trace'", "skill_blobs": "sha256 = 'p-trace'",
		"stories": "workflow_id = '01900000-0000-7000-8000-0000000000e1'", "story_chats": "skill_key = 'mine' AND skill_sha256 = 'p-trace'",
	} {
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM `+table+` WHERE `+where).Scan(&n))
		assert.Equal(t, 1, n, table)
	}

	// The links and the keys survive the rename.
	_, err = pool.Exec(ctx, `INSERT INTO task_selection_events (story_id, plan_version, task_id, kind, author, payload) VALUES ('I-1', 1, 'none', 'assessed', 'x', '{}')`)
	assert.Error(t, err, "the foreign key to the selection of the task survives")
	_, err = pool.Exec(ctx, `INSERT INTO task_selection_events (story_id, plan_version, task_id, kind, author, payload) VALUES ('I-1', 1, 'a', 'assessed', 'y', '{}')`)
	require.NoError(t, err, "the sequence of the events survives")
	_, err = pool.Exec(ctx, `INSERT INTO task_branches (id, story_branch_id, execution_id, task_id, name, base_sha, tip_sha, status)
		VALUES ('UB-2', 'IB-1', 'T-1', 'b', 'agent_1', 'a', 'b', 'active')`)
	assert.Error(t, err, "the unique name of a task branch survives")
	_, err = pool.Exec(ctx, `INSERT INTO skill_versions (key, version, status, sha256) VALUES ('nope', 1, 'draft', 'p-trace')`)
	assert.Error(t, err, "the foreign key to the skill survives")

	// The published versions are still immutable, under the new triggers.
	for _, trigger := range []string{"skill_versions_immutable", "workflow_versions_immutable"} {
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid WHERE t.tgname = $1 AND NOT t.tgisinternal AND c.relnamespace = current_schema()::regnamespace`, trigger).Scan(&n))
		assert.Equal(t, 1, n, trigger)
	}
	_, err = pool.Exec(ctx, `UPDATE skill_versions SET sha256 = 'p-trace' WHERE key = 'mine'`)
	assert.Error(t, err, "a published skill version does not change")
	_, err = pool.Exec(ctx, `DELETE FROM skill_versions WHERE key = 'mine'`)
	assert.Error(t, err)
	_, err = pool.Exec(ctx, `UPDATE workflow_versions SET definition_json = '{"a":1}' WHERE workflow_id = '01900000-0000-7000-8000-0000000000e1'`)
	assert.Error(t, err, "a published workflow version does not change")
	_, err = pool.Exec(ctx, `DELETE FROM workflow_versions WHERE workflow_id = '01900000-0000-7000-8000-0000000000e1'`)
	assert.Error(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO workflow_versions (workflow_id, version, status, definition_json) VALUES ('01900000-0000-7000-8000-0000000000e1', 2, 'draft', '{}')`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `UPDATE workflow_versions SET definition_json = '{"a":1}' WHERE workflow_id = '01900000-0000-7000-8000-0000000000e1' AND version = 2`)
	assert.NoError(t, err, "a draft does change")

	// It rolls back with the data and applies again.
	_, err = provider.DownTo(ctx, 31)
	require.NoError(t, err)
	checkTaskNames(t, pool, false)
	for table, where := range map[string]string{
		"unit_selections": "unit_id = 'a'", "unit_branches": "unit_id = 'a'", "flow_versions": "flow_id = '01900000-0000-7000-8000-0000000000e1' AND version = 1", "prompt_versions": "key = 'mine'",
		"llm_calls": "unit_id = 'a'", "plan_versions": "units = '[{\"id\":\"a\"}]'::jsonb",
	} {
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM `+table+` WHERE `+where).Scan(&n))
		assert.Equal(t, 1, n, table)
	}
	_, err = pool.Exec(ctx, `UPDATE prompt_versions SET sha256 = 'p-trace' WHERE key = 'mine'`)
	assert.Error(t, err, "the old trigger protects the published versions again")
	_, err = provider.Up(ctx)
	require.NoError(t, err)
	checkTaskNames(t, pool, true)
}

// The reporter is a role of the calls to a model. Rolling back the migration
// does not drop the calls of a role the old schema has not.
func TestLLMCallsReporterRole(t *testing.T) {
	ctx, pool, provider := openIdeaBranchesSchema(t)
	seedTraceRun(t, ctx, pool)
	insert := func(role, lease string) error {
		_, err := pool.Exec(ctx, `INSERT INTO llm_calls (story_id, work_item_id, lease_attempt, phase, role, status, started_at)
			VALUES ('I-1', 'W-1', `+lease+`, 'implementation', $1, 'running', now())`, role)
		return err
	}
	require.NoError(t, insert("executor", "1"))
	require.NoError(t, insert("reporter", "2"))
	assert.Error(t, insert("writer", "3"), "the roles stay a closed list")

	_, err := provider.DownTo(ctx, 31)
	assert.Error(t, err, "a reporter call has no role before the migration")
	_, err = pool.Exec(ctx, `DELETE FROM llm_calls WHERE role = 'reporter'`)
	require.NoError(t, err)
	_, err = provider.DownTo(ctx, 31)
	require.NoError(t, err)
	assert.Error(t, insert("reporter", "4"), "the role does not exist before the migration")
	_, err = provider.Up(ctx)
	require.NoError(t, err)
	require.NoError(t, insert("reporter", "5"))
}
