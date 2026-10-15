package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/store/db"
	"dor/pkg/contracts"
)

// The seed policy is version 1 and published, published versions are
// immutable, there is one draft at most, and the migration rolls back and
// applies again.
func TestSelectionPolicyMigration(t *testing.T) {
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
			WHERE table_schema = current_schema() AND table_name IN ('selection_policies', 'selection_policy_versions')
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
	all := []string{"selection_policies", "selection_policy_versions"}
	assert.Equal(t, all, tables())

	q := db.New(pool)
	t.Run("seed is the published version 1", func(t *testing.T) {
		v, err := q.LatestPublishedSelectionPolicy(ctx)
		require.NoError(t, err)
		assert.EqualValues(t, 1, v.Version)
		assert.NotNil(t, v.PublishedAt)
		var p contracts.SelectionPolicy
		require.NoError(t, json.Unmarshal(v.PolicyJson, &p))
		require.Len(t, p.Bands, 4)
		assert.Equal(t, "claude-haiku-5-5", p.Bands[0].Model)
		assert.Equal(t, "claude-opus-5-5", p.Bands[3].Model)
		assert.True(t, p.Exceptions.RequireApproval)
		assert.ElementsMatch(t, []string{"independent_review", "negative_tests", "failure_recovery"}, p.Risk["R3"].RequiredChecks)
		assert.True(t, p.Budget.Enforce)
		assert.Equal(t, contracts.LegacyRequireScoring, p.Legacy)
	})

	t.Run("published versions are immutable, one draft at most", func(t *testing.T) {
		_, err := pool.Exec(ctx, `UPDATE selection_policy_versions SET policy_json = '{}' WHERE version = 1`)
		assert.Error(t, err)
		_, err = pool.Exec(ctx, `DELETE FROM selection_policy_versions WHERE version = 1`)
		assert.Error(t, err)

		now := time.Now().UTC()
		require.NoError(t, q.InsertSelectionPolicyVersion(ctx, db.InsertSelectionPolicyVersionParams{
			Version: 2, Status: "draft", PolicyJson: []byte(`{}`), CreatedAt: now,
		}))
		require.NoError(t, q.UpdateSelectionPolicyDraft(ctx, db.UpdateSelectionPolicyDraftParams{
			Version: 2, PolicyJson: []byte(`{"legacy":"run_as_planned"}`), CreatedBy: "ana",
		}))
		assert.Error(t, q.InsertSelectionPolicyVersion(ctx, db.InsertSelectionPolicyVersionParams{
			Version: 3, Status: "draft", PolicyJson: []byte(`{}`), CreatedAt: now,
		}))
		require.NoError(t, q.DeleteSelectionPolicyDraft(ctx))
	})

	_, err = provider.DownTo(ctx, 18)
	require.NoError(t, err)
	assert.Empty(t, tables())
	_, err = provider.Up(ctx)
	require.NoError(t, err)
	assert.Equal(t, all, tables())
	v, err := q.LatestPublishedSelectionPolicy(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 1, v.Version)
}
