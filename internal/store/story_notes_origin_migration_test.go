package store

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// story_notes gets the origin of each note; the redesign notes written before
// are marked as the platform's. The migration rolls back and applies again.
func TestStoryNotesOriginMigration(t *testing.T) {
	ctx, pool, provider := openIdeaBranchesSchema(t)

	_, err := provider.DownTo(ctx, 36)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO story_notes (story_id, round, position, text, request_key, created_at) VALUES
		('I-1', 1, 0, 'The implementing agent requested a redesign at unit 1/2 (x).', NULL, now()),
		('I-1', 1, 0, 'The implementing agent requested a redesign, I think', 'key', now()),
		('I-1', 1, 0, 'No new dependencies', NULL, now())`)
	require.NoError(t, err)

	_, err = provider.Up(ctx)
	require.NoError(t, err)
	rows, err := pool.Query(ctx, `SELECT origin FROM story_notes ORDER BY id`)
	require.NoError(t, err)
	var origins []string
	for rows.Next() {
		var o string
		require.NoError(t, rows.Scan(&o))
		origins = append(origins, o)
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, []string{"platform", "user", "user"}, origins)
	_, err = pool.Exec(ctx, `UPDATE story_notes SET origin = 'other'`)
	assert.Error(t, err)

	_, err = provider.DownTo(ctx, 36)
	require.NoError(t, err)
	var columns int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = 'story_notes' AND column_name = 'origin'`).Scan(&columns))
	assert.Zero(t, columns)
	_, err = provider.Up(ctx)
	require.NoError(t, err)
}
