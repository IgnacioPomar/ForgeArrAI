package policy

import (
	"testing"

	"dor/pkg/contracts"
)

func pts(n int) contracts.FactorScore { return contracts.FactorScore{Points: &n, Reason: "r"} }

func assess(u, c, co, v int, risk string) contracts.TaskAssessment {
	return contracts.TaskAssessment{
		Scores: contracts.TaskScores{Uncertainty: pts(u), Coupling: pts(c), Coordination: pts(co), Verification: pts(v)},
		Risk:   contracts.TaskRisk{Level: risk, Reason: "r"},
	}
}

func TestSelectBands(t *testing.T) {
	cases := []struct {
		a      contracts.TaskAssessment
		total  int
		model  string
		effort string
		cx     string
		cost   float64
	}{
		{assess(0, 0, 0, 0, "R0"), 0, "claude-haiku-5-5", "low", "low", 1},
		{assess(1, 1, 0, 0, "R1"), 2, "claude-haiku-5-5", "low", "low", 1},
		{assess(1, 1, 1, 0, "R0"), 3, "claude-sonnet-5-5", "medium", "medium", 3},
		{assess(2, 1, 1, 1, "R0"), 5, "claude-sonnet-5-5", "high", "medium", 6},
		{assess(2, 2, 2, 0, "R0"), 6, "claude-sonnet-5-5", "high", "medium", 6},
		{assess(2, 2, 2, 1, "R0"), 7, "claude-opus-5-5", "high", "high", 10},
		{assess(2, 2, 2, 2, "R0"), 8, "claude-opus-5-5", "high", "high", 10},
	}
	for _, c := range cases {
		s := Select(c.a, basePolicy())
		if s.Status != contracts.SelectionReady || s.Total != c.total || s.Model != c.model || s.Effort != c.effort || s.Budget.MaxCostUSD != c.cost {
			t.Errorf("total %d: got %+v", c.total, s)
		}
		if got := DeriveComplexity(s.Total); got != c.cx {
			t.Errorf("complexity(%d) = %s, want %s", s.Total, got, c.cx)
		}
	}
}

func TestSelectRiskOnlyAddsChecks(t *testing.T) {
	r0 := Select(assess(1, 1, 1, 0, "R0"), basePolicy())
	r3 := Select(assess(1, 1, 1, 0, "R3"), basePolicy())
	if r0.Model != r3.Model || r0.Effort != r3.Effort || r0.Budget != r3.Budget {
		t.Fatalf("risk changed the selection: %+v vs %+v", r0, r3)
	}
	if len(r0.RequiredChecks) != 0 || len(r3.RequiredChecks) != 3 {
		t.Fatalf("checks: %v / %v", r0.RequiredChecks, r3.RequiredChecks)
	}
}

func TestSelectUnscoredAndInvalid(t *testing.T) {
	a := assess(1, 1, 1, 1, "R0")
	a.Scores.Coupling.Points = nil
	if s := Select(a, basePolicy()); s.Status != contracts.SelectionUnscored || s.Model != "" {
		t.Fatalf("null factor: %+v", s)
	}
	a = assess(3, 1, 1, 1, "R0")
	if s := Select(a, basePolicy()); s.Status != contracts.SelectionInvalid {
		t.Fatalf("out of range: %+v", s)
	}
	a = assess(1, 1, 1, 1, "R0")
	a.Scores.Uncertainty.Reason = ""
	if s := Select(a, basePolicy()); s.Status != contracts.SelectionInvalid {
		t.Fatalf("no reason: %+v", s)
	}
	if s := Select(assess(1, 1, 1, 1, "R7"), basePolicy()); s.Status != contracts.SelectionInvalid {
		t.Fatalf("risk level: %+v", s)
	}
	a = assess(1, 1, 1, 1, "R0")
	a.Scores.Uncertainty.Points = nil
	a.Scores.Coupling.Points = new(int)
	*a.Scores.Coupling.Points = -1
	if s := Select(a, basePolicy()); s.Status != contracts.SelectionInvalid {
		t.Fatalf("negative: %+v", s)
	}
}

func TestSelectException(t *testing.T) {
	good := &contracts.ExceptionRequest{Model: "claude-opus-5-5", Effort: "xhigh", Problem: "p", WhyHighInsufficient: "w", ExpectedResult: "e", ExtraBudgetUSD: 2}
	a := assess(1, 1, 1, 0, "R0")
	a.ExceptionRequest = good
	s := Select(a, basePolicy())
	if s.Status != contracts.SelectionExceptionPending || s.Model != "claude-sonnet-5-5" {
		t.Fatalf("pending: %+v", s)
	}
	rej, err := Decide(s, contracts.ExceptionDecision{Approver: "ana", Reason: "no"})
	if err != nil || rej.Status != contracts.SelectionExceptionRejected || rej.Model != "claude-sonnet-5-5" {
		t.Fatalf("rejected: %+v %v", rej, err)
	}
	ok, err := Decide(s, contracts.ExceptionDecision{Approved: true, Approver: "ana"})
	if err != nil || ok.Status != contracts.SelectionReady || ok.Model != "claude-opus-5-5" || ok.Effort != "xhigh" || ok.Budget.MaxCostUSD != 5 {
		t.Fatalf("approved: %+v %v", ok, err)
	}
	if _, err := Decide(ok, contracts.ExceptionDecision{Approved: true, Approver: "x"}); err == nil {
		t.Fatal("decided twice")
	}
	if _, err := Decide(s, contracts.ExceptionDecision{Approved: true}); err == nil {
		t.Fatal("no approver")
	}
	if s.Exception.Decision != nil {
		t.Fatal("Decide mutated its input")
	}

	for name, mod := range map[string]func(*contracts.ExceptionRequest){
		"model":  func(r *contracts.ExceptionRequest) { r.Model = "claude-haiku-5-5" },
		"effort": func(r *contracts.ExceptionRequest) { r.Effort = "low" },
		"why":    func(r *contracts.ExceptionRequest) { r.WhyHighInsufficient = "" },
		"empty":  func(r *contracts.ExceptionRequest) { r.Model, r.Effort = "", "" },
	} {
		r := *good
		mod(&r)
		if err := CheckException(r, basePolicy()); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	fable := *good
	fable.Model = FableModel
	if err := CheckException(fable, basePolicy()); err != nil {
		t.Errorf("fable as exception: %v", err)
	}
}

func goodException() *contracts.ExceptionRequest {
	return &contracts.ExceptionRequest{Model: "claude-opus-5-5", Effort: "xhigh", Problem: "p", WhyHighInsufficient: "w", ExpectedResult: "e"}
}

func TestSelectExceptionWithoutApproval(t *testing.T) {
	p := basePolicy()
	p.Exceptions.RequireApproval = false
	a := assess(1, 1, 1, 0, "R0")
	a.ExceptionRequest = goodException()
	s := Select(a, p)
	if s.Status != contracts.SelectionReady || s.Model != "claude-opus-5-5" || s.Effort != "xhigh" ||
		s.Exception == nil || s.Exception.Decision == nil || s.Exception.Decision.Approver != AutoApprover {
		t.Fatalf("auto: %+v", s)
	}
}

func TestSelectExceptionKeptWhenNotSelectable(t *testing.T) {
	a := assess(1, 1, 1, 1, "R0")
	a.Scores.Coupling.Points = nil
	a.ExceptionRequest = goodException()
	s := Select(a, basePolicy())
	if s.Status != contracts.SelectionUnscored || s.Exception == nil || s.Exception.Request.Model != "claude-opus-5-5" {
		t.Fatalf("unscored: %+v", s)
	}
	a = assess(5, 1, 1, 1, "R0")
	a.ExceptionRequest = goodException()
	if s := Select(a, basePolicy()); s.Status != contracts.SelectionInvalid || s.Exception == nil {
		t.Fatalf("invalid: %+v", s)
	}
}

func TestSelectCarriesWarnAndDelegation(t *testing.T) {
	s := Select(assess(2, 2, 2, 2, "R0"), basePolicy())
	if s.Band == nil || s.Band.Warn != "revisar división" || !s.Delegation.SharedBudget {
		t.Fatalf("%+v", s)
	}
}

func TestSelectEmptyPolicy(t *testing.T) {
	for _, p := range []contracts.SelectionPolicy{{}, {Bands: []contracts.PolicyBand{}, Legacy: "x"}} {
		if s := Select(assess(1, 1, 1, 1, "R0"), p); s.Status != contracts.SelectionInvalid || s.Model != "" {
			t.Fatalf("%+v", s)
		}
	}
}

func TestDecideEffortOnlyKeepsBandModel(t *testing.T) {
	a := assess(1, 1, 1, 0, "R0")
	r := goodException()
	r.Model = ""
	a.ExceptionRequest = r
	s := Select(a, basePolicy())
	ok, err := Decide(s, contracts.ExceptionDecision{Approved: true, Approver: "ana"})
	if err != nil || ok.Model != "claude-sonnet-5-5" || ok.Effort != "xhigh" {
		t.Fatalf("%+v %v", ok, err)
	}
	if _, err := Decide(s, contracts.ExceptionDecision{Approver: "ana"}); err == nil {
		t.Fatal("rejection without reason accepted")
	}
}
