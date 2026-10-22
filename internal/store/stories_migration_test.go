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
var storyTables = [][2]string{
	{"ideas", "stories"},
	{"idea_versions", "story_versions"},
	{"idea_notes", "story_notes"},
	{"idea_branches", "story_branches"},
	{"idea_cleanups", "story_cleanups"},
	{"idea_chats", "story_chats"},
	{"idea_chat_messages", "story_chat_messages"},
	{"idea_chat_drafts", "story_chat_drafts"},
}

// Indexes, sequences and constraints that change name, as old name, new name.
var storyRelations = [][2]string{
	{"ideas_pkey", "stories_pkey"},
	{"ideas_archived_status", "stories_archived_status"},
	{"ideas_flow", "stories_flow"},
	{"ideas_space", "stories_space"},
	{"idea_notes_id_seq", "story_notes_id_seq"},
	{"idea_notes_idea", "story_notes_story"},
	{"idea_notes_request", "story_notes_request"},
	{"idea_branches_name", "story_branches_name"},
	{"idea_branches_idea_id_generation_key", "story_branches_story_id_generation_key"},
	{"idea_cleanups_operation", "story_cleanups_operation"},
	{"idea_chats_idea_id_key", "story_chats_story_id_key"},
	{"idea_chat_messages_active", "story_chat_messages_active"},
	{"runs_idea", "runs_story"},
	{"runs_idea_id_request_key_key", "runs_story_id_request_key_key"},
	{"llm_calls_idea", "llm_calls_story"},
	{"llm_calls_idea_status", "llm_calls_story_status"},
	{"command_runs_idea", "command_runs_story"},
	{"merge_reports_idea", "merge_reports_story"},
	{"integration_operations_idea", "integration_operations_story"},
	{"implementation_reports_idea", "implementation_reports_story"},
	{"unit_branches_idea_branch", "unit_branches_story_branch"},
	{"unit_budget_events_idea", "unit_budget_events_story"},
}

var storyConstraints = [][2]string{
	{"plan_versions_idea_id_fkey", "plan_versions_story_id_fkey"},
	{"unit_selections_idea_id_plan_version_fkey", "unit_selections_story_id_plan_version_fkey"},
	{"unit_selection_events_idea_id_plan_version_unit_id_fkey", "unit_selection_events_story_id_plan_version_unit_id_fkey"},
	{"unit_branches_idea_branch_id_fkey", "unit_branches_story_branch_id_fkey"},
	{"integration_operations_idea_id_fkey", "integration_operations_story_id_fkey"},
	{"integration_operations_idea_branch_id_fkey", "integration_operations_story_branch_id_fkey"},
	{"idea_chats_idea_id_fkey", "story_chats_story_id_fkey"},
	{"idea_chat_messages_chat_id_fkey", "story_chat_messages_chat_id_fkey"},
	{"ideas_round_mode_check", "stories_round_mode_check"},
	{"idea_branches_status_check", "story_branches_status_check"},
}

// Table, old column, new column.
var storyColumns = [][3]string{
	{"story_versions", "idea_id", "story_id"},
	{"story_notes", "idea_id", "story_id"},
	{"story_branches", "idea_id", "story_id"},
	{"story_cleanups", "idea_id", "story_id"},
	{"story_chats", "idea_id", "story_id"},
	{"runs", "idea_id", "story_id"},
	{"runs", "idea_version", "story_version"},
	{"plan_versions", "idea_id", "story_id"},
	{"questions", "idea_id", "story_id"},
	{"answers", "idea_id", "story_id"},
	{"reviews", "idea_id", "story_id"},
	{"findings", "idea_id", "story_id"},
	{"executions", "idea_id", "story_id"},
	{"implementation_reports", "idea_id", "story_id"},
	{"unit_selections", "idea_id", "story_id"},
	{"unit_selection_events", "idea_id", "story_id"},
	{"unit_budget_events", "idea_id", "story_id"},
	{"unit_branches", "idea_branch_id", "story_branch_id"},
	{"integration_operations", "idea_id", "story_id"},
	{"integration_operations", "idea_branch_id", "story_branch_id"},
	{"integration_operations", "idea_tip", "story_tip"},
	{"merge_reports", "idea_id", "story_id"},
	{"llm_calls", "idea_id", "story_id"},
	{"command_runs", "idea_id", "story_id"},
}

// ideaNamed lists the tables, indexes, sequences, constraints and columns of
// the schema that have "idea" in their name.
func ideaNamed(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT relname FROM pg_class WHERE relname ILIKE '%idea%' AND relnamespace = current_schema()::regnamespace
		UNION ALL SELECT conname FROM pg_constraint WHERE conname ILIKE '%idea%' AND connamespace = current_schema()::regnamespace
		UNION ALL SELECT table_name || '.' || column_name FROM information_schema.columns WHERE column_name ILIKE '%idea%' AND table_schema = current_schema()
		ORDER BY 1`)
	require.NoError(t, err)
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	return names
}

// checkStoryNames asserts that every renamed object has the name of the new
// schema (renamed) or of the old one (not renamed), and not the other.
func checkStoryNames(t *testing.T, pool *pgxpool.Pool, renamed bool) {
	t.Helper()
	pick := func(p [2]string) (want, gone string) {
		if renamed {
			return p[1], p[0]
		}
		return p[0], p[1]
	}
	for _, p := range storyTables {
		want, gone := pick(p)
		assert.Equal(t, 1, relationsNamed(t, pool, want), want)
		assert.Equal(t, 0, relationsNamed(t, pool, gone), gone)
	}
	for _, p := range storyRelations {
		want, gone := pick(p)
		assert.Equal(t, 1, relationsNamed(t, pool, want), want)
		assert.Equal(t, 0, relationsNamed(t, pool, gone), gone)
	}
	for _, p := range storyConstraints {
		want, gone := pick(p)
		assert.Equal(t, 1, constraintsNamed(t, pool, want), want)
		assert.Equal(t, 0, constraintsNamed(t, pool, gone), gone)
	}
	for _, c := range storyColumns {
		table, want, gone := c[0], c[2], c[1]
		if !renamed {
			table = tableBeforeStories(table)
			want, gone = gone, want
		}
		assert.True(t, columnExists(t, table, want, pool), table+"."+want)
		assert.False(t, columnExists(t, table, gone, pool), table+"."+gone)
	}
}

func tableBeforeStories(table string) string {
	for _, p := range storyTables {
		if p[1] == table {
			return p[0]
		}
	}
	return table
}

// The ideas become stories: the rows and the links of other tables survive
// the rename both ways, and no object keeps "idea" in its name.
func TestStoriesMigration(t *testing.T) {
	ctx, pool, provider := openIdeaBranchesSchema(t)
	seedTraceRun(t, ctx, pool)
	// The names this migration leaves are those of version 31: the next one
	// renames the units, prompts and flows.
	_, err := provider.DownTo(ctx, 31)
	require.NoError(t, err)
	checkStoryNames(t, pool, true)
	assert.Empty(t, ideaNamed(t, pool), "nothing keeps \"idea\" in its name")

	_, err = provider.DownTo(ctx, 30)
	require.NoError(t, err)
	checkStoryNames(t, pool, false)
	for _, sql := range []string{
		`INSERT INTO idea_versions (idea_id, version, body_md) VALUES ('I-1', 1, 'text')`,
		`INSERT INTO idea_notes (idea_id, round, text) VALUES ('I-1', 1, 'a note')`,
		`INSERT INTO plan_versions (idea_id, version, run_id, status, summary, plan_md) VALUES ('I-1', 1, 'R-1', 'needs_answers', 's', 'p')`,
		`INSERT INTO unit_selections (idea_id, plan_version, unit_id, selection, status) VALUES ('I-1', 1, 'a', '{}', 'ready')`,
		`INSERT INTO unit_selection_events (idea_id, plan_version, unit_id, kind, author, payload) VALUES ('I-1', 1, 'a', 'assessed', 'x', '{}')`,
		`INSERT INTO idea_branches (id, idea_id, generation, name, target, base_sha, tip_sha, status)
			VALUES ('IB-1', 'I-1', 1, 'forge/x', 'main', 'a', 'b', 'ready')`,
		`INSERT INTO unit_branches (id, idea_branch_id, execution_id, unit_id, name, base_sha, tip_sha, status)
			VALUES ('UB-1', 'IB-1', 'T-1', 'a', 'agent_1', 'a', 'b', 'active')`,
		`INSERT INTO executions (id, idea_id, req, view, attempts, created_at, updated_at) VALUES ('T-1', 'I-1', '{}', '{}', '[]', now(), now())`,
		`INSERT INTO llm_calls (idea_id, execution_id, work_item_id, lease_attempt, phase, role, status, started_at)
			VALUES ('I-1', 'T-1', 'W-1', 1, 'plan', 'planner', 'running', now())`,
	} {
		_, err = pool.Exec(ctx, sql)
		require.NoError(t, err, sql)
	}

	_, err = provider.UpTo(ctx, 31)
	require.NoError(t, err)
	checkStoryNames(t, pool, true)
	assert.Empty(t, ideaNamed(t, pool), "nothing keeps \"idea\" in its name")
	var n int
	for table, where := range map[string]string{
		"story_versions": "story_id = 'I-1'", "story_notes": "story_id = 'I-1'", "plan_versions": "story_id = 'I-1'",
		"unit_selections": "story_id = 'I-1'", "unit_selection_events": "story_id = 'I-1'", "story_branches": "story_id = 'I-1'",
		"unit_branches": "story_branch_id = 'IB-1'", "executions": "story_id = 'I-1'", "llm_calls": "story_id = 'I-1'",
	} {
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM `+table+` WHERE `+where).Scan(&n))
		assert.Equal(t, 1, n, table)
	}
	_, err = pool.Exec(ctx, `INSERT INTO story_versions (story_id, version, body_md) VALUES ('I-none', 1, 'x')`)
	assert.Error(t, err, "the foreign key to the story survives the rename")
	_, err = pool.Exec(ctx, `INSERT INTO story_notes (story_id, round, text) VALUES ('I-1', 1, 'another')`)
	require.NoError(t, err, "the sequence of the notes survives the rename")
	_, err = pool.Exec(ctx, `INSERT INTO story_branches (id, story_id, generation, name, target, base_sha, tip_sha, status)
		VALUES ('IB-2', 'I-1', 1, 'forge/y', 'main', 'a', 'b', 'ready')`)
	assert.Error(t, err, "the unique key (story, generation) survives the rename")

	// It rolls back with the data and applies again.
	_, err = provider.DownTo(ctx, 30)
	require.NoError(t, err)
	checkStoryNames(t, pool, false)
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM idea_notes WHERE idea_id = 'I-1'`).Scan(&n))
	assert.Equal(t, 2, n)
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM llm_calls WHERE idea_id = 'I-1'`).Scan(&n))
	assert.Equal(t, 1, n)
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM unit_branches WHERE idea_branch_id = 'IB-1'`).Scan(&n))
	assert.Equal(t, 1, n)
	_, err = provider.UpTo(ctx, 31)
	require.NoError(t, err)
	checkStoryNames(t, pool, true)
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM stories`).Scan(&n))
	assert.Equal(t, 1, n)
}
