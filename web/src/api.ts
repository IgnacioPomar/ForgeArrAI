import type {
  CorrectionRequest,
  IdeaChatView,
  PostChatMessageRequest,
  RetryChatMessageRequest,
  SetChatPromptRequest,
  StartChatRequest,
  IntegrationComment,
  TaskSync,
  AbsorbRunnerResponse,
  AnswerInput,
  FlowDetail,
  FlowIssue,
  FlowVersionView,
  FlowView,
  IdeaPage,
  IdeaSummary,
  IdeaTraceView,
  IdeaView,
  IntegrationOperation,
  IntegrationResponse,
  MergeReport,
  ImplementationReport,
  PlanningConfig,
  PromptBlobView,
  TaskTraceView,
  TraceFilter,
  ProjectRunners,
  PromptDetail,
  PromptTemplateView,
  PromptVersionView,
  RenderPromptResponse,
  ResolvedFlow,
  RoundMode,
  RunDetail,
  IdeaProgressView,
  RunEventsPage,
  RunListItem,
  RunnerList,
  RunnerView,
  RunSummary,
  SpaceDetail,
  SpaceElaborationPromptView,
  SpaceFilter,
  SpaceRef,
  SpaceRepositoryView,
  SpaceTypesMeta,
  SpaceView,
  TagView,
  Triage,
  TaskHumanResponse,
  TaskView,
  ValidateFlowResponse,
  SelectionPolicy,
  SelectionPolicyPreviewResponse,
  SelectionPolicyVersionView,
  UnitAssessment,
  UnitSelectionsResponse,
  UnitSelectionView,
  EditUnitScoresRequest,
  DecideUnitExceptionRequest,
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
    public issues: FlowIssue[] = [],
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
    let issues: FlowIssue[] = []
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
  ideas: (includeCancelled = false, spaceId = '', includeDescendants = false, includeArchived = false, status = '') =>
    request<IdeaSummary[]>(
      'GET',
      `/api/v1/ideas${query({ include_cancelled: includeCancelled, space_id: spaceId, include_descendants: includeDescendants, include_archived: includeArchived, status })}`,
    ),
  // One page of the archived ideas of a notebook, most recently archived first.
  archivedIdeas: (spaceId: string, includeDescendants = false, limit = 20, offset = 0) =>
    request<IdeaPage>(
      'GET',
      '/api/v1/ideas/archived' + query({ space_id: spaceId, include_descendants: includeDescendants, limit: String(limit), offset: offset ? String(offset) : undefined }),
    ),
  archiveIdea: (id: string) => request<IdeaView>('POST', `/api/v1/ideas/${id}/archive`),
  unarchiveIdea: (id: string) => request<IdeaView>('POST', `/api/v1/ideas/${id}/unarchive`),
  reports: (ideaId: string) => request<ImplementationReport[]>('GET', `/api/v1/ideas/${ideaId}/reports`),
  report: (id: string) => request<ImplementationReport>('GET', `/api/v1/reports/${id}`),
  runs: (type = '', ideaId = '', taskId = '') => request<RunListItem[]>('GET', `/api/v1/runs${query({ type, idea_id: ideaId, task_id: taskId })}`),
  idea: (id: string) => request<IdeaView>('GET', `/api/v1/ideas/${id}`),
  createIdea: (req: {
    title: string
    body_md: string
    space_id?: string
    repo_path?: string
    branch?: string
    model?: string
    review_model?: string
    round_mode?: RoundMode
    max_rounds?: number
  }) => request<IdeaView>('POST', '/api/v1/ideas', req),
  updateIdea: (id: string, req: { title?: string; space_id?: string; model?: string; review_model?: string; round_mode?: RoundMode; max_rounds?: number }) =>
    request<IdeaView>('PATCH', `/api/v1/ideas/${id}`, req),
  addVersion: (id: string, body_md: string) => request<IdeaView>('POST', `/api/v1/ideas/${id}/versions`, { body_md }),
  startRound: (id: string, key: string, req: { model?: string; mode?: RoundMode } = {}) =>
    request<RunSummary>('POST', `/api/v1/ideas/${id}/rounds`, req, idem(key)),
  // Opens the story's elaboration conversation; the server defaults the tool and model.
  startChat: (id: string, req: StartChatRequest = {}) => request<IdeaChatView>('POST', `/api/v1/ideas/${id}/chat`, req),
  // The conversation, or null while the story has none (404).
  chat: (id: string) => chatOrNull(() => request<IdeaChatView>('GET', `/api/v1/ideas/${id}/chat`)),
  postChatMessage: (id: string, key: string, req: PostChatMessageRequest) =>
    request<IdeaChatView>('POST', `/api/v1/ideas/${id}/chat/messages`, req, idem(key)),
  retryChatMessage: (id: string, messageId: string, key: string, req: RetryChatMessageRequest = {}) =>
    request<IdeaChatView>('POST', `/api/v1/ideas/${id}/chat/messages/${messageId}/retry`, req, idem(key)),
  cancelChatMessage: (id: string, messageId: string) => request<IdeaChatView>('POST', `/api/v1/ideas/${id}/chat/messages/${messageId}/cancel`),
  // Stores the text the user edited as the current draft.
  saveChatDraft: (id: string, content_md: string) => request<IdeaChatView>('POST', `/api/v1/ideas/${id}/chat/drafts`, { content_md }),
  // Applies a draft as the next version of the story; plans nothing.
  applyChatDraft: (id: string, draftId: string, expected_version?: number) =>
    request<IdeaView>('POST', `/api/v1/ideas/${id}/chat/drafts/${draftId}/apply`, expected_version ? { expected_version } : {}),
  setChatPrompt: (id: string, req: SetChatPromptRequest) => request<IdeaChatView>('PUT', `/api/v1/ideas/${id}/chat/prompt`, req),
  answer: (id: string, key: string, round: number, answers: AnswerInput[], startNextRound: boolean, notes: string[] = []) =>
    request<IdeaView>('POST', `/api/v1/ideas/${id}/answers`, { round, answers, notes, start_next_round: startNextRound }, idem(key)),
  forceReady: (id: string, plan_version: number) => request<IdeaView>('POST', `/api/v1/ideas/${id}/force-ready`, { plan_version }),
  approve: (id: string, plan_version: number) => request<IdeaView>('POST', `/api/v1/ideas/${id}/approve`, { plan_version }),
  execute: (id: string, model: string, urgentSkipPublishChecks = false, resumeFailedItem?: string, acceptBaseChange = false) =>
    request<TaskView>('POST', `/api/v1/ideas/${id}/execute`, {
      model, urgent_skip_publish_checks: urgentSkipPublishChecks || undefined, resume_failed_item: resumeFailedItem, accept_base_change: acceptBaseChange || undefined,
    }),
  // Switches the checks of the publish_unit gate off (urgency) or on again.
  setUrgentSkip: (taskId: string, on: boolean, reason = '') =>
    request<TaskView>('PATCH', `/api/v1/tasks/${taskId}`, { urgent_skip_publish_checks: on, reason: reason || undefined }),
  prepareIntegration: (ideaId: string, key: string) =>
    request<IntegrationOperation>('POST', `/api/v1/ideas/${ideaId}/integration/prepare`, undefined, idem(key)),
  integration: (ideaId: string, opId: string) => request<IntegrationOperation>('GET', `/api/v1/ideas/${ideaId}/integrations/${opId}`),
  publishIntegration: (ideaId: string, op: IntegrationOperation, key: string) =>
    request<IntegrationOperation>(
      'POST',
      `/api/v1/ideas/${ideaId}/integrations/${op.id}/publish`,
      { candidate_sha: op.candidate_sha, expected_revision: op.revision },
      idem(key),
    ),
  // Integrates the candidate of a failed operation although its checks failed (they stay failed in the report).
  overrideIntegration: (ideaId: string, op: { operation_id: string; candidate?: string }, revision: number, reason: string, key: string, acknowledgeFailingTests = false) =>
    request<IntegrationOperation>(
      'POST',
      `/api/v1/ideas/${ideaId}/integrations/${op.operation_id}/override`,
      { candidate_sha: op.candidate, expected_revision: revision, reason, acknowledge_failing_tests: acknowledgeFailingTests || undefined },
      idem(key),
    ),
  // Appends a correction unit to the idea once the target has been merged into its branch.
  createCorrection: (ideaId: string, opId: string, req: CorrectionRequest) =>
    request<TaskSync>('POST', `/api/v1/ideas/${ideaId}/integrations/${opId}/correction`, req),
  cancelIntegration: (ideaId: string, opId: string) =>
    request<IntegrationOperation>('POST', `/api/v1/ideas/${ideaId}/integrations/${opId}/cancel`),
  respondIntegration: (ideaId: string, opId: string, resp: IntegrationResponse) =>
    request<IntegrationOperation>('POST', `/api/v1/ideas/${ideaId}/integrations/${opId}/respond`, resp),
  mergeReports: (ideaId: string) => request<MergeReport[]>('GET', `/api/v1/ideas/${ideaId}/merge-reports`),
  // The Markdown of a merge report (the download needs the bearer token, so it is fetched, not linked).
  mergeReportMd: async (id: string): Promise<string> => {
    const token = getToken()
    const res = await fetch(`/api/v1/merge-reports/${id}?format=md`, { headers: token ? { Authorization: `Bearer ${token}` } : {} })
    if (res.status === 401) onUnauthorized()
    if (!res.ok) throw new ApiError(res.status, 'http_' + res.status, res.statusText)
    return res.text()
  },
  task: (id: string) => request<TaskView>('GET', `/api/v1/tasks/${id}`),
  respondTask: (id: string, resp: TaskHumanResponse) => request<TaskView>('POST', `/api/v1/tasks/${id}/respond`, resp),
  startReview: (id: string, key: string, plan_version: number, model?: string) =>
    request<RunSummary>('POST', `/api/v1/ideas/${id}/reviews`, { plan_version, model }, idem(key)),
  triage: (findingId: string, decision: Exclude<Triage, 'pending'>, note?: string) =>
    request<void>('POST', `/api/v1/findings/${findingId}/triage`, { decision, note }),
  run: (id: string) => request<RunDetail>('GET', `/api/v1/runs/${id}`),
  runEvents: (id: string, cursor: number, limit = 500) => request<RunEventsPage>('GET', `/api/v1/runs/${id}/transcript?cursor=${cursor}&limit=${limit}`),
  attemptTranscript: (taskId: string, attemptId: number, cursor: number, limit = 500) =>
    request<RunEventsPage>('GET', `/api/v1/tasks/${taskId}/attempts/${attemptId}/transcript?cursor=${cursor}&limit=${limit}`),
  ideaTrace: (id: string, filter: TraceFilter = {}) => request<IdeaTraceView>('GET', `/api/v1/ideas/${id}/trace${query({ ...filter })}`),
  taskTrace: (id: string, filter: TraceFilter = {}) => request<TaskTraceView>('GET', `/api/v1/tasks/${id}/trace${query({ ...filter })}`),
  promptBlob: (sha: string) => request<PromptBlobView>('GET', `/api/v1/prompt-blobs/${sha}`),
  ideaProgress: (id: string) => request<IdeaProgressView>('GET', `/api/v1/ideas/${id}/progress`),
  integrationComments: (ideaId: string, opId: string) => request<IntegrationComment[]>('GET', `/api/v1/ideas/${ideaId}/integrations/${opId}/comments`),
  addIntegrationComment: (ideaId: string, opId: string, body: string, author?: string) =>
    request<IntegrationComment>('POST', `/api/v1/ideas/${ideaId}/integrations/${opId}/comments`, { body, author: author || undefined }),
  integrationTranscript: (ideaId: string, operationId: string, cursor: number, limit = 500) =>
    request<RunEventsPage>('GET', `/api/v1/ideas/${ideaId}/integrations/${operationId}/transcript?cursor=${cursor}&limit=${limit}`),
  cancelRun: (id: string) => request<void>('POST', `/api/v1/runs/${id}/cancel`),
  cancelIdea: (id: string) => request<IdeaView>('POST', `/api/v1/ideas/${id}/cancel`),
  deleteIdea: (id: string) => request<void>('DELETE', `/api/v1/ideas/${id}`),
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
export const flowsApi = {
  list: (spaceId = '') => request<FlowView[]>('GET', `/api/v1/flows${query({ space_id: spaceId })}`),
  get: (id: string) => request<FlowDetail>('GET', `/api/v1/flows/${id}`),
  create: (req: { name: string; space_id?: string | null; definition: unknown; layout?: unknown }) =>
    request<FlowDetail>('POST', '/api/v1/flows', req),
  rename: (id: string, name: string) => request<FlowDetail>('PATCH', `/api/v1/flows/${id}`, { name }),
  saveDraft: (id: string, definition: unknown, layout?: unknown) =>
    request<FlowVersionView>('PUT', `/api/v1/flows/${id}/draft`, { definition, layout }),
  discardDraft: (id: string) => request<void>('DELETE', `/api/v1/flows/${id}/draft`),
  publish: (id: string) => request<FlowVersionView>('POST', `/api/v1/flows/${id}/publish`),
  duplicate: (id: string, version: number) => request<FlowVersionView>('POST', `/api/v1/flows/${id}/versions/${version}/duplicate`),
  makeDefault: (id: string) => request<void>('POST', `/api/v1/flows/${id}/make-default`),
  validate: (definition: unknown) => request<ValidateFlowResponse>('POST', '/api/v1/flows/validate', { definition }),
  prompts: () => request<PromptTemplateView[]>('GET', '/api/v1/prompts'),
  prompt: (key: string) => request<PromptDetail>('GET', `/api/v1/prompts/${key}`),
  createPrompt: (req: { key: string; name: string; role: string; content: string; output_schema?: string }) =>
    request<PromptDetail>('POST', '/api/v1/prompts', req),
  savePromptDraft: (key: string, content: string, output_schema?: string) =>
    request<PromptVersionView>('PUT', `/api/v1/prompts/${key}/draft`, { content, output_schema }),
  publishPrompt: (key: string) => request<PromptVersionView>('POST', `/api/v1/prompts/${key}/publish`),
  duplicatePrompt: (key: string, version: number) =>
    request<PromptVersionView>('POST', `/api/v1/prompts/${key}/versions/${version}/duplicate`),
  renderPrompt: (key: string, version: number, variables: Record<string, string>) =>
    request<RenderPromptResponse>('POST', `/api/v1/prompts/${key}/versions/${version}/render`, { variables }),
  // Flow assignment: a notebook's default and an idea's override (null clears).
  spaceFlow: (id: string) => request<ResolvedFlow>('GET', `/api/v1/spaces/${id}/flow`),
  setSpaceFlow: (id: string, flowId: string | null) => request<ResolvedFlow>('PUT', `/api/v1/spaces/${id}/flow`, { flow_id: flowId }),
  ideaFlow: (id: string) => request<ResolvedFlow>('GET', `/api/v1/ideas/${id}/flow`),
  setIdeaFlow: (id: string, flowId: string | null) => request<ResolvedFlow>('PUT', `/api/v1/ideas/${id}/flow`, { flow_id: flowId }),
  // Elaboration prompt of a notebook (null inherits).
  spaceElaborationPrompt: (id: string) => request<SpaceElaborationPromptView>('GET', `/api/v1/spaces/${id}/elaboration-prompt`),
  setSpaceElaborationPrompt: (id: string, key: string | null) =>
    request<SpaceElaborationPromptView>('PUT', `/api/v1/spaces/${id}/elaboration-prompt`, { key }),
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
  preview: (assessment: UnitAssessment, policy?: SelectionPolicy) =>
    request<SelectionPolicyPreviewResponse>('POST', '/api/v1/selection-policy/preview', { policy, assessment }),
}

// Selection of the units of a plan: scores, corrections and exceptions.
export const selectionApi = {
  units: (ideaId: string, version: number) => {
    const r = selectionRoutes.units(ideaId, version)
    return request<UnitSelectionsResponse>(r.method, r.path)
  },
  editScores: (ideaId: string, version: number, unit: string, req: EditUnitScoresRequest) => {
    const r = selectionRoutes.editScores(ideaId, version, unit, req)
    return request<UnitSelectionView>(r.method, r.path, r.body)
  },
  decideException: (ideaId: string, version: number, unit: string, req: DecideUnitExceptionRequest) => {
    const r = selectionRoutes.decideException(ideaId, version, unit, req)
    return request<UnitSelectionView>(r.method, r.path, r.body)
  },
}
