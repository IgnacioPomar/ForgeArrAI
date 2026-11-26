package planning_test

import (
	"encoding/json"
	"testing"
	"time"

	"dor/internal/work"
	"dor/internal/workflows"
	"dor/pkg/contracts"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The notes and the answers of the planning reach the instructions of the
// agent of the execution.
func TestAgentInstructionsCarryWhatTheUserSaidWhilePlanning(t *testing.T) {
	e := setupImpl(t)
	story := e.story(5)
	_, err := e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindPlan)
	e.publish(lease, planOutput("s1", contracts.PlanNeedsAnswers, cliQuestion))
	require.NoError(t, e.svc.SubmitAnswers(e.ctx, story.ID, "", contracts.AnswersRequest{Round: 1,
		Answers: []contracts.AnswerInput{{QuestionID: "cli-input", Selected: []string{"args"}}}, Notes: []string{"No new dependencies"}}))
	_, err = e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, _ = e.claim(contracts.KindPlan)
	e.publish(lease, planOutput("s1", contracts.PlanReady))
	err = e.svc.Approve(e.ctx, story.ID, 2)
	require.NoError(t, err)
	e.execute(story.ID)

	var action contracts.RunnerAction
	require.NoError(t, json.Unmarshal(e.claimAgent().Payload, &action))
	in := action.Agent.Instructions
	require.NotNil(t, in)
	assert.Equal(t, story.ID, in.StoryID)
	assert.Equal(t, []string{"No new dependencies"}, in.Notes)
	require.Len(t, in.Answers, 1)
	assert.NotEmpty(t, in.Answers[0].Question)
	assert.NotEmpty(t, in.Answers[0].Answer)
}

// A call records the skills and the hash of its instructions only once the
// runner confirms it applied them: not while it runs (an older runner is not
// sent them), nor when it ends without the confirmation.
func TestInstructionsAreRecordedOnlyWhenTheRunnerConfirmsThem(t *testing.T) {
	for _, tc := range []struct {
		name                string
		succeeds, confirmed bool
	}{
		{"delivery of an older runner", true, false},
		{"confirmed delivery", true, true},
		{"failure of an older runner or before the CLI ran", false, false},
		{"confirmed failure", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := setupImpl(t)
			flowSvc := workflows.New(e.pool, nil, time.Now, nil)
			e.svc.SetFlows(flowSvc)
			publishV3Default(t, flowSvc)
			execution := e.execute(e.approvedStory("").ID)
			lease := e.claimAgent()
			var action contracts.RunnerAction
			require.NoError(t, json.Unmarshal(lease.Payload, &action))
			require.NotNil(t, action.Agent.Instructions)
			require.Equal(t, "implementer@1", action.Agent.Instructions.SkillRefs())
			check := func(applied bool) {
				calls := e.executionCalls(execution.ID)
				require.Len(t, calls, 1)
				var refs map[string]any
				if len(calls[0].InputRefs) > 0 {
					require.NoError(t, json.Unmarshal(calls[0].InputRefs, &refs))
				}
				if applied {
					assert.Equal(t, "implementer@1", calls[0].SkillRef)
					assert.Equal(t, action.Agent.Instructions.Sha256(), refs["instructions_sha256"])
				} else {
					assert.Empty(t, calls[0].SkillRef)
					assert.NotContains(t, refs, "instructions_sha256")
				}
			}
			check(false) // running
			sha := ""
			if tc.confirmed {
				sha = action.Agent.Instructions.Sha256()
			}
			if tc.succeeds {
				e.complete(lease, contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: "abc123def456", SessionID: "sess",
					Handoff: json.RawMessage(`{"summary":"hecho","commit":"abc123def456"}`), InstructionsSha256: sha})
			} else {
				metrics, err := json.Marshal(contracts.FailureMetrics{DurationMS: 5, InstructionsSha256: sha})
				require.NoError(t, err)
				sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt, ErrorKind: "agent_failed", Metrics: metrics}
				require.NoError(t, e.queue.Fail(e.ctx, sub))
				require.NoError(t, e.executions.FailureRecorded(e.ctx, sub, "boom"))
				require.NoError(t, e.svc.FailureRecorded(e.ctx, sub, "boom"))
			}
			check(tc.confirmed)
		})
	}
}

// An accepted redesign tells the planner with a note of the platform, which is
// not a note of the user: the agents of the new plan get what the person
// decided as a decision, with continue (the same execution) and with restart
// (a new one, which has none of the pauses of the old).
func TestInstructionsAfterAnAcceptedRedesign(t *testing.T) {
	for _, decision := range []string{contracts.DecisionContinue, contracts.DecisionRestart} {
		t.Run(decision, func(t *testing.T) {
			e := setupImpl(t)
			story, execution := e.redesignedCodeStory()
			_, err := e.svc.AcceptRedesign(e.ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: decision, Note: "keep the parser small"})
			require.NoError(t, err)
			e.approveReplan(story.ID, "sub", "parser", "cli")

			var action contracts.RunnerAction
			require.NoError(t, json.Unmarshal(e.claimAgent().Payload, &action))
			in := action.Agent.Instructions
			require.NotNil(t, in)
			assert.Empty(t, in.Notes, "the user wrote no note")
			require.Len(t, in.Decisions, 1)
			assert.Contains(t, in.Decisions[0], "redesign requested")
			assert.Contains(t, in.Decisions[0], decision+" — keep the parser small")
			assert.NotContains(t, in.Render(), "replan the rest")
		})
	}
}
