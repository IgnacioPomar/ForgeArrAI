package planning_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/internal/space"
	"dor/pkg/contracts"
)

const (
	baseOne = "1111111111111111111111111111111111111111"
	baseTwo = "2222222222222222222222222222222222222222"
)

// notebookWithCode is a notebook with a source repository, so that its ideas
// have code and run with a branch per idea.
func (e *env) notebookWithCode() string {
	e.t.Helper()
	e.svc.SetExecutions(circuit.New(e.queue, func() time.Time { return e.now }))
	e.svc.RunnerSeen(e.ctx, "runner-1", implementCaps, nil)
	spaces := space.New(e.pool, time.Now, nil)
	nb, err := spaces.Create(e.ctx, contracts.CreateSpaceRequest{ParentID: ptrTo(space.PersonalID), Type: "service", Name: "api"})
	require.NoError(e.t, err)
	_, err = spaces.AddRepository(e.ctx, nb.ID, contracts.AddRepositoryRequest{Role: "source", URL: "https://git.example.com/api.git"})
	require.NoError(e.t, err)
	return nb.ID
}

// planRound runs one round of the planner that read the code at base.
func (e *env) planRound(storyID, base, status string, questions ...contracts.PlanQuestion) contracts.RunnerAction {
	e.t.Helper()
	_, err := e.svc.StartRound(e.ctx, storyID, "", contracts.StartRoundRequest{})
	require.NoError(e.t, err)
	lease, action := e.claim(contracts.KindPlan)
	out := planOutput("s1", status, questions...)
	out.BaseCommit = base
	out.Result.Tasks = nil
	e.publish(lease, out)
	return action
}

// A round plans on the code as it is now and records it with its plan; the
// plan says whether the base moved since the one before.
func TestPlansRecordTheBaseTheyReadAndWhetherItMoved(t *testing.T) {
	e := setup(t)
	story, err := e.svc.CreateStory(e.ctx, contracts.CreateStoryRequest{Body: "Add Sub.", SpaceID: e.notebookWithCode(), MaxRounds: 5})
	require.NoError(t, err)

	first := e.planRound(story.ID, baseOne, contracts.PlanNeedsAnswers, cliQuestion)
	second := e.planRound(story.ID, baseOne, contracts.PlanNeedsAnswers, cliQuestion)
	third := e.planRound(story.ID, baseTwo, contracts.PlanReady)
	for _, a := range []contracts.RunnerAction{first, second, third} {
		assert.Equal(t, "main", a.Workspace.BaseRef, "every round reads the branch as it is now")
	}

	view := e.get(story.ID)
	require.Len(t, view.Plans, 3)
	assert.Equal(t, baseTwo, view.BaseCommit)
	assert.Equal(t, []string{baseOne, baseOne, baseTwo}, []string{view.Plans[0].BaseCommit, view.Plans[1].BaseCommit, view.Plans[2].BaseCommit})
	assert.Equal(t, []bool{false, false, true}, []bool{view.Plans[0].BaseChanged, view.Plans[1].BaseChanged, view.Plans[2].BaseChanged})
}

// The branch of the idea is only created from the base of the plan that is
// executed, unless a person accepts the change.
func TestExecuteExpectsTheBaseOfThePlan(t *testing.T) {
	for _, accept := range []bool{false, true} {
		e := setup(t)
		story, err := e.svc.CreateStory(e.ctx, contracts.CreateStoryRequest{Body: "Add Sub.", SpaceID: e.notebookWithCode(), MaxRounds: 5})
		require.NoError(t, err)
		e.planRound(story.ID, baseTwo, contracts.PlanReady)
		e.predatePolicy(story.ID, 1)
		require.NoError(t, e.svc.Approve(e.ctx, story.ID, 1))

		_, err = e.svc.Execute(e.ctx, story.ID, contracts.ExecuteRequest{Model: "claude-haiku-5-5", AcceptBaseChange: accept})
		require.NoError(t, err)
		claimed, err := e.queue.ClaimFor(e.ctx, "runner-1", implementCaps)
		require.NoError(t, err)
		var action contracts.RunnerAction
		require.NoError(t, json.Unmarshal(claimed.Payload, &action))
		require.NotNil(t, action.Workspace)
		if accept {
			assert.Empty(t, action.Workspace.StoryExpectedBase)
		} else {
			assert.Equal(t, baseTwo, action.Workspace.StoryExpectedBase)
		}
	}
}

func TestAReviewReadsTheBaseOfThePlanItReviews(t *testing.T) {
	e := setup(t)
	story, err := e.svc.CreateStory(e.ctx, contracts.CreateStoryRequest{Body: "Add Sub.", SpaceID: e.notebookWithCode(), MaxRounds: 5})
	require.NoError(t, err)
	e.planRound(story.ID, baseOne, contracts.PlanNeedsAnswers, cliQuestion)
	e.planRound(story.ID, baseTwo, contracts.PlanReady)

	_, err = e.svc.StartReview(e.ctx, story.ID, "", contracts.StartReviewRequest{PlanVersion: 1, Model: "gpt-x"})
	require.NoError(t, err)
	_, action := e.claim(contracts.KindReview)
	assert.Equal(t, baseOne, action.Workspace.BaseRef, "not the base the later plan read")
}
