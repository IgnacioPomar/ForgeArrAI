package circuit_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/internal/work"
	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

// testsFail answers the next run of the unit tests of the gate with a
// failure on candidate (whose tree is tree).
func testsFail(t *testing.T, c *circuit.Circuit, q *work.Queue, candidate, tree string) {
	t.Helper()
	step(t, c, q, circuit.StepTests, func(a contracts.RunnerAction) any {
		out := tested(contracts.OutcomeTestsFailed, candidate)
		out.TargetTree = tree
		return out
	})
}

// exhausted leaves the resolution paused for its budget: every attempt
// committed a resolution (rNc, tree t(N+2)) and its tests failed.
func exhausted(t *testing.T, def string) (*circuit.Circuit, *work.Queue, *fakeIntegrations, string) {
	t.Helper()
	c, q, _, ins, id := conflictsExecution(t, def)
	for _, n := range []string{"1", "2", "3"} {
		resolverRun(t, c, q, resolvedAt("r"+n+"c", "t"+n+"x"))
		testsFail(t, c, q, "r"+n+"c", "t"+n+"x")
	}
	in := get(t, c, id).StoryIntegration
	require.NotNil(t, in.Resolution.Pause)
	require.Equal(t, contracts.ResolutionPauseBudget, in.Resolution.Pause.Reason)
	return c, q, ins, id
}

func accept(c *circuit.Circuit, id string, attempt int) (contracts.ExecutionView, error) {
	return c.RespondIntegration(context.Background(), id, "IO-1", contracts.IntegrationResponse{Decision: contracts.ResolutionAcceptAttempt, By: "ana", Note: "lo he revisado", Attempt: attempt})
}

// F3.accept: the resolver ran out of attempts; a person accepts the latest
// one. The candidate is registered as such (checkpoint candidate_created,
// event, author) and the whole gate checks it, with the review.
func TestAPersonAcceptsTheLatestAttemptAndTheGateChecksIt(t *testing.T) {
	c, q, ins, id := exhausted(t, integrationFlow(true))
	_, err := accept(c, id, 9)
	assert.ErrorIs(t, err, circuit.ErrInvalid)
	noWorkFor(t, q)

	before := len(ins.records)
	view, err := accept(c, id, 0)
	require.NoError(t, err)
	in := view.StoryIntegration
	r := in.Resolution
	assert.Nil(t, r.Pause)
	assert.True(t, r.Resolved)
	assert.Equal(t, 3, r.AcceptedAttempt)
	assert.Equal(t, "r3c", in.Candidate)
	assert.Equal(t, "t3x", in.CandidateTree)
	assert.Equal(t, contracts.IntegrationOpPreparing, in.Status)
	assert.Equal(t, contracts.CheckpointCandidateCreated, in.Checkpoint)
	assert.Equal(t, contracts.OutcomeResolved, r.Attempts[2].Outcome)
	assert.Contains(t, r.Attempts[2].Reason, "accepted by a person")
	last := r.Decisions[len(r.Decisions)-1]
	assert.Equal(t, contracts.ResolutionAcceptAttempt, last.Decision)
	assert.Equal(t, "ana", last.By)
	assert.Equal(t, 3, last.Attempt, "the decision says which attempt")
	assert.Equal(t, contracts.ResolutionPauseBudget, last.Reason)
	assert.Contains(t, integrationSteps(view), contracts.ReasonResolutionAccepted)
	for _, e := range eventsOf(view, contracts.EventIntegration) {
		if e.Reason == contracts.ReasonResolutionAccepted {
			assert.Equal(t, "r3c", e.NewCommit)
		}
	}
	assert.Equal(t, "preparing/candidate_created", ins.statuses()[before])

	step(t, c, q, circuit.StepTests, func(a contracts.RunnerAction) any {
		assert.Equal(t, "r3c", a.Tool.TargetCommit)
		return passedTree("r3c", "t3x")
	})
	step(t, c, q, "review", func(a contracts.RunnerAction) any { return delivered("r3c", a.Agent.SessionID) })
	step(t, c, q, "system_tests", func(a contracts.RunnerAction) any { return passedTree("r3c", "t3x") })
	view = get(t, c, id)
	assert.Equal(t, contracts.IntegrationOpReady, view.StoryIntegration.Status, view.StoryIntegration.Reason)
	assert.Equal(t, contracts.CheckpointChecked, view.StoryIntegration.Checkpoint)
	noWorkFor(t, q)
}

// F3.R11: the accepted resolution fails its tests again. It does not go back
// to the resolver: the operation fails with its candidate, and the person
// integrates it with a reason (the failed checks stay failed).
func TestAnAcceptedAttemptWhoseTestsFailCanBeOverridden(t *testing.T) {
	c, q, _, id := exhausted(t, integrationFlow(true))
	_, err := accept(c, id, 0)
	require.NoError(t, err)
	testsFail(t, c, q, "r3c", "t3x")

	view := get(t, c, id)
	in := view.StoryIntegration
	assert.Equal(t, contracts.IntegrationOpFailed, in.Status, in.Reason)
	assert.Contains(t, in.Reason, "that a person accepted")
	assert.Equal(t, "r3c", in.Candidate)
	assert.Equal(t, contracts.CheckpointCandidateCreated, in.Checkpoint)
	assert.Nil(t, in.Resolution.Pause)
	noWorkFor(t, q)

	view, err = override(c, id, "r3c", "las pruebas dependen de un servicio externo")
	require.NoError(t, err)
	in = view.StoryIntegration
	assert.Equal(t, contracts.IntegrationOpReady, in.Status)
	assert.Equal(t, contracts.CheckpointChecked, in.Checkpoint)
	require.NotNil(t, in.Override)
	assert.Equal(t, []string{"unit-tests"}, in.Override.Checks)
	assert.Equal(t, contracts.CheckFailed, evidenceOf(t, view, "unit-tests", workflowdef.ScopeIntegration, "").Status)
	_, err = c.PublishIntegration(context.Background(), id, circuit.IntegrationPublishRequest{OperationID: "IO-1", Candidate: "r3c"})
	require.NoError(t, err)
	assert.Equal(t, contracts.IntegrationOpPublishing, get(t, c, id).StoryIntegration.Status)
}

// A person who asked for another resolution gets it back under the resolver:
// the acceptance no longer protects the candidate it replaced.
func TestAskingAgainAfterAcceptingSendsTheResolutionBackToTheResolver(t *testing.T) {
	c, q, _, id := exhausted(t, integrationFlow(true))
	_, err := accept(c, id, 0)
	require.NoError(t, err)
	step(t, c, q, circuit.StepTests, func(a contracts.RunnerAction) any { return passedTree("r3c", "t3x") })
	step(t, c, q, "review", func(a contracts.RunnerAction) any {
		out := delivered("r3c", a.Agent.SessionID)
		out.Findings = []contracts.Finding{{Severity: "blocker", Title: "scope"}}
		return out
	})
	in := get(t, c, id).StoryIntegration
	require.NotNil(t, in.Resolution.Pause)
	assert.Equal(t, contracts.ResolutionPauseFindings, in.Resolution.Pause.Reason, "a review that objects still pauses for a person")

	_, err = c.RespondIntegration(context.Background(), id, "IO-1", contracts.IntegrationResponse{Decision: contracts.ResolutionRetry, Note: "otra vez"})
	require.NoError(t, err)
	assert.Zero(t, get(t, c, id).StoryIntegration.Resolution.AcceptedAttempt)
	again := resolverRun(t, c, q, rejected("x"))
	assert.Equal(t, "r3c", again.ResolveConflicts.PreviousCandidate)
}

// F3.pause: whatever stops the resolver, a person has an action that goes on
// towards integrated. Accepting needs a resolution the candidate branch still
// holds; the pauses without one have retry (with a decision when they need it).
func TestEveryPauseOfAResolutionHasAHumanAction(t *testing.T) {
	type pause struct {
		name   string
		reason string
		setup  func(t *testing.T) (*circuit.Circuit, *work.Queue, string)
		// accepts says the pause has a resolution to accept.
		accepts bool
		// retry is the response that asks the resolver again.
		retry contracts.IntegrationResponse
	}
	bin := contracts.IntegrationConflict{Path: "logo.png", Kind: contracts.ConflictBinary, Code: "UU"}
	pauses := []pause{
		{name: "binary", reason: contracts.ResolutionPauseBinary, retry: contracts.IntegrationResponse{Decision: contracts.ResolutionRetry, Note: "keep the logo of main"},
			setup: func(t *testing.T) (*circuit.Circuit, *work.Queue, string) {
				c, q, _, _, id := conflictsExecution(t, integrationFlow(true), bin)
				return c, q, id
			}},
		{name: "ambiguous", reason: contracts.ResolutionPauseAmbiguous, accepts: true, retry: contracts.IntegrationResponse{Decision: contracts.ResolutionRetry, Answers: []string{"main wins"}},
			setup: func(t *testing.T) (*circuit.Circuit, *work.Queue, string) {
				c, q, _, _, id := conflictsExecution(t, integrationFlow(true))
				resolverRun(t, c, q, resolvedAt("r1c", "t3"))
				testsFail(t, c, q, "r1c", "t3")
				resolverRun(t, c, q, func(s *contracts.ResolveConflictsSpec) contracts.ResolveConflictsOutput {
					return contracts.ResolveConflictsOutput{Outcome: contracts.OutcomeNeedsHuman, NeedsHuman: &contracts.NeedsHuman{Questions: []string{"which?"}}}
				})
				return c, q, id
			}},
		{name: "budget", reason: contracts.ResolutionPauseBudget, accepts: true, retry: contracts.IntegrationResponse{Decision: contracts.ResolutionRetry},
			setup: func(t *testing.T) (*circuit.Circuit, *work.Queue, string) {
				c, q, _, id := exhausted(t, integrationFlow(true))
				return c, q, id
			}},
		{name: "review_unavailable", reason: contracts.ResolutionPauseNoReview, accepts: true, retry: contracts.IntegrationResponse{Decision: contracts.ResolutionRetry},
			setup: func(t *testing.T) (*circuit.Circuit, *work.Queue, string) {
				c, q, _, _, id := conflictsExecution(t, integrationFlow(false))
				resolverRun(t, c, q, resolvedAt("r1c", "t3"))
				return c, q, id
			}},
		{name: "review_findings", reason: contracts.ResolutionPauseFindings, accepts: true, retry: contracts.IntegrationResponse{Decision: contracts.ResolutionRetry},
			setup: func(t *testing.T) (*circuit.Circuit, *work.Queue, string) {
				c, q, _, _, id := conflictsExecution(t, integrationFlow(true))
				resolverRun(t, c, q, resolvedAt("r1c", "t3"))
				step(t, c, q, circuit.StepTests, func(a contracts.RunnerAction) any { return passedTree("r1c", "t3") })
				step(t, c, q, "review", func(a contracts.RunnerAction) any {
					out := delivered("r1c", a.Agent.SessionID)
					out.Findings = []contracts.Finding{{Severity: "blocker", Title: "scope"}}
					return out
				})
				return c, q, id
			}},
	}
	for _, p := range pauses {
		t.Run(p.name+"/accept", func(t *testing.T) {
			c, q, id := p.setup(t)
			in := get(t, c, id).StoryIntegration
			require.NotNil(t, in.Resolution.Pause)
			require.Equal(t, p.reason, in.Resolution.Pause.Reason)
			view, err := accept(c, id, 0)
			if !p.accepts {
				assert.ErrorIs(t, err, circuit.ErrInvalid, "there is no resolution to accept")
				return
			}
			require.NoError(t, err)
			in = view.StoryIntegration
			assert.Nil(t, in.Resolution.Pause)
			assert.Equal(t, contracts.IntegrationOpPreparing, in.Status)
			assert.NotZero(t, in.Resolution.AcceptedAttempt)
			if p.reason == contracts.ResolutionPauseNoReview || p.reason == contracts.ResolutionPauseFindings {
				assert.True(t, in.Resolution.ReviewApproved, "accepting the resolution that waits for its review approves it")
			}
			lease, _ := claimFor(t, q, "r1", caps("opus", "haiku"))
			assert.NotEmpty(t, lease.WorkItemID, "the gate goes on with the rest of its checks")
		})
		t.Run(p.name+"/retry", func(t *testing.T) {
			c, q, id := p.setup(t)
			view, err := c.RespondIntegration(context.Background(), id, "IO-1", p.retry)
			require.NoError(t, err)
			assert.Nil(t, view.StoryIntegration.Resolution.Pause)
			lease, _ := claimFor(t, q, "r1", resolverCaps)
			assert.Equal(t, contracts.KindResolveConflicts, lease.Kind)
		})
		t.Run(p.name+"/cancel", func(t *testing.T) {
			c, _, id := p.setup(t)
			view, err := c.CancelIntegration(context.Background(), id, "IO-1")
			require.NoError(t, err)
			assert.Equal(t, contracts.IntegrationOpCancelled, view.StoryIntegration.Status)
		})
	}
}

// F3.pause: a resolution an earlier attempt committed can be accepted even
// when the latest attempts committed nothing (the candidate branch no longer
// holds it: the publication moves it, see RepointCandidateRef). What the
// resolver said of its latest resolution is not attributed to it. An attempt
// that committed nothing, or does not exist, is refused.
func TestAnEarlierAttemptCanBeAcceptedWhenTheLatestCommittedNothing(t *testing.T) {
	c, q, _, _, id := conflictsExecution(t, integrationFlow(true))
	resolverRun(t, c, q, resolvedAt("r1c", "t3"))
	testsFail(t, c, q, "r1c", "t3")
	resolverRun(t, c, q, resolvedAt("r2c", "t4"))
	testsFail(t, c, q, "r2c", "t4")
	resolverRun(t, c, q, rejected("markers"))
	require.Equal(t, contracts.ResolutionPauseBudget, get(t, c, id).StoryIntegration.Resolution.Pause.Reason)
	for _, n := range []int{3, 4} {
		_, err := accept(c, id, n)
		assert.ErrorIs(t, err, circuit.ErrInvalid, "attempt %d", n)
	}

	view, err := accept(c, id, 1)
	require.NoError(t, err)
	in := view.StoryIntegration
	assert.Equal(t, "r1c", in.Candidate)
	assert.Equal(t, 1, in.Resolution.AcceptedAttempt)
	assert.Equal(t, 1, in.Resolution.Decisions[len(in.Resolution.Decisions)-1].Attempt)
	assert.Empty(t, in.Resolution.Resolutions, "the account of the resolver belongs to its latest resolution")
	step(t, c, q, circuit.StepTests, func(a contracts.RunnerAction) any { return passedTree("r1c", "t3") })
	step(t, c, q, "review", func(a contracts.RunnerAction) any { return delivered("r1c", a.Agent.SessionID) })
	step(t, c, q, "system_tests", func(a contracts.RunnerAction) any { return passedTree("r1c", "t3") })
	require.Equal(t, contracts.IntegrationOpReady, get(t, c, id).StoryIntegration.Status)

	_, err = c.PublishIntegration(context.Background(), id, circuit.IntegrationPublishRequest{OperationID: "IO-1", Candidate: "r1c"})
	require.NoError(t, err)
	lease, action := claimFor(t, q, "r1", caps("opus", "haiku"))
	require.Equal(t, contracts.KindIntegrationPublish, lease.Kind)
	assert.True(t, action.IntegrationPublish.RepointCandidateRef, "the branch may stand at another attempt")
	assert.Equal(t, "r1c", action.IntegrationPublish.Candidate)
}

// A resolution nobody accepted is published only if the branch holds it.
func TestAResolutionNobodyAcceptedIsPublishedWithoutRepointing(t *testing.T) {
	c, q, _, _, id := conflictsExecution(t, integrationFlow(true))
	resolverRun(t, c, q, resolvedAt("r1c", "t3"))
	step(t, c, q, circuit.StepTests, func(a contracts.RunnerAction) any { return passedTree("r1c", "t3") })
	step(t, c, q, "review", func(a contracts.RunnerAction) any { return delivered("r1c", a.Agent.SessionID) })
	step(t, c, q, "system_tests", func(a contracts.RunnerAction) any { return passedTree("r1c", "t3") })
	_, err := c.PublishIntegration(context.Background(), id, circuit.IntegrationPublishRequest{OperationID: "IO-1", Candidate: "r1c"})
	require.NoError(t, err)
	_, action := claimFor(t, q, "r1", caps("opus", "haiku"))
	assert.False(t, action.IntegrationPublish.RepointCandidateRef)
}

// The author of the decision is recorded; a caller that does not say who
// they are is "una persona", as in the override.
func TestTheAuthorOfAnAcceptedAttemptIsRecorded(t *testing.T) {
	c, _, _, id := exhausted(t, integrationFlow(true))
	view, err := c.RespondIntegration(context.Background(), id, "IO-1", contracts.IntegrationResponse{Decision: contracts.ResolutionAcceptAttempt})
	require.NoError(t, err)
	d := view.StoryIntegration.Resolution.Decisions
	assert.Equal(t, "una persona", d[len(d)-1].By)
}

// F3.record: the platform cannot record a resolution the runner verified.
// The candidate is not lost nor integrated unchecked: the resolution waits
// for a person, whose acceptance records it and starts the gate.
func TestAResolutionThePlatformCannotRecordWaitsForAPerson(t *testing.T) {
	c, q, pubs, ins, id := conflictsExecution(t, integrationFlow(true))
	ins.fail = errors.New("database down")
	resolverRun(t, c, q, resolvedAt("r1c", "t3"))

	in := get(t, c, id).StoryIntegration
	assert.Equal(t, contracts.IntegrationOpResolving, in.Status)
	require.NotNil(t, in.Resolution.Pause)
	assert.Equal(t, contracts.ResolutionPauseRecord, in.Resolution.Pause.Reason)
	assert.Contains(t, in.Reason, "could not record it")
	assert.Equal(t, "r1c", in.Candidate)
	assert.Equal(t, "IB-1/IO-1", pubs.released[len(pubs.released)-1])
	noWorkFor(t, q)

	view, err := accept(c, id, 0)
	require.NoError(t, err)
	assert.Equal(t, contracts.IntegrationOpPreparing, view.StoryIntegration.Status)
	assert.Equal(t, "preparing/candidate_created", ins.statuses()[len(ins.statuses())-1])
	step(t, c, q, circuit.StepTests, func(a contracts.RunnerAction) any { return passedTree("r1c", "t3") })
	step(t, c, q, "review", func(a contracts.RunnerAction) any { return delivered("r1c", a.Agent.SessionID) })
	step(t, c, q, "system_tests", func(a contracts.RunnerAction) any { return passedTree("r1c", "t3") })
	assert.Equal(t, contracts.IntegrationOpReady, get(t, c, id).StoryIntegration.Status)
}

// F3.record: the gate passed on a resolution but "ready" cannot be recorded.
// The evidence stays, and accepting the resolution records it again without
// running anything.
func TestAResolutionThatPassedItsGateButCannotBeRecordedReadyWaitsForAPerson(t *testing.T) {
	c, q, _, ins, id := conflictsExecution(t, integrationFlow(true))
	resolverRun(t, c, q, resolvedAt("r1c", "t3"))
	step(t, c, q, circuit.StepTests, func(a contracts.RunnerAction) any { return passedTree("r1c", "t3") })
	step(t, c, q, "review", func(a contracts.RunnerAction) any { return delivered("r1c", a.Agent.SessionID) })
	ins.failOn = contracts.IntegrationOpReady
	step(t, c, q, "system_tests", func(a contracts.RunnerAction) any { return passedTree("r1c", "t3") })

	in := get(t, c, id).StoryIntegration
	require.NotNil(t, in.Resolution.Pause)
	assert.Equal(t, contracts.ResolutionPauseRecord, in.Resolution.Pause.Reason)
	assert.Contains(t, in.Reason, "passed its gate")
	assert.Equal(t, contracts.CheckpointCandidateCreated, in.Checkpoint)

	view, err := accept(c, id, 0)
	require.NoError(t, err)
	assert.Equal(t, contracts.IntegrationOpReady, view.StoryIntegration.Status, view.StoryIntegration.Reason)
	assert.Equal(t, contracts.CheckpointChecked, view.StoryIntegration.Checkpoint)
	noWorkFor(t, q)
}

// F3.record: a clean candidate (no resolution) whose "ready" cannot be recorded
// fails with the candidate and its gate passed, so that a person integrates it
// with the override.
func TestACleanCandidateThePlatformCannotRecordCanBeOverridden(t *testing.T) {
	c, q, _, ins, id := readyExecution(t, false)
	prepareIO1(t, c, id)
	preparation(t, c, q, mergedAt("m4in", "t2"))
	step(t, c, q, circuit.StepTests, func(a contracts.RunnerAction) any { return passedTree("m1", "t2") })
	ins.failOn = contracts.IntegrationOpReady
	step(t, c, q, "system_tests", func(a contracts.RunnerAction) any { return passedTree("m1", "t2") })
	in := get(t, c, id).StoryIntegration
	require.Equal(t, contracts.IntegrationOpFailed, in.Status)
	assert.Equal(t, contracts.CheckpointCandidateCreated, in.Checkpoint)

	view, err := override(c, id, "m1", "las comprobaciones pasaron; solo falló el registro")
	require.NoError(t, err)
	assert.Equal(t, contracts.IntegrationOpReady, view.StoryIntegration.Status)
}

// A flow without a review cannot check a resolution with an adversary:
// accepting an attempt is the approval it would otherwise ask for, also for an
// attempt other than the one that waits.
func TestAcceptingAnEarlierAttemptWithoutAReviewNeedsNoSecondApproval(t *testing.T) {
	c, q, _, _, id := conflictsExecution(t, integrationFlow(false))
	resolverRun(t, c, q, resolvedAt("r1c", "t3"))
	_, err := c.RespondIntegration(context.Background(), id, "IO-1", contracts.IntegrationResponse{Decision: contracts.ResolutionRetry})
	require.NoError(t, err)
	resolverRun(t, c, q, resolvedAt("r2c", "t4"))
	require.Equal(t, contracts.ResolutionPauseNoReview, get(t, c, id).StoryIntegration.Resolution.Pause.Reason)

	view, err := accept(c, id, 1)
	require.NoError(t, err)
	in := view.StoryIntegration
	assert.Nil(t, in.Resolution.Pause)
	assert.True(t, in.Resolution.ReviewApproved)
	assert.Equal(t, "r1c", in.Candidate)
	step(t, c, q, circuit.StepTests, func(a contracts.RunnerAction) any {
		assert.Equal(t, "r1c", a.Tool.TargetCommit)
		return passedTree("r1c", "t3")
	})
}
