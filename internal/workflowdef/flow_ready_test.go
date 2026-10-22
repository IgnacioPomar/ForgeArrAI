package workflowdef_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"dor/internal/workflowdef"
)

func evalUnit(t *testing.T, st workflowdef.State) workflowdef.Evaluation {
	t.Helper()
	st.Stage = workflowdef.StageTask
	return workflowdef.Evaluate(loadFixture(t, "development.v2.json"), st)
}

func TestEvaluateV2UnitFlow(t *testing.T) {
	done, failed := workflowdef.StepDone, workflowdef.StepFailed
	goFiles := []string{"internal/x/x.go", "README.md"}
	docsOnly := []string{"README.md"}

	cases := []struct {
		name          string
		state         workflowdef.State
		wantReady     []string
		wantSatisfied []string
		wantBlocked   map[string]workflowdef.BlockReason
	}{
		{"starts with implement", workflowdef.State{}, []string{"implement"}, nil, nil},
		{"fmt follows implement", workflowdef.State{Steps: steps("implement", done)}, []string{"fmt"}, nil, nil},
		{"tests follow fmt", workflowdef.State{Steps: steps("implement", done, "fmt", done)}, []string{"unit_tests"}, nil, nil},
		{
			name:      "style and adversary run in parallel after the tests, style only for Go changes",
			state:     workflowdef.State{Steps: steps("implement", done, "fmt", done, "unit_tests", done), ChangedFiles: goFiles},
			wantReady: []string{"style", "adversary"},
		},
		{
			name:          "style is skipped when no Go file changed",
			state:         workflowdef.State{Steps: steps("implement", done, "fmt", done, "unit_tests", done), ChangedFiles: docsOnly},
			wantReady:     []string{"adversary"},
			wantSatisfied: []string{"style"},
		},
		{
			name:      "style waits while the changed files are unknown",
			state:     workflowdef.State{Steps: steps("implement", done, "fmt", done, "unit_tests", done)},
			wantReady: []string{"adversary"},
		},
		{
			name:          "no changes at all skips style",
			state:         workflowdef.State{Steps: steps("implement", done, "fmt", done, "unit_tests", done), ChangedFiles: []string{}},
			wantReady:     []string{"adversary"},
			wantSatisfied: []string{"style"},
		},
		{
			name:  "a failing optional step does not hold back the unit",
			state: workflowdef.State{Steps: steps("implement", done, "fmt", done, "unit_tests", done, "style", failed, "adversary", done), ChangedFiles: goFiles},
		},
		{
			name:        "failing tests below the limit are not re-offered: the feedback owns the retry",
			state:       workflowdef.State{Steps: map[string]workflowdef.StepState{"implement": {Status: done}, "fmt": {Status: done}, "unit_tests": {Status: failed, Attempts: 2}}},
			wantBlocked: nil,
		},
		{
			name:        "failing tests at the limit block the unit visibly",
			state:       workflowdef.State{Steps: map[string]workflowdef.StepState{"implement": {Status: done}, "fmt": {Status: done}, "unit_tests": {Status: failed, Attempts: 3}}},
			wantBlocked: map[string]workflowdef.BlockReason{"unit_tests": workflowdef.BlockAttemptLimit},
		},
		{
			name:        "adversary findings at their limit block",
			state:       workflowdef.State{Steps: map[string]workflowdef.StepState{"implement": {Status: done}, "fmt": {Status: done}, "unit_tests": {Status: done}, "style": {Status: workflowdef.StepSkipped}, "adversary": {Status: failed, Attempts: 2}}},
			wantBlocked: map[string]workflowdef.BlockReason{"adversary": workflowdef.BlockAttemptLimit},
		},
		{
			name:        "a failed step without retries nor feedback blocks",
			state:       workflowdef.State{Steps: map[string]workflowdef.StepState{"implement": {Status: failed, Attempts: 1}}},
			wantBlocked: map[string]workflowdef.BlockReason{"implement": workflowdef.BlockFailed},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := evalUnit(t, tc.state)
			assert.Equal(t, tc.wantReady, nilIfEmpty(got.Ready), "ready")
			assert.Equal(t, tc.wantSatisfied, nilIfEmpty(got.Satisfied), "satisfied")
			if len(tc.wantBlocked) == 0 {
				assert.Empty(t, got.Blocked)
			} else {
				assert.Equal(t, tc.wantBlocked, got.Blocked)
			}
		})
	}
}

func TestEvaluateV2FinalStage(t *testing.T) {
	def := loadFixture(t, "development.v2.json")
	done := workflowdef.StepDone
	final := func(st workflowdef.State) workflowdef.Evaluation {
		st.Stage = workflowdef.StageFinal
		return workflowdef.Evaluate(def, st)
	}

	t.Run("integration runs and mutation waits for the risk", func(t *testing.T) {
		got := final(workflowdef.State{})
		assert.Equal(t, []string{"integration"}, got.Ready)
		assert.Empty(t, got.Satisfied)
	})
	t.Run("mutation runs for high risk", func(t *testing.T) {
		got := final(workflowdef.State{Risk: "high"})
		assert.Equal(t, []string{"integration", "mutation"}, got.Ready)
	})
	t.Run("mutation is skipped for low risk and integrate follows", func(t *testing.T) {
		got := final(workflowdef.State{Risk: "low", Steps: steps("integration", done)})
		assert.Equal(t, []string{"mutation"}, got.Satisfied)
		assert.Equal(t, []string{"integrate"}, got.Ready, "a skipped step resolves its dependants in the same evaluation")
	})
	t.Run("integrate waits for both", func(t *testing.T) {
		got := final(workflowdef.State{Risk: "high", Steps: steps("integration", done)})
		assert.Equal(t, []string{"mutation"}, got.Ready)
	})
	t.Run("integrate when everything is done", func(t *testing.T) {
		got := final(workflowdef.State{Risk: "high", Steps: steps("integration", done, "mutation", done)})
		assert.Equal(t, []string{"integrate"}, got.Ready)
	})
	t.Run("stage defaults to unit", func(t *testing.T) {
		got := workflowdef.Evaluate(def, workflowdef.State{})
		assert.Equal(t, []string{"implement"}, got.Ready)
	})
	t.Run("a stage ignores the steps of the other", func(t *testing.T) {
		got := final(workflowdef.State{Risk: "low", Steps: steps("implement", done)})
		assert.Equal(t, []string{"integration"}, got.Ready)
	})
}

func TestEvaluateV2SeedFlow(t *testing.T) {
	def := loadFixture(t, "seed.v2.json")
	got := workflowdef.Evaluate(def, workflowdef.State{Stage: workflowdef.StageTask})
	assert.Equal(t, []string{"implement"}, got.Ready)
	got = workflowdef.Evaluate(def, workflowdef.State{Stage: workflowdef.StageTask, Steps: steps("implement", workflowdef.StepDone)})
	assert.Equal(t, []string{"unit_tests"}, got.Ready)
	got = workflowdef.Evaluate(def, workflowdef.State{Stage: workflowdef.StageFinal})
	assert.Equal(t, []string{"integrate"}, got.Ready)
}

func TestEvaluateComplexityAndPreviousFailed(t *testing.T) {
	def := workflowdef.Definition{SchemaVersion: 2, Task: []workflowdef.Step{
		{ID: "impl", Kind: workflowdef.KindAgent, Prompt: "i@1"},
		{ID: "lint", Kind: workflowdef.KindTool, Tool: "lint", After: []string{"impl"}, Optional: true},
		{ID: "autofix", Kind: workflowdef.KindAgent, Prompt: "f@1", After: []string{"lint"}, When: "previous_failed"},
		{ID: "deep", Kind: workflowdef.KindAgent, Prompt: "d@1", After: []string{"impl"}, When: "complexity:high"},
	}, Tools: map[string]workflowdef.ToolDef{"lint": {Command: "golangci-lint run"}}}
	assert.NoError(t, workflowdef.Validate(def))

	t.Run("autofix reacts to a failed lint", func(t *testing.T) {
		got := workflowdef.Evaluate(def, workflowdef.State{Steps: steps("impl", workflowdef.StepDone, "lint", workflowdef.StepFailed), Complexity: "low"})
		assert.Equal(t, []string{"autofix"}, got.Ready)
		assert.Equal(t, []string{"deep"}, got.Satisfied)
	})
	t.Run("autofix is skipped after a clean lint", func(t *testing.T) {
		got := workflowdef.Evaluate(def, workflowdef.State{Steps: steps("impl", workflowdef.StepDone, "lint", workflowdef.StepDone), Complexity: "high"})
		assert.Equal(t, []string{"deep"}, got.Ready)
		assert.Equal(t, []string{"autofix"}, got.Satisfied)
	})
	t.Run("an unknown complexity never skips", func(t *testing.T) {
		got := workflowdef.Evaluate(def, workflowdef.State{Steps: steps("impl", workflowdef.StepDone)})
		assert.Equal(t, []string{"lint"}, got.Ready)
		assert.Empty(t, got.Satisfied)
	})
}

func TestEvaluateSatisfiedFollowsDeclarationOrderAcrossPasses(t *testing.T) {
	// "b" is declared before the step it depends on, so it only becomes
	// skippable in a second pass; the result must still be in declaration order.
	def := workflowdef.Definition{SchemaVersion: 2, Task: []workflowdef.Step{
		{ID: "b", Kind: workflowdef.KindHuman, After: []string{"c"}, When: "risk:high"},
		{ID: "a", Kind: workflowdef.KindHuman, When: "risk:high"},
		{ID: "c", Kind: workflowdef.KindHuman, After: []string{"a"}, When: "risk:high"},
		{ID: "d", Kind: workflowdef.KindHuman, After: []string{"b"}},
	}}
	got := workflowdef.Evaluate(def, workflowdef.State{Risk: "low"})
	assert.Equal(t, []string{"b", "a", "c"}, got.Satisfied)
	assert.Equal(t, []string{"d"}, got.Ready)
}

func TestEvaluateChangedFilesGlobs(t *testing.T) {
	mk := func(glob workflowdef.Predicate) workflowdef.Definition {
		return workflowdef.Definition{SchemaVersion: 2, Task: []workflowdef.Step{{ID: "s", Kind: workflowdef.KindHuman, When: glob}}}
	}
	cases := []struct {
		glob  workflowdef.Predicate
		files []string
		want  bool
	}{
		{"changed_files_match:*.go", []string{"a/b/c.go"}, true},
		{"changed_files_match:*.go", []string{"a/b/c.ts"}, false},
		{"changed_files_match:web/src/*.vue", []string{"web/src/App.vue"}, true},
		{"changed_files_match:web/src/*.vue", []string{"web/src/views/App.vue"}, false},
		{"changed_files_match:go.mod", []string{"sub/go.mod"}, true},
	}
	for _, tc := range cases {
		got := workflowdef.Evaluate(mk(tc.glob), workflowdef.State{ChangedFiles: tc.files})
		if tc.want {
			assert.Equal(t, []string{"s"}, got.Ready, string(tc.glob))
		} else {
			assert.Equal(t, []string{"s"}, got.Satisfied, string(tc.glob))
		}
	}
}

func TestEvaluateIsPure(t *testing.T) {
	def := loadFixture(t, "development.v2.json")
	st := workflowdef.State{Steps: steps("implement", workflowdef.StepDone, "fmt", workflowdef.StepDone, "unit_tests", workflowdef.StepDone), ChangedFiles: []string{"x.go"}}
	first := workflowdef.Evaluate(def, st)
	for range 20 {
		assert.Equal(t, first, workflowdef.Evaluate(def, st))
	}
	assert.Len(t, st.Steps, 3, "the state is not modified")
}

func TestEvaluateUnitRisk(t *testing.T) {
	def := workflowdef.Definition{SchemaVersion: 2, Task: []workflowdef.Step{
		{ID: "impl", Kind: workflowdef.KindAgent, Prompt: "i@1"},
		{ID: "audit", Kind: workflowdef.KindHuman, After: []string{"impl"}, When: "unit_risk:R3"},
	}}
	assert.NoError(t, workflowdef.Validate(def))
	done := steps("impl", workflowdef.StepDone)
	assert.Equal(t, []string{"audit"}, workflowdef.Evaluate(def, workflowdef.State{Steps: done, UnitRisk: "R3"}).Ready)
	got := workflowdef.Evaluate(def, workflowdef.State{Steps: done, UnitRisk: "R1"})
	assert.Equal(t, []string{"audit"}, got.Satisfied)
	got = workflowdef.Evaluate(def, workflowdef.State{Steps: done})
	assert.Empty(t, got.Satisfied, "an unknown unit risk never skips")
	_, _, err := workflowdef.ParsePredicate("unit_risk:R9")
	assert.Error(t, err)
}
