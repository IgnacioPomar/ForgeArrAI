package circuit_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"dor/internal/circuit"
	"dor/internal/work"
	"dor/pkg/contracts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRecoverFailedTaskPreservesProgressAndSerializesRequests(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	execution, err := c.Create(ctx, taskExecution(3))
	require.NoError(t, err)
	all := caps("haiku", "opus", "sonnet")
	lease, action := claimFor(t, q, "r1", all)
	complete(t, c, q, lease, delivered("c1", action.Agent.SessionID))
	lease, _ = claimFor(t, q, "r1", all)
	complete(t, c, q, lease, tested(contracts.OutcomeTestsPassed, "c1"))
	lease, original := claimFor(t, q, "r1", all)
	sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: "r1", Attempt: lease.Attempt, ErrorKind: "provider_usage_limit"}
	require.NoError(t, q.Fail(ctx, sub))
	require.NoError(t, c.FailureRecorded(ctx, sub, "resets 11:40 UTC"))
	before, err := c.Get(ctx, execution.ID)
	require.NoError(t, err)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, e := c.ResumeFailure(ctx, execution.ID, lease.WorkItemID)
			assert.NoError(t, e)
		}()
	}
	wg.Wait()
	after, err := c.Get(ctx, execution.ID)
	require.NoError(t, err)
	require.Len(t, after.Attempts, len(before.Attempts)+1)
	assert.Equal(t, before.Attempts, after.Attempts[:len(before.Attempts)])
	assert.Equal(t, before.Tasks[0], after.Tasks[0])
	assert.Equal(t, 1, after.CurrentTask)
	assert.Equal(t, before.Branch, after.Branch)
	assert.Equal(t, before.LastCommit, after.LastCommit)
	assert.Equal(t, before.GreenCommit, after.GreenCommit)
	retry, recovered := claimFor(t, q, "r1", all)
	assert.NotEqual(t, lease.WorkItemID, retry.WorkItemID)
	assert.True(t, recovered.Agent.Recovery)
	assert.True(t, recovered.Agent.Resume)
	assert.Equal(t, original.Agent.SessionID, recovered.Agent.SessionID)
	assert.Equal(t, original.Agent.Model, recovered.Agent.Model)
	assert.Equal(t, original.Agent.Effort, recovered.Agent.Effort)
	assert.Equal(t, original.Agent.Prompt, recovered.Agent.Prompt)
	assert.Equal(t, original.Agent.PreviousTasks, recovered.Agent.PreviousTasks)
	_, err = q.ClaimFor(ctx, "r1", all)
	assert.ErrorIs(t, err, work.ErrNoWork)
	// The recovered unit still advances normally through tests and the next unit.
	complete(t, c, q, retry, delivered("c2", recovered.Agent.SessionID))
	tests, _ := claimFor(t, q, "r1", all)
	complete(t, c, q, tests, tested(contracts.OutcomeTestsPassed, "c2"))
	next, _ := c.Get(ctx, execution.ID)
	assert.Equal(t, 2, next.CurrentTask)
	_, err = c.ResumeFailure(ctx, execution.ID, "obsolete-item")
	assert.ErrorIs(t, err, circuit.ErrConflict)
}

func TestRecoveryRejectsActiveCancelledAndWrongExecution(t *testing.T) {
	for _, mode := range []string{"active", "cancelled", "wrong"} {
		t.Run(mode, func(t *testing.T) {
			c, q := setup(t)
			ctx := context.Background()
			execution, err := c.Create(ctx, devExecution(3))
			require.NoError(t, err)
			lease, _ := claim(t, q, "r1")
			if mode == "cancelled" {
				_, err = q.Cancel(ctx, lease.WorkItemID)
				require.NoError(t, err)
			}
			if mode != "active" {
				sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: "r1", ErrorKind: "agent_failed"}
				require.NoError(t, q.Fail(ctx, sub))
				require.NoError(t, c.FailureRecorded(ctx, sub, "failed"))
			}
			id := lease.WorkItemID
			if mode == "wrong" {
				id = "old"
			}
			_, err = c.ResumeFailure(ctx, execution.ID, id)
			assert.ErrorIs(t, err, circuit.ErrConflict)
		})
	}
}

func TestRecoverySurvivesRestartAndCannotReplayIntoNewFailure(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	store := circuit.NewMemStore()
	require.NoError(t, c.Restore(ctx, store))
	execution, err := c.Create(ctx, devExecution(3))
	require.NoError(t, err)
	lease, _ := claim(t, q, "r1")
	fail := func(l *work.Lease) {
		sub := work.FailureSubmission{WorkItemID: l.WorkItemID, RunnerID: l.RunnerID, ErrorKind: "agent_failed"}
		require.NoError(t, q.Fail(ctx, sub))
		require.NoError(t, c.FailureRecorded(ctx, sub, "failed"))
	}
	fail(lease)
	c = circuit.New(q, func() time.Time { return t0 })
	require.NoError(t, c.Restore(ctx, store))
	first, err := c.ResumeFailure(ctx, execution.ID, lease.WorkItemID)
	require.NoError(t, err)
	retry, _ := claim(t, q, "r1")
	fail(retry)
	c = circuit.New(q, func() time.Time { return t0 })
	require.NoError(t, c.Restore(ctx, store))
	replay, err := c.ResumeFailure(ctx, execution.ID, lease.WorkItemID)
	require.NoError(t, err)
	assert.Len(t, replay.Attempts, len(first.Attempts))
	assert.Equal(t, contracts.ExecutionBlockedFailure, replay.Status)
	next, err := c.ResumeFailure(ctx, execution.ID, retry.WorkItemID)
	require.NoError(t, err)
	assert.Len(t, next.Attempts, len(first.Attempts)+1)
}
