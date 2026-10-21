import type { TraceCall, TraceCommand, TracePendingSummary } from './types'
import { roleLabel, sortedCalls } from './trace.ts'

// Pure logic of the list of calls: chronological order, grouping by task and
// round, the block per task of the story list, titles, filters and the oldest
// call waiting for a person. The components only render what these return.

// isExecutionCall says whether a call belongs to the execution of a task
// (implementer, adversary); those are listed inside the task, and the story
// list shows one block per task instead.
export function isExecutionCall(c: TraceCall): boolean {
  return c.kind !== 'operation' && !!c.task_id && c.phase === 'implementation'
}

export type TimelineEntry = { kind: 'call'; call: TraceCall } | { kind: 'task'; block: TaskBlock }

export interface TaskBlock {
  taskId: string
  calls: TraceCall[]
  startedAt: string
  cost: number
  running: boolean
  pending: number
}

const startOf = (e: TimelineEntry) => (e.kind === 'call' ? e.call.started_at : e.block.startedAt)

// taskBlock summarizes the execution calls of one task.
export function taskBlock(taskId: string, calls: TraceCall[]): TaskBlock {
  const sorted = sortedCalls(calls)
  return {
    taskId,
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
  const byTask = new Map<string, TraceCall[]>()
  for (const c of sortedCalls(calls)) {
    if (isExecutionCall(c)) {
      const list = byTask.get(c.task_id!) ?? []
      list.push(c)
      byTask.set(c.task_id!, list)
    } else {
      own.push({ kind: 'call', call: c })
    }
  }
  const blocks: TimelineEntry[] = [...byTask].map(([id, list]) => ({ kind: 'task', block: taskBlock(id, list) }))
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

// roundsOfTask groups the calls and commands of one task by round, in order.
// A command has no round of its own: it takes the one of a call of its step
// attempt, or else the one of the last call before it.
export function roundsOfTask(calls: TraceCall[], commands: TraceCommand[]): RoundGroup[] {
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

// promptText says what prompt went in the call: "clave@versión", or "no
// reenviado" when a resumed session did not get the phase prompt again.
export function promptText(c: TraceCall): string {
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
  taskId?: string
  pending?: boolean
}

export function filterCalls(calls: TraceCall[], f: CallFilter): TraceCall[] {
  return calls.filter(
    c => (!f.phase || c.phase === f.phase) && (!f.role || c.role === f.role) && (!f.taskId || c.task_id === f.taskId) && (!f.pending || !!c.pending),
  )
}

// Distinct values of a field, in order of first appearance, for the filters.
export function distinctOf(calls: TraceCall[], field: 'phase' | 'role' | 'task_id'): string[] {
  return [...new Set(sortedCalls(calls).map(c => c[field]).filter((v): v is string => !!v))]
}

export interface PendingTarget {
  callId?: number
  operationId?: string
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
    target.taskId = call.task_id
    target.tab = 'tasks'
  }
  return target
}
