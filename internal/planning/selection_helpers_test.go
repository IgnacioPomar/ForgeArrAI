package planning

import "dor/pkg/contracts"

// ScoredTask is a unit with a complete assessment: the four factors with
// their points and the risk level.
func ScoredTask(id string, uncertainty, coupling, coordination, verification int, risk string) contracts.PlanTask {
	f := func(n int) contracts.FactorScore { return contracts.FactorScore{Points: &n, Reason: "reason " + id} }
	return contracts.PlanTask{
		ID: id, Title: "Unit " + id, Goal: "goal " + id, ScopeMarkdown: "scope " + id,
		Assessment: &contracts.TaskAssessment{
			Outcome: "outcome " + id, AcceptanceCriteria: []string{"tests pass"},
			Scores: contracts.TaskScores{
				Uncertainty: f(uncertainty), Coupling: f(coupling), Coordination: f(coordination), Verification: f(verification),
			},
			Risk: contracts.TaskRisk{Level: risk, Reason: "risk " + id},
		},
	}
}

// ScoredTasks are units scored with 0 points (the cheapest band) and risk
// R0, one per id.
func ScoredTasks(ids ...string) []contracts.PlanTask {
	out := make([]contracts.PlanTask, 0, len(ids))
	for _, id := range ids {
		out = append(out, ScoredTask(id, 0, 0, 0, 0, "R0"))
	}
	return out
}

// testPolicy is the content of the seeded version 1 of the policy.
func testPolicy() contracts.SelectionPolicy {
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
