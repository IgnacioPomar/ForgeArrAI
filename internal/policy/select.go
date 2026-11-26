package policy

import (
	"fmt"
	"slices"

	"dor/pkg/contracts"
)

// AutoApprover is recorded as the approver when the policy does not require
// approval of exceptions.
const AutoApprover = "policy"

// DeriveComplexity maps the total to the complexity used by the "complexity:"
// conditions and model_by_complexity: 0-2 low, 3-6 medium, 7-8 high.
func DeriveComplexity(total int) string {
	switch {
	case total <= 2:
		return "low"
	case total <= 6:
		return "medium"
	}
	return "high"
}

// Total sums the points of the scores. It reports the problems of the
// scores: unscored lists the factors without points, invalid those out of
// range.
func Total(s contracts.TaskScores) (total int, unscored, invalid []string) {
	for _, name := range contracts.ScoreFactors {
		f, _ := s.Factor(name)
		switch {
		case f.Points == nil:
			unscored = append(unscored, name)
		case *f.Points < 0 || *f.Points > contracts.MaxScorePerFactor:
			invalid = append(invalid, fmt.Sprintf("%s: %d is out of 0..%d", name, *f.Points, contracts.MaxScorePerFactor))
		default:
			total += *f.Points
		}
	}
	return total, unscored, invalid
}

// BandFor returns the band that covers total.
func BandFor(p contracts.SelectionPolicy, total int) (contracts.PolicyBand, bool) {
	for _, b := range p.Bands {
		if total >= b.Min && total <= b.Max {
			return b, true
		}
	}
	return contracts.PolicyBand{}, false
}

// Select computes the selection of a unit from its assessment. The policy
// version is stamped by the caller. It never reads a model proposed by the
// planner. An exception request leaves the unit in exception_pending (the
// band is kept for reference) until Decide is applied; an exception the
// policy does not allow makes it invalid.
func Select(a contracts.TaskAssessment, p contracts.SelectionPolicy) contracts.TaskSelection {
	sel := contracts.TaskSelection{
		Scores:     a.Scores,
		Risk:       a.Risk,
		Delegation: p.Delegation,
	}
	total, unscored, invalid := Total(a.Scores)
	sel.Total = total

	if !slices.Contains(contracts.TaskRiskLevels, a.Risk.Level) {
		invalid = append(invalid, fmt.Sprintf("risk level %q is not one of R0..R3", a.Risk.Level))
	} else {
		sel.RequiredChecks = slices.Clone(p.Risk[a.Risk.Level].RequiredChecks)
	}
	for _, name := range contracts.ScoreFactors {
		f, _ := a.Scores.Factor(name)
		if f.Points != nil && f.Reason == "" {
			invalid = append(invalid, name+": missing reason")
		}
	}
	// A request is kept even when the unit cannot be selected yet.
	if a.ExceptionRequest != nil {
		sel.Exception = &contracts.SelectionException{Request: *a.ExceptionRequest}
	}
	if len(invalid) > 0 {
		sel.Status = contracts.SelectionInvalid
		sel.Problems = invalid
		return sel
	}
	if len(unscored) > 0 {
		sel.Status = contracts.SelectionUnscored
		sel.Problems = []string{"factors without points: " + fmt.Sprint(unscored)}
		return sel
	}
	b, ok := BandFor(p, total)
	if !ok {
		sel.Status = contracts.SelectionInvalid
		sel.Problems = []string{fmt.Sprintf("no band covers %d points", total)}
		return sel
	}
	sel.Band = &b
	sel.Model, sel.Effort, sel.Budget = b.Model, b.Effort, b.Budget
	sel.Status = contracts.SelectionReady

	if r := a.ExceptionRequest; r != nil {
		if err := CheckException(*r, p); err != nil {
			sel.Status = contracts.SelectionInvalid
			sel.Problems = []string{err.Error()}
			return sel
		}
		sel.Status = contracts.SelectionExceptionPending
		if !p.Exceptions.RequireApproval {
			dec, err := Decide(sel, contracts.ExceptionDecision{Approved: true, Approver: AutoApprover, Reason: "the policy does not require approval"})
			if err == nil {
				return dec
			}
		}
	}
	return sel
}

// CheckException validates an exception request against the policy: the
// model and effort must be allowed exceptions and the justification given.
func CheckException(r contracts.ExceptionRequest, p contracts.SelectionPolicy) error {
	if r.Model == "" && r.Effort == "" {
		return fmt.Errorf("exception: neither model nor effort requested")
	}
	if r.Model != "" && !slices.Contains(p.Exceptions.Models, r.Model) {
		return fmt.Errorf("exception: model %q is not an allowed exception", r.Model)
	}
	if r.Effort != "" && !slices.Contains(p.Exceptions.Efforts, r.Effort) {
		return fmt.Errorf("exception: effort %q is not an allowed exception", r.Effort)
	}
	if r.Problem == "" || r.WhyHighInsufficient == "" || r.ExpectedResult == "" {
		return fmt.Errorf("exception: problem, why_high_insufficient and expected_result are required")
	}
	if r.ExtraBudgetUSD < 0 {
		return fmt.Errorf("exception: extra budget cannot be negative")
	}
	return nil
}

// Decide applies the decision of a person to a selection in
// exception_pending. Approval uses the model and effort of the request (the
// band's where it left one empty) and adds the extra budget; rejection keeps
// the unit blocked as exception_rejected.
func Decide(sel contracts.TaskSelection, d contracts.ExceptionDecision) (contracts.TaskSelection, error) {
	if sel.Status != contracts.SelectionExceptionPending || sel.Exception == nil {
		return sel, fmt.Errorf("the selection has no pending exception")
	}
	if d.Approver == "" {
		return sel, fmt.Errorf("the decision needs an approver")
	}
	if !d.Approved && d.Reason == "" {
		return sel, fmt.Errorf("rejecting an exception needs a reason")
	}
	ex := *sel.Exception
	ex.Decision = &d
	sel.Exception = &ex
	if !d.Approved {
		sel.Status = contracts.SelectionExceptionRejected
		return sel, nil
	}
	if ex.Request.Model != "" {
		sel.Model = ex.Request.Model
	}
	if ex.Request.Effort != "" {
		sel.Effort = ex.Request.Effort
	}
	sel.Budget.MaxCostUSD += ex.Request.ExtraBudgetUSD
	sel.Status = contracts.SelectionReady
	return sel, nil
}
