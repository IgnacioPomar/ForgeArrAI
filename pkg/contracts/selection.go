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

// UnitRiskLevels of an assessment. Risk only adds safeguards; it never
// changes the model or the effort.
var UnitRiskLevels = []string{"R0", "R1", "R2", "R3"}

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

// UnitBudget limits a unit; zero means no limit of that kind.
type UnitBudget struct {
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
	Budget UnitBudget `json:"budget"`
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

// PolicyDelegation rules the subagents of an implementation agent.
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

// UnitScores are the four factors of a unit.
type UnitScores struct {
	Uncertainty  FactorScore `json:"uncertainty"`
	Coupling     FactorScore `json:"coupling"`
	Coordination FactorScore `json:"coordination"`
	Verification FactorScore `json:"verification"`
}

// Factor returns the score of a factor by name.
func (s UnitScores) Factor(name string) (FactorScore, bool) {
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

// UnitRisk is the risk evaluation of a unit, kept apart from the scores.
type UnitRisk struct {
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

// UnitAssessment is what the planner delivers per unit. It carries no
// model or effort: the server computes them.
type UnitAssessment struct {
	Outcome            string            `json:"outcome"`
	AcceptanceCriteria []string          `json:"acceptance_criteria"`
	InScope            []string          `json:"in_scope"`
	OutOfScope         []string          `json:"out_of_scope"`
	EntryPoints        []string          `json:"entry_points"`
	FixedDecisions     []string          `json:"fixed_decisions"`
	OpenQuestions      []string          `json:"open_questions"`
	Scores             UnitScores        `json:"scores"`
	Risk               UnitRisk          `json:"risk"`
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

// UnitSelection is the selection computed by the server for a unit.
type UnitSelection struct {
	PolicyVersion  int                 `json:"policy_version"`
	Scores         UnitScores          `json:"scores"`
	Edits          []ScoreEdit         `json:"edits,omitempty"`
	Total          int                 `json:"total"`
	Band           *PolicyBand         `json:"band,omitempty"`
	Model          string              `json:"model,omitempty"`
	Effort         string              `json:"effort,omitempty"`
	Budget         UnitBudget          `json:"budget"`
	Delegation     PolicyDelegation    `json:"delegation"`
	Risk           UnitRisk            `json:"risk"`
	RequiredChecks []string            `json:"required_checks,omitempty"`
	Exception      *SelectionException `json:"exception,omitempty"`
	Status         string              `json:"status"`
	// Problems explain an invalid or unscored status.
	Problems []string `json:"problems,omitempty"`
}

// SelectionSnapshot is the effective selection pinned in a TaskUnit when
// the task is created; later policy versions do not change it.
type SelectionSnapshot struct {
	UnitSelection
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

// UnitSelectionView is the stored selection of a unit of a plan version.
type UnitSelectionView struct {
	UnitID      string `json:"unit_id"`
	PlanVersion int    `json:"plan_version"`
	Position    int    `json:"position"`
	// Assessment is the one delivered by the planner; nil when it delivered
	// none.
	Assessment *UnitAssessment `json:"assessment,omitempty"`
	// Selection is the one the active policy version gives the unit: when
	// it was assessed with another version (AssessedPolicyVersion), it is
	// computed again from its stored scores, risk and exception request.
	Selection             UnitSelection      `json:"selection"`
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
	Assessment UnitAssessment   `json:"assessment"`
}

// SelectionPolicyPreviewResponse is the selection the policy would assign.
type SelectionPolicyPreviewResponse struct {
	Selection  UnitSelection `json:"selection"`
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
// run a unit with this snapshot. A nil snapshot (legacy unit) requires none.
func RequiredCapabilities(sel *SelectionSnapshot) []string {
	if sel == nil || sel.Legacy {
		return nil
	}
	var out []string
	if sel.BudgetEnforce && sel.Budget.MaxCostUSD > 0 {
		out = append(out, CapabilityBudgetCap)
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
// running without them. A nil snapshot or a legacy unit imposes nothing.
func EnforcementFor(sel *SelectionSnapshot, remainingUSD float64, remaining time.Duration) *AgentEnforcement {
	if sel == nil || sel.Legacy {
		return nil
	}
	e := &AgentEnforcement{}
	if sel.BudgetEnforce && sel.Budget.MaxCostUSD > 0 {
		e.MaxBudgetUSD = max(remainingUSD, 0.01)
	}
	if sel.BudgetEnforce && sel.Budget.MaxMinutes > 0 {
		e.TimeoutSeconds = max(int(remaining.Seconds()), 1)
	}
	if !sel.Delegation.AllowSubagents {
		e.DisallowedTools = append([]string(nil), DelegationTools...)
	}
	return e
}

// ScoreChange is the new points of one factor of a unit.
type ScoreChange struct {
	Factor string `json:"factor"`
	Points int    `json:"points"`
}

// EditUnitScoresRequest corrects scores of a unit before the plan runs. The
// reason is mandatory; the server recalculates the selection with the active
// policy and audits who changed what.
type EditUnitScoresRequest struct {
	Scores []ScoreChange `json:"scores"`
	// Risk, when set, replaces the risk evaluation of the unit (a plan that
	// predates the policy has none).
	Risk *UnitRisk `json:"risk,omitempty"`
	// WithdrawException drops the exception request of the unit, which
	// then runs with its band: the way out of an exception the active
	// policy no longer allows (invalid) or that was rejected.
	WithdrawException bool   `json:"withdraw_exception,omitempty"`
	Reason            string `json:"reason"`
	Author            string `json:"author,omitempty"`
}

// DecideUnitExceptionRequest approves or rejects the exception request of a
// unit. Rejecting needs a reason.
type DecideUnitExceptionRequest struct {
	Approved bool   `json:"approved"`
	Reason   string `json:"reason"`
	Author   string `json:"author,omitempty"`
}

// UnitSelectionsResponse are the selections of the units of a plan version.
type UnitSelectionsResponse struct {
	PlanVersion int                 `json:"plan_version"`
	Units       []UnitSelectionView `json:"units"`
}
