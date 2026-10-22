package workflowdef_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

// v4System is v4Def with a required system check in the final stage, which
// runs before the idea is finalized.
func v4System() workflowdef.Definition {
	d := v4Def()
	d.Checks["system-tests"] = workflowdef.CheckDef{Type: "system", Scope: "final", Required: yes()}
	d.Tools["system"] = workflowdef.ToolDef{Command: "make system"}
	d.Final = []workflowdef.Step{
		{ID: "system", Kind: workflowdef.KindTool, Tool: "system", Check: "system-tests"},
		{ID: "finalize", Kind: workflowdef.KindFinalizeStory, After: []string{"system"}},
	}
	return d
}

func scopes(views []workflowdef.CheckView) []string {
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
	require.NoError(t, workflowdef.Validate(def))

	publish := workflowdef.GateRequirements(def, workflowdef.GatePublishTask, "low", []string{"low"}, false)
	assert.Equal(t, []string{"unit-tests"}, ids(publish.Checks), "no review, no system check")
	assert.Equal(t, []string{workflowdef.ScopePublish}, scopes(publish.Checks))
	assert.True(t, publish.SkipIfTreeTested)
	assert.False(t, publish.UrgentSkip)

	final := workflowdef.GateRequirements(def, workflowdef.GateFinalizeStory, "low", []string{"low"}, false)
	assert.Equal(t, []string{"system-tests"}, ids(final.Checks))
	assert.Equal(t, []string{workflowdef.ScopeFinal}, scopes(final.Checks))
	assert.True(t, final.SkipIfTreeTested)

	integration := workflowdef.GateRequirements(def, workflowdef.GateIntegration, "low", nil, false)
	assert.Equal(t, []string{"unit-tests", "review", "system-tests"}, ids(integration.Checks), "in the order of their producers")
	assert.Equal(t, []string{workflowdef.ScopeIntegration, workflowdef.ScopeIntegration, workflowdef.ScopeIntegration}, scopes(integration.Checks))
	assert.Equal(t, workflowdef.IntegrationRequirements(def, "low", []string{""}), integration.Checks)

	none := workflowdef.GateRequirements(v4Def(), workflowdef.GateFinalizeStory, "low", nil, false)
	assert.Empty(t, none.Checks, "the development profile demands no final check")
}

// A declared gate selects the required checks of the flow by type, whatever
// their scope, and a check required only for some complexities follows the
// units of the gate.
func TestGateDeclaredSelectsByType(t *testing.T) {
	def := v4System()
	def.Checks["lint"] = workflowdef.CheckDef{Type: "architecture", Scope: "unit", Required: yes(), RequiredWhen: "complexity:high"}
	def.Tools["lint"] = workflowdef.ToolDef{Command: "make lint"}
	def.Task = append(def.Task[:1], append([]workflowdef.Step{{ID: "lint", Kind: workflowdef.KindTool, Tool: "lint", After: []string{"implement"}, Check: "lint", When: "complexity:high"}}, def.Task[1:]...)...)
	def.Task[len(def.Task)-1].After = []string{"review", "lint"}
	def.Gates = &workflowdef.Gates{
		PublishTask:   &workflowdef.Gate{CheckTypes: []string{"unit", "architecture", "system"}},
		FinalizeStory: &workflowdef.Gate{CheckTypes: []string{"unit", "system"}, SkipIfTreeTested: true},
		Integration:   &workflowdef.Gate{CheckTypes: []string{}},
	}
	require.NoError(t, workflowdef.Validate(def))

	low := workflowdef.GateRequirements(def, workflowdef.GatePublishTask, "low", []string{"low"}, false)
	assert.Equal(t, []string{"unit-tests", "system-tests"}, ids(low.Checks))
	assert.False(t, low.SkipIfTreeTested)
	high := workflowdef.GateRequirements(def, workflowdef.GatePublishTask, "low", []string{"high"}, false)
	assert.Equal(t, []string{"lint", "unit-tests", "system-tests"}, ids(high.Checks))

	final := workflowdef.GateRequirements(def, workflowdef.GateFinalizeStory, "low", []string{"low", "high"}, false)
	assert.Equal(t, []string{"unit-tests", "system-tests"}, ids(final.Checks), "the unit tests run again on the tip of the idea")
	assert.Equal(t, []string{workflowdef.ScopeFinal, workflowdef.ScopeFinal}, scopes(final.Checks))

	assert.Empty(t, workflowdef.GateRequirements(def, workflowdef.GateIntegration, "low", nil, false).Checks, "an empty list runs nothing")
}

// Urgency only skips a gate that allows it, and only publish_unit can.
func TestGateUrgency(t *testing.T) {
	def := v4Def()
	assert.True(t, workflowdef.GateRequirements(def, workflowdef.GatePublishTask, "low", nil, true).UrgentSkip)
	assert.False(t, workflowdef.GateRequirements(def, workflowdef.GatePublishTask, "low", nil, false).UrgentSkip)
	assert.False(t, workflowdef.GateRequirements(def, workflowdef.GateFinalizeStory, "low", nil, true).UrgentSkip)
	assert.False(t, workflowdef.GateRequirements(def, workflowdef.GateIntegration, "low", nil, true).UrgentSkip)

	def.Gates = &workflowdef.Gates{PublishTask: &workflowdef.Gate{CheckTypes: []string{"unit"}, SkipIfTreeTested: true}}
	require.NoError(t, workflowdef.Validate(def))
	assert.False(t, workflowdef.GateRequirements(def, workflowdef.GatePublishTask, "low", nil, true).UrgentSkip, "the flow does not allow it")
}

// The seed writes the default gates out: it demands the same as a flow
// without gates.
func TestSeedV4GatesAreTheDefaults(t *testing.T) {
	seed := loadFixture(t, "seed.v4.json")
	require.NotNil(t, seed.Gates)
	bare := seed
	bare.Gates = nil
	for _, gate := range workflowdef.GateNames {
		for _, urgent := range []bool{false, true} {
			assert.Equal(t, workflowdef.GateRequirements(bare, gate, "high", []string{"low", "high"}, urgent),
				workflowdef.GateRequirements(seed, gate, "high", []string{"low", "high"}, urgent), gate)
		}
	}
}

func TestGateValidation(t *testing.T) {
	type issue = workflowdef.Issue
	cases := []struct {
		name  string
		gates workflowdef.Gates
		want  []issue
	}{
		{
			name:  "check_types is mandatory",
			gates: workflowdef.Gates{Integration: &workflowdef.Gate{SkipIfTreeTested: true}},
			want:  []issue{{Gate: "integration", Code: workflowdef.IssueInvalidGate}},
		},
		{
			name:  "unknown and repeated types",
			gates: workflowdef.Gates{FinalizeStory: &workflowdef.Gate{CheckTypes: []string{"unit", "smoke", "unit"}}},
			want:  []issue{{Gate: "finalize_story", Code: workflowdef.IssueInvalidGate}, {Gate: "finalize_story", Code: workflowdef.IssueInvalidGate}},
		},
		{
			name:  "a type without producer",
			gates: workflowdef.Gates{Integration: &workflowdef.Gate{CheckTypes: []string{"unit", "mutation"}}},
			want:  []issue{{Gate: "integration", Code: workflowdef.IssueGateTypeNotProduced}},
		},
		{
			name:  "publishing a unit never reviews again",
			gates: workflowdef.Gates{PublishTask: &workflowdef.Gate{CheckTypes: []string{"unit", "review"}}},
			want:  []issue{{Gate: "publish_task", Code: workflowdef.IssueInvalidGate}},
		},
		{
			name: "only publish_unit is skipped by urgency",
			gates: workflowdef.Gates{
				FinalizeStory: &workflowdef.Gate{CheckTypes: []string{}, AllowUrgentSkip: true},
				Integration:   &workflowdef.Gate{CheckTypes: []string{"unit"}, AllowUrgentSkip: true},
			},
			want: []issue{{Gate: "finalize_story", Code: workflowdef.IssueInvalidGate}, {Gate: "integration", Code: workflowdef.IssueInvalidGate}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := v4Def()
			d.Gates = &tc.gates
			assert.Equal(t, tc.want, located(t, workflowdef.Validate(d)))
		})
	}

	// A check that no step produces does not make its type available.
	orphan := v4Def()
	orphan.Checks["mutants"] = workflowdef.CheckDef{Type: "mutation", Scope: "final", Required: yes()}
	orphan.Gates = &workflowdef.Gates{Integration: &workflowdef.Gate{CheckTypes: []string{"mutation"}}}
	assert.Contains(t, located(t, workflowdef.Validate(orphan)), issue{Gate: "integration", Code: workflowdef.IssueGateTypeNotProduced})

	// Gates belong to v4.
	v3 := v3Def()
	v3.Gates = &workflowdef.Gates{}
	assert.Equal(t, []issue{{Code: workflowdef.IssueFieldNotInSchema}}, located(t, workflowdef.Validate(v3)))
	v1 := loadFixture(t, "development.v1.json")
	v1.Gates = &workflowdef.Gates{}
	assert.Equal(t, []issue{{Code: workflowdef.IssueFieldNotInSchema}}, located(t, workflowdef.Validate(v1)))

	// A gate is located in the error and its unknown fields do not parse.
	d := v4Def()
	d.Gates = &workflowdef.Gates{PublishTask: &workflowdef.Gate{}}
	assert.ErrorContains(t, workflowdef.Validate(d), "invalid_gate(gate:publish_task)")
	_, err := workflowdef.Parse([]byte(`{"schema_version": 4, "gates": {"deploy": {"check_types": []}}}`))
	assert.ErrorIs(t, err, workflowdef.ErrInvalidDefinition)
	_, err = workflowdef.Parse([]byte(`{"schema_version": 4, "gates": {"integration": {"check_types": [], "always": true}}}`))
	assert.ErrorIs(t, err, workflowdef.ErrInvalidDefinition)
}

// passOn launches and records a passing run of check in unit on commit,
// whose tree the runner reports.
func passOn(t *testing.T, l workflowdef.Ledger, def workflowdef.Definition, check, unit, commit, tree string, hashes map[string]string) workflowdef.Ledger {
	t.Helper()
	c := checkView(t, def, check)
	l = workflowdef.Start(l, c, unit, workflowdef.Run{WorkItemID: "w-" + commit, Attempt: 1, Commit: commit}, hashes[check], at)
	l, verdict := workflowdef.Record(l, workflowdef.Result{CheckID: check, Scope: c.Scope, Unit: unit, WorkItemID: "w-" + commit, Attempt: 1,
		Commit: commit, Tree: tree, Passed: true, At: at}, commit)
	require.Equal(t, workflowdef.VerdictAccepted, verdict)
	return l
}

var gatePrompts = map[string]string{"adversary@1": "sha-adv", "implementer@1": "sha-impl"}

// The squashed candidate of a unit has the tree of the tip the unit tested:
// its unit tests are not run again, their evidence is reused on the
// candidate with a tree_identical event, and applying the gate again
// changes nothing.
func TestGateReusesAnIdenticalTree(t *testing.T) {
	def := v4Def()
	hashes := workflowdef.Hashes(def, gatePrompts)
	l := passOn(t, workflowdef.Ledger{}, def, "unit-tests", "u1", "tip", "tree-1", hashes)
	got, ok := l.FindByTree("unit-tests", "tree-1", hashes["unit-tests"])
	require.True(t, ok)
	assert.Equal(t, "tip", got.Commit)
	assert.Equal(t, "tree-1", got.TreeSHA, "the evidence keeps the tree tested")

	demand := workflowdef.GateRequirements(def, workflowdef.GatePublishTask, "low", []string{"low"}, false)
	squash := workflowdef.Candidate{Unit: "u1", Commit: "squash", Tree: "tree-1"}
	l, run := workflowdef.ApplyGate(l, demand, squash, hashes, at)
	assert.Empty(t, run, "nothing runs again")
	e, ok := workflowdef.FindEvidence(l.Checks, "unit-tests", workflowdef.ScopePublish, "u1")
	require.True(t, ok)
	assert.Equal(t, contracts.CheckPassed, e.Status)
	assert.Equal(t, "squash", e.Commit)
	assert.Equal(t, "tree-1", e.TreeSHA)
	assert.Equal(t, hashes["unit-tests"], e.ConfigHash)
	assert.Equal(t, "w-tip", e.WorkItemID, "it points at the run that produced it")
	assert.True(t, workflowdef.Current(e, "squash", hashes["unit-tests"]))
	last := l.Events[len(l.Events)-1]
	assert.Equal(t, contracts.ExecutionEvent{At: at, Kind: contracts.EventGate, Task: "u1", StepID: "unit_tests", CheckID: "unit-tests",
		Reason: contracts.ReasonTreeIdentical, OldCommit: "tip", NewCommit: "squash"}, last)
	assert.Equal(t, "squash", l.Attempts[len(l.Attempts)-1].Commit)
	assert.Empty(t, workflowdef.GatePending(l, demand, squash, hashes))
	assert.False(t, workflowdef.GateSkipped(l, demand, squash))

	again, run := workflowdef.ApplyGate(l, demand, squash, hashes, at)
	assert.Empty(t, run)
	assert.Equal(t, l, again, "applying the gate twice changes nothing")

	// The unit evidence itself is untouched.
	unit, ok := workflowdef.FindEvidence(l.Checks, "unit-tests", workflowdef.ScopeUnit, "u1")
	require.True(t, ok)
	assert.Equal(t, "tip", unit.Commit)
}

// A different tree, a gate that does not reuse, or another configuration
// run the check again.
func TestGateRunsWhenTheTreeOrTheConfigurationDiffer(t *testing.T) {
	def := v4Def()
	hashes := workflowdef.Hashes(def, gatePrompts)
	base := passOn(t, workflowdef.Ledger{}, def, "unit-tests", "u1", "tip", "tree-1", hashes)
	demand := workflowdef.GateRequirements(def, workflowdef.GatePublishTask, "low", []string{"low"}, false)

	check := func(t *testing.T, d workflowdef.GateDemand, c workflowdef.Candidate, hashes map[string]string) {
		t.Helper()
		l, run := workflowdef.ApplyGate(base, d, c, hashes, at)
		assert.Equal(t, []string{"unit-tests"}, ids(run))
		e, ok := workflowdef.FindEvidence(l.Checks, "unit-tests", workflowdef.ScopePublish, "u1")
		require.True(t, ok)
		assert.Equal(t, contracts.CheckPending, e.Status)
		assert.Len(t, l.Events, len(base.Events), "nothing was reused or skipped")
		assert.Equal(t, []string{"unit-tests"}, ids(workflowdef.GatePending(l, d, c, hashes)))
	}
	t.Run("another tree", func(t *testing.T) {
		check(t, demand, workflowdef.Candidate{Unit: "u1", Commit: "squash", Tree: "tree-2"}, hashes)
	})
	t.Run("unknown tree", func(t *testing.T) {
		check(t, demand, workflowdef.Candidate{Unit: "u1", Commit: "squash"}, hashes)
	})
	t.Run("the gate does not reuse", func(t *testing.T) {
		d := demand
		d.SkipIfTreeTested = false
		check(t, d, workflowdef.Candidate{Unit: "u1", Commit: "squash", Tree: "tree-1"}, hashes)
	})
	t.Run("the configuration changed", func(t *testing.T) {
		changed := v4Def()
		changed.Tools["unit"] = workflowdef.ToolDef{Command: "go test -race -json ./...", Evaluator: "go-test-json"}
		newHashes := workflowdef.Hashes(changed, gatePrompts)
		require.NotEqual(t, hashes["unit-tests"], newHashes["unit-tests"])
		_, ok := base.FindByTree("unit-tests", "tree-1", newHashes["unit-tests"])
		assert.False(t, ok)
		check(t, demand, workflowdef.Candidate{Unit: "u1", Commit: "squash", Tree: "tree-1"}, newHashes)
	})
	t.Run("a failed run is not reused", func(t *testing.T) {
		c := checkView(t, def, "unit-tests")
		l := workflowdef.Start(workflowdef.Ledger{}, c, "u1", workflowdef.Run{WorkItemID: "w1", Attempt: 1, Commit: "tip"}, hashes["unit-tests"], at)
		l, _ = workflowdef.Record(l, workflowdef.Result{CheckID: c.ID, Scope: c.Scope, Unit: "u1", WorkItemID: "w1", Attempt: 1,
			Commit: "tip", Tree: "tree-1", Passed: false, At: at}, "tip")
		_, ok := l.FindByTree("unit-tests", "tree-1", hashes["unit-tests"])
		assert.False(t, ok)
	})
}

// A run in flight on the candidate is not launched again.
func TestGateKeepsARunInFlight(t *testing.T) {
	def := v4Def()
	hashes := workflowdef.Hashes(def, gatePrompts)
	demand := workflowdef.GateRequirements(def, workflowdef.GatePublishTask, "low", []string{"low"}, false)
	squash := workflowdef.Candidate{Unit: "u1", Commit: "squash", Tree: "tree-2"}
	l, run := workflowdef.ApplyGate(workflowdef.Ledger{}, demand, squash, hashes, at)
	require.Len(t, run, 1)
	l = workflowdef.Start(l, run[0], "u1", workflowdef.Run{WorkItemID: "w9", Attempt: 1, Commit: "squash"}, hashes["unit-tests"], at)
	again, run := workflowdef.ApplyGate(l, demand, squash, hashes, at)
	assert.Empty(t, run)
	assert.Equal(t, l, again)
	l, verdict := workflowdef.Record(l, workflowdef.Result{CheckID: "unit-tests", Scope: workflowdef.ScopePublish, Unit: "u1", WorkItemID: "w9", Attempt: 1,
		Commit: "squash", Tree: "tree-2", Passed: true, At: at}, "squash")
	require.Equal(t, workflowdef.VerdictAccepted, verdict)
	assert.Empty(t, workflowdef.GatePending(l, demand, squash, hashes))
}

// Under urgency the checks of publish_unit are recorded as skipped, never
// as passed: the gate lets the candidate through, its evidence is not
// current and it is never reused by tree.
func TestGateUrgentSkip(t *testing.T) {
	def := v4Def()
	hashes := workflowdef.Hashes(def, gatePrompts)
	demand := workflowdef.GateRequirements(def, workflowdef.GatePublishTask, "low", []string{"low"}, true)
	require.True(t, demand.UrgentSkip)
	squash := workflowdef.Candidate{Unit: "u1", Commit: "squash", Tree: "tree-1"}

	l, run := workflowdef.ApplyGate(workflowdef.Ledger{}, demand, squash, hashes, at)
	assert.Empty(t, run, "nothing runs")
	e, ok := workflowdef.FindEvidence(l.Checks, "unit-tests", workflowdef.ScopePublish, "u1")
	require.True(t, ok)
	assert.Equal(t, contracts.CheckSkipped, e.Status)
	assert.Equal(t, "squash", e.Commit)
	assert.Contains(t, e.Diagnostics, "urgency")
	assert.False(t, workflowdef.Current(e, "squash", hashes["unit-tests"]), "a skip is never green")
	require.Len(t, l.Events, 1)
	assert.Equal(t, contracts.ReasonUrgentSkip, l.Events[0].Reason)
	assert.Equal(t, contracts.EventGate, l.Events[0].Kind)
	require.Len(t, l.Attempts, 1)
	assert.Equal(t, contracts.CheckSkipped, l.Attempts[0].Status)
	assert.Empty(t, workflowdef.GatePending(l, demand, squash, hashes))
	assert.True(t, workflowdef.GateSkipped(l, demand, squash))
	_, reusable := l.FindByTree("unit-tests", "tree-1", hashes["unit-tests"])
	assert.False(t, reusable)

	again, _ := workflowdef.ApplyGate(l, demand, squash, hashes, at)
	assert.Equal(t, l, again)

	// Switched off again, the skipped check runs.
	calm := workflowdef.GateRequirements(def, workflowdef.GatePublishTask, "low", []string{"low"}, false)
	assert.Equal(t, []string{"unit-tests"}, ids(workflowdef.GatePending(l, calm, squash, hashes)))
	_, run = workflowdef.ApplyGate(l, calm, squash, hashes, at)
	assert.Equal(t, []string{"unit-tests"}, ids(run))

	// Evidence already current on the candidate is not downgraded.
	passed := passOn(t, workflowdef.Ledger{}, def, "unit-tests", "u1", "tip", "tree-1", hashes)
	passed, _ = workflowdef.ApplyGate(passed, calm, squash, hashes, at)
	urgent, _ := workflowdef.ApplyGate(passed, demand, squash, hashes, at)
	assert.Equal(t, passed, urgent)
	assert.False(t, workflowdef.GateSkipped(urgent, demand, squash))
}

// A review is never reused by tree: whether it still holds depends on the
// patch it reviewed.
func TestReviewIsNotReusedByTree(t *testing.T) {
	def := v4Def()
	hashes := workflowdef.Hashes(def, gatePrompts)
	l := passOn(t, workflowdef.Ledger{}, def, "review", "u1", "tip", "tree-1", hashes)
	_, ok := l.FindByTree("review", "tree-1", hashes["review"])
	assert.False(t, ok)
}

// On the candidate of an integration a review is kept when the candidate
// holds exactly the change that was reviewed (the tree of the idea, no
// conflict resolved) and the review held wherever it ran: the review of
// every unit passed. Otherwise it is left to run on the candidate.
func TestIntegrationKeepsTheReviewsOfTheSameChange(t *testing.T) {
	def := v4Def()
	hashes := workflowdef.Hashes(def, gatePrompts)
	demand := workflowdef.GateRequirements(def, workflowdef.GateIntegration, "low", []string{"low", "low"}, false)
	require.Equal(t, []string{"unit-tests", "review"}, ids(demand.Checks))
	l := passOn(t, workflowdef.Ledger{}, def, "review", "u1", "tip-1", "tree-1", hashes)
	l = passOn(t, l, def, "review", "u2", "tip-2", "tree-2", hashes)
	merge := workflowdef.Candidate{Commit: "merge", Tree: "idea-tree"}
	l, run := workflowdef.ApplyGate(l, demand, merge, hashes, at)
	assert.Equal(t, []string{"unit-tests", "review"}, ids(run))

	kept := workflowdef.KeepGateReviews(l, demand, merge, "idea-tip", true, hashes, at)
	e, ok := workflowdef.FindEvidence(kept.Checks, "review", workflowdef.ScopeIntegration, "")
	require.True(t, ok)
	assert.Equal(t, contracts.CheckPassed, e.Status)
	assert.Equal(t, "merge", e.Commit)
	assert.True(t, workflowdef.Current(e, "merge", hashes["review"]))
	assert.Contains(t, e.Diagnostics, "idea-tip")
	assert.Equal(t, contracts.ExecutionEvent{At: at, Kind: contracts.EventGate, StepID: "review", CheckID: "review",
		Reason: contracts.ReasonTreeIdentical, OldCommit: "idea-tip", NewCommit: "merge"}, kept.Events[len(kept.Events)-1])
	assert.Equal(t, []string{"unit-tests"}, ids(workflowdef.GatePending(kept, demand, merge, hashes)), "only the tests are left to run")
	assert.Equal(t, kept, workflowdef.KeepGateReviews(kept, demand, merge, "idea-tip", true, hashes, at), "applying it twice changes nothing")

	t.Run("another change", func(t *testing.T) {
		assert.Equal(t, l, workflowdef.KeepGateReviews(l, demand, merge, "idea-tip", false, hashes, at))
	})
	t.Run("a review that failed somewhere", func(t *testing.T) {
		c := checkView(t, def, "review")
		failed := workflowdef.Start(l, c, "u3", workflowdef.Run{WorkItemID: "w3", Attempt: 1, Commit: "tip-3"}, hashes["review"], at)
		failed, _ = workflowdef.Record(failed, workflowdef.Result{CheckID: "review", Scope: c.Scope, Unit: "u3", WorkItemID: "w3", Attempt: 1,
			Commit: "tip-3", Passed: false, At: at}, "tip-3")
		assert.Equal(t, failed, workflowdef.KeepGateReviews(failed, demand, merge, "idea-tip", true, hashes, at))
	})
	t.Run("another configuration", func(t *testing.T) {
		changed := map[string]string{"unit-tests": hashes["unit-tests"], "review": "other"}
		assert.Equal(t, l, workflowdef.KeepGateReviews(l, demand, merge, "idea-tip", true, changed, at))
	})
	t.Run("never reviewed", func(t *testing.T) {
		none, _ := workflowdef.ApplyGate(workflowdef.Ledger{}, demand, merge, hashes, at)
		assert.Equal(t, none, workflowdef.KeepGateReviews(none, demand, merge, "idea-tip", true, hashes, at))
	})
}

// Failed tests are the failed checks of unit, system or mutation tests on
// the commit and scope asked; a failed review, a pass or another commit are not.
func TestFailedTests(t *testing.T) {
	checks := []contracts.CheckEvidence{
		{CheckID: "unit-tests", Type: workflowdef.CheckUnit, Scope: workflowdef.ScopeIntegration, Status: contracts.CheckFailed, Commit: "m1"},
		{CheckID: "system", Type: workflowdef.CheckSystem, Scope: workflowdef.ScopeIntegration, Status: contracts.CheckPassed, Commit: "m1"},
		{CheckID: "review", Type: workflowdef.CheckReview, Scope: workflowdef.ScopeIntegration, Status: contracts.CheckFailed, Commit: "m1"},
		{CheckID: "mutation", Type: workflowdef.CheckMutation, Scope: workflowdef.ScopeIntegration, Status: contracts.CheckFailed, Commit: "m1"},
		{CheckID: "old", Type: workflowdef.CheckUnit, Scope: workflowdef.ScopeIntegration, Status: contracts.CheckFailed, Commit: "m0"},
		{CheckID: "unit-final", Type: workflowdef.CheckUnit, Scope: workflowdef.ScopeFinal, Status: contracts.CheckFailed, Commit: "m1"},
	}
	assert.Equal(t, []string{"unit-tests", "mutation"}, workflowdef.FailedTests(checks, workflowdef.ScopeIntegration, "m1"))
	assert.Empty(t, workflowdef.FailedTests(checks, workflowdef.ScopeIntegration, "m9"))
}

// The risk of a unit adds the checks the policy names to the demand of the
// gates, and resolves unit_risk conditions; it changes nothing else.
func TestUnitRiskSafeguards(t *testing.T) {
	def := v4System()
	def.Checks["mut"] = workflowdef.CheckDef{Type: "mutation", Scope: "unit", Required: yes(), RequiredWhen: "unit_risk:R3"}
	def.Tools["mut"] = workflowdef.ToolDef{Command: "make mut"}
	def.Task = append(def.Task[:1], append([]workflowdef.Step{{ID: "mut", Kind: workflowdef.KindTool, Tool: "mut", After: []string{"implement"}, Check: "mut"}}, def.Task[1:]...)...)
	def.Task[len(def.Task)-1].After = []string{"review", "mut"}
	def.Gates = &workflowdef.Gates{PublishTask: &workflowdef.Gate{CheckTypes: []string{"unit", "mutation"}}}
	require.NoError(t, workflowdef.Validate(def))

	r0 := workflowdef.UnitSafety{Risk: "R0"}
	r3 := workflowdef.UnitSafety{Risk: "R3"}
	assert.Equal(t, []string{"review", "unit-tests"}, ids(workflowdef.Requirements(def, workflowdef.ScopeUnit, "low", "low", r0)))
	assert.Equal(t, []string{"mut", "review", "unit-tests"}, ids(workflowdef.Requirements(def, workflowdef.ScopeUnit, "low", "low", r3)))
	assert.Contains(t, ids(workflowdef.Requirements(def, workflowdef.ScopeUnit, "low", "low")), "mut", "an unknown unit risk is not a low one")

	safe := workflowdef.UnitSafety{Risk: "R0", Safeguards: []string{"mutation"}}
	assert.Equal(t, []string{"mut", "review", "unit-tests"}, ids(workflowdef.Requirements(def, workflowdef.ScopeUnit, "low", "low", safe)), "a safeguard names a check by type")
	assert.Equal(t, []string{"review", "unit-tests"}, ids(workflowdef.Requirements(def, workflowdef.ScopeUnit, "low", "low", workflowdef.UnitSafety{Risk: "R0", Safeguards: []string{"nope"}})))

	d := workflowdef.GateRequirements(def, workflowdef.GatePublishTask, "low", []string{"low"}, false, safe)
	assert.Contains(t, ids(d.Checks), "mut")
	d = workflowdef.GateRequirements(def, workflowdef.GatePublishTask, "low", []string{"low", "low"}, false, r0, r3)
	assert.Contains(t, ids(d.Checks), "mut")
	d = workflowdef.GateRequirements(def, workflowdef.GatePublishTask, "low", []string{"low", "low"}, false, r0, r0)
	assert.NotContains(t, ids(d.Checks), "mut")
}

// The check names of the selection policy are satisfied by check types.
func TestPolicySafeguardNames(t *testing.T) {
	def := v4System()
	got := workflowdef.Requirements(def, workflowdef.ScopeUnit, "low", "low", workflowdef.UnitSafety{Risk: "R2", Safeguards: []string{"independent_review", "negative_tests"}})
	assert.Contains(t, ids(got), "review")
	assert.Equal(t, []string{"negative_tests"}, workflowdef.UnmatchedSafeguards(def, []string{"independent_review", "negative_tests"}), "v4Def has no mutation check")
	assert.Equal(t, []string{"failure_recovery", "nope"}, workflowdef.UnmatchedSafeguards(def, []string{"failure_recovery", "unit", "nope"}))

	def.Checks["mut"] = workflowdef.CheckDef{Type: "mutation", Scope: "unit", Required: yes(), RequiredWhen: "unit_risk:R3"}
	assert.Empty(t, workflowdef.UnmatchedSafeguards(def, []string{"negative_tests"}))
}

func TestSeedAndIntegrationWithSafeguards(t *testing.T) {
	def := v4System()
	def.Checks["mut"] = workflowdef.CheckDef{Type: "mutation", Scope: "unit", Required: yes(), RequiredWhen: "unit_risk:R3"}
	def.Tools["mut"] = workflowdef.ToolDef{Command: "make mut"}
	def.Task = append(def.Task[:1], append([]workflowdef.Step{{ID: "mut", Kind: workflowdef.KindTool, Tool: "mut", After: []string{"implement"}, Check: "mut"}}, def.Task[1:]...)...)
	def.Task[len(def.Task)-1].After = []string{"review", "mut"}
	require.NoError(t, workflowdef.Validate(def))

	r3 := workflowdef.UnitSafety{Risk: "R3"}
	r0 := workflowdef.UnitSafety{Risk: "R0"}
	req := func(l workflowdef.Ledger) bool {
		for _, e := range l.Checks {
			if e.CheckID == "mut" {
				return e.Required
			}
		}
		return false
	}
	assert.True(t, req(workflowdef.Seed(workflowdef.Ledger{}, def, workflowdef.ScopeUnit, "u1", "low", "low", time.Now(), r3)))
	assert.False(t, req(workflowdef.Seed(workflowdef.Ledger{}, def, workflowdef.ScopeUnit, "u1", "low", "low", time.Now(), r0)))

	assert.Contains(t, ids(workflowdef.IntegrationRequirements(def, "low", []string{"low", "low"}, r0, r3)), "mut")
	assert.NotContains(t, ids(workflowdef.IntegrationRequirements(def, "low", []string{"low", "low"}, r0, r0)), "mut")
}
