package workflowdef

import (
	"slices"
	"time"

	"dor/pkg/contracts"
)

// Gates of the story branch lifecycle (schema v4 and v5): the checkpoints where the
// checks of a flow run again on a candidate commit.
const (
	// GatePublishTask runs on the squashed candidate of a unit before it is
	// published into the idea branch (ledger scope ScopePublish).
	GatePublishTask = "publish_task"
	// GateFinalizeStory runs on the tip of the idea branch before the idea is
	// ready to integrate (ledger scope ScopeFinal).
	GateFinalizeStory = "finalize_story"
	// GateIntegration runs on the merge candidate of the idea into the
	// target branch (ledger scope ScopeIntegration).
	GateIntegration = "integration"
)

// GateNames lists the gates in the order a task meets them.
var GateNames = []string{GatePublishTask, GateFinalizeStory, GateIntegration}

// Gates is the "gates" section of a v4 definition. A gate left out takes
// its default (GateOf).
type Gates struct {
	PublishTask   *Gate `json:"publish_task,omitempty"`
	FinalizeStory *Gate `json:"finalize_story,omitempty"`
	Integration   *Gate `json:"integration,omitempty"`
}

// Gate declares which checks a checkpoint runs on its candidate.
type Gate struct {
	// CheckTypes selects, by type, the required checks of the flow that the
	// gate runs (whatever their scope). It is mandatory in a declared gate;
	// an empty list runs nothing.
	CheckTypes []string `json:"check_types"`
	// SkipIfTreeTested reuses the evidence of a check that passed, under the
	// same configuration, on a commit with the same git tree as the
	// candidate (ReasonTreeIdentical) instead of running it again.
	SkipIfTreeTested bool `json:"skip_if_tree_tested,omitempty"`
	// AllowUrgentSkip lets a person switch the checks of the gate off by
	// urgency (only publish_unit).
	AllowUrgentSkip bool `json:"allow_urgent_skip,omitempty"`
}

// gate returns the declared gate named name, or nil.
func (g *Gates) gate(name string) *Gate {
	if g == nil {
		return nil
	}
	switch NormalizeGate(name) {
	case GatePublishTask:
		return g.PublishTask
	case GateFinalizeStory:
		return g.FinalizeStory
	case GateIntegration:
		return g.Integration
	}
	return nil
}

// GateOf returns the gate named name and whether the definition declares
// it. The defaults of a gate left out are:
//   - publish_task: the checks of type unit, reused by tree, and urgency
//     may skip them;
//   - finalize_story: the required checks of the final scope, reused by tree;
//   - integration: every required check, reused by tree.
//
// The defaults of finalize_story and integration select by scope, not by
// type: their CheckTypes is nil.
func (d Definition) GateOf(name string) (Gate, bool) {
	name = NormalizeGate(name)
	if g := d.Gates.gate(name); g != nil {
		return *g, true
	}
	switch NormalizeGate(name) {
	case GatePublishTask:
		return Gate{CheckTypes: []string{CheckUnit}, SkipIfTreeTested: true, AllowUrgentSkip: true}, false
	}
	return Gate{SkipIfTreeTested: true}, false
}

// GateScope is the ledger scope of the evidence of a gate.
func GateScope(name string) string {
	switch NormalizeGate(name) {
	case GatePublishTask:
		return ScopePublish
	case GateFinalizeStory:
		return ScopeFinal
	}
	return ScopeIntegration
}

// GateDemand is what a gate demands of its candidate.
type GateDemand struct {
	Gate string
	// Checks are the checks the gate runs, in the scope of the gate
	// (GateScope) and in the order of the steps that produce them.
	Checks []CheckView
	// SkipIfTreeTested: see Gate.
	SkipIfTreeTested bool
	// UrgentSkip: a person switched the gate off by urgency and the gate
	// allows it; its checks are recorded as skipped, never as passed.
	UrgentSkip bool
}

// GateRequirements returns what gate demands for a task of risk whose
// units have complexities ([""] when unknown; the publish_unit gate passes
// the complexity of its unit). urgent is the urgency switch of the task: it
// only skips the checks of a gate that allows it (publish_unit). A review is
// never run again when a unit is published. units, aligned with
// complexities, hold the unit risk: its "unit_risk:" conditions and the
// checks its safeguards add to the demand.
func GateRequirements(def Definition, gate, risk string, complexities []string, urgent bool, units ...UnitSafety) GateDemand {
	g, declared := def.GateOf(gate)
	if len(complexities) == 0 {
		complexities = []string{""}
	}
	candidates := map[string]CheckView{}
	for _, r := range Requirements(def, ScopeFinal, risk, "") {
		candidates[r.ID] = r
	}
	for i, complexity := range complexities {
		for _, r := range Requirements(def, ScopeUnit, risk, complexity, safetyAt(units, i)...) {
			candidates[r.ID] = r
		}
	}
	selected := map[string]CheckView{}
	for id, c := range candidates {
		var keep bool
		switch {
		case gate == GatePublishTask && c.Type == CheckReview:
		case declared || gate == GatePublishTask:
			keep = slices.Contains(g.CheckTypes, c.Type)
		case gate == GateFinalizeStory:
			keep = c.Scope == ScopeFinal
		default:
			keep = true
		}
		if keep {
			c.Scope = GateScope(gate)
			selected[id] = c
		}
	}
	return GateDemand{Gate: gate, Checks: inStepOrder(def, selected), SkipIfTreeTested: g.SkipIfTreeTested,
		UrgentSkip: urgent && g.AllowUrgentSkip && gate == GatePublishTask}
}

// WithReviews adds to d every review check of def that a step produces,
// required or not, in the scope of the gate and in the order of the steps:
// a candidate whose conflicts an agent resolved is always reviewed by an
// adversary, whatever types the gate declares. ok is false when def has no
// review to run.
func WithReviews(def Definition, d GateDemand) (GateDemand, bool) {
	set := map[string]CheckView{}
	for _, c := range d.Checks {
		set[c.ID] = c
	}
	ok := false
	for _, c := range def.CheckViews() {
		if c.Type != CheckReview || c.StepID == "" {
			continue
		}
		ok = true
		if _, in := set[c.ID]; !in {
			c.Scope, c.Required = GateScope(d.Gate), true
			set[c.ID] = c
		}
	}
	d.Checks = inStepOrder(def, set)
	return d, ok
}

// inStepOrder returns the checks of set in the order of the steps that
// produce them.
func inStepOrder(def Definition, set map[string]CheckView) []CheckView {
	var out []CheckView
	for _, g := range def.stages() {
		for _, s := range g.steps {
			for _, id := range sortedKeys(set) {
				if c := set[id]; c.StepID == s.ID {
					out = append(out, c)
				}
			}
		}
	}
	return out
}

// KeepGateReviews settles the reviews d demands of the candidate c that have
// no current evidence on it, when the candidate holds exactly the change
// that was reviewed (same: its tree is the one of reviewed, the tip of the
// idea, and no conflict was resolved on it). A review is kept when it held
// wherever it was produced outside the scope of the gate, under the current
// configuration (hashes): every such evidence of it passed, and there is at
// least one. It becomes passed on the candidate, with an attempt and a gate
// event (ReasonTreeIdentical, from reviewed). Otherwise, or when the change
// is not the same, it is left as it is, to run on the candidate. Applying
// it twice changes nothing.
func KeepGateReviews(l Ledger, d GateDemand, c Candidate, reviewed string, same bool, hashes map[string]string, at time.Time) Ledger {
	if !same {
		return l
	}
	l = l.clone()
	for _, r := range d.Checks {
		hash := hashes[r.ID]
		if r.Type != CheckReview || hash == "" {
			continue
		}
		unit := scopeUnit(r.Scope, c.Unit)
		i := findEvidence(l.Checks, r.ID, r.Scope, unit)
		if i >= 0 && Current(l.Checks[i], c.Commit, hash) {
			continue
		}
		if !reviewHeld(l.Checks, r.ID, r.Scope, hash) {
			continue
		}
		e := contracts.CheckEvidence{CheckID: r.ID, Type: r.Type, Scope: r.Scope, Task: unit, Required: true, Status: contracts.CheckPassed,
			Commit: c.Commit, TreeSHA: c.Tree, ConfigHash: hash, UpdatedAt: at,
			Diagnostics: "kept: the candidate has the tree of the reviewed idea " + reviewed + " and no conflict was resolved on it"}
		for j := range l.Attempts {
			if a := &l.Attempts[j]; sameKey(a.CheckEvidence, e) && !a.Superseded {
				a.Superseded, a.StaleReason = true, contracts.ReasonSuperseded
			}
		}
		l.Attempts = append(l.Attempts, contracts.CheckAttempt{CheckEvidence: e})
		l.Events = append(l.Events, contracts.ExecutionEvent{At: at, Kind: contracts.EventGate, Task: unit, StepID: r.StepID, CheckID: r.ID,
			Reason: contracts.ReasonTreeIdentical, OldCommit: reviewed, NewCommit: c.Commit})
		if i >= 0 {
			l.Checks[i] = e
		} else {
			l.Checks = append(l.Checks, e)
		}
	}
	return l
}

// reviewHeld reports whether the review checkID passed everywhere it was
// produced outside scope: every evidence of it with a result (or stale)
// passed under hash, and there is at least one.
func reviewHeld(evidence []contracts.CheckEvidence, checkID, scope, hash string) bool {
	held := false
	for _, e := range evidence {
		if e.CheckID != checkID || e.Scope == scope {
			continue
		}
		switch e.Status {
		case contracts.CheckPending, contracts.CheckNotRequired, contracts.CheckSkipped:
			continue
		case contracts.CheckPassed:
			if e.ConfigHash != hash {
				return false
			}
			held = true
		default: // running, failed or stale: not a review that holds
			return false
		}
	}
	return held
}

// NormalizeGate returns the current name of a gate: records written before
// schema 5 call the gates publish_unit and finalize_idea.
func NormalizeGate(name string) string {
	switch name {
	case "publish_unit":
		return GatePublishTask
	case "finalize_idea":
		return GateFinalizeStory
	}
	return name
}
