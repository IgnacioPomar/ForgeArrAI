// Package policy holds the pure domain of the selection policy: it validates
// a policy, turns the scores of a unit into a model, an effort and a budget,
// and checks exception requests. The LLM never proposes a model.
package policy

import (
	"fmt"
	"slices"

	"dor/pkg/contracts"
)

// FableModel is out of the automatic assignment: only an approved exception
// may use it.
const FableModel = "claude-fable-5-1"

// MaxTotal is the highest total of points of a unit.
var MaxTotal = len(contracts.ScoreFactors) * contracts.MaxScorePerFactor

// bandEfforts are the efforts a band may use.
var bandEfforts = []string{"low", "medium", "high"}

// Validate returns the problems that keep a policy from being published.
// models are the registered plan models.
func Validate(p contracts.SelectionPolicy, models []string) []string {
	var out []string
	add := func(f string, a ...any) { out = append(out, fmt.Sprintf(f, a...)) }

	bands := slices.Clone(p.Bands)
	slices.SortFunc(bands, func(a, b contracts.PolicyBand) int { return a.Min - b.Min })
	if len(bands) == 0 {
		add("no bands")
	}
	next := 0
	for _, b := range bands {
		if b.Min > b.Max {
			add("band %d-%d: min is greater than max", b.Min, b.Max)
			continue
		}
		if b.Min < 0 {
			add("band %d-%d: min is negative", b.Min, b.Max)
			continue
		}
		switch {
		case b.Min < next:
			add("band %d-%d overlaps the previous band", b.Min, b.Max)
		case b.Min > next:
			add("points %d-%d are not covered by any band", next, b.Min-1)
		}
		next = max(next, b.Max+1)
		if !slices.Contains(models, b.Model) {
			add("band %d-%d: model %q is not registered", b.Min, b.Max, b.Model)
		}
		if b.Model == FableModel {
			add("band %d-%d: %s is only allowed as an approved exception", b.Min, b.Max, FableModel)
		}
		if !slices.Contains(bandEfforts, b.Effort) {
			add("band %d-%d: effort %q is not allowed in a band (low, medium or high)", b.Min, b.Max, b.Effort)
		}
		if b.Budget.MaxCostUSD <= 0 || b.Budget.MaxMinutes <= 0 {
			add("band %d-%d: the budget must be positive", b.Min, b.Max)
		}
	}
	if len(bands) > 0 && next < MaxTotal+1 {
		add("points %d-%d are not covered by any band", next, MaxTotal)
	}
	if len(bands) > 0 && next > MaxTotal+1 {
		add("bands go beyond the maximum of %d points", MaxTotal)
	}

	for _, m := range p.Exceptions.Models {
		if !slices.Contains(models, m) && m != FableModel {
			add("exception model %q is not registered", m)
		}
	}
	for _, e := range p.Exceptions.Efforts {
		if !slices.Contains(contracts.EffortLevels, e) {
			add("exception effort %q is unknown", e)
		}
	}
	for level, r := range p.Risk {
		if !slices.Contains(contracts.TaskRiskLevels, level) {
			add("risk level %q is unknown", level)
		}
		if slices.Contains(r.RequiredChecks, "") {
			add("risk %s: empty required check", level)
		}
	}
	for _, m := range p.Delegation.AllowedSubagentModels {
		if !slices.Contains(models, m) {
			add("subagent model %q is not registered", m)
		}
	}
	prev := 0.0
	for _, t := range p.Budget.Thresholds {
		if t <= prev || t > 1 {
			add("budget thresholds must be increasing and within (0, 1]")
			break
		}
		prev = t
	}
	switch p.Legacy {
	case contracts.LegacyRequireScoring, contracts.LegacyRunAsPlanned:
	default:
		add("legacy must be %q or %q", contracts.LegacyRequireScoring, contracts.LegacyRunAsPlanned)
	}
	return out
}
