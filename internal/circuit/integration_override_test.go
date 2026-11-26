package circuit_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/internal/work"
	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

// failedReview takes the integration IO-1 of a candidate m1 (another tree)
// to a review with a blocking finding: the operation failed on its checks.
func failedReview(t *testing.T) (*circuit.Circuit, *work.Queue, *fakePublications, *fakeIntegrations, string) {
	t.Helper()
	c, q, pubs, ins, id := readyExecution(t, true)
	prepareIO1(t, c, id)
	preparation(t, c, q, mergedAt("m4in", "t2"))
	step(t, c, q, circuit.StepTests, func(a contracts.RunnerAction) any { return passedTree("m1", "t2") })
	step(t, c, q, "review", func(a contracts.RunnerAction) any {
		out := delivered("m1", a.Agent.SessionID)
		out.Findings = []contracts.Finding{{Severity: "should", Title: "No test pins the complexity"}}
		return out
	})
	in := get(t, c, id).StoryIntegration
	require.Equal(t, contracts.IntegrationOpFailed, in.Status, in.Reason)
	return c, q, pubs, ins, id
}

func override(c *circuit.Circuit, id, candidate, reason string) (contracts.ExecutionView, error) {
	return c.OverrideIntegration(context.Background(), id, circuit.IntegrationOverrideRequest{OperationID: "IO-1", Candidate: candidate, By: "ana", Reason: reason})
}

// A person can integrate a candidate whose check failed: the operation is
// ready to be published again, the check stays failed, and the report says
// who decided, why and what failed.
func TestIntegrationOverrideAcceptsAFailedCandidate(t *testing.T) {
	c, q, pubs, ins, id := failedReview(t)
	reports := len(pubs.reports)

	view, err := override(c, id, "m1", "  el hallazgo es solo un test que falta  ")
	require.NoError(t, err)
	in := view.StoryIntegration
	assert.Equal(t, contracts.IntegrationOpReady, in.Status)
	assert.Equal(t, contracts.CheckpointChecked, in.Checkpoint)
	assert.Empty(t, in.Reason)
	require.NotNil(t, in.Override)
	assert.Equal(t, "ana", in.Override.By)
	assert.Equal(t, "el hallazgo es solo un test que falta", in.Override.Reason)
	assert.Equal(t, []string{"review"}, in.Override.Checks)
	assert.Contains(t, in.Override.Failure, "No test pins the complexity")
	assert.Equal(t, contracts.CheckFailed, evidenceOf(t, view, "review", workflowdef.ScopeIntegration, "").Status, "an ignored check is never a pass")
	assert.Equal(t, "ready/checked", strings.Join(ins.statuses()[len(ins.statuses())-1:], ""))

	require.Greater(t, len(pubs.reports), reports, "the report is brought up to date")
	last := pubs.reports[len(pubs.reports)-1]
	assert.False(t, last.Final, "the report is open again until the operation ends")
	require.NotNil(t, last.Content.Override)
	assert.Equal(t, []string{"review"}, last.Content.Override.Checks)
	var review contracts.MergeReportCheck
	for _, ch := range last.Content.Checks {
		if ch.ID == "review" {
			review = ch
		}
	}
	assert.Equal(t, contracts.CheckFailed, review.Status)

	// Asked again it answers as it is, and the candidate is published as any other.
	again, err := override(c, id, "m1", "otra vez")
	require.NoError(t, err)
	assert.Equal(t, in.Override, again.StoryIntegration.Override, "the first decision stands")
	_, err = c.PublishIntegration(context.Background(), id, circuit.IntegrationPublishRequest{OperationID: "IO-1", Candidate: "m1"})
	require.NoError(t, err)
	assert.Equal(t, contracts.IntegrationOpPublishing, get(t, c, id).StoryIntegration.Status)
	_ = q
}

func TestIntegrationOverridePreconditions(t *testing.T) {
	t.Run("needs the candidate and a reason", func(t *testing.T) {
		c, _, _, _, id := failedReview(t)
		_, err := override(c, id, "other", "porque sí")
		assert.ErrorIs(t, err, circuit.ErrConflict)
		_, err = override(c, id, "m1", "   ")
		assert.ErrorIs(t, err, circuit.ErrConflict)
		assert.Equal(t, contracts.IntegrationOpFailed, get(t, c, id).StoryIntegration.Status)
	})
	t.Run("only a failed operation", func(t *testing.T) {
		c, q, _, _, id := readyExecution(t, true)
		prepareIO1(t, c, id)
		preparation(t, c, q, mergedAt("b4se", "t1"))
		require.Equal(t, contracts.IntegrationOpReady, get(t, c, id).StoryIntegration.Status)
		_, err := override(c, id, "m1", "no hace falta")
		assert.ErrorIs(t, err, circuit.ErrConflict)
	})
	t.Run("not one that failed without a candidate", func(t *testing.T) {
		c, q, _, _, id := readyExecution(t, true)
		prepareIO1(t, c, id)
		preparation(t, c, q, contracts.IntegrationPrepareOutput{Outcome: contracts.OutcomeOperationalError, Reason: "git exploded"})
		require.Equal(t, contracts.IntegrationOpFailed, get(t, c, id).StoryIntegration.Status)
		_, err := override(c, id, "", "adelante")
		assert.ErrorIs(t, err, circuit.ErrConflict)
	})
	t.Run("a platform that cannot record it leaves it failed", func(t *testing.T) {
		c, _, _, ins, id := failedReview(t)
		ins.fail = assert.AnError
		_, err := override(c, id, "m1", "adelante")
		require.Error(t, err)
		in := get(t, c, id).StoryIntegration
		assert.Equal(t, contracts.IntegrationOpFailed, in.Status)
		assert.Nil(t, in.Override)
	})
}

// With a gate that leaves the review out, a merge without conflicts is not
// reviewed again: only the tests run on the candidate.
func TestIntegrationGateWithoutReviewSkipsItOnACleanMerge(t *testing.T) {
	c, q := setup(t)
	pubs, ins := &fakePublications{}, &fakeIntegrations{}
	c.SetPublications(pubs)
	c.SetIntegrations(ins)
	flow := strings.Replace(integrationFlow(true), `"unit": [`, `"gates": {"integration": {"check_types": ["unit", "system"]}},
  "unit": [`, 1)
	execution, err := c.Create(context.Background(), finalizeExecution(flow))
	require.NoError(t, err)
	implementTask(t, c, q, "c1", "agent_1", "b4se", "t1")
	step(t, c, q, "review", func(a contracts.RunnerAction) any { return delivered("c1", a.Agent.SessionID) })
	publishPhase(t, c, q, contracts.PublishPrepare, prepared1("s1", "t1", "b4se"))
	publishPhase(t, c, q, contracts.PublishAdvance, publishedAt("s1", "t1"))
	systemTests(t, c, q, "s1", nil)
	prepareIO1(t, c, execution.ID)
	preparation(t, c, q, mergedAt("m4in", "t2"))
	step(t, c, q, circuit.StepTests, func(a contracts.RunnerAction) any { return passedTree("m1", "t2") })
	step(t, c, q, "system_tests", func(a contracts.RunnerAction) any { return passedTree("m1", "t2") })

	in := get(t, c, execution.ID).StoryIntegration
	assert.Equal(t, contracts.IntegrationOpReady, in.Status, in.Reason)
	noWork(t, q)
}

// A candidate that exists can be integrated whatever made the operation fail,
// not only a failed check: here the branch of the idea was held by another
// operation when the gate was about to run.
func TestIntegrationOverrideOfAFailureThatWasNotACheck(t *testing.T) {
	c, q, pubs, _, id := readyExecution(t, true)
	prepareIO1(t, c, id)
	pubs.other = true
	preparation(t, c, q, mergedAt("m4in", "t2"))
	in := get(t, c, id).StoryIntegration
	require.Equal(t, contracts.IntegrationOpFailed, in.Status)
	require.Contains(t, in.Reason, "held by another operation")

	pubs.other = false
	view, err := override(c, id, "m1", "el otro proceso ya terminó")
	require.NoError(t, err)
	assert.Equal(t, contracts.IntegrationOpReady, view.StoryIntegration.Status)
	require.NotNil(t, view.StoryIntegration.Override)
	assert.Empty(t, view.StoryIntegration.Override.Checks, "no check failed")
	assert.Contains(t, view.StoryIntegration.Override.Failure, "held by another operation")
}

// The reviewer of a candidate is told which checks already passed on that
// exact commit, so that it does not run the whole suite again; nothing is
// said of a check that failed or of the review itself.
func TestIntegrationReviewerIsToldWhatAlreadyPassed(t *testing.T) {
	c, q, _, _, id := readyExecution(t, true)
	prepareIO1(t, c, id)
	preparation(t, c, q, mergedAt("m4in", "t2"))
	step(t, c, q, circuit.StepTests, func(a contracts.RunnerAction) any { return passedTree("m1", "t2") })
	reviewer := step(t, c, q, "review", func(a contracts.RunnerAction) any { return delivered("m1", a.Agent.SessionID) })
	require.NotNil(t, reviewer.Agent)
	assert.Contains(t, reviewer.Agent.Prompt, "## Checks already passed on this commit")
	assert.Contains(t, reviewer.Agent.Prompt, "unit-tests (unit)")
	assert.Contains(t, reviewer.Agent.Prompt, "Do not run the whole test suite again")
	assert.NotContains(t, reviewer.Agent.Prompt, "review (review)")
}
