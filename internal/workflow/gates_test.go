package workflow_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/workflow"
	"dor/pkg/contracts"
)

// v4System is v4Def with a required system check in the final stage, which
// runs before the idea is finalized.
func v4System() workflow.Definition {
	d := v4Def()
	d.Checks["system-tests"] = workflow.CheckDef{Type: "system", Scope: "final", Required: yes()}
	d.Tools["system"] = workflow.ToolDef{Command: "make system"}
	d.Final = []workflow.Step{
		{ID: "system", Kind: workflow.KindTool, Tool: "system", Check: "system-tests"},
		{ID: "finalize", Kind: workflow.KindFinalizeIdea, After: []string{"system"}},
	}
	return d
}

func scopes(views []workflow.CheckView) []string {
	out := []string{}
	for _, v := range views {
		out = append(out, v.Scope)
	}
	return out
}

// Without gates, publishing a unit runs its unit checks (and may be skipped
// by urgency), finalizing runs the required final checks and integrating
// runs every required check; all of them reuse evidence by tree.
func TestGateDefaults(t *testing.T) {
	def := v4System()
	require.NoError(t, workflow.Validate(def))

	publish := workflow.GateRequirements(def, workflow.GatePublishUnit, "low", []string{"low"}, false)
	assert.Equal(t, []string{"unit-tests"}, ids(publish.Checks), "no review, no system check")
	assert.Equal(t, []string{workflow.ScopePublish}, scopes(publish.Checks))
	assert.True(t, publish.SkipIfTreeTested)
	assert.False(t, publish.UrgentSkip)

	final := workflow.GateRequirements(def, workflow.GateFinalizeIdea, "low", []string{"low"}, false)
	assert.Equal(t, []string{"system-tests"}, ids(final.Checks))
	assert.Equal(t, []string{workflow.ScopeFinal}, scopes(final.Checks))
	assert.True(t, final.SkipIfTreeTested)

	integration := workflow.GateRequirements(def, workflow.GateIntegration, "low", nil, false)
	assert.Equal(t, []string{"unit-tests", "review", "system-tests"}, ids(integration.Checks), "in the order of their producers")
	assert.Equal(t, []string{workflow.ScopeIntegration, workflow.ScopeIntegration, workflow.ScopeIntegration}, scopes(integration.Checks))
	assert.Equal(t, workflow.IntegrationRequirements(def, "low", []string{""}), integration.Checks)

	none := workflow.GateRequirements(v4Def(), workflow.GateFinalizeIdea, "low", nil, false)
	assert.Empty(t, none.Checks, "the development profile demands no final check")
}

// A declared gate selects the required checks of the flow by type, whatever
// their scope, and a check required only for some complexities follows the
// units of the gate.
func TestGateDeclaredSelectsByType(t *testing.T) {
	def := v4System()
	def.Checks["lint"] = workflow.CheckDef{Type: "architecture", Scope: "unit", Required: yes(), RequiredWhen: "complexity:high"}
	def.Tools["lint"] = workflow.ToolDef{Command: "make lint"}
	def.Unit = append(def.Unit[:1], append([]workflow.Step{{ID: "lint", Kind: workflow.KindTool, Tool: "lint", After: []string{"implement"}, Check: "lint", When: "complexity:high"}}, def.Unit[1:]...)...)
	def.Unit[len(def.Unit)-1].After = []string{"review", "lint"}
	def.Gates = &workflow.Gates{
		PublishUnit:  &workflow.Gate{CheckTypes: []string{"unit", "architecture", "system"}},
		FinalizeIdea: &workflow.Gate{CheckTypes: []string{"unit", "system"}, SkipIfTreeTested: true},
		Integration:  &workflow.Gate{CheckTypes: []string{}},
	}
	require.NoError(t, workflow.Validate(def))

	low := workflow.GateRequirements(def, workflow.GatePublishUnit, "low", []string{"low"}, false)
	assert.Equal(t, []string{"unit-tests", "system-tests"}, ids(low.Checks))
	assert.False(t, low.SkipIfTreeTested)
	high := workflow.GateRequirements(def, workflow.GatePublishUnit, "low", []string{"high"}, false)
	assert.Equal(t, []string{"lint", "unit-tests", "system-tests"}, ids(high.Checks))

	final := workflow.GateRequirements(def, workflow.GateFinalizeIdea, "low", []string{"low", "high"}, false)
	assert.Equal(t, []string{"unit-tests", "system-tests"}, ids(final.Checks), "the unit tests run again on the tip of the idea")
	assert.Equal(t, []string{workflow.ScopeFinal, workflow.ScopeFinal}, scopes(final.Checks))

	assert.Empty(t, workflow.GateRequirements(def, workflow.GateIntegration, "low", nil, false).Checks, "an empty list runs nothing")
}

// Urgency only skips a gate that allows it, and only publish_unit can.
func TestGateUrgency(t *testing.T) {
	def := v4Def()
	assert.True(t, workflow.GateRequirements(def, workflow.GatePublishUnit, "low", nil, true).UrgentSkip)
	assert.False(t, workflow.GateRequirements(def, workflow.GatePublishUnit, "low", nil, false).UrgentSkip)
	assert.False(t, workflow.GateRequirements(def, workflow.GateFinalizeIdea, "low", nil, true).UrgentSkip)
	assert.False(t, workflow.GateRequirements(def, workflow.GateIntegration, "low", nil, true).UrgentSkip)

	def.Gates = &workflow.Gates{PublishUnit: &workflow.Gate{CheckTypes: []string{"unit"}, SkipIfTreeTested: true}}
	require.NoError(t, workflow.Validate(def))
	assert.False(t, workflow.GateRequirements(def, workflow.GatePublishUnit, "low", nil, true).UrgentSkip, "the flow does not allow it")
}

// The seed writes the default gates out: it demands the same as a flow
// without gates.
func TestSeedV4GatesAreTheDefaults(t *testing.T) {
	seed := loadFixture(t, "seed.v4.json")
	require.NotNil(t, seed.Gates)
	bare := seed
	bare.Gates = nil
	for _, gate := range workflow.GateNames {
		for _, urgent := range []bool{false, true} {
			assert.Equal(t, workflow.GateRequirements(bare, gate, "high", []string{"low", "high"}, urgent),
				workflow.GateRequirements(seed, gate, "high", []string{"low", "high"}, urgent), gate)
		}
	}
}

func TestGateValidation(t *testing.T) {
	type issue = workflow.Issue
	cases := []struct {
		name  string
		gates workflow.Gates
		want  []issue
	}{
		{
			name:  "check_types is mandatory",
			gates: workflow.Gates{Integration: &workflow.Gate{SkipIfTreeTested: true}},
			want:  []issue{{Gate: "integration", Code: workflow.IssueInvalidGate}},
		},
		{
			name:  "unknown and repeated types",
			gates: workflow.Gates{FinalizeIdea: &workflow.Gate{CheckTypes: []string{"unit", "smoke", "unit"}}},
			want:  []issue{{Gate: "finalize_idea", Code: workflow.IssueInvalidGate}, {Gate: "finalize_idea", Code: workflow.IssueInvalidGate}},
		},
		{
			name:  "a type without producer",
			gates: workflow.Gates{Integration: &workflow.Gate{CheckTypes: []string{"unit", "mutation"}}},
			want:  []issue{{Gate: "integration", Code: workflow.IssueGateTypeNotProduced}},
		},
		{
			name:  "publishing a unit never reviews again",
			gates: workflow.Gates{PublishUnit: &workflow.Gate{CheckTypes: []string{"unit", "review"}}},
			want:  []issue{{Gate: "publish_unit", Code: workflow.IssueInvalidGate}},
		},
		{
			name: "only publish_unit is skipped by urgency",
			gates: workflow.Gates{
				FinalizeIdea: &workflow.Gate{CheckTypes: []string{}, AllowUrgentSkip: true},
				Integration:  &workflow.Gate{CheckTypes: []string{"unit"}, AllowUrgentSkip: true},
			},
			want: []issue{{Gate: "finalize_idea", Code: workflow.IssueInvalidGate}, {Gate: "integration", Code: workflow.IssueInvalidGate}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := v4Def()
			d.Gates = &tc.gates
			assert.Equal(t, tc.want, located(t, workflow.Validate(d)))
		})
	}

	// A check that no step produces does not make its type available.
	orphan := v4Def()
	orphan.Checks["mutants"] = workflow.CheckDef{Type: "mutation", Scope: "final", Required: yes()}
	orphan.Gates = &workflow.Gates{Integration: &workflow.Gate{CheckTypes: []string{"mutation"}}}
	assert.Contains(t, located(t, workflow.Validate(orphan)), issue{Gate: "integration", Code: workflow.IssueGateTypeNotProduced})

	// Gates belong to v4.
	v3 := v3Def()
	v3.Gates = &workflow.Gates{}
	assert.Equal(t, []issue{{Code: workflow.IssueFieldNotInSchema}}, located(t, workflow.Validate(v3)))
	v1 := loadFixture(t, "development.v1.json")
	v1.Gates = &workflow.Gates{}
	assert.Equal(t, []issue{{Code: workflow.IssueFieldNotInSchema}}, located(t, workflow.Validate(v1)))

	// A gate is located in the error and its unknown fields do not parse.
	d := v4Def()
	d.Gates = &workflow.Gates{PublishUnit: &workflow.Gate{}}
	assert.ErrorContains(t, workflow.Validate(d), "invalid_gate(gate:publish_unit)")
	_, err := workflow.Parse([]byte(`{"schema_version": 4, "gates": {"deploy": {"check_types": []}}}`))
	assert.ErrorIs(t, err, workflow.ErrInvalidDefinition)
	_, err = workflow.Parse([]byte(`{"schema_version": 4, "gates": {"integration": {"check_types": [], "always": true}}}`))
	assert.ErrorIs(t, err, workflow.ErrInvalidDefinition)
}

// passOn launches and records a passing run of check in unit on commit,
// whose tree the runner reports.
func passOn(t *testing.T, l workflow.Ledger, def workflow.Definition, check, unit, commit, tree string, hashes map[string]string) workflow.Ledger {
	t.Helper()
	c := checkView(t, def, check)
	l = workflow.Start(l, c, unit, workflow.Run{WorkItemID: "w-" + commit, Attempt: 1, Commit: commit}, hashes[check], at)
	l, verdict := workflow.Record(l, workflow.Result{CheckID: check, Scope: c.Scope, Unit: unit, WorkItemID: "w-" + commit, Attempt: 1,
		Commit: commit, Tree: tree, Passed: true, At: at}, commit)
	require.Equal(t, workflow.VerdictAccepted, verdict)
	return l
}

var gatePrompts = map[string]string{"adversary@1": "sha-adv", "implementer@1": "sha-impl"}

// The squashed candidate of a unit has the tree of the tip the unit tested:
// its unit tests are not run again, their evidence is reused on the
// candidate with a tree_identical event, and applying the gate again
// changes nothing.
func TestGateReusesAnIdenticalTree(t *testing.T) {
	def := v4Def()
	hashes := workflow.Hashes(def, gatePrompts)
	l := passOn(t, workflow.Ledger{}, def, "unit-tests", "u1", "tip", "tree-1", hashes)
	got, ok := l.FindByTree("unit-tests", "tree-1", hashes["unit-tests"])
	require.True(t, ok)
	assert.Equal(t, "tip", got.Commit)
	assert.Equal(t, "tree-1", got.TreeSHA, "the evidence keeps the tree tested")

	demand := workflow.GateRequirements(def, workflow.GatePublishUnit, "low", []string{"low"}, false)
	squash := workflow.Candidate{Unit: "u1", Commit: "squash", Tree: "tree-1"}
	l, run := workflow.ApplyGate(l, demand, squash, hashes, at)
	assert.Empty(t, run, "nothing runs again")
	e, ok := workflow.FindEvidence(l.Checks, "unit-tests", workflow.ScopePublish, "u1")
	require.True(t, ok)
	assert.Equal(t, contracts.CheckPassed, e.Status)
	assert.Equal(t, "squash", e.Commit)
	assert.Equal(t, "tree-1", e.TreeSHA)
	assert.Equal(t, hashes["unit-tests"], e.ConfigHash)
	assert.Equal(t, "w-tip", e.WorkItemID, "it points at the run that produced it")
	assert.True(t, workflow.Current(e, "squash", hashes["unit-tests"]))
	last := l.Events[len(l.Events)-1]
	assert.Equal(t, contracts.TaskEvent{At: at, Kind: contracts.EventGate, Unit: "u1", StepID: "unit_tests", CheckID: "unit-tests",
		Reason: contracts.ReasonTreeIdentical, OldCommit: "tip", NewCommit: "squash"}, last)
	assert.Equal(t, "squash", l.Attempts[len(l.Attempts)-1].Commit)
	assert.Empty(t, workflow.GatePending(l, demand, squash, hashes))
	assert.False(t, workflow.GateSkipped(l, demand, squash))

	again, run := workflow.ApplyGate(l, demand, squash, hashes, at)
	assert.Empty(t, run)
	assert.Equal(t, l, again, "applying the gate twice changes nothing")

	// The unit evidence itself is untouched.
	unit, ok := workflow.FindEvidence(l.Checks, "unit-tests", workflow.ScopeUnit, "u1")
	require.True(t, ok)
	assert.Equal(t, "tip", unit.Commit)
}

// A different tree, a gate that does not reuse, or another configuration
// run the check again.
func TestGateRunsWhenTheTreeOrTheConfigurationDiffer(t *testing.T) {
	def := v4Def()
	hashes := workflow.Hashes(def, gatePrompts)
	base := passOn(t, workflow.Ledger{}, def, "unit-tests", "u1", "tip", "tree-1", hashes)
	demand := workflow.GateRequirements(def, workflow.GatePublishUnit, "low", []string{"low"}, false)

	check := func(t *testing.T, d workflow.GateDemand, c workflow.Candidate, hashes map[string]string) {
		t.Helper()
		l, run := workflow.ApplyGate(base, d, c, hashes, at)
		assert.Equal(t, []string{"unit-tests"}, ids(run))
		e, ok := workflow.FindEvidence(l.Checks, "unit-tests", workflow.ScopePublish, "u1")
		require.True(t, ok)
		assert.Equal(t, contracts.CheckPending, e.Status)
		assert.Len(t, l.Events, len(base.Events), "nothing was reused or skipped")
		assert.Equal(t, []string{"unit-tests"}, ids(workflow.GatePending(l, d, c, hashes)))
	}
	t.Run("another tree", func(t *testing.T) {
		check(t, demand, workflow.Candidate{Unit: "u1", Commit: "squash", Tree: "tree-2"}, hashes)
	})
	t.Run("unknown tree", func(t *testing.T) {
		check(t, demand, workflow.Candidate{Unit: "u1", Commit: "squash"}, hashes)
	})
	t.Run("the gate does not reuse", func(t *testing.T) {
		d := demand
		d.SkipIfTreeTested = false
		check(t, d, workflow.Candidate{Unit: "u1", Commit: "squash", Tree: "tree-1"}, hashes)
	})
	t.Run("the configuration changed", func(t *testing.T) {
		changed := v4Def()
		changed.Tools["unit"] = workflow.ToolDef{Command: "go test -race -json ./...", Evaluator: "go-test-json"}
		newHashes := workflow.Hashes(changed, gatePrompts)
		require.NotEqual(t, hashes["unit-tests"], newHashes["unit-tests"])
		_, ok := base.FindByTree("unit-tests", "tree-1", newHashes["unit-tests"])
		assert.False(t, ok)
		check(t, demand, workflow.Candidate{Unit: "u1", Commit: "squash", Tree: "tree-1"}, newHashes)
	})
	t.Run("a failed run is not reused", func(t *testing.T) {
		c := checkView(t, def, "unit-tests")
		l := workflow.Start(workflow.Ledger{}, c, "u1", workflow.Run{WorkItemID: "w1", Attempt: 1, Commit: "tip"}, hashes["unit-tests"], at)
		l, _ = workflow.Record(l, workflow.Result{CheckID: c.ID, Scope: c.Scope, Unit: "u1", WorkItemID: "w1", Attempt: 1,
			Commit: "tip", Tree: "tree-1", Passed: false, At: at}, "tip")
		_, ok := l.FindByTree("unit-tests", "tree-1", hashes["unit-tests"])
		assert.False(t, ok)
	})
}

// A run in flight on the candidate is not launched again.
func TestGateKeepsARunInFlight(t *testing.T) {
	def := v4Def()
	hashes := workflow.Hashes(def, gatePrompts)
	demand := workflow.GateRequirements(def, workflow.GatePublishUnit, "low", []string{"low"}, false)
	squash := workflow.Candidate{Unit: "u1", Commit: "squash", Tree: "tree-2"}
	l, run := workflow.ApplyGate(workflow.Ledger{}, demand, squash, hashes, at)
	require.Len(t, run, 1)
	l = workflow.Start(l, run[0], "u1", workflow.Run{WorkItemID: "w9", Attempt: 1, Commit: "squash"}, hashes["unit-tests"], at)
	again, run := workflow.ApplyGate(l, demand, squash, hashes, at)
	assert.Empty(t, run)
	assert.Equal(t, l, again)
	l, verdict := workflow.Record(l, workflow.Result{CheckID: "unit-tests", Scope: workflow.ScopePublish, Unit: "u1", WorkItemID: "w9", Attempt: 1,
		Commit: "squash", Tree: "tree-2", Passed: true, At: at}, "squash")
	require.Equal(t, workflow.VerdictAccepted, verdict)
	assert.Empty(t, workflow.GatePending(l, demand, squash, hashes))
}

// Under urgency the checks of publish_unit are recorded as skipped, never
// as passed: the gate lets the candidate through, its evidence is not
// current and it is never reused by tree.
func TestGateUrgentSkip(t *testing.T) {
	def := v4Def()
	hashes := workflow.Hashes(def, gatePrompts)
	demand := workflow.GateRequirements(def, workflow.GatePublishUnit, "low", []string{"low"}, true)
	require.True(t, demand.UrgentSkip)
	squash := workflow.Candidate{Unit: "u1", Commit: "squash", Tree: "tree-1"}

	l, run := workflow.ApplyGate(workflow.Ledger{}, demand, squash, hashes, at)
	assert.Empty(t, run, "nothing runs")
	e, ok := workflow.FindEvidence(l.Checks, "unit-tests", workflow.ScopePublish, "u1")
	require.True(t, ok)
	assert.Equal(t, contracts.CheckSkipped, e.Status)
	assert.Equal(t, "squash", e.Commit)
	assert.Contains(t, e.Diagnostics, "urgency")
	assert.False(t, workflow.Current(e, "squash", hashes["unit-tests"]), "a skip is never green")
	require.Len(t, l.Events, 1)
	assert.Equal(t, contracts.ReasonUrgentSkip, l.Events[0].Reason)
	assert.Equal(t, contracts.EventGate, l.Events[0].Kind)
	require.Len(t, l.Attempts, 1)
	assert.Equal(t, contracts.CheckSkipped, l.Attempts[0].Status)
	assert.Empty(t, workflow.GatePending(l, demand, squash, hashes))
	assert.True(t, workflow.GateSkipped(l, demand, squash))
	_, reusable := l.FindByTree("unit-tests", "tree-1", hashes["unit-tests"])
	assert.False(t, reusable)

	again, _ := workflow.ApplyGate(l, demand, squash, hashes, at)
	assert.Equal(t, l, again)

	// Switched off again, the skipped check runs.
	calm := workflow.GateRequirements(def, workflow.GatePublishUnit, "low", []string{"low"}, false)
	assert.Equal(t, []string{"unit-tests"}, ids(workflow.GatePending(l, calm, squash, hashes)))
	_, run = workflow.ApplyGate(l, calm, squash, hashes, at)
	assert.Equal(t, []string{"unit-tests"}, ids(run))

	// Evidence already current on the candidate is not downgraded.
	passed := passOn(t, workflow.Ledger{}, def, "unit-tests", "u1", "tip", "tree-1", hashes)
	passed, _ = workflow.ApplyGate(passed, calm, squash, hashes, at)
	urgent, _ := workflow.ApplyGate(passed, demand, squash, hashes, at)
	assert.Equal(t, passed, urgent)
	assert.False(t, workflow.GateSkipped(urgent, demand, squash))
}

// A review is never reused by tree: whether it still holds depends on the
// patch it reviewed.
func TestReviewIsNotReusedByTree(t *testing.T) {
	def := v4Def()
	hashes := workflow.Hashes(def, gatePrompts)
	l := passOn(t, workflow.Ledger{}, def, "review", "u1", "tip", "tree-1", hashes)
	_, ok := l.FindByTree("review", "tree-1", hashes["review"])
	assert.False(t, ok)
}

// On the candidate of an integration a review is kept when the candidate
// holds exactly the change that was reviewed (the tree of the idea, no
// conflict resolved) and the review held wherever it ran: the review of
// every unit passed. Otherwise it is left to run on the candidate.
func TestIntegrationKeepsTheReviewsOfTheSameChange(t *testing.T) {
	def := v4Def()
	hashes := workflow.Hashes(def, gatePrompts)
	demand := workflow.GateRequirements(def, workflow.GateIntegration, "low", []string{"low", "low"}, false)
	require.Equal(t, []string{"unit-tests", "review"}, ids(demand.Checks))
	l := passOn(t, workflow.Ledger{}, def, "review", "u1", "tip-1", "tree-1", hashes)
	l = passOn(t, l, def, "review", "u2", "tip-2", "tree-2", hashes)
	merge := workflow.Candidate{Commit: "merge", Tree: "idea-tree"}
	l, run := workflow.ApplyGate(l, demand, merge, hashes, at)
	assert.Equal(t, []string{"unit-tests", "review"}, ids(run))

	kept := workflow.KeepGateReviews(l, demand, merge, "idea-tip", true, hashes, at)
	e, ok := workflow.FindEvidence(kept.Checks, "review", workflow.ScopeIntegration, "")
	require.True(t, ok)
	assert.Equal(t, contracts.CheckPassed, e.Status)
	assert.Equal(t, "merge", e.Commit)
	assert.True(t, workflow.Current(e, "merge", hashes["review"]))
	assert.Contains(t, e.Diagnostics, "idea-tip")
	assert.Equal(t, contracts.TaskEvent{At: at, Kind: contracts.EventGate, StepID: "review", CheckID: "review",
		Reason: contracts.ReasonTreeIdentical, OldCommit: "idea-tip", NewCommit: "merge"}, kept.Events[len(kept.Events)-1])
	assert.Equal(t, []string{"unit-tests"}, ids(workflow.GatePending(kept, demand, merge, hashes)), "only the tests are left to run")
	assert.Equal(t, kept, workflow.KeepGateReviews(kept, demand, merge, "idea-tip", true, hashes, at), "applying it twice changes nothing")

	t.Run("another change", func(t *testing.T) {
		assert.Equal(t, l, workflow.KeepGateReviews(l, demand, merge, "idea-tip", false, hashes, at))
	})
	t.Run("a review that failed somewhere", func(t *testing.T) {
		c := checkView(t, def, "review")
		failed := workflow.Start(l, c, "u3", workflow.Run{WorkItemID: "w3", Attempt: 1, Commit: "tip-3"}, hashes["review"], at)
		failed, _ = workflow.Record(failed, workflow.Result{CheckID: "review", Scope: c.Scope, Unit: "u3", WorkItemID: "w3", Attempt: 1,
			Commit: "tip-3", Passed: false, At: at}, "tip-3")
		assert.Equal(t, failed, workflow.KeepGateReviews(failed, demand, merge, "idea-tip", true, hashes, at))
	})
	t.Run("another configuration", func(t *testing.T) {
		changed := map[string]string{"unit-tests": hashes["unit-tests"], "review": "other"}
		assert.Equal(t, l, workflow.KeepGateReviews(l, demand, merge, "idea-tip", true, changed, at))
	})
	t.Run("never reviewed", func(t *testing.T) {
		none, _ := workflow.ApplyGate(workflow.Ledger{}, demand, merge, hashes, at)
		assert.Equal(t, none, workflow.KeepGateReviews(none, demand, merge, "idea-tip", true, hashes, at))
	})
}

// Failed tests are the failed checks of unit, system or mutation tests on
// the commit and scope asked; a failed review, a pass or another commit are not.
func TestFailedTests(t *testing.T) {
	checks := []contracts.CheckEvidence{
		{CheckID: "unit-tests", Type: workflow.CheckUnit, Scope: workflow.ScopeIntegration, Status: contracts.CheckFailed, Commit: "m1"},
		{CheckID: "system", Type: workflow.CheckSystem, Scope: workflow.ScopeIntegration, Status: contracts.CheckPassed, Commit: "m1"},
		{CheckID: "review", Type: workflow.CheckReview, Scope: workflow.ScopeIntegration, Status: contracts.CheckFailed, Commit: "m1"},
		{CheckID: "mutation", Type: workflow.CheckMutation, Scope: workflow.ScopeIntegration, Status: contracts.CheckFailed, Commit: "m1"},
		{CheckID: "old", Type: workflow.CheckUnit, Scope: workflow.ScopeIntegration, Status: contracts.CheckFailed, Commit: "m0"},
		{CheckID: "unit-final", Type: workflow.CheckUnit, Scope: workflow.ScopeFinal, Status: contracts.CheckFailed, Commit: "m1"},
	}
	assert.Equal(t, []string{"unit-tests", "mutation"}, workflow.FailedTests(checks, workflow.ScopeIntegration, "m1"))
	assert.Empty(t, workflow.FailedTests(checks, workflow.ScopeIntegration, "m9"))
}

// The risk of a unit adds the checks the policy names to the demand of the
// gates, and resolves unit_risk conditions; it changes nothing else.
func TestUnitRiskSafeguards(t *testing.T) {
	def := v4System()
	def.Checks["mut"] = workflow.CheckDef{Type: "mutation", Scope: "unit", Required: yes(), RequiredWhen: "unit_risk:R3"}
	def.Tools["mut"] = workflow.ToolDef{Command: "make mut"}
	def.Unit = append(def.Unit[:1], append([]workflow.Step{{ID: "mut", Kind: workflow.KindTool, Tool: "mut", After: []string{"implement"}, Check: "mut"}}, def.Unit[1:]...)...)
	def.Unit[len(def.Unit)-1].After = []string{"review", "mut"}
	def.Gates = &workflow.Gates{PublishUnit: &workflow.Gate{CheckTypes: []string{"unit", "mutation"}}}
	require.NoError(t, workflow.Validate(def))

	r0 := workflow.UnitSafety{Risk: "R0"}
	r3 := workflow.UnitSafety{Risk: "R3"}
	assert.Equal(t, []string{"review", "unit-tests"}, ids(workflow.Requirements(def, workflow.ScopeUnit, "low", "low", r0)))
	assert.Equal(t, []string{"mut", "review", "unit-tests"}, ids(workflow.Requirements(def, workflow.ScopeUnit, "low", "low", r3)))
	assert.Contains(t, ids(workflow.Requirements(def, workflow.ScopeUnit, "low", "low")), "mut", "an unknown unit risk is not a low one")

	safe := workflow.UnitSafety{Risk: "R0", Safeguards: []string{"mutation"}}
	assert.Equal(t, []string{"mut", "review", "unit-tests"}, ids(workflow.Requirements(def, workflow.ScopeUnit, "low", "low", safe)), "a safeguard names a check by type")
	assert.Equal(t, []string{"review", "unit-tests"}, ids(workflow.Requirements(def, workflow.ScopeUnit, "low", "low", workflow.UnitSafety{Risk: "R0", Safeguards: []string{"nope"}})))

	d := workflow.GateRequirements(def, workflow.GatePublishUnit, "low", []string{"low"}, false, safe)
	assert.Contains(t, ids(d.Checks), "mut")
	d = workflow.GateRequirements(def, workflow.GatePublishUnit, "low", []string{"low", "low"}, false, r0, r3)
	assert.Contains(t, ids(d.Checks), "mut")
	d = workflow.GateRequirements(def, workflow.GatePublishUnit, "low", []string{"low", "low"}, false, r0, r0)
	assert.NotContains(t, ids(d.Checks), "mut")
}

// The check names of the selection policy are satisfied by check types.
func TestPolicySafeguardNames(t *testing.T) {
	def := v4System()
	got := workflow.Requirements(def, workflow.ScopeUnit, "low", "low", workflow.UnitSafety{Risk: "R2", Safeguards: []string{"independent_review", "negative_tests"}})
	assert.Contains(t, ids(got), "review")
	assert.Equal(t, []string{"negative_tests"}, workflow.UnmatchedSafeguards(def, []string{"independent_review", "negative_tests"}), "v4Def has no mutation check")
	assert.Equal(t, []string{"failure_recovery", "nope"}, workflow.UnmatchedSafeguards(def, []string{"failure_recovery", "unit", "nope"}))

	def.Checks["mut"] = workflow.CheckDef{Type: "mutation", Scope: "unit", Required: yes(), RequiredWhen: "unit_risk:R3"}
	assert.Empty(t, workflow.UnmatchedSafeguards(def, []string{"negative_tests"}))
}

func TestSeedAndIntegrationWithSafeguards(t *testing.T) {
	def := v4System()
	def.Checks["mut"] = workflow.CheckDef{Type: "mutation", Scope: "unit", Required: yes(), RequiredWhen: "unit_risk:R3"}
	def.Tools["mut"] = workflow.ToolDef{Command: "make mut"}
	def.Unit = append(def.Unit[:1], append([]workflow.Step{{ID: "mut", Kind: workflow.KindTool, Tool: "mut", After: []string{"implement"}, Check: "mut"}}, def.Unit[1:]...)...)
	def.Unit[len(def.Unit)-1].After = []string{"review", "mut"}
	require.NoError(t, workflow.Validate(def))

	r3 := workflow.UnitSafety{Risk: "R3"}
	r0 := workflow.UnitSafety{Risk: "R0"}
	req := func(l workflow.Ledger) bool {
		for _, e := range l.Checks {
			if e.CheckID == "mut" {
				return e.Required
			}
		}
		return false
	}
	assert.True(t, req(workflow.Seed(workflow.Ledger{}, def, workflow.ScopeUnit, "u1", "low", "low", time.Now(), r3)))
	assert.False(t, req(workflow.Seed(workflow.Ledger{}, def, workflow.ScopeUnit, "u1", "low", "low", time.Now(), r0)))

	assert.Contains(t, ids(workflow.IntegrationRequirements(def, "low", []string{"low", "low"}, r0, r3)), "mut")
	assert.NotContains(t, ids(workflow.IntegrationRequirements(def, "low", []string{"low", "low"}, r0, r0)), "mut")
}
