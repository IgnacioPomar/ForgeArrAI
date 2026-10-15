package work_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/work"
)

const leaseTTL = 30 * time.Second

var t0 = time.Date(2026, 9, 30, 10, 0, 0, 0, time.UTC)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func readyItem(id string) work.WorkItem {
	return work.WorkItem{
		ID:             id,
		PhaseStepID:    "step-" + id,
		Kind:           "agent",
		Status:         work.ItemReady,
		AvailableAt:    t0,
		InputGitCommit: "commit-" + id,
		MaxAttempts:    3,
		OutputSchema:   work.Schema{Required: []string{"summary"}, Properties: map[string]string{"summary": "string"}},
	}
}

func newQueue(items ...work.WorkItem) (*work.Queue, *work.MemStore, *fakeClock) {
	clock := &fakeClock{now: t0}
	store := work.NewMemStore(items...)
	return work.New(store, clock.Now, leaseTTL), store, clock
}

func validResult(lease *work.Lease, key string) work.ResultSubmission {
	return work.ResultSubmission{
		WorkItemID:     lease.WorkItemID,
		RunnerID:       lease.RunnerID,
		InputGitCommit: lease.InputGitCommit,
		IdempotencyKey: key,
		Output:         json.RawMessage(`{"summary":"ok"}`),
	}
}

func TestClaimEmptyQueue(t *testing.T) {
	q, _, _ := newQueue()
	_, err := q.Claim(context.Background(), "r1")
	assert.ErrorIs(t, err, work.ErrNoWork)
}

func TestClaimGrantsLease(t *testing.T) {
	q, store, _ := newQueue(readyItem("w1"))
	ctx := context.Background()

	lease, err := q.Claim(ctx, "r1")
	require.NoError(t, err)
	assert.Equal(t, "w1", lease.WorkItemID)
	assert.Equal(t, "r1", lease.RunnerID)
	assert.Equal(t, "agent", lease.Kind)
	assert.Equal(t, t0.Add(leaseTTL), lease.ExpiresAt)
	assert.Equal(t, "commit-w1", lease.InputGitCommit, "input versions are pinned by the lease")
	assert.Equal(t, 1, lease.Attempt)

	item, err := store.Get(ctx, "w1")
	require.NoError(t, err)
	assert.Equal(t, work.ItemLeased, item.Status)
	assert.Equal(t, "r1", item.RunnerID)
	assert.Equal(t, 1, item.AttemptCount)

	_, err = q.Claim(ctx, "r2")
	assert.ErrorIs(t, err, work.ErrNoWork, "a leased item is not offered twice")
}

func TestClaimRespectsAvailableAt(t *testing.T) {
	later := readyItem("w1")
	later.AvailableAt = t0.Add(time.Minute)
	q, _, clock := newQueue(later)

	_, err := q.Claim(context.Background(), "r1")
	assert.ErrorIs(t, err, work.ErrNoWork)

	clock.Advance(time.Minute)
	lease, err := q.Claim(context.Background(), "r1")
	require.NoError(t, err)
	assert.Equal(t, "w1", lease.WorkItemID)
}

func TestClaimOldestFirst(t *testing.T) {
	older := readyItem("older")
	older.AvailableAt = t0.Add(-time.Hour)
	q, _, _ := newQueue(readyItem("newer"), older)

	lease, err := q.Claim(context.Background(), "r1")
	require.NoError(t, err)
	assert.Equal(t, "older", lease.WorkItemID)
}

func TestClaimIsExclusiveUnderConcurrency(t *testing.T) {
	const items, runners = 50, 8
	seed := make([]work.WorkItem, 0, items)
	for i := range items {
		seed = append(seed, readyItem(string(rune('A'+i%26))+string(rune('a'+i/26))))
	}
	q, _, _ := newQueue(seed...)

	var mu sync.Mutex
	owner := map[string]string{}
	var wg sync.WaitGroup
	for r := range runners {
		runnerID := string(rune('0' + r))
		wg.Go(func() {
			for {
				lease, err := q.Claim(context.Background(), runnerID)
				if err != nil {
					return
				}
				mu.Lock()
				prev, dup := owner[lease.WorkItemID]
				owner[lease.WorkItemID] = runnerID
				mu.Unlock()
				assert.False(t, dup, "item %s leased to %s and %s", lease.WorkItemID, prev, runnerID)
			}
		})
	}
	wg.Wait()
	assert.Len(t, owner, items)
}

func TestHeartbeatRenewsLease(t *testing.T) {
	q, _, clock := newQueue(readyItem("w1"))
	ctx := context.Background()
	_, err := q.Claim(ctx, "r1")
	require.NoError(t, err)

	clock.Advance(20 * time.Second)
	lease, err := q.Heartbeat(ctx, "w1", "r1")
	require.NoError(t, err)
	assert.Equal(t, t0.Add(20*time.Second+leaseTTL), lease.ExpiresAt)

	clock.Advance(20 * time.Second) // past the original expiry, within the renewed one
	_, err = q.Complete(ctx, validResult(lease, "k1"))
	assert.NoError(t, err)
}

func TestHeartbeatRejectsOtherRunnerAndExpiredLease(t *testing.T) {
	q, _, clock := newQueue(readyItem("w1"))
	ctx := context.Background()
	_, err := q.Claim(ctx, "r1")
	require.NoError(t, err)

	_, err = q.Heartbeat(ctx, "w1", "r2")
	assert.ErrorIs(t, err, work.ErrLeaseNotHeld)

	clock.Advance(leaseTTL)
	_, err = q.Heartbeat(ctx, "w1", "r1")
	assert.ErrorIs(t, err, work.ErrLeaseExpired)

	_, err = q.Heartbeat(ctx, "missing", "r1")
	assert.ErrorIs(t, err, work.ErrNotFound)
}

func TestCompleteStoresResult(t *testing.T) {
	q, store, _ := newQueue(readyItem("w1"))
	ctx := context.Background()
	lease, err := q.Claim(ctx, "r1")
	require.NoError(t, err)

	receipt, err := q.Complete(ctx, validResult(lease, "k1"))
	require.NoError(t, err)
	assert.Equal(t, "w1", receipt.WorkItemID)
	assert.Equal(t, 1, receipt.ResultVersion)
	assert.False(t, receipt.Replayed)
	assert.Equal(t, 1, store.ResultVersions("w1"))

	item, err := store.Get(ctx, "w1")
	require.NoError(t, err)
	assert.Equal(t, work.ItemDone, item.Status)
}

// The stored result can be read back, so that a transition lost to a
// restart is applied again.
func TestLatestOutputReturnsTheStoredResult(t *testing.T) {
	q, _, _ := newQueue(readyItem("w1"), readyItem("w2"))
	ctx := context.Background()
	lease, err := q.Claim(ctx, "r1")
	require.NoError(t, err)
	res := validResult(lease, "k1")
	_, err = q.Complete(ctx, res)
	require.NoError(t, err)

	out, err := q.LatestOutput(ctx, lease.WorkItemID)
	require.NoError(t, err)
	assert.JSONEq(t, string(res.Output), string(out))
	_, err = q.LatestOutput(ctx, "w2")
	assert.ErrorIs(t, err, work.ErrNotFound, "no result yet")
}

func TestCompleteIsIdempotent(t *testing.T) {
	q, store, clock := newQueue(readyItem("w1"))
	ctx := context.Background()
	lease, err := q.Claim(ctx, "r1")
	require.NoError(t, err)

	first, err := q.Complete(ctx, validResult(lease, "k1"))
	require.NoError(t, err)

	clock.Advance(2 * leaseTTL) // a retried request may arrive after the lease
	second, err := q.Complete(ctx, validResult(lease, "k1"))
	require.NoError(t, err)
	assert.True(t, second.Replayed)
	assert.Equal(t, first.ResultVersion, second.ResultVersion)
	assert.Equal(t, 1, store.ResultVersions("w1"), "a repeated key creates no new version")
}

func TestCompleteConcurrentSameKeyStoresOneVersion(t *testing.T) {
	q, store, _ := newQueue(readyItem("w1"))
	ctx := context.Background()
	lease, err := q.Claim(ctx, "r1")
	require.NoError(t, err)

	const retries = 10
	receipts := make(chan work.Receipt, retries)
	var wg sync.WaitGroup
	for range retries {
		wg.Go(func() {
			receipt, err := q.Complete(ctx, validResult(lease, "k1"))
			if assert.NoError(t, err) {
				receipts <- receipt
			}
		})
	}
	wg.Wait()
	close(receipts)

	fresh := 0
	for receipt := range receipts {
		assert.Equal(t, 1, receipt.ResultVersion)
		if !receipt.Replayed {
			fresh++
		}
	}
	assert.Equal(t, 1, fresh, "exactly one request stores the result")
	assert.Equal(t, 1, store.ResultVersions("w1"))
}

func TestIdempotencyKeyIsScopedToWorkItem(t *testing.T) {
	q, store, _ := newQueue(readyItem("w1"), readyItem("w2"))
	ctx := context.Background()
	first, err := q.Claim(ctx, "r1")
	require.NoError(t, err)
	second, err := q.Claim(ctx, "r1")
	require.NoError(t, err)

	_, err = q.Complete(ctx, validResult(first, "same-key"))
	require.NoError(t, err)
	receipt, err := q.Complete(ctx, validResult(second, "same-key"))
	require.NoError(t, err)
	assert.False(t, receipt.Replayed, "a key reused on another item is not a replay")
	assert.Equal(t, second.WorkItemID, receipt.WorkItemID)
	assert.Equal(t, 1, store.ResultVersions(second.WorkItemID))
}

func TestExpiredLeaseWithoutAttemptsLeftFails(t *testing.T) {
	item := readyItem("w1")
	item.MaxAttempts = 1
	q, store, clock := newQueue(item)
	ctx := context.Background()
	_, err := q.Claim(ctx, "r1")
	require.NoError(t, err)

	clock.Advance(leaseTTL)
	_, err = q.Claim(ctx, "r2")
	assert.ErrorIs(t, err, work.ErrNoWork, "no attempts left: not leased again")

	got, err := store.Get(ctx, "w1")
	require.NoError(t, err)
	assert.Equal(t, work.ItemFailed, got.Status)
	assert.Equal(t, 1, got.AttemptCount)
}

func TestCompleteWithExpiredLeaseIsRejected(t *testing.T) {
	q, store, clock := newQueue(readyItem("w1"))
	ctx := context.Background()
	lease, err := q.Claim(ctx, "r1")
	require.NoError(t, err)

	clock.Advance(leaseTTL)
	_, err = q.Complete(ctx, validResult(lease, "k1"))
	assert.ErrorIs(t, err, work.ErrLeaseExpired)
	assert.Equal(t, 0, store.ResultVersions("w1"))

	relet, err := q.Claim(ctx, "r2")
	require.NoError(t, err, "an expired lease makes the item claimable again")
	assert.Equal(t, "w1", relet.WorkItemID)
	assert.Equal(t, 2, relet.Attempt)

	_, err = q.Complete(ctx, validResult(lease, "k1-late"))
	assert.ErrorIs(t, err, work.ErrLeaseNotHeld, "the previous holder cannot publish")
}

func TestCompleteRejections(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*work.ResultSubmission)
		want   error
	}{
		{"other runner", func(s *work.ResultSubmission) { s.RunnerID = "intruder" }, work.ErrLeaseNotHeld},
		{"input commit mismatch", func(s *work.ResultSubmission) { s.InputGitCommit = "other-commit" }, work.ErrInputMismatch},
		{"missing required field", func(s *work.ResultSubmission) { s.Output = json.RawMessage(`{}`) }, work.ErrInvalidResult},
		{"wrong field type", func(s *work.ResultSubmission) { s.Output = json.RawMessage(`{"summary":42}`) }, work.ErrInvalidResult},
		{"not an object", func(s *work.ResultSubmission) { s.Output = json.RawMessage(`["summary"]`) }, work.ErrInvalidResult},
		{"not json", func(s *work.ResultSubmission) { s.Output = json.RawMessage(`summary`) }, work.ErrInvalidResult},
		{"unknown item", func(s *work.ResultSubmission) { s.WorkItemID = "missing" }, work.ErrNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q, store, _ := newQueue(readyItem("w1"))
			ctx := context.Background()
			lease, err := q.Claim(ctx, "r1")
			require.NoError(t, err)

			sub := validResult(lease, "k1")
			tc.mutate(&sub)
			_, err = q.Complete(ctx, sub)
			assert.ErrorIs(t, err, tc.want)
			assert.Equal(t, 0, store.ResultVersions("w1"))

			item, err := store.Get(ctx, "w1")
			require.NoError(t, err)
			assert.Equal(t, work.ItemLeased, item.Status, "a rejected result leaves the lease intact")
		})
	}
}

func TestFailRetriesUntilLimit(t *testing.T) {
	item := readyItem("w1")
	item.MaxAttempts = 2
	q, store, _ := newQueue(item)
	ctx := context.Background()

	_, err := q.Claim(ctx, "r1")
	require.NoError(t, err)
	require.NoError(t, q.Fail(ctx, work.FailureSubmission{WorkItemID: "w1", RunnerID: "r1", ErrorKind: "tool_crashed", Retryable: true}))
	got, err := store.Get(ctx, "w1")
	require.NoError(t, err)
	assert.Equal(t, work.ItemReady, got.Status)
	assert.Equal(t, 1, got.AttemptCount)
	assert.Empty(t, got.RunnerID)

	_, err = q.Claim(ctx, "r1")
	require.NoError(t, err)
	require.NoError(t, q.Fail(ctx, work.FailureSubmission{WorkItemID: "w1", RunnerID: "r1", ErrorKind: "tool_crashed", Retryable: true}))
	got, err = store.Get(ctx, "w1")
	require.NoError(t, err)
	assert.Equal(t, work.ItemFailed, got.Status, "attempt limit reached")
	assert.Equal(t, 2, got.AttemptCount)
}

func TestFailNonRetryableIsFinal(t *testing.T) {
	q, store, _ := newQueue(readyItem("w1"))
	ctx := context.Background()
	_, err := q.Claim(ctx, "r1")
	require.NoError(t, err)

	require.NoError(t, q.Fail(ctx, work.FailureSubmission{WorkItemID: "w1", RunnerID: "r1", ErrorKind: "invalid_input"}))
	got, err := store.Get(ctx, "w1")
	require.NoError(t, err)
	assert.Equal(t, work.ItemFailed, got.Status)
}

func TestFailRequiresLease(t *testing.T) {
	q, _, clock := newQueue(readyItem("w1"))
	ctx := context.Background()
	_, err := q.Claim(ctx, "r1")
	require.NoError(t, err)

	err = q.Fail(ctx, work.FailureSubmission{WorkItemID: "w1", RunnerID: "r2", ErrorKind: "x"})
	assert.ErrorIs(t, err, work.ErrLeaseNotHeld)

	clock.Advance(leaseTTL)
	err = q.Fail(ctx, work.FailureSubmission{WorkItemID: "w1", RunnerID: "r1", ErrorKind: "x"})
	assert.ErrorIs(t, err, work.ErrLeaseExpired)
}

func TestStaleAttemptOfSameRunnerIsRejected(t *testing.T) {
	q, store, clock := newQueue(readyItem("w1"))
	ctx := context.Background()
	old, err := q.Claim(ctx, "r1")
	require.NoError(t, err)

	clock.Advance(leaseTTL)
	current, err := q.Claim(ctx, "r1")
	require.NoError(t, err)
	require.Equal(t, 2, current.Attempt)

	sub := validResult(old, "k-old")
	sub.Attempt = old.Attempt
	_, err = q.Complete(ctx, sub)
	assert.ErrorIs(t, err, work.ErrLeaseNotHeld)
	assert.Equal(t, 0, store.ResultVersions("w1"))

	sub = validResult(current, "k-new")
	sub.Attempt = current.Attempt
	_, err = q.Complete(ctx, sub)
	assert.NoError(t, err)
}

func TestAffinityRestrictsClaim(t *testing.T) {
	q, _, _ := newQueue()
	ctx := context.Background()
	item := readyItem("fix")
	item.AffinityRunnerID = "owner"
	require.NoError(t, q.Enqueue(ctx, item))

	_, err := q.Claim(ctx, "other")
	assert.ErrorIs(t, err, work.ErrNoWork)
	lease, err := q.Claim(ctx, "owner")
	require.NoError(t, err)
	assert.Equal(t, "fix", lease.WorkItemID)
}

// An item may require several capabilities at once: only a runner that
// announced all of them claims it.
func TestClaimRequiresEveryCapability(t *testing.T) {
	assert.Equal(t, "a,b", work.Capabilities("a", "", "b", "a"))
	assert.True(t, work.HasCapability([]string{"a", "b", "c"}, "a,b"))
	assert.False(t, work.HasCapability([]string{"a"}, "a,b"))
	assert.True(t, work.HasCapability(nil, "a,b"))
	assert.True(t, work.HasCapability([]string{}, ""))
}
