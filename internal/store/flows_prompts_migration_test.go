package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/store/db"
	"dor/internal/workflowdef"
)

// The seed flow and prompts are valid for the engine, their addresses match
// their content, published versions are immutable, and the migration rolls
// back and applies again.
func TestFlowsPromptsMigration(t *testing.T) {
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

	tables := func() []string {
		rows, err := pool.Query(ctx, `SELECT table_name FROM information_schema.tables
			WHERE table_schema = current_schema() AND table_name IN ('workflows', 'workflow_versions', 'skills', 'skill_versions')
			ORDER BY table_name`)
		require.NoError(t, err)
		defer rows.Close()
		var got []string
		for rows.Next() {
			var name string
			require.NoError(t, rows.Scan(&name))
			got = append(got, name)
		}
		require.NoError(t, rows.Err())
		return got
	}
	all := []string{"skill_versions", "skills", "workflow_versions", "workflows"}
	assert.Equal(t, all, tables())

	q := db.New(pool)
	t.Run("seed prompts match their content", func(t *testing.T) {
		for _, ref := range []struct{ key, name string }{{"implementer", "implementer@1"}, {"implementer-fix", "implementer-fix@1"}} {
			v, err := q.GetSkillVersion(ctx, db.GetSkillVersionParams{Key: ref.key, Version: 1})
			require.NoError(t, err)
			assert.Equal(t, "published", v.Status)
			blob, err := q.GetSkillBlob(ctx, v.Sha256)
			require.NoError(t, err)
			assert.Equal(t, ref.name, blob.Name)
			sum := sha256.Sum256([]byte(blob.Content))
			assert.Equal(t, hex.EncodeToString(sum[:]), v.Sha256)
		}
	})

	t.Run("seed flow is valid and has tests", func(t *testing.T) {
		flow, err := q.GetGlobalDefaultWorkflow(ctx)
		require.NoError(t, err)
		assert.Equal(t, "Por defecto", flow.Name)
		assert.Nil(t, flow.SpaceID)
		version, err := q.LatestPublishedWorkflowVersion(ctx, flow.ID)
		require.NoError(t, err)
		def, err := workflowdef.Parse(version.DefinitionJson)
		require.NoError(t, err)
		require.NoError(t, workflowdef.Validate(def))
		assert.True(t, def.HasTests())
		assert.Nil(t, version.LayoutJson, "the seed has no layout: the editor lays it out")
		// Every prompt the flow names is a published version of this store.
		for _, s := range def.Task {
			if s.Prompt == "" {
				continue
			}
			key, n, err := workflowdef.ParseSkillRef(s.Prompt)
			require.NoError(t, err)
			_, err = q.GetSkillVersion(ctx, db.GetSkillVersionParams{Key: key, Version: int32(n)})
			require.NoError(t, err, s.Prompt)
		}
	})

	t.Run("seed flow v4 is the current version and v1 and v2 stay as history", func(t *testing.T) {
		flow, err := q.GetGlobalDefaultWorkflow(ctx)
		require.NoError(t, err)
		latest, err := q.LatestPublishedWorkflowVersion(ctx, flow.ID)
		require.NoError(t, err)
		assert.EqualValues(t, 3, latest.Version)
		def, err := workflowdef.Parse(latest.DefinitionJson)
		require.NoError(t, err)
		assert.Equal(t, workflowdef.SchemaVersionStoryBranch, def.SchemaVersion)
		assert.Equal(t, workflowdef.PolicyDevelopment, def.PolicyOf())
		require.NoError(t, workflowdef.ValidatePublishable(def))
		require.NotNil(t, def.Gates, "the seed writes its gates out")
		for _, gate := range workflowdef.GateNames {
			_, declared := def.GateOf(gate)
			assert.True(t, declared, gate)
		}
		for version, schema := range map[int32]int{1: workflowdef.SchemaVersionWorkflow, 2: workflowdef.SchemaVersionChecks} {
			old, err := q.GetWorkflowVersion(ctx, db.GetWorkflowVersionParams{WorkflowID: flow.ID, Version: version})
			require.NoError(t, err)
			oldDef, err := workflowdef.Parse(old.DefinitionJson)
			require.NoError(t, err)
			assert.Equal(t, schema, oldDef.SchemaVersion, "version %d", version)
		}
		v, err := q.GetSkillVersion(ctx, db.GetSkillVersionParams{Key: "adversary", Version: 1})
		require.NoError(t, err)
		assert.Equal(t, "published", v.Status)
	})

	t.Run("published versions are immutable, drafts change", func(t *testing.T) {
		flow, err := q.GetGlobalDefaultWorkflow(ctx)
		require.NoError(t, err)
		_, err = pool.Exec(ctx, `UPDATE workflow_versions SET definition_json = '{}' WHERE workflow_id = $1 AND version = 1`, flow.ID)
		assert.Error(t, err)
		_, err = pool.Exec(ctx, `DELETE FROM workflow_versions WHERE workflow_id = $1`, flow.ID)
		assert.Error(t, err)

		now := time.Now().UTC()
		require.NoError(t, q.InsertWorkflowVersion(ctx, db.InsertWorkflowVersionParams{
			WorkflowID: flow.ID, Version: 4, Status: "draft", DefinitionJson: []byte(`{}`), CreatedAt: now,
		}))
		require.NoError(t, q.UpdateWorkflowDraft(ctx, db.UpdateWorkflowDraftParams{
			WorkflowID: flow.ID, Version: 4, DefinitionJson: []byte(`{"schema_version":2}`),
		}))
		// One draft per flow.
		assert.Error(t, q.InsertWorkflowVersion(ctx, db.InsertWorkflowVersionParams{
			WorkflowID: flow.ID, Version: 5, Status: "draft", DefinitionJson: []byte(`{}`), CreatedAt: now,
		}))
	})

	t.Run("one global default flow and unique names per scope", func(t *testing.T) {
		now := time.Now().UTC()
		assert.Error(t, q.InsertWorkflow(ctx, db.InsertWorkflowParams{
			ID: "01900000-0000-7000-8000-0000000000f2", Name: "Otro", GlobalDefault: true, CreatedAt: now,
		}))
		assert.Error(t, q.InsertWorkflow(ctx, db.InsertWorkflowParams{
			ID: "01900000-0000-7000-8000-0000000000f3", Name: "POR DEFECTO", CreatedAt: now,
		}))
	})

	_, err = provider.DownTo(ctx, 10)
	require.NoError(t, err)
	assert.Empty(t, tables())
	assert.Empty(t, columnsOf(t, pool, "space", "default_workflow_id"))
	assert.Empty(t, columnsOf(t, pool, "stories", "workflow_id"))
	_, err = provider.Up(ctx)
	require.NoError(t, err)
	assert.Equal(t, all, tables())
	assert.NotEmpty(t, columnsOf(t, pool, "stories", "workflow_id"))
	flow, err := q.GetGlobalDefaultWorkflow(ctx)
	require.NoError(t, err)
	assert.Equal(t, "01900000-0000-7000-8000-0000000000f1", flow.ID)
}

// columnsOf returns the name of the column when it exists in table.
func columnsOf(t *testing.T, pool *pgxpool.Pool, table, column string) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT column_name FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = $1 AND column_name = $2`, table, column)
	require.NoError(t, err)
	defer rows.Close()
	var got []string
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		got = append(got, name)
	}
	require.NoError(t, rows.Err())
	return got
}
