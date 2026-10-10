package contracts

import "testing"

func TestModelCapability(t *testing.T) {
	if got := ModelCapability(CapabilityPlanClaude, "claude-opus-5-5"); got != "plan:claude/claude-opus-5-5" {
		t.Fatalf("got %q", got)
	}
	if got := ModelCapability(CapabilityReviewCodex, ""); got != CapabilityReviewCodex {
		t.Fatalf("CLI default must be the base capability, got %q", got)
	}
}
