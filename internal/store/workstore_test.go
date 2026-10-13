package store_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/store"
	"dor/internal/store/storetest"
	"dor/internal/work"
)

var t0 = time.Date(2026, 10, 8, 10, 0, 0, 0, time.UTC)

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func setup(t *testing.T) (*work.Queue, *store.WorkStore, *clock) {
	pool := storetest.New(t)
	s := store.NewWorkStore(pool)
	c := &clock{now: t0}
	return work.New(s, c.Now, 30*time.Second), s, c
}

func item(id string) work.WorkItem {
	return work.WorkItem{
		ID: id, Kind: "plan", InputGitCommit: "c-" + id, MaxAttempts: 2,
		OutputSchema: work.Schema{Required: []string{"outcome"}, Properties: map[string]string{"outcome": "string"}},
		Payload:      json.RawMessage(`{"x":1}`),
	}
}

func TestPGClaimOrderAndRoundTrip(t *testing.T) {
	q, _, c := setup(t)
	ctx := context.Background()
	require.NoError(t, q.Enqueue(ctx, item("a")))
	c.Advance(time.Second)
	require.NoError(t, q.Enqueue(ctx, item("b")))
	assert.ErrorIs(t, q.Enqueue(ctx, item("a")), work.ErrDuplicate)

	lease, err := q.Claim(ctx, "r1")
	require.NoError(t, err)
	assert.Equal(t, "a", lease.WorkItemID)
	assert.Equal(t, 1, lease.Attempt)
	assert.Equal(t, "c-a", lease.InputGitCommit)
	assert.JSONEq(t, `{"x":1}`, string(lease.Payload))
	assert.Equal(t, c.Now().Add(30*time.Second), lease.ExpiresAt.UTC())

	got, err := q.Get(ctx, "a")
	require.NoError(t, err)
	assert.Equal(t, []string{"outcome"}, got.OutputSchema.Required)
}

func TestPGCapabilityFilter(t *testing.T) {
	q, _, _ := setup(t)
	ctx := context.Background()
	plan := item("plan")
	plan.Capability = "plan:claude"
	require.NoError(t, q.Enqueue(ctx, plan))

	_, err := q.ClaimFor(ctx, "tools-only", []string{"tool"})
	assert.ErrorIs(t, err, work.ErrNoWork)
	lease, err := q.ClaimFor(ctx, "planner", []string{"tool", "plan:claude"})
	require.NoError(t, err)
	assert.Equal(t, "plan", lease.WorkItemID)
}

func TestPGCapabilitySetFilter(t *testing.T) {
	q, _, _ := setup(t)
	ctx := context.Background()
	impl := item("impl")
	impl.Capability = work.Capabilities("implement:claude/a", "implement:claude/b")
	require.NoError(t, q.Enqueue(ctx, impl))

	_, err := q.ClaimFor(ctx, "only-a", []string{"implement:claude/a"})
	assert.ErrorIs(t, err, work.ErrNoWork)
	lease, err := q.ClaimFor(ctx, "both", []string{"implement:claude/b", "tool", "implement:claude/a"})
	require.NoError(t, err)
	assert.Equal(t, "impl", lease.WorkItemID)
}

func TestPGClaimIsExclusiveUnderConcurrency(t *testing.T) {
	q, _, _ := setup(t)
	ctx := context.Background()
	for _, id := range []string{"a", "b", "c"} {
		require.NoError(t, q.Enqueue(ctx, item(id)))
	}
	var mu sync.Mutex
	claimed := map[string]int{}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			lease, err := q.Claim(ctx, "r"+string(rune('0'+i)))
			if err == nil {
				mu.Lock()
				claimed[lease.WorkItemID]++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	assert.Equal(t, map[string]int{"a": 1, "b": 1, "c": 1}, claimed)
}

func TestPGCompleteIsIdempotentAndChecksLease(t *testing.T) {
	q, s, c := setup(t)
	ctx := context.Background()
	require.NoError(t, q.Enqueue(ctx, item("a")))
	lease, err := q.Claim(ctx, "r1")
	require.NoError(t, err)
	sub := work.ResultSubmission{WorkItemID: "a", RunnerID: "r1", Attempt: lease.Attempt, InputGitCommit: "c-a", IdempotencyKey: "k1", Output: json.RawMessage(`{"outcome":"ok"}`)}

	_, err = q.Complete(ctx, work.ResultSubmission{WorkItemID: "a", RunnerID: "r1", InputGitCommit: "c-a", IdempotencyKey: "bad", Output: json.RawMessage(`{"other":1}`)})
	assert.ErrorIs(t, err, work.ErrInvalidResult)

	var wg sync.WaitGroup
	receipts := make([]work.Receipt, 4)
	for i := range receipts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := q.Complete(ctx, sub)
			assert.NoError(t, err)
			receipts[i] = r
		}()
	}
	wg.Wait()
	replayed := 0
	for _, r := range receipts {
		assert.Equal(t, 1, r.ResultVersion)
		if r.Replayed {
			replayed++
		}
	}
	assert.Equal(t, 3, replayed, "one stored version, three replays")

	out, err := s.LatestOutput(ctx, "a")
	require.NoError(t, err)
	assert.JSONEq(t, `{"outcome":"ok"}`, string(out))

	// A replay still works after the lease ended.
	c.Advance(time.Hour)
	r, err := q.Complete(ctx, sub)
	require.NoError(t, err)
	assert.True(t, r.Replayed)
}

func TestPGExpiredLeaseRetriesThenFails(t *testing.T) {
	q, _, c := setup(t)
	ctx := context.Background()
	require.NoError(t, q.Enqueue(ctx, item("a")))
	first, err := q.Claim(ctx, "r1")
	require.NoError(t, err)
	c.Advance(31 * time.Second)

	second, err := q.Claim(ctx, "r2")
	require.NoError(t, err)
	assert.Equal(t, 2, second.Attempt)

	// The first attempt can no longer publish, even from the same runner.
	_, err = q.Complete(ctx, work.ResultSubmission{WorkItemID: "a", RunnerID: "r1", Attempt: first.Attempt, InputGitCommit: "c-a", IdempotencyKey: "k", Output: json.RawMessage(`{"outcome":"x"}`)})
	assert.ErrorIs(t, err, work.ErrLeaseNotHeld)

	c.Advance(31 * time.Second)
	_, err = q.Claim(ctx, "r3")
	assert.ErrorIs(t, err, work.ErrNoWork)
	got, err := q.Get(ctx, "a")
	require.NoError(t, err)
	assert.Equal(t, work.ItemFailed, got.Status)
}

func TestPGCancel(t *testing.T) {
	q, _, _ := setup(t)
	ctx := context.Background()
	require.NoError(t, q.Enqueue(ctx, item("first")))
	require.NoError(t, q.Enqueue(ctx, item("second")))
	_, err := q.Claim(ctx, "r1") // oldest first: leases "first"
	require.NoError(t, err)

	immediate, err := q.Cancel(ctx, "second")
	require.NoError(t, err)
	assert.True(t, immediate, "a READY item fails at once")

	immediate, err = q.Cancel(ctx, "first")
	require.NoError(t, err)
	assert.False(t, immediate, "a LEASED item is flagged")
	lease, err := q.HeartbeatAttempt(ctx, "first", "r1", 1)
	require.NoError(t, err)
	assert.True(t, lease.CancelRequested)
}
