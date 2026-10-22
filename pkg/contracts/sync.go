package contracts

import "time"

// Statuses of a ExecutionSync.
const (
	SyncRunning   = "running"
	SyncDone      = "done"
	SyncConflicts = "conflicts"
	SyncFailed    = "failed"
)

// ExecutionSync is the sync of the target branch into the branch of the idea that
// precedes a correction unit: a mechanical merge (sync_target) so that the
// unit starts from the state the integration failed on. ExpectedTip is the
// tip of the idea before it, Tip and TipTree the merge commit and its tree,
// TargetTip the target that was merged. PendingTask is the unit to append once
// the merge exists; Reopened says that it was appended and the task goes on.
// A merge in conflict, or an idea that moved, ends it as conflicts or failed
// with the task untouched. Integration is the failed operation that motivated
// it.
type ExecutionSync struct {
	OperationID   string                `json:"operation_id"`
	Integration   string                `json:"integration,omitempty"`
	Task          string                `json:"unit"`
	Target        string                `json:"target"`
	Status        string                `json:"status"`
	Reason        string                `json:"reason,omitempty"`
	ExpectedTip   string                `json:"expected_tip"`
	Tip           string                `json:"tip,omitempty"`
	TipTree       string                `json:"tip_tree,omitempty"`
	TargetTip     string                `json:"target_tip,omitempty"`
	Conflicts     []IntegrationConflict `json:"conflicts,omitempty"`
	PendingTask   *ExecutionTask        `json:"pending_unit,omitempty"`
	Reopened      bool                  `json:"reopened,omitempty"`
	MergeReportID string                `json:"merge_report_id,omitempty"`
	CreatedAt     time.Time             `json:"created_at"`
	EndedAt       *time.Time            `json:"ended_at,omitempty"`
}

// CorrectionRequest asks to append a correction unit to the finished task
// of an idea whose integration Integration failed (POST
// /ideas/{id}/integrations/{op}/correction). Title and Spec describe the
// unit; Model and Effort are the person's choice and optional: claude-sonnet-5-5
// and medium by default. Fable and the efforts above high are refused.
type CorrectionRequest struct {
	Title  string `json:"title"`
	Spec   string `json:"spec"`
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
}
