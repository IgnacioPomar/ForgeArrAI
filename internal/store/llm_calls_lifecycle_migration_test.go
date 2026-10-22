package store

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/store/db"
)

func runningCall(lease int32) db.InsertRunningLLMCallParams {
	now := time.Now().UTC().Add(-time.Minute)
	return db.InsertRunningLLMCallParams{
		StoryID: traceString("I-1"), ExecutionID: "T-1", WorkItemID: "W-1", LeaseAttempt: lease, Phase: "plan", Role: "planner",
		Provider: "claude", Model: "m", StartedAt: now, CreatedAt: now, PromptRef: "planner@2",
		SourceRef: json.RawMessage(`{"kind":"plan","version":1,"sent":true}`),
	}
}

// A call is registered running at lease time, before its run exists, and the
// same row is closed with the result. A closed call is never reopened and the
// calls left running by earlier attempts are closed in bulk.
func TestLLMCallsLifecycleMigration(t *testing.T) {
	ctx, pool, provider := openIdeaBranchesSchema(t)
	q := db.New(pool)
	_, err := pool.Exec(ctx, `INSERT INTO prompt_blobs (sha256, name, content) VALUES ('p-trace', 'prompt', 'x')`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO work_items (id, kind, status, available_at, output_schema)
		VALUES ('W-1', 'plan', 'LEASED', now(), '{}')`)
	require.NoError(t, err)

	// Lease 1: running, without run; a resend keeps the same row.
	id, err := q.InsertRunningLLMCall(ctx, runningCall(1))
	require.NoError(t, err)
	again, err := q.InsertRunningLLMCall(ctx, runningCall(1))
	require.NoError(t, err)
	assert.Equal(t, id, again)
	calls, err := q.ListLLMCallsByStory(ctx, traceString("I-1"))
	require.NoError(t, err)
	require.Len(t, calls, 1)
	assert.Equal(t, "running", calls[0].Status)
	assert.Nil(t, calls[0].RunID)
	assert.Equal(t, "none", calls[0].PromptSent)
	assert.Equal(t, "planner@2", calls[0].PromptRef)

	// The result closes the same row and carries the invocation data.
	_, err = pool.Exec(ctx, `INSERT INTO runs (id, story_id, kind, round, work_item_id, status, provider,
		story_version, prompt_sha256, schema_sha256, input, created_at)
		VALUES ('R-1', 'I-1', 'plan', 1, 'W-1', 'succeeded', 'claude', 1, 'p-trace', 'p-trace', '{}', now())`)
	require.NoError(t, err)
	done := traceCall(1, "plan", "planner", 0.5, "")
	done.AgentSessionID = "sess-1"
	done.Resumed = true
	done.PromptSent = "delta"
	done.PreviousCallID = &id
	require.NoError(t, q.InsertLLMCall(ctx, done))
	calls, err = q.ListLLMCallsByStory(ctx, traceString("I-1"))
	require.NoError(t, err)
	require.Len(t, calls, 1)
	assert.Equal(t, id, calls[0].ID)
	assert.Equal(t, "succeeded", calls[0].Status)
	require.NotNil(t, calls[0].RunID)
	assert.Equal(t, "R-1", *calls[0].RunID)
	assert.Equal(t, "sess-1", calls[0].AgentSessionID)
	assert.True(t, calls[0].Resumed)
	assert.Equal(t, "delta", calls[0].PromptSent)
	assert.Equal(t, "planner@2", calls[0].PromptRef, "the reference of the lease survives the close")
	assert.JSONEq(t, `{"kind":"plan","version":1,"sent":true}`, string(calls[0].SourceRef))
	require.NotNil(t, calls[0].PreviousCallID)

	// Lease 3 runs; leases 2 and 3 are left running. Closing below 3 only
	// touches lease 2, and a closed call is not touched again.
	_, err = q.InsertRunningLLMCall(ctx, runningCall(2))
	require.NoError(t, err)
	_, err = q.InsertRunningLLMCall(ctx, runningCall(3))
	require.NoError(t, err)
	n, err := q.CloseRunningLLMCalls(ctx, db.CloseRunningLLMCallsParams{
		WorkItemID: "W-1", BelowAttempt: 3, Status: "failed", ErrorKind: "lease_lost", EndedAt: time.Now().UTC(),
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)
	n, err = q.CloseRunningLLMCalls(ctx, db.CloseRunningLLMCallsParams{
		WorkItemID: "W-1", BelowAttempt: 1000, Status: "cancelled", EndedAt: time.Now().UTC(),
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)
	calls, err = q.ListLLMCallsByStory(ctx, traceString("I-1"))
	require.NoError(t, err)
	require.Len(t, calls, 3)
	assert.Equal(t, "succeeded", calls[0].Status)
	assert.Equal(t, "failed", calls[1].Status)
	assert.Equal(t, "lease_lost", calls[1].ErrorKind)
	require.NotNil(t, calls[1].DurationMs)
	assert.Greater(t, *calls[1].DurationMs, int64(0))
	assert.Equal(t, "cancelled", calls[2].Status)

	// The calls without run are deleted with their idea, and the migration
	// rolls back and applies again.
	require.NoError(t, q.DeleteLLMCallsByStory(ctx, "I-1"))
	_, err = q.InsertRunningLLMCall(ctx, runningCall(4))
	require.NoError(t, err)
	_, err = provider.DownTo(ctx, 28)
	require.NoError(t, err)
	_, err = provider.Up(ctx)
	require.NoError(t, err)
}
