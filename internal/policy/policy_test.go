package policy

import (
	"strings"
	"testing"

	"dor/pkg/contracts"
)

var models = []string{"claude-haiku-5-5", "claude-sonnet-5-5", "claude-opus-5-5"}

func basePolicy() contracts.SelectionPolicy {
	return contracts.SelectionPolicy{
		Bands: []contracts.PolicyBand{
			{Min: 0, Max: 2, Model: "claude-haiku-5-5", Effort: "low", Budget: contracts.TaskBudget{MaxCostUSD: 1, MaxMinutes: 20}},
			{Min: 3, Max: 4, Model: "claude-sonnet-5-5", Effort: "medium", Budget: contracts.TaskBudget{MaxCostUSD: 3, MaxMinutes: 40}},
			{Min: 5, Max: 6, Model: "claude-sonnet-5-5", Effort: "high", Budget: contracts.TaskBudget{MaxCostUSD: 6, MaxMinutes: 60}},
			{Min: 7, Max: 8, Model: "claude-opus-5-5", Effort: "high", Budget: contracts.TaskBudget{MaxCostUSD: 10, MaxMinutes: 90}, Warn: "revisar división"},
		},
		Exceptions: contracts.PolicyExceptions{Models: []string{"claude-opus-5-5", FableModel}, Efforts: []string{"high", "xhigh", "max"}, RequireApproval: true},
		Risk: map[string]contracts.RiskRule{
			"R2": {RequiredChecks: []string{"independent_review", "negative_tests"}},
			"R3": {RequiredChecks: []string{"independent_review", "negative_tests", "failure_recovery"}},
		},
		Delegation: contracts.PolicyDelegation{SharedBudget: true},
		Budget:     contracts.PolicyBudget{Enforce: true, Thresholds: []float64{0.5, 0.8, 1}},
		Legacy:     contracts.LegacyRequireScoring,
	}
}

func hasProblem(ps []string, sub string) bool {
	for _, p := range ps {
		if strings.Contains(p, sub) {
			return true
		}
	}
	return false
}

func TestValidate(t *testing.T) {
	if ps := Validate(basePolicy(), models); len(ps) != 0 {
		t.Fatalf("base policy: %v", ps)
	}
	cases := []struct {
		name string
		mod  func(*contracts.SelectionPolicy)
		want string
	}{
		{"gap", func(p *contracts.SelectionPolicy) { p.Bands[1].Min = 4 }, "not covered"},
		{"missing tail", func(p *contracts.SelectionPolicy) { p.Bands = p.Bands[:3] }, "not covered"},
		{"overlap", func(p *contracts.SelectionPolicy) { p.Bands[1].Min = 2 }, "overlaps"},
		{"beyond", func(p *contracts.SelectionPolicy) { p.Bands[3].Max = 9 }, "beyond"},
		{"xhigh", func(p *contracts.SelectionPolicy) { p.Bands[3].Effort = "xhigh" }, "effort"},
		{"max", func(p *contracts.SelectionPolicy) { p.Bands[3].Effort = "max" }, "effort"},
		{"fable", func(p *contracts.SelectionPolicy) { p.Bands[3].Model = FableModel }, "exception"},
		{"unregistered", func(p *contracts.SelectionPolicy) { p.Bands[0].Model = "gpt-x" }, "not registered"},
		{"budget", func(p *contracts.SelectionPolicy) { p.Bands[0].Budget.MaxCostUSD = 0 }, "budget"},
		{"subagent model", func(p *contracts.SelectionPolicy) {
			p.Delegation.AllowSubagents = true
			p.Delegation.AllowedSubagentModels = []string{"other"}
		}, "subagent model"},
		{"thresholds", func(p *contracts.SelectionPolicy) { p.Budget.Thresholds = []float64{0.8, 0.5} }, "thresholds"},
		{"legacy", func(p *contracts.SelectionPolicy) { p.Legacy = "x" }, "legacy"},
		{"risk level", func(p *contracts.SelectionPolicy) { p.Risk["R9"] = contracts.RiskRule{} }, "risk level"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := basePolicy()
			c.mod(&p)
			if ps := Validate(p, models); !hasProblem(ps, c.want) {
				t.Fatalf("want a problem with %q, got %v", c.want, ps)
			}
		})
	}
}

func TestValidateEdgeCases(t *testing.T) {
	cases := []struct {
		name string
		mod  func(*contracts.SelectionPolicy)
		want string
	}{
		{"min>max", func(p *contracts.SelectionPolicy) { p.Bands[1].Min, p.Bands[1].Max = 4, 3 }, "greater than max"},
		{"negative min", func(p *contracts.SelectionPolicy) { p.Bands[0].Min = -1 }, "negative"},
		{"threshold>1", func(p *contracts.SelectionPolicy) { p.Budget.Thresholds = []float64{0.5, 1.5} }, "thresholds"},
		{"exception model", func(p *contracts.SelectionPolicy) { p.Exceptions.Models = []string{"gpt-x"} }, "exception model"},
		{"exception effort", func(p *contracts.SelectionPolicy) { p.Exceptions.Efforts = []string{"ultra"} }, "exception effort"},
		{"nil bands", func(p *contracts.SelectionPolicy) { p.Bands = nil }, "no bands"},
		{"empty bands", func(p *contracts.SelectionPolicy) { p.Bands = []contracts.PolicyBand{} }, "no bands"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := basePolicy()
			c.mod(&p)
			if ps := Validate(p, models); !hasProblem(ps, c.want) {
				t.Fatalf("want %q, got %v", c.want, ps)
			}
		})
	}
	p := basePolicy()
	p.Delegation.AllowedSubagentModels = []string{"claude-haiku-5-5"}
	if ps := Validate(p, models); len(ps) != 0 {
		t.Fatalf("subagent list with subagents disabled must be valid: %v", ps)
	}
}
