package workflowdef

import (
	"slices"
	"time"

	"dor/pkg/contracts"
)

// Ledger is the evidence of a task (contract checks/v1): the current
// evidence of every check per scope and unit, every result received and the
// events that changed them. The functions below are pure: they never modify
// the ledger they receive and return a new one, so the circuit only applies
// their decisions.
type Ledger struct {
	Checks   []contracts.CheckEvidence
	Attempts []contracts.CheckAttempt
	Events   []contracts.ExecutionEvent
}

func (l Ledger) clone() Ledger {
	return Ledger{Checks: slices.Clone(l.Checks), Attempts: slices.Clone(l.Attempts), Events: slices.Clone(l.Events)}
}

// Requirements returns the checks of scope that are required for a task of
// risk and a unit of complexity, ordered by id. A required_when that depends
// on an empty value is required: an unknown risk is not a low one.
//
// unit, when given, is the risk evaluation of the unit: it resolves
// "unit_risk:" conditions (an unknown level is required, like an unknown
// risk) and its Safeguards make required the unit checks they name. The
// unit risk changes nothing else.
func Requirements(def Definition, scope, risk, complexity string, unit ...UnitSafety) []CheckView {
	var u UnitSafety
	if len(unit) > 0 {
		u = unit[0]
	}
	var out []CheckView
	for _, c := range def.CheckViews() {
		if c.Scope != scope {
			continue
		}
		if c.Required && requiredNow(c.RequiredWhen, risk, complexity, u.Risk) || u.safeguards(c) {
			c.Required = true
			out = append(out, c)
		}
	}
	return out
}

// UnitSafety is the risk evaluation of a plan unit: its level (R0-R3, empty
// when unknown) and the checks the policy requires at that level, named by
// check id or check type.
type UnitSafety struct {
	Risk       string
	Safeguards []string
}

// SafeguardTypes maps the safeguard names of the selection policy to the
// check types that satisfy them. A name that is not here is matched against
// check ids and types as it is.
var SafeguardTypes = map[string][]string{
	"independent_review": {CheckReview},
	"negative_tests":     {CheckMutation},
	"failure_recovery":   {CheckArchitecture},
}

// safeguards tells whether the policy requires c for the unit.
func (u UnitSafety) safeguards(c CheckView) bool {
	if c.Scope != ScopeUnit {
		return false
	}
	for _, name := range u.Safeguards {
		if name == c.ID || name == c.Type || slices.Contains(SafeguardTypes[name], c.Type) {
			return true
		}
	}
	return false
}

// UnmatchedSafeguards are the names of safeguards that no unit check of def
// satisfies: with this flow they demand nothing. Callers can warn about them.
func UnmatchedSafeguards(def Definition, names []string) []string {
	var out []string
	for _, n := range names {
		u := UnitSafety{Safeguards: []string{n}}
		if !slices.ContainsFunc(def.CheckViews(), u.safeguards) {
			out = append(out, n)
		}
	}
	return out
}

func requiredNow(when Predicate, risk, complexity, unitRisk string) bool {
	if when == "" {
		return true
	}
	name, arg, err := requiredWhen(when)
	switch {
	case err != nil:
		return true
	case name == predRisk:
		return risk == "" || risk == arg
	case name == predUnitRisk:
		return unitRisk == "" || unitRisk == arg
	case name == predComplexity:
		return complexity == "" || complexity == arg
	}
	return true
}

// Hashes returns the ConfigHash of every check of the definition.
func Hashes(def Definition, prompts map[string]string) map[string]string {
	out := map[string]string{}
	for _, c := range def.CheckViews() {
		out[c.ID] = ConfigHash(def, c.ID, prompts)
	}
	return out
}

// IntegrationRequirements returns, in the order of the steps that produce
// them, the checks the candidate of an integration that rebased the delivery
// requires, in the integration scope: every check required in the final
// scope, or in the unit scope for one of complexities (those of the units;
// [""] without units).
func IntegrationRequirements(def Definition, risk string, complexities []string, units ...UnitSafety) []CheckView {
	required := map[string]CheckView{}
	for _, r := range Requirements(def, ScopeFinal, risk, "") {
		required[r.ID] = r
	}
	for i, complexity := range complexities {
		for _, r := range Requirements(def, ScopeUnit, risk, complexity, safetyAt(units, i)...) {
			required[r.ID] = r
		}
	}
	for id, r := range required {
		r.Scope = ScopeIntegration
		required[id] = r
	}
	return inStepOrder(def, required)
}

// KeepReviews seeds the evidence of reqs (IntegrationRequirements) on
// candidate, the delivery reviewed rebased on the base: a check without
// evidence is pending, and one without current evidence on candidate keeps
// it, to run again. Only a review current on reviewed is kept, when the
// candidate has the same patch (samePatch: the git patch-id --stable of both
// is equal): it becomes passed on candidate, with an integration event.
func KeepReviews(l Ledger, reqs []CheckView, reviewed, candidate string, samePatch bool, hashes map[string]string, at time.Time) Ledger {
	l = l.clone()
	for _, r := range reqs {
		hash := hashes[r.ID]
		i := findEvidence(l.Checks, r.ID, ScopeIntegration, "")
		if i >= 0 && Current(l.Checks[i], candidate, hash) {
			continue
		}
		e := contracts.CheckEvidence{CheckID: r.ID, Type: r.Type, Scope: ScopeIntegration, Required: true, Status: contracts.CheckPending, UpdatedAt: at}
		if i >= 0 {
			e = l.Checks[i]
		}
		if r.Type == CheckReview && samePatch {
			if j := slices.IndexFunc(l.Checks, func(o contracts.CheckEvidence) bool {
				return o.CheckID == r.ID && o.Scope != ScopeIntegration && Current(o, reviewed, hash)
			}); j >= 0 {
				src := l.Checks[j]
				e.Status, e.Commit, e.ConfigHash, e.WorkItemID, e.Attempt = contracts.CheckPassed, candidate, hash, src.WorkItemID, src.Attempt
				e.Diagnostics = "kept: the candidate has the patch-id of the reviewed commit " + reviewed
				l.Attempts = append(l.Attempts, contracts.CheckAttempt{CheckEvidence: e})
				l.Events = append(l.Events, contracts.ExecutionEvent{At: at, Kind: contracts.EventIntegration, StepID: r.StepID, CheckID: r.ID,
					Reason: contracts.ReasonPatchIDMatch, OldCommit: reviewed, NewCommit: candidate})
			}
		}
		if i >= 0 {
			l.Checks[i] = e
		} else {
			l.Checks = append(l.Checks, e)
		}
	}
	return l
}

// scopeUnit is the unit evidence of scope is kept under: none out of the
// unit and publish scopes.
func scopeUnit(scope, unit string) string {
	if scope != ScopeUnit && scope != ScopePublish {
		return ""
	}
	return unit
}

// FindEvidence returns the evidence of check in scope (and unit, in the
// unit and publish scopes).
func FindEvidence(evidence []contracts.CheckEvidence, checkID, scope, unit string) (contracts.CheckEvidence, bool) {
	if i := findEvidence(evidence, checkID, scope, unit); i >= 0 {
		return evidence[i], true
	}
	return contracts.CheckEvidence{}, false
}

func findEvidence(evidence []contracts.CheckEvidence, checkID, scope, unit string) int {
	unit = scopeUnit(scope, unit)
	return slices.IndexFunc(evidence, func(e contracts.CheckEvidence) bool {
		return e.CheckID == checkID && e.Scope == scope && e.Task == unit
	})
}

// Current reports whether e is valid evidence for head: passed, on head and
// produced under hash.
func Current(e contracts.CheckEvidence, head, hash string) bool {
	return e.Status == contracts.CheckPassed && head != "" && e.Commit == head && hash != "" && e.ConfigHash == hash
}

// Pending returns, in order, the requirements without current evidence on
// head in unit (ignored for final checks). hashes are the current
// ConfigHash of each check (Hashes).
func Pending(reqs []CheckView, evidence []contracts.CheckEvidence, unit, head string, hashes map[string]string) []CheckView {
	var out []CheckView
	for _, r := range reqs {
		e, ok := FindEvidence(evidence, r.ID, r.Scope, unit)
		if !ok || !Current(e, head, hashes[r.ID]) {
			out = append(out, r)
		}
	}
	return out
}

// TestFacts derives the facts required_tests_green and
// required_tests_failed from the evidence: the tests are the required checks
// that are not reviews. green needs at least one test and every test current
// on head; failed is a test whose evidence failed on head under the current
// hash.
func TestFacts(reqs []CheckView, evidence []contracts.CheckEvidence, unit, head string, hashes map[string]string) (green, failed bool) {
	var tests []CheckView
	for _, r := range reqs {
		if r.Type != CheckReview {
			tests = append(tests, r)
		}
	}
	for _, r := range tests {
		e, ok := FindEvidence(evidence, r.ID, r.Scope, unit)
		if ok && e.Status == contracts.CheckFailed && e.Commit == head && e.ConfigHash == hashes[r.ID] {
			failed = true
		}
	}
	return len(tests) > 0 && len(Pending(tests, evidence, unit, head, hashes)) == 0, failed
}

// Seed adds evidence for every check of scope that has none in unit:
// pending when it is required for risk and complexity, not_required
// otherwise. Existing evidence only has its Required flag (and a
// not_required status) brought up to date.
func Seed(l Ledger, def Definition, scope, unit, risk, complexity string, at time.Time, safety ...UnitSafety) Ledger {
	l = l.clone()
	unit = scopeUnit(scope, unit)
	required := map[string]bool{}
	for _, r := range Requirements(def, scope, risk, complexity, safety...) {
		required[r.ID] = true
	}
	for _, c := range def.CheckViews() {
		if c.Scope != scope {
			continue
		}
		status := contracts.CheckNotRequired
		if required[c.ID] {
			status = contracts.CheckPending
		}
		i := findEvidence(l.Checks, c.ID, scope, unit)
		if i < 0 {
			l.Checks = append(l.Checks, contracts.CheckEvidence{CheckID: c.ID, Type: c.Type, Scope: scope, Task: unit,
				Required: required[c.ID], Status: status, UpdatedAt: at})
			continue
		}
		e := &l.Checks[i]
		if e.Required == required[c.ID] {
			continue
		}
		e.Required = required[c.ID]
		if e.Status == contracts.CheckNotRequired || e.Status == contracts.CheckPending {
			e.Status = status
		}
		e.UpdatedAt = at
	}
	return l
}

// Run identifies an execution launched for a check: the work item, its
// attempt and the commit it runs on.
type Run struct {
	WorkItemID string
	Attempt    int
	Commit     string
}

// Start records that run was launched for check c in unit under hash: the
// evidence is running on run.Commit and only a result of this run will be
// accepted for it.
func Start(l Ledger, c CheckView, unit string, run Run, hash string, at time.Time) Ledger {
	l = l.clone()
	e := contracts.CheckEvidence{CheckID: c.ID, Type: c.Type, Scope: c.Scope, Task: scopeUnit(c.Scope, unit), Required: c.Required,
		Status: contracts.CheckRunning, Commit: run.Commit, ConfigHash: hash, WorkItemID: run.WorkItemID, Attempt: run.Attempt, UpdatedAt: at}
	if i := findEvidence(l.Checks, c.ID, c.Scope, unit); i >= 0 {
		e.Required = l.Checks[i].Required
		l.Checks[i] = e
	} else {
		l.Checks = append(l.Checks, e)
	}
	return l
}

// Invalidate is called when the code of scope (and unit) moved from
// oldCommit to newCommit for reason. It is conservative: every check of the
// scope that ran, runs or has a result on a commit other than newCommit
// becomes stale, whatever files changed, and its result superseded. It adds
// one invalidation event per check it made stale.
func Invalidate(l Ledger, scope, unit, oldCommit, newCommit, reason string, at time.Time) Ledger {
	l = l.clone()
	unit = scopeUnit(scope, unit)
	for i := range l.Checks {
		e := &l.Checks[i]
		if e.Scope != scope || e.Task != unit || e.Commit == newCommit || !produced(e.Status) {
			continue
		}
		l.stale(i, reason, at)
		l.Events = append(l.Events, contracts.ExecutionEvent{At: at, Kind: contracts.EventInvalidation, Task: unit,
			CheckID: e.CheckID, Reason: reason, OldCommit: oldCommit, NewCommit: newCommit})
	}
	return l
}

// Rehash makes stale the evidence produced under a configuration that is no
// longer the current one (hashes, see Hashes), with a config_changed event.
func Rehash(l Ledger, hashes map[string]string, at time.Time) Ledger {
	l = l.clone()
	for i := range l.Checks {
		e := &l.Checks[i]
		if !produced(e.Status) || e.ConfigHash == hashes[e.CheckID] {
			continue
		}
		l.stale(i, contracts.ReasonConfigChanged, at)
		l.Events = append(l.Events, contracts.ExecutionEvent{At: at, Kind: contracts.EventInvalidation, Task: e.Task,
			CheckID: e.CheckID, Reason: contracts.ReasonConfigChanged, OldCommit: e.Commit, NewCommit: e.Commit})
	}
	return l
}

// produced reports whether evidence in status was launched or has a result.
func produced(status string) bool {
	switch status {
	case contracts.CheckRunning, contracts.CheckPassed, contracts.CheckFailed:
		return true
	}
	return false
}

// stale marks the evidence i stale and its recorded result superseded.
func (l *Ledger) stale(i int, reason string, at time.Time) {
	e := &l.Checks[i]
	e.Status = contracts.CheckStale
	e.UpdatedAt = at
	for j := range l.Attempts {
		a := &l.Attempts[j]
		if sameKey(a.CheckEvidence, *e) && a.WorkItemID == e.WorkItemID && a.Attempt == e.Attempt && !a.Superseded {
			a.Superseded, a.StaleReason = true, reason
		}
	}
}

func sameKey(a, b contracts.CheckEvidence) bool {
	return a.CheckID == b.CheckID && a.Scope == b.Scope && a.Task == b.Task
}

// Result is the outcome of a run of a check.
type Result struct {
	CheckID    string
	Scope      string
	Unit       string
	StepID     string
	WorkItemID string
	Attempt    int
	// Commit is the commit the run checked (its target commit).
	Commit string
	// Tree is the git tree of Commit, when the runner reported it.
	Tree        string
	Passed      bool
	Diagnostics string
	At          time.Time
}

// Verdict of Record on a result.
type Verdict string

const (
	// VerdictAccepted: the result is the current evidence.
	VerdictAccepted Verdict = "accepted"
	// VerdictRejected: the result was kept as superseded and changed
	// nothing else.
	VerdictRejected Verdict = "rejected"
	// VerdictDuplicate: the result of this run was already recorded; the
	// ledger is unchanged.
	VerdictDuplicate Verdict = "duplicate"
)

// Record stores a result in the attempts. It becomes the evidence of the
// check only if it is of the latest run launched for it (Start), that run
// is still running and checked head. Otherwise it is kept as superseded
// with a result_rejected event, and it never validates head. A second
// result of the same run is ignored.
func Record(l Ledger, r Result, head string) (Ledger, Verdict) {
	r.Unit = scopeUnit(r.Scope, r.Unit)
	key := contracts.CheckEvidence{CheckID: r.CheckID, Scope: r.Scope, Task: r.Unit}
	if slices.ContainsFunc(l.Attempts, func(a contracts.CheckAttempt) bool {
		return sameKey(a.CheckEvidence, key) && a.WorkItemID == r.WorkItemID && a.Attempt == r.Attempt
	}) {
		return l, VerdictDuplicate
	}
	l = l.clone()
	status := contracts.CheckFailed
	if r.Passed {
		status = contracts.CheckPassed
	}
	got := key
	got.Status, got.Commit, got.TreeSHA, got.WorkItemID, got.Attempt = status, r.Commit, r.Tree, r.WorkItemID, r.Attempt
	got.Diagnostics, got.UpdatedAt = r.Diagnostics, r.At

	i := findEvidence(l.Checks, r.CheckID, r.Scope, r.Unit)
	reason := ""
	switch {
	case i < 0 || l.Checks[i].WorkItemID != r.WorkItemID || l.Checks[i].Attempt != r.Attempt:
		reason = contracts.ReasonSupersededAttempt
	case r.Commit != head || l.Checks[i].Commit != r.Commit:
		reason = contracts.ReasonCommitMismatch
	case l.Checks[i].Status != contracts.CheckRunning:
		reason = contracts.ReasonNotRunning
	}
	if i >= 0 {
		got.Type, got.Required = l.Checks[i].Type, l.Checks[i].Required
		if reason != contracts.ReasonSupersededAttempt {
			got.ConfigHash = l.Checks[i].ConfigHash
		}
	}
	if reason != "" {
		l.Attempts = append(l.Attempts, contracts.CheckAttempt{CheckEvidence: got, Superseded: true, StaleReason: reason})
		l.Events = append(l.Events, contracts.ExecutionEvent{At: r.At, Kind: contracts.EventResultRejected, Task: r.Unit,
			StepID: r.StepID, CheckID: r.CheckID, Reason: reason, OldCommit: r.Commit, NewCommit: head})
		return l, VerdictRejected
	}
	for j := range l.Attempts {
		a := &l.Attempts[j]
		if sameKey(a.CheckEvidence, key) && !a.Superseded {
			a.Superseded, a.StaleReason = true, contracts.ReasonSuperseded
		}
	}
	l.Checks[i] = got
	l.Attempts = append(l.Attempts, contracts.CheckAttempt{CheckEvidence: got})
	return l, VerdictAccepted
}

// FindByTree returns the current evidence of check, in any scope, that
// passed under hash on a commit whose git tree is tree. A review is never
// found: whether it still holds is decided by the patch it reviewed
// (KeepReviews), not by the tree.
func (l Ledger) FindByTree(checkID, tree, hash string) (contracts.CheckEvidence, bool) {
	if tree == "" || hash == "" {
		return contracts.CheckEvidence{}, false
	}
	i := slices.IndexFunc(l.Checks, func(e contracts.CheckEvidence) bool {
		return e.CheckID == checkID && e.Type != CheckReview && e.Status == contracts.CheckPassed &&
			e.TreeSHA == tree && e.ConfigHash == hash
	})
	if i < 0 {
		return contracts.CheckEvidence{}, false
	}
	return l.Checks[i], true
}

// Candidate is the commit a gate checks: in unit (the publish_unit gate),
// commit and its git tree.
type Candidate struct {
	Unit   string
	Commit string
	Tree   string
}

// ApplyGate seeds the evidence that d demands of c, in the scope of the
// gate, and returns in order the checks still to launch. A check that
// already has current evidence on the candidate, or runs on it, keeps it. Otherwise, under urgency,
// it is recorded as skipped (ReasonUrgentSkip) and does not run; when the
// gate allows it, the evidence of the same tree and configuration
// (FindByTree) is reused as passed on the candidate (ReasonTreeIdentical);
// the rest keeps its evidence (pending when it has none) and runs. Every
// reuse and skip adds an attempt and a gate event; applying the same gate
// twice changes nothing.
func ApplyGate(l Ledger, d GateDemand, c Candidate, hashes map[string]string, at time.Time) (Ledger, []CheckView) {
	l = l.clone()
	var run []CheckView
	for _, r := range d.Checks {
		hash := hashes[r.ID]
		unit := scopeUnit(r.Scope, c.Unit)
		i := findEvidence(l.Checks, r.ID, r.Scope, unit)
		e := contracts.CheckEvidence{CheckID: r.ID, Type: r.Type, Scope: r.Scope, Task: unit, Required: true, Status: contracts.CheckPending, UpdatedAt: at}
		if i >= 0 {
			e = l.Checks[i]
			inFlight := e.Status == contracts.CheckRunning && e.Commit == c.Commit && e.ConfigHash == hash
			if inFlight || Current(e, c.Commit, hash) || (d.UrgentSkip && skippedOn(e, c.Commit)) {
				continue
			}
		}
		event := contracts.ExecutionEvent{At: at, Kind: contracts.EventGate, Task: unit, StepID: r.StepID, CheckID: r.ID, NewCommit: c.Commit}
		src, reused := contracts.CheckEvidence{}, false
		if d.SkipIfTreeTested && !d.UrgentSkip {
			src, reused = l.FindByTree(r.ID, c.Tree, hash)
		}
		switch {
		case d.UrgentSkip:
			e.Status, e.Commit, e.TreeSHA, e.ConfigHash, e.WorkItemID, e.Attempt = contracts.CheckSkipped, c.Commit, c.Tree, hash, "", 0
			e.Diagnostics = "skipped by urgency: the checks of the " + d.Gate + " gate were switched off; this is not a pass"
			event.Reason = contracts.ReasonUrgentSkip
		case reused:
			e.Status, e.Commit, e.TreeSHA, e.ConfigHash, e.WorkItemID, e.Attempt = contracts.CheckPassed, c.Commit, c.Tree, hash, src.WorkItemID, src.Attempt
			e.Diagnostics = "reused: the tree " + c.Tree + " passed on " + src.Commit + " under the same configuration"
			event.Reason, event.OldCommit = contracts.ReasonTreeIdentical, src.Commit
		default:
			run = append(run, r)
		}
		if event.Reason != "" {
			e.UpdatedAt = at
			for j := range l.Attempts {
				if a := &l.Attempts[j]; sameKey(a.CheckEvidence, e) && !a.Superseded {
					a.Superseded, a.StaleReason = true, contracts.ReasonSuperseded
				}
			}
			l.Attempts = append(l.Attempts, contracts.CheckAttempt{CheckEvidence: e})
			l.Events = append(l.Events, event)
		}
		if i >= 0 {
			l.Checks[i] = e
		} else {
			l.Checks = append(l.Checks, e)
		}
	}
	return l, run
}

func skippedOn(e contracts.CheckEvidence, commit string) bool {
	return e.Status == contracts.CheckSkipped && commit != "" && e.Commit == commit
}

// GatePending returns, in order, the checks of d without current evidence
// on the candidate c. Under urgency a check skipped on the candidate is not
// pending, but it is never green: see GateSkipped.
func GatePending(l Ledger, d GateDemand, c Candidate, hashes map[string]string) []CheckView {
	var out []CheckView
	for _, r := range d.Checks {
		e, ok := FindEvidence(l.Checks, r.ID, r.Scope, c.Unit)
		if !ok || !(Current(e, c.Commit, hashes[r.ID]) || (d.UrgentSkip && skippedOn(e, c.Commit))) {
			out = append(out, r)
		}
	}
	return out
}

// GateSkipped reports whether some check of d was skipped by urgency on the
// candidate c: the gate let the candidate through without its checks.
func GateSkipped(l Ledger, d GateDemand, c Candidate) bool {
	return slices.ContainsFunc(d.Checks, func(r CheckView) bool {
		e, ok := FindEvidence(l.Checks, r.ID, r.Scope, c.Unit)
		return ok && skippedOn(e, c.Commit)
	})
}

// FailedTests lists the ids of the checks of tests (unit, system or
// mutation) that failed in scope on commit. A review, an architecture check
// or evidence of another commit does not count.
func FailedTests(checks []contracts.CheckEvidence, scope, commit string) []string {
	var out []string
	for _, e := range checks {
		if e.Scope != scope || e.Status != contracts.CheckFailed || e.Commit != commit {
			continue
		}
		if e.Type == CheckUnit || e.Type == CheckSystem || e.Type == CheckMutation {
			out = append(out, e.CheckID)
		}
	}
	return out
}

// safetyAt is the safety of the i-th unit, none when units has no such one.
func safetyAt(units []UnitSafety, i int) []UnitSafety {
	if i < len(units) {
		return units[i : i+1]
	}
	return nil
}
