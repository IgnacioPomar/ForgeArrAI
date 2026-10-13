package contracts

import (
	"encoding/json"
	"time"
)

// CreateTaskRequest creates a development task: implement Spec in RepoPath
// (or in the runner repository whose origin is RepoURL), run TestCommand on
// each delivered commit and correct up to MaxCorrections times. Without Spec
// the task only runs TestCommand on BaseRef. With Integrate, the final commit
// is integrated into BaseRef in the runner repository before the task ends.
type CreateTaskRequest struct {
	RepoPath       string   `json:"repo_path"`
	RepoURL        string   `json:"repo_url,omitempty"` // origin of the runner repository when RepoPath is empty
	BaseRef        string   `json:"base_ref,omitempty"` // default HEAD
	Spec           string   `json:"spec,omitempty"`
	AgentType      string   `json:"agent_type,omitempty"`   // default implementer
	TestCommand    []string `json:"test_command,omitempty"` // empty: deliver without running tests
	TestDir        string   `json:"test_dir,omitempty"`
	Evaluator      string   `json:"evaluator,omitempty"` // default exit-code
	TimeoutSeconds int      `json:"timeout_seconds,omitempty"`
	MaxCorrections *int     `json:"max_corrections,omitempty"` // default 3
	Model          string   `json:"model,omitempty"`           // agent model; "" is the CLI default
	IdeaID         string   `json:"idea_id,omitempty"`         // idea whose approved plan is the Spec
	// ContextRepos are passed to the agent as additional context.
	ContextRepos []ContextRepo `json:"context_repos,omitempty"`
	// Integrate adds the integrate step before the final status.
	Integrate bool `json:"integrate,omitempty"`
	// Branch is the working branch; empty = forge/<id>.
	Branch string `json:"branch,omitempty"`
	// Units split Spec into units of development, implemented in order on
	// the same branch, one commit each, each with its own model and effort.
	// Empty: a single implicit unit with Model (the behaviour before units).
	Units []TaskUnit `json:"units,omitempty"`
}

// Task statuses.
const (
	TaskImplementing           = "IMPLEMENTING"
	TaskTesting                = "TESTING"
	TaskCorrecting             = "CORRECTING"
	TaskIntegrating            = "INTEGRATING" // integrating the result into the base branch of the runner repository
	TaskTestsGreen             = "TESTS_GREEN" // awaiting human review; not accepted
	TaskDelivered              = "DELIVERED"   // commit delivered, no tests configured; awaiting human review
	TaskBlockedCorrectionLimit = "BLOCKED_CORRECTION_LIMIT"
	TaskBlockedExecutionError  = "BLOCKED_EXECUTION_ERROR"
	TaskBlockedFailure         = "BLOCKED_FAILURE"
)

type TaskView struct {
	ID             string          `json:"id"`
	IdeaID         string          `json:"idea_id,omitempty"`
	Model          string          `json:"model,omitempty"`
	Status         string          `json:"status"`
	BlockedReason  string          `json:"blocked_reason,omitempty"`
	RepoPath       string          `json:"repo_path"`
	RepoURL        string          `json:"repo_url,omitempty"`
	Branch         string          `json:"branch"`
	BaseRef        string          `json:"base_ref"`
	Round          int             `json:"round"`
	MaxCorrections int             `json:"max_corrections"`
	SessionID      string          `json:"session_id,omitempty"`
	OwnerRunner    string          `json:"owner_runner,omitempty"`
	LastCommit     string          `json:"last_commit,omitempty"`
	GreenCommit    string          `json:"green_commit,omitempty"`
	LastHandoff    json.RawMessage `json:"last_handoff,omitempty"`
	// Integration is the result of the integrate step, when the task has one.
	Integration *IntegrateOutput `json:"integration,omitempty"`
	// Units of development, when the task has them, and the index of the
	// current one.
	Units       []TaskUnitView  `json:"units,omitempty"`
	CurrentUnit int             `json:"current_unit"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
	Executions  []ExecutionView `json:"executions"`
}

// ExecutionView is one work item of a task with its latest attempt. Earlier
// executions are never overwritten.
type ExecutionView struct {
	WorkItemID   string          `json:"work_item_id"`
	StepID       string          `json:"step_id"`
	Unit         string          `json:"unit,omitempty"` // id of the unit of development
	Kind         string          `json:"kind"`
	Round        int             `json:"round"`
	Status       string          `json:"status"`
	RunnerID     string          `json:"runner_id,omitempty"`
	Attempt      int             `json:"attempt"`
	TargetCommit string          `json:"target_commit,omitempty"`
	Outcome      string          `json:"outcome,omitempty"`
	Output       json.RawMessage `json:"output,omitempty"`
	ErrorKind    string          `json:"error_kind,omitempty"`
	Message      string          `json:"message,omitempty"`
	CreatedAt    time.Time       `json:"created_at"`
	EndedAt      *time.Time      `json:"ended_at,omitempty"`
}

// TaskUnit is a unit of development of a task. Spec is its own scope (the
// whole plan stays in CreateTaskRequest.Spec). An empty Model is the model
// of the task; an empty Effort the default of the CLI.
type TaskUnit struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Spec   string `json:"spec,omitempty"`
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
}

// Unit statuses.
const (
	UnitPending      = "pending"
	UnitImplementing = "implementing"
	UnitTesting      = "testing"
	UnitCorrecting   = "correcting"
	UnitDone         = "done"
	UnitFailed       = "failed"
)

// TaskUnitView is the progress of a unit: BaseCommit is where it started
// (the green commit of the previous unit), Commit its latest delivery and
// Round its correction round.
type TaskUnitView struct {
	ID         string          `json:"id"`
	Title      string          `json:"title"`
	Model      string          `json:"model,omitempty"`
	Effort     string          `json:"effort,omitempty"`
	Status     string          `json:"status"`
	BaseCommit string          `json:"base_commit,omitempty"`
	Commit     string          `json:"commit,omitempty"`
	SessionID  string          `json:"session_id,omitempty"`
	Round      int             `json:"round"`
	Handoff    json.RawMessage `json:"handoff,omitempty"`
}
