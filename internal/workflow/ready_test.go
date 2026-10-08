package workflow_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"dor/internal/workflow"
)

func steps(pairs ...any) map[string]workflow.StepState {
	out := map[string]workflow.StepState{}
	for i := 0; i < len(pairs); i += 2 {
		out[pairs[i].(string)] = workflow.StepState{Status: pairs[i+1].(workflow.StepStatus)}
	}
	return out
}

func TestEvaluateDesignFlow(t *testing.T) {
	def := loadFixture(t, "design.v1.json")
	noQuestions := map[workflow.Predicate]bool{workflow.PredBlockingQuestionsOpen: false}
	withQuestions := map[workflow.Predicate]bool{workflow.PredBlockingQuestionsOpen: true}

	cases := []struct {
		name          string
		state         workflow.State
		wantReady     []string
		wantSatisfied []string
	}{
		{
			name:      "initial state offers only read",
			state:     workflow.State{Facts: noQuestions},
			wantReady: []string{"read"},
		},
		{
			name:      "read done offers analyze",
			state:     workflow.State{Steps: steps("read", workflow.StepDone), Facts: noQuestions},
			wantReady: []string{"analyze"},
		},
		{
			name:          "no blocking questions auto-satisfies answer and offers review",
			state:         workflow.State{Steps: steps("read", workflow.StepDone, "analyze", workflow.StepDone), Facts: noQuestions},
			wantReady:     []string{"review"},
			wantSatisfied: []string{"answer"},
		},
		{
			name:      "blocking questions wait for the human answer",
			state:     workflow.State{Steps: steps("read", workflow.StepDone, "analyze", workflow.StepDone), Facts: withQuestions},
			wantReady: []string{"answer"},
		},
		{
			name: "answered questions offer review",
			state: workflow.State{
				Steps: steps("read", workflow.StepDone, "analyze", workflow.StepDone, "answer", workflow.StepDone),
				Facts: noQuestions,
			},
			wantReady: []string{"review"},
		},
		{
			name: "previously skipped answer counts as resolved",
			state: workflow.State{
				Steps: steps("read", workflow.StepDone, "analyze", workflow.StepDone, "answer", workflow.StepSkipped),
				Facts: noQuestions,
			},
			wantReady: []string{"review"},
		},
		{
			name: "approval waits for resolve",
			state: workflow.State{
				Steps: steps("read", workflow.StepDone, "analyze", workflow.StepDone, "answer", workflow.StepSkipped,
					"review", workflow.StepDone, "resolve", workflow.StepDone),
				Facts: noQuestions,
			},
			wantReady: []string{"approve"},
		},
		{
			name:  "running step is not offered again",
			state: workflow.State{Steps: steps("read", workflow.StepRunning), Facts: noQuestions},
		},
		{
			name:  "ready step already queued is not offered again",
			state: workflow.State{Steps: steps("read", workflow.StepReady), Facts: noQuestions},
		},
		{
			name: "everything done offers nothing",
			state: workflow.State{
				Steps: steps("read", workflow.StepDone, "analyze", workflow.StepDone, "answer", workflow.StepSkipped,
					"review", workflow.StepDone, "resolve", workflow.StepDone, "approve", workflow.StepDone),
				Facts: noQuestions,
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := workflow.Evaluate(def, tc.state)
			assert.Equal(t, tc.wantReady, nilIfEmpty(got.Ready), "ready")
			assert.Equal(t, tc.wantSatisfied, nilIfEmpty(got.Satisfied), "satisfied")
		})
	}
}

func TestEvaluateReviewNeedsBothDependencies(t *testing.T) {
	def := loadFixture(t, "design.v1.json")
	got := workflow.Evaluate(def, workflow.State{
		Steps: steps("read", workflow.StepDone, "analyze", workflow.StepDone, "answer", workflow.StepRunning),
		Facts: map[workflow.Predicate]bool{workflow.PredBlockingQuestionsOpen: true},
	})
	assert.NotContains(t, got.Ready, "review")
	assert.Empty(t, got.Satisfied)
}

func TestEvaluateMissingFactNeverSkipsHumanGate(t *testing.T) {
	def := loadFixture(t, "design.v1.json")
	got := workflow.Evaluate(def, workflow.State{
		Steps: steps("read", workflow.StepDone, "analyze", workflow.StepDone),
	})
	assert.Empty(t, got.Ready)
	assert.Empty(t, got.Satisfied, "answer must not be skipped when the fact is unknown")
}

func TestEvaluateDevelopmentCorrectionLoop(t *testing.T) {
	def := loadFixture(t, "development.v1.json")
	red := map[workflow.Predicate]bool{workflow.PredRequiredTestsFailed: true}
	green := map[workflow.Predicate]bool{workflow.PredRequiredTestsFailed: false, workflow.PredRequiredTestsGreen: true}
	done := workflow.StepState{Status: workflow.StepDone}

	t.Run("tests offered after implementation", func(t *testing.T) {
		got := workflow.Evaluate(def, workflow.State{Steps: steps("implement", workflow.StepDone), Facts: red})
		assert.Equal(t, []string{"unit_tests"}, got.Ready)
	})

	t.Run("red tests offer fix", func(t *testing.T) {
		got := workflow.Evaluate(def, workflow.State{
			Steps: map[string]workflow.StepState{"implement": done, "unit_tests": done},
			Facts: red,
		})
		assert.Equal(t, []string{"fix"}, got.Ready)
	})

	t.Run("green tests skip fix and offer verify", func(t *testing.T) {
		got := workflow.Evaluate(def, workflow.State{
			Steps: map[string]workflow.StepState{"implement": done, "unit_tests": done},
			Facts: green,
		})
		assert.Equal(t, []string{"fix"}, got.Satisfied)
		assert.Equal(t, []string{"verify"}, got.Ready)
	})

	t.Run("failed fix below the limit is retried", func(t *testing.T) {
		got := workflow.Evaluate(def, workflow.State{
			Steps: map[string]workflow.StepState{
				"implement": done, "unit_tests": done,
				"fix": {Status: workflow.StepFailed, Attempts: 2},
			},
			Facts: red,
		})
		assert.Equal(t, []string{"fix"}, got.Ready)
		assert.Empty(t, got.Blocked)
	})

	t.Run("attempt limit blocks fix visibly", func(t *testing.T) {
		got := workflow.Evaluate(def, workflow.State{
			Steps: map[string]workflow.StepState{
				"implement": done, "unit_tests": done,
				"fix": {Status: workflow.StepFailed, Attempts: 3},
			},
			Facts: red,
		})
		assert.Empty(t, got.Ready)
		assert.Equal(t, map[string]workflow.BlockReason{"fix": workflow.BlockAttemptLimit}, got.Blocked)
	})
}

func TestEvaluateIsDeterministic(t *testing.T) {
	def := workflow.Definition{
		SchemaVersion: 1,
		PhaseType:     workflow.PhaseSpecification,
		Steps: []workflow.Step{
			{ID: "spec", Kind: workflow.KindAgent, AgentType: "writer"},
			{ID: "review-security", Kind: workflow.KindAgent, AgentType: "sec", After: []string{"spec"}},
			{ID: "review-arch", Kind: workflow.KindAgent, AgentType: "arch", After: []string{"spec"}},
			{ID: "review-qa", Kind: workflow.KindAgent, AgentType: "qa", After: []string{"spec"}},
		},
	}
	st := workflow.State{Steps: steps("spec", workflow.StepDone)}
	want := []string{"review-security", "review-arch", "review-qa"}
	for range 20 {
		assert.Equal(t, want, workflow.Evaluate(def, st).Ready, "declaration order")
	}
}

func nilIfEmpty(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	return s
}
