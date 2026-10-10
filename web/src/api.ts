import type {
  AnswerInput,
  IdeaSummary,
  IdeaView,
  PlanningConfig,
  RoundMode,
  RunDetail,
  RunEventsPage,
  RunnerView,
  RunSummary,
  Triage,
  TaskView,
} from './types'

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
    try {
      const e = await res.json()
      code = e.code ?? code
      message = e.message || e.code || message
    } catch {
      // not a JSON error body
    }
    throw new ApiError(res.status, code, message)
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
  ideas: (includeCancelled = false) => request<IdeaSummary[]>('GET', `/api/v1/ideas${includeCancelled ? '?include_cancelled=true' : ''}`),
  idea: (id: string) => request<IdeaView>('GET', `/api/v1/ideas/${id}`),
  createIdea: (req: {
    title: string
    body_md: string
    repo_path?: string
    branch?: string
    model?: string
    review_model?: string
    round_mode?: RoundMode
    max_rounds?: number
  }) => request<IdeaView>('POST', '/api/v1/ideas', req),
  updateIdea: (id: string, req: { title?: string; model?: string; review_model?: string; round_mode?: RoundMode; max_rounds?: number }) =>
    request<IdeaView>('PATCH', `/api/v1/ideas/${id}`, req),
  addVersion: (id: string, body_md: string) => request<IdeaView>('POST', `/api/v1/ideas/${id}/versions`, { body_md }),
  startRound: (id: string, key: string, req: { model?: string; mode?: RoundMode } = {}) =>
    request<RunSummary>('POST', `/api/v1/ideas/${id}/rounds`, req, idem(key)),
  answer: (id: string, key: string, round: number, answers: AnswerInput[], startNextRound: boolean) =>
    request<IdeaView>('POST', `/api/v1/ideas/${id}/answers`, { round, answers, start_next_round: startNextRound }, idem(key)),
  forceReady: (id: string, plan_version: number) => request<IdeaView>('POST', `/api/v1/ideas/${id}/force-ready`, { plan_version }),
  approve: (id: string, plan_version: number) => request<IdeaView>('POST', `/api/v1/ideas/${id}/approve`, { plan_version }),
  execute: (id: string, model: string, repo_path?: string) => request<TaskView>('POST', `/api/v1/ideas/${id}/execute`, { model, repo_path }),
  task: (id: string) => request<TaskView>('GET', `/api/v1/tasks/${id}`),
  startReview: (id: string, key: string, plan_version: number, model?: string) =>
    request<RunSummary>('POST', `/api/v1/ideas/${id}/reviews`, { plan_version, model }, idem(key)),
  triage: (findingId: string, decision: Exclude<Triage, 'pending'>, note?: string) =>
    request<void>('POST', `/api/v1/findings/${findingId}/triage`, { decision, note }),
  run: (id: string) => request<RunDetail>('GET', `/api/v1/runs/${id}`),
  runEvents: (id: string, after: number, limit = 500) => request<RunEventsPage>('GET', `/api/v1/runs/${id}/events?after=${after}&limit=${limit}`),
  cancelRun: (id: string) => request<void>('POST', `/api/v1/runs/${id}/cancel`),
  cancelIdea: (id: string) => request<IdeaView>('POST', `/api/v1/ideas/${id}/cancel`),
  deleteIdea: (id: string) => request<void>('DELETE', `/api/v1/ideas/${id}`),
}
