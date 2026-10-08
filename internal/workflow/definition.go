// Package workflow parses, validates and evaluates the versioned phase
// workflows stored in workflow_definitions.definition_json. Evaluation is
// deterministic: it never runs code contained in the definition.
package workflow

import (
	"errors"
	"fmt"
	"strings"
)

var (
	ErrNotImplemented    = errors.New("workflow: not implemented")
	ErrInvalidDefinition = errors.New("workflow: invalid definition_json")
)

// SchemaVersion is the only definition_json schema version understood.
const SchemaVersion = 1

type Kind string

const (
	KindAgent Kind = "agent"
	KindHuman Kind = "human"
	KindTool  Kind = "tool"
)

type PhaseType string

const (
	PhaseDesign        PhaseType = "design"
	PhasePlanning      PhaseType = "planning"
	PhaseSpecification PhaseType = "specification"
	PhaseDevelopment   PhaseType = "development"
	PhaseDocumentation PhaseType = "documentation"
)

// PhaseTypes lists the phase types a workflow or plan may reference.
var PhaseTypes = []PhaseType{PhaseDesign, PhasePlanning, PhaseSpecification, PhaseDevelopment, PhaseDocumentation}

// Predicate is a named, server-evaluated condition allowed in "when".
type Predicate string

const (
	PredBlockingQuestionsOpen Predicate = "blocking_questions_open"
	PredQuestionsAnswered     Predicate = "questions_answered"
	PredDependenciesDone      Predicate = "dependencies_done"
	PredRequiredTestsGreen    Predicate = "required_tests_green"
	PredRequiredTestsFailed   Predicate = "required_tests_failed"
)

type Definition struct {
	SchemaVersion int       `json:"schema_version"`
	PhaseType     PhaseType `json:"phase_type"`
	Steps         []Step    `json:"steps"`
}

type Step struct {
	ID          string    `json:"id"`
	Kind        Kind      `json:"kind"`
	AgentType   string    `json:"agent_type,omitempty"`
	Tool        string    `json:"tool,omitempty"`
	After       []string  `json:"after,omitempty"`
	When        Predicate `json:"when,omitempty"`
	Inputs      []string  `json:"inputs,omitempty"`
	Outputs     []string  `json:"outputs,omitempty"`
	MaxAttempts int       `json:"max_attempts,omitempty"`
}

type IssueCode string

const (
	IssueUnsupportedSchema IssueCode = "unsupported_schema_version"
	IssueUnknownPhaseType  IssueCode = "unknown_phase_type"
	IssueNoSteps           IssueCode = "no_steps"
	IssueMissingStepID     IssueCode = "missing_step_id"
	IssueDuplicateStep     IssueCode = "duplicate_step"
	IssueUnknownKind       IssueCode = "unknown_kind"
	IssueMissingAgentType  IssueCode = "missing_agent_type"
	IssueMissingTool       IssueCode = "missing_tool"
	IssueUnknownPredicate  IssueCode = "unknown_predicate"
	IssueUnknownDependency IssueCode = "unknown_dependency"
	IssueSelfDependency    IssueCode = "self_dependency"
	IssueCycle             IssueCode = "cycle"
	IssueInvalidAttempts   IssueCode = "invalid_max_attempts"
)

type Issue struct {
	StepID string
	Code   IssueCode
	Detail string
}

// ValidationError reports every problem found, not only the first one.
type ValidationError struct {
	Issues []Issue
}

func (e *ValidationError) Unwrap() error { return ErrInvalidDefinition }

func (e *ValidationError) Error() string {
	parts := make([]string, 0, len(e.Issues))
	for _, issue := range e.Issues {
		parts = append(parts, fmt.Sprintf("%s(%s)", issue.Code, issue.StepID))
	}
	return "invalid workflow: " + strings.Join(parts, ", ")
}

// Parse decodes definition_json strictly: unknown fields are rejected so no
// executable or unreviewed content can hide in a definition. Decoding errors
// wrap ErrInvalidDefinition.
func Parse(data []byte) (Definition, error) {
	return Definition{}, ErrNotImplemented
}

// Validate checks schema version, phase type, step kinds, predicates,
// references and the absence of cycles. It returns *ValidationError.
func Validate(def Definition) error {
	return ErrNotImplemented
}
