package runner_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/planning"
	"dor/internal/policy"
	"dor/pkg/contracts"
)

// The selection policy in the tour. What this tour does NOT run through the
// server: the score correction and the exception approval below are computed
// with the functions of internal/policy (Select, Decide), not with the routes
// PATCH …/scores and POST …/exception. Those routes, their audit and the
// snapshot they lead to are covered by
// internal/planning TestCorrectedScoresAndApprovedExceptionPinTheSnapshot.
// What this tour does run is the snapshot: planning.PinSelection, the builder
// the planner uses for every task, and the circuit with a real runner.

// tourPolicy is the content of the seeded version 1 of the policy.
func tourPolicy() contracts.SelectionPolicy {
	return contracts.SelectionPolicy{
		Bands: []contracts.PolicyBand{
			{Min: 0, Max: 2, Model: "claude-haiku-5-5", Effort: "low", Budget: contracts.TaskBudget{MaxCostUSD: 1, MaxMinutes: 20}},
			{Min: 3, Max: 4, Model: "claude-sonnet-5-5", Effort: "medium", Budget: contracts.TaskBudget{MaxCostUSD: 3, MaxMinutes: 40}},
			{Min: 5, Max: 6, Model: "claude-sonnet-5-5", Effort: "high", Budget: contracts.TaskBudget{MaxCostUSD: 6, MaxMinutes: 60}},
			{Min: 7, Max: 8, Model: "claude-opus-5-5", Effort: "high", Budget: contracts.TaskBudget{MaxCostUSD: 10, MaxMinutes: 90}, Warn: "revisar división"},
		},
		Exceptions: contracts.PolicyExceptions{Models: []string{"claude-opus-5-5", "claude-fable-5-1"}, Efforts: []string{"high", "xhigh", "max"}, RequireApproval: true},
		Risk: map[string]contracts.RiskRule{
			"R2": {RequiredChecks: []string{"independent_review", "negative_tests"}},
			"R3": {RequiredChecks: []string{"independent_review", "negative_tests", "failure_recovery"}},
		},
		Delegation: contracts.PolicyDelegation{SharedBudget: true},
		Budget:     contracts.PolicyBudget{Enforce: true, Thresholds: []float64{0.5, 0.8, 1.0}},
		Legacy:     contracts.LegacyRequireScoring,
	}
}

// pinnedSelection is the snapshot the task copies into the unit, built by the
// planner's own function. The version is the one the server stamps from the
// stored row (the active version, as the planning does).
func pinnedSelection(t *testing.T, sel contracts.TaskSelection, p contracts.SelectionPolicy) *contracts.SelectionSnapshot {
	t.Helper()
	require.Equal(t, contracts.SelectionReady, sel.Status, "the unit is selectable: %v", sel.Problems)
	sel.PolicyVersion = 1
	return planning.PinSelection(sel, p, 0, nil)
}

// assessment is what the planner delivers for a unit: points and reasons
// per factor, the risk and the exception it asks for.
func assessment(points [4]int, exc *contracts.ExceptionRequest) contracts.TaskAssessment {
	f := func(n int) contracts.FactorScore { return contracts.FactorScore{Points: &n, Reason: "motivo"} }
	return contracts.TaskAssessment{
		Outcome:            "Sum adds",
		AcceptanceCriteria: []string{"tests pass"},
		Scores: contracts.TaskScores{
			Uncertainty: f(points[0]), Coupling: f(points[1]), Coordination: f(points[2]), Verification: f(points[3]),
		},
		Risk:             contracts.TaskRisk{Level: "R0", Reason: "local"},
		ExceptionRequest: exc,
	}
}

// The planner scores the unit at 2 points, the band is haiku at low effort
// and the exception asks for high effort and $2 more. A person corrects the
// scores to 4 points (sonnet, medium, $3); the exception stays pending until
// it is approved, and the snapshot pins sonnet at high effort with $5.
func TestPolicyScoredStoryRunsWithItsApprovedSelection(t *testing.T) {
	p := tourPolicy()
	exc := &contracts.ExceptionRequest{Effort: "high", Problem: "la suma toca dos paquetes", WhyHighInsufficient: "el esfuerzo alto cubre la integración",
		ExpectedResult: "suma correcta", ExtraBudgetUSD: 2}

	planned := policy.Select(assessment([4]int{1, 1, 0, 0}, exc), p)
	assert.Equal(t, contracts.SelectionExceptionPending, planned.Status, "an exception waits for a person")
	assert.Equal(t, "claude-haiku-5-5", planned.Model, "the band is kept for reference")

	corrected := policy.Select(assessment([4]int{1, 1, 1, 1}, exc), p)
	require.Equal(t, contracts.SelectionExceptionPending, corrected.Status)
	assert.Equal(t, "claude-sonnet-5-5", corrected.Model)
	assert.Equal(t, 3.0, corrected.Budget.MaxCostUSD)

	approved, err := policy.Decide(corrected, contracts.ExceptionDecision{Approved: true, Approver: "ana"})
	require.NoError(t, err)
	snap := pinnedSelection(t, approved, p)
	assert.Equal(t, "medium", snap.Complexity, "4 points derive the medium complexity")

	// The runner gets the pinned model, effort and cost cap of each run; the
	// fake CLI reports what each run cost and logs its arguments.
	r := startStoryRepo(t, contracts.AgentInfo{CLI: "claude", Models: []string{"claude-haiku-5-5", "claude-sonnet-5-5"},
		Features: []string{contracts.CapabilityBudgetCap, contracts.CapabilityDisallowTools, contracts.CapabilityEffort}})
	argsLog := filepath.Join(t.TempDir(), "args.log")
	t.Setenv("FAKE_CLAUDE_ARGS_LOG", argsLog)
	t.Setenv("FAKE_CLAUDE_COST", "5")

	req := contracts.CreateExecutionRequest{
		RepoURL: r.url, BaseRef: "main", Spec: "# Plan\n\nSum and Unit2.", TestCommand: r.testCommand(),
		Evaluator: contracts.EvaluatorGoTestJSON, MaxCorrections: intp(1),
		Lifecycle: contracts.LifecycleStoryBranchV1, StoryBranchID: "IB-1", StoryID: "I-1", Branch: "forge/the_idea",
		Tasks: []contracts.ExecutionTask{
			{ID: "sum", Title: "Fix Sum", Spec: "Make Sum add.", Model: approved.Model, Effort: approved.Effort, Selection: snap},
			{ID: "unit2", Title: "Add Unit2", Spec: "Add Unit2."},
		},
	}
	// The API refuses a selection in a request: the planning pins it. The circuit
	// takes it as the planning does.
	execution, err := r.env.executions.Create(context.Background(), req)
	require.NoError(t, err)

	// Each run spends $5, the whole limit of the unit: the delivery reaches
	// 100 % with the tests still failing, so the correction it needs has no
	// balance and the task pauses for budget with that correction held back.
	paused := waitFor(t, r.env, execution.ID, contracts.ExecutionWaitingHuman, contracts.ExecutionBlockedFailure,
		contracts.ExecutionBlockedCorrectionLimit, contracts.ExecutionBlockedError, contracts.ExecutionTestsGreen, contracts.ExecutionDelivered)
	require.Equal(t, contracts.ExecutionWaitingHuman, paused.Status, paused.BlockedReason)
	require.NotNil(t, paused.Pause)
	require.NotNil(t, paused.Pause.Budget, "the pause is for budget")
	assert.Equal(t, contracts.BudgetCost, paused.Pause.Budget.Dimension)
	assert.InDelta(t, 5.0, paused.Pause.Budget.SpentUSD, 1e-9)
	require.NotNil(t, paused.Tasks[0].Selection)
	assert.Equal(t, "claude-sonnet-5-5", paused.Tasks[0].Selection.Model, "the unit keeps the pinned selection")
	assert.Equal(t, "high", paused.Tasks[0].Selection.Effort)
	assert.Equal(t, 1, paused.Tasks[0].Selection.PolicyVersion)
	require.NotNil(t, paused.Tasks[0].Selection.Exception)
	require.NotNil(t, paused.Tasks[0].Selection.Exception.Decision)
	assert.Equal(t, "ana", paused.Tasks[0].Selection.Exception.Decision.Approver)

	// A person extends the budget by $6 (the limit becomes $11, the balance
	// $6): the held correction resumes its session with that balance and the
	// tests pass.
	resumed, err := r.env.executions.Respond(context.Background(), execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionRetry, Note: "vale la pena",
		Budget: &contracts.BudgetExtension{ExtraUSD: 6, Author: "ana"}})
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionCorrecting, resumed.Status)
	done := waitFor(t, r.env, execution.ID, contracts.ExecutionTestsGreen, contracts.ExecutionDelivered, contracts.ExecutionBlockedFailure,
		contracts.ExecutionBlockedCorrectionLimit, contracts.ExecutionBlockedError, contracts.ExecutionWaitingHuman)
	require.Contains(t, []string{contracts.ExecutionTestsGreen, contracts.ExecutionDelivered}, done.Status, done.BlockedReason)
	require.NotNil(t, done.Finalization, "the idea is finalized")
	require.NotNil(t, done.Tasks[0].Budget)
	assert.Equal(t, 11.0, done.Tasks[0].Budget.LimitUSD, "the extension raised the limit")
	assert.False(t, done.Tasks[0].Budget.Exhausted)

	// The CLI received the pinned model and effort, and the cost cap left at
	// each run: $5 for the delivery and, after the extension, the $6 balance
	// for the correction that resumes its session (unit 2 runs next).
	raw, err := os.ReadFile(argsLog)
	require.NoError(t, err)
	runs := strings.Split(strings.TrimSpace(string(raw)), "\n")
	require.GreaterOrEqual(t, len(runs), 2)
	assert.Contains(t, runs[0], "--model claude-sonnet-5-5 --effort high --max-budget-usd 5")
	assert.Contains(t, runs[1], "--resume ")
	assert.Contains(t, runs[1], "--model claude-sonnet-5-5 --effort high --max-budget-usd 6")
}
