package contracts

import (
	"encoding/json"
	"time"
)

// Factors scored by the planner for every unit, each 0..2.
const (
	FactorUncertainty  = "uncertainty"
	FactorCoupling     = "coupling"
	FactorCoordination = "coordination"
	FactorVerification = "verification"
)

// ScoreFactors in their canonical order.
var ScoreFactors = []string{FactorUncertainty, FactorCoupling, FactorCoordination, FactorVerification}

// MaxScorePerFactor is the highest points of one factor; the total goes
// from 0 to len(ScoreFactors)*MaxScorePerFactor.
const MaxScorePerFactor = 2

// TaskRiskLevels of an assessment. Risk only adds safeguards; it never
// changes the model or the effort.
var TaskRiskLevels = []string{"R0", "R1", "R2", "R3"}

// Statuses of a unit selection.
const (
	SelectionReady             = "ready"
	SelectionUnscored          = "unscored"
	SelectionInvalid           = "invalid"
	SelectionExceptionPending  = "exception_pending"
	SelectionExceptionRejected = "exception_rejected"
	SelectionLegacy            = "legacy"
)

// Legacy behaviours of a policy for plans without scores.
const (
	LegacyRequireScoring = "require_scoring"
	LegacyRunAsPlanned   = "run_as_planned"
)

// TaskBudget limits a unit; zero means no limit of that kind.
type TaskBudget struct {
	MaxCostUSD float64 `json:"max_cost_usd"`
	MaxMinutes int     `json:"max_minutes"`
}

// PolicyBand maps an inclusive range of total points to a model, an effort
// and a budget.
type PolicyBand struct {
	Min    int        `json:"min"`
	Max    int        `json:"max"`
	Model  string     `json:"model"`
	Effort string     `json:"effort"`
	Budget TaskBudget `json:"budget"`
	Warn   string     `json:"warn,omitempty"`
}

// PolicyExceptions lists what a unit may request beyond the bands.
type PolicyExceptions struct {
	Models          []string `json:"models"`
	Efforts         []string `json:"efforts"`
	RequireApproval bool     `json:"require_approval"`
}

// RiskRule holds the safeguards of one risk level.
type RiskRule struct {
	RequiredChecks []string `json:"required_checks"`
}

// PolicyDelegation rules the subagents of an implementation agent. With
// AllowSubagents, AllowedSubagentModels are the only models its subagents may
// use (the model of the unit too only if listed); an empty list means they
// may only inherit the model of the unit. The models are checked after the
// run (the CLI cannot restrict them); the ban on subagents is imposed.
type PolicyDelegation struct {
	AllowSubagents        bool     `json:"allow_subagents"`
	AllowedSubagentModels []string `json:"allowed_subagent_models"`
	SharedBudget          bool     `json:"shared_budget"`
}

// PolicyBudget configures the enforcement of the budgets.
type PolicyBudget struct {
	Enforce    bool      `json:"enforce"`
	Thresholds []float64 `json:"thresholds"`
}

// SelectionPolicy is the content of one version of the selection policy.
type SelectionPolicy struct {
	Bands      []PolicyBand        `json:"bands"`
	Exceptions PolicyExceptions    `json:"exceptions"`
	Risk       map[string]RiskRule `json:"risk,omitempty"`
	Delegation PolicyDelegation    `json:"delegation"`
	Budget     PolicyBudget        `json:"budget"`
	Legacy     string              `json:"legacy"`
}

// FactorScore is the points of a factor and the reason. Nil points means
// the planner did not score it.
type FactorScore struct {
	Points *int   `json:"points"`
	Reason string `json:"reason"`
}

// TaskScores are the four factors of a unit.
type TaskScores struct {
	Uncertainty  FactorScore `json:"uncertainty"`
	Coupling     FactorScore `json:"coupling"`
	Coordination FactorScore `json:"coordination"`
	Verification FactorScore `json:"verification"`
}

// Factor returns the score of a factor by name.
func (s TaskScores) Factor(name string) (FactorScore, bool) {
	switch name {
	case FactorUncertainty:
		return s.Uncertainty, true
	case FactorCoupling:
		return s.Coupling, true
	case FactorCoordination:
		return s.Coordination, true
	case FactorVerification:
		return s.Verification, true
	}
	return FactorScore{}, false
}

// TaskRisk is the risk evaluation of a unit, kept apart from the scores.
type TaskRisk struct {
	Level         string `json:"level"`
	Reason        string `json:"reason"`
	Environment   string `json:"environment,omitempty"`
	Permissions   string `json:"permissions,omitempty"`
	DataClass     string `json:"data_class,omitempty"`
	Reversibility string `json:"reversibility,omitempty"`
	ImpactScope   string `json:"impact_scope,omitempty"`
}

// ExceptionRequest asks for a model or effort outside the bands.
type ExceptionRequest struct {
	Model               string  `json:"model"`
	Effort              string  `json:"effort"`
	Problem             string  `json:"problem"`
	WhyHighInsufficient string  `json:"why_high_insufficient"`
	ExpectedResult      string  `json:"expected_result"`
	ExtraBudgetUSD      float64 `json:"extra_budget_usd,omitempty"`
}

// TaskAssessment is what the planner delivers per unit. It carries no
// model or effort: the server computes them.
type TaskAssessment struct {
	Outcome            string            `json:"outcome"`
	AcceptanceCriteria []string          `json:"acceptance_criteria"`
	InScope            []string          `json:"in_scope"`
	OutOfScope         []string          `json:"out_of_scope"`
	EntryPoints        []string          `json:"entry_points"`
	FixedDecisions     []string          `json:"fixed_decisions"`
	OpenQuestions      []string          `json:"open_questions"`
	Scores             TaskScores        `json:"scores"`
	Risk               TaskRisk          `json:"risk"`
	ExceptionRequest   *ExceptionRequest `json:"exception_request"`
}

// ScoreEdit audits a change of a score by a person.
type ScoreEdit struct {
	Factor string `json:"factor"`
	Points int    `json:"points"`
	Reason string `json:"reason"`
	Author string `json:"author"`
}

// ExceptionDecision is the decision of a person on an exception request.
type ExceptionDecision struct {
	Approved bool   `json:"approved"`
	Approver string `json:"approver"`
	Reason   string `json:"reason"`
}

// SelectionException is the request of an exception and its decision.
type SelectionException struct {
	Request  ExceptionRequest   `json:"request"`
	Decision *ExceptionDecision `json:"decision,omitempty"`
}

// TaskSelection is the selection computed by the server for a unit.
type TaskSelection struct {
	PolicyVersion  int                 `json:"policy_version"`
	Scores         TaskScores          `json:"scores"`
	Edits          []ScoreEdit         `json:"edits,omitempty"`
	Total          int                 `json:"total"`
	Band           *PolicyBand         `json:"band,omitempty"`
	Model          string              `json:"model,omitempty"`
	Effort         string              `json:"effort,omitempty"`
	Budget         TaskBudget          `json:"budget"`
	Delegation     PolicyDelegation    `json:"delegation"`
	Risk           TaskRisk            `json:"risk"`
	RequiredChecks []string            `json:"required_checks,omitempty"`
	Exception      *SelectionException `json:"exception,omitempty"`
	Status         string              `json:"status"`
	// Problems explain an invalid or unscored status.
	Problems []string `json:"problems,omitempty"`
}

// SelectionSnapshot is the effective selection pinned in a ExecutionTask when
// the task is created; later policy versions do not change it.
type SelectionSnapshot struct {
	TaskSelection
	// AssessedPolicyVersion is the policy version the plan was assessed
	// and reviewed with when it differs from PolicyVersion, the active one
	// the selection was computed again with when the task was created.
	AssessedPolicyVersion int       `json:"assessed_policy_version,omitempty"`
	BudgetEnforce         bool      `json:"budget_enforce"`
	Thresholds            []float64 `json:"thresholds,omitempty"`
	Complexity            string    `json:"complexity,omitempty"`
	Legacy                bool      `json:"legacy,omitempty"`
	// StepOverrides are the agent steps of the unit stage that run with a
	// model fixed by the published flow (model or model_by_complexity)
	// instead of the model of the selection. The circuit records them when
	// the task is created.
	StepOverrides []StepModelOverride `json:"step_overrides,omitempty"`
	// ProposedIgnored keeps a model/effort proposed by the LLM, which the
	// server ignores.
	ProposedIgnored json.RawMessage `json:"proposed_ignored,omitempty"`
}

// BoundLegacy reports whether the snapshot is a legacy one that nevertheless
// binds the unit to a budget: it enforces it and sets a limit (the correction
// unit of an installation without a selection policy). Any other legacy unit
// runs as planned, without limits.
func (s *SelectionSnapshot) BoundLegacy() bool {
	return s != nil && s.Legacy && s.BudgetEnforce && (s.Budget.MaxCostUSD > 0 || s.Budget.MaxMinutes > 0)
}

// StepModelOverride is an agent step of the unit stage whose flow fixes its
// model, which overrides the model of the unit selection for that step.
type StepModelOverride struct {
	Step  string `json:"step"`
	Model string `json:"model"`
}

// ProposedSelection is a model or effort proposed by the planner for a
// unit. The server never uses it; it is kept for the audit.
type ProposedSelection struct {
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
}

// TaskSelectionView is the stored selection of a unit of a plan version.
type TaskSelectionView struct {
	TaskID      string `json:"unit_id"`
	PlanVersion int    `json:"plan_version"`
	Position    int    `json:"position"`
	// ParentTaskID is the task a subtask belongs to; empty for a task.
	ParentTaskID string `json:"parent_task_id,omitempty"`
	// Assessment is the one delivered by the planner; nil when it delivered
	// none.
	Assessment *TaskAssessment `json:"assessment,omitempty"`
	// Selection is the one the active policy version gives the unit: when
	// it was assessed with another version (AssessedPolicyVersion), it is
	// computed again from its stored scores, risk and exception request.
	Selection             TaskSelection      `json:"selection"`
	AssessedPolicyVersion int                `json:"assessed_policy_version,omitempty"`
	ProposedIgnored       *ProposedSelection `json:"proposed_ignored,omitempty"`
	UpdatedAt             time.Time          `json:"updated_at"`
}

// SelectionPolicyVersionView is one version of the selection policy.
type SelectionPolicyVersionView struct {
	Version     int             `json:"version"`
	Status      string          `json:"status"`
	Policy      SelectionPolicy `json:"policy"`
	CreatedBy   string          `json:"created_by,omitempty"`
	CreatedAt   time.Time       `json:"created_at"`
	PublishedBy string          `json:"published_by,omitempty"`
	PublishedAt *time.Time      `json:"published_at,omitempty"`
	// Problems are what keeps a draft from being published.
	Problems []string `json:"problems,omitempty"`
}

// SaveSelectionPolicyDraftRequest replaces the content of the draft,
// creating it when there is none. The draft may be incomplete; it is
// validated on publication.
type SaveSelectionPolicyDraftRequest struct {
	Policy SelectionPolicy `json:"policy"`
	Author string          `json:"author,omitempty"`
}

// PublishSelectionPolicyRequest publishes the draft.
type PublishSelectionPolicyRequest struct {
	Author string `json:"author,omitempty"`
}

// SelectionPolicyPreviewRequest simulates scores -> assignment. Without
// Policy it uses the active version.
type SelectionPolicyPreviewRequest struct {
	Policy     *SelectionPolicy `json:"policy,omitempty"`
	Assessment TaskAssessment   `json:"assessment"`
}

// SelectionPolicyPreviewResponse is the selection the policy would assign.
type SelectionPolicyPreviewResponse struct {
	Selection  TaskSelection `json:"selection"`
	Complexity string        `json:"complexity,omitempty"`
}

// SelectionPolicyValidationError is the 422 for a policy that cannot be
// published.
type SelectionPolicyValidationError struct {
	Code      string   `json:"code"`
	Message   string   `json:"message"`
	RequestID string   `json:"request_id"`
	Problems  []string `json:"problems"`
}

// Enforcement capabilities a runner announces when its agent CLI can impose
// the corresponding control of a selection snapshot.
const (
	CapabilityBudgetCap     = "budget_cap"
	CapabilityDisallowTools = "disallow_tools"
	CapabilityEffort        = "effort"
)

// RequiredCapabilities lists the enforcement capabilities a runner needs to
// run a unit with this snapshot. A nil snapshot (legacy unit) requires none;
// a legacy one whose budget is enforced (a correction when there is no
// policy) only the cost cap.
func RequiredCapabilities(sel *SelectionSnapshot) []string {
	if sel == nil || (sel.Legacy && !sel.BoundLegacy()) {
		return nil
	}
	var out []string
	if sel.BudgetEnforce && sel.Budget.MaxCostUSD > 0 {
		out = append(out, CapabilityBudgetCap)
	}
	if sel.Legacy {
		return out
	}
	if !sel.Delegation.AllowSubagents {
		out = append(out, CapabilityDisallowTools)
	}
	if sel.Effort != "" {
		out = append(out, CapabilityEffort)
	}
	return out
}

// DelegationTools are the tools of Claude Code that launch subagents.
var DelegationTools = []string{"Task", "Agent"}

// EnforcementFor is what the runner imposes on an invocation of a unit with
// this snapshot. remainingUSD is the balance of the cost budget and
// remaining the time left of the time budget, both after what earlier
// invocations spent; a balance already spent still yields a cap (one cent)
// and a minimum limit (one second), so that the CLI stops at once instead of
// running without them. A nil snapshot or a legacy unit imposes nothing,
// except the limits of a legacy one whose budget is enforced.
func EnforcementFor(sel *SelectionSnapshot, remainingUSD float64, remaining time.Duration) *AgentEnforcement {
	if sel == nil || (sel.Legacy && !sel.BoundLegacy()) {
		return nil
	}
	e := &AgentEnforcement{}
	if sel.BudgetEnforce && sel.Budget.MaxCostUSD > 0 {
		e.MaxBudgetUSD = max(remainingUSD, 0.01)
	}
	if sel.BudgetEnforce && sel.Budget.MaxMinutes > 0 {
		e.TimeoutSeconds = max(int(remaining.Seconds()), 1)
	}
	if !sel.Delegation.AllowSubagents && !sel.Legacy {
		e.DisallowedTools = append([]string(nil), DelegationTools...)
	}
	return e
}

// ScoreChange is the new points of one factor of a unit.
type ScoreChange struct {
	Factor string `json:"factor"`
	Points int    `json:"points"`
}

// EditTaskScoresRequest corrects scores of a unit before the plan runs. The
// reason is mandatory; the server recalculates the selection with the active
// policy and audits who changed what.
type EditTaskScoresRequest struct {
	Scores []ScoreChange `json:"scores"`
	// Risk, when set, replaces the risk evaluation of the unit (a plan that
	// predates the policy has none).
	Risk *TaskRisk `json:"risk,omitempty"`
	// WithdrawException drops the exception request of the unit, which
	// then runs with its band: the way out of an exception the active
	// policy no longer allows (invalid) or that was rejected.
	WithdrawException bool   `json:"withdraw_exception,omitempty"`
	Reason            string `json:"reason"`
	Author            string `json:"author,omitempty"`
}

// DecideTaskExceptionRequest approves or rejects the exception request of a
// unit. Rejecting needs a reason.
type DecideTaskExceptionRequest struct {
	Approved bool   `json:"approved"`
	Reason   string `json:"reason"`
	Author   string `json:"author,omitempty"`
}

// TaskSelectionsResponse are the selections of the units of a plan version.
type TaskSelectionsResponse struct {
	PlanVersion int                 `json:"plan_version"`
	Tasks       []TaskSelectionView `json:"units"`
}

// Kinds of TaskBudgetEvent.
const (
	// BudgetThreshold: what the unit spent reached Threshold of a limit of
	// its budget (Dimension).
	BudgetThreshold = "threshold"
	// BudgetPaused: the budget of the unit ran out and the task paused,
	// before launching another invocation or because the runner stopped
	// one at its limit.
	BudgetPaused = "paused"
	// BudgetExtended: a person extended the budget of the unit to resume it.
	BudgetExtended = "extended"
	// BudgetViolation: an invocation of the unit used models the selection
	// does not allow (Models). It is detected afterwards, from the usage
	// reported by the CLI; nothing prevented it.
	BudgetViolation = "violation"
)

// Dimensions of a budget (TaskBudgetEvent.Dimension).
const (
	BudgetCost = "cost"
	BudgetTime = "time"
)

// DefaultBudgetThresholds are the fractions of a limit that emit an event
// when the snapshot fixes none.
var DefaultBudgetThresholds = []float64{0.5, 0.8, 1.0}

// TaskBudgetEvent is something that happened to the budget of a unit of a
// task. Seq numbers the events of the task. SpentUSD and ElapsedMS are what
// the unit had spent, LimitUSD and LimitMinutes its limits then (with the
// extensions). The cost is the estimate reported by the CLI, not the billed
// amount.
type TaskBudgetEvent struct {
	Seq          int       `json:"seq"`
	At           time.Time `json:"at"`
	Task         string    `json:"task"`
	Kind         string    `json:"kind"`
	Dimension    string    `json:"dimension,omitempty"`
	Threshold    float64   `json:"threshold,omitempty"`
	SpentUSD     float64   `json:"spent_usd"`
	LimitUSD     float64   `json:"limit_usd,omitempty"`
	ElapsedMS    int64     `json:"elapsed_ms"`
	LimitMinutes int       `json:"limit_minutes,omitempty"`
	StepID       string    `json:"step_id,omitempty"`
	WorkItemID   string    `json:"work_item_id,omitempty"`
	// Models are the models of a violation that the selection does not
	// allow; Allowed the ones it does.
	Models  []string `json:"models,omitempty"`
	Allowed []string `json:"allowed,omitempty"`
	// ExtraUSD and ExtraMinutes are what an extension added.
	ExtraUSD     float64 `json:"extra_usd,omitempty"`
	ExtraMinutes int     `json:"extra_minutes,omitempty"`
	Author       string  `json:"author,omitempty"`
	Reason       string  `json:"reason,omitempty"`
}

// TaskBudgetView is the consumption of a unit against its budget. Limits
// include the extensions (ExtraUSD, ExtraMinutes); zero is no limit. Enforced
// is a unit the circuit cuts at 100 %: a pinned selection with budget.enforce,
// not legacy. A legacy unit only records its consumption.
type TaskBudgetView struct {
	SpentUSD     float64   `json:"spent_usd"`
	ElapsedMS    int64     `json:"elapsed_ms"`
	LimitUSD     float64   `json:"limit_usd,omitempty"`
	LimitMinutes int       `json:"limit_minutes,omitempty"`
	ExtraUSD     float64   `json:"extra_usd,omitempty"`
	ExtraMinutes int       `json:"extra_minutes,omitempty"`
	Thresholds   []float64 `json:"thresholds,omitempty"`
	Enforced     bool      `json:"enforced"`
	Exhausted    bool      `json:"exhausted,omitempty"`
	Violations   int       `json:"violations,omitempty"`
}

// BudgetPause is a task paused because the budget of a unit ran out
// (ExecutionPause.Budget, with the reason PauseLimit): Dimension is the limit that
// ran out. Resuming needs an extension of that limit that leaves a balance
// (ExecutionHumanResponse.Budget). Resume is the invocation the cut held back,
// sent once a person extends the budget; nil starts the step of the pause
// again. Failure is set when the pause comes from a run that failed for
// another reason and left no balance: the extension then recovers that run
// (as ResumeFailure does) instead of resuming its session as if the budget
// had stopped it.
type BudgetPause struct {
	Dimension    string         `json:"dimension"`
	SpentUSD     float64        `json:"spent_usd"`
	LimitUSD     float64        `json:"limit_usd,omitempty"`
	ElapsedMS    int64          `json:"elapsed_ms"`
	LimitMinutes int            `json:"limit_minutes,omitempty"`
	Resume       *BudgetResume  `json:"resume,omitempty"`
	Failure      *BudgetFailure `json:"failure,omitempty"`
}

// BudgetFailure is the failed run behind a pause for budget: its work item,
// the error kind the runner reported and its message.
type BudgetFailure struct {
	WorkItemID string `json:"work_item_id"`
	ErrorKind  string `json:"error_kind"`
	Message    string `json:"message,omitempty"`
}

// Sources of a ExecutionFinding.
const (
	// FindingSelectionPolicy: an invocation broke the selection pinned in
	// its unit (a subagent with a model it does not allow, or a
	// delegation it bans), detected after the run.
	FindingSelectionPolicy = "selection_policy"
)

// ExecutionFinding is a finding the platform raised on a task, not an agent: it
// names the unit, the step and the work item it comes from.
type ExecutionFinding struct {
	Finding
	Source     string    `json:"source"`
	Task       string    `json:"task,omitempty"`
	StepID     string    `json:"step_id,omitempty"`
	WorkItemID string    `json:"work_item_id,omitempty"`
	At         time.Time `json:"at"`
}

// BudgetResume is an agent invocation held back by the budget: the
// correction of From (a tool or a reviewer) or the reply that resumes the
// session of an agent stopped at its limit (From "human"), on TestedCommit.
type BudgetResume struct {
	From         string `json:"from,omitempty"`
	Max          int    `json:"max,omitempty"`
	TestedCommit string `json:"tested_commit,omitempty"`
	Diagnostics  string `json:"diagnostics,omitempty"`
	Findings     string `json:"findings,omitempty"`
	Reply        string `json:"reply,omitempty"`
}

// BudgetExtension extends the budget of the unit of a budget pause: what it
// adds to each limit. Author is set by the server.
type BudgetExtension struct {
	ExtraUSD     float64 `json:"extra_usd,omitempty"`
	ExtraMinutes int     `json:"extra_minutes,omitempty"`
	Author       string  `json:"author,omitempty"`
}

// CalibrationReport aggregates what the units of the tasks spent against the
// selection they ran with, to calibrate the budgets of the policy. Spent is
// the estimate of the provider, not the amount billed.
type CalibrationReport struct {
	Executions int `json:"tasks"`
	Tasks      int `json:"units"`
	// LegacyTasks ran outside the policy; they are counted under the
	// "legacy" key of every dimension.
	LegacyTasks int                `json:"legacy_units"`
	ByBand      []CalibrationGroup `json:"by_band"`
	ByRisk      []CalibrationGroup `json:"by_risk"`
	ByModel     []CalibrationGroup `json:"by_model"`
	ByEffort    []CalibrationGroup `json:"by_effort"`
	ByPolicy    []CalibrationGroup `json:"by_policy_version"`
}

// CalibrationGroup is the consumption of the units that share Key.
type CalibrationGroup struct {
	Key         string  `json:"key"`
	Tasks       int     `json:"units"`
	Done        int     `json:"done"`
	Failed      int     `json:"failed"`
	Exhausted   int     `json:"exhausted"`
	Violations  int     `json:"violations"`
	Corrections int     `json:"corrections"`
	SpentUSD    float64 `json:"spent_usd"`
	MaxSpentUSD float64 `json:"max_spent_usd"`
	AvgSpentUSD float64 `json:"avg_spent_usd"`
	LimitUSD    float64 `json:"limit_usd,omitempty"`
	// Utilization is SpentUSD / LimitUSD over the units that have a cost limit.
	Utilization float64 `json:"utilization,omitempty"`
	AvgMinutes  float64 `json:"avg_minutes"`
}

// CalibrationFilter narrows the tasks of a calibration report: those of one
// idea and/or created since a time. Since selects tasks by creation, not by
// when they spent: a task counts whole (all its spend) or not at all. The
// zero value is every task.
type CalibrationFilter struct {
	StoryID string
	Since   time.Time
}
