package contracts

import (
	"encoding/json"
	"time"
)

// Statuses of the branch of an idea (IdeaBranch.Status). A new generation
// is opened when a redesign restarts the plan; the earlier one is
// superseded.
const (
	IdeaBranchActive     = "active"
	IdeaBranchReady      = "ready"      // finished and checked; waits to be integrated
	IdeaBranchIntegrated = "integrated" // merged into its target branch
	IdeaBranchSuperseded = "superseded" // replaced by a later generation
	IdeaBranchAbandoned  = "abandoned"
	IdeaBranchCleaned    = "cleaned" // the branch was removed from the repository
)

// IdeaBranch is forge/<slug> of an idea: created from the exact tip of
// Target when the plan is executed, it receives one squash commit per unit.
// Name is the effective name (disambiguated, never renamed afterwards);
// BaseSHA the tip of Target it started from and TipSHA the tip it has now.
type IdeaBranch struct {
	ID         string    `json:"id"`
	IdeaID     string    `json:"idea_id"`
	TaskID     string    `json:"task_id,omitempty"`
	Generation int       `json:"generation"`
	Name       string    `json:"name"`
	Target     string    `json:"target"`
	BaseSHA    string    `json:"base_sha"`
	TipSHA     string    `json:"tip_sha"`
	Status     string    `json:"status"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// Statuses of the branch of a unit (UnitBranch.Status).
const (
	UnitBranchActive    = "active"
	UnitBranchPublished = "published" // squashed into the branch of the idea
	UnitBranchNoChanges = "no_changes"
	UnitBranchDiscarded = "discarded"
	UnitBranchCleaned   = "cleaned"
)

// UnitBranch is the agent_<yyyymmddThhmmss> branch a unit works on, created
// from the published tip of the idea. Once the unit is approved it is
// published as one commit (SquashCommit) and the branch disappears; its
// private tip is kept in PrivateRef until the idea is archived.
type UnitBranch struct {
	ID           string    `json:"id"`
	IdeaBranchID string    `json:"idea_branch_id"`
	TaskID       string    `json:"task_id"`
	UnitID       string    `json:"unit_id"`
	Name         string    `json:"name"`
	BaseSHA      string    `json:"base_sha"`
	TipSHA       string    `json:"tip_sha,omitempty"`
	SquashCommit string    `json:"squash_commit,omitempty"`
	PrivateRef   string    `json:"private_ref,omitempty"`
	Status       string    `json:"status"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// Integration strategies. Only a merge with a merge commit exists: the
// first parent is the target, the second the idea.
const IntegrationStrategyMergeNoFF = "merge_no_ff"

// Statuses of an integration operation (IntegrationOperation.Status).
const (
	IntegrationOpPreparing  = "preparing"  // the candidate is being created
	IntegrationOpResolving  = "resolving"  // an agent resolves the conflicts
	IntegrationOpReady      = "ready"      // candidate checked; waits for publish
	IntegrationOpPublishing = "publishing" // the target is advancing to the candidate
	IntegrationOpIntegrated = "integrated"
	IntegrationOpNoChanges  = "no_changes" // the idea adds nothing to the target
	IntegrationOpStale      = "stale"      // a tip moved: the candidate must be regenerated
	IntegrationOpCancelled  = "cancelled"
	IntegrationOpFailed     = "failed"
)

// Checkpoints of an integration operation, in order; recovery resumes from
// the last one reached (IntegrationOperation.Checkpoint).
const (
	CheckpointCandidateCreated = "candidate_created"
	CheckpointChecked          = "checked"
	CheckpointRefAdvanced      = "ref_advanced"
	CheckpointCompleted        = "completed"
)

// IntegrationOperation is one attempt to integrate an idea into its target
// branch: Prepare creates the candidate forge/integrations/<ID> with the
// merge --no-ff of IdeaTip on TargetTip, and publish advances the target to
// exactly that candidate. Revision grows with every change, so a publish
// states the one it saw.
type IntegrationOperation struct {
	ID             string     `json:"id"`
	IdeaID         string     `json:"idea_id"`
	IdeaBranchID   string     `json:"idea_branch_id"`
	Strategy       string     `json:"strategy"`
	Target         string     `json:"target"`
	IdeaTip        string     `json:"idea_tip"`
	TargetTip      string     `json:"target_tip"`
	CandidateRef   string     `json:"candidate_ref,omitempty"`
	CandidateSHA   string     `json:"candidate_sha,omitempty"`
	ResultSHA      string     `json:"result_sha,omitempty"` // tip of the target after publishing
	Status         string     `json:"status"`
	Checkpoint     string     `json:"checkpoint,omitempty"`
	Revision       int        `json:"revision"`
	IdempotencyKey string     `json:"idempotency_key,omitempty"`
	Reason         string     `json:"reason,omitempty"`
	MergeReportID  string     `json:"merge_report_id,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
	CompletedAt    *time.Time `json:"completed_at,omitempty"`
}

// Operations a merge report describes (MergeReport.Operation).
const (
	MergeOpPublishUnit = "publish_unit"
	MergeOpRepair      = "repair"
	MergeOpIntegration = "integration"
	MergeOpCleanup     = "cleanup"
)

// Statuses of a merge report: provisional while the operation runs, final
// and immutable once it ended, whatever its outcome.
const (
	MergeReportProvisional = "provisional"
	MergeReportFinal       = "final"
)

// MergeReport is the record of one operation on the branches of an idea
// (squash, repair, integration or cleanup), including those that failed,
// were cancelled, went stale or changed nothing. Content is the
// deterministic body (whether the target changed, SHAs, the result of every
// check: run, reused by identical tree or skipped by urgency); Narrative is
// the explanation of an agent, marked as such. ReportID links it to the
// implementation report of the run.
type MergeReport struct {
	ID          string          `json:"id"`
	IdeaID      string          `json:"idea_id"`
	TaskID      string          `json:"task_id,omitempty"`
	Operation   string          `json:"operation"`
	OperationID string          `json:"operation_id"`
	Status      string          `json:"status"`
	Outcome     string          `json:"outcome,omitempty"`
	ReportID    string          `json:"report_id,omitempty"`
	Content     json.RawMessage `json:"content"`
	ContentMD   string          `json:"content_md"`
	Narrative   string          `json:"narrative,omitempty"`
	CreatedAt   time.Time       `json:"created_at"`
	FinalizedAt *time.Time      `json:"finalized_at,omitempty"`
}

// States of the cleanup of the local copy of an archived idea
// (CleanupState.State).
const (
	CleanupPending = "pending"
	CleanupDone    = "done"
	CleanupFailed  = "failed"
)

// CleanupState is how the cleanup of an archived idea stands. It is
// idempotent: repeating it changes nothing once it is done.
type CleanupState struct {
	IdeaID    string    `json:"idea_id"`
	State     string    `json:"state"`
	Error     string    `json:"error,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}
