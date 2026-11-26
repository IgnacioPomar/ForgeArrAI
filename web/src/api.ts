import type {
  CorrectionRequest,
  StoryChatView,
  PostChatMessageRequest,
  RetryChatMessageRequest,
  SetChatSkillRequest,
  StartChatRequest,
  IntegrationComment,
  ExecutionSync,
  AbsorbRunnerResponse,
  AnswerInput,
  WorkflowDetail,
  WorkflowIssue,
  WorkflowVersionView,
  WorkflowView,
  StoryPage,
  StorySummary,
  StoryTraceView,
  StoryView,
  IntegrationOperation,
  IntegrationResponse,
  MergeReport,
  ImplementationReport,
  PlanningConfig,
  SkillBlobView,
  ExecutionTraceView,
  TraceFilter,
  ProjectRunners,
  SkillDetail,
  SkillTemplateView,
  SkillVersionView,
  RenderSkillResponse,
  ResolvedWorkflow,
  RoundMode,
  RunDetail,
  StoryProgressView,
  RunEventsPage,
  RunListItem,
  RunnerList,
  RunnerView,
  RunSummary,
  SpaceDetail,
  SpaceElaborationSkillView,
  SpaceFilter,
  SpaceRef,
  SpaceRepositoryView,
  SpaceTypesMeta,
  SpaceView,
  TagView,
  Triage,
  ExecutionHumanResponse,
  ExecutionView,
  ValidateWorkflowResponse,
  SelectionPolicy,
  SelectionPolicyPreviewResponse,
  SelectionPolicyVersionView,
  TaskAssessment,
  TaskSelectionsResponse,
  TaskSelectionView,
  EditTaskScoresRequest,
  DecideTaskExceptionRequest,
} from './types'

import { selectionRoutes } from './selectionRoutes'
import { chatOrNull } from './elaboration'

const TOKEN_KEY = 'forgearrai.token'

export function getToken(): string {
  try {
    return sessionStorage.getItem(TOKEN_KEY) ?? ''
  } catch {
    return ''
  }
}

export function setToken(token: string) {
  try {
    if (token) sessionStorage.setItem(TOKEN_KEY, token)
    else sessionStorage.removeItem(TOKEN_KEY)
  } catch {
    // Storage unavailable: the token lives only for this page.
  }
}

export class ApiError extends Error {
  constructor(
    public status: number,
    public code: string,
    message: string,
    // Issues of a flow that does not validate (422 invalid_flow).
    public issues: WorkflowIssue[] = [],
    // Problems of a selection policy that cannot be published (422 invalid_policy).
    public problems: string[] = [],
  ) {
    super(message)
  }
}

// Called on 401 so the app can ask for a token.
export let onUnauthorized: () => void = () => {}
export function setUnauthorizedHandler(fn: () => void) {
  onUnauthorized = fn
}

async function request<T>(method: string, path: string, body?: unknown, headers: Record<string, string> = {}): Promise<T> {
  const token = getToken()
  const res = await fetch(path, {
    method,
    headers: {
      ...(body !== undefined ? { 'Content-Type': 'application/json' } : {}),
      ...(token ? { Authorization: `Bearer ${token}` } : {}),
      ...headers,
    },
    body: body !== undefined ? JSON.stringify(body) : undefined,
  })
  if (res.status === 401) onUnauthorized()
  if (!res.ok) {
    let code = 'http_' + res.status
    let message = res.statusText
    let issues: WorkflowIssue[] = []
    let problems: string[] = []
    try {
      const e = await res.json()
      code = e.code ?? code
      message = e.message || e.code || message
      issues = e.issues ?? []
      problems = e.problems ?? []
    } catch {
      // not a JSON error body
    }
    throw new ApiError(res.status, code, message, issues, problems)
  }
  if (res.status === 204) return undefined as T
  const text = await res.text()
  return (text ? JSON.parse(text) : undefined) as T
}

// One key per user action, issued by the server: a repeated click or a retried
// request that reuses it does not start a second run.
const idem = (key: string) => ({ 'Idempotency-Key': key })

export const api = {
  idempotencyKey: () => request<{ key: string }>('GET', '/api/v1/idempotency-key').then((r) => r.key),
  config: () => request<PlanningConfig>('GET', '/api/v1/config'),
  runners: () => request<RunnerView[]>('GET', '/api/v1/runners'),
  stories: (includeCancelled = false, spaceId = '', includeDescendants = false, includeArchived = false, status = '') =>
    request<StorySummary[]>(
      'GET',
      `/api/v1/stories${query({ include_cancelled: includeCancelled, space_id: spaceId, include_descendants: includeDescendants, include_archived: includeArchived, status })}`,
    ),
  // One page of the archived stories of a notebook, most recently archived first.
  archivedStories: (spaceId: string, includeDescendants = false, limit = 20, offset = 0) =>
    request<StoryPage>(
      'GET',
      '/api/v1/stories/archived' + query({ space_id: spaceId, include_descendants: includeDescendants, limit: String(limit), offset: offset ? String(offset) : undefined }),
    ),
  archiveStory: (id: string) => request<StoryView>('POST', `/api/v1/stories/${id}/archive`),
  unarchiveStory: (id: string) => request<StoryView>('POST', `/api/v1/stories/${id}/unarchive`),
  reports: (storyId: string) => request<ImplementationReport[]>('GET', `/api/v1/stories/${storyId}/reports`),
  report: (id: string) => request<ImplementationReport>('GET', `/api/v1/reports/${id}`),
  runs: (type = '', storyId = '', executionId = '') => request<RunListItem[]>('GET', `/api/v1/runs${query({ type, idea_id: storyId, task_id: executionId })}`),
  story: (id: string) => request<StoryView>('GET', `/api/v1/stories/${id}`),
  createStory: (req: {
    title: string
    body_md: string
    space_id?: string
    repo_path?: string
    branch?: string
    model?: string
    review_model?: string
    round_mode?: RoundMode
    max_rounds?: number
  }) => request<StoryView>('POST', '/api/v1/stories', req),
  updateStory: (id: string, req: { title?: string; space_id?: string; model?: string; review_model?: string; round_mode?: RoundMode; max_rounds?: number }) =>
    request<StoryView>('PATCH', `/api/v1/stories/${id}`, req),
  addVersion: (id: string, body_md: string) => request<StoryView>('POST', `/api/v1/stories/${id}/versions`, { body_md }),
  startRound: (id: string, key: string, req: { model?: string; mode?: RoundMode } = {}) =>
    request<RunSummary>('POST', `/api/v1/stories/${id}/rounds`, req, idem(key)),
  // Opens the story's elaboration conversation; the server defaults the tool and model.
  startChat: (id: string, req: StartChatRequest = {}) => request<StoryChatView>('POST', `/api/v1/stories/${id}/chat`, req),
  // The conversation, or null while the story has none (404).
  chat: (id: string) => chatOrNull(() => request<StoryChatView>('GET', `/api/v1/stories/${id}/chat`)),
  postChatMessage: (id: string, key: string, req: PostChatMessageRequest) =>
    request<StoryChatView>('POST', `/api/v1/stories/${id}/chat/messages`, req, idem(key)),
  retryChatMessage: (id: string, messageId: string, key: string, req: RetryChatMessageRequest = {}) =>
    request<StoryChatView>('POST', `/api/v1/stories/${id}/chat/messages/${messageId}/retry`, req, idem(key)),
  cancelChatMessage: (id: string, messageId: string) => request<StoryChatView>('POST', `/api/v1/stories/${id}/chat/messages/${messageId}/cancel`),
  // Stores the text the user edited as the current draft.
  saveChatDraft: (id: string, content_md: string) => request<StoryChatView>('POST', `/api/v1/stories/${id}/chat/drafts`, { content_md }),
  // Applies a draft as the next version of the story; plans nothing.
  applyChatDraft: (id: string, draftId: string, expected_version?: number) =>
    request<StoryView>('POST', `/api/v1/stories/${id}/chat/drafts/${draftId}/apply`, expected_version ? { expected_version } : {}),
  setChatSkill: (id: string, req: SetChatSkillRequest) => request<StoryChatView>('PUT', `/api/v1/stories/${id}/chat/prompt`, req),
  answer: (id: string, key: string, round: number, answers: AnswerInput[], startNextRound: boolean, notes: string[] = []) =>
    request<StoryView>('POST', `/api/v1/stories/${id}/answers`, { round, answers, notes, start_next_round: startNextRound }, idem(key)),
  forceReady: (id: string, plan_version: number) => request<StoryView>('POST', `/api/v1/stories/${id}/force-ready`, { plan_version }),
  approve: (id: string, plan_version: number) => request<StoryView>('POST', `/api/v1/stories/${id}/approve`, { plan_version }),
  execute: (id: string, model: string, urgentSkipPublishChecks = false, resumeFailedItem?: string, acceptBaseChange = false) =>
    request<ExecutionView>('POST', `/api/v1/stories/${id}/execute`, {
      model, urgent_skip_publish_checks: urgentSkipPublishChecks || undefined, resume_failed_item: resumeFailedItem, accept_base_change: acceptBaseChange || undefined,
    }),
  // Switches the checks of the publish_unit gate off (urgency) or on again.
  setUrgentSkip: (executionId: string, on: boolean, reason = '') =>
    request<ExecutionView>('PATCH', `/api/v1/executions/${executionId}`, { urgent_skip_publish_checks: on, reason: reason || undefined }),
  prepareIntegration: (storyId: string, key: string) =>
    request<IntegrationOperation>('POST', `/api/v1/stories/${storyId}/integration/prepare`, undefined, idem(key)),
  integration: (storyId: string, opId: string) => request<IntegrationOperation>('GET', `/api/v1/stories/${storyId}/integrations/${opId}`),
  publishIntegration: (storyId: string, op: IntegrationOperation, key: string) =>
    request<IntegrationOperation>(
      'POST',
      `/api/v1/stories/${storyId}/integrations/${op.id}/publish`,
      { candidate_sha: op.candidate_sha, expected_revision: op.revision },
      idem(key),
    ),
  // Integrates the candidate of a failed operation although its checks failed (they stay failed in the report).
  overrideIntegration: (storyId: string, op: { operation_id: string; candidate?: string }, revision: number, reason: string, key: string, acknowledgeFailingTests = false) =>
    request<IntegrationOperation>(
      'POST',
      `/api/v1/stories/${storyId}/integrations/${op.operation_id}/override`,
      { candidate_sha: op.candidate, expected_revision: revision, reason, acknowledge_failing_tests: acknowledgeFailingTests || undefined },
      idem(key),
    ),
  // Appends a correction unit to the story once the target has been merged into its branch.
  createCorrection: (storyId: string, opId: string, req: CorrectionRequest) =>
    request<ExecutionSync>('POST', `/api/v1/stories/${storyId}/integrations/${opId}/correction`, req),
  cancelIntegration: (storyId: string, opId: string) =>
    request<IntegrationOperation>('POST', `/api/v1/stories/${storyId}/integrations/${opId}/cancel`),
  respondIntegration: (storyId: string, opId: string, resp: IntegrationResponse) =>
    request<IntegrationOperation>('POST', `/api/v1/stories/${storyId}/integrations/${opId}/respond`, resp),
  mergeReports: (storyId: string) => request<MergeReport[]>('GET', `/api/v1/stories/${storyId}/merge-reports`),
  // The Markdown of a merge report (the download needs the bearer token, so it is fetched, not linked).
  mergeReportMd: async (id: string): Promise<string> => {
    const token = getToken()
    const res = await fetch(`/api/v1/merge-reports/${id}?format=md`, { headers: token ? { Authorization: `Bearer ${token}` } : {} })
    if (res.status === 401) onUnauthorized()
    if (!res.ok) throw new ApiError(res.status, 'http_' + res.status, res.statusText)
    return res.text()
  },
  task: (id: string) => request<ExecutionView>('GET', `/api/v1/executions/${id}`),
  retryTaskReport: (id: string, taskId: string) => request<ExecutionView>('POST', `/api/v1/executions/${id}/tasks/${taskId}/report/retry`),
  respondExecution: (id: string, resp: ExecutionHumanResponse) => request<ExecutionView>('POST', `/api/v1/executions/${id}/respond`, resp),
  startReview: (id: string, key: string, plan_version: number, model?: string) =>
    request<RunSummary>('POST', `/api/v1/stories/${id}/reviews`, { plan_version, model }, idem(key)),
  triage: (findingId: string, decision: Exclude<Triage, 'pending'>, note?: string) =>
    request<void>('POST', `/api/v1/findings/${findingId}/triage`, { decision, note }),
  run: (id: string) => request<RunDetail>('GET', `/api/v1/runs/${id}`),
  runEvents: (id: string, cursor: number, limit = 500) => request<RunEventsPage>('GET', `/api/v1/runs/${id}/transcript?cursor=${cursor}&limit=${limit}`),
  attemptTranscript: (executionId: string, attemptId: number, cursor: number, limit = 500) =>
    request<RunEventsPage>('GET', `/api/v1/executions/${executionId}/attempts/${attemptId}/transcript?cursor=${cursor}&limit=${limit}`),
  storyTrace: (id: string, filter: TraceFilter = {}) => request<StoryTraceView>('GET', `/api/v1/stories/${id}/trace${query({ ...filter })}`),
  executionTrace: (id: string, filter: TraceFilter = {}) => request<ExecutionTraceView>('GET', `/api/v1/executions/${id}/trace${query({ ...filter })}`),
  skillBlob: (sha: string) => request<SkillBlobView>('GET', `/api/v1/skill-blobs/${sha}`),
  storyProgress: (id: string) => request<StoryProgressView>('GET', `/api/v1/stories/${id}/progress`),
  integrationComments: (storyId: string, opId: string) => request<IntegrationComment[]>('GET', `/api/v1/stories/${storyId}/integrations/${opId}/comments`),
  addIntegrationComment: (storyId: string, opId: string, body: string, author?: string) =>
    request<IntegrationComment>('POST', `/api/v1/stories/${storyId}/integrations/${opId}/comments`, { body, author: author || undefined }),
  integrationTranscript: (storyId: string, operationId: string, cursor: number, limit = 500) =>
    request<RunEventsPage>('GET', `/api/v1/stories/${storyId}/integrations/${operationId}/transcript?cursor=${cursor}&limit=${limit}`),
  cancelRun: (id: string) => request<void>('POST', `/api/v1/runs/${id}/cancel`),
  cancelStory: (id: string) => request<StoryView>('POST', `/api/v1/stories/${id}/cancel`),
  deleteStory: (id: string) => request<void>('DELETE', `/api/v1/stories/${id}`),
}

// query builds a query string from the set values (false and '' are left out).
function query(params: Record<string, string | boolean | undefined>): string {
  const q = new URLSearchParams()
  for (const [k, v] of Object.entries(params)) {
    if (v === undefined || v === '' || v === false) continue
    q.set(k, String(v))
  }
  const s = q.toString()
  return s ? `?${s}` : ''
}

export interface SpaceInput {
  parent_id?: string | null
  type?: string
  name?: string
  slug?: string
  description?: string
  status?: string
  color?: string
  icon?: string
}

export interface RepositoryInput {
  role?: string
  url?: string
  default_branch?: string
  is_primary?: boolean
  label?: string
}

export const spacesApi = {
  meta: () => request<SpaceTypesMeta>('GET', '/api/v1/meta/space-types'),
  list: (f: SpaceFilter = {}) => request<SpaceView[]>('GET', `/api/v1/spaces${query({ ...f })}`),
  get: (id: string) => request<SpaceDetail>('GET', `/api/v1/spaces/${id}`),
  ancestors: (id: string) => request<SpaceRef[]>('GET', `/api/v1/spaces/${id}/ancestors`),
  create: (req: SpaceInput) => request<SpaceDetail>('POST', '/api/v1/spaces', req),
  update: (id: string, req: SpaceInput) => request<SpaceDetail>('PATCH', `/api/v1/spaces/${id}`, req),
  remove: (id: string) => request<void>('DELETE', `/api/v1/spaces/${id}`),
  move: (id: string, parentId: string | null) => request<SpaceDetail>('POST', `/api/v1/spaces/${id}/move`, { parent_id: parentId }),
  archive: (id: string, cascade: boolean) => request<SpaceDetail>('POST', `/api/v1/spaces/${id}/archive`, { cascade }),
  unarchive: (id: string) => request<SpaceDetail>('POST', `/api/v1/spaces/${id}/unarchive`),
  repositories: (id: string) => request<SpaceRepositoryView[]>('GET', `/api/v1/spaces/${id}/repositories`),
  addRepository: (id: string, req: RepositoryInput) => request<SpaceRepositoryView>('POST', `/api/v1/spaces/${id}/repositories`, req),
  updateRepository: (id: string, repoId: string, req: RepositoryInput) =>
    request<SpaceRepositoryView>('PATCH', `/api/v1/spaces/${id}/repositories/${repoId}`, req),
  removeRepository: (id: string, repoId: string) => request<void>('DELETE', `/api/v1/spaces/${id}/repositories/${repoId}`),
  copyParentRepositories: (id: string) => request<SpaceRepositoryView[]>('POST', `/api/v1/spaces/${id}/repositories/copy-from-parent`),
  tags: (q = '', limit = 0) => request<TagView[]>('GET', `/api/v1/tags${query({ q, limit: limit ? String(limit) : undefined })}`),
  createTag: (name: string, color?: string) => request<TagView>('POST', '/api/v1/tags', { name, color }),
  updateTag: (id: string, req: { name?: string; color?: string }) => request<TagView>('PATCH', `/api/v1/tags/${id}`, req),
  deleteTag: (id: string) => request<void>('DELETE', `/api/v1/tags/${id}`),
  assignTag: (id: string, tagId: string) => request<void>('PUT', `/api/v1/spaces/${id}/tags/${tagId}`),
  unassignTag: (id: string, tagId: string) => request<void>('DELETE', `/api/v1/spaces/${id}/tags/${tagId}`),
}

// Runner registry: runners of a notebook, unassigned runners and absorption.
export const runnersApi = {
  ofSpace: (spaceId: string) => request<ProjectRunners>('GET', `/api/v1/spaces/${spaceId}/runners`),
  unassigned: () => request<RunnerList>('GET', '/api/v1/runners?unassigned=true'),
  all: () => request<RunnerList>('GET', '/api/v1/runner-processes'),
  absorb: (spaceId: string, runnerId: string, role?: string) =>
    request<AbsorbRunnerResponse>('POST', `/api/v1/spaces/${spaceId}/absorb-runner`, { runner_id: runnerId, role }),
}

// Flows: versioned definitions (one draft, immutable published versions) and
// the prompts their agent steps reference.
export const workflowsApi = {
  list: (spaceId = '') => request<WorkflowView[]>('GET', `/api/v1/workflows${query({ space_id: spaceId })}`),
  get: (id: string) => request<WorkflowDetail>('GET', `/api/v1/workflows/${id}`),
  create: (req: { name: string; space_id?: string | null; definition: unknown; layout?: unknown }) =>
    request<WorkflowDetail>('POST', '/api/v1/workflows', req),
  rename: (id: string, name: string) => request<WorkflowDetail>('PATCH', `/api/v1/workflows/${id}`, { name }),
  saveDraft: (id: string, definition: unknown, layout?: unknown) =>
    request<WorkflowVersionView>('PUT', `/api/v1/workflows/${id}/draft`, { definition, layout }),
  discardDraft: (id: string) => request<void>('DELETE', `/api/v1/workflows/${id}/draft`),
  publish: (id: string) => request<WorkflowVersionView>('POST', `/api/v1/workflows/${id}/publish`),
  duplicate: (id: string, version: number) => request<WorkflowVersionView>('POST', `/api/v1/workflows/${id}/versions/${version}/duplicate`),
  makeDefault: (id: string) => request<void>('POST', `/api/v1/workflows/${id}/make-default`),
  validate: (definition: unknown) => request<ValidateWorkflowResponse>('POST', '/api/v1/workflows/validate', { definition }),
  prompts: () => request<SkillTemplateView[]>('GET', '/api/v1/skills'),
  prompt: (key: string) => request<SkillDetail>('GET', `/api/v1/skills/${key}`),
  createSkill: (req: { key: string; name: string; role: string; content: string; output_schema?: string }) =>
    request<SkillDetail>('POST', '/api/v1/skills', req),
  saveSkillDraft: (key: string, content: string, output_schema?: string) =>
    request<SkillVersionView>('PUT', `/api/v1/skills/${key}/draft`, { content, output_schema }),
  publishSkill: (key: string) => request<SkillVersionView>('POST', `/api/v1/skills/${key}/publish`),
  duplicateSkill: (key: string, version: number) =>
    request<SkillVersionView>('POST', `/api/v1/skills/${key}/versions/${version}/duplicate`),
  renderSkill: (key: string, version: number, variables: Record<string, string>) =>
    request<RenderSkillResponse>('POST', `/api/v1/skills/${key}/versions/${version}/render`, { variables }),
  // Flow assignment: a notebook's default and a story's override (null clears).
  spaceWorkflow: (id: string) => request<ResolvedWorkflow>('GET', `/api/v1/spaces/${id}/flow`),
  setSpaceWorkflow: (id: string, workflowId: string | null) => request<ResolvedWorkflow>('PUT', `/api/v1/spaces/${id}/flow`, { flow_id: workflowId }),
  storyWorkflow: (id: string) => request<ResolvedWorkflow>('GET', `/api/v1/stories/${id}/flow`),
  setStoryWorkflow: (id: string, workflowId: string | null) => request<ResolvedWorkflow>('PUT', `/api/v1/stories/${id}/flow`, { flow_id: workflowId }),
  // Elaboration prompt of a notebook (null inherits).
  spaceElaborationSkill: (id: string) => request<SpaceElaborationSkillView>('GET', `/api/v1/spaces/${id}/elaboration-prompt`),
  setSpaceElaborationSkill: (id: string, key: string | null) =>
    request<SpaceElaborationSkillView>('PUT', `/api/v1/spaces/${id}/elaboration-prompt`, { key }),
}

// Selection policy: one global policy, a draft and immutable published versions.
export const policyApi = {
  active: () => request<SelectionPolicyVersionView>('GET', '/api/v1/selection-policy'),
  versions: () => request<SelectionPolicyVersionView[]>('GET', '/api/v1/selection-policy/versions'),
  draft: () => request<SelectionPolicyVersionView>('GET', '/api/v1/selection-policy/draft'),
  saveDraft: (policy: SelectionPolicy, author?: string) =>
    request<SelectionPolicyVersionView>('PUT', '/api/v1/selection-policy/draft', { policy, author }),
  discardDraft: () => request<void>('DELETE', '/api/v1/selection-policy/draft'),
  publish: (author?: string) => request<SelectionPolicyVersionView>('POST', '/api/v1/selection-policy/publish', { author }),
  preview: (assessment: TaskAssessment, policy?: SelectionPolicy) =>
    request<SelectionPolicyPreviewResponse>('POST', '/api/v1/selection-policy/preview', { policy, assessment }),
}

// Selection of the units of a plan: scores, corrections and exceptions.
export const selectionApi = {
  units: (storyId: string, version: number) => {
    const r = selectionRoutes.units(storyId, version)
    return request<TaskSelectionsResponse>(r.method, r.path)
  },
  editScores: (storyId: string, version: number, unit: string, req: EditTaskScoresRequest) => {
    const r = selectionRoutes.editScores(storyId, version, unit, req)
    return request<TaskSelectionView>(r.method, r.path, r.body)
  },
  decideException: (storyId: string, version: number, unit: string, req: DecideTaskExceptionRequest) => {
    const r = selectionRoutes.decideException(storyId, version, unit, req)
    return request<TaskSelectionView>(r.method, r.path, r.body)
  },
}
