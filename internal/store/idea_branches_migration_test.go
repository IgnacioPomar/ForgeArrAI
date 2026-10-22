package store

import (
	"context"
	"crypto/rand"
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
)

func openIdeaBranchesSchema(t *testing.T) (context.Context, *pgxpool.Pool, *goose.Provider) {
	t.Helper()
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
	_, err = pool.Exec(ctx, `INSERT INTO stories (id, title, status, model, round_mode, max_rounds, space_id)
		VALUES ('I-1', 't', 'APPROVED', 'm', 'resume', 3, '01900000-0000-7000-8000-000000000001')`)
	require.NoError(t, err)
	return ctx, pool, provider
}

func tableExists(t *testing.T, ctx context.Context, pool *pgxpool.Pool, name string) bool {
	t.Helper()
	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables
		WHERE table_schema = current_schema() AND table_name = $1`, name).Scan(&n))
	return n == 1
}

// The tables of the branches per idea roll back and apply again.
func TestIdeaBranchesMigrationRollsBack(t *testing.T) {
	ctx, pool, provider := openIdeaBranchesSchema(t)
	tables := []string{"story_branches", "unit_branches", "integration_operations", "merge_reports", "story_cleanups", "execution_urgent_skips"}
	for _, name := range tables {
		assert.True(t, tableExists(t, ctx, pool, name), name)
	}
	_, err := provider.DownTo(ctx, 13)
	require.NoError(t, err)
	for _, name := range tables {
		assert.False(t, tableExists(t, ctx, pool, name), name)
	}
	_, err = provider.Up(ctx)
	require.NoError(t, err)
	for _, name := range tables {
		assert.True(t, tableExists(t, ctx, pool, name), name)
	}
}

// The constraints keep the model: unique names while the branch exists,
// one operation in flight per idea, idempotency keys, immutable reports.
func TestIdeaBranchesConstraints(t *testing.T) {
	ctx, pool, _ := openIdeaBranchesSchema(t)
	q := db.New(pool)
	now := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)

	branch := func(id string, gen int, name, status string) db.InsertStoryBranchParams {
		return db.InsertStoryBranchParams{ID: id, StoryID: "I-1", Generation: int32(gen), Name: name, Target: "main",
			BaseSha: "aaa", TipSha: "aaa", Status: status, CreatedAt: now}
	}
	require.NoError(t, q.InsertStoryBranch(ctx, branch("B-1", 1, "forge/x", "active")))
	// The same name or generation is refused while the branch exists…
	assert.Error(t, q.InsertStoryBranch(ctx, branch("B-2", 2, "forge/x", "active")))
	assert.Error(t, q.InsertStoryBranch(ctx, branch("B-3", 1, "forge/y", "active")))
	assert.Error(t, q.InsertStoryBranch(ctx, branch("B-4", 2, "forge/y", "bogus")))
	taken, err := q.StoryBranchNameTaken(ctx, "forge/x")
	require.NoError(t, err)
	assert.True(t, taken)
	// …and the name is free again once the branch is cleaned.
	require.NoError(t, q.SetStoryBranchStatus(ctx, db.SetStoryBranchStatusParams{ID: "B-1", Status: "cleaned", UpdatedAt: now}))
	taken, err = q.StoryBranchNameTaken(ctx, "forge/x")
	require.NoError(t, err)
	assert.False(t, taken)
	require.NoError(t, q.InsertStoryBranch(ctx, branch("B-5", 2, "forge/x", "active")))

	// The tip of the idea only advances from the tip expected.
	n, err := q.AdvanceStoryBranchTip(ctx, db.AdvanceStoryBranchTipParams{ID: "B-5", ExpectedTip: "zzz", NewTip: "bbb", UpdatedAt: now})
	require.NoError(t, err)
	assert.Zero(t, n)
	n, err = q.AdvanceStoryBranchTip(ctx, db.AdvanceStoryBranchTipParams{ID: "B-5", ExpectedTip: "aaa", NewTip: "bbb", UpdatedAt: now})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)

	// The lease is exclusive until it expires.
	lease := func(owner string, at time.Time) int64 {
		n, err := q.AcquireStoryBranchLease(ctx, db.AcquireStoryBranchLeaseParams{ID: "B-5", Owner: owner, ExpiresAt: &[]time.Time{at.Add(time.Minute)}[0], Now: at})
		require.NoError(t, err)
		return n
	}
	assert.EqualValues(t, 1, lease("a", now))
	assert.EqualValues(t, 0, lease("b", now.Add(30*time.Second)))
	assert.EqualValues(t, 1, lease("a", now.Add(30*time.Second)))
	assert.EqualValues(t, 1, lease("b", now.Add(2*time.Minute)))

	// One operation in flight per idea; a finished one lets the next start.
	op := func(id, key string) db.InsertIntegrationOperationParams {
		return db.InsertIntegrationOperationParams{ID: id, StoryID: "I-1", StoryBranchID: "B-5", Strategy: "merge_no_ff",
			Target: "main", StoryTip: "bbb", TargetTip: "aaa", Status: "preparing", IdempotencyKey: key, CreatedAt: now}
	}
	require.NoError(t, q.InsertIntegrationOperation(ctx, op("O-1", "k1")))
	assert.Error(t, q.InsertIntegrationOperation(ctx, op("O-2", "k2")))
	n, err = q.UpdateIntegrationOperation(ctx, db.UpdateIntegrationOperationParams{ID: "O-1", ExpectedRevision: 2, Status: "stale", UpdatedAt: now})
	require.NoError(t, err)
	assert.Zero(t, n, "a stale revision updates nothing")
	n, err = q.UpdateIntegrationOperation(ctx, db.UpdateIntegrationOperationParams{ID: "O-1", ExpectedRevision: 1, Status: "stale",
		Checkpoint: "candidate_created", UpdatedAt: now, CompletedAt: &now})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	got, err := q.GetIntegrationOperation(ctx, "O-1")
	require.NoError(t, err)
	assert.EqualValues(t, 2, got.Revision)
	assert.Error(t, q.InsertIntegrationOperation(ctx, op("O-3", "k1")), "the idempotency key is unique per idea")
	require.NoError(t, q.InsertIntegrationOperation(ctx, op("O-3", "k3")))

	// A report is provisional until it is finalized, then immutable; the
	// status and finalized_at always agree.
	rep := db.InsertMergeReportParams{ID: "R-1", StoryID: "I-1", Operation: "integration", OperationID: "O-3",
		Status: "provisional", Content: []byte(`{}`), CreatedAt: now}
	require.NoError(t, q.InsertMergeReport(ctx, rep))
	bad := rep
	bad.ID, bad.OperationID, bad.Status = "R-2", "O-9", "final"
	assert.Error(t, q.InsertMergeReport(ctx, bad), "a final report needs finalized_at")
	dup := rep
	dup.ID = "R-3"
	assert.Error(t, q.InsertMergeReport(ctx, dup), "one report per operation")
	n, err = q.UpdateProvisionalMergeReport(ctx, db.UpdateProvisionalMergeReportParams{ID: "R-1", Outcome: "running", Content: []byte(`{"a":1}`)})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	n, err = q.FinalizeMergeReport(ctx, db.FinalizeMergeReportParams{ID: "R-1", Outcome: "integrated", Content: []byte(`{"a":2}`), FinalizedAt: &now})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	n, err = q.FinalizeMergeReport(ctx, db.FinalizeMergeReportParams{ID: "R-1", Outcome: "failed", Content: []byte(`{"a":3}`), FinalizedAt: &now})
	require.NoError(t, err)
	assert.Zero(t, n, "a final report does not change")
	n, err = q.UpdateProvisionalMergeReport(ctx, db.UpdateProvisionalMergeReportParams{ID: "R-1", Outcome: "x", Content: []byte(`{}`)})
	require.NoError(t, err)
	assert.Zero(t, n)
	r, err := q.GetMergeReport(ctx, "R-1")
	require.NoError(t, err)
	assert.Equal(t, "integrated", r.Outcome)
	assert.JSONEq(t, `{"a":2}`, string(r.Content))

	// Cleanup state and the history of the urgent skip.
	require.NoError(t, q.UpsertStoryCleanup(ctx, db.UpsertStoryCleanupParams{StoryID: "I-1", State: "pending", UpdatedAt: now}))
	require.NoError(t, q.UpsertStoryCleanup(ctx, db.UpsertStoryCleanupParams{StoryID: "I-1", State: "done", UpdatedAt: now}))
	c, err := q.GetStoryCleanup(ctx, "I-1")
	require.NoError(t, err)
	assert.Equal(t, "done", c.State)
	assert.Error(t, q.UpsertStoryCleanup(ctx, db.UpsertStoryCleanupParams{StoryID: "I-1", State: "bogus", UpdatedAt: now}))
	require.NoError(t, q.InsertExecutionUrgentSkip(ctx, db.InsertExecutionUrgentSkipParams{ExecutionID: "T-1", Enabled: true, Actor: "api", CreatedAt: now}))
	require.NoError(t, q.InsertExecutionUrgentSkip(ctx, db.InsertExecutionUrgentSkipParams{ExecutionID: "T-1", Enabled: false, Actor: "api", CreatedAt: now}))
	skips, err := q.ListExecutionUrgentSkips(ctx, "T-1")
	require.NoError(t, err)
	require.Len(t, skips, 2)
	assert.True(t, skips[0].Enabled)
	assert.False(t, skips[1].Enabled)
}

// A transaction that holds an idea serializes its changes without blocking
// the rows that reference it: the circuit inserts the merge report of an
// operation of the idea while a request that holds the idea waits for the
// circuit. Two holders of the idea still wait for each other.
func TestHoldingAnIdeaDoesNotBlockItsReferences(t *testing.T) {
	ctx, pool, _ := openIdeaBranchesSchema(t)
	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = db.New(tx).GetStoryForUpdate(ctx, "I-1")
	require.NoError(t, err)

	quick, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	require.NoError(t, db.New(pool).InsertMergeReport(quick, db.InsertMergeReportParams{ID: "MR-IO-1", StoryID: "I-1", Operation: "integration",
		OperationID: "IO-1", Status: "provisional", Content: []byte(`{}`), CreatedAt: time.Now()}), "the reference is not blocked")

	held, cancelHeld := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancelHeld()
	other, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = other.Rollback(ctx) }()
	_, err = db.New(other).GetStoryForUpdate(held, "I-1")
	assert.Error(t, err, "another holder waits")
}

// The cleanup of an idea is requested once while it is pending, queued once,
// and ends only as the cleanup that was queued; a new request after it ended
// starts over.
func TestIdeaCleanupLifecycle(t *testing.T) {
	ctx, pool, _ := openIdeaBranchesSchema(t)
	q := db.New(pool)
	now := time.Now().UTC().Truncate(time.Microsecond)

	require.NoError(t, q.RequestStoryCleanup(ctx, db.RequestStoryCleanupParams{StoryID: "I-1", UpdatedAt: now}))
	require.NoError(t, q.WaitStoryCleanup(ctx, db.WaitStoryCleanupParams{StoryID: "I-1", Error: "waiting", UpdatedAt: now}))
	c, err := q.GetStoryCleanup(ctx, "I-1")
	require.NoError(t, err)
	assert.Equal(t, "pending", c.State)
	assert.Equal(t, "waiting", c.Error)

	rows, err := q.StartStoryCleanup(ctx, db.StartStoryCleanupParams{StoryID: "I-1", OperationID: "CL-I-1-1", RunnerID: "r1", UpdatedAt: now})
	require.NoError(t, err)
	assert.EqualValues(t, 1, rows)
	rows, err = q.StartStoryCleanup(ctx, db.StartStoryCleanupParams{StoryID: "I-1", OperationID: "CL-I-1-2", RunnerID: "r1", UpdatedAt: now})
	require.NoError(t, err)
	assert.EqualValues(t, 0, rows, "queued once")
	require.NoError(t, q.RequestStoryCleanup(ctx, db.RequestStoryCleanupParams{StoryID: "I-1", UpdatedAt: now}))
	c, err = q.GetStoryCleanupByOperation(ctx, "CL-I-1-1")
	require.NoError(t, err)
	assert.Equal(t, int32(1), c.Attempts)
	assert.Empty(t, c.Error)
	pending, err := q.ListPendingStoryCleanups(ctx)
	require.NoError(t, err)
	assert.Len(t, pending, 1)

	rows, err = q.FinishStoryCleanup(ctx, db.FinishStoryCleanupParams{StoryID: "I-1", OperationID: "CL-I-1-0", State: "done", UpdatedAt: now})
	require.NoError(t, err)
	assert.EqualValues(t, 0, rows, "only the cleanup queued ends it")
	rows, err = q.FinishStoryCleanup(ctx, db.FinishStoryCleanupParams{StoryID: "I-1", OperationID: "CL-I-1-1", State: "failed", Error: "boom", UpdatedAt: now})
	require.NoError(t, err)
	assert.EqualValues(t, 1, rows)

	require.NoError(t, q.RequestStoryCleanup(ctx, db.RequestStoryCleanupParams{StoryID: "I-1", UpdatedAt: now}))
	c, err = q.GetStoryCleanup(ctx, "I-1")
	require.NoError(t, err)
	assert.Equal(t, "pending", c.State)
	assert.Empty(t, c.OperationID, "requested again, it is queued anew")
	assert.Empty(t, c.Error)
	assert.Equal(t, int32(1), c.Attempts)
}
