import type { ProgressStepView, TraceCall, TraceCommand, TracePendingSummary } from './types'
import { planVersionOf, roleLabel, sortedCalls } from './trace.ts'
import { attemptIds, orphanCalls } from './executionsView.ts'

// Pure logic of the list of calls: chronological order, grouping by task and
// round, the block per task of the story list, titles, filters and the oldest
// call waiting for a person. The components only render what these return.

// isExecutionCall says whether a call belongs to the execution of a task
// (implementer, adversary); those are listed inside the task, and the story
// list shows one block per task instead.
export function isExecutionCall(c: TraceCall): boolean {
  return c.kind !== 'operation' && !!c.task_id && c.phase === 'implementation'
}

export type TimelineEntry = { kind: 'call'; call: TraceCall } | { kind: 'task'; block: ExecutionBlock }

export interface ExecutionBlock {
  executionId: string
  // unit of the plan the task runs: how Tasks finds it.
  taskId?: string
  calls: TraceCall[]
  startedAt: string
  cost: number
  running: boolean
  pending: number
}

const startOf = (e: TimelineEntry) => (e.kind === 'call' ? e.call.started_at : e.block.startedAt)

// executionBlock summarizes the execution calls of one task.
export function executionBlock(executionId: string, calls: TraceCall[]): ExecutionBlock {
  const sorted = sortedCalls(calls)
  return {
    executionId,
    taskId: sorted.find(c => c.unit_id)?.unit_id,
    calls: sorted,
    startedAt: sorted[0]?.started_at ?? '',
    cost: sorted.reduce((s, c) => s + (c.cost_usd ?? 0), 0),
    running: sorted.some(c => c.status === 'running'),
    pending: sorted.filter(c => c.pending).length,
  }
}

// storyTimeline is the chronological list of the story: its own calls, and
// the execution calls collapsed in one block per task, placed where the task
// started.
export function storyTimeline(calls: TraceCall[]): TimelineEntry[] {
  const own: TimelineEntry[] = []
  const byExecution = new Map<string, TraceCall[]>()
  for (const c of sortedCalls(calls)) {
    if (isExecutionCall(c)) {
      const list = byExecution.get(c.task_id!) ?? []
      list.push(c)
      byExecution.set(c.task_id!, list)
    } else {
      own.push({ kind: 'call', call: c })
    }
  }
  const blocks: TimelineEntry[] = [...byExecution].map(([id, list]) => ({ kind: 'task', block: executionBlock(id, list) }))
  // Stable: own calls were already in order, and Array.sort keeps ties.
  return [...own, ...blocks].sort((a, b) => Date.parse(startOf(a)) - Date.parse(startOf(b)))
}

export type RoundEntry = { kind: 'call'; call: TraceCall } | { kind: 'command'; command: TraceCommand }

export interface RoundGroup {
  key: string
  label: string
  round?: number
  entries: RoundEntry[]
}

const entryStart = (e: RoundEntry) => Date.parse(e.kind === 'call' ? e.call.started_at : e.command.started_at)
const entryId = (e: RoundEntry) => (e.kind === 'call' ? e.call.id : e.command.id)

// roundsOfExecution groups the calls and commands of one task by round, in order.
// A command has no round of its own: it takes the one of a call of its step
// attempt, or else the one of the last call before it.
export function roundsOfExecution(calls: TraceCall[], commands: TraceCommand[]): RoundGroup[] {
  const attemptRound = new Map<number, number>()
  for (const c of calls) if (c.step_attempt_id != null && c.round != null) attemptRound.set(c.step_attempt_id, c.round)
  const sortedC = sortedCalls(calls)
  const roundOfCommand = (cmd: TraceCommand): number | undefined => {
    const own = attemptRound.get(cmd.step_attempt_id)
    if (own != null) return own
    let last: number | undefined
    for (const c of sortedC) {
      if (Date.parse(c.started_at) > Date.parse(cmd.started_at)) break
      if (c.round != null) last = c.round
    }
    return last
  }
  const entries: { round?: number; e: RoundEntry }[] = [
    ...calls.map(c => ({ round: c.round, e: { kind: 'call', call: c } as RoundEntry })),
    ...commands.map(cmd => ({ round: roundOfCommand(cmd), e: { kind: 'command', command: cmd } as RoundEntry })),
  ]
  const groups = new Map<string, RoundGroup>()
  for (const { round, e } of entries) {
    const key = round == null ? '' : String(round)
    let g = groups.get(key)
    if (!g) {
      g = { key, label: round == null ? 'sin ronda' : `ronda ${round}`, round, entries: [] }
      groups.set(key, g)
    }
    g.entries.push(e)
  }
  for (const g of groups.values()) g.entries.sort((a, b) => entryStart(a) - entryStart(b) || entryId(a) - entryId(b))
  return [...groups.values()].sort((a, b) => (a.key === '' ? 1 : b.key === '' ? -1 : Number(a.key) - Number(b.key)))
}

// sessionTag is the short name of an agent session: its first four characters.
export function sessionTag(session?: string): string {
  return (session ?? '').slice(0, 4).toUpperCase()
}

// callTitle: "Nueva llamada a Planificador" or, when the call continued an
// agent session, "Retomamos llamada a agente ABCD (Planificador)".
export function callTitle(c: TraceCall): string {
  const role = roleLabel(c.role)
  if (c.kind === 'operation') return `Operación de integración${c.operation_id ? ` ${c.operation_id}` : ''}`
  if (c.resumed && c.session) return `Retomamos llamada a agente ${sessionTag(c.session)} (${role})`
  return `Nueva llamada a ${role}`
}

// skillText says what prompt went in the call: "clave@versión", or "no
// reenviado" when a resumed session did not get the phase prompt again.
export function skillText(c: TraceCall): string {
  if (c.prompt_sent === 'delta' || c.prompt_sent === 'none') return 'no reenviado'
  return c.prompt_ref || '—'
}

// sourceText says what the call read, or "no enviado" when its text did not
// go in the prompt.
export function sourceText(c: TraceCall): string {
  if (!c.source) return '—'
  const what = `${c.source.kind === 'plan' ? 'plan' : 'historia'} v${c.source.version}`
  return c.source.sent ? what : 'no enviado'
}

export interface CallFilter {
  phase?: string
  role?: string
  executionId?: string
  pending?: boolean
  // plan and review calls of one version of the plan
  planVersion?: number
}

const ofVersion = (c: TraceCall, v: number) => (c.phase === 'plan' || c.phase === 'review') && (c.result?.version ?? planVersionOf(c)) === v

export function filterCalls(calls: TraceCall[], f: CallFilter): TraceCall[] {
  return calls.filter(
    c =>
      (!f.phase || c.phase === f.phase) &&
      (!f.role || c.role === f.role) &&
      (!f.executionId || c.task_id === f.executionId) &&
      (!f.pending || !!c.pending) &&
      (!f.planVersion || ofVersion(c, f.planVersion)),
  )
}

// Distinct values of a field, in order of first appearance, for the filters.
export function distinctOf(calls: TraceCall[], field: 'phase' | 'role' | 'task_id'): string[] {
  return [...new Set(sortedCalls(calls).map(c => c[field]).filter((v): v is string => !!v))]
}

export interface PendingTarget {
  callId?: number
  operationId?: string
  executionId?: string
  taskId?: string
  // tab the notice leads to: a task opens in Tasks, anything else in Llamadas.
  tab: 'tasks' | 'calls'
}

export function pendingNoticeText(count: number): string {
  return `${count} ${count === 1 ? 'llamada espera' : 'llamadas esperan'} respuesta`
}

// oldestPending finds where the red notice leads: the call named by the
// summary or, failing that, the oldest pending one of the list.
export function oldestPending(calls: TraceCall[], summary?: TracePendingSummary): PendingTarget | undefined {
  let call: TraceCall | undefined
  if (summary?.oldest_call_id) call = calls.find(c => c.id === summary.oldest_call_id && c.kind !== 'operation')
  else if (summary?.oldest_operation_id) call = calls.find(c => c.kind === 'operation' && c.operation_id === summary.oldest_operation_id)
  if (!call) call = sortedCalls(calls.filter(c => c.pending))[0]
  if (!call) return undefined
  const target: PendingTarget = call.kind === 'operation' ? { operationId: call.operation_id, tab: 'calls' } : { callId: call.id, tab: 'calls' }
  if (call.task_id && call.phase === 'implementation') {
    target.executionId = call.task_id
    if (call.unit_id) target.taskId = call.unit_id
    target.tab = 'tasks'
  }
  return target
}

// canAddNote says whether a story still takes notes for the planner: it needs
// a plan to refer to and a story still in planning.
const NOTE_CLOSED = ['CANCELLED', 'IMPLEMENTING', 'PAUSED', 'DELIVERED', 'READY_TO_INTEGRATE', 'INTEGRATING', 'INTEGRATED', 'IMPLEMENTATION_FAILED']

export function canAddNote(status: string, plans: number): boolean {
  return plans > 0 && !NOTE_CLOSED.includes(status)
}

// clearedFilter is the filter that shows every call.
export function clearedFilter(): CallFilter {
  return { phase: '', role: '', executionId: '', pending: false, planVersion: undefined }
}

interface FocusExecution {
  id: string
  status: string
  current: boolean
  steps: { attempts: { task_id: string }[] }[]
}

// findFocusExecution picks the task of Tasks a call leads to: the one of its unit,
// or else the one with an attempt of its task. Only when the call names
// neither does it fall to the task in progress; a named task that is not there
// opens nothing, rather than another one.
export function findFocusExecution<T extends FocusExecution>(tasks: T[], taskId?: string, executionId?: string): T | undefined {
  if (taskId || executionId) {
    return (
      (taskId ? tasks.find(t => t.id === taskId) : undefined) ??
      (executionId ? tasks.find(t => t.steps.some(s => s.attempts.some(a => a.task_id === executionId))) : undefined)
    )
  }
  return tasks.find(t => t.current) ?? tasks.find(t => ['implementing', 'testing', 'correcting', 'publishing', 'waiting'].includes(t.status))
}

interface AskStory {
  status: string
  plans: { version: number }[]
  questions: { round: number; status: string }[]
}

// needsLooseQuestions says whether the questions and notes of the planner
// come apart from the list: there are open questions no call carries, or the
// latest plan has no call and the story still takes notes.
export function needsLooseQuestions(calls: TraceCall[], story: AskStory): boolean {
  const latest = story.plans.at(-1)?.version ?? 0
  const hasOpen = story.questions.some(q => q.round === latest && q.status === 'open')
  const hosted = calls.some(c => c.pending?.kind === 'questions')
  const planHosted = calls.some(c => c.result?.kind === 'plan' && c.result.version === latest)
  return (hasOpen && !hosted) || (!planHosted && canAddNote(story.status, story.plans.length))
}

// askFlags splits what a planner call allows: the answers freeze with the call
// (editable); notes and the next round stay with the call of the latest plan
// (current).
export function askFlags(c: TraceCall, latestPlan: number): { editable: boolean; current: boolean } {
  const current = c.result?.version === latestPlan
  return { editable: !c.read_only && current, current }
}

// findingsEditable: triage can change until a finding goes in a round, so a
// review is editable while it is of the latest plan, whatever the server marks.
export function findingsEditable(review: { plan_version: number }, latestPlan: number): boolean {
  return review.plan_version === latestPlan
}

// callKey identifies a row of the list: an operation without call has id 0.
export function callKey(c: TraceCall): string {
  return c.kind === 'operation' ? `op:${c.operation_id ?? ''}` : `c${c.id}`
}

// integrationHostKey is the row (see callKey) that holds the actions of an
// integration operation: its latest call, or its own row when it made none.
// Only one row per operation has them, so they are never twice on the list.
export function integrationHostKey(calls: TraceCall[], operationId?: string): string | undefined {
  if (!operationId) return undefined
  const mine = calls.filter(c => c.operation_id === operationId)
  const latest = mine.filter(c => c.kind !== 'operation').reduce<TraceCall | undefined>((a, c) => (!a || c.id > a.id ? c : a), undefined)
  const host = latest ?? mine.find(c => c.kind === 'operation')
  return host ? callKey(host) : undefined
}

type IntegrationExecution = { lifecycle?: string; story_integration?: { operation_id: string; status: string } | null } | null | undefined

// integrationHasActions says whether the integration of the story can be acted
// on: it has an operation, or it is ready to integrate and none exists yet.
// Mirrors what CallIntegrationActions shows.
export function integrationHasActions(task: IntegrationExecution, storyStatus: string): boolean {
  return !!task && task.lifecycle === 'story_branch_v1' && (storyStatus === 'READY_TO_INTEGRATE' || !!task.story_integration)
}

// integrationBoxVisible: the actions come in a box of their own when no row
// shown holds them: the trace has not arrived, fails or is behind the task (a
// new operation), or a filter hides the row. `shown` are the calls that pass
// the filters, `calls` all of them (the host is the latest call of the whole trace).
export function integrationBoxVisible(calls: TraceCall[], shown: TraceCall[], task: IntegrationExecution, storyStatus: string): boolean {
  if (!integrationHasActions(task, storyStatus)) return false
  const host = integrationHostKey(calls, task?.story_integration?.operation_id)
  return host === undefined || !shown.some(c => callKey(c) === host)
}

// INTEGRATION_FOCUS is the focus key that means "wherever the actions of the
// integration are": their row if there is one, else their box.
export const INTEGRATION_FOCUS = 'integration'

// focusRowKey is the row a focus key points to; INTEGRATION_FOCUS resolves to the host row.
export function focusRowKey(key: string | undefined, hostKey: string | undefined): string | undefined {
  return key === INTEGRATION_FOCUS ? hostKey : key
}

// focusUnhandled: a focus (its nonce) is applied once. StoryDetail keeps it until
// the tab is left, so a row that remounts, or a box that appears when a filter
// changes, must not act on one the list already handled. 0 means nothing to do.
export function focusUnhandled(nonce: number | undefined, handled: number): number {
  return nonce && nonce > handled ? nonce : 0
}

// integrationRowOpen: the row of the integration comes open when the person has
// to act on it, unless they chose otherwise; a running call cannot be closed.
export function integrationRowOpen(c: TraceCall, manual: boolean | null, hostsIntegration: boolean, needsAttention: boolean): boolean {
  return callOpen(c, manual ?? (hostsIntegration && needsAttention ? true : null))
}

// readOnlyBadge: a row that holds the actions of the integration has buttons, so it is not "solo lectura".
export function readOnlyBadge(c: TraceCall, hostsIntegration: boolean): boolean {
  return c.read_only && !hostsIntegration
}

// integrationNeedsAttention: the story waits to be integrated and the operation
// is in a state the person acts on. Its row comes open, as a pending one does,
// even if the server does not mark it (a failed or stale operation is not pending).
export function integrationNeedsAttention(task: IntegrationExecution, storyStatus: string): boolean {
  return integrationHasActions(task, storyStatus) && storyStatus === 'READY_TO_INTEGRATE' && ['failed', 'stale', 'cancelled', 'ready', 'resolving'].includes(task?.story_integration?.status ?? '')
}

const PHASE_ICONS: Record<string, string> = { elaboration: '✎', plan: '▤', review: '⚖', implementation: '⚙', integration: '⇄' }

export function phaseIcon(phase: string): string {
  return PHASE_ICONS[phase] ?? '•'
}

const STATUS_TEXT: Record<string, string> = { running: 'en curso', succeeded: 'terminada', failed: 'fallida', cancelled: 'cancelada' }

export function statusText(c: TraceCall): string {
  return STATUS_TEXT[c.status] ?? c.status
}

// statusTone is the badge class of a call: running ones stand out, failures are bad.
export function statusTone(c: TraceCall): string {
  return c.status === 'failed' ? 'bad' : c.status === 'running' ? 'accent' : c.status === 'cancelled' ? 'warn' : 'ok'
}

const PENDING_TEXT: Record<string, string> = {
  questions: 'preguntas sin responder',
  findings: 'hallazgos sin triar',
  chat: 'espera tu mensaje',
  task_pause: 'ejecución en pausa',
  integration: 'integración espera una decisión',
}

// pendingText says what a pending call waits for: "2 preguntas sin responder".
export function pendingText(p: { kind: string; count: number }): string {
  const what = PENDING_TEXT[p.kind] ?? p.kind
  return p.kind === 'questions' || p.kind === 'findings' ? `${p.count} ${what}` : what
}

// resultText says what a call produced, or '' when it is not known.
export function resultText(r?: { kind: string; version?: number }): string {
  if (!r) return ''
  switch (r.kind) {
    case 'plan': return `Plan${r.version ? ` v${r.version}` : ''}`
    case 'review': return `Revisión${r.version ? ` del plan v${r.version}` : ''}`
    case 'draft': return 'Borrador de la historia'
    case 'story': return `Historia${r.version ? ` v${r.version}` : ''}`
    case 'message': return 'Respuesta del asistente'
    case 'integration_report': return 'Informe de integración'
    default: return r.kind
  }
}

// turnSeqOf is the chat message an elaboration call answers.
export function turnSeqOf(c: TraceCall): number | undefined {
  const v = c.input_refs?.message_seq
  return typeof v === 'number' ? v : undefined
}

// chatTurn picks the messages of a turn: the answer with that seq and the user
// message right before it.
export function chatTurn<M extends { seq: number; role: string }>(messages: M[], seq?: number): M[] {
  if (seq == null) return []
  const i = messages.findIndex(m => m.seq === seq && m.role === 'assistant')
  if (i < 0) return []
  const before = messages[i - 1]
  return before && before.role === 'user' ? [before, messages[i]!] : [messages[i]!]
}

// pendingKey is the row (see callKey) a PendingTarget points to.
export function pendingKey(t: PendingTarget): string {
  return t.callId != null ? `c${t.callId}` : `op:${t.operationId ?? ''}`
}

// executionCalls are the calls of one task of the progress: the ones of its step
// attempts plus the ones of its unit that have no attempt.
export function executionCalls(calls: TraceCall[], steps: ProgressStepView[], taskId = '', executionId = ''): TraceCall[] {
  const ids = attemptIds(steps)
  return [...calls.filter(c => c.step_attempt_id != null && ids.has(c.step_attempt_id)), ...orphanCalls(calls, steps, taskId, executionId)]
}

// executionCommands are the commands run in the step attempts of a task.
export function executionCommands(commands: TraceCommand[], steps: ProgressStepView[]): TraceCommand[] {
  const ids = attemptIds(steps)
  return commands.filter(k => ids.has(k.step_attempt_id))
}

// pauseHosted says whether a call of the list holds the actions of a task
// that waits for a person; if none does, the page keeps its own panel.
export function pauseHosted(calls: TraceCall[]): boolean {
  return calls.some(c => c.pending?.kind === 'task_pause')
}

// hostsPause says whether the Tasks tab shows a call that holds the pause of
// a task: one of the tasks listed (they open when they hold it) or the final
// stage, which is always in view.
export function hostsPause(executionCallLists: TraceCall[][], finalCalls: TraceCall[], hasFinal: boolean): boolean {
  return executionCallLists.some(pauseHosted) || (hasFinal && pauseHosted(finalCalls))
}

// pauseHeaderVisible: the page keeps its own pause panel unless the Tasks tab
// is the one in view and it shows the call that holds the pause.
export function pauseHeaderVisible(tab: string, executionsHostPause: boolean): boolean {
  return !(tab === 'tasks' && executionsHostPause)
}

// pauseForcesOpen: a task whose call holds a pause is open whatever was
// chosen by hand, so that the actions cannot be hidden.
export function pauseForcesOpen(calls: TraceCall[]): boolean {
  return pauseHosted(calls)
}

// liveAttemptIds are the step attempts with a running call: its row is always
// open and streams the transcript, so the step list does not repeat it.
export function liveAttemptIds(calls: TraceCall[]): Set<number> {
  return new Set(calls.filter(c => c.status === 'running' && c.step_attempt_id != null).map(c => c.step_attempt_id!))
}

// callOpen: a running call cannot be closed (it is the live view); the others
// open by choice, or by default when they wait for a person.
export function callOpen(c: TraceCall, manual: boolean | null): boolean {
  return c.status === 'running' || (manual ?? !!c.pending)
}
