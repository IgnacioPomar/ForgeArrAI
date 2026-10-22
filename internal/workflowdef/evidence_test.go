package workflowdef_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

var at = time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)

// twoSuites is v3Def with a second required unit suite.
func twoSuites() workflowdef.Definition {
	d := v3Def()
	d.Checks["lint"] = workflowdef.CheckDef{Type: "architecture", Scope: "unit", Required: yes()}
	d.Tools["lint"] = workflowdef.ToolDef{Command: "make lint"}
	d.Unit = append(d.Unit, workflowdef.Step{ID: "lint", Kind: workflowdef.KindTool, Tool: "lint", After: []string{"implement"}, Check: "lint"})
	return d
}

func ids(views []workflowdef.CheckView) []string {
	out := []string{}
	for _, v := range views {
		out = append(out, v.ID)
	}
	return out
}

func checkView(t *testing.T, def workflowdef.Definition, id string) workflowdef.CheckView {
	t.Helper()
	for _, v := range def.CheckViews() {
		if v.ID == id {
			return v
		}
	}
	require.FailNow(t, "no check "+id)
	return workflowdef.CheckView{}
}

// pass launches and records a passing run of check on commit, the head.
func pass(t *testing.T, l workflowdef.Ledger, def workflowdef.Definition, check, unit, commit, workItem string, hashes map[string]string) workflowdef.Ledger {
	t.Helper()
	l = workflowdef.Start(l, checkView(t, def, check), unit, workflowdef.Run{WorkItemID: workItem, Attempt: 1, Commit: commit}, hashes[check], at)
	c := checkView(t, def, check)
	l, verdict := workflowdef.Record(l, workflowdef.Result{CheckID: check, Scope: c.Scope, Unit: unit, WorkItemID: workItem, Attempt: 1,
		Commit: commit, Passed: true, At: at}, commit)
	require.Equal(t, workflowdef.VerdictAccepted, verdict)
	return l
}

func TestTwoRequiredSuitesBothNeeded(t *testing.T) {
	def := twoSuites()
	hashes := workflowdef.Hashes(def, map[string]string{"adversary@1": "sha-adv"})
	reqs := workflowdef.Requirements(def, workflowdef.ScopeUnit, "low", "low")
	assert.Equal(t, []string{"lint", "review", "unit-tests"}, ids(reqs))

	l := pass(t, workflowdef.Ledger{}, def, "unit-tests", "u1", "A", "w1", hashes)
	assert.Equal(t, []string{"lint", "review"}, ids(workflowdef.Pending(reqs, l.Checks, "u1", "A", hashes)))
	green, _ := workflowdef.TestFacts(reqs, l.Checks, "u1", "A", hashes)
	assert.False(t, green, "one suite out of two is not green")

	l = pass(t, l, def, "lint", "u1", "A", "w2", hashes)
	green, failed := workflowdef.TestFacts(reqs, l.Checks, "u1", "A", hashes)
	assert.True(t, green, "the review is not a test")
	assert.False(t, failed)
	assert.Equal(t, []string{"review"}, ids(workflowdef.Pending(reqs, l.Checks, "u1", "A", hashes)))

	l = pass(t, l, def, "review", "u1", "A", "w3", hashes)
	assert.Empty(t, workflowdef.Pending(reqs, l.Checks, "u1", "A", hashes))
	assert.Equal(t, []string{"lint", "review", "unit-tests"}, ids(workflowdef.Pending(reqs, l.Checks, "u2", "A", hashes)),
		"evidence of a unit does not count for another")
}

func TestRequiredWhenUnknownIsRequired(t *testing.T) {
	def := v3Def()
	def.Checks["mutation"] = workflowdef.CheckDef{Type: "mutation", Scope: "unit", Required: yes(), RequiredWhen: "risk:high"}
	def.Checks["arch"] = workflowdef.CheckDef{Type: "architecture", Scope: "unit", Required: yes(), RequiredWhen: "complexity:high"}
	def.Checks["optional"] = workflowdef.CheckDef{Type: "unit", Scope: "unit", Required: no()}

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
		got := workflowdef.Requirements(def, workflowdef.ScopeUnit, c.risk, c.complexity)
		assert.Equal(t, c.want, ids(got), "risk=%q complexity=%q", c.risk, c.complexity)
	}
	assert.Empty(t, workflowdef.Requirements(def, workflowdef.ScopeFinal, "", ""))

	l := workflowdef.Seed(workflowdef.Ledger{}, def, workflowdef.ScopeUnit, "u1", "low", "low", at)
	status := map[string]string{}
	for _, e := range l.Checks {
		status[e.CheckID] = e.Status
		assert.Equal(t, "u1", e.Task)
	}
	assert.Equal(t, map[string]string{
		"arch": contracts.CheckNotRequired, "mutation": contracts.CheckNotRequired, "optional": contracts.CheckNotRequired,
		"review": contracts.CheckPending, "unit-tests": contracts.CheckPending,
	}, status)

	l = workflowdef.Seed(l, def, workflowdef.ScopeUnit, "u1", "high", "low", at)
	e, ok := workflowdef.FindEvidence(l.Checks, "mutation", workflowdef.ScopeUnit, "u1")
	require.True(t, ok)
	assert.True(t, e.Required)
	assert.Equal(t, contracts.CheckPending, e.Status, "a check that becomes required is pending")
}

func TestOlderAttemptIsRejected(t *testing.T) {
	def := v3Def()
	hashes := workflowdef.Hashes(def, nil)
	reqs := workflowdef.Requirements(def, workflowdef.ScopeUnit, "low", "")
	c := checkView(t, def, "unit-tests")

	l := workflowdef.Start(workflowdef.Ledger{}, c, "u1", workflowdef.Run{WorkItemID: "w1", Attempt: 1, Commit: "A"}, hashes[c.ID], at)
	l = workflowdef.Start(l, c, "u1", workflowdef.Run{WorkItemID: "w1", Attempt: 2, Commit: "A"}, hashes[c.ID], at)

	late := workflowdef.Result{CheckID: c.ID, Scope: c.Scope, Unit: "u1", StepID: "unit_tests", WorkItemID: "w1", Attempt: 1,
		Commit: "A", Passed: true, Diagnostics: "ok", At: at}
	got, verdict := workflowdef.Record(l, late, "A")
	assert.Equal(t, workflowdef.VerdictRejected, verdict)
	e, _ := workflowdef.FindEvidence(got.Checks, c.ID, c.Scope, "u1")
	assert.Equal(t, contracts.CheckRunning, e.Status, "the latest run is still awaited")
	assert.Equal(t, 2, e.Attempt)
	assert.Contains(t, ids(workflowdef.Pending(reqs, got.Checks, "u1", "A", hashes)), c.ID)
	require.Len(t, got.Attempts, 1)
	assert.True(t, got.Attempts[0].Superseded)
	assert.Equal(t, contracts.ReasonSupersededAttempt, got.Attempts[0].StaleReason)
	assert.Equal(t, "ok", got.Attempts[0].Diagnostics, "a rejected result keeps its diagnostics")
	assert.Equal(t, []contracts.ExecutionEvent{{At: at, Kind: contracts.EventResultRejected, Task: "u1", StepID: "unit_tests",
		CheckID: c.ID, Reason: contracts.ReasonSupersededAttempt, OldCommit: "A", NewCommit: "A"}}, got.Events)

	got, verdict = workflowdef.Record(got, workflowdef.Result{CheckID: c.ID, Scope: c.Scope, Unit: "u1", WorkItemID: "w1", Attempt: 2,
		Commit: "A", Passed: false, Diagnostics: "FAIL", At: at}, "A")
	assert.Equal(t, workflowdef.VerdictAccepted, verdict)
	e, _ = workflowdef.FindEvidence(got.Checks, c.ID, c.Scope, "u1")
	assert.Equal(t, contracts.CheckFailed, e.Status)
	_, failed := workflowdef.TestFacts(reqs, got.Checks, "u1", "A", hashes)
	assert.True(t, failed)
}

func TestResultOnOldCommitDoesNotValidateHead(t *testing.T) {
	def := v3Def()
	hashes := workflowdef.Hashes(def, nil)
	reqs := workflowdef.Requirements(def, workflowdef.ScopeUnit, "low", "")
	c := checkView(t, def, "unit-tests")
	l := workflowdef.Start(workflowdef.Ledger{}, c, "u1", workflowdef.Run{WorkItemID: "w1", Attempt: 1, Commit: "A"}, hashes[c.ID], at)
	result := workflowdef.Result{CheckID: c.ID, Scope: c.Scope, Unit: "u1", WorkItemID: "w1", Attempt: 1, Commit: "A", Passed: true, At: at}

	t.Run("head moved without an invalidation", func(t *testing.T) {
		got, verdict := workflowdef.Record(l, result, "B")
		assert.Equal(t, workflowdef.VerdictRejected, verdict)
		assert.Equal(t, contracts.ReasonCommitMismatch, got.Attempts[0].StaleReason)
		assert.Contains(t, ids(workflowdef.Pending(reqs, got.Checks, "u1", "B", hashes)), c.ID)
		assert.Contains(t, ids(workflowdef.Pending(reqs, got.Checks, "u1", "A", hashes)), c.ID, "nor does it validate A")
	})
	t.Run("head moved and the scope was invalidated", func(t *testing.T) {
		moved := workflowdef.Invalidate(l, workflowdef.ScopeUnit, "u1", "A", "B", "tool", at)
		got, verdict := workflowdef.Record(moved, result, "B")
		assert.Equal(t, workflowdef.VerdictRejected, verdict)
		e, _ := workflowdef.FindEvidence(got.Checks, c.ID, c.Scope, "u1")
		assert.Equal(t, contracts.CheckStale, e.Status)
		green, _ := workflowdef.TestFacts(reqs, got.Checks, "u1", "B", hashes)
		assert.False(t, green)
	})
	t.Run("a stale run on the same head is not accepted", func(t *testing.T) {
		rehashed := workflowdef.Rehash(l, map[string]string{c.ID: "other"}, at)
		got, verdict := workflowdef.Record(rehashed, result, "A")
		assert.Equal(t, workflowdef.VerdictRejected, verdict)
		assert.Equal(t, contracts.ReasonNotRunning, got.Attempts[0].StaleReason)
	})
}

func TestChangedConfigMakesEvidenceStale(t *testing.T) {
	def := v3Def()
	hashes := workflowdef.Hashes(def, map[string]string{"adversary@1": "sha-1"})
	l := pass(t, workflowdef.Ledger{}, def, "review", "u1", "A", "w1", hashes)
	l = pass(t, l, def, "unit-tests", "u1", "A", "w2", hashes)
	reqs := workflowdef.Requirements(def, workflowdef.ScopeUnit, "low", "")
	require.Empty(t, workflowdef.Pending(reqs, l.Checks, "u1", "A", hashes))

	changed := workflowdef.Hashes(def, map[string]string{"adversary@1": "sha-2"})
	assert.NotEqual(t, hashes["review"], changed["review"])
	assert.Equal(t, hashes["unit-tests"], changed["unit-tests"])
	assert.Equal(t, []string{"review"}, ids(workflowdef.Pending(reqs, l.Checks, "u1", "A", changed)))

	got := workflowdef.Rehash(l, changed, at)
	e, _ := workflowdef.FindEvidence(got.Checks, "review", workflowdef.ScopeUnit, "u1")
	assert.Equal(t, contracts.CheckStale, e.Status)
	e, _ = workflowdef.FindEvidence(got.Checks, "unit-tests", workflowdef.ScopeUnit, "u1")
	assert.Equal(t, contracts.CheckPassed, e.Status)
	assert.Equal(t, []contracts.ExecutionEvent{{At: at, Kind: contracts.EventInvalidation, Task: "u1", CheckID: "review",
		Reason: contracts.ReasonConfigChanged, OldCommit: "A", NewCommit: "A"}}, got.Events)

	tool := v3Def()
	tool.Tools["unit"] = workflowdef.ToolDef{Command: "go test -json -race ./...", Evaluator: "go-test-json"}
	assert.NotEqual(t, hashes["unit-tests"], workflowdef.Hashes(tool, map[string]string{"adversary@1": "sha-1"})["unit-tests"],
		"the command of the tool is part of the configuration")
}

func TestInvalidateIsConservativeAndScoped(t *testing.T) {
	def := v3System()
	hashes := workflowdef.Hashes(def, nil)
	l := pass(t, workflowdef.Ledger{}, def, "unit-tests", "u0", "Z", "w0", hashes)
	l = pass(t, l, def, "unit-tests", "u1", "A", "w1", hashes)
	l = pass(t, l, def, "review", "u1", "A", "w2", hashes)
	l = pass(t, l, def, "system", "", "A", "w3", hashes)
	before := workflowdef.Ledger{Checks: append([]contracts.CheckEvidence(nil), l.Checks...),
		Attempts: append([]contracts.CheckAttempt(nil), l.Attempts...)}

	got := workflowdef.Invalidate(l, workflowdef.ScopeUnit, "u1", "A", "B", "tool", at)
	assert.Equal(t, before.Checks, l.Checks, "the input ledger is not modified")
	assert.Equal(t, before.Attempts, l.Attempts)

	status := map[string]string{}
	for _, e := range got.Checks {
		status[e.Scope+"/"+e.Task+"/"+e.CheckID] = e.Status
	}
	assert.Equal(t, map[string]string{
		"unit/u0/unit-tests": contracts.CheckPassed,
		"unit/u1/unit-tests": contracts.CheckStale,
		"unit/u1/review":     contracts.CheckStale,
		"final//system":      contracts.CheckPassed,
	}, status)
	assert.Equal(t, []contracts.ExecutionEvent{
		{At: at, Kind: contracts.EventInvalidation, Task: "u1", CheckID: "unit-tests", Reason: "tool", OldCommit: "A", NewCommit: "B"},
		{At: at, Kind: contracts.EventInvalidation, Task: "u1", CheckID: "review", Reason: "tool", OldCommit: "A", NewCommit: "B"},
	}, got.Events)
	for _, a := range got.Attempts {
		if a.Task == "u1" {
			assert.True(t, a.Superseded, a.CheckID)
			assert.Equal(t, "tool", a.StaleReason)
			assert.Equal(t, contracts.CheckPassed, a.Status, "the attempt keeps its result")
		} else {
			assert.False(t, a.Superseded, a.CheckID)
		}
	}
	reqs := workflowdef.Requirements(def, workflowdef.ScopeUnit, "low", "")
	assert.Equal(t, []string{"review", "unit-tests"}, ids(workflowdef.Pending(reqs, got.Checks, "u1", "B", hashes)))

	final := workflowdef.Invalidate(got, workflowdef.ScopeFinal, "u1", "A", "C", "rebase", at)
	e, _ := workflowdef.FindEvidence(final.Checks, "system", workflowdef.ScopeFinal, "")
	assert.Equal(t, contracts.CheckStale, e.Status, "the final scope has no unit")

	same := workflowdef.Invalidate(l, workflowdef.ScopeUnit, "u1", "A", "A", "commit", at)
	assert.Equal(t, l, same, "nothing is stale on the commit it was produced on")
}

func TestSameResultTwiceIsIgnored(t *testing.T) {
	def := v3Def()
	hashes := workflowdef.Hashes(def, nil)
	c := checkView(t, def, "unit-tests")
	l := workflowdef.Start(workflowdef.Ledger{}, c, "u1", workflowdef.Run{WorkItemID: "w1", Attempt: 1, Commit: "A"}, hashes[c.ID], at)
	result := workflowdef.Result{CheckID: c.ID, Scope: c.Scope, Unit: "u1", WorkItemID: "w1", Attempt: 1, Commit: "A", Passed: true, At: at}

	first, verdict := workflowdef.Record(l, result, "A")
	require.Equal(t, workflowdef.VerdictAccepted, verdict)
	again := result
	again.Passed = false
	second, verdict := workflowdef.Record(first, again, "A")
	assert.Equal(t, workflowdef.VerdictDuplicate, verdict)
	assert.Equal(t, first, second)

	// A rejected result is not recorded twice either.
	moved := workflowdef.Invalidate(first, workflowdef.ScopeUnit, "u1", "A", "B", "commit", at)
	moved = workflowdef.Start(moved, c, "u1", workflowdef.Run{WorkItemID: "w2", Attempt: 1, Commit: "B"}, hashes[c.ID], at)
	late := workflowdef.Result{CheckID: c.ID, Scope: c.Scope, Unit: "u1", WorkItemID: "w9", Attempt: 1, Commit: "A", At: at}
	rejected, verdict := workflowdef.Record(moved, late, "B")
	require.Equal(t, workflowdef.VerdictRejected, verdict)
	replay, verdict := workflowdef.Record(rejected, late, "B")
	assert.Equal(t, workflowdef.VerdictDuplicate, verdict)
	assert.Equal(t, rejected, replay)
}

func TestNewResultSupersedesTheEarlierOne(t *testing.T) {
	def := v3Def()
	hashes := workflowdef.Hashes(def, nil)
	l := pass(t, workflowdef.Ledger{}, def, "unit-tests", "u1", "A", "w1", hashes)
	l = workflowdef.Invalidate(l, workflowdef.ScopeUnit, "u1", "A", "B", "commit", at)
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
	def.Policy = workflowdef.PolicyDevelopmentSystem
	def.Checks["system"] = workflowdef.CheckDef{Type: "system", Scope: "final", Required: yes()}
	def.Checks["mutation"] = workflowdef.CheckDef{Type: "mutation", Scope: "unit", Required: yes(), RequiredWhen: "complexity:high"}
	def.Tools["system"] = workflowdef.ToolDef{Command: "make system"}
	def.Tools["mutation"] = workflowdef.ToolDef{Command: "make mutation"}
	def.Unit = append(def.Unit, workflowdef.Step{ID: "mutation", Kind: workflowdef.KindTool, Tool: "mutation", After: []string{"review"},
		When: "complexity:high", Check: "mutation"})
	def.Final = []workflowdef.Step{{ID: "system", Kind: workflowdef.KindTool, Tool: "system", Check: "system"},
		{ID: "integrate", Kind: workflowdef.KindIntegrate, After: []string{"system"}}}
	require.NoError(t, workflowdef.Validate(def))

	reqs := workflowdef.IntegrationRequirements(def, "low", []string{"low", "medium"})
	assert.Equal(t, []string{"unit-tests", "review", "system"}, ids(reqs))
	for _, r := range reqs {
		assert.Equal(t, workflowdef.ScopeIntegration, r.Scope)
	}
	assert.Equal(t, []string{"unit-tests", "review", "mutation", "system"}, ids(workflowdef.IntegrationRequirements(def, "low", []string{"low", "high"})),
		"a unit of high complexity required it")
}

// On a candidate with the patch of the reviewed commit, the review current
// on that commit is kept and the tests run again; with another patch, both
// run again.
func TestKeepReviewsOnlyOnTheSamePatch(t *testing.T) {
	def := v3Def()
	hashes := workflowdef.Hashes(def, map[string]string{"adversary@1": "sha-adv"})
	l := pass(t, workflowdef.Ledger{}, def, "unit-tests", "u1", "A", "w1", hashes)
	l = pass(t, l, def, "review", "u1", "A", "w2", hashes)
	reqs := workflowdef.IntegrationRequirements(def, "", []string{""})

	kept := workflowdef.KeepReviews(l, reqs, "A", "C", true, hashes, at)
	assert.Equal(t, []string{"unit-tests"}, ids(workflowdef.Pending(reqs, kept.Checks, "", "C", hashes)))
	e, ok := workflowdef.FindEvidence(kept.Checks, "review", workflowdef.ScopeIntegration, "")
	require.True(t, ok)
	assert.Equal(t, contracts.CheckPassed, e.Status)
	assert.Equal(t, "C", e.Commit)
	require.NotEmpty(t, kept.Events)
	assert.Equal(t, contracts.ReasonPatchIDMatch, kept.Events[len(kept.Events)-1].Reason)
	assert.Len(t, l.Checks, 2, "the ledger it received is unchanged")

	other := workflowdef.KeepReviews(l, reqs, "A", "C", false, hashes, at)
	assert.Equal(t, []string{"unit-tests", "review"}, ids(workflowdef.Pending(reqs, other.Checks, "", "C", hashes)))

	notReviewed := workflowdef.KeepReviews(l, reqs, "B", "C", true, hashes, at)
	assert.Equal(t, []string{"unit-tests", "review"}, ids(workflowdef.Pending(reqs, notReviewed.Checks, "", "C", hashes)),
		"the review was not current on the commit the candidate was prepared from")

	changed := map[string]string{"unit-tests": hashes["unit-tests"], "review": "another-prompt"}
	assert.Equal(t, []string{"unit-tests", "review"}, ids(workflowdef.Pending(reqs, workflowdef.KeepReviews(l, reqs, "A", "C", true, changed, at).Checks, "", "C", changed)),
		"nor under another configuration")
}
