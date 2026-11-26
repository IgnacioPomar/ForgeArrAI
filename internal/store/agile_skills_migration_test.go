package store

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The seeded skills get a new version in the agile vocabulary derived from
// the previous one, which stays untouched; the elaboration skill states what a
// complete story is; the migration rolls back and applies again.
func TestAgileSkillsMigration(t *testing.T) {
	ctx, pool, provider := openIdeaBranchesSchema(t)

	content := func(key string, version int) string {
		var c, sha string
		require.NoError(t, pool.QueryRow(ctx, `SELECT b.content, b.sha256 FROM skill_versions v JOIN skill_blobs b ON b.sha256 = v.sha256
			WHERE v.key = $1 AND v.version = $2 AND v.status = 'published'`, key, version).Scan(&c, &sha))
		sum := sha256.Sum256([]byte(c))
		assert.Equal(t, hex.EncodeToString(sum[:]), sha, "%s@%d is addressed by its hash", key, version)
		return c
	}
	old := regexp.MustCompile(`\b(ideas?|units?)\b|previous_units|idea_tip`)
	for _, s := range []struct {
		key       string
		prev, now int
	}{{"implementer", 1, 2}, {"implementer-fix", 1, 2}, {"adversary", 1, 2}, {"conflict-resolver", 2, 3}, {"idea-elaboration", 1, 2}} {
		before, after := content(s.key, s.prev), content(s.key, s.now)
		assert.NotEqual(t, before, after, s.key)
		assert.NotRegexp(t, old, after, "%s@%d has no old vocabulary", s.key, s.now)
	}
	impl := content("implementer", 2)
	for _, v := range []string{"{{task.index}}", "{{task.total}}", "{{task.title}}", "{{task.spec}}", "{{previous_tasks}}"} {
		assert.Contains(t, impl, v)
	}
	assert.Contains(t, content("implementer", 1), "{{unit.index}}", "the previous version is not touched")
	assert.Contains(t, content("idea-elaboration", 2), "acceptance criteria. It is a complete story")

	var schemaOld, schemaNew *string
	require.NoError(t, pool.QueryRow(ctx, `SELECT (SELECT schema_sha256 FROM skill_versions WHERE key = 'idea-elaboration' AND version = 1),
		(SELECT schema_sha256 FROM skill_versions WHERE key = 'idea-elaboration' AND version = 2)`).Scan(&schemaOld, &schemaNew))
	require.NotNil(t, schemaOld)
	assert.Equal(t, schemaOld, schemaNew, "the output schema is the same")

	_, err := provider.DownTo(ctx, 32)
	require.NoError(t, err)
	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM skill_versions WHERE (key, version) IN
		(('implementer', 2), ('implementer-fix', 2), ('adversary', 2), ('conflict-resolver', 3), ('idea-elaboration', 2))`).Scan(&n))
	assert.Zero(t, n)
	assert.Contains(t, content("implementer", 1), "{{unit.index}}")
	_, err = provider.Up(ctx)
	require.NoError(t, err)
	assert.Contains(t, content("implementer", 2), "{{task.index}}")
}
