package contracts

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestModelCapability(t *testing.T) {
	if got := ModelCapability(CapabilityPlanClaude, "claude-opus-5-5"); got != "plan:claude/claude-opus-5-5" {
		t.Fatalf("got %q", got)
	}
	if got := ModelCapability(CapabilityReviewCodex, ""); got != CapabilityReviewCodex {
		t.Fatalf("CLI default must be the base capability, got %q", got)
	}
}

func TestRequiredCapabilities(t *testing.T) {
	assert.Empty(t, RequiredCapabilities(nil))
	assert.Empty(t, RequiredCapabilities(&SelectionSnapshot{Legacy: true, BudgetEnforce: true}))

	sel := &SelectionSnapshot{BudgetEnforce: true}
	sel.Effort = "high"
	sel.Budget.MaxCostUSD = 3
	assert.Equal(t, []string{CapabilityBudgetCap, CapabilityDisallowTools, CapabilityEffort}, RequiredCapabilities(sel))

	sel.BudgetEnforce = false
	sel.Effort = ""
	sel.Delegation.AllowSubagents = true
	assert.Empty(t, RequiredCapabilities(sel))
}

func TestEnforcementFor(t *testing.T) {
	assert.Nil(t, EnforcementFor(nil, 1, time.Minute))
	assert.Nil(t, EnforcementFor(&SelectionSnapshot{Legacy: true, BudgetEnforce: true}, 1, time.Minute), "legacy units are not cut")

	sel := &SelectionSnapshot{BudgetEnforce: true, UnitSelection: UnitSelection{Budget: UnitBudget{MaxCostUSD: 3, MaxMinutes: 40}}}
	assert.Equal(t, &AgentEnforcement{MaxBudgetUSD: 1.25, TimeoutSeconds: 600, DisallowedTools: []string{"Task", "Agent"}},
		EnforcementFor(sel, 1.25, 10*time.Minute), "the balance of the unit, not its whole budget")

	// A spent balance still gets a cap and a limit: never an uncapped run.
	spent := EnforcementFor(sel, 0, 0)
	assert.Equal(t, 0.01, spent.MaxBudgetUSD)
	assert.Equal(t, 1, spent.TimeoutSeconds)

	// Subagents allowed: no ban. Budget not enforced: no cap and no limit.
	sel.Delegation.AllowSubagents, sel.BudgetEnforce = true, false
	assert.Equal(t, &AgentEnforcement{}, EnforcementFor(sel, 1, time.Minute))
}

// A legacy snapshot that enforces a budget with a limit (the correction unit
// of an installation without a policy) is bound by the cost cap and the time
// limit, and by nothing else: no ban on delegating, no effort capability.
func TestEnforcementOfALegacyBudget(t *testing.T) {
	sel := &SelectionSnapshot{Legacy: true, BudgetEnforce: true, UnitSelection: UnitSelection{Effort: "medium", Budget: UnitBudget{MaxCostUSD: 5, MaxMinutes: 60}}}
	assert.True(t, sel.BoundLegacy())
	assert.Equal(t, []string{CapabilityBudgetCap}, RequiredCapabilities(sel))
	assert.Equal(t, &AgentEnforcement{MaxBudgetUSD: 2, TimeoutSeconds: 600}, EnforcementFor(sel, 2, 10*time.Minute))

	for name, s := range map[string]*SelectionSnapshot{
		"nil":                    nil,
		"not enforced":           {Legacy: true, UnitSelection: UnitSelection{Budget: UnitBudget{MaxCostUSD: 5}}},
		"enforced without limit": {Legacy: true, BudgetEnforce: true},
		"not legacy":             {BudgetEnforce: true, UnitSelection: UnitSelection{Budget: UnitBudget{MaxCostUSD: 5}}},
	} {
		assert.False(t, s.BoundLegacy(), name)
	}
	onlyTime := &SelectionSnapshot{Legacy: true, BudgetEnforce: true, UnitSelection: UnitSelection{Budget: UnitBudget{MaxMinutes: 30}}}
	assert.True(t, onlyTime.BoundLegacy())
	assert.Empty(t, RequiredCapabilities(onlyTime), "no cost cap to impose")
	assert.Equal(t, &AgentEnforcement{TimeoutSeconds: 300}, EnforcementFor(onlyTime, 0, 5*time.Minute))
}
