// Package plan validates planner output (plan/vN.json) and decides which
// materialized phases may be offered to runners.
package plan

import (
	"errors"
	"fmt"
	"strings"

	"dor/internal/workflow"
)

var ErrNotImplemented = errors.New("plan: not implemented")

type PhaseStatus string

const (
	PhasePending PhaseStatus = "PENDING"
	PhaseRunning PhaseStatus = "RUNNING"
	PhaseDone    PhaseStatus = "DONE"
)

type Plan struct {
	Version int     `json:"version"`
	Phases  []Phase `json:"phases"`
}

type Phase struct {
	ID        string             `json:"id"`
	PhaseType workflow.PhaseType `json:"phase_type"`
	Title     string             `json:"title"`
	Weight    int                `json:"weight"`
	DependsOn []string           `json:"depends_on,omitempty"`
}

type IssueCode string

const (
	IssueInvalidVersion    IssueCode = "invalid_version"
	IssueEmptyPlan         IssueCode = "empty_plan"
	IssueMissingPhaseID    IssueCode = "missing_phase_id"
	IssueDuplicatePhase    IssueCode = "duplicate_phase"
	IssueUnknownPhaseType  IssueCode = "unknown_phase_type"
	IssueInvalidWeight     IssueCode = "invalid_weight"
	IssueUnknownDependency IssueCode = "unknown_dependency"
	IssueSelfDependency    IssueCode = "self_dependency"
	IssueCycle             IssueCode = "cycle"
)

type Issue struct {
	PhaseID string
	Code    IssueCode
}

type ValidationError struct {
	Issues []Issue
}

func (e *ValidationError) Error() string {
	parts := make([]string, 0, len(e.Issues))
	for _, issue := range e.Issues {
		parts = append(parts, fmt.Sprintf("%s(%s)", issue.Code, issue.PhaseID))
	}
	return "invalid plan: " + strings.Join(parts, ", ")
}

// Validate checks references, weights and the absence of cycles before the
// plan is materialized. It returns *ValidationError.
func Validate(p Plan) error {
	return ErrNotImplemented
}

// EligiblePhases returns, sorted by id, the pending phases whose dependencies
// are all DONE. Phases absent from status are PENDING.
func EligiblePhases(p Plan, status map[string]PhaseStatus) []string {
	return nil
}
