// Mirrors pkg/contracts/stories.go and planning.go (JSON names).

export type StoryStatus =
  | 'DRAFT'
  | 'PLANNING'
  | 'AWAITING_ANSWERS'
  | 'PLAN_READY'
  | 'ROUND_LIMIT'
  | 'FAILED'
  | 'APPROVED'
  | 'CANCELLED'
  | 'IMPLEMENTING'
  | 'PAUSED'
  | 'DELIVERED'
  | 'READY_TO_INTEGRATE'
  | 'INTEGRATING'
  | 'INTEGRATED'
  | 'IMPLEMENTATION_FAILED'

export type RunKind = 'plan' | 'review' | 'implementation' | 'elaborate'
export type ReportOutcome = 'delivered' | 'failed'

export type RunStatus = 'queued' | 'running' | 'succeeded' | 'failed' | 'cancelled'
export type QuestionStatus = 'open' | 'answered' | 'assumed' | 'obsolete'
export type Triage = 'pending' | 'accepted' | 'rejected' | 'sent_to_planner'
export type RoundMode = 'resume' | 'stateless'

// Mirrors pkg/contracts/elaboration.go.
export type ChatRole = 'user' | 'assistant' | 'system'
export type ChatStatus = 'pending' | 'running' | 'done' | 'failed' | 'cancelled'
export type VerificationStatus = 'verified' | 'partial' | 'not_possible'

export interface ChatReference {
  kind: 'code' | 'doc' | 'other'
  path: string
  lines: string
  note: string
}

export interface ElaborationOutput {
  reply_md: string
  references: ChatReference[]
  verification: { status: VerificationStatus; note: string }
  classification: { confirmed: string[]; suggestions: string[]; open_questions: string[] }
  draft_md: string | null
}

export interface ChatMessageView {
  id: string
  seq: number
  role: ChatRole
  content_md: string
  status: ChatStatus
  run_id?: string
  tool?: string
  model_requested?: string
  model_used?: string
  output?: ElaborationOutput
  error?: string
  created_at: string
}

export interface ChatDraftView {
  id: string
  message_id?: string
  content_md: string
  source: 'ai' | 'user'
  applied_version?: number
  created_at: string
}

// The elaboration prompt a notebook uses: its own choice (key, null to
// inherit) and the version its stories use now.
export interface ElaborationSkillRef {
  key: string
  version: number
  sha256: string
  source: 'space' | 'global'
  source_space_id?: string
}

export interface SpaceElaborationSkillView {
  key: string | null
  effective: ElaborationSkillRef
}

export interface ChatSkillView {
  key: string
  version: number
  sha256: string
  // override | pinned | space | global
  source: string
  source_space_id?: string
  content: string
  pinned_content?: string
  overridden: boolean
  latest_version: number
}

// The conversation of a story.
export interface StoryChatView {
  id: string
  idea_id: string
  tool: string
  model: string
  prompt: ChatSkillView
  messages: ChatMessageView[]
  drafts: ChatDraftView[]
  draft?: ChatDraftView
  story_version: number
  busy: boolean
  read_only: boolean
  has_code: boolean
  created_at: string
  updated_at: string
}

export interface PostChatMessageRequest {
  content_md: string
  tool?: string
  model?: string
}

export interface RetryChatMessageRequest {
  tool?: string
  model?: string
}

export interface SetChatSkillRequest {
  skill_key?: string
  update_to_version?: number
  override_md?: string
  clear_override?: boolean
}

export interface StartChatRequest {
  skill_key?: string
  tool?: string
  model?: string
  prompt_override?: string
}

export interface RunSummary {
  id: string
  idea_id: string
  kind: RunKind
  task_id?: string
  round: number
  status: RunStatus
  provider: string
  model: string
  mode?: RoundMode
  mode_used?: RoundMode
  fallback?: string
  idea_version: number
  plan_version?: number
  runner_id?: string
  attempt: number
  cancel_requested?: boolean
  cost_usd?: number
  duration_ms?: number
  num_turns?: number
  models_used?: string[]
  error_kind?: string
  message?: string
  created_at: string
  started_at?: string
  ended_at?: string
}

export interface StorySummary {
  id: string
  title: string
  status: StoryStatus
  status_reason?: string
  round: number
  max_rounds: number
  model: string
  repo_path?: string
  space_id: string
  active_run?: RunSummary
  total_cost_usd: number
  archived_at?: string
  archived: boolean
  last_run_id?: string
  created_at: string
  updated_at: string
}

// One page of a list of stories; total counts every match.
export interface StoryPage {
  items: StorySummary[]
  total: number
}

export interface StoryVersion {
  version: number
  body_md: string
  created_at: string
}

export interface PlanVersion {
  version: number
  run_id: string
  idea_version: number
  status: 'needs_answers' | 'plan_ready'
  forced_ready: boolean
  // Commit of the code the plan was written against, and whether it moved since the previous version.
  base_commit?: string
  base_changed?: boolean
  summary: string
  plan_md: string
  assumptions: string[]
  proposed_title: string
  proposed_branch: string // slug, without the forge/ prefix
  proposed_risk?: string
  // Units of development (one commit each) and parts proposed as separate stories.
  units?: PlanTask[] | null
  split_suggestions?: SplitSuggestion[] | null
  created_at: string
}

export type TaskComplexity = 'low' | 'medium' | 'high' | ''
export type EffortLevel = 'low' | 'medium' | 'high' | 'xhigh' | 'max' | ''

// A unit of development of a plan. An empty model is the model of the
// execution; an empty effort the default of the CLI.
export interface PlanTask {
  id: string
  title: string
  goal: string
  scope_md: string
  complexity: TaskComplexity
  complexity_reason: string
  model: string
  effort: EffortLevel
  // Scores of the planner; the server assigns model and effort from them
  // with the selection policy. Absent in plans that predate the policy.
  assessment?: Record<string, unknown> | null
  // Ordered subtasks (one level): the leaves that run, one commit each in the
  // branch of the task. A task that has them carries no assessment of its own.
  subtasks?: PlanTask[] | null
}

// A part of the story unrelated to the rest, proposed as a separate story.
export interface SplitSuggestion {
  title: string
  body_md: string
  reason: string
}

export interface QuestionOption {
  id: string
  label: string
  description: string
}

export interface Answer {
  round: number
  selected: string[]
  free_text?: string
  assumed: boolean
  used_in_round?: number
  created_at: string
}

export interface Note {
  id: number
  round: number
  text: string
  used_in_round?: number
  created_at: string
}

export interface Question {
  id: string
  round: number
  first_round: number
  text: string
  why: string
  options: QuestionOption[]
  recommended?: string
  allow_free_text: boolean
  multi_select: boolean
  blocking: boolean
  status: QuestionStatus
  answer?: Answer
}

export interface Finding {
  id: string
  key: string
  severity: 'critical' | 'major' | 'minor' | 'info'
  plan_section: string
  title: string
  detail: string
  suggestion: string
  triage: Triage
  triage_note?: string
  triaged_at?: string
  sent_in_round?: number
}

export interface Review {
  id?: string
  plan_version: number
  run_id: string
  run_status: RunStatus
  // policy: findings of the selection policy on the units of a plan, not a
  // review run.
  source?: 'policy'
  model?: string
  summary?: string
  created_at: string
  findings: Finding[]
}

export interface StoryView extends StorySummary {
  branch?: string
  base_commit?: string
  branch_head?: string
  stale: boolean
  review_model?: string
  round_mode: RoundMode
  session_id?: string
  current_version: number
  approved_plan_version?: number
  approved_at?: string
  execution_task_id?: string
  execution_model?: string
  versions: StoryVersion[]
  plans: PlanVersion[]
  questions: Question[]
  notes: Note[]
  runs: RunSummary[]
  reviews: Review[]
  // How the cleanup of the local copy stands, once the story was archived.
  cleanup?: CleanupState
}

export interface SkillView {
  name: string
  sha256: string
  content: string
}

export interface SubagentUse {
  tool_use_id: string
  subagent_type: string
  description: string
  prompt: string
  model?: string
  background: boolean
  status?: string
  tool_calls: number
  tools?: Record<string, number>
  files_read?: string[]
  commands?: string[]
  total_tokens?: number
  summary?: string
}

export interface RunDetail extends RunSummary {
  session_id?: string
  base_commit?: string
  branch_head?: string
  prompt: SkillView
  schema: SkillView
  input: unknown
  output?: unknown
  usage?: unknown
  model_usage?: unknown
  subagents?: SubagentUse[] | null
  implementation?: ImplementationResult
}

export interface ImplementationResult {
  branch?: string
  commit?: string
  task_status?: string
  error?: string
  report_id?: string
  integration?: IntegrateOutput
}

// How a delivery was integrated into the base branch of the runner repository
// (local only, never pushed).
export interface IntegrateOutput {
  outcome: string
  mode: 'commit' | 'branch'
  branch: string
  commit: string
  commits: number
  reason?: string
}

export interface RunListItem extends RunSummary {
  idea_title: string
}

export interface ImplementationReport {
  id: string
  idea_id: string
  run_id: string
  outcome: ReportOutcome
  // Set on the report of a Task with Subtasks; absent on the report of a run.
  task_id?: string
  content_md: string
  created_at: string
}

export interface RunEvent {
  id: number
  attempt: number
  seq: number
  ts: string
  stream: string
  line: string
  // The step (work item) that published the line; a task run has several.
  work_item_id?: string
  step_attempt_id?: number
}

export interface RunEventsPage {
  events: RunEvent[]
  next: number
  done: boolean
}

// One attempt of a step of a task: a lease of its work item. Its transcript
// is read by id.
export interface StepAttemptView {
  id: number
  run_id: string
  task_id: string
  unit_id?: string
  step_id: string
  operation_id?: string
  work_item_id: string
  lease_attempt: number
  number: number
  started_at: string
  ended_at?: string
}

export type ProgressStepStatus = 'pending' | 'running' | 'done' | 'failed' | 'skipped' | 'waiting'

export interface ProgressStepView {
  id: string
  kind?: string
  status: ProgressStepStatus
  attempts: StepAttemptView[]
  has_transcript: boolean
}

export interface ProgressExecutionView {
  id: string
  title: string
  parent_task_id?: string
  model?: string
  effort?: string
  commit?: string
  status: string
  current: boolean
  round?: number
  selection?: SelectionSnapshot
  legacy?: boolean
  budget?: TaskBudgetView
  steps: ProgressStepView[]
}

export interface ProgressStageView {
  status: ProgressStepStatus
  steps: ProgressStepView[]
}

export interface ProgressWorkflow {
  flow_id?: string
  name?: string
  version?: number
  // The flow fixed in the execution; false: the one that would run it.
  pinned: boolean
}

export type ProgressAttention = 'none' | 'paused' | 'failed'

export interface ProgressCurrent {
  stage: 'unit' | 'final' | 'integration'
  task_id?: string
  step_id: string
  attempt_id?: number
  attention: ProgressAttention
}

export interface ProgressIntegration {
  operation_id: string
  status: string
  steps: ProgressStepView[]
}

// A Task split into Subtasks: the leaves of `tasks` with its id as `parent_task_id` are its Subtasks.
export interface ProgressParentView {
  id: string
  title: string
  status: 'pending' | 'creating' | 'open' | 'merging' | 'merged'
  branch?: string
  merge_commit?: string
}

// How far the development of a story is (GET /api/v1/stories/{id}/progress).
export interface StoryProgressView {
  idea_id: string
  task_id?: string
  has_tasks: boolean
  flow: ProgressWorkflow
  tasks: ProgressExecutionView[]
  parents?: ProgressParentView[]
  final?: ProgressStageView
  summary: { done: number; total: number }
  current?: ProgressCurrent
  integration?: ProgressIntegration
}

// A Task split into Subtasks and the report written for it after its merge.
export interface ExecutionParentTask {
  id: string
  title: string
  status: string
  branch?: string
  merge_commit?: string
  merge_report_id?: string
  // running | done | report_failed; report_md is provisional when it failed.
  report_status?: string
  report_md?: string
  report_reason?: string
}

export interface ExecutionView {
  id: string
  story_id?: string
  model?: string
  status: string
  blocked_reason?: string
  repo_path: string
  repo_url?: string
  branch: string
  base_ref: string
  round: number
  max_corrections: number
  // Derived: the last commit when all the required evidence is current.
  green_commit?: string
  last_commit?: string
  integration?: IntegrateOutput
  integration_state?: ExecutionIntegration
  // legacy_integrate when absent (tasks that predate the branch per story).
  lifecycle?: Lifecycle
  story_branch_id?: string
  story_base_sha?: string
  story_tip_sha?: string
  parent_tasks?: ExecutionParentTask[]
  // Latest integration of the story into its target branch (story_branch_v1).
  story_integration?: ExecutionStoryIntegration
  // Urgent skip of the publish_unit checks, with who switched it and when.
  urgent_skip_publish_checks?: boolean
  urgent_skip_by?: string
  urgent_skip_at?: string
  // Evidence of the quality checks per commit, their history and the events that invalidated them.
  checks_version?: string
  policy?: string
  checks?: CheckEvidence[] | null
  // Sync of the target into the branch of the story that a correction unit asked for.
  sync?: ExecutionSync
  check_attempts?: CheckAttempt[] | null
  events?: ExecutionEvent[] | null
  // Units of development, when the task has them, and the current one.
  tasks?: ExecutionTask[] | null
  current_task?: number
  // Set while the task is WAITING_HUMAN; earlier pauses with their responses.
  pause?: ExecutionPause
  pause_history?: ExecutionPause[] | null
  // Thresholds, pauses, extensions and violations of the unit budgets.
  budget_events?: TaskBudgetEvent[] | null
  // After an accepted redesign: the choice (continue | restart), each new
  // plan the task continued with and the task that replaced it.
  redesign_mode?: PauseDecision
  replans?: ExecutionReplan[] | null
  superseded_by?: string
  created_at: string
  updated_at: string
  attempts?: ExecutionExecution[] | null
}

export type CheckStatus = 'pending' | 'running' | 'passed' | 'failed' | 'stale' | 'not_required' | 'skipped'

// Mirrors pkg/contracts/tasks.go CheckEvidence (contract checks/v1).
export interface CheckEvidence {
  check_id: string
  type: string
  scope: string
  task?: string
  required: boolean
  status: CheckStatus
  commit?: string
  // tree_sha is the git tree of commit: evidence of an identical tree is reused.
  tree_sha?: string
  config_hash?: string
  work_item_id?: string
  attempt?: number
  diagnostics?: string
  updated_at: string
}

export interface CheckAttempt extends CheckEvidence {
  superseded?: boolean
  stale_reason?: string
}

export interface ExecutionEvent {
  at: string
  kind: 'transition' | 'invalidation' | 'result_rejected' | 'integration'
  task?: string
  step_id?: string
  check_id?: string
  reason?: string
  old_commit?: string
  new_commit?: string
}

// Checked integration: preparing → checking → advancing → done.
export interface ExecutionIntegration {
  phase: 'preparing' | 'checking' | 'advancing' | 'done'
  commit: string
  commit_patch_id?: string
  candidate?: string
  base_tip?: string
  patch_id?: string
  preparations: number
  moves?: number
  reason?: string
}

export type PauseReason = 'questions' | 'redesign' | 'limit' | 'gate'
// continue and restart accept a redesign: the story gets a new plan first.
export type PauseDecision = 'approve' | 'reject' | 'retry' | 'stop' | 'continue' | 'restart'

// A new plan a task continued with after a redesign (pkg/contracts/tasks.go ExecutionReplan).
export interface ExecutionReplan {
  from_task?: string
  kept: number
  tasks: number
  base_commit: string
  warnings?: string[] | null
  at: string
}

// Why a task waits for a person (pkg/contracts/tasks.go ExecutionPause).
export interface ExecutionPause {
  reason: PauseReason
  stage: string
  step_id: string
  task?: string
  message: string
  questions?: string[]
  redesign_request?: { reason: string; proposal: string }
  commit?: string
  feedback_to?: string
  tested_commit?: string
  diagnostics?: string
  findings?: string
  // Set when the budget of the unit ran out: a retry needs an extension.
  budget?: BudgetPause
  created_at: string
  response?: ExecutionHumanResponse
  responded_at?: string
}

// Answers (one per question) or a decision; stop is valid on any pause.
export interface ExecutionHumanResponse {
  answers?: string[]
  decision?: PauseDecision
  note?: string
  budget?: BudgetExtension
}

export type TaskStatus = 'pending' | 'implementing' | 'testing' | 'correcting' | 'publishing' | 'waiting' | 'done' | 'failed'

export interface ExecutionTask {
  id: string
  title: string
  parent_task_id?: string
  model?: string
  effort?: EffortLevel
  status: TaskStatus
  base_commit?: string
  commit?: string
  session_id?: string
  round: number
  // With a branch per story: the branch of the unit until it is published and
  // its single commit on the branch of the story once it is.
  task_branch?: string
  squash_commit?: string
  merge_report_id?: string
  // Selection pinned at creation; absent in tasks that predate the policy.
  selection?: SelectionSnapshot
  legacy?: boolean
  budget?: TaskBudgetView
}

// One step (work item) of a task with its latest attempt.
export interface ExecutionExecution {
  operation?: string
  work_item_id: string
  step_id: string
  task?: string // id of the unit of development
  kind: string
  round: number
  status: string
  runner_id?: string
  attempt: number
  target_commit?: string
  outcome?: string
  error_kind?: string
  message?: string
  created_at: string
  ended_at?: string
  // Result of the step; agent steps report their cost.
  output?: { cost_usd?: number } | null
}

export interface PlanningConfig {
  plan_models: string[]
  default_model: string
  review_models: string[]
  plan_models_available: string[]
  review_models_available: string[]
  implement_models_available: string[]
  default_review_model: string
  // Per tool (claude, codex); "" is the CLI default.
  elaborate_models: Record<string, string[]>
  elaborate_models_available: Record<string, string[]>
  default_elaborate_models: Record<string, string>
  default_max_rounds: number
  default_round_mode: RoundMode
  auth_required: boolean
}

export interface AgentInfo {
  cli: string
  version?: string
  models?: string[]
}

export interface RunnerView {
  id: string
  capabilities: string[]
  agents: AgentInfo[]
  last_seen_at: string
  online: boolean
}

export interface AnswerInput {
  question_id: string
  selected?: string[]
  free_text?: string
}

// Mirrors pkg/contracts/spaces.go: work notebooks ("cuadernos").

export type SpaceStatus = 'active' | 'paused' | 'archived'
export type RepositoryRole = 'source' | 'docs' | 'specs' | 'infra' | 'design' | 'other'

export interface TagView {
  id: string
  name: string
  color?: string
  created_at: string
}

export interface SpaceView {
  id: string
  parent_id: string | null
  type: string
  name: string
  slug: string
  description?: string
  status: SpaceStatus
  color?: string
  icon?: string
  tags: TagView[]
  child_count: number
  has_primary_source: boolean
  created_at: string
  updated_at: string
  depth?: number
  children?: SpaceView[]
}

export interface SpaceRef {
  id: string
  type: string
  name: string
  slug: string
}

export interface SpaceRepositoryView {
  id: string
  space_id: string
  role: RepositoryRole
  url: string
  default_branch: string
  is_primary: boolean
  label?: string
}

export interface SpaceDetail extends SpaceView {
  ancestors: SpaceRef[]
  repositories: SpaceRepositoryView[]
  children: SpaceView[]
  warnings?: string[]
}

export interface SpaceTypeInfo {
  value: string
  label: string
  description: string
  suggested_parents: string[]
  any_parent: boolean
  root: boolean
}

export interface SpaceTypesMeta {
  types: SpaceTypeInfo[]
  statuses: SpaceStatus[]
  repository_roles: RepositoryRole[]
}

export interface SpaceFilter {
  parent_id?: string
  type?: string
  status?: string
  tag?: string
  tree?: boolean
  include_descendants?: boolean
}

// --- Runner registry --------------------------------------------------------

export interface ProjectRef {
  id: string
  name: string
}

export interface GitRemote {
  name: string
  url: string
}

export interface RepoInfo {
  key?: string
  remotes: GitRemote[]
  branch?: string
  commit?: string
  project_name?: string
  default_branch?: string
}

export type RunnerProcessStatus = 'idle' | 'busy' | 'offline'

export interface RunnerProcessView {
  id: string
  instance_id: string
  role?: string
  devcontainer_id: string
  working_copy_id: string
  root_path: string
  cwd?: string
  status: RunnerProcessStatus
  task?: string
  branch?: string
  commit?: string
  hostname?: string
  version?: string
  repo?: RepoInfo
  project?: ProjectRef
  started_at: string
  last_heartbeat_at: string
  ended_at?: string
}

export interface InstanceNode {
  id: string
  role?: string
  runner: RunnerProcessView
}

export interface WorkingCopyNode {
  id: string
  root_path: string
  hostname?: string
  instances: InstanceNode[]
}

export interface DevcontainerNode {
  id: string
  working_copies: WorkingCopyNode[]
}

export interface ProjectRunners {
  project: ProjectRef
  devcontainers: DevcontainerNode[]
}

export interface RunnerList {
  runners: RunnerProcessView[]
  absorbable_projects?: ProjectRef[]
}

export interface AbsorbRunnerResponse {
  project: ProjectRef
  source_repository?: SpaceRepositoryView
  instance_id: string
}

// Mirrors pkg/contracts/flows.go.
export type VersionStatus = 'draft' | 'published'

export interface WorkflowView {
  id: string
  space_id: string | null
  name: string
  global_default: boolean
  published_version: number
  has_draft: boolean
  has_tests: boolean
  policy?: string
  created_at: string
  updated_at: string
}

// definition is definition_json; layout holds the editor's node positions.
export interface WorkflowVersionView {
  flow_id: string
  version: number
  status: VersionStatus
  definition: unknown
  layout?: unknown
  has_tests: boolean
  policy?: string
  created_at: string
  published_at?: string
}

export interface WorkflowDetail extends WorkflowView {
  versions: WorkflowVersionView[]
}

export interface WorkflowIssue {
  step_id?: string
  tool?: string
  check?: string
  gate?: string
  code: string
  detail?: string
}

export interface ValidateWorkflowResponse {
  valid: boolean
  has_tests: boolean
  policy?: string
  issues: WorkflowIssue[]
}

export interface ResolvedWorkflow {
  flow_id: string
  name: string
  version: number
  source: 'idea' | 'space' | 'global'
  source_space_id?: string
  has_tests: boolean
  policy?: string
  // false for v2 flows: new tasks cannot pin them.
  runnable?: boolean
  not_runnable_reason?: string
}

export interface SkillTemplateView {
  key: string
  name: string
  role: string
  published_version: number
  has_draft: boolean
  created_at: string
}

export interface SkillVersionView {
  key: string
  version: number
  status: VersionStatus
  sha256: string
  content: string
  output_schema?: string
  variables: string[]
  created_at: string
  published_at?: string
}

export interface SkillDetail extends SkillTemplateView {
  versions: SkillVersionView[]
}

export interface RenderSkillResponse {
  text: string
  sha256: string
  missing: string[]
}

export type Lifecycle = 'legacy_integrate' | 'story_branch_v1'

// Mirrors pkg/contracts/runner.go IntegrationConflict.
export interface IntegrationConflict {
  path: string
  kind: string
  code: string
}

export interface ConflictResolution {
  path: string
  decision?: string
  justification: string
}

export interface ResolutionAttempt {
  n: number
  work_item_id: string
  model?: string
  prompt_ref?: string
  started_at: string
  ended_at?: string
  outcome?: string
  reason?: string
  candidate?: string
  candidate_tree?: string
  // A person resolved this commit by hand and the runner adopted it.
  manual?: boolean
}

export interface IntegrationResolution {
  role: string
  model?: string
  prompt_ref?: string
  max_attempts: number
  attempts?: ResolutionAttempt[]
  pause?: { reason: string; message: string; questions?: string[]; created_at: string }
  resolved?: boolean
  review_approved?: boolean
  accepted_attempt?: number
  // The pause a person answered with adopt_manual, while the runner verifies the merge.
  adopting?: { reason: string; message: string; questions?: string[]; created_at: string }
  changed_paths?: string[]
  outside_paths?: string[]
  resolutions?: ConflictResolution[]
  summary?: string
}

export type IntegrationStatus =
  | 'preparing' | 'resolving' | 'ready' | 'publishing' | 'integrated' | 'no_changes' | 'stale' | 'cancelled' | 'failed'

// Mirrors pkg/contracts/tasks.go ExecutionStoryIntegration.
export interface ExecutionStoryIntegration {
  operation_id: string
  title?: string
  status: IntegrationStatus
  checkpoint?: string
  target: string
  story_tip: string
  target_tip?: string
  merge_base?: string
  fast_forward?: boolean
  candidate_ref?: string
  candidate?: string
  result?: string
  conflicts?: IntegrationConflict[]
  reason?: string
  diagnostics?: string
  preparations: number
  publications?: number
  cleaned?: string[]
  warnings?: string[]
  merge_report_id?: string
  report_final?: boolean
  resolution?: IntegrationResolution
  override?: IntegrationOverride
}

// Mirrors pkg/contracts/idea_branches.go IntegrationOperation.
export interface IntegrationOperation {
  id: string
  idea_id: string
  idea_branch_id: string
  strategy: string
  target: string
  idea_tip: string
  target_tip: string
  candidate_ref?: string
  candidate_sha?: string
  result_sha?: string
  status: IntegrationStatus
  checkpoint?: string
  revision: number
  reason?: string
  merge_report_id?: string
  created_at: string
  updated_at: string
  completed_at?: string
}

export interface IntegrationResponse {
  decision: 'retry' | 'approve' | 'accept_attempt' | 'adopt_manual'
  note?: string
  answers?: string[]
  // The attempt accept_attempt takes; absent is the latest.
  attempt?: number
  // adopt_manual: the sha of the merge the person resolved and the branch they pushed.
  commit?: string
  branch?: string
}

export interface CleanupState {
  idea_id: string
  state: 'pending' | 'done' | 'failed'
  error?: string
  operation_id?: string
  runner_id?: string
  merge_report_id?: string
  updated_at: string
}

export type CheckMode = 'executed' | 'reused' | 'skipped_urgent' | 'pending'

export interface MergeReportCheck {
  id: string
  type: string
  scope: string
  status: string
  mode: CheckMode
  commit?: string
  tree?: string
  config_hash?: string
  source_commit?: string
  detail?: string
}

export interface MergeReportSHAs {
  story_base?: string
  story_tip_before?: string
  story_tip_after?: string
  branch_tip_before?: string
  branch_tip_after?: string
  source_tip?: string
  private_ref?: string
  target_tip_before?: string
  target_tip_after?: string
  merge_base?: string
  candidate?: string
  candidate_tree?: string
  commit?: string
}

// Mirrors pkg/contracts/sync.go ExecutionSync.
export interface ExecutionSync {
  operation_id: string
  integration?: string
  task: string
  target: string
  status: 'running' | 'done' | 'conflicts' | 'failed'
  reason?: string
  expected_tip: string
  tip?: string
  target_tip?: string
  conflicts?: IntegrationConflict[]
  reopened?: boolean
  merge_report_id?: string
  created_at: string
  ended_at?: string
}

export interface CorrectionRequest {
  title: string
  spec: string
  model?: string
  effort?: string
}

export type MergeOperation = 'publish_unit' | 'repair' | 'integration' | 'cleanup' | 'sync_target'

export interface MergeReportContent {
  version: string
  operation: MergeOperation
  operation_id: string
  outcome: string
  phase?: string
  reason?: string
  attempts?: number
  story_branch?: string
  into_branch?: string
  target?: string
  target_modified: boolean
  local_only: boolean
  task?: { id: string; title: string; branch?: string }
  shas: MergeReportSHAs
  checks?: MergeReportCheck[]
  urgency?: { enabled: boolean; by?: string; at?: string }
  conflicts?: IntegrationConflict[]
  cleaned?: string[]
  kept?: string[]
  warnings?: string[]
  comments?: IntegrationComment[]
  override?: IntegrationOverride
}

// Mirrors pkg/contracts IntegrationOverride: a person integrated despite failed checks.
export interface IntegrationOverride {
  by?: string
  at: string
  reason: string
  checks?: string[]
  failure?: string
}

// Mirrors pkg/contracts IntegrationComment: what a person said about an integration operation.
export interface IntegrationComment {
  id: number
  author?: string
  body: string
  kind: 'comment' | 'override_reason'
  created_at: string
}

export interface MergeReport {
  id: string
  idea_id: string
  task_id?: string
  operation: MergeOperation
  operation_id: string
  status: 'provisional' | 'final'
  outcome?: string
  report_id?: string
  content: MergeReportContent
  content_md: string
  narrative?: string
  created_at: string
  finalized_at?: string
}

// Selection policy (mirrors pkg/contracts/selection.go).
export interface TaskBudget {
  max_cost_usd: number
  max_minutes: number
}

export interface PolicyBand {
  min: number
  max: number
  model: string
  effort: string
  budget: TaskBudget
  warn?: string
}

export interface PolicyExceptions {
  models: string[]
  efforts: string[]
  require_approval: boolean
}

export interface RiskRule {
  required_checks: string[]
}

export interface PolicyDelegation {
  allow_subagents: boolean
  allowed_subagent_models: string[]
  shared_budget: boolean
}

export interface PolicyBudget {
  enforce: boolean
  thresholds: number[]
}

export interface SelectionPolicy {
  bands: PolicyBand[]
  exceptions: PolicyExceptions
  risk?: Record<string, RiskRule>
  delegation: PolicyDelegation
  budget: PolicyBudget
  legacy: string
}

export interface SelectionPolicyVersionView {
  version: number
  status: string
  policy: SelectionPolicy
  created_by?: string
  created_at: string
  published_by?: string
  published_at?: string
  problems?: string[]
}

export interface FactorScore {
  points: number | null
  reason: string
}

export interface TaskScores {
  uncertainty: FactorScore
  coupling: FactorScore
  coordination: FactorScore
  verification: FactorScore
}

export interface TaskRisk {
  level: string
  reason: string
  environment?: string
  permissions?: string
  data_class?: string
  reversibility?: string
  impact_scope?: string
}

export interface ExceptionRequest {
  model: string
  effort: string
  problem: string
  why_high_insufficient: string
  expected_result: string
  extra_budget_usd?: number
}

export interface TaskAssessment {
  outcome: string
  acceptance_criteria: string[]
  in_scope: string[]
  out_of_scope: string[]
  entry_points: string[]
  fixed_decisions: string[]
  open_questions: string[]
  scores: TaskScores
  risk: TaskRisk
  exception_request: ExceptionRequest | null
}

export interface ScoreEdit {
  factor: string
  points: number
  reason: string
  author: string
}

export interface SelectionException {
  request: ExceptionRequest
  decision?: { approved: boolean; approver: string; reason: string }
}

export interface TaskSelection {
  policy_version: number
  scores: TaskScores
  edits?: ScoreEdit[]
  exception?: SelectionException
  total: number
  band?: PolicyBand
  model?: string
  effort?: string
  budget: TaskBudget
  delegation: PolicyDelegation
  risk: TaskRisk
  required_checks?: string[]
  status: string
  problems?: string[]
}

export interface SelectionPolicyPreviewResponse {
  selection: TaskSelection
  complexity?: string
}

export interface ProposedSelection {
  model?: string
  effort?: string
}

// A unit of a plan version with the selection the active policy gives it.
export interface TaskSelectionView {
  unit_id: string
  // The task a subtask belongs to; absent for a task.
  parent_task_id?: string
  plan_version: number
  position: number
  assessment?: TaskAssessment
  selection: TaskSelection
  assessed_policy_version?: number
  proposed_ignored?: ProposedSelection
  updated_at: string
}

export interface TaskSelectionsResponse {
  plan_version: number
  units: TaskSelectionView[]
}

export interface EditTaskScoresRequest {
  scores: { factor: string; points: number }[]
  risk?: TaskRisk
  withdraw_exception?: boolean
  reason: string
  author?: string
}

export interface DecideTaskExceptionRequest {
  approved: boolean
  reason: string
  author?: string
}

export interface StepModelOverride {
  step: string
  model: string
}

// Selection pinned in a unit when the task was created.
export interface SelectionSnapshot extends TaskSelection {
  assessed_policy_version?: number
  budget_enforce: boolean
  thresholds?: number[]
  complexity?: string
  legacy?: boolean
  step_overrides?: StepModelOverride[]
}

// Consumption of a unit against its budget; the cost is the estimate of the
// provider, not the amount billed.
export interface TaskBudgetView {
  spent_usd: number
  elapsed_ms: number
  limit_usd?: number
  limit_minutes?: number
  extra_usd?: number
  extra_minutes?: number
  thresholds?: number[]
  enforced: boolean
  exhausted?: boolean
  violations?: number
}

export interface TaskBudgetEvent {
  seq: number
  at: string
  task: string
  kind: 'threshold' | 'paused' | 'extended' | 'violation'
  dimension?: 'cost' | 'time'
  threshold?: number
  spent_usd: number
  limit_usd?: number
  elapsed_ms: number
  limit_minutes?: number
  step_id?: string
  models?: string[]
  allowed?: string[]
  extra_usd?: number
  extra_minutes?: number
  author?: string
  reason?: string
}

export interface BudgetPause {
  dimension: 'cost' | 'time'
  spent_usd: number
  limit_usd?: number
  elapsed_ms: number
  limit_minutes?: number
}

export interface BudgetExtension {
  extra_usd?: number
  extra_minutes?: number
}

// Trace of a story or a task (GET /api/v1/{stories,executions}/{id}/trace).
export interface TraceTokens {
  cli_input_tokens: number
  cli_output_tokens: number
  cache_read_tokens: number
  cache_creation_tokens: number
  est_input_tokens: number
  est_output_tokens: number
  input_tokens: number
  output_tokens: number
  estimated_calls: number
}

export interface TraceTotals {
  cost_usd: number
  tokens: TraceTokens
  calls: number
  commands: number
  duration_ms: number
}

export interface TraceGroup extends TraceTotals {
  key: string
}

export interface TraceLinks {
  transcript?: string
  prompt?: string
  run?: string
}

export type TraceCallKind = 'call' | 'operation'

export type TracePendingKind = 'questions' | 'findings' | 'chat' | 'task_pause' | 'integration'

export interface TraceSource {
  kind: 'idea' | 'plan' | string
  version: number
  sent: boolean
  link?: string
}

export interface TraceRoundInput {
  answer_ids: number[]
  note_ids: number[]
}

export interface TraceResult {
  kind: 'plan' | 'review' | 'draft' | 'story' | 'message' | 'integration_report' | string
  id?: string
  version?: number
}

export interface TracePending {
  kind: TracePendingKind
  count: number
}

export interface TracePendingSummary {
  count: number
  oldest_call_id?: number
  oldest_operation_id?: string
}

export interface TraceCall {
  // 'operation' is an integration operation that made no call (id is 0).
  kind: TraceCallKind
  id: number
  idea_id?: string
  task_id?: string
  run_id: string
  step_attempt_id?: number
  work_item_id: string
  lease_attempt: number
  phase: string
  role: string
  step_id?: string
  unit_id?: string
  operation_id?: string
  round?: number
  provider?: string
  model?: string
  models_used?: string[]
  status: string
  error_kind?: string
  cost_usd?: number
  num_turns?: number
  duration_ms?: number
  started_at: string
  ended_at?: string
  usage?: Record<string, unknown>
  model_usage?: Record<string, unknown>
  tokens: TraceTokens
  cli_reported: boolean
  est_method?: string
  prompt_sha256?: string
  input_refs?: Record<string, unknown>
  findings_count?: number
  links: TraceLinks
  session?: string
  previous_call_id?: number
  resumed: boolean
  fallback: boolean
  prompt_sent?: 'full' | 'delta' | 'none' | string
  prompt_ref?: string
  skill_ref?: string
  source?: TraceSource
  responds_to_call_id?: number
  round_input?: TraceRoundInput
  result?: TraceResult
  pending?: TracePending
  read_only: boolean
}

export interface TraceCommand {
  id: number
  idea_id?: string
  task_id?: string
  run_id: string
  step_attempt_id: number
  work_item_id: string
  lease_attempt: number
  step_id?: string
  unit_id?: string
  operation_id?: string
  command: string
  dir?: string
  target_commit?: string
  exit_code?: number
  outcome: string
  classification?: string
  diagnostic?: string
  started_at: string
  ended_at?: string
  links: TraceLinks
}

export interface TraceCommandFailure {
  classification?: string
  exit_code?: number
  count: number
}

export interface TraceTokenGap {
  calls: number
  cli_tokens: number
  est_tokens: number
  diff: number
}

export interface TraceDeviation {
  task_id?: string
  step_id?: string
  attempts: number
  retries: number
  failures?: Record<string, number>
  feedback_chains?: string[][]
  adversary_findings: number
  failed_commands?: TraceCommandFailure[]
  budget_events?: Record<string, number>
  cost_usd: number
  median_cost_usd?: number
  cost_ratio?: number
  token_gap: TraceTokenGap
}

export interface TracePlanTask {
  id: string
  title: string
  goal?: string
  scope_md?: string
  assessment?: TaskAssessment
}

export interface TracePlan {
  idea_id?: string
  plan_version?: number
  summary?: string
  spec?: string
  units?: TracePlanTask[]
}

export interface TraceUntracked {
  run_id: string
  kind: string
  task_id?: string
  cost_usd?: number
  duration_ms?: number
  started_at?: string
  ended_at?: string
}

export interface StoryTraceView {
  idea_id?: string
  task_id?: string
  plan?: TracePlan
  totals: TraceTotals
  by_phase: TraceGroup[]
  by_task: TraceGroup[]
  by_step: TraceGroup[]
  by_role: TraceGroup[]
  by_model: TraceGroup[]
  calls: TraceCall[]
  commands: TraceCommand[]
  pending_summary: TracePendingSummary
  deviations: { by_task: TraceDeviation[]; by_step: TraceDeviation[] }
  untracked: TraceUntracked[]
}

export type ExecutionTraceView = StoryTraceView

export interface TraceFilter {
  task_id?: string
  phase?: string
  role?: string
  pending?: boolean
}

export interface SkillBlobView {
  sha256: string
  name: string
  content: string
}
