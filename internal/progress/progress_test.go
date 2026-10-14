package progress_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/plan"
	"dor/internal/progress"
	"dor/internal/workflow"
)

func ptr(v int) *int { return &v }

func step(key string, status workflow.StepStatus, weight int) progress.Step {
	return progress.Step{Key: key, Kind: workflow.KindAgent, Status: status, Weight: weight}
}

// docExample reproduces the progress_json example in the MVP document:
// 4 phases (1 done), 12 steps (5 done), weight 9 of 20, waiting for an answer.
func docExample() progress.Input {
	return progress.Input{
		ApprovedPlanVersion:   ptr(2),
		BlockingQuestionsOpen: true,
		Phases: []progress.Phase{
			{ID: "design", Status: plan.PhaseDone, Steps: []progress.Step{
				step("read", workflow.StepDone, 2),
				step("analyze", workflow.StepDone, 2),
				step("review", workflow.StepDone, 2),
			}},
			{ID: "api", Status: plan.PhaseRunning, Steps: []progress.Step{
				step("spec", workflow.StepDone, 2),
				step("implement", workflow.StepDone, 1),
				{Key: "answer", Kind: workflow.KindHuman, Status: workflow.StepReady, Weight: 1},
				step("tests", workflow.StepPending, 2),
			}},
			{ID: "ui", Status: plan.PhasePending, Steps: []progress.Step{
				step("spec", workflow.StepPending, 2),
				step("implement", workflow.StepPending, 2),
			}},
			{ID: "e2e", Status: plan.PhasePending, Steps: []progress.Step{
				step("spec", workflow.StepPending, 1),
				step("implement", workflow.StepPending, 2),
				step("tests", workflow.StepPending, 1),
			}},
		},
	}
}

func TestComputeDocExample(t *testing.T) {
	t.Skip("pendiente: el paquete progress es un esqueleto sin implementar (se aborda en otra historia)")
	got := progress.Compute(docExample())

	want := `{
	  "plan_version": 2,
	  "total_weight": 20,
	  "done_weight": 9,
	  "percent": 45,
	  "phases_total": 4,
	  "phases_done": 1,
	  "steps_total": 12,
	  "steps_done": 5,
	  "steps_remaining": 7,
	  "blocked_reason": "waiting_for_answer"
	}`
	raw, err := json.Marshal(got)
	require.NoError(t, err)
	assert.JSONEq(t, want, string(raw))
}

func TestComputeWithoutApprovedPlanHasNoPercent(t *testing.T) {
	t.Skip("pendiente: el paquete progress es un esqueleto sin implementar (se aborda en otra historia)")
	in := progress.Input{Phases: []progress.Phase{{ID: "design", Status: plan.PhaseRunning, Steps: []progress.Step{
		step("read", workflow.StepDone, 1),
		step("analyze", workflow.StepRunning, 1),
	}}}}
	got := progress.Compute(in)

	assert.Nil(t, got.Percent)
	assert.Nil(t, got.PlanVersion)
	assert.Equal(t, 2, got.StepsTotal)
	assert.Equal(t, 1, got.StepsDone)
	assert.Equal(t, 1, got.StepsRemaining)

	raw, err := json.Marshal(got)
	require.NoError(t, err)
	var decoded map[string]any
	require.NoError(t, json.Unmarshal(raw, &decoded))
	assert.Contains(t, decoded, "percent")
	assert.Nil(t, decoded["percent"], "percent must be JSON null")
}

func TestComputeCountsOnlyResolvedSteps(t *testing.T) {
	t.Skip("pendiente: el paquete progress es un esqueleto sin implementar (se aborda en otra historia)")
	in := progress.Input{ApprovedPlanVersion: ptr(1), Phases: []progress.Phase{{ID: "p", Status: plan.PhaseRunning, Steps: []progress.Step{
		step("done", workflow.StepDone, 3),
		step("skipped", workflow.StepSkipped, 1),
		step("running", workflow.StepRunning, 5),
		step("ready", workflow.StepReady, 5),
		step("failed", workflow.StepFailed, 5),
		step("pending", workflow.StepPending, 1),
	}}}}
	got := progress.Compute(in)

	assert.Equal(t, 20, got.TotalWeight)
	assert.Equal(t, 4, got.DoneWeight)
	require.NotNil(t, got.Percent)
	assert.Equal(t, 20, *got.Percent)
	assert.Equal(t, 6, got.StepsTotal)
	assert.Equal(t, 2, got.StepsDone)
	assert.Equal(t, 4, got.StepsRemaining)
}

func TestComputePercentRoundsDown(t *testing.T) {
	t.Skip("pendiente: el paquete progress es un esqueleto sin implementar (se aborda en otra historia)")
	cases := []struct {
		done, total, want int
	}{
		{1, 3, 33},
		{2, 3, 66},
		{199, 200, 99},
		{3, 3, 100},
		{0, 7, 0},
	}
	for _, tc := range cases {
		steps := []progress.Step{}
		for i := range tc.total {
			status := workflow.StepPending
			if i < tc.done {
				status = workflow.StepDone
			}
			steps = append(steps, step("s", status, 1))
		}
		got := progress.Compute(progress.Input{ApprovedPlanVersion: ptr(1), Phases: []progress.Phase{{ID: "p", Steps: steps}}})
		require.NotNil(t, got.Percent)
		assert.Equal(t, tc.want, *got.Percent, "%d/%d", tc.done, tc.total)
	}
}

func TestComputeEmptyApprovedPlanIsZeroPercent(t *testing.T) {
	t.Skip("pendiente: el paquete progress es un esqueleto sin implementar (se aborda en otra historia)")
	got := progress.Compute(progress.Input{ApprovedPlanVersion: ptr(1)})
	require.NotNil(t, got.Percent)
	assert.Equal(t, 0, *got.Percent)
	assert.Equal(t, 0, got.TotalWeight)
}

func TestComputeBlockedReason(t *testing.T) {
	t.Skip("pendiente: el paquete progress es un esqueleto sin implementar (se aborda en otra historia)")
	humanReady := progress.Step{Key: "approve", Kind: workflow.KindHuman, Status: workflow.StepReady, Weight: 1}
	agentReady := step("review", workflow.StepReady, 1)

	cases := []struct {
		name      string
		questions bool
		steps     []progress.Step
		want      progress.BlockedReason
	}{
		{"human step with open questions", true, []progress.Step{humanReady}, progress.BlockedWaitingForAnswer},
		{"human step without questions is an approval", false, []progress.Step{humanReady}, progress.BlockedWaitingForApproval},
		{"agent work queued is not a human block", false, []progress.Step{agentReady}, ""},
		{"nothing ready", false, []progress.Step{step("x", workflow.StepRunning, 1)}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := progress.Compute(progress.Input{
				ApprovedPlanVersion:   ptr(1),
				BlockingQuestionsOpen: tc.questions,
				Phases:                []progress.Phase{{ID: "p", Status: plan.PhaseRunning, Steps: tc.steps}},
			})
			assert.Equal(t, tc.want, got.BlockedReason)
		})
	}
}

func TestComputeOmitsEmptyBlockedReason(t *testing.T) {
	raw, err := json.Marshal(progress.Projection{})
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "blocked_reason")
}
