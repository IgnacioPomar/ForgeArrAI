package contracts

import (
	"encoding/json"
	"time"
)

// Statuses of the branch of an idea (StoryBranch.Status). A new generation
// is opened when a redesign restarts the plan; the earlier one is
// superseded.
const (
	StoryBranchActive     = "active"
	StoryBranchReady      = "ready"      // finished and checked; waits to be integrated
	StoryBranchIntegrated = "integrated" // merged into its target branch
	StoryBranchSuperseded = "superseded" // replaced by a later generation
	StoryBranchAbandoned  = "abandoned"
	StoryBranchCleaned    = "cleaned" // the branch was removed from the repository
)

// StoryBranch is forge/<slug> of an idea: created from the exact tip of
// Target when the plan is executed, it receives one squash commit per unit.
// Name is the effective name (disambiguated, never renamed afterwards);
// BaseSHA the tip of Target it started from and TipSHA the tip it has now.
type StoryBranch struct {
	ID          string    `json:"id"`
	StoryID     string    `json:"idea_id"`
	ExecutionID string    `json:"task_id,omitempty"`
	Generation  int       `json:"generation"`
	Name        string    `json:"name"`
	Target      string    `json:"target"`
	BaseSHA     string    `json:"base_sha"`
	TipSHA      string    `json:"tip_sha"`
	Status      string    `json:"status"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// Statuses of the branch of a unit (TaskBranch.Status).
const (
	TaskBranchActive    = "active"
	TaskBranchPublished = "published" // squashed into the branch of the idea
	TaskBranchNoChanges = "no_changes"
	TaskBranchDiscarded = "discarded"
	TaskBranchCleaned   = "cleaned"
)

// TaskBranch is the agent_<yyyymmddThhmmss> branch a unit works on, created
// from the published tip of the idea. Once the unit is approved it is
// published as one commit (SquashCommit) and the branch disappears; its
// private tip is kept in PrivateRef until the idea is archived.
type TaskBranch struct {
	ID            string    `json:"id"`
	StoryBranchID string    `json:"idea_branch_id"`
	ExecutionID   string    `json:"task_id"`
	TaskID        string    `json:"unit_id"`
	Name          string    `json:"name"`
	BaseSHA       string    `json:"base_sha"`
	TipSHA        string    `json:"tip_sha,omitempty"`
	SquashCommit  string    `json:"squash_commit,omitempty"`
	PrivateRef    string    `json:"private_ref,omitempty"`
	Status        string    `json:"status"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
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
// merge --no-ff of StoryTip on TargetTip, and publish advances the target to
// exactly that candidate. Revision grows with every change, so a publish
// states the one it saw.
type IntegrationOperation struct {
	ID             string `json:"id"`
	StoryID        string `json:"idea_id"`
	StoryBranchID  string `json:"idea_branch_id"`
	Strategy       string `json:"strategy"`
	Target         string `json:"target"`
	StoryTip       string `json:"idea_tip"`
	TargetTip      string `json:"target_tip"`
	CandidateRef   string `json:"candidate_ref,omitempty"`
	CandidateSHA   string `json:"candidate_sha,omitempty"`
	ResultSHA      string `json:"result_sha,omitempty"` // the candidate, once the target holds it
	Status         string `json:"status"`
	Checkpoint     string `json:"checkpoint,omitempty"`
	Revision       int    `json:"revision"`
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	PublishKey     string `json:"publish_key,omitempty"` // idempotency key of the request that publishes the candidate
	Reason         string `json:"reason,omitempty"`
	MergeReportID  string `json:"merge_report_id,omitempty"`
	// Override is set when a person integrated despite failed checks.
	Override    *IntegrationOverride `json:"override,omitempty"`
	CreatedAt   time.Time            `json:"created_at"`
	UpdatedAt   time.Time            `json:"updated_at"`
	CompletedAt *time.Time           `json:"completed_at,omitempty"`
}

// PublishIntegrationRequest asks to publish the checked candidate of an
// integration operation into its target branch: CandidateSHA must be the
// candidate of the operation and ExpectedRevision the revision the caller
// saw, so that nothing it did not see is published.
type PublishIntegrationRequest struct {
	CandidateSHA     string `json:"candidate_sha"`
	ExpectedRevision int    `json:"expected_revision"`
}

// Operations a merge report describes (MergeReport.Operation).
const (
	MergeOpPublishTask = "publish_unit"
	MergeOpRepair      = "repair"
	MergeOpIntegration = "integration"
	MergeOpCleanup     = "cleanup"
	MergeOpSyncTarget  = "sync_target" // the target brought into the idea before a correction unit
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
	StoryID     string          `json:"idea_id"`
	ExecutionID string          `json:"task_id,omitempty"`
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

// MergeReportVersion is the version of the content of a merge report.
const MergeReportVersion = "merge-report/v1"

// Outcomes of a merge report (MergeReport.Outcome and
// MergeReportContent.Outcome). While the report is provisional the outcome
// says where the operation stands: in_progress while it runs, paused when it
// stopped and waits for a person (a retry resumes the same operation). A
// final report has the outcome the operation ended with.
const (
	MergeOutcomeInProgress = "in_progress"
	MergeOutcomePaused     = "paused"
	MergeOutcomePublished  = "published"  // a squash reached the branch of the idea
	MergeOutcomeIntegrated = "integrated" // the merge reached the target branch
	MergeOutcomeNoChanges  = "no_changes"
	MergeOutcomeCancelled  = "cancelled"
	MergeOutcomeSuperseded = "superseded" // a redesign replaced the work
	MergeOutcomeStale      = "stale"      // a tip moved: the candidate was not published
	MergeOutcomeFailed     = "failed"
	MergeOutcomeSynced     = "synced"    // the target was merged into the branch of the idea
	MergeOutcomeConflicts  = "conflicts" // the merge stopped on conflicts: nothing moved
	MergeOutcomeCleaned    = "cleaned"   // the cleanup of the local copy went through
)

// How a check of the gate of an operation was settled
// (MergeReportCheck.Mode). Only executed and reused can be green; a check
// skipped by urgency never is.
const (
	CheckModeExecuted      = "executed"       // the check ran on the candidate
	CheckModeReused        = "reused"         // evidence of an identical tree and configuration (tree_identical)
	CheckModeSkippedUrgent = "skipped_urgent" // switched off by urgency (urgent_skip)
	CheckModePending       = "pending"        // no current evidence on the candidate
)

// MergeReportContent is the deterministic body of a merge report: it is
// built from the state of the platform only, never from what an agent says.
// TargetModified says whether the target branch of the idea changed (the
// publication of a unit never does) and LocalOnly that the operation is
// local: nothing was pushed or deployed.
type MergeReportContent struct {
	Version     string `json:"version"`
	Operation   string `json:"operation"`
	OperationID string `json:"operation_id"`
	Outcome     string `json:"outcome"`
	Phase       string `json:"phase,omitempty"`
	Reason      string `json:"reason,omitempty"`
	Attempts    int    `json:"attempts,omitempty"`
	StoryID     string `json:"story_id,omitempty"`
	ExecutionID string `json:"execution_id,omitempty"`
	StoryBranch string `json:"story_branch,omitempty"`
	// IntoBranch is the branch of the Task a Subtask was published into: the
	// story did not move (its tips are the same before and after), and the
	// BranchTip* commits are those of IntoBranch.
	IntoBranch     string              `json:"into_branch,omitempty"`
	Target         string              `json:"target,omitempty"`
	TargetModified bool                `json:"target_modified"`
	LocalOnly      bool                `json:"local_only"`
	Task           *MergeReportTask    `json:"task,omitempty"`
	SHAs           MergeReportSHAs     `json:"shas"`
	Checks         []MergeReportCheck  `json:"checks,omitempty"`
	Urgency        *MergeReportUrgency `json:"urgency,omitempty"`
	// Conflicts are the paths the merge of an integration stopped on.
	Conflicts []IntegrationConflict `json:"conflicts,omitempty"`
	// Resolution is how the conflicts were resolved: the attempts of the
	// resolver (model and prompt of each), the decisions of people and what
	// the resolution changed. What the agent said of it (its resolutions
	// and summary) is its account, not verified.
	Resolution *IntegrationResolution `json:"resolution,omitempty"`
	// Cleaned lists what the operation removed from the local copy
	// (worktrees, branches) and Warnings what it left and why, such as the
	// uncommitted changes of a worktree, kept under a hidden ref first.
	// Kept is what a cleanup deliberately left, such as the branch of an
	// idea archived without integrating.
	Cleaned  []string `json:"cleaned,omitempty"`
	Kept     []string `json:"kept,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
	// Comments are what people said about the operation until the report
	// was finalized.
	Comments []IntegrationComment `json:"comments,omitempty"`
	// Override is set when a person integrated despite failed checks.
	Override *IntegrationOverride `json:"override,omitempty"`
}

// IntegrationOverride is the decision of a person to integrate the candidate
// of an operation although checks of its gate failed ("ignorar e integrar").
// The checks stay failed in the evidence and in the merge report: this only
// says who decided, when and why, which checks and what the operation
// reported when it failed.
type IntegrationOverride struct {
	By      string    `json:"by,omitempty"`
	At      time.Time `json:"at"`
	Reason  string    `json:"reason"`
	Checks  []string  `json:"checks,omitempty"`
	Failure string    `json:"failure,omitempty"`
}

// OverrideIntegrationRequest asks to integrate the candidate of a failed
// operation: CandidateSHA must be its candidate and ExpectedRevision the
// revision the caller saw. Reason is required.
type OverrideIntegrationRequest struct {
	CandidateSHA     string `json:"candidate_sha"`
	ExpectedRevision int    `json:"expected_revision"`
	Reason           string `json:"reason"`
	Author           string `json:"author,omitempty"`
	// AcknowledgeFailingTests is required when tests (unit, system or
	// mutation) failed on the candidate: integrating it leaves the target
	// with failing tests, and a correction unit is the better answer.
	AcknowledgeFailingTests bool `json:"acknowledge_failing_tests,omitempty"`
}

// Kinds of comment on an integration operation.
const (
	CommentKindComment        = "comment"
	CommentKindOverrideReason = "override_reason"
)

// IntegrationComment is something a person said about an integration
// operation. It is never edited.
type IntegrationComment struct {
	ID        int64     `json:"id"`
	Author    string    `json:"author,omitempty"`
	Body      string    `json:"body"`
	Kind      string    `json:"kind"`
	CreatedAt time.Time `json:"created_at"`
}

// AddIntegrationCommentRequest adds a comment to an integration
// operation, in any status.
type AddIntegrationCommentRequest struct {
	Author string `json:"author,omitempty"`
	Body   string `json:"body"`
}

// MergeReportTask is the unit a publication or repair is about.
type MergeReportTask struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Branch string `json:"branch,omitempty"` // agent_<timestamp>, removed once published
}

// MergeReportSHAs are the commits of the operation, including the private
// tips that stay under hidden refs until the idea is archived and are not
// ancestors of any branch. StoryTipBefore is the tip of the branch of the
// idea the operation started from and StoryTipAfter the one it left (the same
// when it changed nothing). Candidate is the squash (or the merge) prepared
// and Commit the one that reached the branch. A Subtask goes into the
// branch of its Task (MergeReportContent.IntoBranch): the story keeps its tip
// and BranchTipBefore and BranchTipAfter are those of that branch. An integration also has the
// tip of the target its candidate was merged on (TargetTipBefore), the one
// it left once published (TargetTipAfter) and the merge base of the idea
// and the target.
type MergeReportSHAs struct {
	StoryBase       string `json:"story_base,omitempty"`
	StoryTipBefore  string `json:"story_tip_before,omitempty"`
	StoryTipAfter   string `json:"story_tip_after,omitempty"`
	BranchTipBefore string `json:"branch_tip_before,omitempty"`
	BranchTipAfter  string `json:"branch_tip_after,omitempty"`
	SourceTip       string `json:"source_tip,omitempty"` // private tip of the unit
	PrivateRef      string `json:"private_ref,omitempty"`
	TargetTipBefore string `json:"target_tip_before,omitempty"`
	TargetTipAfter  string `json:"target_tip_after,omitempty"`
	MergeBase       string `json:"merge_base,omitempty"`
	Candidate       string `json:"candidate,omitempty"`
	CandidateTree   string `json:"candidate_tree,omitempty"`
	Commit          string `json:"commit,omitempty"`
}

// MergeReportCheck is how one check demanded by the gate of the operation
// was settled on the candidate: Status is the evidence (CheckPassed,
// CheckFailed, CheckSkipped, CheckPending...), Mode how it got there. Tree
// and ConfigHash are those of the evidence, so a reuse can be verified;
// SourceCommit is the commit whose evidence was reused.
type MergeReportCheck struct {
	ID           string `json:"id"`
	Type         string `json:"type"`
	Scope        string `json:"scope"`
	Status       string `json:"status"`
	Mode         string `json:"mode"`
	Commit       string `json:"commit,omitempty"`
	Tree         string `json:"tree,omitempty"`
	ConfigHash   string `json:"config_hash,omitempty"`
	SourceCommit string `json:"source_commit,omitempty"`
	Detail       string `json:"detail,omitempty"`
}

// MergeReportUrgency says that the urgent skip of the publish_unit checks is
// on for the task, and who switched it on and when. A report with checks
// skipped by urgency is never presented as green.
type MergeReportUrgency struct {
	Enabled bool       `json:"enabled"`
	By      string     `json:"by,omitempty"`
	At      *time.Time `json:"at,omitempty"`
}

// States of the cleanup of the local copy of an archived idea
// (CleanupState.State).
const (
	CleanupPending = "pending"
	CleanupDone    = "done"
	CleanupFailed  = "failed"
)

// CleanupState is how the cleanup of an archived idea stands. It is
// idempotent: repeating it changes nothing once it is done. OperationID is
// the latest cleanup queued (also the id of its work item), on RunnerID;
// while it is pending without one, Error says what it waits for.
// MergeReportID is the report of that cleanup.
type CleanupState struct {
	StoryID       string    `json:"idea_id"`
	State         string    `json:"state"`
	Error         string    `json:"error,omitempty"`
	OperationID   string    `json:"operation_id,omitempty"`
	RunnerID      string    `json:"runner_id,omitempty"`
	MergeReportID string    `json:"merge_report_id,omitempty"`
	UpdatedAt     time.Time `json:"updated_at"`
}
