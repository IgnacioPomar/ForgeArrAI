package workflow_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/workflow"
	"dor/pkg/contracts"
)

var at = time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)

// twoSuites is v3Def with a second required unit suite.
func twoSuites() workflow.Definition {
	d := v3Def()
	d.Checks["lint"] = workflow.CheckDef{Type: "architecture", Scope: "unit", Required: yes()}
	d.Tools["lint"] = workflow.ToolDef{Command: "make lint"}
	d.Unit = append(d.Unit, workflow.Step{ID: "lint", Kind: workflow.KindTool, Tool: "lint", After: []string{"implement"}, Check: "lint"})
	return d
}

func ids(views []workflow.CheckView) []string {
	out := []string{}
	for _, v := range views {
		out = append(out, v.ID)
	}
	return out
}

func checkView(t *testing.T, def workflow.Definition, id string) workflow.CheckView {
	t.Helper()
	for _, v := range def.CheckViews() {
		if v.ID == id {
			return v
		}
	}
	require.FailNow(t, "no check "+id)
	return workflow.CheckView{}
}

// pass launches and records a passing run of check on commit, the head.
func pass(t *testing.T, l workflow.Ledger, def workflow.Definition, check, unit, commit, workItem string, hashes map[string]string) workflow.Ledger {
	t.Helper()
	l = workflow.Start(l, checkView(t, def, check), unit, workflow.Run{WorkItemID: workItem, Attempt: 1, Commit: commit}, hashes[check], at)
	c := checkView(t, def, check)
	l, verdict := workflow.Record(l, workflow.Result{CheckID: check, Scope: c.Scope, Unit: unit, WorkItemID: workItem, Attempt: 1,
		Commit: commit, Passed: true, At: at}, commit)
	require.Equal(t, workflow.VerdictAccepted, verdict)
	return l
}

func TestTwoRequiredSuitesBothNeeded(t *testing.T) {
	def := twoSuites()
	hashes := workflow.Hashes(def, map[string]string{"adversary@1": "sha-adv"})
	reqs := workflow.Requirements(def, workflow.ScopeUnit, "low", "low")
	assert.Equal(t, []string{"lint", "review", "unit-tests"}, ids(reqs))

	l := pass(t, workflow.Ledger{}, def, "unit-tests", "u1", "A", "w1", hashes)
	assert.Equal(t, []string{"lint", "review"}, ids(workflow.Pending(reqs, l.Checks, "u1", "A", hashes)))
	green, _ := workflow.TestFacts(reqs, l.Checks, "u1", "A", hashes)
	assert.False(t, green, "one suite out of two is not green")

	l = pass(t, l, def, "lint", "u1", "A", "w2", hashes)
	green, failed := workflow.TestFacts(reqs, l.Checks, "u1", "A", hashes)
	assert.True(t, green, "the review is not a test")
	assert.False(t, failed)
	assert.Equal(t, []string{"review"}, ids(workflow.Pending(reqs, l.Checks, "u1", "A", hashes)))

	l = pass(t, l, def, "review", "u1", "A", "w3", hashes)
	assert.Empty(t, workflow.Pending(reqs, l.Checks, "u1", "A", hashes))
	assert.Equal(t, []string{"lint", "review", "unit-tests"}, ids(workflow.Pending(reqs, l.Checks, "u2", "A", hashes)),
		"evidence of a unit does not count for another")
}

func TestRequiredWhenUnknownIsRequired(t *testing.T) {
	def := v3Def()
	def.Checks["mutation"] = workflow.CheckDef{Type: "mutation", Scope: "unit", Required: yes(), RequiredWhen: "risk:high"}
	def.Checks["arch"] = workflow.CheckDef{Type: "architecture", Scope: "unit", Required: yes(), RequiredWhen: "complexity:high"}
	def.Checks["optional"] = workflow.CheckDef{Type: "unit", Scope: "unit", Required: no()}

	cases := []struct {
		risk, complexity string
		want             []string
	}{
		{"", "", []string{"arch", "mutation", "review", "unit-tests"}},
		{"low", "low", []string{"review", "unit-tests"}},
		{"high", "low", []string{"mutation", "review", "unit-tests"}},
		{"low", "", []string{"arch", "review", "unit-tests"}},
		{"low", "high", []string{"arch", "review", "unit-tests"}},
	}
	for _, c := range cases {
		got := workflow.Requirements(def, workflow.ScopeUnit, c.risk, c.complexity)
		assert.Equal(t, c.want, ids(got), "risk=%q complexity=%q", c.risk, c.complexity)
	}
	assert.Empty(t, workflow.Requirements(def, workflow.ScopeFinal, "", ""))

	l := workflow.Seed(workflow.Ledger{}, def, workflow.ScopeUnit, "u1", "low", "low", at)
	status := map[string]string{}
	for _, e := range l.Checks {
		status[e.CheckID] = e.Status
		assert.Equal(t, "u1", e.Unit)
	}
	assert.Equal(t, map[string]string{
		"arch": contracts.CheckNotRequired, "mutation": contracts.CheckNotRequired, "optional": contracts.CheckNotRequired,
		"review": contracts.CheckPending, "unit-tests": contracts.CheckPending,
	}, status)

	l = workflow.Seed(l, def, workflow.ScopeUnit, "u1", "high", "low", at)
	e, ok := workflow.FindEvidence(l.Checks, "mutation", workflow.ScopeUnit, "u1")
	require.True(t, ok)
	assert.True(t, e.Required)
	assert.Equal(t, contracts.CheckPending, e.Status, "a check that becomes required is pending")
}

func TestOlderAttemptIsRejected(t *testing.T) {
	def := v3Def()
	hashes := workflow.Hashes(def, nil)
	reqs := workflow.Requirements(def, workflow.ScopeUnit, "low", "")
	c := checkView(t, def, "unit-tests")

	l := workflow.Start(workflow.Ledger{}, c, "u1", workflow.Run{WorkItemID: "w1", Attempt: 1, Commit: "A"}, hashes[c.ID], at)
	l = workflow.Start(l, c, "u1", workflow.Run{WorkItemID: "w1", Attempt: 2, Commit: "A"}, hashes[c.ID], at)

	late := workflow.Result{CheckID: c.ID, Scope: c.Scope, Unit: "u1", StepID: "unit_tests", WorkItemID: "w1", Attempt: 1,
		Commit: "A", Passed: true, Diagnostics: "ok", At: at}
	got, verdict := workflow.Record(l, late, "A")
	assert.Equal(t, workflow.VerdictRejected, verdict)
	e, _ := workflow.FindEvidence(got.Checks, c.ID, c.Scope, "u1")
	assert.Equal(t, contracts.CheckRunning, e.Status, "the latest run is still awaited")
	assert.Equal(t, 2, e.Attempt)
	assert.Contains(t, ids(workflow.Pending(reqs, got.Checks, "u1", "A", hashes)), c.ID)
	require.Len(t, got.Attempts, 1)
	assert.True(t, got.Attempts[0].Superseded)
	assert.Equal(t, contracts.ReasonSupersededAttempt, got.Attempts[0].StaleReason)
	assert.Equal(t, "ok", got.Attempts[0].Diagnostics, "a rejected result keeps its diagnostics")
	assert.Equal(t, []contracts.TaskEvent{{At: at, Kind: contracts.EventResultRejected, Unit: "u1", StepID: "unit_tests",
		CheckID: c.ID, Reason: contracts.ReasonSupersededAttempt, OldCommit: "A", NewCommit: "A"}}, got.Events)

	got, verdict = workflow.Record(got, workflow.Result{CheckID: c.ID, Scope: c.Scope, Unit: "u1", WorkItemID: "w1", Attempt: 2,
		Commit: "A", Passed: false, Diagnostics: "FAIL", At: at}, "A")
	assert.Equal(t, workflow.VerdictAccepted, verdict)
	e, _ = workflow.FindEvidence(got.Checks, c.ID, c.Scope, "u1")
	assert.Equal(t, contracts.CheckFailed, e.Status)
	_, failed := workflow.TestFacts(reqs, got.Checks, "u1", "A", hashes)
	assert.True(t, failed)
}

func TestResultOnOldCommitDoesNotValidateHead(t *testing.T) {
	def := v3Def()
	hashes := workflow.Hashes(def, nil)
	reqs := workflow.Requirements(def, workflow.ScopeUnit, "low", "")
	c := checkView(t, def, "unit-tests")
	l := workflow.Start(workflow.Ledger{}, c, "u1", workflow.Run{WorkItemID: "w1", Attempt: 1, Commit: "A"}, hashes[c.ID], at)
	result := workflow.Result{CheckID: c.ID, Scope: c.Scope, Unit: "u1", WorkItemID: "w1", Attempt: 1, Commit: "A", Passed: true, At: at}

	t.Run("head moved without an invalidation", func(t *testing.T) {
		got, verdict := workflow.Record(l, result, "B")
		assert.Equal(t, workflow.VerdictRejected, verdict)
		assert.Equal(t, contracts.ReasonCommitMismatch, got.Attempts[0].StaleReason)
		assert.Contains(t, ids(workflow.Pending(reqs, got.Checks, "u1", "B", hashes)), c.ID)
		assert.Contains(t, ids(workflow.Pending(reqs, got.Checks, "u1", "A", hashes)), c.ID, "nor does it validate A")
	})
	t.Run("head moved and the scope was invalidated", func(t *testing.T) {
		moved := workflow.Invalidate(l, workflow.ScopeUnit, "u1", "A", "B", "tool", at)
		got, verdict := workflow.Record(moved, result, "B")
		assert.Equal(t, workflow.VerdictRejected, verdict)
		e, _ := workflow.FindEvidence(got.Checks, c.ID, c.Scope, "u1")
		assert.Equal(t, contracts.CheckStale, e.Status)
		green, _ := workflow.TestFacts(reqs, got.Checks, "u1", "B", hashes)
		assert.False(t, green)
	})
	t.Run("a stale run on the same head is not accepted", func(t *testing.T) {
		rehashed := workflow.Rehash(l, map[string]string{c.ID: "other"}, at)
		got, verdict := workflow.Record(rehashed, result, "A")
		assert.Equal(t, workflow.VerdictRejected, verdict)
		assert.Equal(t, contracts.ReasonNotRunning, got.Attempts[0].StaleReason)
	})
}

func TestChangedConfigMakesEvidenceStale(t *testing.T) {
	def := v3Def()
	hashes := workflow.Hashes(def, map[string]string{"adversary@1": "sha-1"})
	l := pass(t, workflow.Ledger{}, def, "review", "u1", "A", "w1", hashes)
	l = pass(t, l, def, "unit-tests", "u1", "A", "w2", hashes)
	reqs := workflow.Requirements(def, workflow.ScopeUnit, "low", "")
	require.Empty(t, workflow.Pending(reqs, l.Checks, "u1", "A", hashes))

	changed := workflow.Hashes(def, map[string]string{"adversary@1": "sha-2"})
	assert.NotEqual(t, hashes["review"], changed["review"])
	assert.Equal(t, hashes["unit-tests"], changed["unit-tests"])
	assert.Equal(t, []string{"review"}, ids(workflow.Pending(reqs, l.Checks, "u1", "A", changed)))

	got := workflow.Rehash(l, changed, at)
	e, _ := workflow.FindEvidence(got.Checks, "review", workflow.ScopeUnit, "u1")
	assert.Equal(t, contracts.CheckStale, e.Status)
	e, _ = workflow.FindEvidence(got.Checks, "unit-tests", workflow.ScopeUnit, "u1")
	assert.Equal(t, contracts.CheckPassed, e.Status)
	assert.Equal(t, []contracts.TaskEvent{{At: at, Kind: contracts.EventInvalidation, Unit: "u1", CheckID: "review",
		Reason: contracts.ReasonConfigChanged, OldCommit: "A", NewCommit: "A"}}, got.Events)

	tool := v3Def()
	tool.Tools["unit"] = workflow.ToolDef{Command: "go test -json -race ./...", Evaluator: "go-test-json"}
	assert.NotEqual(t, hashes["unit-tests"], workflow.Hashes(tool, map[string]string{"adversary@1": "sha-1"})["unit-tests"],
		"the command of the tool is part of the configuration")
}

func TestInvalidateIsConservativeAndScoped(t *testing.T) {
	def := v3System()
	hashes := workflow.Hashes(def, nil)
	l := pass(t, workflow.Ledger{}, def, "unit-tests", "u0", "Z", "w0", hashes)
	l = pass(t, l, def, "unit-tests", "u1", "A", "w1", hashes)
	l = pass(t, l, def, "review", "u1", "A", "w2", hashes)
	l = pass(t, l, def, "system", "", "A", "w3", hashes)
	before := workflow.Ledger{Checks: append([]contracts.CheckEvidence(nil), l.Checks...),
		Attempts: append([]contracts.CheckAttempt(nil), l.Attempts...)}

	got := workflow.Invalidate(l, workflow.ScopeUnit, "u1", "A", "B", "tool", at)
	assert.Equal(t, before.Checks, l.Checks, "the input ledger is not modified")
	assert.Equal(t, before.Attempts, l.Attempts)

	status := map[string]string{}
	for _, e := range got.Checks {
		status[e.Scope+"/"+e.Unit+"/"+e.CheckID] = e.Status
	}
	assert.Equal(t, map[string]string{
		"unit/u0/unit-tests": contracts.CheckPassed,
		"unit/u1/unit-tests": contracts.CheckStale,
		"unit/u1/review":     contracts.CheckStale,
		"final//system":      contracts.CheckPassed,
	}, status)
	assert.Equal(t, []contracts.TaskEvent{
		{At: at, Kind: contracts.EventInvalidation, Unit: "u1", CheckID: "unit-tests", Reason: "tool", OldCommit: "A", NewCommit: "B"},
		{At: at, Kind: contracts.EventInvalidation, Unit: "u1", CheckID: "review", Reason: "tool", OldCommit: "A", NewCommit: "B"},
	}, got.Events)
	for _, a := range got.Attempts {
		if a.Unit == "u1" {
			assert.True(t, a.Superseded, a.CheckID)
			assert.Equal(t, "tool", a.StaleReason)
			assert.Equal(t, contracts.CheckPassed, a.Status, "the attempt keeps its result")
		} else {
			assert.False(t, a.Superseded, a.CheckID)
		}
	}
	reqs := workflow.Requirements(def, workflow.ScopeUnit, "low", "")
	assert.Equal(t, []string{"review", "unit-tests"}, ids(workflow.Pending(reqs, got.Checks, "u1", "B", hashes)))

	final := workflow.Invalidate(got, workflow.ScopeFinal, "u1", "A", "C", "rebase", at)
	e, _ := workflow.FindEvidence(final.Checks, "system", workflow.ScopeFinal, "")
	assert.Equal(t, contracts.CheckStale, e.Status, "the final scope has no unit")

	same := workflow.Invalidate(l, workflow.ScopeUnit, "u1", "A", "A", "commit", at)
	assert.Equal(t, l, same, "nothing is stale on the commit it was produced on")
}

func TestSameResultTwiceIsIgnored(t *testing.T) {
	def := v3Def()
	hashes := workflow.Hashes(def, nil)
	c := checkView(t, def, "unit-tests")
	l := workflow.Start(workflow.Ledger{}, c, "u1", workflow.Run{WorkItemID: "w1", Attempt: 1, Commit: "A"}, hashes[c.ID], at)
	result := workflow.Result{CheckID: c.ID, Scope: c.Scope, Unit: "u1", WorkItemID: "w1", Attempt: 1, Commit: "A", Passed: true, At: at}

	first, verdict := workflow.Record(l, result, "A")
	require.Equal(t, workflow.VerdictAccepted, verdict)
	again := result
	again.Passed = false
	second, verdict := workflow.Record(first, again, "A")
	assert.Equal(t, workflow.VerdictDuplicate, verdict)
	assert.Equal(t, first, second)

	// A rejected result is not recorded twice either.
	moved := workflow.Invalidate(first, workflow.ScopeUnit, "u1", "A", "B", "commit", at)
	moved = workflow.Start(moved, c, "u1", workflow.Run{WorkItemID: "w2", Attempt: 1, Commit: "B"}, hashes[c.ID], at)
	late := workflow.Result{CheckID: c.ID, Scope: c.Scope, Unit: "u1", WorkItemID: "w9", Attempt: 1, Commit: "A", At: at}
	rejected, verdict := workflow.Record(moved, late, "B")
	require.Equal(t, workflow.VerdictRejected, verdict)
	replay, verdict := workflow.Record(rejected, late, "B")
	assert.Equal(t, workflow.VerdictDuplicate, verdict)
	assert.Equal(t, rejected, replay)
}

func TestNewResultSupersedesTheEarlierOne(t *testing.T) {
	def := v3Def()
	hashes := workflow.Hashes(def, nil)
	l := pass(t, workflow.Ledger{}, def, "unit-tests", "u1", "A", "w1", hashes)
	l = workflow.Invalidate(l, workflow.ScopeUnit, "u1", "A", "B", "commit", at)
	l = pass(t, l, def, "unit-tests", "u1", "B", "w2", hashes)
	require.Len(t, l.Attempts, 2)
	assert.True(t, l.Attempts[0].Superseded)
	assert.Equal(t, "A", l.Attempts[0].Commit)
	assert.False(t, l.Attempts[1].Superseded)
	assert.Equal(t, "B", l.Attempts[1].Commit)
	assert.Equal(t, contracts.CheckPassed, l.Attempts[1].Status)
}

// The candidate of a rebased integration requires, in the order of the
// flow, every check required in the final scope or in the unit scope for
// some unit.
func TestIntegrationRequirements(t *testing.T) {
	def := v3Def()
	def.Policy = workflow.PolicyDevelopmentSystem
	def.Checks["system"] = workflow.CheckDef{Type: "system", Scope: "final", Required: yes()}
	def.Checks["mutation"] = workflow.CheckDef{Type: "mutation", Scope: "unit", Required: yes(), RequiredWhen: "complexity:high"}
	def.Tools["system"] = workflow.ToolDef{Command: "make system"}
	def.Tools["mutation"] = workflow.ToolDef{Command: "make mutation"}
	def.Unit = append(def.Unit, workflow.Step{ID: "mutation", Kind: workflow.KindTool, Tool: "mutation", After: []string{"review"},
		When: "complexity:high", Check: "mutation"})
	def.Final = []workflow.Step{{ID: "system", Kind: workflow.KindTool, Tool: "system", Check: "system"},
		{ID: "integrate", Kind: workflow.KindIntegrate, After: []string{"system"}}}
	require.NoError(t, workflow.Validate(def))

	reqs := workflow.IntegrationRequirements(def, "low", []string{"low", "medium"})
	assert.Equal(t, []string{"unit-tests", "review", "system"}, ids(reqs))
	for _, r := range reqs {
		assert.Equal(t, workflow.ScopeIntegration, r.Scope)
	}
	assert.Equal(t, []string{"unit-tests", "review", "mutation", "system"}, ids(workflow.IntegrationRequirements(def, "low", []string{"low", "high"})),
		"a unit of high complexity required it")
}

// On a candidate with the patch of the reviewed commit, the review current
// on that commit is kept and the tests run again; with another patch, both
// run again.
func TestKeepReviewsOnlyOnTheSamePatch(t *testing.T) {
	def := v3Def()
	hashes := workflow.Hashes(def, map[string]string{"adversary@1": "sha-adv"})
	l := pass(t, workflow.Ledger{}, def, "unit-tests", "u1", "A", "w1", hashes)
	l = pass(t, l, def, "review", "u1", "A", "w2", hashes)
	reqs := workflow.IntegrationRequirements(def, "", []string{""})

	kept := workflow.KeepReviews(l, reqs, "A", "C", true, hashes, at)
	assert.Equal(t, []string{"unit-tests"}, ids(workflow.Pending(reqs, kept.Checks, "", "C", hashes)))
	e, ok := workflow.FindEvidence(kept.Checks, "review", workflow.ScopeIntegration, "")
	require.True(t, ok)
	assert.Equal(t, contracts.CheckPassed, e.Status)
	assert.Equal(t, "C", e.Commit)
	require.NotEmpty(t, kept.Events)
	assert.Equal(t, contracts.ReasonPatchIDMatch, kept.Events[len(kept.Events)-1].Reason)
	assert.Len(t, l.Checks, 2, "the ledger it received is unchanged")

	other := workflow.KeepReviews(l, reqs, "A", "C", false, hashes, at)
	assert.Equal(t, []string{"unit-tests", "review"}, ids(workflow.Pending(reqs, other.Checks, "", "C", hashes)))

	notReviewed := workflow.KeepReviews(l, reqs, "B", "C", true, hashes, at)
	assert.Equal(t, []string{"unit-tests", "review"}, ids(workflow.Pending(reqs, notReviewed.Checks, "", "C", hashes)),
		"the review was not current on the commit the candidate was prepared from")

	changed := map[string]string{"unit-tests": hashes["unit-tests"], "review": "another-prompt"}
	assert.Equal(t, []string{"unit-tests", "review"}, ids(workflow.Pending(reqs, workflow.KeepReviews(l, reqs, "A", "C", true, changed, at).Checks, "", "C", changed)),
		"nor under another configuration")
}
