// Package contracts contains the versioned public wire types shared by server
// and runner. These types must not import server implementation packages.
package contracts

import (
	"encoding/json"
	"time"
)

// NextActionRequest identifies a runner asking the control plane for work.
type NextActionRequest struct {
	RunnerID string `json:"runner_id"`
	// Capabilities lists the action kinds and adapters the runner supports
	// (see Capability*). A runner that announces none is offered any item.
	Capabilities []string `json:"capabilities,omitempty"`
	// Agents lists the CLIs detected on the runner, with versions and models.
	Agents []AgentInfo `json:"agents,omitempty"`
}

// RunnerAction is the public envelope for a leased unit of work. ID is the
// work item id; Kind is the step kind (agent or tool). ID and Attempt together
// identify the leased attempt: results of an older attempt are rejected.
type RunnerAction struct {
	ID             string    `json:"id"`
	Kind           string    `json:"kind"`
	LeaseExpiresAt time.Time `json:"lease_expires_at"`
	InputGitCommit string    `json:"input_git_commit"`
	Attempt        int       `json:"attempt"`

	TaskID string `json:"task_id,omitempty"`
	StepID string `json:"step_id,omitempty"` // id of the step in the flow of the task: implement, unit_tests, integrate…
	Round  int    `json:"round,omitempty"`   // correction round of the unit, 0 for the first implementation
	// MaxCorrections is the visible correction limit of the task.
	MaxCorrections int        `json:"max_corrections,omitempty"`
	Workspace      *Workspace `json:"workspace,omitempty"`
	Tool           *ToolSpec  `json:"tool,omitempty"`
	Agent          *AgentSpec `json:"agent,omitempty"`
	// Integrate is set on KindIntegrate actions.
	Integrate *IntegrateSpec `json:"integrate,omitempty"`
	// PublishUnit is set on KindPublishUnit actions.
	PublishUnit *PublishUnitSpec `json:"publish_unit,omitempty"`

	// IdeaID is set by the planning phase; its actions carry Plan or Review.
	IdeaID string      `json:"idea_id,omitempty"`
	Plan   *PlanSpec   `json:"plan,omitempty"`
	Review *ReviewSpec `json:"review,omitempty"`
}

// Workspace locates the code the action works on. The runner keeps one
// worktree per task on Branch, created from BaseRef. A ReadOnly workspace is
// a detached checkout of BaseRef (a commit, or Branch when empty) that must
// stay clean. RepoPath is a repository on the runner; without it, RepoURL is
// the git URL of the primary source repository of the notebook. It is not
// cloned: it must be the origin of the repository the runner runs in, which
// the runner fetches and whose worktrees it uses. Branch names in BaseRef
// (and in Branch of a ReadOnly workspace) then refer to the remote branches.
// With neither, the action has no repository.
type Workspace struct {
	RepoPath string `json:"repo_path"`
	RepoURL  string `json:"repo_url,omitempty"`
	Branch   string `json:"branch"`
	BaseRef  string `json:"base_ref"`
	ReadOnly bool   `json:"read_only,omitempty"`
	// IdeaBranch makes Branch the branch of an idea (LifecycleIdeaBranchV1):
	// the runner creates it from the exact tip of BaseRef, atomically and
	// with a numeric suffix if the name is taken, instead of taking it as
	// it finds it. IdeaBaseSHA is set once the runner reported the branch
	// created: Branch then exists and is only reused.
	IdeaBranch  bool   `json:"idea_branch,omitempty"`
	IdeaBaseSHA string `json:"idea_base_sha,omitempty"`
	// Unit is the unit the action works on in LifecycleIdeaBranchV1: it runs
	// in a worktree of its own, on the branch of the unit, not on Branch.
	Unit *WorkspaceUnit `json:"unit,omitempty"`
	// ContextRepos are further repositories of the notebook (docs, specs)
	// that the agent may read.
	ContextRepos []ContextRepo `json:"context_repos,omitempty"`
}

// WorkspaceUnit is the unit of a task with a branch per idea. Its branch
// (agent_<yyyymmddThhmmss>) is created by the runner from Base, the
// published tip of the branch of the idea (its current tip when empty),
// atomically and with a numeric suffix if the name is taken. Branch is set
// once the runner reported the branch created: it is then only reused.
type WorkspaceUnit struct {
	Index  int    `json:"index"` // 1-based
	ID     string `json:"id"`
	Base   string `json:"base,omitempty"`
	Branch string `json:"branch,omitempty"`
	// Candidate is set on the checks of the publish_unit gate: the squashed
	// candidate of the unit (PublishUnitOutput.Candidate). The action runs
	// in a detached worktree of it, <workdir>/tasks/<task>/units/<n>/publish,
	// not on the branch of the unit.
	Candidate string `json:"candidate,omitempty"`
}

// ContextRepo is a repository passed to the agent as additional context.
type ContextRepo struct {
	Role   string `json:"role"`
	URL    string `json:"url"`
	Branch string `json:"branch"`
	Label  string `json:"label,omitempty"`
}

// KindIntegrate is the deterministic step that brings a delivered task into
// its base branch in the runner repository. It never pushes.
const KindIntegrate = "integrate"

// CapabilityIntegrate is announced by runners that run KindIntegrate, so an
// older runner never receives it.
const CapabilityIntegrate = "integrate"

// CapabilityIntegrateChecked is announced by runners that run the phases of
// a checked integration (IntegratePrepare, IntegrateAdvance), so an older
// runner never receives them.
const CapabilityIntegrateChecked = "integrate-checked"

// Kinds of the steps of the lifecycle with a branch per idea
// (LifecycleIdeaBranchV1), run by the runner that holds the repository.
const (
	// KindPublishUnit squashes the approved branch of a unit into one
	// commit on the branch of the idea.
	KindPublishUnit = "publish_unit"
	// KindIntegrationPrepare creates the candidate of the merge --no-ff of
	// the idea into its target branch, without moving the target.
	KindIntegrationPrepare = "integration_prepare"
	// KindIntegrationPublish advances the target branch to the candidate.
	KindIntegrationPublish = "integration_publish"
	// KindResolveConflicts is the agent that resolves the conflicts of a
	// candidate.
	KindResolveConflicts = "resolve_conflicts"
	// KindCleanupIdea removes the worktrees, branches and references an
	// archived idea no longer needs.
	KindCleanupIdea = "cleanup_idea"
)

// CapabilityIdeaBranches is announced by runners that run the kinds above,
// so an older runner never receives them.
const CapabilityIdeaBranches = "idea-branches"

// Phases of the publication of a unit (PublishUnitSpec.Phase). Prepare
// creates the squashed candidate without moving the branch of the idea;
// advance moves it from the expected tip to the candidate with
// compare-and-swap and removes the branch and worktrees of the unit.
const (
	PublishPrepare = "prepare"
	PublishAdvance = "advance"
)

// PublishUnitSpec asks the runner holding the branches of a task to publish
// the approved branch of a unit, UnitBranch at SourceTip, into the branch of
// the idea as one commit (a squash) whose only parent is ExpectedTip, the
// published tip of the idea. The commit is titled Title, with the trailers
// Forge-Idea, Forge-Unit, Forge-Operation, Forge-Source-Branch and
// Forge-Source-Tip, and it is the same commit every time the same tip is
// published. OperationID identifies the publication: it is derived from the
// branch of the idea, the unit and SourceTip. PrivateRef keeps SourceTip
// once the branch of the unit is removed.
type PublishUnitSpec struct {
	Phase       string `json:"phase"`
	OperationID string `json:"operation_id"`
	IdeaID      string `json:"idea_id,omitempty"`
	UnitID      string `json:"unit_id"`
	Title       string `json:"title"`
	IdeaBranch  string `json:"idea_branch"`
	ExpectedTip string `json:"expected_tip"`
	UnitBranch  string `json:"unit_branch"`
	SourceTip   string `json:"source_tip"`
	PrivateRef  string `json:"private_ref"`
	// Candidate is the commit prepare created (advance).
	Candidate string `json:"candidate,omitempty"`
}

// Outcomes of a publish_unit action besides OutcomePrepared.
const (
	// OutcomePublished: the branch of the idea is at the candidate, and the
	// branch and worktrees of the unit are gone.
	OutcomePublished = "published"
	// OutcomeNoChanges: the unit leaves the tree of the idea as it was;
	// nothing is committed, and the branch and worktrees of the unit are
	// gone.
	OutcomeNoChanges = "no_changes"
	// OutcomeIdeaMoved: the branch of the idea is not at the expected tip
	// (nor at the candidate); nothing was touched.
	OutcomeIdeaMoved = "idea_moved"
	// OutcomeBlocked: the branch of the idea is checked out in a worktree
	// with uncommitted changes and cannot advance; nothing was touched.
	OutcomeBlocked = "blocked"
)

// PublishUnitOutput is the result of a publish_unit action. Candidate is the
// squashed commit (prepared, published) and CandidateTree its tree, which is
// SourceTree, the tree of the source tip; IdeaTip is the tip of the branch of
// the idea after the action (the one found when it moved). Reason explains
// no_changes, idea_moved and blocked. Cleaned lists what was removed (the
// worktrees and the branch of the unit) and Warnings what was left and why.
type PublishUnitOutput struct {
	Outcome       string   `json:"outcome"`
	Candidate     string   `json:"candidate,omitempty"`
	CandidateTree string   `json:"candidate_tree,omitempty"`
	SourceTree    string   `json:"source_tree,omitempty"`
	IdeaTip       string   `json:"idea_tip,omitempty"`
	PrivateRef    string   `json:"private_ref,omitempty"`
	Reason        string   `json:"reason,omitempty"`
	Cleaned       []string `json:"cleaned,omitempty"`
	Warnings      []string `json:"warnings,omitempty"`
}

// Phases of a checked integration. Prepare rebases the single commit of the
// task on the current tip of the base without moving it, so the candidate
// can be checked; advance then moves the base to the candidate only if it
// is still at the expected tip (compare-and-swap), never rebasing again. An
// empty phase is the one-shot integration of runners and tasks before
// checked integration.
const (
	IntegratePrepare = "prepare"
	IntegrateAdvance = "advance"
)

// IntegrateSpec asks the runner holding the task branch to integrate Commit
// (the delivered or green commit) into TargetBranch (the BaseRef of the task).
type IntegrateSpec struct {
	TargetBranch string `json:"target_branch"`
	Commit       string `json:"commit"`
	// Units is the number of units of development of the task (one commit
	// each); 0 for a task without units.
	Units int `json:"units,omitempty"`
	// Phase is IntegratePrepare, IntegrateAdvance or empty (one-shot).
	// Prepare integrates Commit; advance moves the base from ExpectedBase
	// to Candidate, both taken from the output of prepare.
	Phase        string `json:"phase,omitempty"`
	ExpectedBase string `json:"expected_base,omitempty"`
	Candidate    string `json:"candidate,omitempty"`
}

// Integration outcome and modes. OutcomeIntegrated is final; prepared and
// base_moved only come from the phases of a checked integration.
const (
	OutcomeIntegrated   = "integrated"
	OutcomePrepared     = "prepared"   // the candidate is ready to be checked; the base did not move
	OutcomeBaseMoved    = "base_moved" // advance found the base off the expected tip and left it
	IntegrateModeCommit = "commit"     // the single commit is now on the base branch
	IntegrateModeBranch = "branch"     // the task branch is left in the repository
)

// IntegrateOutput is the result of an integrate action. Commit is the final
// commit on the base branch (commit mode) or the tip of Branch (branch
// mode); Reason says why it fell back to branch mode. A prepared candidate
// is in commit mode with Commit = Candidate, not yet on the base.
type IntegrateOutput struct {
	Outcome string `json:"outcome"`
	Mode    string `json:"mode"`
	Branch  string `json:"branch"`
	Commit  string `json:"commit"`
	Commits int    `json:"commits"`
	Reason  string `json:"reason,omitempty"`
	// Candidate is the single commit rebased on BaseTip, now the tip of
	// the task branch (prepare, advance).
	Candidate string `json:"candidate,omitempty"`
	// BaseTip is the tip of the base the candidate is on (prepare), the
	// new tip (advance) or the one found when the base moved (Moved).
	BaseTip string `json:"base_tip,omitempty"`
	// PatchID and CommitPatchID are the git patch-id --stable of the
	// candidate and of the commit it was prepared from (prepare): equal
	// when rebasing did not change the change.
	PatchID       string `json:"patch_id,omitempty"`
	CommitPatchID string `json:"commit_patch_id,omitempty"`
	// Moved reports that advance found the base off ExpectedBase and did
	// not touch it (OutcomeBaseMoved): the candidate must be prepared again.
	Moved bool `json:"moved,omitempty"`
}

// Evaluators the runner knows how to apply to a tool run.
const (
	EvaluatorGoTestJSON = "go-test-json"
	EvaluatorExitCode   = "exit-code"
)

// ToolSpec describes a command run by the runner without AI. An empty
// TargetCommit means the tip of the workspace branch (or BaseRef).
type ToolSpec struct {
	Command        []string `json:"command"`
	Dir            string   `json:"dir,omitempty"` // relative to the workspace
	TimeoutSeconds int      `json:"timeout_seconds,omitempty"`
	Evaluator      string   `json:"evaluator"`
	TargetCommit   string   `json:"target_commit,omitempty"`
	// Commit asks the runner to commit what the command changed (a
	// formatter, an autofix) and to report it in ToolOutput.Commit.
	Commit bool `json:"commit,omitempty"`
	// UnitBase is the commit the current unit started from, when the tool
	// runs in the unit stage: what the tool commits is squashed into the
	// commit of the unit, which stays one commit. Unused with a branch per
	// idea, whose units keep their commits until they are published.
	UnitBase string `json:"unit_base,omitempty"`
}

// AgentSpec describes an agent intervention. A correction resumes SessionID
// with the previous handoff, the tested commit and the diagnostic.
type AgentSpec struct {
	AgentType       string          `json:"agent_type"`
	Model           string          `json:"model,omitempty"`
	Spec            string          `json:"spec"`
	SessionID       string          `json:"session_id,omitempty"`
	Resume          bool            `json:"resume,omitempty"`
	PreviousHandoff json.RawMessage `json:"previous_handoff,omitempty"`
	TestedCommit    string          `json:"tested_commit,omitempty"`
	Diagnostics     string          `json:"diagnostics,omitempty"`
	// TestCommand is what the platform will run on the delivered commit.
	TestCommand []string `json:"test_command,omitempty"`
	// Effort is the effort level of the agent CLI; empty is its default.
	Effort string `json:"effort,omitempty"`
	// Unit is the unit of development to implement, when the task has
	// units. UnitBase is the commit where the unit started: the runner
	// squashes the commits of the unit into one on top of it (empty: HEAD
	// before the agent runs). With a branch per idea (Workspace.Unit) they
	// are not squashed: the unit is published as one commit. PreviousUnits
	// summarise the units already done.
	Unit          *AgentUnit    `json:"unit,omitempty"`
	UnitBase      string        `json:"unit_base,omitempty"`
	PreviousUnits []UnitSummary `json:"previous_units,omitempty"`
	// Prompt is rendered by the server from the versioned template
	// PromptRef, whose text hashes to PromptSha256. The runner replaces
	// {{handoff_path}}, which only it knows. Empty: the runner builds its
	// built-in prompt from the fields above.
	Prompt       string `json:"prompt,omitempty"`
	PromptRef    string `json:"prompt_ref,omitempty"`
	PromptSha256 string `json:"prompt_sha256,omitempty"`
	// Output is the structured output the step produces besides its
	// delivery: "findings" (an adversary: the handoff carries findings and
	// the agent may deliver without a new commit). Empty: a plain delivery.
	Output string `json:"output,omitempty"`
	// HumanReply is set, with Resume, when the session goes on after the
	// agent stopped with needs_human: the answers or the decision of the
	// person, rendered by the server. TestedCommit is then where the agent
	// stopped.
	HumanReply string `json:"human_reply,omitempty"`
	// ResetTo, on the agent that starts a unit after a redesign, is the
	// commit the worktree goes back to before the agent runs (UnitBase,
	// the last green commit). What the worktree held past it stays under
	// refs/forge/abandoned/<task>/.
	ResetTo string `json:"reset_to,omitempty"`
}

// Tool outcomes. A failed test is a valid tool result, not a runner failure.
const (
	OutcomeTestsPassed    = "tests_passed"
	OutcomeTestsFailed    = "tests_failed"
	OutcomeExecutionError = "execution_error"
	OutcomeDelivered      = "delivered"
	// OutcomeNeedsHuman is an agent that stops to ask the human something
	// or to request a redesign (AgentOutput.NeedsHuman).
	OutcomeNeedsHuman = "needs_human"
)

// ToolOutput is the result published for a tool action.
type ToolOutput struct {
	Outcome string `json:"outcome"`
	// Classification refines the outcome: test, build or ambiguous for
	// tests_failed; timeout, cancelled, start_failed, workspace or
	// refs_moved (the tool touched refs the unit must not) for
	// execution_error.
	Classification string `json:"classification,omitempty"`
	ExitCode       int    `json:"exit_code"`
	TargetCommit   string `json:"target_commit"`
	// TargetTree is the git tree of TargetCommit, the tree the tool tested:
	// its evidence is reused on a commit with the same tree.
	TargetTree string    `json:"target_tree,omitempty"`
	Command    []string  `json:"command"`
	StartedAt  time.Time `json:"started_at"`
	EndedAt    time.Time `json:"ended_at"`
	Diagnostic string    `json:"diagnostic,omitempty"` // tail of the relevant output
	LogsRef    string    `json:"logs_ref,omitempty"`
	// Commit is the commit a ToolSpec.Commit tool created on top of
	// TargetCommit; empty when it changed nothing.
	Commit string `json:"commit,omitempty"`
	// TreeChanged: a ToolSpec.Commit tool left changes in the tree without
	// succeeding (failure, timeout, cancellation). Discarded: the runner
	// saved them under refs/forge/abandoned/<task>/ and took the tree back
	// to TargetCommit. Either way the evidence on TargetCommit is not
	// trusted.
	TreeChanged bool `json:"tree_changed,omitempty"`
	Discarded   bool `json:"discarded,omitempty"`
	// IdeaBranch and UnitBranch report the branches the runner created for
	// the task when the tool was the first to need them (see AgentOutput).
	IdeaBranch *IdeaBranchCreated `json:"idea_branch,omitempty"`
	UnitBranch *UnitBranchCreated `json:"unit_branch,omitempty"`
}

// AgentOutput is the result published when an agent delivers.
type AgentOutput struct {
	Outcome   string          `json:"outcome"` // delivered | needs_human
	Commit    string          `json:"commit"`
	SessionID string          `json:"session_id"`
	Handoff   json.RawMessage `json:"handoff"`
	LogsRef   string          `json:"logs_ref,omitempty"`
	// Metrics of the agent CLI, when it reported them.
	CostUSD    *float64 `json:"cost_usd,omitempty"`
	DurationMS *int64   `json:"duration_ms,omitempty"`
	NumTurns   *int     `json:"num_turns,omitempty"`
	// UnitBase is the commit the unit started from (see AgentSpec.UnitBase).
	UnitBase string `json:"unit_base,omitempty"`
	// Findings of an agent whose step outputs findings (an adversary).
	Findings []Finding `json:"findings,omitempty"`
	// IdeaBranch reports the branch of the idea the runner created, until
	// the server has recorded it (Workspace.IdeaBaseSHA).
	IdeaBranch *IdeaBranchCreated `json:"idea_branch,omitempty"`
	// UnitBranch reports the branch of the unit the runner created, until
	// the server has recorded it (WorkspaceUnit.Branch).
	UnitBranch *UnitBranchCreated `json:"unit_branch,omitempty"`
	// NeedsHuman is set with OutcomeNeedsHuman. Commit is then the HEAD
	// where the agent stopped, which may have no new commit.
	NeedsHuman *NeedsHuman `json:"needs_human,omitempty"`
}

// IdeaBranchCreated is the branch of an idea as the runner created it: the
// effective Name (suffixed if the wanted one existed), the Target branch it
// was created from and BaseSHA, the exact tip of the target at that moment.
type IdeaBranchCreated struct {
	Name    string `json:"name"`
	Target  string `json:"target"`
	BaseSHA string `json:"base_sha"`
}

// UnitBranchCreated is the branch of a unit as the runner created it: the
// effective Name and BaseSHA, the published tip of the idea it started from.
type UnitBranchCreated struct {
	Name    string `json:"name"`
	BaseSHA string `json:"base_sha"`
}

// NeedsHuman is what an agent asks before it can go on: questions, or a
// request to redesign the plan. Exactly one of them is set.
type NeedsHuman struct {
	Questions []string         `json:"questions,omitempty"`
	Redesign  *RedesignRequest `json:"redesign_request,omitempty"`
}

// RedesignRequest explains why the plan cannot be implemented as it is and
// proposes how to change it.
type RedesignRequest struct {
	Reason   string `json:"reason"`
	Proposal string `json:"proposal"`
}

// Finding is one problem reported by an adversary. Severity is blocker,
// should or nit.
type Finding struct {
	Severity string `json:"severity"`
	Title    string `json:"title"`
	Detail   string `json:"detail,omitempty"`
	File     string `json:"file,omitempty"`
}

type HeartbeatRequest struct {
	RunnerID   string `json:"runner_id"`
	WorkItemID string `json:"work_item_id"`
	Attempt    int    `json:"attempt,omitempty"`
}

type HeartbeatResponse struct {
	LeaseExpiresAt time.Time `json:"lease_expires_at"`
	// Cancel asks the runner to stop the action and report a "cancelled"
	// failure.
	Cancel bool `json:"cancel,omitempty"`
}

// ResultRequest publishes a result. The Idempotency-Key header is required.
type ResultRequest struct {
	RunnerID       string          `json:"runner_id"`
	WorkItemID     string          `json:"work_item_id"`
	Attempt        int             `json:"attempt,omitempty"`
	InputGitCommit string          `json:"input_git_commit"`
	Output         json.RawMessage `json:"output"`
}

type ResultResponse struct {
	WorkItemID    string `json:"work_item_id"`
	ResultVersion int    `json:"result_version"`
	Replayed      bool   `json:"replayed"`
}

type FailureRequest struct {
	RunnerID   string `json:"runner_id"`
	WorkItemID string `json:"work_item_id"`
	Attempt    int    `json:"attempt,omitempty"`
	ErrorKind  string `json:"error_kind"`
	Retryable  bool   `json:"retryable"`
	Message    string `json:"message,omitempty"`
}

// ErrorResponse is the body of every non-2xx API response.
type ErrorResponse struct {
	Code      string `json:"code"`
	Message   string `json:"message,omitempty"`
	RequestID string `json:"request_id"`
}

// AgentInfo describes an agent CLI detected on a runner: what it is, which
// version and which models the runner offers through it. Models empty means
// the CLI's own default.
type AgentInfo struct {
	CLI     string   `json:"cli"`
	Version string   `json:"version,omitempty"`
	Models  []string `json:"models,omitempty"`
}

// AgentUnit is the unit of development an agent implements: Index (1-based)
// of Total, with its own scope in Spec.
type AgentUnit struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Index int    `json:"index"`
	Total int    `json:"total"`
	Spec  string `json:"spec,omitempty"`
}

// UnitSummary is a unit already done, as given to the next ones.
type UnitSummary struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Commit  string `json:"commit,omitempty"`
	Summary string `json:"summary,omitempty"`
}
