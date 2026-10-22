package contracts

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Action kinds of the idea → plan → review phase.
const (
	KindPlan   = "plan"
	KindReview = "review"
	// KindImplementation is the run that follows the development task
	// implementing an approved plan.
	KindImplementation = "implementation"
	// KindElaborate is a turn of the elaboration conversation of a story: a
	// read-only run that plans nothing.
	KindElaborate = "elaborate"
)

// Capabilities a runner announces in next-action. Work items that require a
// capability are only offered to runners that announced it.
const (
	CapabilityAgent       = "agent"
	CapabilityTool        = "tool"
	CapabilityPlanClaude  = "plan:claude"
	CapabilityReviewCodex = "review:codex"
	CapabilityImplement   = "implement:claude"
	// CapabilityElaborateClaude and CapabilityElaborateCodex are the bases of
	// the elaboration turns of each tool (see ModelCapability).
	CapabilityElaborateClaude = "elaborate:claude"
	CapabilityElaborateCodex  = "elaborate:codex"
)

// Round modes. resume continues the provider session; stateless sends the
// whole versioned context to a new session.
const (
	RoundModeResume    = "resume"
	RoundModeStateless = "stateless"
)

// Plan statuses declared by the planner.
const (
	PlanNeedsAnswers = "needs_answers"
	PlanReady        = "plan_ready"
)

// PromptRef identifies the exact content of a prompt or schema by hash.
type PromptRef struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
}

// PlanSpec is a planner round run headless in plan mode. The server renders
// both prompts; the runner uses Prompt when it resumes SessionID and
// StatelessPrompt when it starts a new session (mode stateless, first round
// or a failed resume).
type PlanSpec struct {
	RunID           string          `json:"run_id"`
	Model           string          `json:"model"`
	Mode            string          `json:"mode"`
	SessionID       string          `json:"session_id"`
	Resume          bool            `json:"resume"`
	Prompt          string          `json:"prompt"`
	StatelessPrompt string          `json:"stateless_prompt"`
	SystemPrompt    string          `json:"system_prompt"`
	SystemPromptRef PromptRef       `json:"system_prompt_ref"`
	OutputSchema    json.RawMessage `json:"output_schema"`
	OutputSchemaRef PromptRef       `json:"output_schema_ref"`
	PermissionMode  string          `json:"permission_mode"`
	DisallowedTools []string        `json:"disallowed_tools,omitempty"`
	MaxBudgetUSD    float64         `json:"max_budget_usd,omitempty"`
	TimeoutSeconds  int             `json:"timeout_seconds,omitempty"`
	// Legacy are the prompts for a runner without CapabilityAgileV1 (see
	// LegacyRunnerAction); the server drops them for the others.
	Legacy *LegacyPlanPrompts `json:"legacy,omitempty"`
}

// LegacyPlanPrompts are the prompts of a planner round in the shape the
// output schema of a runner without CapabilityAgileV1 has: the key "units" and
// no subtasks. They are built by the server from the same material as the
// prompts of PlanSpec, so that nothing the user wrote is rewritten.
type LegacyPlanPrompts struct {
	Prompt          string `json:"prompt"`
	StatelessPrompt string `json:"stateless_prompt"`
	SystemPrompt    string `json:"system_prompt"`
}

// ReviewSpec is an adversarial review of one plan version by another
// provider. Input is the pinned material (idea, answers, plan), given on
// stdin; Prompt holds the instructions.
type ReviewSpec struct {
	RunID           string          `json:"run_id"`
	Provider        string          `json:"provider"` // codex
	Model           string          `json:"model,omitempty"`
	Prompt          string          `json:"prompt"`
	PromptRef       PromptRef       `json:"prompt_ref"`
	Input           string          `json:"input"`
	OutputSchema    json.RawMessage `json:"output_schema"`
	OutputSchemaRef PromptRef       `json:"output_schema_ref"`
	TimeoutSeconds  int             `json:"timeout_seconds,omitempty"`
}

// PlanQuestion is a question of the planner as defined by the output schema.
type PlanQuestion struct {
	ID            string           `json:"id"`
	Text          string           `json:"text"`
	Why           string           `json:"why"`
	Options       []QuestionOption `json:"options"`
	Recommended   string           `json:"recommended"`
	AllowFreeText bool             `json:"allow_free_text"`
	MultiSelect   bool             `json:"multi_select"`
	Blocking      bool             `json:"blocking"`
}

type QuestionOption struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description"`
}

// PlanResult is the structured output of a planner round.
type PlanResult struct {
	Status       string         `json:"status"`
	Summary      string         `json:"summary"`
	PlanMarkdown string         `json:"plan_markdown"`
	Questions    []PlanQuestion `json:"questions"`
	Assumptions  []string       `json:"assumptions"`
	// Title and branch slug proposed for the idea; empty in results of
	// planners that predate them.
	ProposedTitle  string `json:"proposed_title,omitempty"`
	ProposedBranch string `json:"proposed_branch,omitempty"`
	// ProposedRisk (low|medium|high) is the risk of the change as the planner
	// sees it; it is fixed in the task when the plan is approved.
	ProposedRisk string `json:"proposed_risk,omitempty"`
	// Tasks split the plan into ordered tasks, each optionally split into
	// subtasks, one commit per task or subtask; SplitSuggestions are
	// unrelated parts that should be stories of their own. Both are empty in
	// results of planners that predate them. A result with the old key
	// "units" reads as tasks without subtasks.
	Tasks            []PlanTask        `json:"tasks,omitempty"`
	SplitSuggestions []SplitSuggestion `json:"split_suggestions,omitempty"`
}

// RiskLevels of a task, as accepted for a proposed or a default risk. They
// are the levels of the "risk:" conditions of the flows.
var RiskLevels = []string{"low", "medium", "high"}

// Complexity levels of a unit of development.
var TaskComplexities = []string{"low", "medium", "high"}

// EffortLevels of the implementation agent (Claude Code effort).
var EffortLevels = []string{"low", "medium", "high", "xhigh", "max"}

// PlanTask is a task of a plan: a small, ordered part that leaves the tree
// building and the tests green, delivered as one commit. A task may be split
// into Subtasks (one level only): the subtasks are then the leaves that run,
// one commit each in the branch of the task, and the task itself carries no
// assessment, selection, model or effort.
// Assessment is what the planner scored; the server computes the model, the
// effort and the budget from it with the selection policy (TaskSelection)
// and derives Complexity from the total. The server never reads a Model or
// Effort proposed by the planner: in a scored unit they are a copy of the
// selection the policy assigned when the plan arrived (empty until the unit
// is ready); only plans that predate the policy (legacy) carry those of
// the planner.
type PlanTask struct {
	ID               string          `json:"id"`
	Title            string          `json:"title"`
	Goal             string          `json:"goal"`
	ScopeMarkdown    string          `json:"scope_md"`
	Complexity       string          `json:"complexity"`
	ComplexityReason string          `json:"complexity_reason"`
	Model            string          `json:"model"`
	Effort           string          `json:"effort"`
	Assessment       *TaskAssessment `json:"assessment,omitempty"`
	// Subtasks split the task into ordered leaves; empty for a task that is
	// a leaf itself. A subtask has none.
	Subtasks []PlanTask `json:"subtasks,omitempty"`
	// Parent is set only on the leaves PlanLeaves returns that are subtasks;
	// it is never stored (the tree says it).
	Parent *PlanParent `json:"-"`
}

// PlanParent is the part of a task that its subtasks carry for the agent.
type PlanParent struct {
	ID    string
	Title string
	Goal  string
}

// PlanLeaves flattens the tree of a plan into the tasks that run, in order:
// a task without subtasks is a leaf; a task with them is replaced by its
// subtasks, which carry their Parent. The leaves are copies.
func PlanLeaves(tasks []PlanTask) []PlanTask {
	out := make([]PlanTask, 0, len(tasks))
	for _, t := range tasks {
		if len(t.Subtasks) == 0 {
			t.Parent = nil
			out = append(out, t)
			continue
		}
		parent := &PlanParent{ID: t.ID, Title: t.Title, Goal: t.Goal}
		for _, st := range t.Subtasks {
			st.Subtasks, st.Parent = nil, parent
			out = append(out, st)
		}
	}
	return out
}

// WithLeaves returns the tree with its leaves replaced, in order, by the
// given ones (as many as PlanLeaves returned, typically with the model,
// effort and complexity of their selection). The structure and the data of
// the tasks that have subtasks are kept.
func WithLeaves(tasks, leaves []PlanTask) []PlanTask {
	out := make([]PlanTask, len(tasks))
	n := 0
	next := func(old PlanTask) PlanTask {
		if n >= len(leaves) {
			return old
		}
		l := leaves[n]
		n++
		l.Subtasks, l.Parent = nil, nil
		return l
	}
	for i, t := range tasks {
		if len(t.Subtasks) == 0 {
			out[i] = next(t)
			continue
		}
		t.Subtasks = slices.Clone(t.Subtasks)
		for j := range t.Subtasks {
			t.Subtasks[j] = next(t.Subtasks[j])
		}
		out[i] = t
	}
	return out
}

// SplitSuggestion is a part of the idea unrelated to the rest, proposed as
// a separate idea. It is informative: no idea is created from it
// automatically.
type SplitSuggestion struct {
	Title  string `json:"title"`
	Body   string `json:"body_md"`
	Reason string `json:"reason"`
}

var slugRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// ErrInvalidPlanResult wraps every validation error of a plan or review.
var ErrInvalidPlanResult = errors.New("invalid structured output")

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidPlanResult, fmt.Sprintf(format, args...))
}

// Validate checks what the JSON schema cannot express on its own: unique
// ids, a recommended option that exists and needs_answers with questions.
func (r PlanResult) Validate() error {
	if r.Status != PlanNeedsAnswers && r.Status != PlanReady {
		return invalid("status %q", r.Status)
	}
	if strings.TrimSpace(r.PlanMarkdown) == "" {
		return invalid("empty plan_markdown")
	}
	if r.Status == PlanNeedsAnswers && len(r.Questions) == 0 {
		return invalid("needs_answers without questions")
	}
	if r.ProposedRisk != "" && !slices.Contains(RiskLevels, r.ProposedRisk) {
		return invalid("proposed_risk %q is not one of %v", r.ProposedRisk, RiskLevels)
	}
	seen := map[string]bool{}
	for i, q := range r.Questions {
		if !slugRE.MatchString(q.ID) {
			return invalid("question %d: id %q is not a slug", i, q.ID)
		}
		if seen[q.ID] {
			return invalid("duplicate question id %q", q.ID)
		}
		seen[q.ID] = true
		if strings.TrimSpace(q.Text) == "" {
			return invalid("question %q has no text", q.ID)
		}
		if len(q.Options) == 0 && !q.AllowFreeText {
			return invalid("question %q has no options and no free text", q.ID)
		}
		opts := map[string]bool{}
		for _, o := range q.Options {
			if !slugRE.MatchString(o.ID) || opts[o.ID] {
				return invalid("question %q: invalid or duplicate option id %q", q.ID, o.ID)
			}
			if strings.TrimSpace(o.Label) == "" {
				return invalid("question %q: option %q has no label", q.ID, o.ID)
			}
			opts[o.ID] = true
		}
		if q.Recommended != "" && !opts[q.Recommended] {
			return invalid("question %q recommends unknown option %q", q.ID, q.Recommended)
		}
	}
	return nil
}

// Finding severities.
var FindingSeverities = []string{"critical", "major", "minor", "info"}

type ReviewFinding struct {
	ID          string `json:"id"`
	Severity    string `json:"severity"`
	PlanSection string `json:"plan_section"`
	Title       string `json:"title"`
	Detail      string `json:"detail"`
	Suggestion  string `json:"suggestion"`
}

// ReviewResult is the structured output of an adversarial review.
type ReviewResult struct {
	Summary  string          `json:"summary"`
	Findings []ReviewFinding `json:"findings"`
}

func (r ReviewResult) Validate() error {
	seen := map[string]bool{}
	for i, f := range r.Findings {
		if strings.TrimSpace(f.Title) == "" {
			return invalid("finding %d has no title", i)
		}
		ok := false
		for _, s := range FindingSeverities {
			ok = ok || f.Severity == s
		}
		if !ok {
			return invalid("finding %d: severity %q", i, f.Severity)
		}
		if f.ID != "" && seen[f.ID] {
			return invalid("duplicate finding id %q", f.ID)
		}
		seen[f.ID] = true
	}
	return nil
}

// RunMetrics is what the runner measured or read from the agent CLI.
// ModelsUsed comes from the transcript: the model actually used can differ
// from the one requested.
type RunMetrics struct {
	CostUSD      float64         `json:"cost_usd"`
	DurationMS   int64           `json:"duration_ms"`
	NumTurns     int             `json:"num_turns"`
	Usage        json.RawMessage `json:"usage,omitempty"`
	ModelUsage   json.RawMessage `json:"model_usage,omitempty"`
	ModelsUsed   []string        `json:"models_used"`
	ResultEvents int             `json:"result_events"`
	// Estimate is the runner's own count of the content of the calls.
	Estimate *TokenEstimate `json:"estimate,omitempty"`
}

// TokenEstimateMethod names the heuristic of TokenEstimate: ceil(runes/4)
// over the content that goes in and out (not the billed tokens).
const TokenEstimateMethod = "chars4-v1"

// TokenEstimate is the estimate of the tokens of an LLM call that the runner
// computes from the prompt and the transcript, next to what the CLI reports.
type TokenEstimate struct {
	Method       string `json:"method"`
	InputTokens  int64  `json:"input_tokens"`
	OutputTokens int64  `json:"output_tokens"`
}

// SubagentUse is a subagent launched by the planner, extracted from the
// transcript (not reported by the model).
type SubagentUse struct {
	ToolUseID    string         `json:"tool_use_id"`
	SubagentType string         `json:"subagent_type"`
	Description  string         `json:"description"`
	Prompt       string         `json:"prompt"`
	Model        string         `json:"model,omitempty"`
	Background   bool           `json:"background"`
	Status       string         `json:"status,omitempty"`
	ToolCalls    int            `json:"tool_calls"`
	Tools        map[string]int `json:"tools,omitempty"`
	FilesRead    []string       `json:"files_read,omitempty"`
	Commands     []string       `json:"commands,omitempty"`
	TotalTokens  int            `json:"total_tokens,omitempty"`
	Summary      string         `json:"summary,omitempty"`
}

// PlanOutput is the result published for a plan action.
type PlanOutput struct {
	Outcome    string        `json:"outcome"` // planned
	Result     PlanResult    `json:"result"`
	SessionID  string        `json:"session_id"`
	ModeUsed   string        `json:"mode_used"`
	Fallback   string        `json:"fallback,omitempty"` // why a resume became stateless
	Repaired   bool          `json:"repaired,omitempty"` // a repair turn produced the output
	Invocation *Invocation   `json:"invocation,omitempty"`
	BaseCommit string        `json:"base_commit,omitempty"`
	BranchHead string        `json:"branch_head,omitempty"`
	Metrics    RunMetrics    `json:"metrics"`
	Subagents  []SubagentUse `json:"subagents"`
	LogsRef    string        `json:"logs_ref,omitempty"`
}

// ReviewOutput is the result published for a review action.
type ReviewOutput struct {
	Outcome    string       `json:"outcome"` // reviewed
	Result     ReviewResult `json:"result"`
	ThreadID   string       `json:"thread_id,omitempty"`
	Invocation *Invocation  `json:"invocation,omitempty"`
	Model      string       `json:"model,omitempty"`
	BaseCommit string       `json:"base_commit,omitempty"`
	Metrics    RunMetrics   `json:"metrics"`
	LogsRef    string       `json:"logs_ref,omitempty"`
}

const (
	OutcomePlanned  = "planned"
	OutcomeReviewed = "reviewed"
)

// RunEvent is one transcript line of an execution. Seq is per attempt and
// makes publication idempotent.
type RunEvent struct {
	Seq    int       `json:"seq"`
	Time   time.Time `json:"ts"`
	Stream string    `json:"stream"` // claude | codex | runner
	Line   string    `json:"line"`
}

// EventsRequest publishes transcript lines of the attempt holding the lease.
type EventsRequest struct {
	RunnerID   string     `json:"runner_id"`
	WorkItemID string     `json:"work_item_id"`
	Attempt    int        `json:"attempt"`
	Events     []RunEvent `json:"events"`
}

// ModelCapability is the capability a runner needs to run base with model: the
// base itself for the CLI default model (""), base/model otherwise.
func ModelCapability(base, model string) string {
	if model == "" {
		return base
	}
	return base + "/" + model
}
