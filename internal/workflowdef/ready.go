package workflowdef

import "sort"

type StepStatus string

const (
	StepPending StepStatus = "PENDING"
	StepReady   StepStatus = "READY"
	StepRunning StepStatus = "RUNNING"
	StepDone    StepStatus = "DONE"
	StepSkipped StepStatus = "SKIPPED"
	StepFailed  StepStatus = "FAILED"
)

// Resolved reports whether a step no longer holds back its dependants.
func (s StepStatus) Resolved() bool {
	return s == StepDone || s == StepSkipped
}

type BlockReason string

const (
	BlockAttemptLimit BlockReason = "attempt_limit_reached"
	// BlockFailed is a failed step that has no attempts to retry nor
	// feedback to send: a human has to decide.
	BlockFailed BlockReason = "failed_without_retry"
)

// StepState is the persisted state of one step of a phase instance. A step
// missing from State.Steps is PENDING with no attempts.
type StepState struct {
	Status   StepStatus
	Attempts int
}

// State is the input to Evaluate: step states from phase_steps and facts the
// server derived from the published dossier (open questions, test results).
type State struct {
	Steps map[string]StepState
	Facts map[Predicate]bool

	// Stage selects the steps of a v2 definition (unit when empty). v1
	// definitions have a single list and ignore it.
	Stage Stage
	// Risk and Complexity are those of the task and the unit being run; a
	// "risk:" or "complexity:" predicate is not evaluable while they are
	// empty.
	Risk       string
	Complexity string
	// UnitRisk (R0-R3) is the risk evaluation of the unit being run.
	UnitRisk string
	// ChangedFiles are the paths changed by the unit, relative to the
	// repository. nil means unknown; an empty non-nil slice means no
	// changes, so "changed_files_match:" is false rather than not evaluable.
	ChangedFiles []string
}

// Evaluation lists, in declaration order, the steps to offer now and the
// conditional steps whose predicate is false once their dependencies are
// resolved (they must be persisted as SKIPPED). Skipped steps count as
// resolved within the same evaluation, so their dependants may be Ready.
// A predicate missing from State.Facts is not evaluable: its step is neither
// Ready nor Satisfied, so a forgotten fact never skips a human gate.
type Evaluation struct {
	Ready     []string
	Satisfied []string
	Blocked   map[string]BlockReason
}

// Evaluate decides which steps are ready. It is pure and deterministic.
//
// A failed step is offered again while it has attempts left; when it has
// on_fail / on_findings it is not offered again (the agent it feeds back to
// is, by the caller resetting that step) and it blocks when the limit is
// reached. A failed optional step counts as resolved.
func Evaluate(def Definition, st State) Evaluation {
	steps := def.StageSteps(st.Stage)
	ev := Evaluation{}
	byID := make(map[string]Step, len(steps))
	index := make(map[string]int, len(steps))
	for i, s := range steps {
		byID[s.ID] = s
		index[s.ID] = i
	}

	resolved := map[string]bool{}
	retry := map[string]bool{}
	for _, s := range steps {
		state := st.Steps[s.ID]
		switch {
		case state.Status.Resolved():
			resolved[s.ID] = true
		case state.Status == StepFailed && s.Optional:
			resolved[s.ID] = true
		case state.Status == StepFailed:
			limit, feedback := failureLimit(s)
			switch {
			case limit > 0 && state.Attempts >= limit:
				ev.block(s.ID, BlockAttemptLimit)
			case feedback:
			case limit == 0:
				ev.block(s.ID, BlockFailed)
			default:
				retry[s.ID] = true
			}
		}
	}

	failed := func(id string) bool { return st.Steps[id].Status == StepFailed }
	depsResolved := func(s Step) bool {
		for _, dep := range s.After {
			if _, known := byID[dep]; !known {
				return false
			}
			if resolved[dep] {
				continue
			}
			// A step reacting to a failure runs after the failed one.
			if s.When == PredPreviousFailed && failed(dep) {
				continue
			}
			return false
		}
		return true
	}
	pending := func(s Step) bool {
		switch st.Steps[s.ID].Status {
		case "", StepPending:
			return true
		}
		return false
	}

	// Skipping a step may resolve the dependencies of a later one, so repeat
	// until nothing changes.
	for changed := true; changed; {
		changed = false
		for _, s := range steps {
			if resolved[s.ID] || !pending(s) || !depsResolved(s) {
				continue
			}
			if holds, known := st.holds(s, failed); known && !holds {
				resolved[s.ID] = true
				ev.Satisfied = append(ev.Satisfied, s.ID)
				changed = true
			}
		}
	}
	sort.Slice(ev.Satisfied, func(i, j int) bool { return index[ev.Satisfied[i]] < index[ev.Satisfied[j]] })

	satisfied := map[string]bool{}
	for _, id := range ev.Satisfied {
		satisfied[id] = true
	}
	for _, s := range steps {
		if satisfied[s.ID] || resolved[s.ID] || !depsResolved(s) {
			continue
		}
		switch {
		case retry[s.ID]:
			ev.Ready = append(ev.Ready, s.ID)
		case pending(s):
			if holds, known := st.holds(s, failed); known && holds {
				ev.Ready = append(ev.Ready, s.ID)
			}
		}
	}
	return ev
}

func (e *Evaluation) block(id string, why BlockReason) {
	if e.Blocked == nil {
		e.Blocked = map[string]BlockReason{}
	}
	e.Blocked[id] = why
}

// failureLimit is how many times a failed step may run again, and whether
// its failure is handled by feeding back to another step (limit 0 and no
// feedback: no retries at all).
func failureLimit(s Step) (limit int, feedback bool) {
	switch {
	case s.OnFail != nil:
		return s.OnFail.MaxAttempts, true
	case s.OnFindings != nil:
		return s.OnFindings.MaxAttempts, true
	}
	return s.MaxAttempts, false
}

// holds evaluates the "when" of a step. known is false when the state lacks
// what the predicate needs; a step without "when" always holds.
func (st State) holds(s Step, failed func(string) bool) (holds, known bool) {
	if s.When == "" {
		return true, true
	}
	name, arg, err := ParsePredicate(s.When)
	if err != nil {
		return false, false
	}
	switch name {
	case string(PredDependenciesDone):
		return true, true // only evaluated once the dependencies are resolved
	case string(PredPreviousFailed):
		for _, dep := range s.After {
			if failed(dep) {
				return true, true
			}
		}
		return false, true
	case predRisk:
		if st.Risk == "" {
			return false, false
		}
		return st.Risk == arg, true
	case predUnitRisk:
		if st.UnitRisk == "" {
			return false, false
		}
		return st.UnitRisk == arg, true
	case predComplexity:
		if st.Complexity == "" {
			return false, false
		}
		return st.Complexity == arg, true
	case predChangedFilesMatch:
		if st.ChangedFiles == nil {
			return false, false
		}
		for _, f := range st.ChangedFiles {
			if matchChangedFile(arg, f) {
				return true, true
			}
		}
		return false, true
	}
	v, ok := st.Facts[s.When]
	return v, ok
}
