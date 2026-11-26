package workflowdef_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"dor/internal/workflowdef"
)

func steps(pairs ...any) map[string]workflowdef.StepState {
	out := map[string]workflowdef.StepState{}
	for i := 0; i < len(pairs); i += 2 {
		out[pairs[i].(string)] = workflowdef.StepState{Status: pairs[i+1].(workflowdef.StepStatus)}
	}
	return out
}

func TestEvaluateDesignFlow(t *testing.T) {
	def := loadFixture(t, "design.v1.json")
	noQuestions := map[workflowdef.Predicate]bool{workflowdef.PredBlockingQuestionsOpen: false}
	withQuestions := map[workflowdef.Predicate]bool{workflowdef.PredBlockingQuestionsOpen: true}

	cases := []struct {
		name          string
		state         workflowdef.State
		wantReady     []string
		wantSatisfied []string
	}{
		{
			name:      "initial state offers only read",
			state:     workflowdef.State{Facts: noQuestions},
			wantReady: []string{"read"},
		},
		{
			name:      "read done offers analyze",
			state:     workflowdef.State{Steps: steps("read", workflowdef.StepDone), Facts: noQuestions},
			wantReady: []string{"analyze"},
		},
		{
			name:          "no blocking questions auto-satisfies answer and offers review",
			state:         workflowdef.State{Steps: steps("read", workflowdef.StepDone, "analyze", workflowdef.StepDone), Facts: noQuestions},
			wantReady:     []string{"review"},
			wantSatisfied: []string{"answer"},
		},
		{
			name:      "blocking questions wait for the human answer",
			state:     workflowdef.State{Steps: steps("read", workflowdef.StepDone, "analyze", workflowdef.StepDone), Facts: withQuestions},
			wantReady: []string{"answer"},
		},
		{
			name: "answered questions offer review",
			state: workflowdef.State{
				Steps: steps("read", workflowdef.StepDone, "analyze", workflowdef.StepDone, "answer", workflowdef.StepDone),
				Facts: noQuestions,
			},
			wantReady: []string{"review"},
		},
		{
			name: "previously skipped answer counts as resolved",
			state: workflowdef.State{
				Steps: steps("read", workflowdef.StepDone, "analyze", workflowdef.StepDone, "answer", workflowdef.StepSkipped),
				Facts: noQuestions,
			},
			wantReady: []string{"review"},
		},
		{
			name: "approval waits for resolve",
			state: workflowdef.State{
				Steps: steps("read", workflowdef.StepDone, "analyze", workflowdef.StepDone, "answer", workflowdef.StepSkipped,
					"review", workflowdef.StepDone, "resolve", workflowdef.StepDone),
				Facts: noQuestions,
			},
			wantReady: []string{"approve"},
		},
		{
			name:  "running step is not offered again",
			state: workflowdef.State{Steps: steps("read", workflowdef.StepRunning), Facts: noQuestions},
		},
		{
			name:  "ready step already queued is not offered again",
			state: workflowdef.State{Steps: steps("read", workflowdef.StepReady), Facts: noQuestions},
		},
		{
			name: "everything done offers nothing",
			state: workflowdef.State{
				Steps: steps("read", workflowdef.StepDone, "analyze", workflowdef.StepDone, "answer", workflowdef.StepSkipped,
					"review", workflowdef.StepDone, "resolve", workflowdef.StepDone, "approve", workflowdef.StepDone),
				Facts: noQuestions,
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := workflowdef.Evaluate(def, tc.state)
			assert.Equal(t, tc.wantReady, nilIfEmpty(got.Ready), "ready")
			assert.Equal(t, tc.wantSatisfied, nilIfEmpty(got.Satisfied), "satisfied")
		})
	}
}

func TestEvaluateReviewNeedsBothDependencies(t *testing.T) {
	def := loadFixture(t, "design.v1.json")
	got := workflowdef.Evaluate(def, workflowdef.State{
		Steps: steps("read", workflowdef.StepDone, "analyze", workflowdef.StepDone, "answer", workflowdef.StepRunning),
		Facts: map[workflowdef.Predicate]bool{workflowdef.PredBlockingQuestionsOpen: true},
	})
	assert.NotContains(t, got.Ready, "review")
	assert.Empty(t, got.Satisfied)
}

func TestEvaluateMissingFactNeverSkipsHumanGate(t *testing.T) {
	def := loadFixture(t, "design.v1.json")
	got := workflowdef.Evaluate(def, workflowdef.State{
		Steps: steps("read", workflowdef.StepDone, "analyze", workflowdef.StepDone),
	})
	assert.Empty(t, got.Ready)
	assert.Empty(t, got.Satisfied, "answer must not be skipped when the fact is unknown")
}

func TestEvaluateDevelopmentCorrectionLoop(t *testing.T) {
	def := loadFixture(t, "development.v1.json")
	red := map[workflowdef.Predicate]bool{workflowdef.PredRequiredTestsFailed: true}
	green := map[workflowdef.Predicate]bool{workflowdef.PredRequiredTestsFailed: false, workflowdef.PredRequiredTestsGreen: true}
	done := workflowdef.StepState{Status: workflowdef.StepDone}

	t.Run("tests offered after implementation", func(t *testing.T) {
		got := workflowdef.Evaluate(def, workflowdef.State{Steps: steps("implement", workflowdef.StepDone), Facts: red})
		assert.Equal(t, []string{"unit_tests"}, got.Ready)
	})

	t.Run("red tests offer fix", func(t *testing.T) {
		got := workflowdef.Evaluate(def, workflowdef.State{
			Steps: map[string]workflowdef.StepState{"implement": done, "unit_tests": done},
			Facts: red,
		})
		assert.Equal(t, []string{"fix"}, got.Ready)
	})

	t.Run("green tests skip fix and offer verify", func(t *testing.T) {
		got := workflowdef.Evaluate(def, workflowdef.State{
			Steps: map[string]workflowdef.StepState{"implement": done, "unit_tests": done},
			Facts: green,
		})
		assert.Equal(t, []string{"fix"}, got.Satisfied)
		assert.Equal(t, []string{"verify"}, got.Ready)
	})

	t.Run("failed fix below the limit is retried", func(t *testing.T) {
		got := workflowdef.Evaluate(def, workflowdef.State{
			Steps: map[string]workflowdef.StepState{
				"implement": done, "unit_tests": done,
				"fix": {Status: workflowdef.StepFailed, Attempts: 2},
			},
			Facts: red,
		})
		assert.Equal(t, []string{"fix"}, got.Ready)
		assert.Empty(t, got.Blocked)
	})

	t.Run("attempt limit blocks fix visibly", func(t *testing.T) {
		got := workflowdef.Evaluate(def, workflowdef.State{
			Steps: map[string]workflowdef.StepState{
				"implement": done, "unit_tests": done,
				"fix": {Status: workflowdef.StepFailed, Attempts: 3},
			},
			Facts: red,
		})
		assert.Empty(t, got.Ready)
		assert.Equal(t, map[string]workflowdef.BlockReason{"fix": workflowdef.BlockAttemptLimit}, got.Blocked)
	})
}

func TestEvaluateIsDeterministic(t *testing.T) {
	def := workflowdef.Definition{
		SchemaVersion: 1,
		PhaseType:     workflowdef.PhaseSpecification,
		Steps: []workflowdef.Step{
			{ID: "spec", Kind: workflowdef.KindAgent, AgentType: "writer"},
			{ID: "review-security", Kind: workflowdef.KindAgent, AgentType: "sec", After: []string{"spec"}},
			{ID: "review-arch", Kind: workflowdef.KindAgent, AgentType: "arch", After: []string{"spec"}},
			{ID: "review-qa", Kind: workflowdef.KindAgent, AgentType: "qa", After: []string{"spec"}},
		},
	}
	st := workflowdef.State{Steps: steps("spec", workflowdef.StepDone)}
	want := []string{"review-security", "review-arch", "review-qa"}
	for range 20 {
		assert.Equal(t, want, workflowdef.Evaluate(def, st).Ready, "declaration order")
	}
}

func nilIfEmpty(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	return s
}
