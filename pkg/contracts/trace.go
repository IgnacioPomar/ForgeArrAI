package contracts

import (
	"encoding/json"
	"time"
)

// TraceTokens are the tokens of a call or of a group of calls, with their two
// sources kept apart. CLI* is what the CLI reported; Est* the estimate of the
// runner (method EstMethod, see TokenEstimateMethod), which measures the
// content that goes in and out, not the billed tokens. Input and Output are
// the combined values: the one of the CLI when it exists, the estimate
// otherwise. EstimatedCalls counts the calls where either combined value is
// the estimate; on a single call it is 0 or 1.
type TraceTokens struct {
	CLIInput       int64 `json:"cli_input_tokens"`
	CLIOutput      int64 `json:"cli_output_tokens"`
	CacheRead      int64 `json:"cache_read_tokens"`
	CacheCreation  int64 `json:"cache_creation_tokens"`
	EstInput       int64 `json:"est_input_tokens"`
	EstOutput      int64 `json:"est_output_tokens"`
	Input          int64 `json:"input_tokens"`
	Output         int64 `json:"output_tokens"`
	EstimatedCalls int   `json:"estimated_calls"`
}

// TraceTotals are the totals of a set of calls and commands.
type TraceTotals struct {
	CostUSD    float64     `json:"cost_usd"`
	Tokens     TraceTokens `json:"tokens"`
	Calls      int         `json:"calls"`
	Commands   int         `json:"commands"`
	DurationMS int64       `json:"duration_ms"`
}

// TraceGroup is TraceTotals of the calls (and commands) that share Key: a
// phase, a task, a step, a role or a model.
type TraceGroup struct {
	Key string `json:"key"`
	TraceTotals
}

// TraceLinks point to the records a call summarizes. Transcript is the one of
// the step attempt when it exists and the one of the run otherwise; Prompt is
// set when the template is in the library.
type TraceLinks struct {
	Transcript string `json:"transcript,omitempty"`
	Prompt     string `json:"prompt,omitempty"`
	Run        string `json:"run,omitempty"`
}

// TraceCall is one invocation of a model (a row of llm_calls).
type TraceCall struct {
	ID            int64           `json:"id"`
	IdeaID        string          `json:"idea_id,omitempty"`
	TaskID        string          `json:"task_id,omitempty"`
	RunID         string          `json:"run_id"`
	StepAttemptID *int64          `json:"step_attempt_id,omitempty"`
	WorkItemID    string          `json:"work_item_id"`
	LeaseAttempt  int             `json:"lease_attempt"`
	Phase         string          `json:"phase"`
	Role          string          `json:"role"`
	StepID        string          `json:"step_id,omitempty"`
	UnitID        string          `json:"unit_id,omitempty"`
	OperationID   string          `json:"operation_id,omitempty"`
	Round         *int            `json:"round,omitempty"`
	Provider      string          `json:"provider,omitempty"`
	Model         string          `json:"model,omitempty"`
	ModelsUsed    []string        `json:"models_used,omitempty"`
	Status        string          `json:"status"`
	ErrorKind     string          `json:"error_kind,omitempty"`
	CostUSD       *float64        `json:"cost_usd,omitempty"`
	NumTurns      *int            `json:"num_turns,omitempty"`
	DurationMS    *int64          `json:"duration_ms,omitempty"`
	StartedAt     time.Time       `json:"started_at"`
	EndedAt       *time.Time      `json:"ended_at,omitempty"`
	Usage         json.RawMessage `json:"usage,omitempty"`
	ModelUsage    json.RawMessage `json:"model_usage,omitempty"`
	Tokens        TraceTokens     `json:"tokens"`
	// CLIReported says whether the CLI reported tokens; EstMethod is the
	// method of the estimate, empty when there is none.
	CLIReported   bool            `json:"cli_reported"`
	EstMethod     string          `json:"est_method,omitempty"`
	PromptSha256  string          `json:"prompt_sha256,omitempty"`
	InputRefs     json.RawMessage `json:"input_refs,omitempty"`
	FindingsCount *int            `json:"findings_count,omitempty"`
	Links         TraceLinks      `json:"links"`
}

// TraceCommand is one execution of a tool step (a row of command_runs).
type TraceCommand struct {
	ID             int64      `json:"id"`
	IdeaID         string     `json:"idea_id,omitempty"`
	TaskID         string     `json:"task_id,omitempty"`
	RunID          string     `json:"run_id"`
	StepAttemptID  int64      `json:"step_attempt_id"`
	WorkItemID     string     `json:"work_item_id"`
	LeaseAttempt   int        `json:"lease_attempt"`
	StepID         string     `json:"step_id,omitempty"`
	UnitID         string     `json:"unit_id,omitempty"`
	OperationID    string     `json:"operation_id,omitempty"`
	Command        string     `json:"command"`
	Dir            string     `json:"dir,omitempty"`
	TargetCommit   string     `json:"target_commit,omitempty"`
	ExitCode       *int       `json:"exit_code,omitempty"`
	Outcome        string     `json:"outcome"`
	Classification string     `json:"classification,omitempty"`
	Diagnostic     string     `json:"diagnostic,omitempty"`
	StartedAt      time.Time  `json:"started_at"`
	EndedAt        *time.Time `json:"ended_at,omitempty"`
	Links          TraceLinks `json:"links"`
}

// TraceCommandFailure counts the failed commands with the same
// classification and exit code (127: an executable is missing).
type TraceCommandFailure struct {
	Classification string `json:"classification,omitempty"`
	ExitCode       *int   `json:"exit_code,omitempty"`
	Count          int    `json:"count"`
}

// TraceTokenGap compares the tokens of the CLI with the estimate over the
// calls that have both. Diff is Est - CLI; the estimate counts the full prompt
// while the CLI counts only the uncached input and the output, so with cache a
// positive gap is expected (a negative one deserves review).
type TraceTokenGap struct {
	Calls     int   `json:"calls"`
	CLITokens int64 `json:"cli_tokens"`
	EstTokens int64 `json:"est_tokens"`
	Diff      int64 `json:"diff"`
}

// TraceDeviation is what departed from the straight path in a task (StepID
// empty) or in one step of the flow (across the tasks of the trace).
type TraceDeviation struct {
	TaskID string `json:"task_id,omitempty"`
	StepID string `json:"step_id,omitempty"`
	// Attempts are the step attempts; Retries those beyond the first of each
	// unit and step.
	Attempts int `json:"attempts"`
	Retries  int `json:"retries"`
	// Failures counts the failed calls by error_kind.
	Failures map[string]int `json:"failures,omitempty"`
	// FeedbackChains are the steps that corrected one another, from the
	// first to the last, as the calls refer to the execution they correct.
	FeedbackChains    [][]string            `json:"feedback_chains,omitempty"`
	AdversaryFindings int                   `json:"adversary_findings"`
	FailedCommands    []TraceCommandFailure `json:"failed_commands,omitempty"`
	// BudgetEvents counts the events of the budget of the units by kind.
	BudgetEvents map[string]int `json:"budget_events,omitempty"`
	CostUSD      float64        `json:"cost_usd"`
	// MedianCostUSD and CostRatio compare the task with the median of the
	// tasks of the trace; set only with three tasks or more.
	MedianCostUSD *float64      `json:"median_cost_usd,omitempty"`
	CostRatio     *float64      `json:"cost_ratio,omitempty"`
	TokenGap      TraceTokenGap `json:"token_gap"`
}

// TraceDeviations groups the deviations by task and by step.
type TraceDeviations struct {
	ByTask []TraceDeviation `json:"by_task"`
	ByStep []TraceDeviation `json:"by_step"`
}

// TraceUntracked is a run that predates the traceability: only its total is
// known.
type TraceUntracked struct {
	RunID      string     `json:"run_id"`
	Kind       string     `json:"kind"`
	TaskID     string     `json:"task_id,omitempty"`
	CostUSD    *float64   `json:"cost_usd,omitempty"`
	DurationMS *int64     `json:"duration_ms,omitempty"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	EndedAt    *time.Time `json:"ended_at,omitempty"`
}

// TraceFilter narrows a trace to a task, a phase or a role.
type TraceFilter struct {
	TaskID string
	Phase  string
	Role   string
}

// TracePlan is the plan a task implements: the summary of the approved plan
// and the part of the unit; in a task without an idea, its specification.
type TracePlan struct {
	IdeaID      string          `json:"idea_id,omitempty"`
	PlanVersion *int            `json:"plan_version,omitempty"`
	Summary     string          `json:"summary,omitempty"`
	Spec        string          `json:"spec,omitempty"`
	Units       []TracePlanUnit `json:"units,omitempty"`
}

// TracePlanUnit is the part of a unit of the plan that the trace shows.
type TracePlanUnit struct {
	ID         string          `json:"id"`
	Title      string          `json:"title"`
	Goal       string          `json:"goal,omitempty"`
	ScopeMD    string          `json:"scope_md,omitempty"`
	Assessment *UnitAssessment `json:"assessment,omitempty"`
}

// IdeaTraceView is the trace of an idea: everything the platform called and
// ran for it since the traceability exists.
type IdeaTraceView struct {
	IdeaID    string           `json:"idea_id,omitempty"`
	TaskID    string           `json:"task_id,omitempty"`
	Plan      *TracePlan       `json:"plan,omitempty"`
	Totals    TraceTotals      `json:"totals"`
	ByPhase   []TraceGroup     `json:"by_phase"`
	ByTask    []TraceGroup     `json:"by_task"`
	ByStep    []TraceGroup     `json:"by_step"`
	ByRole    []TraceGroup     `json:"by_role"`
	ByModel   []TraceGroup     `json:"by_model"`
	Calls     []TraceCall      `json:"calls"`
	Commands  []TraceCommand   `json:"commands"`
	Deviation TraceDeviations  `json:"deviations"`
	Untracked []TraceUntracked `json:"untracked"`
}

// PromptBlobView is a template or schema of the library.
type PromptBlobView struct {
	SHA256  string `json:"sha256"`
	Name    string `json:"name"`
	Content string `json:"content"`
}

// TaskTraceView is the trace of one task; Plan says what it implements.
type TaskTraceView = IdeaTraceView
