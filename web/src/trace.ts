import type { TraceCall, TraceCommand, TraceTokens } from './types'

// Pure helpers over the trace of a story or a task: grouping of the calls by
// round, turn, attempt and task, and the text of the figures. Tokens that are
// an estimate (chars4-v1: the content that goes in and out, not the billed
// tokens) carry "≈".

export const UNTRACKED_TEXT = 'sin desglose (anterior a la trazabilidad)'

const ROLE_LABELS: Record<string, string> = {
  elaborator: 'Elaborador',
  planner: 'Planificador',
  reviewer: 'Revisor',
  executor: 'Ejecutor',
  adversary: 'Adversario',
  resolver: 'Resolutor',
}

export function roleLabel(role: string): string {
  return ROLE_LABELS[role] ?? role
}

export function costText(usd?: number | null): string {
  if (usd == null) return '—'
  return usd < 0.01 && usd > 0 ? '<$0.01' : `$${usd.toFixed(2)}`
}

export function durationText(ms?: number | null): string {
  if (ms == null) return '—'
  const s = Math.round(ms / 1000)
  if (s < 60) return `${s}s`
  const m = Math.floor(s / 60)
  if (m < 60) return `${m}m ${s % 60}s`
  return `${Math.floor(m / 60)}h ${m % 60}m`
}

// countText abbreviates a token count: 950, 1.2k, 3.4M.
export function countText(n: number): string {
  if (n < 1000) return String(Math.round(n))
  if (n < 1_000_000) return `${(n / 1000).toFixed(n < 10_000 ? 1 : 0).replace(/\.0$/, '')}k`
  return `${(n / 1_000_000).toFixed(1).replace(/\.0$/, '')}M`
}

// tokenText is one figure; estimated ones are prefixed with "≈".
export function tokenText(n: number, estimated: boolean): string {
  return `${estimated ? '≈' : ''}${countText(n)}`
}

// tokensText summarizes entrada/salida of a call or a group. When some calls
// are estimated, the figures are marked and the count is given for groups.
export function tokensText(t: TraceTokens, calls = 1): string {
  if (!t.input_tokens && !t.output_tokens && !t.estimated_calls) return '—'
  const est = t.estimated_calls > 0
  const base = `${tokenText(t.input_tokens, est)} entrada · ${tokenText(t.output_tokens, est)} salida`
  if (!est || calls <= 1) return base
  return `${base} (${t.estimated_calls} de ${calls} llamadas estimadas)`
}

export interface CallGroup<T> {
  key: string
  label: string
  items: T[]
}

function group<T>(items: T[], keyOf: (item: T) => string | undefined, labelOf: (key: string) => string): CallGroup<T>[] {
  const out = new Map<string, CallGroup<T>>()
  for (const item of items) {
    const key = keyOf(item) ?? ''
    let g = out.get(key)
    if (!g) {
      g = { key, label: labelOf(key), items: [] }
      out.set(key, g)
    }
    g.items.push(item)
  }
  return [...out.values()]
}

// byStart orders by the instant, not by the text: the RFC3339 strings of the
// server trim fractional zeros and may carry offsets, so they do not sort.
const byStart = (a: { started_at: string; id: number }, b: { started_at: string; id: number }) =>
  Date.parse(a.started_at) - Date.parse(b.started_at) || a.id - b.id

export function sortedCalls(calls: TraceCall[]): TraceCall[] {
  return [...calls].sort(byStart)
}

// planVersionOf is the plan version a call produced (plan) or examined
// (review); a plan call that did not produce one has none.
export function planVersionOf(c: TraceCall): number | undefined {
  const v = c.input_refs?.plan_version
  return typeof v === 'number' ? v : undefined
}

// previousPlanVersionOf is the version a plan call started from.
export function previousPlanVersionOf(c: TraceCall): number | undefined {
  const v = c.input_refs?.previous_plan_version
  return typeof v === 'number' ? v : undefined
}

// groupByRound groups the calls by the round they belong to, in order;
// calls without a round form the group "sin ronda" at the end.
export function groupByRound(calls: TraceCall[]): CallGroup<TraceCall>[] {
  const groups = group(sortedCalls(calls), c => (c.round == null ? '' : String(c.round)), k => (k === '' ? 'sin ronda' : `ronda ${k}`))
  return groups.sort((a, b) => (a.key === '' ? 1 : b.key === '' ? -1 : Number(a.key) - Number(b.key)))
}

// groupByTurn groups the elaboration calls by the chat turn (message_seq);
// calls that do not refer to a message are grouped apart.
export function groupByTurn(calls: TraceCall[]): CallGroup<TraceCall>[] {
  const seq = (c: TraceCall) => {
    const v = c.input_refs?.message_seq
    return typeof v === 'number' ? String(v) : ''
  }
  const groups = group(sortedCalls(calls).filter(c => c.phase === 'elaboration'), seq, k => (k === '' ? 'sin turno' : `turno ${k}`))
  return groups.sort((a, b) => (a.key === '' ? 1 : b.key === '' ? -1 : Number(a.key) - Number(b.key)))
}

// groupByAttempt groups calls (or commands) by step attempt; the ones with no
// attempt (plan, review, elaboration) form the group with an empty key.
export function groupByAttempt<T extends { step_attempt_id?: number; started_at: string; id: number }>(items: T[]): CallGroup<T>[] {
  return group([...items].sort(byStart), i => (i.step_attempt_id == null ? '' : String(i.step_attempt_id)), k => (k === '' ? 'sin intento' : `intento ${k}`))
}

export function groupByExecution(calls: TraceCall[]): CallGroup<TraceCall>[] {
  return group(sortedCalls(calls), c => c.task_id, k => (k === '' ? 'sin ejecución' : k))
}

// forAttempt returns the calls or commands of one step attempt, in order.
export function forAttempt<T extends { step_attempt_id?: number; started_at: string; id: number }>(items: T[], attemptId: number): T[] {
  return items.filter(i => i.step_attempt_id === attemptId).sort(byStart)
}

// forPlanVersion returns the plan and review calls that produced or examined
// a plan version. Plan calls that revised it without producing a version
// (failed) are not its own: see failedAfterVersion.
export function forPlanVersion(calls: TraceCall[], version: number): TraceCall[] {
  return sortedCalls(calls.filter(c => (c.phase === 'plan' || c.phase === 'review') && planVersionOf(c) === version))
}

// failedAfterVersion returns the plan calls that started from a version and
// produced none.
export function failedAfterVersion(calls: TraceCall[], version: number): TraceCall[] {
  return sortedCalls(calls.filter(c => c.phase === 'plan' && planVersionOf(c) == null && previousPlanVersionOf(c) === version))
}

// refEntries lists the references an input_refs object holds, as label/value
// pairs, skipping empty ones, so that the UI shows them without interpreting.
export function refEntries(refs?: Record<string, unknown>): { key: string; value: string }[] {
  if (!refs) return []
  return Object.entries(refs)
    .filter(([, v]) => v != null && v !== '' && !(Array.isArray(v) && v.length === 0))
    .map(([key, v]) => ({ key, value: Array.isArray(v) ? v.join(', ') : typeof v === 'object' ? JSON.stringify(v) : String(v) }))
}

// commandText says how a command ended: "exit 127 · start_failed", ...
export function commandResultText(c: TraceCommand): string {
  const parts: string[] = []
  parts.push(c.exit_code != null ? `exit ${c.exit_code}` : c.outcome)
  if (c.classification) parts.push(c.classification)
  return parts.join(' · ')
}

export function commandFailed(c: TraceCommand): boolean {
  return (c.exit_code != null && c.exit_code !== 0) || c.outcome === 'tests_failed' || c.outcome === 'execution_error'
}

// skillBlobSha extracts the sha of a /api/v1/skill-blobs/{sha} link.
export function skillBlobSha(link?: string): string {
  return link ? link.slice(link.lastIndexOf('/') + 1) : ''
}

// transcriptTarget interprets the transcript link of a call: the one of a
// step attempt or the one of a run.
export function transcriptTarget(c: TraceCall): { attempt?: { executionId: string; attemptId: number }; runId?: string } {
  if (c.step_attempt_id != null && c.task_id) return { attempt: { executionId: c.task_id, attemptId: c.step_attempt_id } }
  return { runId: c.run_id }
}

// forTurn returns the elaboration calls of one chat turn (message_seq).
export function forTurn(calls: TraceCall[], seq: number): TraceCall[] {
  return sortedCalls(calls.filter(c => c.phase === 'elaboration' && c.input_refs?.message_seq === seq))
}

// callsOfVersion is what the breakdown of a plan version lists: the plan and
// review calls of the version, then the plan calls that started from it and
// produced none, each once and in order.
export function callsOfVersion(calls: TraceCall[], version: number): TraceCall[] {
  const own = forPlanVersion(calls, version)
  const ids = new Set(own.map(c => c.id))
  return [...own, ...failedAfterVersion(calls, version).filter(c => !ids.has(c.id))]
}

// Questions, answers and notes of a plan version: the planner of round v asks
// the questions of round v; the answers and notes it used are the ones whose
// used_in_round is v.
export function questionsAskedIn<Q extends { round: number }>(questions: Q[], version: number): Q[] {
  return questions.filter(q => q.round === version)
}

export function answeredIn<Q extends { answer?: { used_in_round?: number } }>(questions: Q[], version: number): Q[] {
  return questions.filter(q => q.answer?.used_in_round === version)
}

export function notesUsedIn<N extends { used_in_round?: number }>(notes: N[], version: number): N[] {
  return notes.filter(n => n.used_in_round === version)
}

const PHASE_LABELS: Record<string, string> = {
  elaboration: 'Elaboración',
  plan: 'Plan',
  review: 'Revisión',
  implementation: 'Implementación',
  integration: 'Integración',
}

export function phaseLabel(phase: string): string {
  return PHASE_LABELS[phase] ?? phase
}

// phaseTotalsText: "Plan: $1.20 · 3 llamadas · ≈4k entrada · …" for the header.
export function phaseTotalsText(g: { key: string; cost_usd: number; calls: number; tokens: TraceTokens }): string {
  return `${phaseLabel(g.key)}: ${costText(g.cost_usd)} · ${g.calls} ${g.calls === 1 ? 'llamada' : 'llamadas'} · ${tokensText(g.tokens, g.calls)}`
}
