package workflow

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

const BlockAttemptLimit BlockReason = "attempt_limit_reached"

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
func Evaluate(def Definition, st State) Evaluation {
	return Evaluation{}
}
