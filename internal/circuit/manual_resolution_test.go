package circuit_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/internal/work"
	"dor/pkg/contracts"
)

var manualCaps = caps("opus", "haiku")

func adopt(c *circuit.Circuit, id, commit, branch string) (contracts.ExecutionView, error) {
	return c.RespondIntegration(context.Background(), id, "IO-1", contracts.IntegrationResponse{Decision: contracts.ResolutionAdoptManual, By: "ana",
		Note: "lo resolví a mano", Commit: commit, Branch: branch})
}

// adoptRun claims the verification of the manual resolution, which must be the
// next item, and completes it with out.
func adoptRun(t *testing.T, c *circuit.Circuit, q *work.Queue, out contracts.IntegrationAdoptOutput) contracts.RunnerAction {
	t.Helper()
	lease, action := claimFor(t, q, "r1", manualCaps)
	require.Equal(t, contracts.KindIntegrationAdopt, lease.Kind, lease.WorkItemID)
	require.NotNil(t, action.IntegrationAdopt)
	complete(t, c, q, lease, out)
	return action
}

func adoptedAs(commit, tree string) contracts.IntegrationAdoptOutput {
	return contracts.IntegrationAdoptOutput{Outcome: contracts.OutcomeAdopted, Candidate: commit, CandidateTree: tree, TargetTip: "m4in", StoryTip: "s1",
		Conflicted: []string{"a.go"}, ChangedPaths: []string{"a.go", "b.go"}, OutsidePaths: []string{"b.go"}}
}

// F3.manual: a person resolves the conflicts in their copy and pushes the
// merge. The runner verifies it (the action carries the tips, the conflicts, the
// sha and the branch); the circuit takes it as the candidate, registers it as an
// accepted attempt that a person made (event, author, checkpoint
// candidate_created) and the whole gate checks it, with the review.
func TestAManualResolutionIsAdoptedAndCheckedByTheGate(t *testing.T) {
	c, q, ins, id := exhausted(t, integrationFlow(true))
	_, err := adopt(c, id, "", "ana/merge")
	assert.ErrorIs(t, err, circuit.ErrInvalid, "the sha is required")
	_, err = adopt(c, id, "abc1234", "")
	assert.ErrorIs(t, err, circuit.ErrInvalid, "the branch is required")
	noWorkFor(t, q)

	view, err := adopt(c, id, "abc1234", "ana/merge")
	require.NoError(t, err)
	r := view.StoryIntegration.Resolution
	assert.Nil(t, r.Pause, "nothing waits for a person while the runner verifies")
	require.NotNil(t, r.Adopting)
	assert.Equal(t, contracts.ResolutionPauseBudget, r.Adopting.Reason)
	assert.Equal(t, contracts.IntegrationOpResolving, view.StoryIntegration.Status)
	assert.Contains(t, view.StoryIntegration.Reason, "ana/merge")

	action := adoptRun(t, c, q, adoptedAs("abc1234f", "t9"))
	spec := action.IntegrationAdopt
	assert.Equal(t, contracts.IntegrationAdoptSpec{OperationID: "IO-1", StoryID: spec.StoryID, StoryBranch: spec.StoryBranch, StoryTip: "s1", Target: "main", TargetTip: "m4in",
		CandidateRef: "refs/heads/forge/integrations/IO-1", Conflicts: spec.Conflicts, Commit: "abc1234", Branch: "ana/merge", By: "ana"}, *spec)
	require.Len(t, spec.Conflicts, 1)
	assert.Equal(t, "a.go", spec.Conflicts[0].Path)

	in := get(t, c, id).StoryIntegration
	r = in.Resolution
	assert.Nil(t, r.Pause)
	assert.Nil(t, r.Adopting)
	assert.True(t, r.Resolved)
	assert.Equal(t, "abc1234f", in.Candidate)
	assert.Equal(t, "t9", in.CandidateTree)
	assert.Equal(t, contracts.IntegrationOpPreparing, in.Status)
	assert.Equal(t, contracts.CheckpointCandidateCreated, in.Checkpoint)
	require.Len(t, r.Attempts, 4)
	a := r.Attempts[3]
	assert.True(t, a.Manual)
	assert.Equal(t, contracts.OutcomeResolved, a.Outcome)
	assert.Equal(t, "abc1234f", a.Candidate)
	assert.Contains(t, a.Reason, "ana")
	assert.Equal(t, 4, r.AcceptedAttempt, "a failing gate does not send it back to the resolver")
	assert.Equal(t, []string{"a.go", "b.go"}, r.ChangedPaths)
	assert.Equal(t, []string{"b.go"}, r.OutsidePaths)
	assert.Contains(t, r.Summary, "ana")
	last := r.Decisions[len(r.Decisions)-1]
	assert.Equal(t, contracts.ResolutionAdoptManual, last.Decision)
	assert.Equal(t, "ana", last.By)
	assert.Equal(t, "abc1234", last.Commit)
	assert.Equal(t, "ana/merge", last.Branch)
	assert.Equal(t, contracts.ResolutionPauseBudget, last.Reason)
	assert.Contains(t, integrationSteps(get(t, c, id)), contracts.ReasonManualResolutionAdopted)
	assert.Equal(t, "preparing/candidate_created", ins.statuses()[len(ins.statuses())-1])

	step(t, c, q, circuit.StepTests, func(a contracts.RunnerAction) any {
		assert.Equal(t, "abc1234f", a.Tool.TargetCommit)
		return passedTree("abc1234f", "t9")
	})
	step(t, c, q, "review", func(a contracts.RunnerAction) any {
		assert.Contains(t, a.Agent.Prompt, "resolved by ana by hand on the branch ana/merge")
		assert.NotContains(t, a.Agent.Prompt, "an agent (")
		assert.NotContains(t, a.Agent.Prompt, "What the resolver says")
		return delivered("abc1234f", a.Agent.SessionID)
	})
	step(t, c, q, "system_tests", func(a contracts.RunnerAction) any { return passedTree("abc1234f", "t9") })
	view = get(t, c, id)
	assert.Equal(t, contracts.IntegrationOpReady, view.StoryIntegration.Status, view.StoryIntegration.Reason)
	assert.Equal(t, contracts.CheckpointChecked, view.StoryIntegration.Checkpoint)
	noWorkFor(t, q)
}

// F3.manual: the runner rejects the commit (other parents, markers, not on the
// branch). The resolution waits again for a person with the pause it had, the
// questions included, and why; the person pushes another one and it is adopted.
func TestARejectedManualResolutionLeavesThePauseAsItWas(t *testing.T) {
	c, q, _, _, id := conflictsExecution(t, integrationFlow(true))
	resolverRun(t, c, q, func(s *contracts.ResolveConflictsSpec) contracts.ResolveConflictsOutput {
		return contracts.ResolveConflictsOutput{Outcome: contracts.OutcomeNeedsHuman, NeedsHuman: &contracts.NeedsHuman{Questions: []string{"which?"}}}
	})
	require.Equal(t, contracts.ResolutionPauseAmbiguous, get(t, c, id).StoryIntegration.Resolution.Pause.Reason)

	_, err := adopt(c, id, "bad1234", "ana/merge")
	require.NoError(t, err)
	adoptRun(t, c, q, contracts.IntegrationAdoptOutput{Outcome: contracts.OutcomeResolutionRejected, Reason: "quedan marcadores de conflicto en a.go", Diagnostics: "diag"})

	in := get(t, c, id).StoryIntegration
	r := in.Resolution
	require.NotNil(t, r.Pause)
	assert.Nil(t, r.Adopting)
	assert.Equal(t, contracts.ResolutionPauseAmbiguous, r.Pause.Reason)
	assert.Equal(t, []string{"which?"}, r.Pause.Questions)
	assert.Contains(t, r.Pause.Message, "marcadores")
	assert.Contains(t, r.Pause.Message, "bad1234")
	assert.Contains(t, in.Reason, "marcadores")
	assert.Equal(t, "diag", in.Diagnostics)
	assert.Empty(t, in.Candidate, "nothing was adopted")
	assert.Len(t, r.Attempts, 1, "a rejected commit is no attempt")
	noWorkFor(t, q)

	_, err = adopt(c, id, "good123", "ana/merge")
	require.NoError(t, err)
	adoptRun(t, c, q, adoptedAs("good123f", "t9"))
	assert.Equal(t, "good123f", get(t, c, id).StoryIntegration.Candidate)
}

// F3.manual: an adoption the runner could not run (it failed, or answered
// with a commit that merges other tips) also leaves the pause for a person.
func TestAnAdoptionThatCannotRunLeavesThePause(t *testing.T) {
	ctx := context.Background()
	c, q, _, id := exhausted(t, integrationFlow(true))
	_, err := adopt(c, id, "abc1234", "ana/merge")
	require.NoError(t, err)
	lease, _ := claimFor(t, q, "r1", manualCaps)
	sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt, ErrorKind: "workspace"}
	require.NoError(t, q.Fail(ctx, sub))
	require.NoError(t, c.FailureRecorded(ctx, sub, "the repository is not readable"))
	r := get(t, c, id).StoryIntegration.Resolution
	require.NotNil(t, r.Pause)
	assert.Equal(t, contracts.ResolutionPauseBudget, r.Pause.Reason)
	assert.Contains(t, r.Pause.Message, "the repository is not readable")

	_, err = adopt(c, id, "abc1234", "ana/merge")
	require.NoError(t, err)
	out := adoptedAs("abc1234f", "t9")
	out.TargetTip = "other"
	adoptRun(t, c, q, out)
	r = get(t, c, id).StoryIntegration.Resolution
	require.NotNil(t, r.Pause, "a commit that merges other tips is not adopted")
	assert.Contains(t, r.Pause.Message, "cannot be adopted")
	assert.Empty(t, get(t, c, id).StoryIntegration.Candidate)
}

// F3.pause: every pause of the resolution accepts a manual resolution, also
// the ones with no attempt to accept (binary conflicts before any attempt).
func TestEveryPauseAcceptsAManualResolution(t *testing.T) {
	bin := contracts.IntegrationConflict{Path: "logo.png", Kind: contracts.ConflictBinary, Code: "UU"}
	setups := map[string]func(t *testing.T) (*circuit.Circuit, *work.Queue, string, string){
		contracts.ResolutionPauseBinary: func(t *testing.T) (*circuit.Circuit, *work.Queue, string, string) {
			c, q, _, _, id := conflictsExecution(t, integrationFlow(true), bin)
			return c, q, id, contracts.ResolutionPauseBinary
		},
		contracts.ResolutionPauseBudget: func(t *testing.T) (*circuit.Circuit, *work.Queue, string, string) {
			c, q, _, id := exhausted(t, integrationFlow(true))
			return c, q, id, contracts.ResolutionPauseBudget
		},
		contracts.ResolutionPauseNoReview: func(t *testing.T) (*circuit.Circuit, *work.Queue, string, string) {
			c, q, _, _, id := conflictsExecution(t, integrationFlow(false))
			resolverRun(t, c, q, resolvedAt("r1c", "t3"))
			return c, q, id, contracts.ResolutionPauseNoReview
		},
		contracts.ResolutionPauseFindings: func(t *testing.T) (*circuit.Circuit, *work.Queue, string, string) {
			c, q, _, _, id := conflictsExecution(t, integrationFlow(true))
			resolverRun(t, c, q, resolvedAt("r1c", "t3"))
			step(t, c, q, circuit.StepTests, func(a contracts.RunnerAction) any { return passedTree("r1c", "t3") })
			step(t, c, q, "review", func(a contracts.RunnerAction) any {
				out := delivered("r1c", a.Agent.SessionID)
				out.Findings = []contracts.Finding{{Severity: "blocker", Title: "scope"}}
				return out
			})
			return c, q, id, contracts.ResolutionPauseFindings
		},
	}
	for name, setup := range setups {
		t.Run(name, func(t *testing.T) {
			c, q, id, reason := setup(t)
			require.Equal(t, reason, get(t, c, id).StoryIntegration.Resolution.Pause.Reason)
			_, err := adopt(c, id, "abc1234", "ana/merge")
			require.NoError(t, err)
			adoptRun(t, c, q, adoptedAs("abc1234f", "t9"))
			in := get(t, c, id).StoryIntegration
			assert.Nil(t, in.Resolution.Pause)
			assert.Equal(t, "abc1234f", in.Candidate)
			assert.Equal(t, contracts.IntegrationOpPreparing, in.Status)
			lease, _ := claimFor(t, q, "r1", manualCaps)
			assert.NotEmpty(t, lease.WorkItemID, "the gate goes on")
		})
	}
}

// F3.manual + F3.R11: the manual resolution fails its tests. It does not go
// back to the resolver: the operation fails with its candidate and the person
// integrates it with a reason.
func TestAManualResolutionWhoseTestsFailCanBeOverridden(t *testing.T) {
	c, q, _, id := exhausted(t, integrationFlow(true))
	_, err := adopt(c, id, "abc1234", "ana/merge")
	require.NoError(t, err)
	adoptRun(t, c, q, adoptedAs("abc1234f", "t9"))
	testsFail(t, c, q, "abc1234f", "t9")

	in := get(t, c, id).StoryIntegration
	assert.Equal(t, contracts.IntegrationOpFailed, in.Status, in.Reason)
	assert.Contains(t, in.Reason, "that a person accepted")
	assert.Equal(t, "abc1234f", in.Candidate)
	noWorkFor(t, q)

	view, err := override(c, id, "abc1234f", "las pruebas dependen de un servicio externo")
	require.NoError(t, err)
	assert.Equal(t, contracts.IntegrationOpReady, view.StoryIntegration.Status)
	_, err = c.PublishIntegration(context.Background(), id, circuit.IntegrationPublishRequest{OperationID: "IO-1", Candidate: "abc1234f"})
	require.NoError(t, err)
}

// The result of an adoption the integration no longer awaits (it was cancelled
// meanwhile) is ignored.
func TestACancelledIntegrationIgnoresTheAdoption(t *testing.T) {
	c, q, _, id := exhausted(t, integrationFlow(true))
	_, err := adopt(c, id, "abc1234", "ana/merge")
	require.NoError(t, err)
	lease, _ := claimFor(t, q, "r1", manualCaps)
	require.Equal(t, contracts.KindIntegrationAdopt, lease.Kind)
	_, err = c.CancelIntegration(context.Background(), id, "IO-1")
	require.NoError(t, err)
	complete(t, c, q, lease, adoptedAs("abc1234f", "t9"))
	in := get(t, c, id).StoryIntegration
	assert.Equal(t, contracts.IntegrationOpCancelled, in.Status)
	assert.Empty(t, in.Candidate, "the result of the adoption is ignored")
}
