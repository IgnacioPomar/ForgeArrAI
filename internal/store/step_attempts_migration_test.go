package store

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/store/db"
)

// A step attempt belongs to an existing run and work item, a lease is one
// attempt, and the lines of the transcript may point to an attempt; the
// migration rolls back (dropping the column of the lines) and applies again.
func TestStepAttemptsMigration(t *testing.T) {
	ctx, pool, provider := openIdeaBranchesSchema(t)
	hasColumn := func() bool {
		var n int
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
			WHERE table_schema = current_schema() AND table_name = 'run_events' AND column_name = 'step_attempt_id'`).Scan(&n))
		return n == 1
	}
	assert.True(t, tableExists(t, ctx, pool, "step_attempts"))
	assert.True(t, hasColumn())

	q := db.New(pool)
	now := time.Now().UTC()
	_, err := q.InsertStepAttempt(ctx, db.InsertStepAttemptParams{
		RunID: "R-missing", ExecutionID: "T-1", StepID: "implement", WorkItemID: "W-missing", LeaseAttempt: 1, StartedAt: now,
	})
	assert.Error(t, err, "the run and the work item must exist")

	_, err = provider.DownTo(ctx, 24)
	require.NoError(t, err)
	assert.False(t, tableExists(t, ctx, pool, "step_attempts"))
	assert.False(t, hasColumn())
	_, err = provider.Up(ctx)
	require.NoError(t, err)
	assert.True(t, tableExists(t, ctx, pool, "step_attempts"))
	assert.True(t, hasColumn())
}
