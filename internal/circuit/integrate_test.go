package circuit_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/internal/work"
	"dor/pkg/contracts"
)

// integrateFlow tests and reviews its unit, then integrates it.
const integrateFlow = `{
  "schema_version": 3,
  "policy": "development",
  "checks": {
    "unit-tests": {"type": "unit", "scope": "unit", "required": true},
    "review": {"type": "review", "scope": "unit", "required": true}
  },
  "unit": [
    {"id": "implement", "kind": "agent", "prompt": "implementer@1", "session": "unit"},
    {"id": "unit_tests", "kind": "tool", "tool": "unit-tests", "after": ["implement"], "check": "unit-tests",
     "on_fail": {"feedback_to": "implement", "max_attempts": 2}},
    {"id": "review", "kind": "agent", "prompt": "adversary@1", "output": "findings", "after": ["unit_tests"], "check": "review",
     "on_findings": {"feedback_to": "implement", "max_attempts": 2}}
  ],
  "final": [{"id": "integrate", "kind": "integrate"}],
  "tools": {"unit-tests": {"command": "go test -json ./...", "evaluator": "go-test-json"}}
}`

// deliverTask runs the single unit of a task on integrateFlow to current
// evidence on A: the final stage then prepares its integration. It returns
// the task and the session the unit was reviewed in.
func deliverTask(t *testing.T, c *circuit.Circuit, q *work.Queue) (contracts.ExecutionView, string) {
	t.Helper()
	req := flowExecution(integrateFlow)
	req.Tasks = req.Tasks[:1]
	execution, err := c.Create(context.Background(), req)
	require.NoError(t, err)
	step(t, c, q, "implement", func(a contracts.RunnerAction) any { return delivered("A", a.Agent.SessionID) })
	step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return passed("A") })
	review := step(t, c, q, "review", reviewed("A"))
	return execution, review.Agent.SessionID
}

// integratePhase runs the next integrate item, which must be of phase, with
// output.
func integratePhase(t *testing.T, c *circuit.Circuit, q *work.Queue, phase string, output contracts.IntegrateOutput) *contracts.IntegrateSpec {
	t.Helper()
	action := step(t, c, q, "integrate", func(contracts.RunnerAction) any { return output })
	require.Equal(t, phase, action.Integrate.Phase)
	return action.Integrate
}

func baseMoved(candidate, tip string) contracts.IntegrateOutput {
	return contracts.IntegrateOutput{Outcome: contracts.OutcomeBaseMoved, Branch: "forge/T", Commit: candidate, Commits: 1, Candidate: candidate, BaseTip: tip, Moved: true}
}

func get(t *testing.T, c *circuit.Circuit, id string) contracts.ExecutionView {
	t.Helper()
	v, err := c.Get(context.Background(), id)
	require.NoError(t, err)
	return v
}

func noWork(t *testing.T, q *work.Queue) {
	t.Helper()
	_, err := q.ClaimFor(context.Background(), "r1", caps("opus", "haiku"))
	require.ErrorIs(t, err, work.ErrNoWork)
}

// The base moved under the delivery: its rebased candidate is a change of
// code, so the tests run again on it before the base advances, and when they
// fail the base does not move and the task waits for a person. A retry
// prepares it again and runs what it still lacks: the tests, and the review,
// as the rebase changed the patch.
func TestRebasedCandidateIsCheckedBeforeTheBaseAdvances(t *testing.T) {
	ctx := context.Background()
	c, q := setup(t)
	execution, taskSession := deliverTask(t, c, q)

	spec := integratePhase(t, c, q, contracts.IntegratePrepare, prepared("C", "b1", "patch-C", "patch-A"))
	assert.Equal(t, "A", spec.Commit)
	got := get(t, c, execution.ID)
	assert.Equal(t, contracts.ExecutionIntegrating, got.Status)
	assert.Equal(t, "C", got.LastCommit, "the worktree holds the candidate")
	assert.Equal(t, contracts.IntegrationChecking, got.IntegrationState.Phase)
	assert.Equal(t, map[string]string{"unit-tests": "running@C", "review": "pending@"}, evidence(got, "integration", ""))
	rebase := eventsOf(got, contracts.EventTransition)
	assert.Equal(t, contracts.ReasonRebase, rebase[len(rebase)-1].Reason)
	assert.Equal(t, "A", rebase[len(rebase)-1].OldCommit)

	step(t, c, q, "unit_tests", func(a contracts.RunnerAction) any {
		assert.Equal(t, "C", a.Tool.TargetCommit)
		return tested(contracts.OutcomeTestsFailed, "C")
	})
	got = get(t, c, execution.ID)
	assert.Equal(t, contracts.ExecutionWaitingHuman, got.Status)
	require.NotNil(t, got.Pause)
	assert.Equal(t, contracts.PauseLimit, got.Pause.Reason)
	assert.Equal(t, "integrate", got.Pause.StepID)
	assert.Contains(t, got.Pause.Message, "the base did not move")
	assert.Contains(t, got.Pause.Diagnostics, "--- FAIL: TestSum")
	assert.Equal(t, map[string]string{"unit-tests": "failed@C", "review": "pending@"}, evidence(got, "integration", ""))
	assert.Equal(t, map[string]string{"unit-tests": "passed@A", "review": "passed@A"}, evidence(got, "unit", "sub"), "the evidence of the delivery stays")
	assert.Equal(t, map[string]string{"implement": "DONE", "unit_tests": "DONE", "review": "DONE", "integrate": "FAILED"}, flowStatus(t, got))
	assert.Nil(t, got.Integration)
	noWork(t, q)

	_, err := c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionRetry})
	require.NoError(t, err)
	spec = integratePhase(t, c, q, contracts.IntegratePrepare, prepared("C", "b1", "patch-C", "patch-C"))
	assert.Equal(t, "C", spec.Commit, "prepared again from the candidate in the worktree")
	step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return passed("C") })
	review := step(t, c, q, "review", reviewed("C"))
	assert.Equal(t, "findings", review.Agent.Output)
	assert.NotEqual(t, taskSession, review.Agent.SessionID, "the candidate is reviewed in a session of its own")
	assert.Equal(t, "opus", review.Agent.Model)

	spec = integratePhase(t, c, q, contracts.IntegrateAdvance, integrated(contracts.IntegrateModeCommit, "C"))
	assert.Equal(t, contracts.IntegrateSpec{TargetBranch: "HEAD", Commit: "C", Tasks: 1, Phase: contracts.IntegrateAdvance, ExpectedBase: "b1", Candidate: "C"}, *spec)
	got = get(t, c, execution.ID)
	assert.Equal(t, contracts.ExecutionTestsGreen, got.Status, got.BlockedReason)
	assert.Equal(t, "C", got.GreenCommit)
	assert.Equal(t, map[string]string{"unit-tests": "passed@C", "review": "passed@C"}, evidence(got, "integration", ""))
	assert.Equal(t, contracts.IntegrationDone, got.IntegrationState.Phase)
	assert.Equal(t, 2, got.IntegrationState.Preparations)
	noWork(t, q)
}

// A review is kept on a candidate with the patch-id of the reviewed commit;
// the tests run on it all the same. A candidate that is the delivery keeps
// all its evidence and advances at once.
func TestReviewIsKeptOnTheSamePatch(t *testing.T) {
	t.Run("rebased, same patch", func(t *testing.T) {
		c, q := setup(t)
		execution, _ := deliverTask(t, c, q)
		integratePhase(t, c, q, contracts.IntegratePrepare, prepared("C", "b1", "patch-A", "patch-A"))
		got := get(t, c, execution.ID)
		assert.Equal(t, map[string]string{"unit-tests": "running@C", "review": "passed@C"}, evidence(got, "integration", ""))
		kept := eventsOf(got, contracts.EventIntegration)
		require.Len(t, kept, 1)
		assert.Equal(t, contracts.ReasonPatchIDMatch, kept[0].Reason)
		assert.Equal(t, "review", kept[0].CheckID)

		step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return passed("C") })
		spec := integratePhase(t, c, q, contracts.IntegrateAdvance, integrated(contracts.IntegrateModeCommit, "C"))
		assert.Equal(t, "C", spec.Candidate, "no new review")
		got = get(t, c, execution.ID)
		assert.Equal(t, contracts.ExecutionTestsGreen, got.Status, got.BlockedReason)
		assert.Equal(t, "C", got.GreenCommit)
	})
	t.Run("fast-forward", func(t *testing.T) {
		c, q := setup(t)
		execution, _ := deliverTask(t, c, q)
		integratePhase(t, c, q, contracts.IntegratePrepare, prepared("A", "b0", "patch-A", "patch-A"))
		spec := integratePhase(t, c, q, contracts.IntegrateAdvance, integrated(contracts.IntegrateModeCommit, "A"))
		assert.Equal(t, "b0", spec.ExpectedBase)
		got := get(t, c, execution.ID)
		assert.Equal(t, contracts.ExecutionTestsGreen, got.Status, got.BlockedReason)
		assert.Empty(t, evidence(got, "integration", ""), "nothing ran again")
		assert.Equal(t, "A", got.GreenCommit)
	})
}

// A base that moves before it advances voids the approval of the candidate:
// it is prepared again on the new tip and checked again, up to the limit;
// then the task waits for a person, and a retry starts over.
func TestBaseMovedPreparesTheCandidateAgainUpToTheLimit(t *testing.T) {
	ctx := context.Background()
	c, q := setup(t)
	execution, _ := deliverTask(t, c, q)
	head := "A"
	for i := 1; i <= contracts.MaxIntegrationMoves+1; i++ {
		candidate, tip := fmt.Sprintf("C%d", i), fmt.Sprintf("b%d", i)
		spec := integratePhase(t, c, q, contracts.IntegratePrepare, prepared(candidate, tip, "patch-A", "patch-"+head))
		assert.Equal(t, head, spec.Commit)
		step(t, c, q, "unit_tests", func(a contracts.RunnerAction) any {
			assert.Equal(t, candidate, a.Tool.TargetCommit)
			return passed(candidate)
		})
		spec = integratePhase(t, c, q, contracts.IntegrateAdvance, baseMoved(candidate, fmt.Sprintf("b%d", i+1)))
		assert.Equal(t, tip, spec.ExpectedBase)
		head = candidate
	}
	got := get(t, c, execution.ID)
	assert.Equal(t, contracts.ExecutionWaitingHuman, got.Status)
	require.NotNil(t, got.Pause)
	assert.Equal(t, contracts.PauseLimit, got.Pause.Reason)
	assert.Equal(t, "integrate", got.Pause.StepID)
	assert.Contains(t, got.Pause.Message, "moved 4 times")
	assert.Equal(t, contracts.MaxIntegrationMoves+1, got.IntegrationState.Moves)
	assert.Equal(t, contracts.MaxIntegrationMoves+1, got.IntegrationState.Preparations)
	assert.Len(t, eventsOf(got, contracts.EventIntegration), 2*(contracts.MaxIntegrationMoves+1), "a review kept and a base moved per preparation")
	assert.Nil(t, got.Integration)
	noWork(t, q)

	_, err := c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionRetry})
	require.NoError(t, err)
	integratePhase(t, c, q, contracts.IntegratePrepare, prepared("C5", "b5", "patch-A", "patch-C4"))
	step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return passed("C5") })
	integratePhase(t, c, q, contracts.IntegrateAdvance, integrated(contracts.IntegrateModeCommit, "C5"))
	got = get(t, c, execution.ID)
	assert.Equal(t, contracts.ExecutionTestsGreen, got.Status, got.BlockedReason)
	assert.Equal(t, "C5", got.GreenCommit)
	assert.Equal(t, 0, got.IntegrationState.Moves)
}

// The integration goes on after a restart where it was: the check of the
// candidate in flight is awaited, and then the base advances.
func TestIntegrationSurvivesRestart(t *testing.T) {
	ctx := context.Background()
	c, q := setup(t)
	store := circuit.NewMemStore()
	require.NoError(t, c.Restore(ctx, store))
	execution, _ := deliverTask(t, c, q)
	integratePhase(t, c, q, contracts.IntegratePrepare, prepared("C", "b1", "patch-A", "patch-A"))
	before := get(t, c, execution.ID)

	c = circuit.New(q, func() time.Time { return t0 })
	require.NoError(t, c.Restore(ctx, store))
	after := get(t, c, execution.ID)
	assert.Equal(t, before.IntegrationState, after.IntegrationState)
	assert.Equal(t, before.Checks, after.Checks)
	assert.Equal(t, before.Flow, after.Flow)

	step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return passed("C") })
	spec := integratePhase(t, c, q, contracts.IntegrateAdvance, integrated(contracts.IntegrateModeCommit, "C"))
	assert.Equal(t, "C", spec.Candidate)
	assert.Equal(t, contracts.ExecutionTestsGreen, get(t, c, execution.ID).Status)
}

// A check of the candidate must not change it: a reviewer that commits on
// it stops the integration.
func TestReviewerThatCommitsOnTheCandidateStopsTheIntegration(t *testing.T) {
	c, q := setup(t)
	execution, _ := deliverTask(t, c, q)
	integratePhase(t, c, q, contracts.IntegratePrepare, prepared("C", "b1", "patch-C", "patch-A"))
	step(t, c, q, "unit_tests", func(contracts.RunnerAction) any { return passed("C") })
	step(t, c, q, "review", reviewed("D"))
	got := get(t, c, execution.ID)
	assert.Equal(t, contracts.ExecutionWaitingHuman, got.Status)
	assert.Contains(t, got.Pause.Message, "review changed the code of the integration candidate C")
	assert.Equal(t, "D", got.LastCommit)
	assert.Equal(t, "stale@C", evidence(got, "integration", "")["unit-tests"])
	noWork(t, q)
}
