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

	ExecutionID string `json:"execution_id,omitempty"`
	StepID      string `json:"step_id,omitempty"` // id of the step in the flow of the task: implement, unit_tests, integrate…
	Round       int    `json:"round,omitempty"`   // correction round of the unit, 0 for the first implementation
	// MaxCorrections is the visible correction limit of the task.
	MaxCorrections int        `json:"max_corrections,omitempty"`
	Workspace      *Workspace `json:"workspace,omitempty"`
	Tool           *ToolSpec  `json:"tool,omitempty"`
	Agent          *AgentSpec `json:"agent,omitempty"`
	// Integrate is set on KindIntegrate actions.
	Integrate *IntegrateSpec `json:"integrate,omitempty"`
	// PublishTask is set on KindPublishTask actions.
	PublishTask *PublishTaskSpec `json:"publish_task,omitempty"`
	// SyncTarget is set on KindSyncTarget actions.
	SyncTarget *SyncTargetSpec `json:"sync_target,omitempty"`
	// CreateTaskBranch is set on KindCreateTaskBranch actions.
	CreateTaskBranch *CreateTaskBranchSpec `json:"create_task_branch,omitempty"`
	// MergeTask is set on KindMergeTask actions.
	MergeTask *MergeTaskSpec `json:"merge_task,omitempty"`
	// IntegrationPrepare is set on KindIntegrationPrepare actions.
	IntegrationPrepare *IntegrationPrepareSpec `json:"integration_prepare,omitempty"`
	// IntegrationPublish is set on KindIntegrationPublish actions.
	IntegrationPublish *IntegrationPublishSpec `json:"integration_publish,omitempty"`
	// IntegrationCancel is set on KindIntegrationCancel actions.
	IntegrationCancel *IntegrationCancelSpec `json:"integration_cancel,omitempty"`
	// CleanupStory is set on KindCleanupStory actions.
	CleanupStory *CleanupStorySpec `json:"cleanup_story,omitempty"`
	// ResolveConflicts is set on KindResolveConflicts actions.
	ResolveConflicts *ResolveConflictsSpec `json:"resolve_conflicts,omitempty"`
	// IntegrationAdopt is set on KindIntegrationAdopt actions.
	IntegrationAdopt *IntegrationAdoptSpec `json:"integration_adopt,omitempty"`
	// TaskReport is set on KindTaskReport actions.
	TaskReport *TaskReportSpec `json:"task_report,omitempty"`

	// StoryID is set by the planning phase; its actions carry Plan or Review.
	StoryID string      `json:"story_id,omitempty"`
	Plan    *PlanSpec   `json:"plan,omitempty"`
	Review  *ReviewSpec `json:"review,omitempty"`
	// Elaborate is set on KindElaborate actions.
	Elaborate *ElaborateSpec `json:"elaborate,omitempty"`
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
	// StoryBranch makes Branch the branch of an idea (LifecycleStoryBranchV1):
	// the runner creates it from the exact tip of BaseRef, atomically and
	// with a numeric suffix if the name is taken, instead of taking it as
	// it finds it. StoryBaseSHA is set once the runner reported the branch
	// created: Branch then exists and is only reused.
	StoryBranch  bool   `json:"story_branch,omitempty"`
	StoryBaseSHA string `json:"story_base_sha,omitempty"`
	// StoryExpectedBase is the commit the plan of the idea was written
	// against. When set, the runner does not create the branch if BaseRef no
	// longer resolves to it (base_moved).
	StoryExpectedBase string `json:"story_expected_base,omitempty"`
	// Unit is the unit the action works on in LifecycleStoryBranchV1: it runs
	// in a worktree of its own, on the branch of the unit, not on Branch.
	Task *WorkspaceTask `json:"task,omitempty"`
	// Integration is set on the checks of the integration gate of an idea:
	// they run on its candidate, not on Branch nor on a unit.
	Integration *WorkspaceIntegration `json:"integration,omitempty"`
	// ContextRepos are further repositories of the notebook (docs, specs)
	// that the agent may read.
	ContextRepos []ContextRepo `json:"context_repos,omitempty"`
}

// WorkspaceTask is the unit of a task with a branch per idea. Its branch
// (agent_<yyyymmddThhmmss>) is created by the runner from Base, the
// published tip of the branch of the idea (its current tip when empty),
// atomically and with a numeric suffix if the name is taken. Branch is set
// once the runner reported the branch created: it is then only reused.
type WorkspaceTask struct {
	Index  int    `json:"index"` // 1-based
	ID     string `json:"id"`
	Base   string `json:"base,omitempty"`
	Branch string `json:"branch,omitempty"`
	// Candidate is set on the checks of the publish_task gate: the squashed
	// candidate of the task (PublishTaskOutput.Candidate), or the merge of a
	// Task with Subtasks (MergeTaskOutput.Candidate). The action runs in a
	// detached worktree of it, <workdir>/executions/<execution>/tasks/<n>/publish,
	// not on the branch of the task.
	Candidate string `json:"candidate,omitempty"`
	// ParentBranch makes the task a Subtask: the branch of its Task
	// (CreateTaskBranchOutput.Branch). The branch of the Subtask starts at
	// the tip of ParentBranch, which Base must be (its tip when empty), and
	// its squash is published into ParentBranch, not into the story.
	ParentBranch string `json:"parent_branch,omitempty"`
}

// WorkspaceIntegration is the candidate of the integration operation
// OperationID of an idea (IntegrationPrepareOutput.Candidate), on the branch
// CandidateBranch (forge/integrations/<op>). The checks of the integration
// gate run in a detached worktree of Candidate,
// <workdir>/executions/<execution>/integrations/<op>/check, so that the candidate
// branch, the branch of the idea (Workspace.Branch) and the target
// (Workspace.BaseRef) never move.
type WorkspaceIntegration struct {
	OperationID     string `json:"operation_id"`
	CandidateBranch string `json:"candidate_branch"`
	Candidate       string `json:"candidate"`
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
// (LifecycleStoryBranchV1), run by the runner that holds the repository.
const (
	// KindPublishTask squashes the approved branch of a unit into one
	// commit on the branch of the idea.
	KindPublishTask = "publish_task"
	// KindSyncTarget merges the target branch into the branch of the idea
	// before a correction unit starts.
	KindSyncTarget = "sync_target"
	// KindCreateTaskBranch creates the branch of a Task with Subtasks at the
	// published tip of the story.
	KindCreateTaskBranch = "create_task_branch"
	// KindMergeTask merges the branch of a Task with Subtasks into the
	// branch of the story with a merge --no-ff.
	KindMergeTask = "merge_task"
	// KindIntegrationPrepare creates the candidate of the merge --no-ff of
	// the idea into its target branch, without moving the target.
	KindIntegrationPrepare = "integration_prepare"
	// KindIntegrationPublish advances the target branch to the candidate.
	KindIntegrationPublish = "integration_publish"
	// KindIntegrationCancel removes the candidate branch and the worktrees
	// of a cancelled integration operation.
	KindIntegrationCancel = "integration_cancel"
	// KindResolveConflicts is the agent that resolves the conflicts of a
	// candidate.
	KindResolveConflicts = "resolve_conflicts"
	// KindIntegrationAdopt verifies the merge a person resolved and pushed
	// and puts it on the candidate branch.
	KindIntegrationAdopt = "integration_adopt"
	// KindCleanupStory removes the worktrees, branches and references an
	// archived idea no longer needs.
	KindCleanupStory = "cleanup_story"
)

// Kinds of the runners that do not announce CapabilityAgileV1. The server
// gives them the old names (LegacyRunnerAction) and reads their results with
// both (DecodeCompat); a stored work item may carry either name, so
// NormalizeRunnerKind brings it to the current one.
const (
	KindPublishTaskLegacy  = "publish_unit"
	KindCleanupStoryLegacy = "cleanup_idea"
)

// CapabilityAgileV1 is announced by runners that speak the agile vocabulary
// of the protocol: story and task in the keys of the actions and results, the
// kinds publish_task and cleanup_story, the directories stories/ and
// executions/ and the references refs/forge/stories/. A runner without it is
// given the old format by a translator of the server, kept for one version;
// the runner reads both formats.
const CapabilityAgileV1 = "agile-v1"

// CapabilityTaskBranches is announced by runners that run KindCreateTaskBranch
// and KindMergeTask, and publish the Subtasks into the branch of their Task
// (WorkspaceTask.ParentBranch, PublishTaskSpec.IntoBranch), so an older
// runner never receives them.
const CapabilityTaskBranches = "task-branches"

// CapabilityStoryBranches is announced by runners that run the kinds above,
// so an older runner never receives them.
const CapabilityStoryBranches = "idea-branches"

// Phases of the publication of a unit (PublishTaskSpec.Phase). Prepare
// creates the squashed candidate without moving the branch of the idea;
// advance moves it from the expected tip to the candidate with
// compare-and-swap and removes the branch and worktrees of the unit.
const (
	PublishPrepare = "prepare"
	PublishAdvance = "advance"
)

// PublishTaskSpec asks the runner holding the branches of a task to publish
// the approved branch of a unit, TaskBranch at SourceTip, into the branch of
// the idea as one commit (a squash) whose only parent is ExpectedTip, the
// published tip of the idea. The commit is titled Title, with the trailers
// Forge-Story, Forge-Task, Forge-Operation, Forge-Source-Branch and
// Forge-Source-Tip, and it is the same commit every time the same tip is
// published. OperationID identifies the publication: it is derived from the
// branch of the idea, the unit and SourceTip. PrivateRef keeps SourceTip
// once the branch of the unit is removed.
type PublishTaskSpec struct {
	Phase       string `json:"phase"`
	OperationID string `json:"operation_id"`
	StoryID     string `json:"story_id,omitempty"`
	TaskID      string `json:"task_id"`
	Title       string `json:"title"`
	StoryBranch string `json:"story_branch"`
	ExpectedTip string `json:"expected_tip"`
	TaskBranch  string `json:"task_branch"`
	SourceTip   string `json:"source_tip"`
	PrivateRef  string `json:"private_ref"`
	// Candidate is the commit prepare created (advance).
	Candidate string `json:"candidate,omitempty"`
	// IntoBranch is the branch that receives the squash when it is not
	// StoryBranch: the branch of the Task a Subtask belongs to
	// (WorkspaceTask.ParentBranch). ExpectedTip is then the tip of that
	// branch. ParentTaskID, set with it, adds the trailer Forge-Parent-Task.
	IntoBranch   string `json:"into_branch,omitempty"`
	ParentTaskID string `json:"parent_task_id,omitempty"`
}

// Destination is the branch the squash is published into.
func (s PublishTaskSpec) Destination() string {
	if s.IntoBranch != "" {
		return s.IntoBranch
	}
	return s.StoryBranch
}

// Outcomes of a publish_task action besides OutcomePrepared.
const (
	// OutcomePublished: the branch of the idea is at the candidate, and the
	// branch and worktrees of the unit are gone.
	OutcomePublished = "published"
	// OutcomeNoChanges: the unit leaves the tree of the idea as it was;
	// nothing is committed, and the branch and worktrees of the unit are
	// gone.
	OutcomeNoChanges = "no_changes"
	// OutcomeStoryMoved: the branch of the idea is not at the expected tip
	// (nor at the candidate); nothing was touched.
	OutcomeStoryMoved = "idea_moved"
	// OutcomeBlocked: the branch of the idea is checked out in a worktree
	// with uncommitted changes and cannot advance; nothing was touched.
	OutcomeBlocked = "blocked"
)

// PublishTaskOutput is the result of a publish_unit action. Candidate is the
// squashed commit (prepared, published) and CandidateTree its tree, which is
// SourceTree, the tree of the source tip; StoryTip is the tip of the branch of
// the idea after the action (the one found when it moved). Reason explains
// no_changes, idea_moved and blocked. Cleaned lists what was removed (the
// worktrees and the branch of the unit) and Warnings what was left and why.
type PublishTaskOutput struct {
	Outcome       string   `json:"outcome"`
	Candidate     string   `json:"candidate,omitempty"`
	CandidateTree string   `json:"candidate_tree,omitempty"`
	SourceTree    string   `json:"source_tree,omitempty"`
	StoryTip      string   `json:"story_tip,omitempty"`
	PrivateRef    string   `json:"private_ref,omitempty"`
	Reason        string   `json:"reason,omitempty"`
	Cleaned       []string `json:"cleaned,omitempty"`
	Warnings      []string `json:"warnings,omitempty"`
}

// SyncTargetSpec asks the runner holding the branches of a task to bring the
// target branch into the branch of the idea: a merge commit on the idea,
// first parent ExpectedTip (the published tip of the idea), second parent the
// current tip of the local branch Target, with the trailers Forge-Story,
// Forge-Operation, Forge-Sync-Target and Forge-Target-Tip. It is mechanical
// (no AI): the merge is computed with git merge-tree, the idea moves with
// compare-and-swap, the target does not move and nothing is pushed. The
// author and the dates are those of the tip of the idea, so the same tips
// always give the same commit. A merge in conflict touches nothing.
// Repeating it finds the idea already synced by the same operation.
type SyncTargetSpec struct {
	OperationID string `json:"operation_id"`
	StoryID     string `json:"story_id,omitempty"`
	StoryBranch string `json:"story_branch"`
	ExpectedTip string `json:"expected_tip"`
	Target      string `json:"target"`
}

// Outcomes of a sync_target action: OutcomeSynced, the idea is at the merge
// commit (Candidate); OutcomeNoChanges, the idea already contains the target;
// OutcomeConflicts, the merge stops on Conflicts and nothing moved;
// OutcomeStoryMoved and OutcomeBlocked as in publish_unit.
const OutcomeSynced = "synced"

// SyncTargetOutput is the result of a sync_target action. Candidate is the
// merge commit and CandidateTree its tree; StoryTip the tip of the idea after
// the action and TargetTip the tip of the target that was merged.
type SyncTargetOutput struct {
	Outcome       string                `json:"outcome"`
	Candidate     string                `json:"candidate,omitempty"`
	CandidateTree string                `json:"candidate_tree,omitempty"`
	StoryTip      string                `json:"story_tip,omitempty"`
	StoryTree     string                `json:"story_tree,omitempty"`
	TargetTip     string                `json:"target_tip,omitempty"`
	Conflicts     []IntegrationConflict `json:"conflicts,omitempty"`
	Reason        string                `json:"reason,omitempty"`
	Warnings      []string              `json:"warnings,omitempty"`
}

// CreateTaskBranchSpec asks the runner holding the branches of a story to
// create the branch of a Task with Subtasks: Branch (gitname.TaskBranchName)
// at ExpectedTip, the published tip of StoryBranch, atomically and with a
// numeric suffix if the name is taken. The story does not move. Repeating it
// finds the branch the same execution created for the Task and reports it
// again, wherever it is by then.
type CreateTaskBranchSpec struct {
	OperationID string `json:"operation_id"`
	StoryID     string `json:"story_id,omitempty"`
	TaskID      string `json:"task_id"`
	StoryBranch string `json:"story_branch"`
	ExpectedTip string `json:"expected_tip"`
	Branch      string `json:"branch"`
}

// OutcomeCreated is the outcome of a create_task_branch action that left the
// branch of the Task in the repository (OutcomeStoryMoved when the story is
// not at the expected tip and the branch does not exist yet).
const OutcomeCreated = "created"

// CreateTaskBranchOutput is the result of a create_task_branch action. Branch
// is the effective name, BaseSHA the tip of the story it started from and Tip
// the tip it has now. StoryBranch reports the branch of the story the runner
// created because the Task was the first thing of the execution (see
// Workspace.StoryBranch); ExpectedTip may then be empty.
type CreateTaskBranchOutput struct {
	StoryBranch *StoryBranchCreated `json:"story_branch,omitempty"`
	Outcome     string              `json:"outcome"`
	Branch      string              `json:"branch,omitempty"`
	BaseSHA     string              `json:"base_sha,omitempty"`
	Tip         string              `json:"tip,omitempty"`
	StoryTip    string              `json:"story_tip,omitempty"`
	Reason      string              `json:"reason,omitempty"`
}

// MergeTaskSpec asks the runner holding the branches of a story to merge the
// branch of a Task with Subtasks, TaskBranch at SourceTip (the tip the last
// Subtask was published at), into the branch of the story with a merge
// --no-ff: always a merge commit, first parent ExpectedTip (the published
// tip of the story), second parent SourceTip, titled Title, with the trailers
// Forge-Story, Forge-Task, Forge-Operation, Forge-Source-Branch and
// Forge-Source-Tip. The merge is computed with git merge-tree and committed
// with commit-tree, so it needs no worktree, and it is the same commit every
// time the same tips are merged. Like a publication it has two phases: prepare
// creates the candidate and moves nothing, so the gate can check its tree
// (CandidateTree; the evidence of SourceTree holds when they are equal);
// advance moves the story from ExpectedTip to Candidate with compare-and-swap
// and, once it is there, keeps SourceTip under PrivateRef and removes the
// branch and the worktrees of the Task. Both can be repeated.
type MergeTaskSpec struct {
	Phase       string `json:"phase"`
	OperationID string `json:"operation_id"`
	StoryID     string `json:"story_id,omitempty"`
	TaskID      string `json:"task_id"`
	Title       string `json:"title"`
	StoryBranch string `json:"story_branch"`
	ExpectedTip string `json:"expected_tip"`
	TaskBranch  string `json:"task_branch"`
	SourceTip   string `json:"source_tip"`
	PrivateRef  string `json:"private_ref"`
	// Candidate is the merge commit prepare created (advance).
	Candidate string `json:"candidate,omitempty"`
}

// OutcomeMerged: the branch of the story is at the merge commit, and the
// branch and worktrees of the Task are gone. The other outcomes are those of
// a publication: prepared, no_changes (the Task leaves the tree of the story
// as it was, so no merge is made), story_moved and blocked; conflicts when
// the merge stops on conflicts (nothing moved).
const OutcomeMerged = "merged"

// MergeTaskOutput is the result of a merge_task action. Candidate is the
// merge commit and CandidateTree its tree; SourceTree is the tree of
// SourceTip. StoryTip is the tip of the story after the action (the one found
// when it moved).
type MergeTaskOutput struct {
	Outcome string `json:"outcome"`
	// Checkpoint is the last step of the merge the action reached, for the
	// server to record and resume from: CheckpointCandidateCreated after
	// prepare; CheckpointRefAdvanced as soon as the story is at the merge
	// (set before the branch of the Task is cleaned up). A cleanup that fails
	// after that is not a failed action, which would carry no output: the
	// result is Outcome merged with this checkpoint, the problem in Reason
	// and Warnings, and the Task branch still there. The server records it
	// and repeats the action, which does only the cleanup; CheckpointCompleted once the
	// branch and worktrees of the Task are gone (also when there was nothing
	// to merge). Empty when nothing moved on (story_moved, blocked,
	// conflicts).
	Checkpoint    string                `json:"checkpoint,omitempty"`
	Candidate     string                `json:"candidate,omitempty"`
	CandidateTree string                `json:"candidate_tree,omitempty"`
	SourceTree    string                `json:"source_tree,omitempty"`
	StoryTip      string                `json:"story_tip,omitempty"`
	PrivateRef    string                `json:"private_ref,omitempty"`
	Conflicts     []IntegrationConflict `json:"conflicts,omitempty"`
	Reason        string                `json:"reason,omitempty"`
	Cleaned       []string              `json:"cleaned,omitempty"`
	Warnings      []string              `json:"warnings,omitempty"`
}

// IntegrationPrepareSpec asks the runner holding the branch of an idea to
// prepare the integration operation OperationID: the candidate branch
// CandidateRef (refs/heads/forge/integrations/<op>) is created at the tip of
// the local branch Target and, in a worktree of its own
// (<workdir>/executions/<execution>/integrations/<op>/candidate), it receives the
// merge --no-ff of StoryBranch at StoryTip: always a merge commit, first
// parent the target, second the idea, titled Title, with the trailers
// Forge-Story, Forge-Operation, Forge-Story-Branch, Forge-Story-Tip,
// Forge-Target and Forge-Target-Tip. The worktree is removed once the merge
// commit exists; a merge in conflict stays in it. Neither the target nor the
// idea move, and nothing is pushed. Repeating it for the same operation
// reuses the candidate while it is the merge of the same tips.
type IntegrationPrepareSpec struct {
	OperationID  string `json:"operation_id"`
	StoryID      string `json:"story_id,omitempty"`
	StoryBranch  string `json:"story_branch"`
	StoryTip     string `json:"story_tip"`
	Target       string `json:"target"`
	CandidateRef string `json:"candidate_ref"`
	Title        string `json:"title"`
}

// Outcomes of an integration_prepare action besides OutcomePrepared (the
// candidate is the merge commit, to be checked), OutcomeNoChanges (the idea
// adds nothing to the target: it is already contained in it, or the merge
// leaves the tree of the target as it was; there is no candidate) and
// OutcomeStoryMoved (the branch of the idea is not at the expected tip;
// nothing was touched).
const (
	// OutcomeConflicts: the merge stopped on conflicts. The candidate
	// worktree is left in the middle of the merge, with the conflicts
	// (IntegrationPrepareOutput.Conflicts) in its index, for whoever
	// resolves them; nothing is committed.
	OutcomeConflicts = "conflicts"
	// OutcomeOperationalError: the candidate could not be prepared for a
	// reason that is not a conflict (a target that is not a branch, a merge
	// git refused, a repository it could not write); the diagnostic says
	// why. What the attempt created is removed.
	OutcomeOperationalError = "operational_error"
)

// Kinds of a conflict of the merge of an idea (IntegrationConflict.Kind),
// from the unmerged entries of the index.
const (
	ConflictContent      = "content"       // both sides changed the same lines of a text file (UU)
	ConflictBinary       = "binary"        // both sides changed, or added, a binary file (UU, AA)
	ConflictAddAdd       = "add_add"       // both sides added the path with different contents (AA)
	ConflictModifyDelete = "modify_delete" // one side changed what the other deleted (UD, DU)
	ConflictRename       = "rename"        // renames that clash with another rename or a deletion (AU, UA, DD)
)

// IntegrationConflict is one path the merge of an idea could not resolve.
// Code is the XY of git status for an unmerged path (UU, AA, UD, DU, AU, UA,
// DD): the first letter is the target ("ours"), the second the idea
// ("theirs").
type IntegrationConflict struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
	Code string `json:"code"`
}

// IntegrationPrepareOutput is the result of an integration_prepare action.
// TargetTip is the tip of the target the candidate starts from, StoryTip the
// one of the idea (the one found when it moved) and MergeBase their merge
// base. Candidate is the merge commit (prepared) and CandidateTree its tree;
// FastForward says that the target had not moved since the idea started, so
// a fast-forward was possible: the merge commit is made all the same, and
// its tree is StoryTree. Worktree is the worktree of the candidate where a
// merge in conflict is left; the one of a prepared candidate is removed once
// its merge commit exists, so that the candidate branch is checked out
// nowhere. Reason explains every outcome but prepared and
// Diagnostics carries what git said. Cleaned lists what an outcome without
// candidate removed and Warnings what was left and why.
type IntegrationPrepareOutput struct {
	Outcome       string                `json:"outcome"`
	CandidateRef  string                `json:"candidate_ref,omitempty"`
	Candidate     string                `json:"candidate,omitempty"`
	CandidateTree string                `json:"candidate_tree,omitempty"`
	StoryTip      string                `json:"story_tip,omitempty"`
	StoryTree     string                `json:"story_tree,omitempty"`
	TargetTip     string                `json:"target_tip,omitempty"`
	TargetTree    string                `json:"target_tree,omitempty"`
	MergeBase     string                `json:"merge_base,omitempty"`
	FastForward   bool                  `json:"fast_forward,omitempty"`
	Worktree      string                `json:"worktree,omitempty"`
	Conflicts     []IntegrationConflict `json:"conflicts,omitempty"`
	Reason        string                `json:"reason,omitempty"`
	Diagnostics   string                `json:"diagnostics,omitempty"`
	Cleaned       []string              `json:"cleaned,omitempty"`
	Warnings      []string              `json:"warnings,omitempty"`
}

// IntegrationPublishSpec asks the runner holding the branch of an idea to
// publish the candidate of the integration operation OperationID: the local
// branch Target advances from TargetTip, the tip the candidate was merged
// on, to exactly Candidate, the merge commit the integration gate checked
// (first parent TargetTip, second StoryTip, on CandidateRef), with
// compare-and-swap: by fast-forward in the worktree that has Target checked
// out, only if it is clean, or atomically otherwise. Nothing is pushed.
// Repeating it is harmless: a target that already holds the candidate is
// integrated without publishing again.
type IntegrationPublishSpec struct {
	OperationID  string `json:"operation_id"`
	StoryID      string `json:"story_id,omitempty"`
	StoryBranch  string `json:"story_branch"`
	StoryTip     string `json:"story_tip"`
	Target       string `json:"target"`
	TargetTip    string `json:"target_tip"`
	CandidateRef string `json:"candidate_ref"`
	Candidate    string `json:"candidate"`
	// RepointCandidateRef is set when a person accepted a resolution of the
	// conflict resolver (IntegrationResolution.AcceptedAttempt): the candidate
	// branch may stand at another state of the operation (the target tip, or the
	// resolution of another attempt), and the runner moves it to Candidate with
	// compare-and-swap, after verifying that Candidate merges exactly TargetTip
	// and StoryTip. Without it a branch that is not at Candidate makes it stale.
	RepointCandidateRef bool `json:"repoint_candidate_ref,omitempty"`
}

// Outcomes of an integration_publish action besides OutcomeIntegrated (the
// target holds the candidate), OutcomeNoChanges (the target moved, but it
// already contains the idea: there is nothing left to integrate) and
// OutcomeBlocked (the target is checked out in a worktree with uncommitted
// changes and cannot advance; nothing was touched).
const (
	// OutcomeStale: the target, the branch of the idea or the candidate
	// branch moved since the candidate was checked, so it is no longer what
	// would be published; nothing was touched, and the candidate must be
	// prepared again in a new operation.
	OutcomeStale = "stale"
)

// IntegrationPublishOutput is the result of an integration_publish action.
// Candidate is the commit published, TargetTip the tip of the target after
// the action (the candidate once integrated, the one found otherwise) and
// StoryTip the tip found on the branch of the idea. AlreadyIntegrated says that
// the target held the candidate before the action, as an earlier attempt whose
// result was lost left it: nothing was published again. Reason explains every
// outcome but integrated. Once the target holds the candidate, the candidate
// branch and the worktrees of the operation are removed (Cleaned); Warnings
// lists what was left and why.
type IntegrationPublishOutput struct {
	Outcome           string   `json:"outcome"`
	Candidate         string   `json:"candidate,omitempty"`
	TargetTip         string   `json:"target_tip,omitempty"`
	StoryTip          string   `json:"story_tip,omitempty"`
	AlreadyIntegrated bool     `json:"already_integrated,omitempty"`
	Reason            string   `json:"reason,omitempty"`
	Cleaned           []string `json:"cleaned,omitempty"`
	Warnings          []string `json:"warnings,omitempty"`
}

// IntegrationCancelSpec asks the runner holding the branch of an idea to
// remove what the cancelled integration operation OperationID left: its
// worktrees (<workdir>/executions/<execution>/integrations/<op>/candidate and
// /check) and its candidate branch CandidateRef. The candidate branch is
// removed when what it holds is the operation's (Candidate, or a commit made
// by the operation) or is already in Target or in StoryBranch; otherwise it is
// left. Neither the target nor the idea is touched.
type IntegrationCancelSpec struct {
	OperationID  string `json:"operation_id"`
	StoryID      string `json:"story_id,omitempty"`
	StoryBranch  string `json:"story_branch"`
	Target       string `json:"target"`
	CandidateRef string `json:"candidate_ref"`
	Candidate    string `json:"candidate,omitempty"`
}

// OutcomeCancelled is the outcome of an integration_cancel action: what the
// operation left is gone, or was kept for the reasons in Warnings.
const OutcomeCancelled = "cancelled"

// IntegrationCancelOutput is the result of an integration_cancel action:
// Cleaned lists what was removed and Warnings what was left and why (the
// uncommitted changes of a worktree are kept under
// refs/forge/abandoned/<task>/ and listed first).
type IntegrationCancelOutput struct {
	Outcome  string   `json:"outcome"`
	Cleaned  []string `json:"cleaned,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
}

// RoleConflictResolver is the agent role that resolves the conflicts of the
// merge of an idea into its target (KindResolveConflicts). Its model and its
// versioned prompt come from the registry of roles (internal/registry) and
// are fixed in the task when it is created (CreateExecutionRequest.ConflictResolver).
const RoleConflictResolver = "conflict-resolver"

// AgentRole is an agent of the platform that no step of the flow declares,
// fixed in a task when it is created: Role, the Model it runs with ("" is the
// default of the CLI) and its pinned Prompt (nil: the built-in prompt of the
// runner).
type AgentRole struct {
	Role   string        `json:"role"`
	Model  string        `json:"model,omitempty"`
	Prompt *PinnedPrompt `json:"prompt,omitempty"`
	// MaxBudgetUSD caps the cost of each invocation of the role; zero takes
	// the default of the circuit.
	MaxBudgetUSD float64 `json:"max_budget_usd,omitempty"`
}

// ResolveConflictsSpec asks the runner holding the branch of an idea to
// resolve the conflicts the merge --no-ff (Strategy) of StoryBranch at StoryTip
// into Target at TargetTip stopped on, in the worktree of the candidate
// (<workdir>/executions/<execution>/integrations/<op>/candidate, on CandidateRef). An
// agent with Role runs there with Model, its prompt rendered by the server
// (Prompt, from PromptRef; empty: the built-in one), for at most
// TimeoutSeconds: it edits the files and the index, and never commits nor
// moves a ref. The runner then verifies its resolution (no unmerged path
// left, nothing unstaged, no conflict marker, every conflicted path explained
// and every other path it changed justified) and makes the merge commit
// itself, titled Title, first parent TargetTip and second StoryTip, on
// CandidateRef. Attempt numbers the attempt among MaxAttempts.
// PreviousCandidate is a resolution an earlier attempt committed that its
// gate rejected: the merge starts again from its tree, so that the agent
// corrects it (Diagnostics says why it was rejected, or why the previous
// attempt was). HumanDecisions are what people decided about these
// conflicts, in order.
type ResolveConflictsSpec struct {
	OperationID       string                `json:"operation_id"`
	StoryID           string                `json:"story_id,omitempty"`
	Strategy          string                `json:"strategy"`
	StoryBranch       string                `json:"story_branch"`
	StoryTip          string                `json:"story_tip"`
	Target            string                `json:"target"`
	TargetTip         string                `json:"target_tip"`
	MergeBase         string                `json:"merge_base,omitempty"`
	CandidateRef      string                `json:"candidate_ref"`
	Title             string                `json:"title"`
	Conflicts         []IntegrationConflict `json:"conflicts"`
	PreviousCandidate string                `json:"previous_candidate,omitempty"`
	Attempt           int                   `json:"attempt"`
	MaxAttempts       int                   `json:"max_attempts"`
	TimeoutSeconds    int                   `json:"timeout_seconds,omitempty"`
	Role              string                `json:"role"`
	Model             string                `json:"model,omitempty"`
	SessionID         string                `json:"session_id"`
	Prompt            string                `json:"prompt,omitempty"`
	PromptRef         string                `json:"prompt_ref,omitempty"`
	PromptSha256      string                `json:"prompt_sha256,omitempty"`
	Spec              string                `json:"spec,omitempty"`
	HumanDecisions    []string              `json:"human_decisions,omitempty"`
	Diagnostics       string                `json:"diagnostics,omitempty"`
}

// Outcomes of a resolve_conflicts action besides OutcomeNeedsHuman (the
// agent found the resolution ambiguous and asks a person: NeedsHuman; the
// worktree is left as it is).
const (
	// OutcomeResolved: the resolution passed the verification of the
	// runner and the merge commit (Candidate) is on the candidate branch.
	OutcomeResolved = "resolved"
	// OutcomeResolutionRejected: the attempt did not leave a resolution
	// the runner can commit (Reason says why: conflicts left, unstaged
	// changes, markers, unexplained changes, a ref it moved, the time
	// limit, an agent that failed); the merge is left in the worktree for
	// the next attempt.
	OutcomeResolutionRejected = "rejected"
)

// ConflictResolution is how the agent resolved one path, in its words:
// Decision (ours, theirs, both, rewrite, delete) and Justification. It also
// justifies a change outside the conflicted paths.
type ConflictResolution struct {
	Path          string `json:"path"`
	Decision      string `json:"decision,omitempty"`
	Justification string `json:"justification"`
}

// ResolveConflictsOutput is the result of a resolve_conflicts action.
// Candidate is the merge commit made on the resolution (resolved), of tree
// CandidateTree, on TargetTip and StoryTip. AutoMergeTree is the tree git
// merged on its own (with the conflicts in it); ChangedPaths are the paths
// the resolution changed from it, Conflicted the paths that were in conflict
// and OutsidePaths those of ChangedPaths that were not. Resolutions and
// OutsideChanges are what the agent said of them and Summary its account
// (not verified). Model, PromptRef and SessionID are those the attempt ran
// with. Reason explains every outcome but resolved, and Diagnostics carries
// what was found.
type ResolveConflictsOutput struct {
	Outcome        string               `json:"outcome"`
	Candidate      string               `json:"candidate,omitempty"`
	CandidateTree  string               `json:"candidate_tree,omitempty"`
	TargetTip      string               `json:"target_tip,omitempty"`
	StoryTip       string               `json:"story_tip,omitempty"`
	AutoMergeTree  string               `json:"auto_merge_tree,omitempty"`
	Conflicted     []string             `json:"conflicted,omitempty"`
	ChangedPaths   []string             `json:"changed_paths,omitempty"`
	OutsidePaths   []string             `json:"outside_paths,omitempty"`
	Resolutions    []ConflictResolution `json:"resolutions,omitempty"`
	OutsideChanges []ConflictResolution `json:"outside_changes,omitempty"`
	Summary        string               `json:"summary,omitempty"`
	NeedsHuman     *NeedsHuman          `json:"needs_human,omitempty"`
	Model          string               `json:"model,omitempty"`
	PromptRef      string               `json:"prompt_ref,omitempty"`
	SessionID      string               `json:"session_id,omitempty"`
	Reason         string               `json:"reason,omitempty"`
	Diagnostics    string               `json:"diagnostics,omitempty"`
	Cleaned        []string             `json:"cleaned,omitempty"`
	Warnings       []string             `json:"warnings,omitempty"`
	LogsRef        string               `json:"logs_ref,omitempty"`
	CostUSD        *float64             `json:"cost_usd,omitempty"`
	DurationMS     *int64               `json:"duration_ms,omitempty"`
	NumTurns       *int                 `json:"num_turns,omitempty"`
	// Usage is the token usage of the last result event of the CLI.
	Usage    json.RawMessage `json:"usage,omitempty"`
	Estimate *TokenEstimate  `json:"estimate,omitempty"`
	// Invocation describes how the runner reached the CLI (optional).
	Invocation *Invocation `json:"invocation,omitempty"`
}

// IntegrationAdoptSpec asks the runner holding the branch of an idea to adopt
// the resolution a person made by hand of the conflicts of the operation
// OperationID: Commit, which the person pushed to the branch Branch. The runner
// fetches Branch (when the repository has an origin) and verifies, without
// AI, that Commit is on it and is a merge commit whose parents are exactly
// TargetTip and StoryTip, in that order, that no conflict marker is left in the
// paths that were in conflict (Conflicts) nor in those it changed from the
// automatic merge, and that it does not drop what the idea adds. Only then
// the candidate branch CandidateRef, which stands at the target tip or at the
// merge of another attempt, moves to Commit with compare-and-swap, once the
// worktree of the candidate (which may hold the merge in progress) is removed.
// Neither the target nor the idea move, and nothing is pushed.
type IntegrationAdoptSpec struct {
	OperationID  string                `json:"operation_id"`
	StoryID      string                `json:"story_id,omitempty"`
	StoryBranch  string                `json:"story_branch"`
	StoryTip     string                `json:"story_tip"`
	Target       string                `json:"target"`
	TargetTip    string                `json:"target_tip"`
	CandidateRef string                `json:"candidate_ref"`
	Conflicts    []IntegrationConflict `json:"conflicts,omitempty"`
	Commit       string                `json:"commit"`
	Branch       string                `json:"branch"`
	By           string                `json:"by,omitempty"`
}

// OutcomeAdopted is the outcome of an integration_adopt action whose commit
// passed the verification and is now on the candidate branch; otherwise the
// outcome is OutcomeResolutionRejected, with the reason.
const OutcomeAdopted = "adopted"

// IntegrationAdoptOutput is the result of an integration_adopt action.
// Candidate is the adopted merge commit (adopted) and CandidateTree its tree.
// AutoMergeTree is the tree git merged on its own, ChangedPaths the paths the
// resolution changed from it, Conflicted the paths that were in conflict and
// OutsidePaths those of ChangedPaths that were not. Reason explains a
// rejection and Diagnostics carries what was found.
type IntegrationAdoptOutput struct {
	Outcome       string   `json:"outcome"`
	Candidate     string   `json:"candidate,omitempty"`
	CandidateTree string   `json:"candidate_tree,omitempty"`
	TargetTip     string   `json:"target_tip,omitempty"`
	StoryTip      string   `json:"story_tip,omitempty"`
	AutoMergeTree string   `json:"auto_merge_tree,omitempty"`
	Conflicted    []string `json:"conflicted,omitempty"`
	ChangedPaths  []string `json:"changed_paths,omitempty"`
	OutsidePaths  []string `json:"outside_paths,omitempty"`
	Reason        string   `json:"reason,omitempty"`
	Diagnostics   string   `json:"diagnostics,omitempty"`
	Cleaned       []string `json:"cleaned,omitempty"`
	Warnings      []string `json:"warnings,omitempty"`
}

// CleanupStorySpec asks the runner that holds the repository of an archived
// idea to remove from its local copy what the idea no longer needs. Every
// name comes from what the platform recorded of the idea; the runner also
// checks that what it removes is the idea's and leaves anything else:
//
//   - the worktrees of executions (under <workdir>/executions/<execution>/: task, tasks,
//     candidates, checks) and the planning checkout of the idea
//     (<workdir>/stories/<story>/), listing first what they held uncommitted;
//   - the candidate branches of the integration operations (Candidates),
//     when what they hold is the operation's (see IntegrationCancelSpec);
//   - the agent_ branches of the units (TaskBranches, and those the runner
//     created for Tasks) and the branches of the Tasks with Subtasks
//     (<story branch>-task-<id>, marked forge-parent-task with an execution of
//     the story) that were never merged;
//   - refs/forge/stories/<story>/ and refs/forge/abandoned/<execution>/ (and the old <workdir>/tasks, <workdir>/ideas and refs/forge/ideas/);
//   - the branches of the idea and of its legacy tasks (Branches), only when
//     they are contained in their target: otherwise they are kept, the only
//     thing an idea archived without integrating keeps.
//
// The targets are never touched. Repeating it finds nothing left to remove.
type CleanupStorySpec struct {
	OperationID  string             `json:"operation_id"`
	StoryID      string             `json:"story_id"`
	Executions   []string           `json:"executions,omitempty"`
	Branches     []CleanupBranch    `json:"branches,omitempty"`
	TaskBranches []string           `json:"task_branches,omitempty"`
	Candidates   []CleanupCandidate `json:"candidates,omitempty"`
}

// CleanupBranch is a branch of an idea (forge/<slug>, of any generation) or
// of a legacy task, with the branch it is integrated into.
type CleanupBranch struct {
	Name   string `json:"name"`
	Target string `json:"target"`
}

// CleanupCandidate is the candidate branch Ref of the integration operation
// OperationID, with the candidate the platform knows (if any) and the
// branches whose commits are never lost by removing it.
type CleanupCandidate struct {
	OperationID string `json:"operation_id"`
	Ref         string `json:"ref"`
	Candidate   string `json:"candidate,omitempty"`
	StoryBranch string `json:"story_branch,omitempty"`
	Target      string `json:"target,omitempty"`
}

// OutcomeCleaned is the outcome of a cleanup_idea action: it went through
// everything it was asked to remove.
const OutcomeCleaned = "cleaned"

// CleanupStoryOutput is the result of a cleanup_idea action. Cleaned lists
// what was removed (with the commit a branch or ref was at), Kept what was
// deliberately left (the branch of an idea not integrated) and Warnings what
// it found and did not touch, or what a worktree held uncommitted before it
// was removed. Errors are removals that failed: the cleanup did not finish.
// RemovedBranches are the names of the branches removed.
type CleanupStoryOutput struct {
	Outcome         string   `json:"outcome"`
	Cleaned         []string `json:"cleaned,omitempty"`
	Kept            []string `json:"kept,omitempty"`
	Warnings        []string `json:"warnings,omitempty"`
	Errors          []string `json:"errors,omitempty"`
	RemovedBranches []string `json:"removed_branches,omitempty"`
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
	Tasks int `json:"tasks,omitempty"`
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
	// TaskBase is the commit the current unit started from, when the tool
	// runs in the unit stage: what the tool commits is squashed into the
	// commit of the unit, which stays one commit. Unused with a branch per
	// idea, whose units keep their commits until they are published.
	TaskBase string `json:"task_base,omitempty"`
}

// AgentSpec describes an agent intervention. A correction resumes SessionID
// with the previous handoff, the tested commit and the diagnostic.
type AgentSpec struct {
	// Recovery preserves the original worktree, including partial commits and edits.
	Recovery        bool            `json:"recovery,omitempty"`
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
	// units. TaskBase is the commit where the unit started: the runner
	// squashes the commits of the unit into one on top of it (empty: HEAD
	// before the agent runs). With a branch per idea (Workspace.Unit) they
	// are not squashed: the unit is published as one commit. PreviousTasks
	// summarise the units already done.
	Task          *AgentTask    `json:"task,omitempty"`
	TaskBase      string        `json:"task_base,omitempty"`
	PreviousTasks []TaskSummary `json:"previous_tasks,omitempty"`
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
	// commit the worktree goes back to before the agent runs (TaskBase,
	// the last green commit). What the worktree held past it stays under
	// refs/forge/abandoned/<task>/.
	ResetTo string `json:"reset_to,omitempty"`
	// Enforcement are the limits the runner imposes on the CLI, taken from
	// the selection snapshot of the unit. Nil: none (a legacy unit).
	Enforcement *AgentEnforcement `json:"enforcement,omitempty"`
	// Instructions are the standing instructions of the Task: the runner
	// writes them to a file outside the worktree and gives them to the CLI
	// besides the prompt. Nil: none.
	Instructions *AgentInstructions `json:"instructions,omitempty"`
}

// AgentEnforcement are the controls of a selection snapshot that the runner
// imposes on the agent CLI: the cost cap of the invocation (the balance of
// the unit), its time limit and the tools it may not use. A runner whose CLI
// lacks the flag for a control that is set refuses the work instead of
// running without it. The cost cap is the estimate of the CLI, not the
// billed amount.
type AgentEnforcement struct {
	MaxBudgetUSD    float64  `json:"max_budget_usd,omitempty"`
	TimeoutSeconds  int      `json:"timeout_seconds,omitempty"`
	DisallowedTools []string `json:"disallowed_tools,omitempty"`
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
	// StoryBranch and TaskBranch report the branches the runner created for
	// the task when the tool was the first to need them (see AgentOutput).
	StoryBranch *StoryBranchCreated `json:"story_branch,omitempty"`
	TaskBranch  *TaskBranchCreated  `json:"task_branch,omitempty"`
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
	// ModelUsage is the per-model usage of the last result event of the CLI
	// and ModelsUsed the models in it, sorted: the main agent and its
	// subagents. The circuit checks them against the selection.
	ModelUsage json.RawMessage `json:"model_usage,omitempty"`
	Usage      json.RawMessage `json:"usage,omitempty"`
	Estimate   *TokenEstimate  `json:"estimate,omitempty"`
	ModelsUsed []string        `json:"models_used,omitempty"`
	// Delegations counts the calls of the agent to the tools that launch
	// subagents (DelegationTools). Models outside the selection count as a
	// violation only when it delegated: without delegation they are the
	// auxiliary models the CLI uses on its own (titles, summaries).
	Delegations int `json:"delegations,omitempty"`
	// SubagentModels are the models of the subagents, read from the events
	// of the stream that belong to a delegation (parent_tool_use_id), sorted:
	// unlike ModelsUsed, they leave out the auxiliary models of the CLI. The
	// circuit checks them against the selection; ModelsUsed is only the
	// fallback of a run that delegated but streamed no subagent event.
	SubagentModels []string `json:"subagent_models,omitempty"`
	// TaskBase is the commit the unit started from (see AgentSpec.TaskBase).
	TaskBase string `json:"task_base,omitempty"`
	// Findings of an agent whose step outputs findings (an adversary).
	Findings []Finding `json:"findings,omitempty"`
	// StoryBranch reports the branch of the idea the runner created, until
	// the server has recorded it (Workspace.StoryBaseSHA).
	StoryBranch *StoryBranchCreated `json:"story_branch,omitempty"`
	// TaskBranch reports the branch of the unit the runner created, until
	// the server has recorded it (WorkspaceTask.Branch).
	TaskBranch *TaskBranchCreated `json:"task_branch,omitempty"`
	// NeedsHuman is set with OutcomeNeedsHuman. Commit is then the HEAD
	// where the agent stopped, which may have no new commit.
	NeedsHuman *NeedsHuman `json:"needs_human,omitempty"`
	// Invocation describes how the runner reached the CLI (optional).
	Invocation *Invocation `json:"invocation,omitempty"`
	// InstructionsSha256 is the hash of the instructions file the runner
	// wrote and gave to the CLI. Empty: none were applied.
	InstructionsSha256 string `json:"instructions_sha256,omitempty"`
}

// StoryBranchCreated is the branch of an idea as the runner created it: the
// effective Name (suffixed if the wanted one existed), the Target branch it
// was created from and BaseSHA, the exact tip of the target at that moment.
type StoryBranchCreated struct {
	Name    string `json:"name"`
	Target  string `json:"target"`
	BaseSHA string `json:"base_sha"`
}

// TaskBranchCreated is the branch of a unit as the runner created it: the
// effective Name and BaseSHA, the published tip of the idea it started from.
type TaskBranchCreated struct {
	Name    string `json:"name"`
	BaseSHA string `json:"base_sha"`
	// ParentTaskID is not reported by the runner: the circuit sets it, for
	// the branch of a Subtask, before it records the branch.
	ParentTaskID string `json:"parent_task_id,omitempty"`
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
	// Metrics of an agent invocation that ended in failure, when it ran.
	Metrics *FailureMetrics `json:"metrics,omitempty"`
}

// FailureMetrics are the metrics of an agent invocation that failed (stopped
// at the cost cap or the time limit, or ended in error), so that the circuit
// can add its spend to the balance of the unit and check the models it used.
// CostUSD is nil when the CLI reported no result. If the runner killed the
// process at the time limit, CostCapUSD is the cost cap the invocation ran
// with (0: none) and the circuit counts it as what it spent; any other
// failure without a result (the CLI crashed, did not start, an auth or
// network error) sends no cap and spent no counted cost. DurationMS is
// measured by the runner when the CLI reported none.
type FailureMetrics struct {
	// InstructionsSha256: see AgentOutput. Set when the CLI ran with them.
	InstructionsSha256 string          `json:"instructions_sha256,omitempty"`
	CostUSD            *float64        `json:"cost_usd,omitempty"`
	CostCapUSD         float64         `json:"cost_cap_usd,omitempty"`
	DurationMS         int64           `json:"duration_ms"`
	NumTurns           *int            `json:"num_turns,omitempty"`
	ModelUsage         json.RawMessage `json:"model_usage,omitempty"`
	Usage              json.RawMessage `json:"usage,omitempty"`
	Estimate           *TokenEstimate  `json:"estimate,omitempty"`
	ModelsUsed         []string        `json:"models_used,omitempty"`
	// Delegations and SubagentModels: see AgentOutput.
	Delegations    int      `json:"delegations,omitempty"`
	SubagentModels []string `json:"subagent_models,omitempty"`
	// WIPCommit is the commit the worktree was left at after an invocation
	// stopped at its cost cap or time limit (budget_exhausted, time_limit):
	// the runner commits what the agent left uncommitted as work in
	// progress, so that the session resumes there once a person extends the
	// budget. TaskBase is the base of the unit (see AgentOutput.TaskBase).
	WIPCommit string `json:"wip_commit,omitempty"`
	TaskBase  string `json:"task_base,omitempty"`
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
	// Features are the enforcement capabilities the runner verified on the
	// CLI (CapabilityBudgetCap, CapabilityDisallowTools, CapabilityEffort).
	// A CLI that announces none cannot enforce a selection policy.
	Features []string `json:"features,omitempty"`
}

// AgentTask is the unit of development an agent implements: Index (1-based)
// of Total, with its own scope in Spec.
type AgentTask struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Index int    `json:"index"`
	Total int    `json:"total"`
	Spec  string `json:"spec,omitempty"`
}

// TaskSummary is a unit already done, as given to the next ones.
type TaskSummary struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Commit  string `json:"commit,omitempty"`
	Summary string `json:"summary,omitempty"`
}
