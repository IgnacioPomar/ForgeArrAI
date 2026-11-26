package contracts

import (
	"encoding/json"
	"time"
)

// CreateExecutionRequest creates a development task: implement Spec in RepoPath
// (or in the runner repository whose origin is RepoURL), run TestCommand on
// each delivered commit and correct up to MaxCorrections times. Without Spec
// the task only runs TestCommand on BaseRef. With Integrate, the final commit
// is integrated into BaseRef in the runner repository before the task ends.
type CreateExecutionRequest struct {
	RepoPath string `json:"repo_path"`
	RepoURL  string `json:"repo_url,omitempty"` // origin of the runner repository when RepoPath is empty
	BaseRef  string `json:"base_ref,omitempty"` // default HEAD
	Spec     string `json:"spec,omitempty"`
	// StorySummary is the title and goal of the story: all the agent of a
	// task gets of the plan besides its own .md (Tasks[].Spec).
	StorySummary   string   `json:"story_summary,omitempty"`
	AgentType      string   `json:"agent_type,omitempty"`   // default implementer
	TestCommand    []string `json:"test_command,omitempty"` // empty: deliver without running tests
	TestDir        string   `json:"test_dir,omitempty"`
	Evaluator      string   `json:"evaluator,omitempty"` // default exit-code
	TimeoutSeconds int      `json:"timeout_seconds,omitempty"`
	MaxCorrections *int     `json:"max_corrections,omitempty"` // default 3
	Model          string   `json:"model,omitempty"`           // agent model; "" is the CLI default
	StoryID        string   `json:"story_id,omitempty"`        // idea whose approved plan is the Spec
	// ContextRepos are passed to the agent as additional context.
	ContextRepos []ContextRepo `json:"context_repos,omitempty"`
	// Integrate adds the integrate step before the final status.
	Integrate bool `json:"integrate,omitempty"`
	// Branch is the working branch; empty = forge/<id>.
	Branch string `json:"branch,omitempty"`
	// Units split Spec into units of development, implemented in order on
	// the same branch, one commit each, each with its own model and effort.
	// Empty: a single implicit unit with Model (the behaviour before units).
	Tasks []ExecutionTask `json:"tasks,omitempty"`
	// Flow is the flow the task runs, pinned when it is created. Without it
	// the task runs the built-in flow of the request: implement, TestCommand
	// with up to MaxCorrections corrections, and Integrate.
	Flow *FlowRef `json:"flow,omitempty"`
	// Risk of the task (low|medium|high) for "risk:" conditions; empty is
	// unknown.
	Risk string `json:"risk,omitempty"`
	// Lifecycle fixes how the task delivers its work (see Lifecycle*);
	// empty is LifecycleLegacyIntegrate (EffectiveLifecycle).
	Lifecycle string `json:"lifecycle,omitempty"`
	// StoryExpectedBase is the commit the plan of the idea was written against
	// (LifecycleStoryBranchV1): the branch of the idea is only created from it.
	StoryExpectedBase string `json:"story_expected_base,omitempty"`
	// UrgentSkipPublishChecks starts the task with the checks of the
	// publish_unit gate switched off by urgency (see ExecutionView).
	UrgentSkipPublishChecks bool `json:"urgent_skip_publish_checks,omitempty"`
	// UrgentSkipBy is who switched the checks off at creation.
	UrgentSkipBy string `json:"urgent_skip_by,omitempty"`
	// StoryBranchID is the id of the StoryBranch the server reserved for the
	// task; Branch is the name reserved in it (LifecycleStoryBranchV1).
	StoryBranchID string `json:"story_branch_id,omitempty"`
	// ConflictResolver is the agent that resolves the conflicts of the
	// integration of the idea (RoleConflictResolver), with the model and
	// prompt fixed when the task is created. nil: the default of the
	// circuit, with the built-in prompt of the runner.
	ConflictResolver *AgentRole `json:"conflict_resolver,omitempty"`
	// TaskReporter is the agent that writes the report of a Task split into
	// Subtasks (RoleTaskReporter), with the model and skill fixed when the
	// execution is created. nil: the default of the circuit.
	TaskReporter *AgentRole `json:"task_reporter,omitempty"`
	// StoryContext are the notes of the user on the story and the questions
	// answered while it was planned: part of the instructions of every Task.
	StoryContext *StoryContext `json:"story_context,omitempty"`
	// InheritedContext is what people said while the execution this one
	// replaces ran (a redesign accepted with restart).
	InheritedContext *StoryContext `json:"inherited_context,omitempty"`
}

// Lifecycles of a task. The lifecycle is fixed when the task is created and
// never changes: it decides whether the task integrates its own result into
// the base branch (legacy) or publishes its units on a branch of the idea,
// which a person integrates apart.
const (
	// LifecycleLegacyIntegrate is the integration of the final commit into
	// the base branch by the task itself. Tasks restored without the field
	// have it.
	LifecycleLegacyIntegrate = "legacy_integrate"
	// LifecycleStoryBranchV1: every unit is squashed into one commit on
	// forge/<idea>, and the idea is integrated into its target branch by
	// an explicit merge --no-ff.
	LifecycleStoryBranchV1 = "story_branch_v1"
)

// EffectiveLifecycle is the lifecycle of a task that records l (under the name
// it has now, whichever it was recorded with): a task
// without one is a legacy task.
func EffectiveLifecycle(l string) string {
	if l == "" {
		return LifecycleLegacyIntegrate
	}
	return NormalizeLifecycle(l)
}

// FlowRef pins a published flow version in a task: its definition and the
// text of every prompt it runs, so the task never depends on later edits.
type FlowRef struct {
	FlowID     string          `json:"flow_id"`
	Name       string          `json:"name,omitempty"`
	Version    int             `json:"version"`
	Definition json.RawMessage `json:"definition"`
	Prompts    []PinnedPrompt  `json:"prompts,omitempty"`
}

// PinnedPrompt is a published prompt version. ResumeOf names the prompt
// (key@version) whose session this one resumes with feedback: the prompt
// "<key>-fix" of an agent step.
type PinnedPrompt struct {
	Ref      string `json:"ref"`
	Sha256   string `json:"sha256"`
	Content  string `json:"content"`
	ResumeOf string `json:"resume_of,omitempty"`
}

// Task statuses.
const (
	ExecutionImplementing = "IMPLEMENTING"
	ExecutionTesting      = "TESTING"
	ExecutionCorrecting   = "CORRECTING"
	ExecutionIntegrating  = "INTEGRATING" // integrating the result into the base branch of the runner repository
	// ExecutionPublishing is a task that publishes its current unit into the
	// branch of the idea (LifecycleStoryBranchV1; see TaskPublication).
	ExecutionPublishing             = "PUBLISHING"
	ExecutionTestsGreen             = "TESTS_GREEN" // awaiting human review; not accepted
	ExecutionDelivered              = "DELIVERED"   // commit delivered, no tests configured; awaiting human review
	ExecutionBlockedCorrectionLimit = "BLOCKED_CORRECTION_LIMIT"
	ExecutionBlockedError           = "BLOCKED_EXECUTION_ERROR"
	ExecutionBlockedFailure         = "BLOCKED_FAILURE"
	// ExecutionWaitingHuman is a task paused until a person answers (see
	// ExecutionView.Pause): an agent asked questions or a redesign, the flow
	// reached a human step, or a correction limit ran out. Nothing of the
	// task is queued meanwhile.
	ExecutionWaitingHuman = "WAITING_HUMAN"
	// ExecutionBlockedHumanStep ends a task that a person stopped at a pause.
	ExecutionBlockedHumanStep = "BLOCKED_HUMAN_STEP"
	// ExecutionAwaitingPlan is a task whose redesign a person accepted: nothing
	// of it runs until the new plan of its idea is approved (see
	// ExecutionView.RedesignMode).
	ExecutionAwaitingPlan = "AWAITING_PLAN"
	// ExecutionSuperseded ends a task replaced by a new one after a redesign
	// accepted with restart (ExecutionView.SupersededBy).
	ExecutionSuperseded = "SUPERSEDED"
)

// Reasons of a pause (ExecutionPause.Reason).
const (
	PauseQuestions = "questions" // the agent asked questions
	PauseRedesign  = "redesign"  // the agent requested a redesign of the plan
	PauseLimit     = "limit"     // a correction or attempt limit ran out
	PauseGate      = "gate"      // a human step of the flow
)

// Decisions of a person on a pause (ExecutionHumanResponse.Decision). Questions
// are answered with Answers and no decision.
const (
	DecisionApprove = "approve" // gate: the step passes
	DecisionReject  = "reject"  // redesign: go on with the plan as it is
	DecisionRetry   = "retry"   // limit: grant the step a new budget
	DecisionStop    = "stop"    // any pause: end the task as blocked
	// DecisionContinue accepts a redesign: a new plan is made and, once
	// approved, the task keeps the completed units and replaces the rest.
	DecisionContinue = "continue"
	// DecisionRestart accepts a redesign: a new plan is made and, once
	// approved, a new task implements it from the base branch.
	DecisionRestart = "restart"
)

// ExecutionPause is why a task waits for a person and what it waits on. StepID is
// the step that paused (the agent that asked, the human step, the step out
// of corrections), in Stage and, in the unit stage, in Unit. Commit is where
// the agent that asked stopped. For a limit on a feedback edge, FeedbackTo,
// TestedCommit, Diagnostics and Findings are the correction that was not
// sent: a retry sends it.
type ExecutionPause struct {
	Reason       string           `json:"reason"`
	Stage        string           `json:"stage"`
	StepID       string           `json:"step_id"`
	Task         string           `json:"task,omitempty"`
	Message      string           `json:"message"`
	Questions    []string         `json:"questions,omitempty"`
	Redesign     *RedesignRequest `json:"redesign_request,omitempty"`
	Commit       string           `json:"commit,omitempty"`
	FeedbackTo   string           `json:"feedback_to,omitempty"`
	TestedCommit string           `json:"tested_commit,omitempty"`
	Diagnostics  string           `json:"diagnostics,omitempty"`
	Findings     string           `json:"findings,omitempty"`
	// Budget is set on a limit pause because the budget of the unit ran
	// out; a retry needs an extension (ExecutionHumanResponse.Budget).
	Budget    *BudgetPause `json:"budget,omitempty"`
	CreatedAt time.Time    `json:"created_at"`
	// Changes are the later choices of the person on an accepted redesign,
	// while the execution waited for its new plan.
	Changes []ExecutionHumanResponse `json:"changes,omitempty"`
	// Response is what the person decided, once they did.
	Response    *ExecutionHumanResponse `json:"response,omitempty"`
	RespondedAt *time.Time              `json:"responded_at,omitempty"`
}

// ExecutionHumanResponse resumes a task waiting for a person: Answers (one per
// question, in order) for questions, or a Decision for the other reasons
// (stop is valid on any pause). Note is passed on to the agent, or kept as
// the reason of a stop. A redesign takes reject, continue or restart; while
// the task awaits the new plan, continue or restart change the choice and
// stop ends it.
//
// A retry of a pause for budget (ExecutionPause.Budget) needs Budget, an
// extension that leaves a balance in the limit that ran out.
type ExecutionHumanResponse struct {
	Answers  []string         `json:"answers,omitempty"`
	Decision string           `json:"decision,omitempty"`
	Note     string           `json:"note,omitempty"`
	Budget   *BudgetExtension `json:"budget,omitempty"`
}

type ExecutionView struct {
	// InheritedContext: see CreateExecutionRequest.
	InheritedContext *StoryContext `json:"inherited_context,omitempty"`
	ID               string        `json:"id"`
	StoryID          string        `json:"story_id,omitempty"`
	Model            string        `json:"model,omitempty"`
	Status           string        `json:"status"`
	BlockedReason    string        `json:"blocked_reason,omitempty"`
	RepoPath         string        `json:"repo_path"`
	RepoURL          string        `json:"repo_url,omitempty"`
	Branch           string        `json:"branch"`
	// Risk is the risk fixed when the task was created; empty is unknown.
	Risk           string          `json:"risk,omitempty"`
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
	// IntegrationState is the checked integration of the delivery while it
	// runs and once it ended (see ExecutionIntegration).
	IntegrationState *ExecutionIntegration `json:"integration_state,omitempty"`
	// Units of development, when the task has them, and the index of the
	// current one.
	Tasks       []ExecutionTaskView `json:"tasks,omitempty"`
	CurrentTask int                 `json:"current_task"`
	// ParentTasks are the Tasks split into Subtasks (the leaves of Tasks
	// whose ParentTaskID is theirs), with their branch and their merge into
	// the story, in the order of their first Subtask.
	ParentTasks []ExecutionParentTask `json:"parent_tasks,omitempty"`
	// Flow is the progress of the flow the task runs.
	Flow *ExecutionFlowView `json:"flow,omitempty"`
	// Pause is set while the task is WAITING_HUMAN; PauseHistory keeps the
	// earlier pauses with their responses, oldest first.
	Pause        *ExecutionPause  `json:"pause,omitempty"`
	PauseHistory []ExecutionPause `json:"pause_history,omitempty"`
	// RedesignMode is the latest choice of a person on an accepted
	// redesign (continue or restart); Replans records each new plan the
	// task continued with, and SupersededBy the task that replaced it.
	RedesignMode string            `json:"redesign_mode,omitempty"`
	Replans      []ExecutionReplan `json:"replans,omitempty"`
	SupersededBy string            `json:"superseded_by,omitempty"`
	// ResetTo is the commit the worktree goes back to when the next unit
	// starts: the last green commit, after a redesign.
	ResetTo string `json:"reset_to,omitempty"`
	// ChecksVersion is the version of the evidence contract (ChecksVersion)
	// the task records; empty for tasks created before it, whose evidence
	// is rebuilt as pending.
	ChecksVersion string `json:"checks_version,omitempty"`
	// Policy is the delivery profile of the flow the task runs.
	Policy string `json:"policy,omitempty"`
	// Lifecycle is the lifecycle fixed when the task was created (see
	// EffectiveLifecycle for tasks that predate it).
	Lifecycle string `json:"lifecycle,omitempty"`
	// StoryBranchID is the branch of the idea (StoryBranch) the units of the
	// task are published on, in LifecycleStoryBranchV1.
	StoryBranchID string `json:"story_branch_id,omitempty"`
	// StoryBaseSHA is the exact tip of the target branch the branch of the
	// idea was created from; empty until the runner has created it.
	StoryBaseSHA string `json:"story_base_sha,omitempty"`
	// StoryTipSHA is the published tip of the branch of the idea, where the
	// branch of the next unit starts: StoryBaseSHA until a unit is published.
	StoryTipSHA string `json:"story_tip_sha,omitempty"`
	// StoryTipTree is the git tree of StoryTipSHA when the platform knows it
	// (from the publications); finalize_idea reuses by it the evidence of an
	// identical tree. Empty is unknown.
	StoryTipTree string `json:"story_tip_tree,omitempty"`
	// FinalTask is where the final stage works with a branch per idea and
	// units: like a unit, on a branch agent_<timestamp> of its own, whose
	// changes (the repair of the idea) are published into the branch of the
	// idea as one squash commit before the idea is finalized.
	FinalTask *ExecutionTaskView `json:"final_task,omitempty"`
	// Finalization is the finalize_idea gate on the tip of the idea, while
	// it runs and once it ended.
	Finalization *ExecutionFinalization `json:"finalization,omitempty"`
	// StoryIntegration is the latest integration operation of the idea into
	// its target branch, once the idea is finalized. It runs apart from the
	// development of the task, whose status it never changes.
	StoryIntegration *ExecutionStoryIntegration `json:"story_integration,omitempty"`
	// Sync is the latest sync of the target into the branch of the idea that a
	// correction unit asked for (see ExecutionSync).
	Sync *ExecutionSync `json:"sync,omitempty"`
	// UrgentSkipPublishChecks switches off the checks of the publish_unit
	// gate when a unit is published; UrgentSkipBy and UrgentSkipAt record
	// who did it and when. It never affects the checks of the unit cycle,
	// finalize_idea or the integration.
	UrgentSkipPublishChecks bool       `json:"urgent_skip_publish_checks,omitempty"`
	UrgentSkipBy            string     `json:"urgent_skip_by,omitempty"`
	UrgentSkipAt            *time.Time `json:"urgent_skip_at,omitempty"`
	// Checks is the current evidence of every check per scope (and unit);
	// CheckAttempts every result received, never deleted; Events the
	// invalidations, rejected results and transitions, oldest first.
	Checks        []CheckEvidence  `json:"checks,omitempty"`
	CheckAttempts []CheckAttempt   `json:"check_attempts,omitempty"`
	Events        []ExecutionEvent `json:"events,omitempty"`
	// BudgetEvents are the thresholds, pauses, extensions and violations of
	// the budgets of the units, oldest first.
	BudgetEvents []TaskBudgetEvent `json:"budget_events,omitempty"`
	// Findings are raised by the platform on the task (ExecutionFinding), oldest
	// first.
	Findings  []ExecutionFinding `json:"findings,omitempty"`
	CreatedAt time.Time          `json:"created_at"`
	UpdatedAt time.Time          `json:"updated_at"`
	Attempts  []AttemptView      `json:"attempts"`
}

// ExecutionReplan is a new plan a task continued with after a redesign: it kept
// the first Kept units (their commits) and replaced the rest, from FromTask
// on, with Units units that start again on BaseCommit. Warnings name the
// completed units the new plan changes or drops: their commits stay as
// they are.
type ExecutionReplan struct {
	FromTask   string    `json:"from_task,omitempty"`
	Kept       int       `json:"kept"`
	Tasks      int       `json:"tasks"`
	BaseCommit string    `json:"base_commit"`
	Warnings   []string  `json:"warnings,omitempty"`
	At         time.Time `json:"at"`
}

// AttemptView is one work item of a task with its latest attempt. Earlier
// executions are never overwritten.
type AttemptView struct {
	WorkItemID string `json:"work_item_id"`
	StepID     string `json:"step_id"`
	Task       string `json:"task,omitempty"` // id of the unit of development
	// Operation is the integration operation of the idea the execution
	// belongs to (empty for the steps of the unit cycle).
	Operation    string          `json:"operation,omitempty"`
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
	// FeedbackFrom is the step whose failure or findings this agent
	// execution corrects, in the same session; "human" when it resumes the
	// session with the response of a person to a pause.
	FeedbackFrom string `json:"feedback_from,omitempty"`
	// PromptRef and PromptSha256 identify the prompt template the agent
	// received (empty: the built-in prompt of the runner).
	PromptRef    string     `json:"prompt_ref,omitempty"`
	PromptSha256 string     `json:"prompt_sha256,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	EndedAt      *time.Time `json:"ended_at,omitempty"`
}

// ExecutionFlowView is the flow of a task and the state of its steps in the
// current unit (unit stage) or in the final stage.
type ExecutionFlowView struct {
	// FlowID is empty for the built-in flow of a request without one.
	FlowID   string         `json:"flow_id,omitempty"`
	Name     string         `json:"name,omitempty"`
	Version  int            `json:"version,omitempty"`
	Stage    string         `json:"stage"` // unit | final
	HasTests bool           `json:"has_tests"`
	Steps    []FlowStepView `json:"steps"`
	// Policy is the delivery profile of the flow (legacy for v2 flows).
	Policy string `json:"policy,omitempty"`
}

// FlowStepView is one step of the flow. Status is PENDING, RUNNING, DONE,
// SKIPPED or FAILED; Runs counts its executions in the current unit (or the
// final stage) and Feedbacks the corrections it sent back, at most
// MaxFeedbacks. Passes counts the runs that changed the code of a step that
// is not a corrector (a formatter, a cleaner, a reviewer that commits).
// SessionID is the session of an agent step with its own one.
type FlowStepView struct {
	ID           string `json:"id"`
	Stage        string `json:"stage"`
	Kind         string `json:"kind"`
	Status       string `json:"status"`
	Runs         int    `json:"runs"`
	Feedbacks    int    `json:"feedbacks,omitempty"`
	MaxFeedbacks int    `json:"max_feedbacks,omitempty"`
	SessionID    string `json:"session_id,omitempty"`
	// Commit is the commit the step ended on: a human step approved on a
	// commit opens again when the code changes.
	Commit string `json:"commit,omitempty"`
	Passes int    `json:"passes,omitempty"`
}

// ExecutionTask is a unit of development of a task. Spec is its own scope (the
// whole plan stays in CreateExecutionRequest.Spec). An empty Model is the model
// of the task; an empty Effort the default of the CLI.
type ExecutionTask struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Spec  string `json:"spec,omitempty"`
	// ParentTaskID is the task of the plan this one is a subtask of (its
	// title and goal are in the spec); empty for a task without a parent.
	ParentTaskID string `json:"parent_task_id,omitempty"`
	// ParentTitle is the title of that task, for the merge into the story.
	ParentTitle string `json:"parent_title,omitempty"`
	Model       string `json:"model,omitempty"`
	Effort      string `json:"effort,omitempty"`
	// Complexity (low|medium|high) drives "complexity:" conditions and
	// model_by_complexity.
	Complexity string `json:"complexity,omitempty"`
	// Selection is the effective selection pinned when the task is created;
	// nil on units that predate the selection policy (legacy).
	Selection *SelectionSnapshot `json:"selection,omitempty"`
}

// Unit statuses.
const (
	TaskPending      = "pending"
	TaskImplementing = "implementing"
	TaskTesting      = "testing"
	TaskCorrecting   = "correcting"
	TaskPublishing   = "publishing" // being squashed into the branch of the idea (see UnitPublication)
	TaskWaiting      = "waiting"    // the task waits for a person on this unit
	TaskDone         = "done"
	TaskFailed       = "failed"
)

// ExecutionTaskView is the progress of a unit: BaseCommit is where it started
// (the green commit of the previous unit), Commit its latest delivery and
// Round its correction round.
type ExecutionTaskView struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// ParentTaskID is the Task this leaf is a Subtask of; empty for a Task
	// without Subtasks. The leaf then starts at the tip of the branch of its
	// Task and is published into it, not into the story.
	ParentTaskID string          `json:"parent_task_id,omitempty"`
	Model        string          `json:"model,omitempty"`
	Effort       string          `json:"effort,omitempty"`
	Status       string          `json:"status"`
	BaseCommit   string          `json:"base_commit,omitempty"`
	Commit       string          `json:"commit,omitempty"`
	SessionID    string          `json:"session_id,omitempty"`
	Round        int             `json:"round"`
	Handoff      json.RawMessage `json:"handoff,omitempty"`
	// TaskBranch is the agent_<timestamp> branch the unit works on until it
	// is published; SquashCommit is its single commit on the branch of the
	// idea and MergeReportID the report of that publication
	// (LifecycleStoryBranchV1).
	TaskBranch    string `json:"task_branch,omitempty"`
	SquashCommit  string `json:"squash_commit,omitempty"`
	MergeReportID string `json:"merge_report_id,omitempty"`
	// Publication is the publication of the unit into the branch of the
	// idea, while it runs and once it ended.
	Publication *TaskPublication `json:"publication,omitempty"`
	// Selection is the selection pinned in the unit when the task was
	// created (ExecutionTask.Selection). Legacy marks a unit that runs outside
	// the selection policy: one of a task that predates it (no snapshot)
	// or of a plan run as planned. Both are filled in the views only.
	Selection *SelectionSnapshot `json:"selection,omitempty"`
	Legacy    bool               `json:"legacy,omitempty"`
	// Budget is what the agent invocations of the unit spent against its
	// budget; filled in the views only.
	Budget *TaskBudgetView `json:"budget,omitempty"`
	// Steps is the state of the steps of the unit stage when the unit was
	// closed, as the flow progress had it; empty while the unit runs (the
	// live state is ExecutionView.Flow) and for units closed before it was kept.
	Steps []FlowStepView `json:"steps,omitempty"`
}

// FinalTaskID is the id of ExecutionView.FinalTask, the unit of the final stage.
const FinalTaskID = "final"

// Phases of the finalization of an idea (ExecutionFinalization.Phase).
const (
	FinalizationChecking = "checking" // the checks of the finalize_idea gate run on the tip of the idea
	FinalizationDone     = "done"     // the idea is ready to integrate
	FinalizationStopped  = "stopped"  // the gate failed or could not run; a person decides
)

// ExecutionFinalization is the finalize_idea gate of a task with a branch per
// idea: the checks it demands run on Tip, the tip of the idea, in a
// worktree apart (reusing the evidence of its tree), and the idea is left
// ready to integrate. Nothing moves in the target branch. Reason says why it
// stopped; Runs counts the times the gate started.
type ExecutionFinalization struct {
	Phase  string `json:"phase"`
	Tip    string `json:"tip"`
	Tree   string `json:"tree,omitempty"`
	Reason string `json:"reason,omitempty"`
	Runs   int    `json:"runs"`
}

// ExecutionStoryIntegration is the integration operation OperationID of the idea
// of a task with a branch per idea (LifecycleStoryBranchV1) into Target.
// Prepare creates the candidate CandidateRef (forge/integrations/<op>) at
// TargetTip, the tip of Target, with the merge --no-ff of the idea at
// StoryTip; its merge commit Candidate, of tree CandidateTree, is checked by
// the integration gate (evidence of the same tree and configuration is
// reused, a review is kept while the candidate has the tree of the idea and
// no conflict was resolved). Status and Checkpoint are those of the
// operation (IntegrationOperation): preparing while the runner prepares
// (checkpoint empty) and while the gate checks the candidate
// (candidate_created); ready once the gate holds (checked); resolving when
// the merge stopped on Conflicts, which the conflict resolver resolves
// (Resolution: its resolution is then the candidate the gate checks);
// publishing
// while the target advances to the candidate (checked, then ref_advanced
// once the runner reported the target at the candidate, Result);
// integrated once the platform recorded it (completed); no_changes when the
// idea adds nothing to the target; stale when the idea, the target or the
// candidate branch moved; cancelled by a person; failed when the candidate
// could not be prepared or a check failed. Reason says why it stopped (or
// why a publication did not finish and the candidate is ready again) and
// Diagnostics what git or the check said; Title is the title of the merge
// commit. Nothing moves in Target until the operation publishes, and
// nothing is pushed. Publications counts the attempts to publish; Cleaned
// and Warnings are what the runner removed, and left, once the target held
// the candidate or the operation was cancelled. MergeReportID is the merge
// report of the operation and ReportFinal says that its final report is
// recorded.
type ExecutionStoryIntegration struct {
	OperationID   string                `json:"operation_id"`
	Title         string                `json:"title,omitempty"`
	Status        string                `json:"status"`
	Checkpoint    string                `json:"checkpoint,omitempty"`
	Target        string                `json:"target"`
	StoryTip      string                `json:"story_tip"`
	StoryTree     string                `json:"story_tree,omitempty"`
	TargetTip     string                `json:"target_tip,omitempty"`
	MergeBase     string                `json:"merge_base,omitempty"`
	FastForward   bool                  `json:"fast_forward,omitempty"`
	CandidateRef  string                `json:"candidate_ref,omitempty"`
	Candidate     string                `json:"candidate,omitempty"`
	CandidateTree string                `json:"candidate_tree,omitempty"`
	Result        string                `json:"result,omitempty"`
	Conflicts     []IntegrationConflict `json:"conflicts,omitempty"`
	Reason        string                `json:"reason,omitempty"`
	Diagnostics   string                `json:"diagnostics,omitempty"`
	Preparations  int                   `json:"preparations"`
	Publications  int                   `json:"publications,omitempty"`
	Cleaned       []string              `json:"cleaned,omitempty"`
	Warnings      []string              `json:"warnings,omitempty"`
	MergeReportID string                `json:"merge_report_id,omitempty"`
	ReportFinal   bool                  `json:"report_final,omitempty"`
	// Resolution is the resolution of the Conflicts by the conflict
	// resolver, from its first attempt on.
	Resolution *IntegrationResolution `json:"resolution,omitempty"`
	// Override says that a person integrated the candidate although its
	// checks had failed.
	Override *IntegrationOverride `json:"override,omitempty"`
}

// IntegrationResolution is the resolution of the conflicts of an integration
// operation by the agent Role (RoleConflictResolver) with Model and the
// prompt PromptRef (PromptSha256), fixed for every attempt. The attempts have
// a budget: MaxAttempts attempts of at most TimeoutSeconds each,
// BudgetSeconds in all, counted from the attempt Since (the first one after
// the latest decision of a person, which renews it). Resolved says that the
// candidate of the operation is a resolution the runner committed: its gate
// checks it, always with an adversarial review (ReviewApproved when a person
// accepted it instead, as the flow has no review to run). Pause is set while
// it waits for a person: binary conflicts, a resolution the agent found
// ambiguous, a budget exhausted or no review to run. Resolutions,
// OutsideChanges and Summary are what the agent said of the latest
// resolution (not verified); ChangedPaths and OutsidePaths are what the
// runner found it changed from the automatic merge.
type IntegrationResolution struct {
	Role           string                `json:"role"`
	Model          string                `json:"model,omitempty"`
	PromptRef      string                `json:"prompt_ref,omitempty"`
	PromptSha256   string                `json:"prompt_sha256,omitempty"`
	MaxAttempts    int                   `json:"max_attempts"`
	TimeoutSeconds int                   `json:"timeout_seconds"`
	BudgetSeconds  int                   `json:"budget_seconds"`
	Since          int                   `json:"since"`
	Attempts       []ResolutionAttempt   `json:"attempts,omitempty"`
	Decisions      []IntegrationDecision `json:"decisions,omitempty"`
	Pause          *IntegrationPause     `json:"pause,omitempty"`
	Resolved       bool                  `json:"resolved,omitempty"`
	ReviewApproved bool                  `json:"review_approved,omitempty"`
	ChangedPaths   []string              `json:"changed_paths,omitempty"`
	OutsidePaths   []string              `json:"outside_paths,omitempty"`
	Resolutions    []ConflictResolution  `json:"resolutions,omitempty"`
	OutsideChanges []ConflictResolution  `json:"outside_changes,omitempty"`
	Summary        string                `json:"summary,omitempty"`
	// AcceptedAttempt is the attempt (ResolutionAttempt.N) whose resolution a
	// person accepted as the candidate (ResolutionAcceptAttempt): its gate
	// failing does not send it back to the resolver, the operation fails with
	// the candidate so that the person can integrate it with a reason.
	AcceptedAttempt int `json:"accepted_attempt,omitempty"`
	// Adopting is the pause a person answered with adopt_manual while the runner
	// verifies the merge they pushed: if it is rejected the resolution waits again
	// for a person with this pause (and the reason it was rejected).
	Adopting *IntegrationPause `json:"adopting,omitempty"`
}

// ResolutionAttempt is one run of the conflict resolver: its work item, the
// model, prompt and session it ran with, when, how it ended (the outcome of
// ResolveConflictsOutput, or failed when it could not run, or rejected when
// the gate rejected its resolution) and why, and the candidate it committed.
type ResolutionAttempt struct {
	N            int        `json:"n"`
	WorkItemID   string     `json:"work_item_id"`
	Model        string     `json:"model,omitempty"`
	PromptRef    string     `json:"prompt_ref,omitempty"`
	PromptSha256 string     `json:"prompt_sha256,omitempty"`
	SessionID    string     `json:"session_id,omitempty"`
	StartedAt    time.Time  `json:"started_at"`
	EndedAt      *time.Time `json:"ended_at,omitempty"`
	Outcome      string     `json:"outcome,omitempty"`
	Reason       string     `json:"reason,omitempty"`
	Candidate    string     `json:"candidate,omitempty"`
	// CandidateTree is the tree of Candidate, so that a person can accept the
	// attempt later.
	CandidateTree string `json:"candidate_tree,omitempty"`
	// Manual says that a person resolved the commit and it was adopted
	// (ResolutionAdoptManual), not the resolver; Reason names the branch.
	Manual bool `json:"manual,omitempty"`
}

// Why a resolution waits for a person (IntegrationPause.Reason).
const (
	ResolutionPauseBinary    = "binary"             // binary conflicts: a person says which version wins
	ResolutionPauseAmbiguous = "ambiguous"          // the agent asks (Questions)
	ResolutionPauseBudget    = "budget_exhausted"   // no attempt or time left
	ResolutionPauseNoReview  = "review_unavailable" // the flow has no review to check the resolution
	// ResolutionPauseFindings: the adversary has findings on a resolution that
	// otherwise holds (it merges, builds and passes its tests) and the resolver has
	// no attempt left: the candidate is kept and a person accepts it, asks again or
	// cancels.
	ResolutionPauseFindings = "review_findings"
	// ResolutionPauseRecord: the resolution holds (the runner verified it, or
	// its gate passed) but the platform could not record it; accepting the
	// attempt records it again.
	ResolutionPauseRecord = "record_failed"
)

// IntegrationPause is a resolution stopped for a person since CreatedAt.
type IntegrationPause struct {
	Reason    string    `json:"reason"`
	Message   string    `json:"message"`
	Questions []string  `json:"questions,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// Decisions of a person on a paused resolution (IntegrationResponse): retry
// runs the resolver again with a new budget, with the note and the answers
// as decisions it must follow; approve accepts a committed resolution
// without the adversarial review the flow cannot run
// (ResolutionPauseNoReview). accept_attempt takes the resolution an attempt
// committed (IntegrationResponse.Attempt) as the candidate on any pause: the
// gate checks it again and, if it fails, the person can still integrate it
// with a reason. adopt_manual takes the merge the person resolved in their own
// copy and pushed (IntegrationResponse.Commit on Branch): the runner verifies
// it and the gate checks it like any other candidate. Giving up is cancelling
// the integration.
const (
	ResolutionRetry         = "retry"
	ResolutionApprove       = "approve"
	ResolutionAcceptAttempt = "accept_attempt"
	ResolutionAdoptManual   = "adopt_manual"
)

// IntegrationResponse is the response of a person to a paused resolution.
type IntegrationResponse struct {
	Decision string   `json:"decision"`
	Note     string   `json:"note,omitempty"`
	Answers  []string `json:"answers,omitempty"`
	By       string   `json:"by,omitempty"`
	// Attempt is the attempt (ResolutionAttempt.N) that accept_attempt takes;
	// zero is the latest attempt that committed a resolution.
	Attempt int `json:"attempt,omitempty"`
	// Commit and Branch are the merge the person resolved and pushed
	// (adopt_manual): its sha and the branch it is on. It must be a merge
	// commit whose parents are the target tip and the idea tip of the
	// operation, in that order, with no conflict marker left.
	Commit string `json:"commit,omitempty"`
	Branch string `json:"branch,omitempty"`
}

// IntegrationDecision is a response recorded on a resolution, to the pause
// Reason, at At.
type IntegrationDecision struct {
	IntegrationResponse
	Reason string    `json:"reason"`
	At     time.Time `json:"at"`
}

// Phases of the publication of a unit (TaskPublication.Phase).
const (
	PublicationPreparing = "preparing" // the runner squashes the unit, without moving the idea
	PublicationChecking  = "checking"  // the checks of the publish_unit gate run on the candidate
	PublicationAdvancing = "advancing" // the idea moves to the candidate if it is still at the expected tip
	PublicationDone      = "done"      // published, or nothing to publish (Outcome)
)

// TaskPublication is the publication of an approved unit into the branch of
// the idea (LifecycleStoryBranchV1): SourceBranch at SourceTip, the commit
// whose evidence closed the unit, is squashed into Candidate, one commit on
// ExpectedTip, the published tip of the idea; the publish_unit gate checks
// the candidate (reusing the evidence of its tree, or skipping its checks
// by urgency: UrgentSkip, never green) and the idea advances to it with
// compare-and-swap. Outcome is published or no_changes; Reason says why it
// changed nothing or why it stopped. Preparations counts the prepare phases.
// The tip of the unit stays under PrivateRef once its branch is removed.
type TaskPublication struct {
	OperationID   string `json:"operation_id"`
	Phase         string `json:"phase"`
	Outcome       string `json:"outcome,omitempty"`
	SourceBranch  string `json:"source_branch"`
	SourceTip     string `json:"source_tip"`
	ExpectedTip   string `json:"expected_tip"`
	Candidate     string `json:"candidate,omitempty"`
	CandidateTree string `json:"candidate_tree,omitempty"`
	PrivateRef    string `json:"private_ref,omitempty"`
	UrgentSkip    bool   `json:"urgent_skip,omitempty"`
	Reason        string `json:"reason,omitempty"`
	Preparations  int    `json:"preparations"`
	// Cleanups counts the advances of a merge repeated because the story had
	// moved but the branch of the Task was not cleaned up.
	Cleanups int `json:"cleanups,omitempty"`
}

// Statuses of a Task split into Subtasks (ExecutionParentTask.Status).
const (
	ParentTaskPending  = "pending"  // no Subtask started: it has no branch
	ParentTaskCreating = "creating" // the runner creates its branch
	ParentTaskOpen     = "open"     // its Subtasks are published into its branch
	ParentTaskMerging  = "merging"  // merge --no-ff into the story (Merge.Phase)
	ParentTaskMerged   = "merged"   // in the story (MergeCommit), or it changed nothing
)

// ExecutionParentTask is a Task split into Subtasks. Its branch Branch starts
// at BaseSHA, the published tip of the story, and Tip is where the squash of
// its last published Subtask left it (TipTree its tree). Once its last
// Subtask is published, Merge is the merge --no-ff of the branch into the
// story, a publication like that of a leaf: prepare creates the candidate,
// the publish_task gate checks its tree (reusing the evidence of the tree of
// the branch when they are equal) and advance moves the story. MergeCommit is
// the merge commit, empty if the Task changed nothing. Generation is the
// number of redesigns that dropped an earlier branch of the same Task id.
type ExecutionParentTask struct {
	ID            string           `json:"id"`
	Title         string           `json:"title"`
	Status        string           `json:"status"`
	Generation    int              `json:"generation,omitempty"`
	Branch        string           `json:"branch,omitempty"`
	BaseSHA       string           `json:"base_sha,omitempty"`
	Tip           string           `json:"tip,omitempty"`
	TipTree       string           `json:"tip_tree,omitempty"`
	Merge         *TaskPublication `json:"merge,omitempty"`
	MergeCommit   string           `json:"merge_commit,omitempty"`
	MergeReportID string           `json:"merge_report_id,omitempty"`
	// ReportStatus, ReportMD and ReportReason are the report of the
	// Task, written after it is merged without blocking anything
	// (TaskReportRunning, TaskReportDone, TaskReportFailed with a provisional
	// ReportMD). Empty for a Task that has not been reported.
	ReportStatus string `json:"report_status,omitempty"`
	ReportMD     string `json:"report_md,omitempty"`
	ReportReason string `json:"report_reason,omitempty"`
}

// ChecksVersion is the version of the evidence contract: CheckEvidence,
// CheckAttempt and ExecutionEvent.
const ChecksVersion = "checks/v1"

// Statuses of the evidence of a check (CheckEvidence.Status).
const (
	CheckPending     = "pending"
	CheckRunning     = "running"
	CheckPassed      = "passed"
	CheckFailed      = "failed"
	CheckStale       = "stale" // the code or its configuration changed after it
	CheckNotRequired = "not_required"
	// CheckSkipped: the check of a gate was not run because a person
	// switched the gate off by urgency (ReasonUrgentSkip). It is never
	// green.
	CheckSkipped = "skipped"
)

// CheckEvidence is the current evidence of a check in a scope: in the unit
// scope, of the unit Unit; in the final scope Unit is empty. It is valid
// only while Status is passed, Commit is the delivered commit and ConfigHash
// is the hash of the configuration that produces the check. WorkItemID and
// Attempt are the latest execution launched for it: any other result is
// rejected.
type CheckEvidence struct {
	CheckID  string `json:"check_id"`
	Type     string `json:"type"`
	Scope    string `json:"scope"`
	Task     string `json:"task,omitempty"`
	Required bool   `json:"required"`
	Status   string `json:"status"`
	Commit   string `json:"commit,omitempty"`
	// TreeSHA is the git tree of Commit: evidence of an identical tree and
	// configuration is reused (ReasonTreeIdentical) instead of run again.
	TreeSHA     string    `json:"tree_sha,omitempty"`
	ConfigHash  string    `json:"config_hash,omitempty"`
	WorkItemID  string    `json:"work_item_id,omitempty"`
	Attempt     int       `json:"attempt,omitempty"`
	Diagnostics string    `json:"diagnostics,omitempty"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// CheckAttempt is one result received for a check, kept with its
// diagnostics even once obsolete. Superseded is set when it is not, or no
// longer, the current evidence, and StaleReason says why.
type CheckAttempt struct {
	CheckEvidence
	Superseded  bool   `json:"superseded,omitempty"`
	StaleReason string `json:"stale_reason,omitempty"`
}

// Kinds of ExecutionEvent.
const (
	EventTransition     = "transition"
	EventInvalidation   = "invalidation"
	EventResultRejected = "result_rejected"
	EventIntegration    = "integration"
	EventCorrection     = "correction"
	// EventPublication: a unit was published into the branch of the idea,
	// from OldCommit, the expected tip, to NewCommit, its squash
	// (ReasonPublished), or it changed nothing (ReasonNoChanges).
	EventPublication = "publication"
	// EventGate: a gate reused evidence by tree (ReasonTreeIdentical) or
	// skipped a check by urgency (ReasonUrgentSkip).
	EventGate = "gate"
	// EventFinalization: the idea was finalized at NewCommit, its tip: its
	// finalize_idea gate passed and it is ready to integrate.
	EventFinalization = "finalization"
	// EventSafeguardUnmet: a safeguard pinned in the selection of Unit
	// (CheckID is its name) is satisfied by no unit check of the flow, so it
	// demands nothing.
	EventSafeguardUnmet = "safeguard_unmet"
	// EventSelectionViolation: an invocation of Unit at StepID broke its
	// selection (Reason names the models); see ExecutionView.Findings.
	EventSelectionViolation = "selection_violation"
)

// Reasons of an invalidation or a rejected result (ExecutionEvent.Reason,
// CheckAttempt.StaleReason) set by the evidence engine. An invalidation
// caused by a change of code carries the reason given by the caller.
const (
	ReasonConfigChanged = "config_changed"
	// ReasonSupersededAttempt: the result is not of the latest attempt
	// launched for the check.
	ReasonSupersededAttempt = "superseded_attempt"
	// ReasonCommitMismatch: the result is of a commit that is not the head.
	ReasonCommitMismatch = "commit_mismatch"
	// ReasonNotRunning: the run is no longer awaited, its evidence went
	// stale meanwhile.
	ReasonNotRunning = "not_running"
	// ReasonSuperseded: a later result of the check replaced this one.
	ReasonSuperseded = "superseded"
)

// Reasons given by the circuit: why the code moved (a transition and the
// invalidations it caused) or the evidence was rebuilt.
const (
	ReasonAgentCommit = "agent_commit" // an agent step delivered a new commit
	ReasonToolCommit  = "tool_commit"  // a tool that modifies the tree committed
	// ReasonToolDiscarded: a tool that modifies the tree failed leaving changes.
	ReasonToolDiscarded = "tool_discarded"
	// ReasonReplan: a redesign continued from an earlier commit.
	ReasonReplan = "replan"
	// ReasonChecksRebuilt: a task in flight before the evidence existed got
	// it rebuilt as pending.
	ReasonChecksRebuilt = "checks_rebuilt"
	// ReasonRebase: the integration rebased the delivery on the base, as a
	// candidate whose checks run again in the integration scope.
	ReasonRebase = "rebase"
	// ReasonPatchIDMatch: a review is kept on the candidate, whose patch-id
	// is the one of the reviewed commit.
	ReasonPatchIDMatch = "patch_id_match"
	// ReasonBaseMoved: the base moved before it advanced to the candidate,
	// whose approval no longer holds: it is prepared again.
	ReasonBaseMoved = "base_moved"
	// ReasonBaseAdvanced: the base advanced to the checked candidate.
	ReasonBaseAdvanced = "base_advanced"
	// ReasonTreeIdentical: the evidence is reused on a commit whose git
	// tree and check configuration are those of the commit that passed.
	ReasonTreeIdentical = "tree_identical"
	// ReasonUrgentSkip: the check was not run because a person switched
	// off the checks of the publish_unit gate; it is never green.
	ReasonUrgentSkip = "urgent_skip"
	// ReasonPublished and ReasonNoChanges: a unit was published into the
	// branch of the idea, or left it as it was (EventPublication).
	ReasonPublished = "published"
	ReasonNoChanges = "no_changes"
	// Reasons of the events of the integration of an idea
	// (EventIntegration, ExecutionStoryIntegration): the candidate was created
	// (OldCommit the target tip, NewCommit the merge), the merge stopped on
	// conflicts, the gate holds on the candidate, the idea moved before it
	// was prepared, or it could not be prepared or checked (ReasonNoChanges
	// when it adds nothing to the target).
	ReasonCandidateCreated    = "candidate_created"
	ReasonConflicts           = "conflicts"
	ReasonCandidateChecked    = "candidate_checked"
	ReasonStoryMoved          = "idea_moved"
	ReasonIntegrationFail     = "integration_failed"
	ReasonIntegrationOverride = "integration_override"
	// Reasons of the events of a correction unit (EventCorrection): the
	// correction was asked, the target was merged into the idea and the task
	// reopened with the unit, or the sync stopped.
	ReasonCorrectionAsked    = "correction_asked"
	ReasonCorrectionReopened = "correction_reopened"
	ReasonCorrectionStopped  = "correction_stopped"
	// ReasonCorrection invalidates the evidence of the final stage and of the
	// integration when a correction unit reopens the task.
	ReasonCorrection = "correction"
	// Reasons of the events of the resolution of the conflicts: an attempt
	// of the resolver started, it committed a resolution (NewCommit), the
	// resolution was rejected (by the verification of the runner or by the
	// gate) or it stopped for a person.
	ReasonResolutionStarted  = "resolution_started"
	ReasonConflictsResolved  = "conflicts_resolved"
	ReasonResolutionRejected = "resolution_rejected"
	ReasonResolutionPaused   = "resolution_paused"
	// ReasonResolutionAccepted: a person took the resolution of an attempt as
	// the candidate (NewCommit).
	ReasonResolutionAccepted = "resolution_accepted_by_person"
	// ReasonManualResolutionAdopted: the runner verified the merge a person
	// resolved and pushed and put it on the candidate branch (NewCommit).
	ReasonManualResolutionAdopted = "manual_resolution_adopted"
	// Reasons of the events of the publication of the candidate: the target
	// reached it (OldCommit the tip the candidate was merged on, NewCommit
	// the candidate); it did not advance and the candidate is ready to be
	// published again (the target is checked out with uncommitted changes,
	// or the run failed); a tip moved, so the candidate is stale; or a
	// person cancelled the operation.
	ReasonIntegrated   = "integrated"
	ReasonNotPublished = "not_published"
	ReasonStale        = "stale"
	ReasonCancelled    = "cancelled"
)

// Phases of a checked integration (ExecutionIntegration.Phase).
const (
	IntegrationPreparing = "preparing" // the runner rebases the delivery on the base, without moving it
	IntegrationChecking  = "checking"  // the checks run on the rebased candidate
	IntegrationAdvancing = "advancing" // the base moves to the candidate if it is still at the expected tip
	IntegrationDone      = "done"      // integrated, or left as a branch (TaskView.Integration)
)

// ExecutionIntegration is the checked integration of a task: Commit, the
// delivery whose evidence is current, is prepared as Candidate on BaseTip;
// a candidate other than Commit has its checks run again (integration
// scope) before the base advances to it, with compare-and-swap. A review is
// kept on a candidate whose PatchID is CommitPatchID, the patch-id of
// Commit. Preparations counts the prepare phases and Moves the times the
// base moved before advancing (at most MaxIntegrationMoves of them). Reason
// says why it stopped or why the branch was left.
type ExecutionIntegration struct {
	Phase         string `json:"phase"`
	Commit        string `json:"commit"`
	CommitPatchID string `json:"commit_patch_id,omitempty"`
	Candidate     string `json:"candidate,omitempty"`
	BaseTip       string `json:"base_tip,omitempty"`
	PatchID       string `json:"patch_id,omitempty"`
	Preparations  int    `json:"preparations"`
	Moves         int    `json:"moves,omitempty"`
	Reason        string `json:"reason,omitempty"`
}

// MaxIntegrationMoves is how many times an integration prepares its
// candidate again because the base moved; one more move pauses the task.
const MaxIntegrationMoves = 3

// ExecutionEvent is something that changed the evidence of a task: an
// invalidation (the code moved from OldCommit to NewCommit; with StepID and
// no CheckID, a human step approved on OldCommit opened again), a rejected
// result, a transition (StepID moved the code from OldCommit to NewCommit)
// or a phase of the integration.
type ExecutionEvent struct {
	At        time.Time `json:"at"`
	Kind      string    `json:"kind"`
	Task      string    `json:"task,omitempty"`
	StepID    string    `json:"step_id,omitempty"`
	CheckID   string    `json:"check_id,omitempty"`
	Reason    string    `json:"reason,omitempty"`
	OldCommit string    `json:"old_commit,omitempty"`
	NewCommit string    `json:"new_commit,omitempty"`
}

// UpdateExecutionRequest changes a running task: UrgentSkipPublishChecks switches
// the checks of the publish_unit gate off or on again for the units it
// publishes from then on (Reason is kept in the history of the switch).
type UpdateExecutionRequest struct {
	UrgentSkipPublishChecks *bool  `json:"urgent_skip_publish_checks,omitempty"`
	Reason                  string `json:"reason,omitempty"`
}

// ParentTask is the Task split into Subtasks with the given id, nil if the
// execution has none by that id.
func (v ExecutionView) ParentTask(id string) *ExecutionParentTask {
	for i := range v.ParentTasks {
		if v.ParentTasks[i].ID == id {
			return &v.ParentTasks[i]
		}
	}
	return nil
}

// ClosedLeaves is the number of leading leaves that are done and, when they
// are Subtasks, belong to a Task already merged into the story: the work a
// redesign can keep. With a branch per story, the Subtasks of a Task that is not
// merged are published into its branch only, which a redesign drops.
func (v ExecutionView) ClosedLeaves() int {
	if EffectiveLifecycle(v.Lifecycle) != LifecycleStoryBranchV1 {
		// Without a branch per story a Subtask is a leaf like any other.
		return doneLeaves(v.Tasks)
	}
	for i, u := range v.Tasks {
		if u.Status != TaskDone {
			return i
		}
		if u.ParentTaskID == "" {
			continue
		}
		if p := v.ParentTask(u.ParentTaskID); p == nil || p.Status != ParentTaskMerged {
			return i - subtasksBefore(v.Tasks[:i], u.ParentTaskID)
		}
	}
	return len(v.Tasks)
}

// doneLeaves is the number of leading leaves that are done.
func doneLeaves(tasks []ExecutionTaskView) int {
	for i, u := range tasks {
		if u.Status != TaskDone {
			return i
		}
	}
	return len(tasks)
}

// subtasksBefore counts the trailing leaves of tasks that are Subtasks of the
// Task parent.
func subtasksBefore(tasks []ExecutionTaskView, parent string) int {
	n := 0
	for i := len(tasks) - 1; i >= 0 && tasks[i].ParentTaskID == parent; i-- {
		n++
	}
	return n
}
