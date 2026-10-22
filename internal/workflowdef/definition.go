// Package workflowdef parses, validates and evaluates the versioned workflows
// stored in definition_json. Four schemas are understood: v1 (a phase_type
// and a flat list of steps), v2 (development flows with a "unit" stage that
// repeats per unit of development, a "final" stage that runs once, and the
// tools they run), v3 (v2 plus a delivery policy and explicit checks) and v4
// (v3 for the branch-per-idea lifecycle: each unit is published into the
// idea branch and the idea is finalized; the flow never integrates).
// Evaluation is deterministic: it never runs code contained in a definition,
// and "when" is a closed set of predicates.
package workflowdef

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

var (
	ErrInvalidDefinition = errors.New("workflow: invalid definition_json")
)

// Schema versions understood. SchemaVersion is the current one.
const (
	SchemaVersionPhases = 1
	// SchemaVersionWorkflow (v2) is interpreted only for tasks that already
	// exist; its policy is derived as legacy.
	SchemaVersionWorkflow = 2
	// SchemaVersionChecks (v3) adds the policy and the explicit checks. Its
	// final stage may integrate automatically (KindIntegrate).
	SchemaVersionChecks = 3
	// SchemaVersionStoryBranch (v4) keeps the policy and the checks of v3 for the
	// branch-per-idea lifecycle: it replaces integrate with publish_unit and
	// finalize_idea, and the integration into the target branch is an
	// explicit operation outside the flow.
	SchemaVersionStoryBranch = 4
	// SchemaVersion (v5) is v4 with the agile vocabulary: the repeating stage
	// is "task" and the closing steps and gates are publish_task and
	// finalize_story. Schemas 1 to 4 are still read (see Parse), and v4 is
	// still published.
	SchemaVersion = 5
)

type Kind string

const (
	KindAgent Kind = "agent"
	KindHuman Kind = "human"
	KindTool  Kind = "tool"
	// KindIntegrate (v2 and v3, final stage only) integrates the delivered
	// commits. Schema v4 rejects it.
	KindIntegrate Kind = "integrate"
	// KindPublishTask (v4, unit stage only) publishes the approved unit into
	// the idea branch as one squashed commit. Without it, the unit is
	// published after the last step of its stage.
	KindPublishTask Kind = "publish_task"
	// KindFinalizeStory (v4, final stage only) leaves the idea ready to
	// integrate once the final evidence is current; it never touches the
	// target branch. Without it, the idea is finalized after the last step
	// of the final stage.
	KindFinalizeStory Kind = "finalize_story"
)

// terminalKinds maps the stage of each step that closes it in a v4
// definition: at most one per stage, nothing follows it, and it waits for
// every producer of a required check of the stage.
var terminalKinds = map[Kind]Stage{KindPublishTask: StageTask, KindFinalizeStory: StageFinal}

type PhaseType string

const (
	PhaseDesign        PhaseType = "design"
	PhasePlanning      PhaseType = "planning"
	PhaseSpecification PhaseType = "specification"
	PhaseDevelopment   PhaseType = "development"
	PhaseDocumentation PhaseType = "documentation"
)

// PhaseTypes lists the phase types a workflow or plan may reference.
var PhaseTypes = []PhaseType{PhaseDesign, PhasePlanning, PhaseSpecification, PhaseDevelopment, PhaseDocumentation}

// Stage of a v2 definition. "unit" repeats for every approved unit of
// development; "final" runs once after the last unit.
type Stage string

const (
	StageTask  Stage = "task"
	StageFinal Stage = "final"
)

// Session policies of an agent step.
const (
	// SessionTask shares the single session of the unit.
	SessionTask = "task"
	// SessionNew starts a fresh session (the default).
	SessionNew = "new"
)

// OutputFindings marks an agent whose output is a validated list of findings.
const OutputFindings = "findings"

// Severities of a finding. Without an explicit list, on_findings reacts to
// DefaultFindingSeverities.
const (
	SeverityBlocker = "blocker"
	SeverityShould  = "should"
	SeverityNit     = "nit"
)

var (
	FindingSeverities        = []string{SeverityBlocker, SeverityShould, SeverityNit}
	DefaultFindingSeverities = []string{SeverityBlocker, SeverityShould}
)

// Definition is definition_json. v1 uses PhaseType and Steps; v2 uses Unit,
// Final and Tools. Mixing both is rejected by Validate.
type Definition struct {
	SchemaVersion int       `json:"schema_version"`
	PhaseType     PhaseType `json:"phase_type,omitempty"`
	Steps         []Step    `json:"steps,omitempty"`

	Task  []Step             `json:"task,omitempty"`
	Final []Step             `json:"final,omitempty"`
	Tools map[string]ToolDef `json:"tools,omitempty"`

	// v3 and v4: the delivery profile and the quality checks.
	Policy string              `json:"policy,omitempty"`
	Checks map[string]CheckDef `json:"checks,omitempty"`

	// v4: the checks run at each checkpoint of the idea branch lifecycle
	// (see GateOf for the defaults of an omitted gate).
	Gates *Gates `json:"gates,omitempty"`
}

type Step struct {
	ID          string    `json:"id"`
	Kind        Kind      `json:"kind"`
	AgentType   string    `json:"agent_type,omitempty"`
	Tool        string    `json:"tool,omitempty"`
	After       []string  `json:"after,omitempty"`
	When        Predicate `json:"when,omitempty"`
	Inputs      []string  `json:"inputs,omitempty"`
	Outputs     []string  `json:"outputs,omitempty"`
	MaxAttempts int       `json:"max_attempts,omitempty"`

	// v2 only.

	// Prompt is "key@version" of a published prompt (agent).
	Prompt string `json:"prompt,omitempty"`
	// Session is SessionTask or SessionNew (agent; default new).
	Session string `json:"session,omitempty"`
	// Output is OutputFindings for an adversary (agent).
	Output string `json:"output,omitempty"`
	// Model is "unit" (the model approved in the plan, the default), or a
	// fixed model. ModelByComplexity maps low|medium|high to a model or
	// "unit". They are mutually exclusive (agent).
	Model             string            `json:"model,omitempty"`
	ModelByComplexity map[string]string `json:"model_by_complexity,omitempty"`
	// Optional steps do not hold back the flow when they fail.
	Optional bool `json:"optional,omitempty"`
	// OnFail sends a failing tool's diagnostics back to an agent (tool).
	OnFail *OnFail `json:"on_fail,omitempty"`
	// OnFindings sends the blocking findings of an adversary back to an
	// agent (agent with Output findings).
	OnFindings *OnFindings `json:"on_findings,omitempty"`

	// v3 and v4.

	// Check is the id of the check this step produces.
	Check string `json:"check,omitempty"`
}

// OnFail resumes the session of FeedbackTo with the diagnostics of the
// failing tool, at most MaxAttempts times.
type OnFail struct {
	FeedbackTo  string `json:"feedback_to"`
	MaxAttempts int    `json:"max_attempts"`
}

// OnFindings resumes the session of FeedbackTo with the findings whose
// severity is listed (DefaultFindingSeverities when empty).
type OnFindings struct {
	FeedbackTo  string   `json:"feedback_to"`
	MaxAttempts int      `json:"max_attempts"`
	Severity    []string `json:"severity,omitempty"`
}

// ToolDef is a command run by the runner without AI. Command is split into
// arguments by SplitCommand; it never goes through a shell.
type ToolDef struct {
	Command        string `json:"command"`
	Evaluator      string `json:"evaluator,omitempty"` // default exit-code
	TimeoutSeconds int    `json:"timeout_seconds,omitempty"`
	// Commit marks tools that modify the tree: their changes are committed.
	Commit bool `json:"commit,omitempty"`
}

type IssueCode string

const (
	IssueUnsupportedSchema IssueCode = "unsupported_schema_version"
	IssueUnknownPhaseType  IssueCode = "unknown_phase_type"
	IssueNoSteps           IssueCode = "no_steps"
	IssueMissingStepID     IssueCode = "missing_step_id"
	IssueInvalidStepID     IssueCode = "invalid_step_id"
	IssueDuplicateStep     IssueCode = "duplicate_step"
	IssueUnknownKind       IssueCode = "unknown_kind"
	IssueMissingAgentType  IssueCode = "missing_agent_type"
	IssueMissingTool       IssueCode = "missing_tool"
	IssueUnknownPredicate  IssueCode = "unknown_predicate"
	IssueUnknownDependency IssueCode = "unknown_dependency"
	IssueSelfDependency    IssueCode = "self_dependency"
	IssueCycle             IssueCode = "cycle"
	IssueInvalidAttempts   IssueCode = "invalid_max_attempts"

	// v2.
	IssueFieldNotInSchema      IssueCode = "field_not_in_schema"
	IssueFieldNotForKind       IssueCode = "field_not_for_kind"
	IssueMisplacedStep         IssueCode = "misplaced_step"
	IssueCrossStageDependency  IssueCode = "cross_stage_dependency"
	IssueMissingPrompt         IssueCode = "missing_prompt"
	IssueInvalidPrompt         IssueCode = "invalid_prompt"
	IssueInvalidSession        IssueCode = "invalid_session"
	IssueInvalidOutput         IssueCode = "invalid_output"
	IssueInvalidModel          IssueCode = "invalid_model"
	IssueUnknownTool           IssueCode = "unknown_tool"
	IssueInvalidTool           IssueCode = "invalid_tool"
	IssueMissingFeedbackTarget IssueCode = "missing_feedback_target"
	IssueUnknownFeedbackTarget IssueCode = "unknown_feedback_target"
	IssueInvalidFeedbackTarget IssueCode = "invalid_feedback_target"
	IssueFeedbackWithoutOutput IssueCode = "feedback_without_findings_output"
	IssueInvalidSeverity       IssueCode = "invalid_severity"

	// v3.
	IssueMissingPolicy IssueCode = "missing_policy"
	IssueUnknownPolicy IssueCode = "unknown_policy"
	IssueMissingChecks IssueCode = "missing_checks"
	IssueInvalidCheck  IssueCode = "invalid_check"
	// IssueInvalidRequiredWhen is a required_when that is not known before
	// running (only risk:<level> and complexity:<level> are).
	IssueInvalidRequiredWhen IssueCode = "invalid_required_when"
	IssueUnknownCheck        IssueCode = "unknown_check"
	IssueCheckProducedTwice  IssueCode = "check_produced_twice"
	IssueCheckNotProduced    IssueCode = "check_not_produced"
	IssueCheckWrongStage     IssueCode = "check_wrong_stage"
	IssueCheckWrongKind      IssueCode = "check_wrong_kind"
	// IssueCheckSkippable is a required check whose producer may not run.
	IssueCheckSkippable         IssueCode = "check_skippable"
	IssuePolicyRequirement      IssueCode = "policy_requirement_missing"
	IssueIntegrateNotGated      IssueCode = "integrate_not_gated"
	IssueFinalModifierUnchecked IssueCode = "final_modifier_unchecked"
	// IssueSchemaNotPublishable is only reported by ValidatePublishable.
	IssueSchemaNotPublishable IssueCode = "schema_not_publishable"

	// v4.

	// IssueIntegrateRemoved is an integrate step in a v4 definition: the
	// integration into the target branch is explicit, not a step.
	IssueIntegrateRemoved IssueCode = "integrate_removed"
	// IssueTerminalNotLast is a publish_unit or finalize_idea step that does
	// not run after every other step of its stage (and so after the
	// producers of its checks).
	IssueTerminalNotLast IssueCode = "terminal_not_last"
	// IssueInvalidGate is a malformed gate.
	IssueInvalidGate IssueCode = "invalid_gate"
	// IssueGateTypeNotProduced is a type in check_types that no check of
	// the flow, produced by one of its steps, has.
	IssueGateTypeNotProduced IssueCode = "gate_type_not_produced"
)

// Issue is one validation problem. StepID locates it in a step; Tool in an
// entry of "tools"; both are empty for problems of the definition itself.
type Issue struct {
	StepID string
	Code   IssueCode
	Detail string
	Tool   string
	// Check locates it in an entry of "checks".
	Check string
	// Gate locates it in an entry of "gates".
	Gate string
}

// ValidationError reports every problem found, not only the first one.
type ValidationError struct {
	Issues []Issue
}

func (e *ValidationError) Unwrap() error { return ErrInvalidDefinition }

func (e *ValidationError) Error() string {
	parts := make([]string, 0, len(e.Issues))
	for _, issue := range e.Issues {
		where := issue.StepID
		if where == "" && issue.Tool != "" {
			where = "tool:" + issue.Tool
		}
		if where == "" && issue.Check != "" {
			where = "check:" + issue.Check
		}
		if where == "" && issue.Gate != "" {
			where = "gate:" + issue.Gate
		}
		parts = append(parts, fmt.Sprintf("%s(%s)", issue.Code, where))
	}
	return "invalid workflow: " + strings.Join(parts, ", ")
}

// Parse decodes definition_json strictly: unknown fields and trailing data
// are rejected so no executable or unreviewed content can hide in a
// definition. Decoding errors wrap ErrInvalidDefinition.
func Parse(data []byte) (Definition, error) {
	data = legacyDefinition(data)
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var def Definition
	if err := dec.Decode(&def); err != nil {
		return Definition{}, fmt.Errorf("%w: %v", ErrInvalidDefinition, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Definition{}, fmt.Errorf("%w: unexpected data after the definition", ErrInvalidDefinition)
	}
	return def, nil
}

// StageSteps returns the steps of a stage. v1 definitions have a single flat
// list that is returned whatever the stage.
func (d Definition) StageSteps(stage Stage) []Step {
	if d.SchemaVersion == SchemaVersionPhases {
		return d.Steps
	}
	if stage == StageFinal {
		return d.Final
	}
	return d.Task
}

// Step looks a step up by id across all stages.
func (d Definition) Step(id string) (Step, Stage, bool) {
	for _, group := range d.stages() {
		for _, s := range group.steps {
			if s.ID == id {
				return s, group.name, true
			}
		}
	}
	return Step{}, "", false
}

type stageSteps struct {
	name  Stage
	steps []Step
}

// stages lists the step groups of the definition in execution order.
func (d Definition) stages() []stageSteps {
	if d.SchemaVersion == SchemaVersionPhases {
		return []stageSteps{{"", d.Steps}}
	}
	return []stageSteps{{StageTask, d.Task}, {StageFinal, d.Final}}
}

// declaresChecks reports whether the definition declares its policy and
// checks (v3 and v4) instead of deriving them (v2).
func (d Definition) declaresChecks() bool {
	return d.SchemaVersion >= SchemaVersionChecks
}

// StoryBranchLifecycle reports whether the definition is for the branch-per-story
// lifecycle (v4, and v5 that renames it): publish_task, finalize_story and
// gates.
func (d Definition) StoryBranchLifecycle() bool {
	return d.SchemaVersion >= SchemaVersionStoryBranch
}

// Scope is the scope of the checks that run in the stage: "unit" for the
// task stage (the scope keeps its name: it is written in the evidence) and
// "final" for the final stage.
func (s Stage) Scope() string {
	if s == StageTask {
		return ScopeUnit
	}
	return ScopeFinal
}
