package contracts

import (
	"testing"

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
