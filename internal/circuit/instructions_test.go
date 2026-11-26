package circuit_test

import (
	"context"
	"testing"
	"time"

	"dor/internal/circuit"
	"dor/pkg/contracts"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The instructions of an agent step carry the skills active in it, without the
// context of the prompt, and what people said while planning and executing.
func TestAgentStepsCarryTheInstructionsOfTheirTask(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	req := flowExecution(testFlow)
	req.StoryID = "I-1"
	req.StoryContext = &contracts.StoryContext{
		Notes:   []string{"No new dependencies"},
		Answers: []contracts.AnsweredQuestion{{Question: "Which CLI?", Answer: "cobra"}},
	}
	execution, err := c.Create(ctx, req)
	require.NoError(t, err)

	first := step(t, c, q, "implement", func(a contracts.RunnerAction) any {
		return asks("base0", a.Agent.SessionID, "Which storage?")
	})
	in := first.Agent.Instructions
	require.NotNil(t, in)
	assert.Equal(t, "I-1", in.StoryID)
	assert.Equal(t, "sub", in.TaskID)
	require.Len(t, in.Skills, 1)
	assert.Equal(t, "implementer@1", in.SkillRefs())
	assert.Equal(t, "sha-impl", in.Skills[0].Sha256)
	assert.Contains(t, in.Skills[0].Content, "Add Sub")
	assert.NotContains(t, in.Render(), "scope sub", "the .md of the task is in the prompt only")
	assert.Equal(t, req.StoryContext.Notes, in.Notes)
	assert.Equal(t, req.StoryContext.Answers, in.Answers)
	assert.Empty(t, in.Decisions)

	_, err = c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Answers: []string{"Postgres"}, Note: "keep it simple"})
	require.NoError(t, err)
	resumed := step(t, c, q, "implement", func(a contracts.RunnerAction) any { return delivered("A", a.Agent.SessionID) })
	in = resumed.Agent.Instructions
	require.NotNil(t, in)
	assert.Equal(t, []contracts.AnsweredQuestion{{Question: "Which CLI?", Answer: "cobra"}, {Question: "Which storage?", Answer: "Postgres"}}, in.Answers)
	assert.Equal(t, []string{"implement: keep it simple"}, in.Decisions)
	text := in.Render()
	for _, want := range []string{"## Skills", "### implementer@1 (sha256 sha-impl)", "## Notes of the user", "No new dependencies", "## Questions and answers", "Postgres", "## Decisions of people", "keep it simple"} {
		assert.Contains(t, text, want)
	}
}

// The decisions on a redesign reach the agents of what follows: its
// rejection, and its acceptance with the choice changed while the execution
// waited for the plan. The new plan replaces what was said while planning, and
// all of it survives a restart of the server.
func TestInstructionsAfterARedesign(t *testing.T) {
	ctx := context.Background()
	t.Run("rejected", func(t *testing.T) {
		c, q := setup(t)
		execution, err := c.Create(ctx, flowExecution(testFlow))
		require.NoError(t, err)
		step(t, c, q, "implement", func(a contracts.RunnerAction) any { return redesigns("base0", a.Agent.SessionID) })
		_, err = c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionReject, Note: "a queue is out of scope"})
		require.NoError(t, err)
		_, action := claimFor(t, q, "r1", caps("opus", "haiku"))
		require.NotNil(t, action.Agent.Instructions)
		assert.Equal(t, []string{`implement: redesign requested ("the plan needs a queue"): reject — a queue is out of scope`}, action.Agent.Instructions.Decisions)
	})
	t.Run("continued and replanned", func(t *testing.T) {
		c, q := setup(t)
		store := circuit.NewMemStore()
		require.NoError(t, c.Restore(ctx, store))
		execution := redesignAtUnit2(t, c, q)
		for _, resp := range []contracts.ExecutionHumanResponse{
			{Decision: contracts.DecisionContinue, Note: "go with the queue"},
			{Decision: contracts.DecisionRestart},
			{Decision: contracts.DecisionContinue, Note: "keep the first unit after all"},
		} {
			_, err := c.Respond(ctx, execution.ID, resp)
			require.NoError(t, err)
		}
		_, err := c.Replan(ctx, execution.ID, "the new plan", []contracts.ExecutionTask{
			{ID: "sub", Title: "Add Sub", Spec: "scope sub"},
			{ID: "queue", Title: "Add a queue", Spec: "scope queue"},
		}, contracts.StoryContext{Notes: []string{"said while replanning"}})
		require.NoError(t, err)

		restarted := circuit.New(q, func() time.Time { return t0 })
		require.NoError(t, restarted.Restore(ctx, store))
		lease, action := claimFor(t, q, "r1", caps("opus"))
		complete(t, restarted, q, lease, delivered("c2", action.Agent.SessionID))
		step(t, restarted, q, "unit_tests", func(contracts.RunnerAction) any { return tested(contracts.OutcomeTestsFailed, "c2") })
		_, fix := claimFor(t, q, "r1", caps("opus"))
		in := fix.Agent.Instructions
		require.NotNil(t, in)
		assert.Equal(t, []string{"said while replanning"}, in.Notes)
		prefix := `implement: redesign requested ("the plan needs a queue"): `
		assert.Equal(t, []string{prefix + "continue — go with the queue", prefix + "restart", prefix + "continue — keep the first unit after all"}, in.Decisions)
	})
}

// A stop says nothing to an agent; what a replaced execution heard comes first.
func TestSaidWhileRunning(t *testing.T) {
	view := contracts.ExecutionView{
		InheritedContext: &contracts.StoryContext{Decisions: []string{"earlier"}},
		PauseHistory: []contracts.ExecutionPause{
			{StepID: "implement", Questions: []string{"Which?"}, Response: &contracts.ExecutionHumanResponse{Answers: []string{"this"}}},
			{StepID: "review", Response: &contracts.ExecutionHumanResponse{Decision: contracts.DecisionStop, Note: "enough"}},
		},
	}
	assert.Equal(t, contracts.StoryContext{Answers: []contracts.AnsweredQuestion{{Question: "Which?", Answer: "this"}}, Decisions: []string{"earlier"}}, view.SaidWhileRunning())
}
