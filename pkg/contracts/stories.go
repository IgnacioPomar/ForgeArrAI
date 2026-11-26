package contracts

import (
	"encoding/json"
	"time"
)

// Idea statuses. The status describes the plan loop; an active run (plan or
// review) is reported separately in StoryView.ActiveRun.
const (
	StoryDraft           = "DRAFT"
	StoryPlanning        = "PLANNING"
	StoryAwaitingAnswers = "AWAITING_ANSWERS"
	StoryPlanReady       = "PLAN_READY"
	StoryRoundLimit      = "ROUND_LIMIT" // needs_answers at the round limit
	StoryFailed          = "FAILED"      // the last planner round failed
	StoryApproved        = "APPROVED"
	StoryCancelled       = "CANCELLED" // dropped by the user; terminal

	// Implementation of the approved plan (see the state machine in planning).
	StoryImplementing         = "IMPLEMENTING"
	StoryPaused               = "PAUSED"    // its task waits for a person (TaskView.Pause)
	StoryDelivered            = "DELIVERED" // delivered on a branch; archived automatically
	StoryImplementationFailed = "IMPLEMENTATION_FAILED"

	// States of the lifecycle with a branch per idea (LifecycleStoryBranchV1).
	// The development state and the integration state are kept apart: a
	// failed integration attempt leaves the idea READY_TO_INTEGRATE.
	StoryReadyToIntegrate = "READY_TO_INTEGRATE" // finished and checked on forge/<idea>; not yet in its target branch
	StoryIntegrating      = "INTEGRATING"        // an integration operation is running
	StoryIntegrated       = "INTEGRATED"         // merged into its target branch; archived automatically
)

// Outcomes of an implementation report.
const (
	ReportDelivered = "delivered"
	ReportFailed    = "failed"
)

// Run statuses.
const (
	RunQueued    = "queued"
	RunRunning   = "running"
	RunSucceeded = "succeeded"
	RunFailed    = "failed"
	RunCancelled = "cancelled"
)

// Question statuses, derived from rounds and answers.
const (
	QuestionOpen     = "open"
	QuestionAnswered = "answered"
	QuestionAssumed  = "assumed" // a round started without an answer
	QuestionObsolete = "obsolete"
)

// Finding triage decisions.
const (
	TriagePending       = "pending"
	TriageAccepted      = "accepted"
	TriageRejected      = "rejected"
	TriageSentToPlanner = "sent_to_planner"
)

type CreateStoryRequest struct {
	Title       string `json:"title"`
	Body        string `json:"body_md"`
	SpaceID     string `json:"space_id,omitempty"` // notebook of the idea; empty: Personal
	RepoPath    string `json:"repo_path,omitempty"`
	Branch      string `json:"branch,omitempty"`
	Model       string `json:"model,omitempty"`
	ReviewModel string `json:"review_model,omitempty"`
	RoundMode   string `json:"round_mode,omitempty"`
	MaxRounds   int    `json:"max_rounds,omitempty"`
}

// UpdateStoryRequest changes the settings used by the next runs.
type UpdateStoryRequest struct {
	Title       *string `json:"title,omitempty"`
	SpaceID     *string `json:"space_id,omitempty"` // moves the idea to another notebook
	Model       *string `json:"model,omitempty"`
	ReviewModel *string `json:"review_model,omitempty"`
	RoundMode   *string `json:"round_mode,omitempty"`
	MaxRounds   *int    `json:"max_rounds,omitempty"`
}

type NewStoryVersionRequest struct {
	Body string `json:"body_md"`
}

// StartRoundRequest starts the next planner round. Empty fields use the
// idea settings.
type StartRoundRequest struct {
	Model string `json:"model,omitempty"`
	Mode  string `json:"mode,omitempty"`
}

type AnswerInput struct {
	QuestionID string   `json:"question_id"`
	Selected   []string `json:"selected,omitempty"`
	FreeText   string   `json:"free_text,omitempty"`
}

// AnswersRequest answers questions asked in Round (the latest plan round).
type AnswersRequest struct {
	Round          int           `json:"round"`
	Answers        []AnswerInput `json:"answers"`
	Notes          []string      `json:"notes,omitempty"` // questions or change requests added on their own
	StartNextRound bool          `json:"start_next_round,omitempty"`
}

type PlanVersionRequest struct {
	PlanVersion int `json:"plan_version"`
}

type StartReviewRequest struct {
	PlanVersion int    `json:"plan_version"`
	Model       string `json:"model,omitempty"`
}

// ExecuteRequest starts the implementation of the approved plan. Model is the
// agent model; it must be one an online runner can run.
type ExecuteRequest struct {
	// ResumeFailedItem identifies the exact failed execution to recover.
	ResumeFailedItem string `json:"resume_failed_item,omitempty"`
	Model            string `json:"model"`
	// UrgentSkipPublishChecks starts the task with the checks of the
	// publish_unit gate switched off (only in LifecycleStoryBranchV1).
	UrgentSkipPublishChecks bool `json:"urgent_skip_publish_checks,omitempty"`
	// AcceptBaseChange starts from the current tip of the base even if it is
	// not the commit the plan was written against.
	AcceptBaseChange bool `json:"accept_base_change,omitempty"`
}

type TriageRequest struct {
	Decision string `json:"decision"`
	Note     string `json:"note,omitempty"`
}

type StorySummary struct {
	ID           string      `json:"id"`
	Title        string      `json:"title"`
	Status       string      `json:"status"`
	StatusReason string      `json:"status_reason,omitempty"`
	Round        int         `json:"round"`
	MaxRounds    int         `json:"max_rounds"`
	Model        string      `json:"model"`
	RepoPath     string      `json:"repo_path,omitempty"`
	SpaceID      string      `json:"space_id"`
	ActiveRun    *RunSummary `json:"active_run,omitempty"`
	TotalCostUSD float64     `json:"total_cost_usd"`
	// ArchivedAt hides the idea from the default list; it does not change
	// the status. Archived is ArchivedAt != nil.
	ArchivedAt *time.Time `json:"archived_at,omitempty"`
	Archived   bool       `json:"archived"`
	// LastRunID is the latest implementation run.
	LastRunID string    `json:"last_run_id,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type StoryView struct {
	StorySummary
	Branch              string     `json:"branch,omitempty"`
	BaseCommit          string     `json:"base_commit,omitempty"`
	BranchHead          string     `json:"branch_head,omitempty"`
	Stale               bool       `json:"stale"` // the branch moved past the base commit
	ReviewModel         string     `json:"review_model,omitempty"`
	RoundMode           string     `json:"round_mode"`
	SessionID           string     `json:"session_id,omitempty"`
	CurrentVersion      int        `json:"current_version"`
	ApprovedPlanVersion *int       `json:"approved_plan_version,omitempty"`
	ApprovedAt          *time.Time `json:"approved_at,omitempty"`
	// ExecutionID is the development task implementing the approved plan.
	ExecutionID    string `json:"execution_task_id,omitempty"`
	ExecutionModel string `json:"execution_model,omitempty"`
	// Cleanup is how the cleanup of the local copy of the idea stands,
	// once it was archived.
	Cleanup *CleanupState `json:"cleanup,omitempty"`

	Versions  []StoryVersionView `json:"versions"`
	Plans     []PlanVersionView  `json:"plans"`
	Questions []QuestionView     `json:"questions"`
	Notes     []NoteView         `json:"notes"`
	Runs      []RunSummary       `json:"runs"`
	Reviews   []ReviewView       `json:"reviews"`
}

type StoryVersionView struct {
	Version   int       `json:"version"`
	Body      string    `json:"body_md"`
	CreatedAt time.Time `json:"created_at"`
}

type PlanVersionView struct {
	Version        int      `json:"version"`
	RunID          string   `json:"run_id"`
	StoryVersion   int      `json:"idea_version"`
	Status         string   `json:"status"`
	ForcedReady    bool     `json:"forced_ready"`
	Summary        string   `json:"summary"`
	PlanMarkdown   string   `json:"plan_md"`
	Assumptions    []string `json:"assumptions"`
	ProposedTitle  string   `json:"proposed_title"`
	ProposedBranch string   `json:"proposed_branch"` // slug, without the forge/ prefix
	ProposedRisk   string   `json:"proposed_risk,omitempty"`
	// Units of development of the plan and parts proposed as separate ideas.
	Tasks            []PlanTask        `json:"units"`
	SplitSuggestions []SplitSuggestion `json:"split_suggestions"`
	CreatedAt        time.Time         `json:"created_at"`
	// BaseCommit is the commit of the code the plan was written against.
	// BaseChanged says the base moved since the previous plan version.
	BaseCommit  string `json:"base_commit,omitempty"`
	BaseChanged bool   `json:"base_changed,omitempty"`
}

type QuestionView struct {
	ID            string           `json:"id"`
	Round         int              `json:"round"` // last round that asked it
	FirstRound    int              `json:"first_round"`
	Text          string           `json:"text"`
	Why           string           `json:"why"`
	Options       []QuestionOption `json:"options"`
	Recommended   string           `json:"recommended,omitempty"`
	AllowFreeText bool             `json:"allow_free_text"`
	MultiSelect   bool             `json:"multi_select"`
	Blocking      bool             `json:"blocking"`
	Status        string           `json:"status"`
	Answer        *AnswerView      `json:"answer,omitempty"`
}

type AnswerView struct {
	Round       int       `json:"round"`
	Selected    []string  `json:"selected"`
	FreeText    string    `json:"free_text,omitempty"`
	Assumed     bool      `json:"assumed"`
	UsedInRound *int      `json:"used_in_round,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

type RunSummary struct {
	ID              string     `json:"id"`
	StoryID         string     `json:"idea_id"`
	Kind            string     `json:"kind"`
	ExecutionID     string     `json:"task_id,omitempty"` // implementation runs
	Round           int        `json:"round"`
	Status          string     `json:"status"`
	Provider        string     `json:"provider"`
	Model           string     `json:"model"`
	Mode            string     `json:"mode,omitempty"`
	ModeUsed        string     `json:"mode_used,omitempty"`
	Fallback        string     `json:"fallback,omitempty"`
	StoryVersion    int        `json:"idea_version"`
	PlanVersion     *int       `json:"plan_version,omitempty"`
	RunnerID        string     `json:"runner_id,omitempty"`
	Attempt         int        `json:"attempt"`
	CancelRequested bool       `json:"cancel_requested,omitempty"`
	CostUSD         *float64   `json:"cost_usd,omitempty"`
	DurationMS      *int64     `json:"duration_ms,omitempty"`
	NumTurns        *int       `json:"num_turns,omitempty"`
	ModelsUsed      []string   `json:"models_used,omitempty"`
	ErrorKind       string     `json:"error_kind,omitempty"`
	Message         string     `json:"message,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	StartedAt       *time.Time `json:"started_at,omitempty"`
	EndedAt         *time.Time `json:"ended_at,omitempty"`
}

type PromptView struct {
	Name    string `json:"name"`
	SHA256  string `json:"sha256"`
	Content string `json:"content"`
}

// RunDetail is everything stored about a run for later analysis.
type RunDetail struct {
	RunSummary
	SessionID  string          `json:"session_id,omitempty"`
	BaseCommit string          `json:"base_commit,omitempty"`
	BranchHead string          `json:"branch_head,omitempty"`
	Prompt     PromptView      `json:"prompt"`
	Schema     PromptView      `json:"schema"`
	Input      json.RawMessage `json:"input"`
	Output     json.RawMessage `json:"output,omitempty"`
	Usage      json.RawMessage `json:"usage,omitempty"`
	ModelUsage json.RawMessage `json:"model_usage,omitempty"`
	Subagents  json.RawMessage `json:"subagents,omitempty"`
	// Implementation is set on implementation runs.
	Implementation *ImplementationResult `json:"implementation,omitempty"`
}

type ReviewView struct {
	ID          string    `json:"id,omitempty"`
	PlanVersion int       `json:"plan_version"`
	RunID       string    `json:"run_id"`
	RunStatus   string    `json:"run_status"`
	Model       string    `json:"model,omitempty"`
	Summary     string    `json:"summary,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	// Source is "policy" for the findings of the selection policy on the
	// units of a plan version (its run is the planner round).
	Source   string        `json:"source,omitempty"`
	Findings []FindingView `json:"findings"`
}

type FindingView struct {
	ID          string     `json:"id"`
	Key         string     `json:"key"`
	Severity    string     `json:"severity"`
	PlanSection string     `json:"plan_section"`
	Title       string     `json:"title"`
	Detail      string     `json:"detail"`
	Suggestion  string     `json:"suggestion"`
	Triage      string     `json:"triage"`
	TriageNote  string     `json:"triage_note,omitempty"`
	TriagedAt   *time.Time `json:"triaged_at,omitempty"`
	SentInRound *int       `json:"sent_in_round,omitempty"`
}

type RunEventView struct {
	ID      int64     `json:"id"`
	Attempt int       `json:"attempt"`
	Seq     int       `json:"seq"`
	Time    time.Time `json:"ts"`
	Stream  string    `json:"stream"`
	Line    string    `json:"line"`
	// WorkItemID is the step (work item) that published the line: a task run
	// has lines of its implement, test and fix steps.
	WorkItemID string `json:"work_item_id"`
	// StepAttemptID is the attempt of the step of a task the line belongs
	// to (zero: the line was published without one).
	StepAttemptID int64 `json:"step_attempt_id,omitempty"`
}

type RunEventsPage struct {
	Events []RunEventView `json:"events"`
	// Next is the cursor for the following page (the last id returned).
	Next int64 `json:"next"`
	Done bool  `json:"done"` // the run ended: no more events will come
}

type PlanningConfigView struct {
	PlanModels   []string `json:"plan_models"`
	DefaultModel string   `json:"default_model"`
	ReviewModels []string `json:"review_models"`
	// PlanModelsAvailable and ReviewModelsAvailable are the allowed models
	// that some online runner can run now.
	PlanModelsAvailable      []string `json:"plan_models_available"`
	ReviewModelsAvailable    []string `json:"review_models_available"`
	ImplementModelsAvailable []string `json:"implement_models_available"`
	DefaultReviewModel       string   `json:"default_review_model"`
	DefaultMaxRounds         int      `json:"default_max_rounds"`
	DefaultRoundMode         string   `json:"default_round_mode"`
	AuthRequired             bool     `json:"auth_required"`
	// ElaborateModels are the models allowed to elaborate a story, per tool
	// (claude, codex); "" is the CLI default. ElaborateModelsAvailable are
	// those some online runner can run now, and DefaultElaborateModels the
	// model a conversation starts with per tool.
	ElaborateModels          map[string][]string `json:"elaborate_models"`
	ElaborateModelsAvailable map[string][]string `json:"elaborate_models_available"`
	DefaultElaborateModels   map[string]string   `json:"default_elaborate_models"`
}

type RunnerView struct {
	ID           string      `json:"id"`
	Capabilities []string    `json:"capabilities"`
	Agents       []AgentInfo `json:"agents"`
	LastSeenAt   time.Time   `json:"last_seen_at"`
	Online       bool        `json:"online"`
}

// ImplementationResult is what an implementation run produced: the branch
// and commit delivered, the error if it failed, and its report.
type ImplementationResult struct {
	Branch          string `json:"branch,omitempty"`
	Commit          string `json:"commit,omitempty"`
	ExecutionStatus string `json:"task_status,omitempty"`
	Error           string `json:"error,omitempty"`
	ReportID        string `json:"report_id,omitempty"`
	// Integration is how the result was integrated into the base branch of
	// the runner repository, when the task had that step.
	Integration *IntegrateOutput `json:"integration,omitempty"`
}

// RunListItem is a run in the list of every run.
type RunListItem struct {
	RunSummary
	StoryTitle string `json:"idea_title"`
}

// ImplementationReportView is the report of one implementation run.
type ImplementationReportView struct {
	ID      string `json:"id"`
	StoryID string `json:"idea_id"`
	RunID   string `json:"run_id"`
	Outcome string `json:"outcome"` // delivered | failed
	// TaskID is set on the report of a Task with Subtasks; empty on the final report of a run.
	TaskID    string    `json:"task_id,omitempty"`
	ContentMD string    `json:"content_md"`
	CreatedAt time.Time `json:"created_at"`
}

// StoryFilter selects the ideas of a list. Archived ideas are left out unless
// IncludeArchived; empty Statuses keeps every status.
type StoryFilter struct {
	IncludeArchived bool
	Statuses        []string
}

// StoryPage is one page of a list of ideas; Total counts every match.
type StoryPage struct {
	Items []StorySummary `json:"items"`
	Total int            `json:"total"`
}

// NoteView is a note the user added on their own after plan round Round.
// Notes are immutable; UsedInRound is the round that first got it.
type NoteView struct {
	ID          int64     `json:"id"`
	Round       int       `json:"round"`
	Text        string    `json:"text"`
	UsedInRound *int      `json:"used_in_round,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

// StepAttemptView identifies one attempt of a step of a task: the lease of a
// work item. Its transcript is read by id, never by the text of the id of the
// work item.
type StepAttemptView struct {
	ID          int64  `json:"id"`
	RunID       string `json:"run_id"`
	ExecutionID string `json:"task_id"`
	// TaskID is empty for the final stage and for steps outside any unit.
	TaskID string `json:"unit_id,omitempty"`
	StepID string `json:"step_id"`
	// OperationID is the integration operation the step belongs to, if any.
	OperationID string `json:"operation_id,omitempty"`
	WorkItemID  string `json:"work_item_id"`
	// LeaseAttempt is the attempt of the work item; Number the ordinal of the
	// attempt among those of the same step of the same unit (from 1).
	LeaseAttempt int        `json:"lease_attempt"`
	Number       int        `json:"number"`
	StartedAt    time.Time  `json:"started_at"`
	EndedAt      *time.Time `json:"ended_at,omitempty"`
}

// States of a step in the progress of an idea (ProgressStepView.Status).
const (
	ProgressPending = "pending"
	ProgressRunning = "running"
	ProgressDone    = "done"
	ProgressFailed  = "failed"
	ProgressSkipped = "skipped"
	ProgressWaiting = "waiting" // the task waits for a person on this step
)

// What asks for attention at the current point (ProgressCurrent.Attention).
const (
	AttentionNone   = "none"
	AttentionPaused = "paused"
	AttentionFailed = "failed"
)

// Where the current point of an idea is (ProgressCurrent.Stage).
const (
	ProgressStageTask        = "unit"
	ProgressStageFinal       = "final"
	ProgressStageIntegration = "integration"
)

// StoryProgressView is how far the development of an idea is: the tasks in
// order with every step of the flow, the attempts of each step, the final
// stage, the integration and the point that is current. It is built from the
// structured records of the task, never from the text of work item ids.
type StoryProgressView struct {
	StoryID string `json:"idea_id"`
	// ExecutionID is the execution task (the execution of the idea); empty before
	// the idea is executed.
	ExecutionID string `json:"task_id,omitempty"`
	// HasExecutions is false when the plan has no units.
	HasExecutions bool                    `json:"has_tasks"`
	Flow          ProgressFlow            `json:"flow"`
	Executions    []ProgressExecutionView `json:"tasks"`
	// Parents are the Tasks split into Subtasks, in order: the leaves of
	// Executions with their ParentTaskID are their Subtasks.
	Parents     []ProgressParentView `json:"parents,omitempty"`
	Final       *ProgressStageView   `json:"final,omitempty"`
	Summary     ProgressSummary      `json:"summary"`
	Current     *ProgressCurrent     `json:"current,omitempty"`
	Integration *ProgressIntegration `json:"integration,omitempty"`
}

// ProgressFlow is the flow of the idea: the one pinned in the execution task
// (Pinned), or, before it runs, the one that would run it. It is empty when
// neither exists.
type ProgressFlow struct {
	FlowID  string `json:"flow_id,omitempty"`
	Name    string `json:"name,omitempty"`
	Version int    `json:"version,omitempty"`
	Pinned  bool   `json:"pinned"`
}

// ProgressSummary counts the tasks done out of the total.
type ProgressSummary struct {
	Done  int `json:"done"`
	Total int `json:"total"`
}

// ProgressExecutionView is a task (a unit of the plan) with all its steps. Status
// is the status of the unit of the execution task, or pending before it runs.
type ProgressExecutionView struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// ParentTaskID is the Task this leaf is a Subtask of; empty for a Task
	// without Subtasks.
	ParentTaskID string `json:"parent_task_id,omitempty"`
	Model        string `json:"model,omitempty"`
	Effort       string `json:"effort,omitempty"`
	Commit       string `json:"commit,omitempty"`
	Status       string `json:"status"`
	Current      bool   `json:"current"`
	// Round is the correction round of the unit.
	Round int `json:"round,omitempty"`
	// Selection, Legacy and Budget are those of the unit in the execution
	// task; absent before it runs.
	Selection *SelectionSnapshot `json:"selection,omitempty"`
	Legacy    bool               `json:"legacy,omitempty"`
	Budget    *TaskBudgetView    `json:"budget,omitempty"`
	Steps     []ProgressStepView `json:"steps"`
}

// ProgressStageView is a block of steps outside the tasks: the final stage
// or the steps of an integration operation.
type ProgressStageView struct {
	Status string             `json:"status"`
	Steps  []ProgressStepView `json:"steps"`
}

// ProgressStepView is a step with the attempts made on it, oldest first.
// HasTranscript says some attempt has transcript lines.
type ProgressStepView struct {
	ID            string            `json:"id"`
	Kind          string            `json:"kind,omitempty"`
	Status        string            `json:"status"`
	Attempts      []StepAttemptView `json:"attempts"`
	HasTranscript bool              `json:"has_transcript"`
}

// ProgressCurrent is the point the development is at: the step (and its
// latest attempt, 0 when it has none) that runs, waits for a person or
// failed. ExecutionID is empty outside the unit stage.
type ProgressCurrent struct {
	Stage       string `json:"stage"`
	ExecutionID string `json:"task_id,omitempty"`
	StepID      string `json:"step_id"`
	AttemptID   int64  `json:"attempt_id,omitempty"`
	Attention   string `json:"attention"`
}

// ProgressIntegration is the integration operation shown: the one in flight
// or else the latest. Its steps are never tasks.
type ProgressIntegration struct {
	OperationID string             `json:"operation_id"`
	Status      string             `json:"status"`
	Steps       []ProgressStepView `json:"steps"`
}

// ProgressParentView is a Task split into Subtasks in the progress of a story.
// Status is that of its branch and merge (ParentTask* of the execution) once
// the execution knows it, and pending or open, from its Subtasks, before;
// Branch and MergeCommit are those of the execution.
type ProgressParentView struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Status      string `json:"status"`
	Branch      string `json:"branch,omitempty"`
	MergeCommit string `json:"merge_commit,omitempty"`
}
