package plan_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/plan"
	"dor/internal/workflow"
)

func phase(id string, deps ...string) plan.Phase {
	return plan.Phase{ID: id, PhaseType: workflow.PhaseDevelopment, Title: id, Weight: 1, DependsOn: deps}
}

func issueCodes(t *testing.T, err error) []plan.IssueCode {
	t.Helper()
	var verr *plan.ValidationError
	require.ErrorAs(t, err, &verr)
	codes := make([]plan.IssueCode, 0, len(verr.Issues))
	for _, issue := range verr.Issues {
		codes = append(codes, issue.Code)
	}
	return codes
}

func TestValidateAcceptsDAG(t *testing.T) {
	t.Skip("pendiente: el paquete plan es un esqueleto sin implementar (se aborda en otra historia)")
	p := plan.Plan{Version: 1, Phases: []plan.Phase{
		phase("api"),
		phase("ui"),
		phase("e2e", "api", "ui"),
	}}
	assert.NoError(t, plan.Validate(p))
}

func TestValidateRejects(t *testing.T) {
	t.Skip("pendiente: el paquete plan es un esqueleto sin implementar (se aborda en otra historia)")
	weighted := func(w int) plan.Phase { p := phase("a"); p.Weight = w; return p }
	typed := func(pt workflow.PhaseType) plan.Phase { p := phase("a"); p.PhaseType = pt; return p }

	cases := []struct {
		name string
		p    plan.Plan
		want plan.IssueCode
	}{
		{"zero version", plan.Plan{Version: 0, Phases: []plan.Phase{phase("a")}}, plan.IssueInvalidVersion},
		{"empty plan", plan.Plan{Version: 1}, plan.IssueEmptyPlan},
		{"missing id", plan.Plan{Version: 1, Phases: []plan.Phase{phase("")}}, plan.IssueMissingPhaseID},
		{"duplicate id", plan.Plan{Version: 1, Phases: []plan.Phase{phase("a"), phase("a")}}, plan.IssueDuplicatePhase},
		{"unknown phase type", plan.Plan{Version: 1, Phases: []plan.Phase{typed("deploy")}}, plan.IssueUnknownPhaseType},
		{"zero weight", plan.Plan{Version: 1, Phases: []plan.Phase{weighted(0)}}, plan.IssueInvalidWeight},
		{"negative weight", plan.Plan{Version: 1, Phases: []plan.Phase{weighted(-3)}}, plan.IssueInvalidWeight},
		{"unknown dependency", plan.Plan{Version: 1, Phases: []plan.Phase{phase("a", "ghost")}}, plan.IssueUnknownDependency},
		{"self dependency", plan.Plan{Version: 1, Phases: []plan.Phase{phase("a", "a")}}, plan.IssueSelfDependency},
		{"two-node cycle", plan.Plan{Version: 1, Phases: []plan.Phase{phase("a", "b"), phase("b", "a")}}, plan.IssueCycle},
		{"indirect cycle", plan.Plan{Version: 1, Phases: []plan.Phase{phase("a", "c"), phase("b", "a"), phase("c", "b"), phase("d")}}, plan.IssueCycle},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Contains(t, issueCodes(t, plan.Validate(tc.p)), tc.want)
		})
	}
}

func TestEligiblePhases(t *testing.T) {
	t.Skip("pendiente: el paquete plan es un esqueleto sin implementar (se aborda en otra historia)")
	p := plan.Plan{Version: 2, Phases: []plan.Phase{
		phase("ui"),
		phase("api"),
		phase("e2e", "api", "ui"),
	}}

	cases := []struct {
		name   string
		status map[string]plan.PhaseStatus
		want   []string
	}{
		{"independent phases are offered in parallel, sorted", nil, []string{"api", "ui"}},
		{"running phase is not offered again", map[string]plan.PhaseStatus{"api": plan.PhaseRunning}, []string{"ui"}},
		{"dependant waits for every dependency", map[string]plan.PhaseStatus{"api": plan.PhaseDone, "ui": plan.PhaseRunning}, nil},
		{"dependant waits while a dependency is running", map[string]plan.PhaseStatus{"api": plan.PhaseDone, "ui": plan.PhaseDone, "e2e": plan.PhaseRunning}, nil},
		{"dependant offered when all are done", map[string]plan.PhaseStatus{"api": plan.PhaseDone, "ui": plan.PhaseDone}, []string{"e2e"}},
		{"nothing left", map[string]plan.PhaseStatus{"api": plan.PhaseDone, "ui": plan.PhaseDone, "e2e": plan.PhaseDone}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := plan.EligiblePhases(p, tc.status)
			if tc.want == nil {
				assert.Empty(t, got)
				return
			}
			assert.Equal(t, tc.want, got)
		})
	}
}
