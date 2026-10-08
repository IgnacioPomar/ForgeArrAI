// Package progress computes features.progress_json, a derived projection of
// phases and phase_steps. It is never edited directly.
package progress

import (
	"dor/internal/plan"
	"dor/internal/workflow"
)

type BlockedReason string

const (
	BlockedWaitingForAnswer   BlockedReason = "waiting_for_answer"
	BlockedWaitingForApproval BlockedReason = "waiting_for_approval"
)

// Projection is the exact shape stored in progress_json. PlanVersion and
// Percent are null while no plan is approved ("sin porcentaje").
type Projection struct {
	PlanVersion    *int          `json:"plan_version"`
	TotalWeight    int           `json:"total_weight"`
	DoneWeight     int           `json:"done_weight"`
	Percent        *int          `json:"percent"`
	PhasesTotal    int           `json:"phases_total"`
	PhasesDone     int           `json:"phases_done"`
	StepsTotal     int           `json:"steps_total"`
	StepsDone      int           `json:"steps_done"`
	StepsRemaining int           `json:"steps_remaining"`
	BlockedReason  BlockedReason `json:"blocked_reason,omitempty"`
}

type Step struct {
	Key    string
	Kind   workflow.Kind
	Status workflow.StepStatus
	Weight int
}

type Phase struct {
	ID     string
	Status plan.PhaseStatus
	Steps  []Step
}

type Input struct {
	// ApprovedPlanVersion is nil until a plan is approved.
	ApprovedPlanVersion   *int
	Phases                []Phase
	BlockingQuestionsOpen bool
}

// Compute derives the projection. Percent = floor(100 × done weight / total
// weight). SKIPPED steps (auto-satisfied) count as done.
func Compute(in Input) Projection {
	return Projection{}
}
