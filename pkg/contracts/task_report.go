package contracts

// RoleTaskReporter is the agent role that writes the report of a Task split
// into Subtasks (KindTaskReport). Its model and its versioned skill come from
// the registry of roles (internal/registry) and are fixed in the execution
// when it is created (CreateExecutionRequest.TaskReporter).
const RoleTaskReporter = "task-reporter"

// KindTaskReport writes the report of a Task from the summaries and reports
// of its Subtasks, read only. It does not block the execution: the Task is
// done once it is merged.
const KindTaskReport = "task_report"

// OutcomeReported is the outcome of a task_report action.
const OutcomeReported = "reported"

// Report states of a Task (ExecutionParentTask.ReportStatus). A Task without
// Subtasks never has one.
const (
	// TaskReportRunning: the reporter was queued and has not answered.
	TaskReportRunning = "running"
	// TaskReportDone: ReportMD is the report written by the reporter.
	TaskReportDone = "done"
	// TaskReportFailed: the reporter failed; ReportMD holds a provisional report
	// that joins the reports of the Subtasks, and a person can retry.
	TaskReportFailed = "report_failed"
)

// TaskReportSubtask is what a Subtask delivered, for the report of its Task.
type TaskReportSubtask struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Commit   string `json:"commit,omitempty"`
	Summary  string `json:"summary"`
	ReportMD string `json:"report_md,omitempty"`
}

// TaskReportSpec asks a runner to write the report of Task TaskID, merged into
// the story at MergeCommit, with an agent read only on the checkout of the
// story. Prompt is the skill rendered by the server (PromptRef,
// PromptSha256; empty: the built-in one); Input is what it reports on.
type TaskReportSpec struct {
	StoryID        string              `json:"story_id,omitempty"`
	TaskID         string              `json:"task_id"`
	Title          string              `json:"title"`
	Goal           string              `json:"goal,omitempty"`
	StoryTitle     string              `json:"story_title,omitempty"`
	MergeCommit    string              `json:"merge_commit,omitempty"`
	Subtasks       []TaskReportSubtask `json:"subtasks"`
	Role           string              `json:"role"`
	Model          string              `json:"model,omitempty"`
	SessionID      string              `json:"session_id"`
	Prompt         string              `json:"prompt,omitempty"`
	PromptRef      string              `json:"prompt_ref,omitempty"`
	PromptSha256   string              `json:"prompt_sha256,omitempty"`
	MaxBudgetUSD   float64             `json:"max_budget_usd,omitempty"`
	TimeoutSeconds int                 `json:"timeout_seconds,omitempty"`
}

// TaskReportResult is the structured output of the reporter.
type TaskReportResult struct {
	ReportMD string `json:"report_md"`
}

// TaskReportOutput is the result of a task_report action.
type TaskReportOutput struct {
	Outcome    string      `json:"outcome"` // reported
	ReportMD   string      `json:"report_md"`
	Model      string      `json:"model,omitempty"`
	SessionID  string      `json:"session_id,omitempty"`
	Invocation *Invocation `json:"invocation,omitempty"`
	Metrics    RunMetrics  `json:"metrics"`
	LogsRef    string      `json:"logs_ref,omitempty"`
}

// TaskReportSchema is the output schema of the reporter.
const TaskReportSchema = `{"type":"object","properties":{"report_md":{"type":"string","minLength":1}},"required":["report_md"],"additionalProperties":false}`
